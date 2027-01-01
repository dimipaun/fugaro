package cli

//fugaro:labels project

// RE3's tests: one command enrols a repository in one step, and
// every one of them is about a step of the converge rather than about the
// command having run.
//
// The fixture is the accounts converge's own world (accounts_add_converge_
// fake_test.go) with a catalog and a checkout: the two converges converge
// through the same three stages and the same database, and what is added here
// is the project's image catalog and a checkout of the repository being
// enrolled — which is where the provider, the workflow list and the base branch
// are read from, and nothing else in the command may invent any of them.
//
// Nothing is asked (docs/no-prompt-policy): the enrolment names what it does
// in one line and does it.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"golang.org/x/oauth2"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/googlecred"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// enrolRigLocal is addRigLocal with the project's image catalog: the image-map
// step has nothing to choose from without one, and image_catalog is where a
// person writes it (D1140).
const enrolRigLocal = `version: 1
name: aurora
gcp_project: proj-1234
region: us-east5
runs_bucket: fugaro-runs-proj-1234
registry: us-east5-docker.pkg.dev/proj-1234/fugaro
build: { service_account: fugaro-build@proj-1234.iam.gserviceaccount.com }
user: test@example.com
base_images: { base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc }
job_shapes:
  standard:
    provider: github
    cpu: 2
    memory: 8Gi
    timeout_class: 6h
    allow_repos:
      - github/owner/repo-a
repos:
  owner/repo-a: { provider: github, github_app_id: "12345", workflows: [web] }
image_catalog:
  entries:
    - name: base
      tags: [node]
      source: { kind: inline, inline: "FROM scratch\n" }
    - name: team
      default: true
      source: { kind: inline, inline: "FROM scratch\n" }
`

// enrolRepo is the repository every test here enrols, enrolEntry the allow-list
// entry that follows from github/, and enrolImageKey the key the
// repository-to-image map holds it under (S3, D3370): provider/owner/name, the
// one spelling of a repository's identity.
const (
	enrolRepo     = "owner/repo-b"
	enrolEntry    = "github/owner/repo-b"
	enrolImageKey = "github/owner/repo-b"
	// enrolWorkflowKey is the workflow_images key of the rig repository's one workflow.
	enrolWorkflowKey = enrolImageKey + "/web"
)

// enrolCheckoutYAML is the repository's own fugaro.yaml, which is where its
// workflow list and its base branch are read from.
const enrolCheckoutYAML = "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  web: { commands: { build: sh build.sh, test: sh test.sh } }\n"

// enrolRigNoCatalogDefault is enrolRig with the catalog's one entry not marked
// as its default: a workflow that names no entry of its own then runs the image
// this project builds for the repository (catalog.SourceRepo) rather than a
// catalog entry, which is the state the image-map step has no mapping to write
// for.
func enrolRigNoCatalogDefault(t *testing.T) *addRig {
	t.Helper()
	return enrolRigOver(t, strings.Replace(enrolRigLocal, "\n      default: true", "", 1))
}

// enrolRig is newAddRigWith over enrolRigLocal, standing in a checkout of
// enrolRepo: the working directory IS that checkout, which is how checkoutRoot
// finds one, and it is where the converge reads the workflows and the base
// branch from.
func enrolRig(t *testing.T) *addRig {
	t.Helper()
	return enrolRigOver(t, enrolRigLocal)
}

func enrolRigOver(t *testing.T, local string) *addRig {
	t.Helper()
	return enrolRigWith(t, local, true)
}

// enrolRigWithoutADefaultBranch is the same world with one thing missing: the
// checkout has no origin/HEAD, origin/main or origin/master ref, so the
// Repository stage has no default branch to read its fugaro.yaml from and skips
// — the state every fixture of this file was in before step 6 was pinned, and
// the one that must not be reported as a finished enrolment.
func enrolRigWithoutADefaultBranch(t *testing.T) *addRig {
	t.Helper()
	return enrolRigWith(t, enrolRigLocal, false)
}

// enrolRigWith is the world both of them stand in: an installation that exists
// (its state object is in the bucket) and a checkout of enrolRepo standing in
// the working directory, which is what makes step 6 more than a line in a plan —
// the Repository stage reads the installation's outputs out of that state and
// converges the checkout's own root.
//
// The state object alone is not enough for that read: the fake terraform has to
// answer it with a state that holds resources, and a root whose state manages
// nothing is refused as an installation that was forgotten
// (installationOutputs). The rig's own script answers every state read with a
// plan, which carries none.
func enrolRigWith(t *testing.T, local string, defaultBranch bool) *addRig {
	t.Helper()
	r := newAddRigWith(t, local)
	r.installationState(t)
	r.script["show -json@installation"] = map[string]any{"stdout": `{"format_version":"1.0","values":{"root_module":{"resources":[{"address":"module.installation.google_project.this"}]}}}`}
	r.script["output@installation"] = map[string]any{"stdout": outputsJSON(t)}
	r.save(t)
	enrolCheckoutAt(t, enrolCheckoutYAML, defaultBranch)
	enrolRecords(t, "base", "team")
	return r
}

// enrolRecords stands a fake runs bucket in for the real one, holding the build
// record of each entry named: the enrolment reads it to learn an image is built.
func enrolRecords(t *testing.T, built ...string) {
	t.Helper()
	gcs := gcpfake.NewGCS(t)
	for _, entry := range built {
		key, err := gcp.CatalogRecordKey(entry)
		if err != nil {
			t.Fatal(err)
		}
		if err := gcs.Bucket(t, "fugaro-runs-proj-1234").Put(t.Context(), key, []byte("{}"), "application/json"); err != nil {
			t.Fatal(err)
		}
	}
	prev := openRecordBucket
	openRecordBucket = func(context.Context, string) (*blobx.Bucket, error) {
		return gcs.Bucket(t, "fugaro-runs-proj-1234"), nil
	}
	t.Cleanup(func() { openRecordBucket = prev })
}

// TestReposAddRefusesAnImageNoBuildHasProduced is issue #5124's last comment: a
// job on a catalog image nobody built fails only in Cloud Run, after the
// converge, so the command names the build first and changes nothing.
func TestReposAddRefusesAnImageNoBuildHasProduced(t *testing.T) {
	r := enrolRig(t)
	enrolRecords(t)
	before := readFileString(t, r.cfg)
	out, _, err := r.enrol(t, enrolRepo, "--no-apply")
	if err == nil || !strings.Contains(err.Error(), "image build team") || !strings.Contains(err.Error(), "nothing was enrolled") {
		t.Fatalf("err = %v, want the refusal naming `image build team`\n%s", err, out)
	}
	if readFileString(t, r.cfg) != before {
		t.Error("the refused run wrote the config")
	}
}

