package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/repofiles"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

// reposEnrolmentRemote reads a repository's fugaro.yaml from its remote when
// this machine holds no checkout of it, with the read `fugaro update` makes of
// every enrolled repository (enrolledProvider: the credentials service's read
// mint, never a token of this machine's, and nothing in an agent's session).
//
// Only a repository on the project's shared jobs can be enrolled this way:
// one that keeps a root of its own is deployed from its checkout, so it is
// refused naming it.
func reposEnrolmentRemote(ctx context.Context, out io.Writer, configPath string, lc *localcfg.Config, db *rtdb.Client, arg, ownerName string, entry localcfg.Repo, known bool) (*repoView, string, bool, error) {
	provider := entry.Provider
	typed, _ := splitProviderPrefix(arg)
	// The entry's provider is admitted below, so it may not overrule the one typed.
	if typed != "" && known && provider != "" && typed != task.ASCIILower(provider) {
		return nil, "", false, userErr("this machine's config has %s on %s, not %s: fix one of the two and run this again", pluginwire.Printable(ownerName), pluginwire.Printable(provider), typed)
	}
	if !known || provider == "" {
		provider = typed
	}
	// One read: the provider settled, shared-ness judged and the admission written against it.
	etag, found, raw, err := readPolicyNode(ctx, db, lc)
	if err != nil {
		return nil, "", false, err
	}
	var node *projectpolicy.Policy
	if found {
		if node, err = publishedPolicyOf(raw, true); err != nil {
			return nil, "", false, err
		}
	}
	if provider == "" {
		switch admits := allowListProviders(node, ownerName); len(admits) {
		case 0:
			return nil, "", false, userErr("cannot tell which git provider %s is on: write it as provider/%s, or run this from its checkout", pluginwire.Printable(ownerName), ownerName)
		case 1:
			provider = admits[0]
		default:
			spellings := make([]string, len(admits))
			for i, p := range admits {
				spellings[i], _ = projectpolicy.Canonical(p, ownerName)
			}
			return nil, "", false, userErr("the allow-list admits %s as %s: write the one you mean", pluginwire.Printable(ownerName), pluginwire.Printable(strings.Join(spellings, " and ")))
		}
	}
	canonical, err := projectpolicy.Canonical(provider, ownerName)
	if err != nil {
		return nil, "", false, userErr("the repository %s: %v", pluginwire.Printable(ownerName), err)
	}
	needCheckout := userErr("no profile serves %s: run this from its checkout, or use `fugaro project repos add %s --allow-list-only`", pluginwire.Printable(canonical), pluginwire.Printable(canonical))
	if !found {
		return nil, "", false, needCheckout
	}
	// Shared-ness is judged as if admitted: the admission below is this run's own.
	admitted := projectpolicy.AdmitRepo(node.AllowRepos, canonical)
	asAdmitted := *node
	asAdmitted.AllowRepos = append(slices.Clone(node.AllowRepos), canonical)
	if !infra.SharedRepo(&asAdmitted, provider, ownerName) {
		return nil, "", false, needCheckout
	}
	if agentMarker(os.Getenv, processTerminal()) != "" {
		return nil, "", false, userErr("a coding agent's session may not read a repository's fugaro.yaml: run this in your own terminal window")
	}
	// The read mint refuses a repository the published list does not admit, so
	// the plan's allow-list step is taken first. A later failure leaves it, as
	// `--allow-list-only` would have.
	if !admitted {
		if err := allowEntryPut(ctx, out, configPath, lc, db, etag, raw, node, canonical); err != nil {
			return nil, "", false, err
		}
	}
	v, err := reposEnrolmentRemoteRead(ctx, lc, provider, canonical, ownerName)
	return v, provider, !admitted, err
}

// reposEnrolmentRemoteRead is the read itself, through the credentials
// service's read mint.
func reposEnrolmentRemoteRead(ctx context.Context, lc *localcfg.Config, provider, canonical, ownerName string) (*repoView, error) {
	read, _, err := repofiles.Read(ctx, repofiles.Input{Repos: []repofiles.Listed{{Repo: projectpolicy.RepoName(canonical), Provider: provider}}}, enrolledReadOpener(&cloudEnv{lc: lc}))
	if err != nil || len(read) != 1 {
		return nil, userErr("reading %s's fugaro.yaml from its remote was cancelled", pluginwire.Printable(ownerName))
	}
	layer, layerErr := enrolledLayer(ctx, enrolledIn{LC: lc, PublishedLayer: true})
	v := enrolledView(read[0], layerFor(read[0], lc, layer), layerErrFor(read[0], lc, layerErr))
	if !v.Read() {
		why := cutRunes(v.Unread, 60)
		if v.Unread == enrolledNoYAMLReason || strings.HasPrefix(v.Unread, enrolledInvalidYAML) {
			return nil, userErr("cannot read %s's fugaro.yaml (%s): commit a valid one to its default branch", pluginwire.Printable(ownerName), why)
		}
		return nil, userErr("cannot read %s's fugaro.yaml from its remote: %s", pluginwire.Printable(ownerName), why)
	}
	return &v, nil
}

// remoteRowSource is what the remote's fugaro.yaml gives a row, in the shape a
// checkout's gives it.
func remoteRowSource(v *repoView) reposViewRowSource {
	src := reposViewRowSource{defs: v.Cfg.Workflows, file: v.Cfg.Git.BaseBranch, fileSets: config.SetsGitBaseBranch(v.YAML)}
	for n := range v.Cfg.Workflows {
		src.names = append(src.names, n)
	}
	slices.Sort(src.names)
	return src
}

// reposEnrolmentRemoteAnchor is the line a repository read from its remote is
// owed, to commit there, or the note that says why none is.
func reposEnrolmentRemoteAnchor(lc *localcfg.Config, v *repoView) string {
	if note := customBucketNote(lc); note != "" {
		return note
	}
	_, changed, err := setGCPProjectLine(v.YAML, lc.GCPProject)
	var bh *byHandError
	switch {
	case errors.As(err, &bh):
		return bh.Error()
	case err != nil || !changed:
		return ""
	}
	return "commit gcp_project: " + lc.GCPProject + " to fugaro.yaml on " + safetext.Field(v.Branch) + " (so teammates use this installation without setup)"
}

// source is where the repository's fugaro.yaml was read from.
func (p reposEnrolment) source() string {
	if p.remote != nil {
		return "its remote"
	}
	return p.checkout
}

func (p reposEnrolment) yamlLine() string {
	read := "the repository's own fugaro.yaml: read for its workflows (" + enrolListLine(workflowNames(p.row)) + ") and its base branch (" + safetext.Field(p.row.BaseBranch) + ")"
	if p.remote != nil {
		return read + " from its remote; nothing is written to it"
	}
	return read + ", and written only for the anchor line, through the gate, in that repository's own checkout"
}

func (p reposEnrolment) jobLine() string {
	if p.remote != nil {
		return "job: none of its own: it runs on the project's shared jobs"
	}
	return "job: the repository's job set and its roles/run.invoker grant on the credentials service, from the checkout at " + safetext.Field(p.checkout)
}

func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}
