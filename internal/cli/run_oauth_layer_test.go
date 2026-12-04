package cli

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// The account gate (projectJobAccountFor) must ask its question about the document the run
// carries, not about the launcher's own resolution of the checkout
// (projectJobAgentAuth, internal/cli/project_job.go).
//
// What a run resolves its agent.auth from is the fugaro.yaml at the ref it
// checks out, over the project layer its task.json carries (config.Resolve, the
// runner's own resolution). The launcher holds a different pair of moments:
// checkoutConfig resolves the checkout leniently (decision L16), and — on a
// repeated --run-id — createTask adopts the *stored* task's project layer over
// whatever embedProjectLayer has just resolved (run.go: repeatTaskBytes leaves
// the layer out of "is this the same task", and createTask's own comment says a
// layer republished between the first launch and the repeat makes the two
// differ by design, because the stored task is what the job reads).
//
// The tests below pin both halves: the auth is re-resolved over the layer the
// run carries, and a credential that cannot be resolved at all refuses the
// launch rather than guessing.

// projectJobOAuthLayer is a project layer whose defaults put every workflow
// that resolves over it on `auth: oauth`, for the fixture's anchored checkout
// (acme/app, the checkout: clone workflow web the local config names).
const projectJobOAuthLayer = `version: 1
project: aurora
gcp_project: proj-1234
defaults:
  agent: { auth: oauth }
`

// projectJobAnchoredRepoYAML is projectJobRepoYAML with the two lines every
// project layer needs before it applies to a file at all (config.LayerAnchor:
// a real project: and gcp_project: pair). Its own agent block is deliberately
// absent: what this run's auth is comes from the layer's defaults, the case a
// launcher reading its checkout's own resolution alone gets wrong.
const projectJobAnchoredRepoYAML = `version: 1
project: aurora
gcp_project: proj-1234
git:
  provider: github
  base_branch: main
workflows:
  web:
    checkout: clone
    commands:
      build: sh build.sh
      test: sh test.sh
    timeouts: { total: 5m, stage: 2m, verify: 1m, finalize_reserve: 30s }
`

// projectJobProfiledRepoYAML is projectJobAnchoredRepoYAML whose workflow takes
// one of the layer's workflow templates (`profile:`, the layer's own selection;
// job_profile is the published policy's job). A file that names a template
// resolves only over a layer that defines it, which is what makes the carried
// layer the one that decides whether this checkout resolves at all.
const projectJobProfiledRepoYAML = `version: 1
project: aurora
gcp_project: proj-1234
git:
  provider: github
  base_branch: main
workflows:
  web:
    profile: p
    commands:
      build: sh build.sh
      test: sh test.sh
    timeouts: { total: 5m, stage: 2m, verify: 1m, finalize_reserve: 30s }
`

// projectJobProfiledOAuthLayer is projectJobOAuthLayer plus the template
// projectJobProfiledRepoYAML's workflow selects: the copy that applies to the
// checkout is a complete one, so the launcher's own resolution of it succeeds
// and the launch reaches the resolution this test is about.
const projectJobProfiledOAuthLayer = projectJobOAuthLayer + "profiles:\n  p: { checkout: clone }\n"

// TestSharedJobRefusalWhenTheCheckoutCannotBeFound is the arm of
// projectJobAgentAuth that has no checkout to read out of: A3 gives a launch
// outside the repository's checkout the ref's own fugaro.yaml through the
// credentials service (readRepoConfigAtRef), so the document here is the one the
// job decision already read — the memo answers with it, which is what keeps the
// two readers of one launch's document to one audited mint — and a read that
// failed leaves the credential unknown. An unknown credential must refuse the
// launch rather than be read as "no oauth here" (the empty string
// projectJobAccountFor is then handed).
//
// It is the arm the launch path cannot be driven into from a fixture: there, a
// read that failed is refused by the job decision before this gate is reached.
// The test calls the resolution directly, in a directory that is no checkout at
// all (git answers "not a git repository" for --show-toplevel there), with the
// read itself failing.
//
// The words of that refusal are the read's own (serviceReadRefusal, spec.md
// §7), not this gate's: it is the same read the job decision makes, and a
// reader that worded its failure differently would tell the operator about the
// credential when what failed is the read.
//
// Mutation (run, restore): return "", nil for the empty root instead of
// refusing — the launcher reads the empty string as the run's agent.auth, and
// projectJobAccountFor finds no "oauth" in it, so an OAuth run would be launched
// on a shared job that holds no token for it.
func TestSharedJobRefusalWhenTheCheckoutCannotBeFound(t *testing.T) {
	testutil.IsolateGit(t)
	t.Chdir(t.TempDir()) // not a repository: there is no checkout to find

	read := readRepoConfigAtRef
	readRepoConfigAtRef = func(context.Context, *cloudEnv, string, string) ([]byte, error) {
		return nil, errors.New("the credentials service could not be reached")
	}
	t.Cleanup(func() { readRepoConfigAtRef = read })

	e := &cloudEnv{lc: &localcfg.Config{Name: "aurora"}}
	_, err := e.projectJobAgentAuth(context.Background(), &task.Spec{Repo: "acme/app", Ref: "main"})
	if ExitCode(err) != ExitRemoteError {
		t.Fatalf("err = %v, want a remote error: the service could not be reached", err)
	}
	want := "cannot read acme/app's fugaro.yaml at main as yourself: the read that decides the run's job could not be made (the credentials service could not be reached). Run it from acme/app's checkout"
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("a launch whose document cannot be read at the forge:\n got: %v\nwant: %s", err, want)
	}
}