// enrolLanded commits the gcp_project line the Repository stage wrote into this
// checkout and moves the remote-tracking ref onto it, as pushing the edit and
// fetching would: the stage reads the working tree's fugaro.yaml and refuses one
// that is not the default branch's (resolveRepoTarget), so the second run of a
// fixture is a run over a checkout whose onboarding is merged. What it is not is
// a fixture detail: the engine leaves the anchor in the working tree of the run
// that onboarded the repository, and its own words are "review it with git diff
// and commit it like any change".
func enrolLanded(t *testing.T) {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	// A converge writes nothing in the checkout any more (U9b: the anchor is
	// `fugaro project repos add`'s, and the repository stage stopped calling
	// it), so a run that only converged leaves `fugaro.yaml` the default
	// branch's already and there is nothing to land. A run that really wrote the
	// line — `repos add`'s — still takes this commit.
	if dirty := testutil.Git(t, dir, "status", "--porcelain", "--", "fugaro.yaml"); dirty != "" {
		testutil.Git(t, dir, "add", "fugaro.yaml")
		testutil.Git(t, dir, "commit", "-q", "-m", "the anchor the enrolment wrote")
	}
	testutil.Git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
}

// enrolCheckoutFile is the fugaro.yaml of the checkout this run stands in. It is
// where the Repository stage's anchor lands, which is the one write in the whole
// of step 6 that a test can read back: nothing else of the checkout's root is on
// this machine.
func enrolCheckoutFile(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "fugaro.yaml")
}

// enrolCheckout makes the working directory a checkout of enrolRepo with yaml
// as its fugaro.yaml and the origin remote that says which repository it is.
func enrolCheckout(t *testing.T, yaml string) string {
	t.Helper()
	return enrolCheckoutAt(t, yaml, true)
}

// enrolCheckoutAt is enrolCheckout with the remote-tracking ref the Repository
// stage reads its default branch through, for the fixtures that are about a
// checkout without one.
func enrolCheckoutAt(t *testing.T, yaml string, defaultBranch bool) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "checkout-b")
	gitCheckout(t, dir, yaml)
	testutil.Git(t, dir, "remote", "add", "origin", "https://github.com/owner/repo-b.git")
	testutil.Git(t, dir, "add", "fugaro.yaml")
	testutil.Git(t, dir, "commit", "-q", "-m", "fugaro.yaml")
	if defaultBranch {
		// The ref the repository stage reads the default branch's fugaro.yaml
		// through (defaultBranchRef): origin/main at the commit that carries
		// the file, which is what a checkout of a repository whose default
		// branch is main has once it has fetched.
		testutil.Git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	}
	t.Chdir(dir)
	return dir
}

// enrol runs the command the way the OWNER does — a real terminal on both
// streams — and returns what it printed. It is the owner's run and not a
// scripted one because the command has no other shape (D2403): `--yes` is
// gone, and a fixture that answered with a flag would be testing a door this
// command does not have.
func (r *addRig) enrol(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	ownerAtTheTerminal(t)
	return executeOwnerStdin(t, "aurora\n", append([]string{"project", "repos", "add"}, args...)...)
}

// enrolOwnerAt is enrol for the runs that have already put the session at a
// terminal of their own — the ones about a refusal that comes before it.
func (r *addRig) enrolOwnerAt(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	return executeOwnerStdin(t, "aurora\n", append([]string{"project", "repos", "add"}, args...)...)
}

