package cli

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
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
func reposEnrolmentRemote(ctx context.Context, lc *localcfg.Config, db *rtdb.Client, arg, ownerName string, entry localcfg.Repo, known bool) (*repoView, string, error) {
	provider := entry.Provider
	if !known || provider == "" {
		provider, _ = strings.CutSuffix(task.ASCIILower(strings.Trim(arg, "/")), "/"+ownerName)
		if _, ok := providerKind(provider); !ok {
			return nil, "", userErr("cannot tell which git provider %s is on: write it as provider/%s, or run this from its checkout", pluginwire.Printable(ownerName), ownerName)
		}
	}
	needCheckout := userErr("%s keeps a root of its own, which is deployed from its checkout: run it from a checkout of %s, or write the allow-list entry alone with `fugaro project repos add %s --allow-list-only`",
		pluginwire.Printable(ownerName), pluginwire.Printable(ownerName), ownerName)
	node, err := reposEnrolmentPolicyNode(ctx, lc, db)
	if err != nil {
		return nil, "", err
	}
	if node == nil {
		return nil, "", needCheckout
	}
	// The node as the enrolment will leave it: the repository admitted.
	next := *node
	next.AllowRepos = append(append([]string{}, node.AllowRepos...), provider+"/"+ownerName)
	if !infra.SharedRepo(&next, provider, ownerName) {
		return nil, "", needCheckout
	}
	if err := refuseKeyReadInAgent(os.Getenv, "fugaro project repos add", enrolledReadWhat); err != nil {
		return nil, "", err
	}
	read, _, err := repofiles.Read(ctx, repofiles.Input{Repos: []repofiles.Listed{{Repo: ownerName, Provider: provider}}}, enrolledReadOpener(&cloudEnv{lc: lc}))
	if err != nil || len(read) != 1 {
		return nil, "", userErr("reading %s's fugaro.yaml from its remote was cancelled", pluginwire.Printable(ownerName))
	}
	layer, layerErr := enrolledLayer(ctx, enrolledIn{LC: lc, PublishedLayer: true})
	v := enrolledView(read[0], layerFor(read[0], lc, layer), layerErrFor(read[0], lc, layerErr))
	if !v.Read() {
		return nil, "", userErr("cannot read %s's fugaro.yaml from its remote (%s): merge one there, or run this from a checkout of it", pluginwire.Printable(ownerName), v.Unread)
	}
	return &v, provider, nil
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
