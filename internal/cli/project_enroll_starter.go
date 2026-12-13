package cli

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// enrolStarterBranch is the branch the starter's pull request is pushed to and
// opened from: ONE name, so a second run finds the pull request the first one
// opened instead of pushing the same branch again.
const enrolStarterBranch = "fugaro/starter-fugaro-yaml"

// enrolStarterYAML is config init's minimal file plus the git block a provider
// other than github needs; the base branch rule and the version are
// minimalFugaroYAML's, the version chosen by starterFugaroYAMLVersion (D3953).
func enrolStarterYAML(project, gcp, provider, baseBranch string, version int) string {
	text := minimalFugaroYAML(project, gcp, "", baseBranch, version)
	if provider == "github" {
		return text
	}
	if strings.Contains(text, "git:\n") {
		return strings.Replace(text, "git:\n", "git:\n  provider: "+provider+"\n", 1)
	}
	return text + "git:\n  provider: " + provider + "\n"
}

// enrolStarterHosts opens the host the starter's pull request goes through: the
// workspace snapshot's own repository-write path, a var so a test injects a
// host. A Bitbucket host is the credentials service's act and reads no token.
var enrolStarterHosts = func(lc *localcfg.Config) stateHostFor {
	return stateHostsThrough(stateServiceHostFor(lc, "pushing the starter fugaro.yaml", nil))
}

// enrolOpenStarter opens a pull request that adds the starter fugaro.yaml when
// the checkout has none, and answers its URL ("" when the checkout has one).
// The branch is never the default one and nothing is written into the checkout:
// the enrolment goes on once the pull request is merged. Nothing is opened when
// the project publishes no layer for the file to resolve against.
//
// A pull request already open on enrolStarterBranch is the answer and not an
// error: the second run of the command — before the first pull request was
// merged — finds it, pushes nothing and says which one it is, so a person who
// reruns `repos add` is pointed at the pull request they have rather than at a
// failed push.
func enrolOpenStarter(ctx context.Context, out io.Writer, lc *localcfg.Config, ownerName, checkout string, entry localcfg.Repo, known bool) (string, error) {
	if _, err := os.Lstat(filepath.Join(checkout, "fugaro.yaml")); !errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	provider := ""
	if known && entry.Provider != "" {
		provider = entry.Provider
	} else if p, ok := providerFromOrigin(ctx); ok {
		provider = p
	}
	if provider == "" {
		return "", nil
	}
	// The starter is a person's step and not a coding agent's: it opens a pull
	// request in the operator's own repository, under their own credentials — and the one
	// confirmation every other write of `project repos add` takes is never
	// reached on this path, because the enrolment stops until that pull request
	// is merged. Refused here, before the token is read and before a host is
	// opened, so no session reaches either.
	if m := agentMarker(os.Getenv, processTerminal()); m != "" {
		return "", userErr("nothing was written: the starter fugaro.yaml for %s is a pull request in your own repository with your own credentials, which is a person's: %s", pluginwire.Printable(ownerName), initflow.AgentRefusal(m))
	}
	host, err := enrolStarterHosts(lc)(provider)
	if err != nil {
		return "", err
	}
	url, err := host.OpenPR(ctx, ownerName, enrolStarterBranch)
	if err != nil {
		return "", userErr("reading %s's open starter pull request: %v", pluginwire.Printable(ownerName), err)
	}
	if url != "" {
		return url, nil
	}
	base := "main"
	if ref := defaultBranchRef(ctx, checkout); strings.HasPrefix(ref, "origin/") {
		base = strings.TrimPrefix(ref, "origin/")
	}
	if !config.ValidBranchName(base) {
		base = "main"
	}
	text := enrolStarterYAML(lc.Name, lc.GCPProject, provider, base, starterFugaroYAMLVersion(ctx, lc))
	rf, err := resolveFugaroYAML(ctx, []byte(text), lc, layerOptions{})
	if err != nil {
		return "", err
	}
	if rf.Layer.Layer == nil {
		return "", userErr("%s has no fugaro.yaml and project %s publishes no layer for a starter to resolve against: write one with /fugaro:setup, or use `fugaro project repos add %s --allow-list-only`", pluginwire.Printable(ownerName), pluginwire.Printable(lc.Name), ownerName)
	}
	if len(rf.Problems) > 0 {
		return "", userErr("the starter fugaro.yaml would not resolve against project %s's layer: %s", pluginwire.Printable(lc.Name), pluginwire.Printable(layerProblemsText(rf.Problems)))
	}
	url, err = host.Publish(ctx, statePublish{
		Repo:    ownerName,
		File:    "fugaro.yaml",
		Branch:  enrolStarterBranch,
		Bytes:   []byte(text),
		Subject: "Add the starter fugaro.yaml",
		Body:    "The minimal fugaro.yaml for project " + lc.Name + ", opened by `fugaro project repos add`.",
	})
	if err != nil {
		return "", userErr("opening the pull request for %s's fugaro.yaml: %v", pluginwire.Printable(ownerName), err)
	}
	return url, nil
}