// planStep is the plan's own numbered line, by the number it opens with: an
// assertion about a step is an assertion about that step's own line.
func planStep(t *testing.T, plan string, n int) string {
	t.Helper()
	tag := fmt.Sprintf("\n  %d. ", n)
	i := strings.Index(plan, tag)
	if i < 0 {
		t.Fatalf("the plan has no step %d:\n%s", n, plan)
	}
	rest := plan[i+1:]
	if j := strings.Index(rest, "\n"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

// TestReposAddPrintsTheSixStepsInOrder is D2400: the six steps are printed as a
// numbered list, each with the value this run resolved for it, before anything
// is written and before the one question — and the build this command does NOT
// do is named at the end of that list.
func TestReposAddPrintsTheSixStepsInOrder(t *testing.T) {
	r := enrolRig(t)
	out, errOut, err := r.enrol(t, enrolRepo)
	if err != nil {
		t.Fatalf("project repos add %s: %v\nstdout:\n%s\nstderr:\n%s", enrolRepo, err, out, errOut)
	}
	conf := strings.Index(out, enrolNoteLine)
	if conf < 0 {
		t.Fatalf("the enrolment was not named before its writes:\n%s", out)
	}
	plan := out[:conf]
	for i, want := range []string{
		"the repository's own fugaro.yaml: read for its workflows ([web])",
		"project config: writes repos." + enrolRepo + ": ",
		"project config: left out: [web] run the default entry team, which needs no key",
		"allow-list: allow_repos:",
		"publish: the policy node " + projectpolicy.PathShared(),
		"job: the repository's job set and its roles/run.invoker grant",
	} {
		if got := planStep(t, plan, i+1); !strings.Contains(got, want) {
			t.Errorf("the plan's step %d is %q, and it has to carry %q", i+1, got, want)
		}
	}
	// The build is the seventh thing said, and it is not one of the six the
	// question covers.
	build := strings.Index(out, "the first image build is not part of this")
	if build < 0 {
		t.Fatalf("the plan does not name the first image build as the one thing it does not do:\n%s", out)
	}
	if !strings.Contains(out[build:], "fugaro image build <entry>") {
		t.Errorf("the plan names the build and not the command that makes it:\n%s", out[build:])
	}
	if build > conf {
		t.Errorf("the enrolment was named before the list named the build it does not cover:\n%s", out)
	}
}

// TestReposAddRefusesWithTheFixingCommand is D2401: what the command cannot
// read is refused before anything is written — and before the plan is shown and
// the question asked — with a sentence naming the one command that supplies it.
func TestReposAddRefusesWithTheFixingCommand(t *testing.T) {
	t.Run("no checkout", func(t *testing.T) {
		// The config already lists the repository and the working directory is
		// not a checkout of it: the provider and the workflow list could be read
		// from the config, but the base branch and the job's own deployment
		// cannot, and D2401 refuses rather than converging half a repository.
		r := enrolRigOver(t, enrolledRigLocal())
		t.Chdir(t.TempDir())
		ownerAtTheTerminal(t)
		before := readFileString(t, r.cfg)
		out, _, err := r.enrolOwnerAt(t, enrolRepo)
		if err == nil || !strings.Contains(err.Error(), "--allow-list-only") {
			t.Fatalf("project repos add %s without a checkout: err = %v, want the refusal that names --allow-list-only\nstdout:\n%s", enrolRepo, err, out)
		}
		if strings.Contains(out, enrolNoteLine) {
			t.Errorf("the refused run planned the enrolment:\n%s", out)
		}
		if got := readFileString(t, r.cfg); got != before {
			t.Errorf("the refused run wrote the local config:\n%s", got)
		}
	})

	t.Run("a fugaro.yaml naming no workflow", func(t *testing.T) {
		r := newAddRigWith(t, enrolRigLocal)
		enrolCheckout(t, "version: 1\nproject: aurora\ngit: { provider: github }\n")
		out, _, err := r.enrol(t, enrolRepo)
		if err == nil || !strings.Contains(err.Error(), "workflow list") {
			t.Fatalf("err = %v, want the refusal that names the workflow list\nstdout:\n%s", err, out)
		}
		if !strings.Contains(err.Error(), "--allow-list-only") {
			t.Errorf("the refusal names no way forward: %v", err)
		}
	})

	t.Run("an image_name the catalog does not hold", func(t *testing.T) {
		r := newAddRigWith(t, enrolRigLocal)
		enrolCheckout(t, "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  web: { image_name: nosuch, commands: { build: sh build.sh, test: sh test.sh } }\n")
		out, _, err := r.enrol(t, enrolRepo)
		if err == nil || !strings.Contains(err.Error(), "cannot read the image web's job runs") {
			t.Fatalf("err = %v, want the refusal of the unresolved image\nstdout:\n%s", err, out)
		}
		// The entry is the repository's own, so the catalog's door is the one
		// named and not the map's.
		if !strings.Contains(err.Error(), "fugaro image add <entry>") {
			t.Errorf("the refusal does not name the command that supplies the entry: %v", err)
		}
	})

	t.Run("no GitHub App id to read", func(t *testing.T) {
		// The project's only other repository is a Bitbucket one, so there is no
		// App ID anywhere in it to onboard a GitHub repository with.
		local := strings.Replace(enrolRigLocal,
			`  owner/repo-a: { provider: github, github_app_id: "12345", workflows: [web] }`,
			`  owner/repo-a: { provider: bitbucket, workflows: [web] }`, 1)
		local = strings.Replace(local, "- github/owner/repo-a", "- bitbucket/owner/repo-a", 1)
		r := enrolRigOver(t, local)
		enrolRecords(t, "base", "team")
		out, _, err := r.enrol(t, enrolRepo)
		if err == nil || !strings.Contains(err.Error(), "GitHub App ID") {
			t.Fatalf("err = %v, want the refusal that names the App ID\nstdout:\n%s", err, out)
		}
		if !strings.Contains(err.Error(), "fugaro settings set repos."+enrolRepo+".github_app_id") {
			t.Errorf("the refusal does not name the command that supplies the App ID: %v", err)
		}
	})
}

func TestReposAddReadsTheRepositorysOwnGitHubAppID(t *testing.T) {
	// The refusal's fix line writes repos.<repo>.github_app_id; running the
	// command again must then read it, with no other GitHub repository to borrow from.
	local := strings.Replace(enrolRigLocal,
		`  owner/repo-a: { provider: github, github_app_id: "12345", workflows: [web] }`,
		`  owner/repo-a: { provider: bitbucket, workflows: [web] }`+"\n"+
			`  `+enrolRepo+`: { provider: github, github_app_id: "67890" }`, 1)
	local = strings.Replace(local, "- github/owner/repo-a", "- bitbucket/owner/repo-a", 1)
	r := enrolRigOver(t, local)
	enrolRecords(t, "base", "team")
	out, _, err := r.enrol(t, enrolRepo)
	if err != nil && strings.Contains(err.Error(), "GitHub App ID") {
		t.Fatalf("the repository's own github_app_id was not read: %v\nstdout:\n%s", err, out)
	}
}

// TestReposAddConvergesTheRepositoryRoot is step 6 where it is real: the plan's
// last step is the repository's job set and its roles/run.invoker grant, the
// stage that deploys them is `fugaro update`'s Repository stage, and what says
// the stage applied rather than stood aside is the anchor it writes into the
// checkout once the engine has converged it — the one write of that step that
// lands on this machine.
func TestReposAddConvergesTheRepositoryRoot(t *testing.T) {
	r := enrolRig(t)
	if strings.Contains(readFileString(t, enrolCheckoutFile(t)), "gcp_project") {
		t.Fatalf("the fixture's checkout already carries the anchor:\n%s", readFileString(t, enrolCheckoutFile(t)))
	}
	out, errOut, err := r.enrol(t, enrolRepo)
	if err != nil {
		t.Fatalf("project repos add %s: %v\nstdout:\n%s\nstderr:\n%s", enrolRepo, err, out, errOut)
	}
	// With no Vertex record the repository has no root of its own (#6672).
	if !strings.Contains(out, "with no repository-level Terraform: it runs on the project's shared jobs") {
		t.Errorf("the report does not say the repository stage enrolled it on the shared jobs:\n%s", out)
	}
	if got := readFileString(t, enrolCheckoutFile(t)); !strings.Contains(got, "gcp_project: proj-1234") {
		t.Errorf("the repository stage did not write the checkout's anchor, so its engine never converged the root:\n%s", got)
	}
}

// TestReposAddDoesNotReportAnEnrolmentTheRepositoryStageSkipped: the command's
// answer is `fugaro run --repo … is ready`, and that claim is step 6's — the
// repository's job set and its roles/run.invoker grant, which only the
// Repository stage deploys. A stage that neither applied nor found the work
// already done leaves the repository on the allow-list, in this machine's
// config and with no job of its own, and a run that answered "ready" over it
// would be read by the operator and found out at the first `fugaro run --repo`.
//
// The stage's own fix is what the refusal carries, and it is the stage's to
// write: a checkout with no default branch to read says which fetch it wants.
// What this adds is where the run picks up — every step before it has landed.
func TestReposAddDoesNotReportAnEnrolmentTheRepositoryStageSkipped(t *testing.T) {
	r := enrolRigWithoutADefaultBranch(t)
	// The entry the config is asserted to hold below is the run's own step 2 and
	// not the fixture's: a fixture that carried it already would pass that
	// assertion without the run having written anything.
	before := readFileString(t, r.cfg)
	if strings.Contains(before, enrolRepo) {
		t.Fatalf("the fixture's config already lists %s:\n%s", enrolRepo, before)
	}
	out, _, err := r.enrol(t, enrolRepo)
	if err == nil {
		t.Fatalf("project repos add %s over a checkout with no default branch reported success:\n%s", enrolRepo, out)
	}
	text := ErrorText(err)
	// The stage's own sentence, which is the fix.
	if !strings.Contains(text, "run git fetch origin, then rerun fugaro setup --repo") {
		t.Errorf("the refusal does not carry the stage's own fix:\n%s", text)
	}
	// And where to pick up, with the work that is already done.
	if !strings.Contains(text, "resumes at the repository step") || !strings.Contains(text, "already written") {
		t.Errorf("the refusal does not say that a rerun resumes at the repository step:\n%s", text)
	}
	// The claim it may not make, and the step it would have claimed.
	if strings.Contains(out, "fugaro run --repo") {
		t.Errorf("the run answered that the repository is ready:\n%s", out)
	}
	if strings.Contains(readFileString(t, enrolCheckoutFile(t)), "gcp_project") {
		t.Errorf("the skipped stage wrote the checkout's anchor:\n%s", readFileString(t, enrolCheckoutFile(t)))
	}
	// Steps 1 to 4 did land before it, and they are what a rerun resumes from:
	// the local config and the published list are not rolled back.
	if got, ok := r.addLocal(t).Repos[enrolRepo]; !ok || got.Provider != "github" {
		t.Errorf("repos.%s = %v (present %v), want the entry step 2 wrote", enrolRepo, got, ok)
	}
	if p := r.policy(t); !slices.Contains(p.AllowRepos, enrolEntry) {
		t.Errorf("allow_repos = %v, want %s from step 4", p.AllowRepos, enrolEntry)
	}
}

// TestReposAddGuardsHoldOnTheConvergePath is the default path's own guards: the
// converge asks the same questions `repos add` asked before it converged — the
// access gate, the ownership of the database, the deployed rules — and every one
// of them lands before the plan is printed and before the one question, so a
// refused run writes nothing and asks nothing.
func TestReposAddGuardsHoldOnTheConvergePath(t *testing.T) {
	for _, tc := range []struct {
		what  string
		world func(t *testing.T, r *addRig)
		want  []string
	}{
		{
			what: "an all-repos admin at the terminal",
			world: func(t *testing.T, r *addRig) {
				accessAs(t, r.db, accessAdminAddr,
					userStored(t, accessMember(t, accessAdminAddr), accesslib.RoleAdmin, "all-repos"))
			},
			want: []string{"nothing was enrolled", "admin at project scope", "(user:admin@example.com) hold admin at all-repos"},
		},
		{
			what:  "another installation's database",
			world: func(t *testing.T, r *addRig) { r.db.Set(budget.PathMark, birchMark()) },
			want:  []string{"nothing was enrolled", "one Firebase project serves one installation"},
		},
		{
			what:  "a database with no mark at all",
			world: func(t *testing.T, r *addRig) { r.db.Set(budget.PathMark, nil) },
			want:  []string{"nothing was enrolled", "no Fugaro mark"},
		},
		{
			what:  "a deployment whose rules carry no marker",
			world: func(t *testing.T, r *addRig) { r.db.Set(projectpolicy.PathRulesMarker(), nil) },
			want:  []string{"carry no policy marker", "run 'fugaro update'"},
		},
	} {
		t.Run(tc.what, func(t *testing.T) {
			r := enrolRig(t)
			tc.world(t, r)
			beforeCfg, beforeNode := readFileString(t, r.cfg), r.nodeText(t)
			out, _, err := r.enrol(t, enrolRepo)
			if err == nil {
				t.Fatalf("project repos add %s with %s was allowed:\n%s", enrolRepo, tc.what, out)
			}
			if got := ExitCode(err); got != ExitUserError {
				t.Fatalf("exit %d, want %d — a refusal, not a failure: %v", got, ExitUserError, err)
			}
			text := ErrorText(err)
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Errorf("the refusal of %s does not say %q:\n%s", tc.what, want, text)
				}
			}
			// Nothing was written and nothing was asked: the guard is above the
			// plan, so the operator never read a plan of steps that were not
			// going to happen either.
			if got := readFileString(t, r.cfg); got != beforeCfg {
				t.Errorf("the refused run wrote this machine's config:\n--- before\n%s\n--- after\n%s", beforeCfg, got)
			}
			if got := r.nodeText(t); got != beforeNode {
				t.Errorf("the refused run rewrote the published node:\n--- before\n%s\n--- after\n%s", beforeNode, got)
			}
			if strings.Contains(out, enrolNoteLine) {
				t.Errorf("the refused run named the enrolment:\n%s", out)
			}
			if strings.Contains(out, "1. the repository's own fugaro.yaml:") {
				t.Errorf("the refused run printed the plan it was never going to run:\n%s", out)
			}
		})
	}
}

// TestReposAddIsIdempotentOverACompletedEnrolment is D2402's first reading: a
// repository already enrolled converges to the same state, so a second run
// writes nothing and says so — with the sentence `runProjectReposEdit` already
// prints for an entry the list holds, because the two paths are one group.
func TestReposAddIsIdempotentOverACompletedEnrolment(t *testing.T) {
	r := enrolRig(t)
	// The workflow pins its entry: a key the launch resolves anyway (the catalog default) is
	// dropped by the next update (followups-44 K1), which is not an enrolment gone incomplete.
	enrolCheckout(t, strings.Replace(enrolCheckoutYAML, "web: {", "web: { image_name: team,", 1))
	if _, _, err := r.enrol(t, enrolRepo); err != nil {
		t.Fatal(err)
	}
	// The checkout as the first run left it is a checkout with an uncommitted
	// edit, and a second run over that is refused by the Repository stage before
	// it reaches any of the sentences below: landing the anchor is the operator's
	// own step between the two runs.
	enrolLanded(t)
	before, node := r.addLocal(t), r.nodeText(t)
	asked := len(r.db.Requests())

	out, errOut, err := r.enrol(t, enrolRepo)
	if err != nil {
		t.Fatalf("the second run: %v\nstdout:\n%s\nstderr:\n%s", err, out, errOut)
	}
	if !strings.Contains(out, enrolEntry+" is already on the allow-list; nothing changed") {
		t.Errorf("the second run does not print the sentence the allow-list's own editor prints for that state:\n%s", out)
	}
	for _, want := range []string{"already repos." + enrolRepo, "already workflow_images for [web]", "is already as this enrolment wants it"} {
		if !strings.Contains(out, want) {
			t.Errorf("the second run's answer does not say %q:\n%s", want, out)
		}
	}
	// The three documents this command writes, and nothing else in the file: a
	// stage records its own work in it (the policy stage's generation), and that
	// record is the stage's and not this command's step.
	after := r.addLocal(t)
	if !reflect.DeepEqual(after.Repos, before.Repos) {
		t.Errorf("the second run changed the repos: block:\n--- before\n%+v\n--- after\n%+v", before.Repos, after.Repos)
	}
	if !reflect.DeepEqual(after.WorkflowImages, before.WorkflowImages) {
		t.Errorf("the second run changed the workflow_images: block:\n--- before\n%+v\n--- after\n%+v", before.WorkflowImages, after.WorkflowImages)
	}
	if after.ImageMap != nil {
		t.Errorf("the second run left an image_map: block in this machine's config: %+v", after.ImageMap)
	}
	if !reflect.DeepEqual(after.JobShapes, before.JobShapes) {
		t.Errorf("the second run changed the allow_repos the profiles carry:\n--- before\n%+v\n--- after\n%+v", before.JobShapes, after.JobShapes)
	}
	if got := r.nodeText(t); got != node {
		t.Errorf("the second run rewrote the published node:\n--- before\n%s\n--- after\n%s", node, got)
	}
	// No writer reached the published policy node: that is what the sentence
	// above claims, and it is the half a byte comparison alone cannot make (a
	// write of the same bytes leaves none). What the second run does write is
	// step 6's, which is `fugaro update`'s own Repository stage and deploys the
	// repository's job set again — the credential nodes on that path are the
	// stage's, and the enrolment is not what put them there.
	for _, req := range r.db.Requests()[asked:] {
		if req.Method != http.MethodGet && strings.Contains(req.Path, "/config/policy/") {
			t.Errorf("%s %s reached the published policy over an enrolment that is already complete: the run has nothing to write there", req.Method, req.Path)
		}
	}
}

// TestReposAddConvergesAHalfDoneEnrolment is D2402's second reading, and the
// state the owner actually has: a repository this machine's config holds and
// the published list does not. The run converges the missing steps rather than
// refusing the revision as already done.
func TestReposAddConvergesAHalfDoneEnrolment(t *testing.T) {
	r := enrolRigOver(t, enrolledRigLocal())
	if slices.Contains(r.policy(t).AllowRepos, enrolEntry) {
		t.Fatalf("the fixture is not half-done: the allow-list already admits %s", enrolEntry)
	}
	out, errOut, err := r.enrol(t, enrolRepo)
	if err != nil {
		t.Fatalf("project repos add %s: %v\nstdout:\n%s\nstderr:\n%s", enrolRepo, err, out, errOut)
	}
	if p := r.policy(t); !slices.Contains(p.AllowRepos, enrolEntry) {
		t.Errorf("allow_repos = %v: the half-done enrolment did not converge", p.AllowRepos)
	}
	if got := r.addLocal(t).WorkflowImages; len(got) != 0 {
		t.Errorf("workflow_images = %v, want no key for the default entry", got)
	}
	// The entry that was already there is answered as already done and the step
	// that was missing as written: one run, both readings.
	if !strings.Contains(out, "already repos."+enrolRepo) {
		t.Errorf("the run does not say the entry was already what the enrolment wants:\n%s", out)
	}
	if p := r.policy(t); !slices.Contains(p.AllowRepos, "github/owner/repo-a") {
		t.Errorf("allow_repos = %v: the entry that was already there was dropped", p.AllowRepos)
	}
}

// TestReposAddPublishesOverTheGenerationItsAllowListWriteLanded is the state
// every installation is in once it has published anything: this machine's config
// records the generation its policy keys were written from (D854), and that is
// the generation the node is at. Step 4 writes the node, which moves it, so the
// stages of steps 5 and 6 have to be handed the config as step 4 left it: a
// config read before that write states a generation the node has moved past, and
// the policy stage answers that with D854's re-seed — writing the node's values
// into the file, over the two local steps that just landed, instead of
// publishing.
func TestReposAddPublishesOverTheGenerationItsAllowListWriteLanded(t *testing.T) {
	r := enrolRig(t)
	gen := enrolNodeGeneration(t, r)
	enrolRecordGeneration(t, r, gen)
	out, errOut, err := r.enrol(t, enrolRepo)
	if err != nil {
		t.Fatalf("project repos add %s over a config that records its policy generation: %v\nstdout:\n%s\nstderr:\n%s", enrolRepo, err, out, errOut)
	}
	if strings.Contains(out, "re-seeded") {
		t.Errorf("the run re-seeded this machine's config from the node rather than publishing:\n%s", out)
	}
	after := r.addLocal(t)
	// The two local steps are the ones a re-seed takes away with it: it writes
	// the node's values into the file, and the node carries neither a repos entry
	// for this repository nor a repo-to-image map.
	if len(after.WorkflowImages) != 0 {
		t.Errorf("workflow_images = %v, want no key for the default entry", after.WorkflowImages)
	}
	if _, ok := after.Repos[enrolRepo]; !ok {
		t.Errorf("repos has no entry for %s after the run: %v", enrolRepo, after.Repos)
	}
	// The file and the node agree at the end of the run, which is the invariant
	// the generation record exists for: a file left naming the generation from
	// before this command's own write refuses the operator's next edit.
	if want := enrolNodeGeneration(t, r); after.PolicyGeneration != want {
		t.Errorf("policy_generation = %q, want the generation the node is at (%q)", after.PolicyGeneration, want)
	}
}

// enrolNodeGeneration is the generation the published node is at, read the way
// the command reads it: the ETag of the document at the shared path.
func enrolNodeGeneration(t *testing.T, r *addRig) string {
	t.Helper()
	db, err := newBudgetClient(t.Context(), r.db.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	etag, found, _, err := readPolicyNode(t.Context(), db, r.addLocal(t))
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatalf("no policy node at %s", projectpolicy.PathShared())
	}
	return etag
}

// enrolRecordGeneration writes gen into the local config as its recorded
// policy_generation, which is the record every publish and every allow-list edit
// leaves behind (putAllowRepos, D854).
func enrolRecordGeneration(t *testing.T, r *addRig, gen string) {
	t.Helper()
	out, err := yamledit.SetScalar([]byte(readFileString(t, r.cfg)), []string{"policy_generation"}, gen)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.cfg, out, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestReposAddMergesThePublishedWorkflowImages: the enrolment adds its own key
// to this config, and the publish sets it beside the ones the node has.
func TestReposAddMergesThePublishedWorkflowImages(t *testing.T) {
	r := enrolRig(t)
	// Pinned, so there is a key to merge: a workflow on the default writes none.
	enrolCheckout(t, strings.Replace(enrolCheckoutYAML, "web: {", "web: { image_name: team,", 1))
	node := addPolicyNode()
	node["workflow_images"] = policyMapBlockOn(t, projectpolicy.WorkflowImages{"github/owner/repo-a/web": "base"})
	r.db.Set(projectpolicy.PathShared(), node)

	if _, _, err := r.enrol(t, enrolRepo); err != nil {
		t.Fatal(err)
	}
	m := r.addLocal(t).WorkflowImages
	if len(m) != 1 || m[enrolWorkflowKey] != "team" {
		t.Errorf("workflow_images = %v, want this repository's mapping alone", m)
	}
	if got := r.policy(t).WorkflowImages; got["github/owner/repo-a/web"] != "base" || got[enrolWorkflowKey] != "team" {
		t.Errorf("the published workflow_images = %v: the other repository's mapping was lost or this one's not carried", got)
	}
}

// TestReposAddWritesWorkflowImagesNotRepoImages is D4271: one workflow_images
// key per workflow under its provider, and neither repo_images nor image_map,
// even where the project still serves the legacy map. --no-apply keeps the
// policy stage, which migrates that map itself, out of the file.
func TestReposAddWritesWorkflowImagesNotRepoImages(t *testing.T) {
	r := enrolRig(t)
	node := addPolicyNode()
	node["image_map"] = policyMapBlockOn(t, projectpolicy.ImageMap{"owner/repo-a": "base"})
	r.db.Set(projectpolicy.PathShared(), node)

	out, _, err := r.enrol(t, enrolRepo, "--no-apply")
	if err != nil {
		t.Fatal(err)
	}
	if got := readFileString(t, r.cfg); strings.Contains(got, "repo_images") || strings.Contains(got, "image_map") {
		t.Errorf("the run wrote a repository map into this machine's project config:\n%s", got)
	}
	after := r.addLocal(t)
	if after.RepoImages != nil || after.ImageMap != nil {
		t.Errorf("repo_images=%v image_map=%v, want none", after.RepoImages, after.ImageMap)
	}
	if got := after.WorkflowImages[enrolWorkflowKey]; got != "team" {
		t.Errorf("workflow_images = %v, want %s = team", after.WorkflowImages, enrolWorkflowKey)
	}
	if strings.Contains(out, "repo_images") {
		t.Errorf("the plan or report names repo_images:\n%s", out)
	}
}

// TestReposAddKeepsAnEmptyRepoImagesEmpty is D4271's other half: a project
// that states repo_images as empty keeps it empty.
func TestReposAddKeepsAnEmptyRepoImagesEmpty(t *testing.T) {
	r := enrolRigOver(t, enrolRigLocal+"repo_images: {}\n")
	if r.addLocal(t).RepoImages == nil {
		t.Fatal("the fixture does not state an empty repo_images")
	}
	if _, _, err := r.enrol(t, enrolRepo); err != nil {
		t.Fatal(err)
	}
	after := r.addLocal(t)
	if len(after.RepoImages) != 0 {
		t.Errorf("repo_images = %v, want it empty", after.RepoImages)
	}
	if len(after.WorkflowImages) != 0 {
		t.Errorf("workflow_images = %v, want no key for the default entry", after.WorkflowImages)
	}
}

// TestReposAddLeavesAFileThatNamesNoMapAlone: a project already serving this
// workflow's mapping has nothing to write, and the node's map is not copied
// into a file that names none (D1906).
func TestReposAddLeavesAFileThatNamesNoMapAlone(t *testing.T) {
	r := enrolRig(t)
	node := addPolicyNode()
	node["workflow_images"] = policyMapBlockOn(t, projectpolicy.WorkflowImages{enrolWorkflowKey: "team"})
	r.db.Set(projectpolicy.PathShared(), node)

	out, _, err := r.enrol(t, enrolRepo, "--no-apply")
	if err != nil {
		t.Fatal(err)
	}
	if got := readFileString(t, r.cfg); strings.Contains(got, "workflow_images") {
		t.Errorf("the run wrote the published node's map into a config that named none:\n%s", got)
	}
	if want := "already workflow_images for [web]"; !strings.Contains(out, want) {
		t.Errorf("the plan does not report the mapping the project already serves (%q):\n%s", want, out)
	}
}

// TestReposAddWritesNoMapWhenNoCatalogEntryChoseTheImage is the finding the S3
// review left: the migration rides the write that adds a key and never starts a
// write of its own. A repository whose job runs no catalog entry has no mapping
// to write, so a file that names no map keeps naming none even while the project
// still serves the legacy member — the migration would otherwise copy the node's
// whole map into this machine's file, which is exactly the D1906 trap
// TestReposAddLeavesAFileThatNamesNoMapAlone pins for a node already serving
// repo_images.
//
// --no-apply is what makes the step's own write the only one: the policy stage
// migrates the effective map into this file too (R14), so a run that reaches the
// stages hides the difference this test is about.
func TestReposAddWritesNoMapWhenNoCatalogEntryChoseTheImage(t *testing.T) {
	// The project's catalog marks no default and the checkout's workflow names
	// no entry of its own, so the job runs the image this project builds for the
	// repository: step 3 has nothing to map.
	r := enrolRigNoCatalogDefault(t)
	// The node holds the project's map in the old form, as an installation that
	// has not run this release's `update` does.
	node := addPolicyNode()
	node["image_map"] = policyMapBlockOn(t, projectpolicy.ImageMap{"owner/repo-a": "base"})
	r.db.Set(projectpolicy.PathShared(), node)

	out, _, err := r.enrol(t, enrolRepo, "--no-apply")
	if err != nil {
		t.Fatal(err)
	}
	if want := "left out: no workflow runs an entry but the base one"; !strings.Contains(out, want) {
		t.Errorf("the plan does not report the image step as left out (%q):\n%s", want, out)
	}
	if got := readFileString(t, r.cfg); strings.Contains(got, "repo_images") || strings.Contains(got, "image_map") || strings.Contains(got, "workflow_images") {
		t.Errorf("the run wrote a map into a config that named none:\n%s", got)
	}
	if after := r.addLocal(t); after.RepoImages != nil || after.ImageMap != nil {
		t.Errorf("this machine's project config names a map after a run with nothing to write: repo_images=%v image_map=%v", after.RepoImages, after.ImageMap)
	}
}

// TestReposAddWritesNoKeyForAWorkflowOnTheBaseEntry: update drops a key naming
// the base entry, so the enrolment writes none rather than have it undone.
func TestReposAddWritesNoKeyForAWorkflowOnTheBaseEntry(t *testing.T) {
	local := strings.Replace(enrolRigLocal, "    - name: team\n      default: true\n", "    - name: team\n", 1)
	local = strings.Replace(local, "    - name: base\n", "    - name: base\n      default: true\n", 1)
	r := enrolRigOver(t, local)
	out, _, err := r.enrol(t, enrolRepo, "--no-apply")
	if err != nil {
		t.Fatal(err)
	}
	if got := readFileString(t, r.cfg); strings.Contains(got, "workflow_images") {
		t.Errorf("the run wrote a key for a workflow on the base entry:\n%s", got)
	}
	if want := "left out: no workflow runs an entry but the base one"; !strings.Contains(out, want) {
		t.Errorf("the plan does not say %q:\n%s", want, out)
	}
}

// TestReposAddWritesNoKeyForTheMarkedDefault: a workflow that runs the entry the
// catalog and the published node both mark as default needs no key, because the
// launch resolves it anyway.
//
// Mutation (run, restore): drop the workflowKeyRedundant test in reposEnrolmentImage.
func TestReposAddWritesNoKeyForTheMarkedDefault(t *testing.T) {
	r := enrolRig(t)
	node := addPolicyNode()
	node["image_catalog"] = map[string]any{"entries": []any{
		map[string]any{"name": "base", "tags": []string{"node"}, "source": map[string]any{"kind": "inline", "inline": "FROM scratch\n"}},
		map[string]any{"name": "team", "default": true, "source": map[string]any{"kind": "inline", "inline": "FROM scratch\n"}},
	}}
	r.db.Set(projectpolicy.PathShared(), node)
	out, _, err := r.enrol(t, enrolRepo, "--no-apply")
	if err != nil {
		t.Fatal(err)
	}
	if want := "left out: [web] run the default entry team, which needs no key"; !strings.Contains(out, want) {
		t.Errorf("the plan does not say %q:\n%s", want, out)
	}
	if got := readFileString(t, r.cfg); strings.Contains(got, "workflow_images") {
		t.Errorf("the run wrote a key for a workflow on the marked default:\n%s", got)
	}
}

// TestReposAddAllowListOnlyWritesOnlyTheList is D2404: the behaviour the
// command had before it converged survives as one flag, because a pattern has
// no checkout, no fugaro.yaml and no image to converge — and it asks nothing.
func TestReposAddAllowListOnlyWritesOnlyTheList(t *testing.T) {
	r := newAddRigWith(t, enrolledRigLocal())
	noTerminal(t)
	before := readFileString(t, r.cfg)
	out, errOut, err := executeOwnerStdin(t, "", "project", "repos", "add", enrolRepo, "--allow-list-only")
	if err != nil {
		t.Fatalf("project repos add --allow-list-only: %v\nstdout:\n%s\nstderr:\n%s", err, out, errOut)
	}
	if got := readFileString(t, r.cfg); got != before {
		t.Errorf("--allow-list-only wrote the local config:\n--- before\n%s\n--- after\n%s", before, got)
	}
	if p := r.policy(t); !slices.Contains(p.AllowRepos, enrolEntry) {
		t.Errorf("allow_repos = %v, want %s on it", p.AllowRepos, enrolEntry)
	}
	if strings.Contains(out, enrolNoteLine) || strings.Contains(out, "the first image build is not part of this") {
		t.Errorf("--allow-list-only ran the converge's plan:\n%s", out)
	}
	// And the wildcard, which has no converge at all, is reachable through it.
	if _, _, err := executeOwnerStdin(t, "", "project", "repos", "add", "*", "--allow-list-only"); err != nil {
		t.Fatalf("project repos add * --allow-list-only: %v", err)
	}
	if p := r.policy(t); !slices.Contains(p.AllowRepos, "*") {
		t.Errorf("allow_repos = %v, want * on it", p.AllowRepos)
	}
}

// TestReposAddRefusesStar is D2404's other half: `*` is the allow-list's own
// entry for every repository and not a repository, so there is no provider, no
// checkout, no workflow list and no image to converge — and the flag that
// writes exactly that wide list is named.
func TestReposAddRefusesStar(t *testing.T) {
	r := enrolRig(t)
	before := readFileString(t, r.cfg)
	out, _, err := r.enrol(t, "*")
	if err == nil || !strings.Contains(err.Error(), "--allow-list-only") {
		t.Fatalf("project repos add *: err = %v, want the refusal that names --allow-list-only\nstdout:\n%s", err, out)
	}
	if strings.Contains(out, enrolNoteLine) {
		t.Errorf("the refused run planned the enrolment:\n%s", out)
	}
	if got := readFileString(t, r.cfg); got != before {
		t.Errorf("the refused run wrote the local config:\n%s", got)
	}
}

// TestReposAddHasNoYesFlag is D2403: `--yes` was removed by the no-prompt
// policy's T11 and stays gone; there is no question left for it to answer.
func TestReposAddHasNoYesFlag(t *testing.T) {
	cmd, _, err := NewRootCmd().Find([]string{"project", "repos", "add"})
	if err != nil {
		t.Fatal(err)
	}
	if f := cmd.Flags().Lookup("yes"); f != nil {
		t.Errorf("`project repos add` registers --yes again: %s", f.Usage)
	}
	f := cmd.Flags().Lookup("allow-list-only")
	if f == nil {
		t.Fatal("`project repos add` registers no --allow-list-only")
	}
	if !strings.Contains(f.Usage, "allow-list") {
		t.Errorf("--allow-list-only's own text does not say what it writes: %q", f.Usage)
	}
}

// enrolNoteLine opens the line that names the enrolment before its writes: said,
// never asked (docs/no-prompt-policy).
const enrolNoteLine = "note: nothing is asked; the steps above run now"

// enrolNoStdin is the run's input: a read of it fails the test, which is how
// "asks nothing" is measured rather than inferred from the output.
type enrolNoStdin struct{ t *testing.T }

func (r enrolNoStdin) Read([]byte) (int, error) {
	r.t.Error("project repos add read its stdin")
	return 0, io.EOF
}

// enrolAsksNothing runs the enrolment over an input it must not read and
// holds the result: no question, no refusal, the repository admitted.
func enrolAsksNothing(t *testing.T, r *addRig) {
	t.Helper()
	before := readFileString(t, r.cfg)
	out, errOut, err := executeStdinReader(t, enrolNoStdin{t}, "project", "repos", "add", enrolRepo)
	if err != nil {
		t.Fatalf("project repos add %s: %v\nstdout:\n%s\nstderr:\n%s", enrolRepo, err, out, errOut)
	}
	if strings.Contains(out, "to confirm: ") {
		t.Errorf("the run asked for the project's name:\n%s", out)
	}
	if !strings.Contains(out, enrolNoteLine) {
		t.Errorf("the run did not name the enrolment before its writes:\n%s", out)
	}
	if p := r.policy(t); !slices.Contains(p.AllowRepos, enrolEntry) {
		t.Errorf("allow_repos = %v, want %s on it", p.AllowRepos, enrolEntry)
	}
	if readFileString(t, r.cfg) == before {
		t.Error("the run did not write this machine's repos: entry")
	}
}

// TestReposAddAsksNothing is issue 5810: at the owner's terminal the
// enrolment prints its plan and runs it, and nobody types the project's name.
//
// Mutation (run, restored): make runProjectReposEnroll read its stdin — this
// fails.
func TestReposAddAsksNothing(t *testing.T) {
	r := enrolRig(t)
	ownerAtTheTerminal(t)
	enrolAsksNothing(t, r)
}

// TestReposAddNeedsNoTerminal: a closed or piped stdin neither hangs the run
// nor refuses it for want of a terminal.
func TestReposAddNeedsNoTerminal(t *testing.T) {
	r := enrolRig(t)
	noAgentSession(t)
	noTerminal(t)
	// A node in step with the config, so the enrolment is the only change.
	n := addPolicyNode()
	reach := map[string]any{"allow_repos": []string{"github/owner/repo-a"}}
	n["accounts"] = map[string]any{config.AnthropicKeyAccount: reach, config.ProviderKeyAccount: reach}
	n["job_shapes"] = map[string]any{"standard": map[string]any{"cpu": 2, "memory": "8Gi"}}
	r.db.Set(projectpolicy.PathShared(), n)
	enrolAsksNothing(t, r)
	// The run writes verifier_accounts into the config itself: not the
	// command's edit.
	if got := r.nodeText(t); strings.Contains(got, "verifier_accounts") {
		t.Errorf("the enrolment published a member it does not name:\n%s", got)
	}
}

// TestReposAddEnrolsInAnAgentSession is D3425: enrolment is a coding agent's
// too, so a session with no terminal is not stopped by a question. The
// checkout already carries the anchor, which an agent may not add. Its writes
// land; the stages after them refuse the session and save the publish and the
// deploy for `fugaro apply`.
func TestReposAddEnrolsInAnAgentSession(t *testing.T) {
	r := enrolRig(t)
	enrolCheckoutAt(t, enrolCheckoutYAML+"gcp_project: proj-1234\n", true)
	noTerminal(t)
	t.Setenv(agentMarkers[0], "1")
	out, _, err := executeStdinReader(t, enrolNoStdin{t}, "project", "repos", "add", enrolRepo)
	if err == nil || !strings.Contains(err.Error(), "not through a coding agent") {
		t.Fatalf("err = %v, want the stages' refusal of the session\n%s", err, out)
	}
	if strings.Contains(err.Error(), "confirmation") {
		t.Fatalf("the session was stopped at a confirmation: %v", err)
	}
	if !strings.Contains(out, "saved, not live yet") {
		t.Errorf("the refused stages were not saved for fugaro apply:\n%s", out)
	}
	if !strings.Contains(out, enrolNoteLine) {
		t.Errorf("the run did not name the enrolment before its writes:\n%s", out)
	}
	if p := r.policy(t); !slices.Contains(p.AllowRepos, enrolEntry) {
		t.Errorf("allow_repos = %v, want %s on it", p.AllowRepos, enrolEntry)
	}
}

// enrolledRigLocal is enrolRigLocal with the repository already listed in the
// project's repos — every key this command would state, so the only steps the
// half-done fixtures leave are the allow-list and the image map — written as
// one config rather than by two writers on one file.
func enrolledRigLocal() string {
	return strings.Replace(enrolRigLocal,
		"  owner/repo-a: { provider: github, github_app_id: \"12345\", workflows: [web] }\n",
		"  owner/repo-a: { provider: github, github_app_id: \"12345\", workflows: [web] }\n"+
			"  "+enrolRepo+": { provider: github, base_branch: main, github_app_id: \"12345\", workflows: [web] }\n", 1)
}

// nodeText is the published node as the bytes it holds: the "wrote nothing"
// assertions are made against the storage and never against a value the command
// printed.
func (r *addRig) nodeText(t *testing.T) string {
	t.Helper()
	b, err := json.Marshal(r.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestReposAddPlansTheNodesDefaultJobWhenConfigStatesNoCatalog: the enrolment
// builds the installation's spec too, so on a machine whose config states no
// catalog it reads the node's. Without it the Installation stage declares the
// base job and the apply retires the marked default's protected job.
//
// Mutation (run, restore): drop settlePublishedCatalog from
// reposEnrolmentRunStages: base is declared and team is not.
func TestReposAddPlansTheNodesDefaultJobWhenConfigStatesNoCatalog(t *testing.T) {
	local := enrolRigLocal[:strings.Index(enrolRigLocal, "image_catalog:")]
	r := enrolRigOver(t, local)
	enrolRecords(t, "base", "team")
	node := addPolicyNode()
	node["image_catalog"] = map[string]any{"entries": []any{
		map[string]any{"name": "base", "source": map[string]any{"kind": "image", "image": "ghcr.io/acme/base:1"}},
		map[string]any{"name": "team", "default": true, "source": map[string]any{"kind": "image", "image": "ghcr.io/acme/team:2"}},
	}}
	r.db.Set(projectpolicy.PathShared(), node)
	if _, errOut, err := r.enrol(t, enrolRepo); err != nil {
		t.Logf("enrol: %v\n%s", err, errOut)
	}

	dir, err := infra.InstallationWorkdir(os.Getenv, initProject)
	if err != nil {
		t.Fatal(err)
	}
	data, err := infra.ReadWorkdirVars(dir, "installation")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		ProfileJobs map[string]infra.ProfileJob `json:"profile_jobs"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc.ProfileJobs[gcp.ProfileJobName("standard", "team")]; !ok {
		t.Errorf("the installation spec declares %v, want the node's default team job", slices.Sorted(maps.Keys(doc.ProfileJobs)))
	}
	if _, ok := doc.ProfileJobs[gcp.ProfileJobName("standard", "base")]; ok {
		t.Errorf("the spec declares a base job beside the node's marked default: the apply would retire team's")
	}
}

// TestReposAddAgentNeedingTheAnchorIsRefusedBeforeAnyWrite is D4384: the
// anchor write refuses an agent's session, so an enrolment that needs it is
// refused before any write and no repository is left half enrolled.
func TestReposAddAgentNeedingTheAnchorIsRefusedBeforeAnyWrite(t *testing.T) {
	r := enrolRig(t)
	noTerminal(t)
	t.Setenv(agentMarkers[0], "1")
	beforeCfg, beforeNode := readFileString(t, r.cfg), r.nodeText(t)
	out, _, err := executeStdinReader(t, enrolNoStdin{t}, "project", "repos", "add", enrolRepo)
	if err == nil || !strings.Contains(err.Error(), "gcp_project: proj-1234") || !strings.Contains(err.Error(), "nothing was enrolled") {
		t.Fatalf("err = %v, want the refusal naming the anchor line\n%s", err, out)
	}
	if n := len([]rune(err.Error())); n > 140 {
		t.Errorf("the refusal is %d characters, over 140: %v", n, err)
	}
	// A GCP project ID is at most 30 characters: the longest anchor line.
	long := strings.Replace(err.Error(), "proj-1234", strings.Repeat("p", 30), 1)
	if n := len([]rune(long)); n > 140 {
		t.Errorf("with a 30-character project ID the refusal is %d characters, over 140: %s", n, long)
	}
	if got := readFileString(t, r.cfg); got != beforeCfg {
		t.Errorf("the refused run wrote the local config:\n%s", got)
	}
	if got := r.nodeText(t); got != beforeNode {
		t.Errorf("the refused run rewrote the policy node:\n--- before\n%s\n--- after\n%s", beforeNode, got)
	}
	if strings.Contains(readFileString(t, enrolCheckoutFile(t)), "gcp_project") {
		t.Error("the refused run wrote the anchor")
	}
}

// TestDocsCheck670ExpectsTheEnrolmentNote: Check 670 reads `add`'s output for
// the note line, so a reworded note would fail the owner's live check alone.
func TestDocsCheck670ExpectsTheEnrolmentNote(t *testing.T) {
	want := `"` + reposEnrolmentNote(false) + `"`
	for _, p := range []string{"scripts/live-checks/check670.sh", "scripts/live-checks/check670_test.sh"} {
		if !strings.Contains(readRepoFile(t, p), want) {
			t.Errorf("%s does not expect %s", p, want)
		}
	}
}

// TestFirstEnrolmentSettlesInOneRun: the run publishes the catalog that marks
// the workflow's entry as default, so it writes no key the next run would drop.
func TestFirstEnrolmentSettlesInOneRun(t *testing.T) {
	r := enrolRig(t)
	out, errOut, err := r.enrol(t, enrolRepo)
	if err != nil {
		t.Fatalf("the first run: %v\n%s%s", err, out, errOut)
	}
	if got := r.addLocal(t).WorkflowImages; len(got) != 0 {
		t.Errorf("workflow_images = %v, want none", got)
	}
	if p := r.policy(t); len(p.WorkflowImages) != 0 || p.DefaultEntry() != "team" {
		t.Errorf("published workflow_images = %v, default %q: want no key over default team", p.WorkflowImages, p.DefaultEntry())
	}
	enrolLanded(t)
	local, node := r.addLocal(t), r.nodeText(t)
	out, errOut, err = r.enrol(t, enrolRepo)
	if err != nil {
		t.Fatalf("the second run: %v\n%s%s", err, out, errOut)
	}
	after := r.addLocal(t)
	if !reflect.DeepEqual(after.Repos, local.Repos) || !reflect.DeepEqual(after.WorkflowImages, local.WorkflowImages) {
		t.Errorf("the second run changed the config: %+v", after)
	}
	if got := r.nodeText(t); got != node {
		t.Errorf("the second run rewrote the node:\n--- before\n%s\n--- after\n%s", node, got)
	}
}

func TestReposAddOnASessionAloneWritesNothing(t *testing.T) {
	r := enrolRig(t)
	t.Setenv(personADCPathEnv, "")
	t.Setenv("CLOUDSDK_CONFIG", t.TempDir())
	googlecred.Reset() // an earlier test may have registered the project
	t.Cleanup(googlecred.Reset)
	googlecred.Register("proj-1234", func() googlecred.Provider { return adminSession{} })
	beforeCfg, beforeNode := readFileString(t, r.cfg), r.nodeText(t)
	for _, args := range [][]string{{enrolRepo}, {enrolRepo, "acme/other"}} {
		out, _, err := r.enrol(t, args...)
		if err == nil || !strings.Contains(err.Error(), "nothing was enrolled") || !strings.Contains(err.Error(), "gcloud") {
			t.Errorf("repos add %v: %v\n%s", args, err, out)
		}
	}
	if readFileString(t, r.cfg) != beforeCfg || r.nodeText(t) != beforeNode {
		t.Error("the refused enrolment was written in part")
	}
}

// adminSession is an admin signed in with `fugaro login` alone.
type adminSession struct{ googlecred.Provider }

func (adminSession) Person() (string, string) { return "test@example.com", "1" }
func (adminSession) TokenSource(context.Context) oauth2.TokenSource {
	return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "a-token"})
}
