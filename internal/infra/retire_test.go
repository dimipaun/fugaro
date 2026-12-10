package infra

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/task"
)

// --- Retirements (plan docs/config-transitions/implementation-plan.md Task 2)

// The origin fixture's installation: one member who both operates and
// launches. That is not decoration: every count in design §1 is per
// installation, and the design's 14/12/2/3 are the numbers of an
// installation with one operator and one launcher. A launcher grant is made
// per member of launchers ∪ operators (tfvars.go's launchersWithOperators),
// so a second member would make the retired variant own eight addresses and
// every count in the design would move.
const originMember = "user:owner@example.com"

// originLC is the origin's local config: acme/webapp on GitHub with one
// workflow, and the named Claude account bmb allowed to send its code.
func originLC(t *testing.T) *localcfg.Config {
	t.Helper()
	return originLCWith(t, "[go]")
}

// originLCWith is originLC with the repository's own workflow list given, so
// a test can remove one workflow while the config still defines another (a
// repository with no workflows at all is not a config).
func originLCWith(t *testing.T, workflows string) *localcfg.Config {
	t.Helper()
	return parseLC(t, `version: 1
name: aurora
gcp_project: proj-1234
region: us-east5
runs_bucket: fugaro-runs-proj-1234
registry_host: us-east5-docker.pkg.dev/proj-1234
base_images: {base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-0123abc}
repos:
  acme/webapp: { provider: github, base_branch: main, workflows: `+workflows+`, github_app_id: "123456" }
claude_accounts:
  bmb: { allow_data_to: [acme/webapp] }
`)
}

// originCfg is the origin's fugaro.yaml: one baked, daily-checked workflow
// named go, mounting only the git credential, under the agent block given.
func originCfg(agent string) string {
	return `version: 1
project: aurora
git: { provider: github, base_branch: main }
` + agent + `
workflows:
  go:
    commands: { build: npm run build, test: npm test }
`
}

// originSpec is the origin's spec for the agent block given. The origin
// ran it with `agent: { auth: api-key }`; `oauth` is the state it came from
// and the state it can go back to.
func originSpec(t *testing.T, agent string) RepoSpec {
	t.Helper()
	return originSpecCfg(t, originCfg(agent))
}

// originSpecCfg is originSpec with the repository config given whole.
func originSpecCfg(t *testing.T, cfg string) RepoSpec {
	t.Helper()
	out := installationOutputs()
	out.Operators = []string{originMember}
	out.Launchers = []string{originMember}
	rs, err := Repo(Inputs{LC: originLC(t), Repo: "acme/webapp", Cfg: parseCfg(t, []byte(cfg)), Installation: out})
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

// noCheckCfg is the origin's config with the daily check off, so
// RepoSpec.Check is nil: the spec of a repository that checks nothing, and
// so of one whose live check job really is an orphan (design row E).
func noCheckCfg(agent string) string {
	return `version: 1
project: aurora
git: { provider: github, base_branch: main }
` + agent + `
workflows:
  go:
    commands: { build: npm run build, test: npm test }
    rebuild: { check: off }
`
}

// originState is the fixture state: internal/infra/testdata/state_origin.json,
// the state the origin's repository root managed before the transition, as
// `terraform show -json` prints it. It is decoded here rather than through
// tf.ShowState, which needs a Terraform binary and a workdir; the struct is
// exported and this is exactly what that method unmarshals into.
func originState(t *testing.T) *tf.State {
	t.Helper()
	data, err := os.ReadFile("testdata/state_origin.json")
	if err != nil {
		t.Fatal(err)
	}
	var st tf.State
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatal(err)
	}
	if !st.Managed() {
		t.Fatal("the fixture state manages nothing")
	}
	return &st
}

// originRetired are the design's §1 fourteen addresses, spelled out. The
// test asserts the set, not just its size, because the counts are only
// meaningful over this exact list.
func originRetired() []string {
	const (
		variant  = `module.repo.module.workflow["go_bmb"].`
		survivor = `module.repo.module.workflow["go"].`
		grant    = `module.repo.google_secret_manager_secret_iam_member.operator[`
	)
	var out []string
	for _, a := range []string{
		// The retired named-account variant's seven (design §2's "what one
		// workflow variant owns"): the job, the account, the operator grant,
		// the launcher grant, its two secret accessors, the bucket grant.
		variant + "google_cloud_run_v2_job.this[0]",
		variant + "google_service_account.job",
		variant + `google_service_account_iam_member.operator["` + originMember + `"]`,
		variant + `google_cloud_run_v2_job_iam_member.launcher["` + originMember + `"]`,
		variant + `google_secret_manager_secret_iam_member.job["claude-oauth-token-bmb"]`,
		variant + `google_secret_manager_secret_iam_member.job["github-app-key"]`,
		variant + "google_storage_bucket_iam_member.job",
		// The surviving default variant keeps existing and stops mounting the
		// OAuth token: its accessor goes.
		survivor + `google_secret_manager_secret_iam_member.job["claude-oauth-token"]`,
		// The two containers themselves.
		`module.repo.google_secret_manager_secret.this["claude-oauth-token"]`,
		`module.repo.google_secret_manager_secret.this["claude-oauth-token-bmb"]`,
		// Each container's two operator grants.
		grant + `"claude-oauth-token ` + originMember + ` secretVersionAdder"]`,
		grant + `"claude-oauth-token ` + originMember + ` viewer"]`,
		grant + `"claude-oauth-token-bmb ` + originMember + ` secretVersionAdder"]`,
		grant + `"claude-oauth-token-bmb ` + originMember + ` viewer"]`,
	} {
		out = append(out, a)
	}
	return out
}

// originRetiredMachinery are the fixture state's fifteen per-repository
// build addresses: the registry, the build account and its grants, the bucket
// grant and the daily check job with its two companions. They were machinery a
// release behind planned (modules/repo/registry.tf, build.tf, check.tf) and
// no spec plans any of them any more (D3817), so the origin state's own
// installation meets them as retirements on the update that lands this
// release -- the migration spec.md's "the old per-repository build accounts
// retired by update" is exactly this set.
//
// The registry's row is the kept one (KeptRegistry): an image is data Artifact
// Registry's own cleanup policy is the only thing that deletes.
func originRetiredMachinery() []string {
	var out []string
	for _, a := range []string{
		`module.repo.google_artifact_registry_repository.images`,
		`module.repo.google_artifact_registry_repository_iam_member.build_base`,
		`module.repo.google_artifact_registry_repository_iam_member.build_images`,
		`module.repo.google_artifact_registry_repository_iam_member.build_tag_mover`,
		`module.repo.google_artifact_registry_repository_iam_member.operator_images["` + originMember + `"]`,
		`module.repo.google_cloud_run_v2_job.check[0]`,
		`module.repo.google_cloud_run_v2_job_iam_member.check_invoker[0]`,
		`module.repo.google_cloud_scheduler_job.check[0]`,
		`module.repo.google_project_iam_member.build["build_submitter"]`,
		`module.repo.google_project_iam_member.build["log_writer"]`,
		`module.repo.google_secret_manager_secret_iam_member.build["github-app-key"]`,
		`module.repo.google_service_account.build`,
		`module.repo.google_service_account_iam_member.build_self`,
		`module.repo.google_service_account_iam_member.operator_build["` + originMember + `"]`,
		`module.repo.google_storage_bucket_iam_member.build`,
	} {
		out = append(out, a)
	}
	return out
}

// The real 2026-10-14 case: a state holding the two OAuth containers and
// the go_bmb variant's addresses, and an api-key spec. The counts of design
// §1 are asserted here so the table cannot drift from the fixture: 29
// retired = 26 going away + 3 kept (the two containers and the registry),
// which is the design's own 14 plus the fifteen per-repository build
// addresses no spec plans any more (originRetiredMachinery, D3817). This is
// the *unlabelled* container case -- the one the owner hit when Terraform
// refused on prevent_destroy -- because the spec here is the config's own,
// with no discovery in front of it.
//
// The spec is the config's own, with no discovery in front of it. In the
// real run Readiness unions the live labelled containers back in
// (Existing.ExtraSecrets, project-secrets.md N4), which is what makes the
// two OAuth containers re-adoptable instead of retired —
// TestRetirementsProviderDroppedIsTheUnionCase is the half of this that
// pins that, and the CLI-level tests exercise the union end to end.
func TestRetirementsOriginTransition(t *testing.T) {
	st := originState(t)
	spec := originSpec(t, `agent: { auth: api-key }`)
	rets := Retirements(st.Addresses(), spec)

	var got []string
	for _, r := range rets {
		got = append(got, r.Address)
	}
	want := append(originRetired(), originRetiredMachinery()...)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("Retirements returned %d addresses, want %d\n missing: %v\n unexpected: %v",
			len(got), len(want), missingFrom(want, got), missingFrom(got, want))
	}
	if len(rets) != 29 {
		t.Fatalf("Retirements = %d addresses, want the design's 14 and the machinery's 15", len(rets))
	}

	// 26 go away, 3 are removed from state and kept: the count is Kept's,
	// not a second list.
	var going, kept []string
	for _, r := range rets {
		if r.Kept == "" {
			going = append(going, r.Address)
			continue
		}
		kept = append(kept, r.Address)
	}
	if len(going) != 26 || len(kept) != 3 {
		t.Errorf("going away = %d, kept = %d; want 26 and 3 (29 = 26 + 3)", len(going), len(kept))
	}
	// 12 = 11 by the apply + 1 (the orphaned job) through the Cloud Run API.
	var api []string
	for _, r := range rets {
		if r.Kind == "workflow job" {
			api = append(api, r.Address)
		}
	}
	if len(api) != 1 {
		t.Errorf("workflow jobs retired = %v, want the one orphaned job the API deletes", api)
	}

	// Both containers carry the plain-words promise, and so does the
	// registry (KeptRegistry: an image is data, and only Artifact Registry's
	// own cleanup policy deletes one); no grant does: an accessor to a kept
	// secret is still a grant that goes away, and only the container is kept
	// (Review Focus 2).
	const keptWords = "fugaro never deletes a secret or a secret version: this address leaves Terraform's state, and nothing in the plan or the Cloud Run API deletes the container"
	for _, r := range rets {
		switch {
		case r.Kind == "secret container":
			if r.Kept != keptWords {
				t.Errorf("%s: Kept = %q, want %q", r.Address, r.Kept, keptWords)
			}
			if !strings.HasPrefix(r.Cause, "no job mounts the Claude credential ") {
				t.Errorf("%s: Cause = %q, want it to name the unmounted Claude credential", r.Address, r.Cause)
			}
		case r.Kind == "image registry":
			if r.Kept != KeptRegistry {
				t.Errorf("%s: Kept = %q, want %q", r.Address, r.Kept, KeptRegistry)
			}
		case r.Kept != "":
			t.Errorf("%s: Kept = %q; only a container and the registry are kept", r.Address, r.Kept)
		}
	}

	// Nothing the spec still produces is returned, and the state really
	// holds addresses it does produce (otherwise the assertion above would
	// be vacuous).
	produced := spec.Addresses()
	for _, r := range rets {
		if slices.Contains(produced, r.Address) {
			t.Errorf("%s is retired but the spec still produces it", r.Address)
		}
	}
	if len(produced) == 0 {
		t.Error("fixture bug: the spec produces nothing")
	}
	if !slices.Contains(st.Addresses(), `module.repo.google_secret_manager_secret.this["github-app-key"]`) {
		t.Error("fixture bug: the state must hold a container the spec still produces")
	}

	// The kinds and causes of the fixture rows, by address (the design's
	// §2 rows A and A/C/D, and the strings Task 6's golden prints).
	wantKind := map[string]string{
		`module.repo.module.workflow["go_bmb"].google_cloud_run_v2_job.this[0]`:                                       "workflow job",
		`module.repo.module.workflow["go_bmb"].google_service_account.job`:                                            "service account",
		`module.repo.module.workflow["go_bmb"].google_service_account_iam_member.operator["` + originMember + `"]`:    "IAM member",
		`module.repo.module.workflow["go_bmb"].google_cloud_run_v2_job_iam_member.launcher["` + originMember + `"]`:   "IAM member",
		`module.repo.module.workflow["go_bmb"].google_secret_manager_secret_iam_member.job["claude-oauth-token-bmb"]`: "secret accessor",
		`module.repo.module.workflow["go_bmb"].google_secret_manager_secret_iam_member.job["github-app-key"]`:         "secret accessor",
		`module.repo.module.workflow["go_bmb"].google_storage_bucket_iam_member.job`:                                  "bucket grant",
		`module.repo.module.workflow["go"].google_secret_manager_secret_iam_member.job["claude-oauth-token"]`:         "secret accessor",
		`module.repo.google_secret_manager_secret.this["claude-oauth-token"]`:                                         "secret container",
		`module.repo.google_secret_manager_secret.this["claude-oauth-token-bmb"]`:                                     "secret container",
	}
	wantCause := map[string]string{
		`module.repo.module.workflow["go_bmb"].google_cloud_run_v2_job.this[0]`:                               "the named Claude account bmb is no longer a variant this repository deploys",
		`module.repo.module.workflow["go"].google_secret_manager_secret_iam_member.job["claude-oauth-token"]`: "no job mounts the Claude credential claude-oauth-token any more",
		`module.repo.google_secret_manager_secret.this["claude-oauth-token"]`:                                 "no job mounts the Claude credential claude-oauth-token any more",
		`module.repo.google_secret_manager_secret.this["claude-oauth-token-bmb"]`:                             "no job mounts the Claude credential claude-oauth-token-bmb any more",
	}
	for _, r := range rets {
		if want, ok := wantKind[r.Address]; ok && r.Kind != want {
			t.Errorf("%s: Kind = %q, want %q", r.Address, r.Kind, want)
		}
		if want, ok := wantCause[r.Address]; ok && r.Cause != want {
			t.Errorf("%s: Cause = %q, want %q", r.Address, r.Cause, want)
		}
	}
	// Every address of the retired variant carries the same cause, the
	// account's, including the two accessors that mount a secret the
	// surviving variant still mounts.
	for _, r := range rets {
		if !strings.HasPrefix(r.Address, `module.repo.module.workflow["go_bmb"].`) {
			continue
		}
		if want := wantCause[`module.repo.module.workflow["go_bmb"].google_cloud_run_v2_job.this[0]`]; r.Cause != want {
			t.Errorf("%s: Cause = %q, want %q", r.Address, r.Cause, want)
		}
	}
	// And the two operator grants of a container carry the container's
	// cause, so the summary reads as one change per secret.
	for _, r := range rets {
		if !strings.HasPrefix(r.Address, `module.repo.google_secret_manager_secret_iam_member.operator["claude-oauth-token-bmb `) {
			continue
		}
		if want := wantCause[`module.repo.google_secret_manager_secret.this["claude-oauth-token-bmb"]`]; r.Cause != want {
			t.Errorf("%s: Cause = %q, want %q", r.Address, r.Cause, want)
		}
	}
}

// A workflow removed from fugaro.yaml entirely (design row C): its variants'
// addresses are retired with a cause that names the workflow, and the
// default variant's key is the workflow name, so the two shapes cannot be
// confused with row A's named account.
func TestRetirementsWorkflowRemovedFromTheConfig(t *testing.T) {
	st := originState(t)
	// The config no longer has go: another workflow took its place. (Its
	// state is the origin's, so the new workflow's own addresses are
	// creates, not retirements, and are not this test's subject.)
	out := installationOutputs()
	out.Operators = []string{originMember}
	out.Launchers = []string{originMember}
	cfg := `version: 1
project: aurora
git: { provider: github, base_branch: main }
agent: { auth: oauth }
workflows:
  keep:
    commands: { build: npm run build, test: npm test }
`
	spec, err := Repo(Inputs{LC: originLCWith(t, "[go, keep]"), Repo: "acme/webapp", Cfg: parseCfg(t, []byte(cfg)), Installation: out})
	if err != nil {
		t.Fatal(err)
	}
	var causes []string
	for _, r := range Retirements(st.Addresses(), spec) {
		if strings.HasPrefix(r.Address, `module.repo.module.workflow["go"]`) {
			causes = append(causes, r.Cause)
		}
	}
	if len(causes) == 0 {
		t.Fatal("the removed workflow's default variant was not retired")
	}
	for _, c := range causes {
		if c != "workflow go was removed from fugaro.yaml" {
			t.Errorf("Cause = %q, want the workflow's own removal", c)
		}
	}
}

// Design row E, for a check job the STATE still holds. The label half — a
// check job the state has lost but the cloud still has — is Task 4's Orphans
// test; this is the half a state can answer alone.
//
// A repository's own check job is gone with the derived build (D3817): no
// spec plans one, whatever fugaro.yaml still says about checking, so a
// state-held check address is a set difference in every case.
func TestRetirementsCheckJobWhenEveryCheckIsOff(t *testing.T) {
	// The state holds what a baked repository's root holds: the check job,
	// its invoker grant and its Scheduler job.
	state := []string{
		"module.repo.google_cloud_run_v2_job.check[0]",
		"module.repo.google_cloud_run_v2_job_iam_member.check_invoker[0]",
		"module.repo.google_cloud_scheduler_job.check[0]",
	}

	// Every workflow's check off, and the only workflow was the checked one.
	unchecked := `version: 1
project: aurora
git: { provider: github, base_branch: main }
agent: { auth: oauth }
workflows:
  go:
    rebuild: { check: off }
    commands: { build: npm run build, test: npm test }
`
	out := installationOutputs()
	out.Operators = []string{originMember}
	out.Launchers = []string{originMember}
	spec, err := Repo(Inputs{LC: originLC(t), Repo: "acme/webapp", Cfg: parseCfg(t, []byte(unchecked)), Installation: out})
	if err != nil {
		t.Fatal(err)
	}
	if spec.Check != nil {
		t.Fatalf("fixture bug: a workflow with its check off must not be checked, got %+v", spec.Check)
	}
	rets := Retirements(state, spec)
	if len(rets) != 3 {
		t.Fatalf("the state's check job retired %d addresses (%v), want the job and its two companions", len(rets), rets)
	}
	wantKind := map[string]string{
		"module.repo.google_cloud_run_v2_job.check[0]":                    "check job",
		"module.repo.google_cloud_run_v2_job_iam_member.check_invoker[0]": "IAM member",
		"module.repo.google_cloud_scheduler_job.check[0]":                 "Scheduler job",
	}
	const cause = "the repository checks no image of its own, so it plans no check job"
	for _, r := range rets {
		if want, ok := wantKind[r.Address]; !ok {
			t.Errorf("%s: not one of the check's three addresses", r.Address)
		} else if r.Kind != want {
			t.Errorf("%s: Kind = %q, want %q", r.Address, r.Kind, want)
		}
		if r.Cause != cause {
			t.Errorf("%s: Cause = %q, want %q", r.Address, r.Cause, cause)
		}
		if r.Kept != "" {
			t.Errorf("%s: Kept = %q; the check job's image is in the registry, nothing is kept here", r.Address, r.Kept)
		}
	}

	// And the same three retire for a repository that still checks its
	// workflows: no spec plans a check job of its own any more (D3817), so
	// the state's own is a set difference either way.
	baked := originSpec(t, `agent: { auth: oauth }`)
	if got := Retirements(state, baked); len(got) != 3 {
		t.Errorf("a checked configuration retired %d check addresses (%v), want all three", len(got), got)
	}
}

// The origin transition as it really runs today, with #329's union in
// front of the spec (I4): discovery finds both OAuth containers live and
// labelled, Readiness unions them back into spec.Secrets, so the module
// still produces them -- and their operator grants with them. What is left
// of the design's 14 is 8: the go_bmb variant's seven addresses, of which
// the job (state-held, deletion_protection still on) is the API delete's
// and six the plan's, plus the one accessor the surviving variant stopped
// mounting -- and the machinery's 15 on top (originRetiredMachinery). No
// container retires, so the only "kept" row is the registry: the KEPT block
// is for the containers the label list did not find -- the unlabelled case
// TestRetirementsOriginTransition pins, and the one the owner's
// prevent_destroy abort came from.
func TestRetirementsOriginTransitionWithTheUnion(t *testing.T) {
	st := originState(t)
	spec := originSpec(t, `agent: { auth: api-key }`)
	// What Readiness does with ExtraSecrets: every correctly-labelled live
	// container goes back in, whether or not a workflow still mounts it.
	spec.Secrets["claude-oauth-token"] = "fugaro-aurora-claude-oauth-token"
	spec.Secrets["claude-oauth-token-bmb"] = "fugaro-aurora-claude-oauth-token-bmb"

	rets := Retirements(st.Addresses(), spec)
	// The state's own values are what say a job's protection is still on
	// (Protected defaults to true for a job before the fill, so the fill is
	// what makes the split meaningful rather than conservative).
	FillFromState(st, rets)
	if len(rets) != 23 {
		t.Fatalf("Retirements = %d addresses, want the unioned 8 and the machinery's 15:\n%v", len(rets), rets)
	}
	api, apply, kept := RetireSplit(st.Addresses(), spec, rets)
	// The variant's job and the state-held check job: both protected, so the
	// Cloud Run API delete is what finishes them.
	if len(api) != 2 {
		t.Errorf("api = %v, want the two state-held protected jobs", api)
	}
	if len(apply) != 20 {
		t.Errorf("apply = %d, want the rest of the set:\n%v", len(apply), apply)
	}
	if len(kept) != 1 || kept[0].Kind != "image registry" {
		t.Errorf("kept = %v, want the registry alone: a unioned container is adopted, not released", kept)
	}
	if n := len(Removals(st.Addresses(), rets)); n != 3 {
		t.Errorf("Removals = %d addresses, want the two API-deleted jobs and the registry", n)
	}
	for _, r := range rets {
		if strings.HasPrefix(r.Address, "module.repo.google_secret_manager_secret.") {
			t.Errorf("%s retired: the union makes the plan produce it", r.Address)
		}
	}
}

// The attribute names are the provider schema's, and a field that cannot be
// read is left empty, never guessed. Protected is the exception in the
// conservative direction: a job whose values cannot be read counts as
// protected (Task 3 then takes it out of the state and the API delete
// finishes it, which works whatever the flag said), while the gate that
// refuses an ordinary delete reads only a value it actually read as true.
func TestFillFromStateReadsTheProvidersOwnAttributes(t *testing.T) {
	st := originState(t)
	spec := originSpec(t, `agent: { auth: api-key }`)
	rets := Retirements(st.Addresses(), spec)

	// Nothing is filled before FillFromState runs: Retirements leaves every
	// optional field at its zero value, so the state is the only source.
	for _, r := range rets {
		if r.Logical != "" || r.SecretID != "" || r.Job != "" || r.Region != "" || r.Protected {
			t.Fatalf("%s: Retirements filled %+v; the optional fields come from the state", r.Address, r)
		}
	}
	FillFromState(st, rets)

	byAddr := map[string]Retirement{}
	for _, r := range rets {
		byAddr[r.Address] = r
	}
	// A container: the for_each key is the logical name, secret_id is the
	// Secret Manager ID (never values.id, the full resource name), and
	// prevent_destroy is not an attribute — the kind is what says so.
	c := byAddr[`module.repo.google_secret_manager_secret.this["claude-oauth-token-bmb"]`]
	if c.Logical != "claude-oauth-token-bmb" {
		t.Errorf("Logical = %q, want the for_each key", c.Logical)
	}
	if c.SecretID != "fugaro-acme-webapp-claude-oauth-token-bmb-43883f0cd8a28551" {
		t.Errorf("SecretID = %q, want the state's secret_id attribute", c.SecretID)
	}
	if !c.Protected {
		t.Error("a secret container is protected: its module carries prevent_destroy")
	}
	if c.Job != "" || c.Region != "" {
		t.Errorf("a container filled a job's fields: %+v", c)
	}

	// A job: name and location from the state, deletion_protection true.
	j := byAddr[`module.repo.module.workflow["go_bmb"].google_cloud_run_v2_job.this[0]`]
	if j.Job != "fugaro-acme-webapp-go-bmb-56f1e9f74859" {
		t.Errorf("Job = %q, want the state's name attribute", j.Job)
	}
	if j.Region != "us-east5" {
		t.Errorf("Region = %q, want the state's location attribute", j.Region)
	}
	if !j.Protected {
		t.Error("this job's state says deletion_protection = true")
	}
	if j.Logical != "" || j.SecretID != "" {
		t.Errorf("a job filled a container's fields: %+v", j)
	}

	// A grant is neither: it has no attribute of its own to read.
	if g := byAddr[`module.repo.module.workflow["go_bmb"].google_storage_bucket_iam_member.job`]; g.Protected || g.Logical != "" || g.SecretID != "" || g.Job != "" || g.Region != "" {
		t.Errorf("a bucket grant filled fields: %+v", g)
	}

	// The three readings of a job's deletion_protection, which is what
	// Removals keys on. false: the apply deletes it, and state-removing it
	// would leave it alive in GCP with nothing managing it. true: no apply
	// can delete it. No attribute at all, or no state at all: protected, the
	// conservative direction, because the state does not say otherwise.
	bare := []Retirement{
		{Address: `module.repo.module.workflow["gone"].google_cloud_run_v2_job.this[0]`},
		{Address: `module.repo.module.workflow["gone"].google_cloud_run_v2_job.this[1]`},
		{Address: `module.repo.module.workflow["gone"].google_cloud_run_v2_job.this[2]`},
		{Address: `module.repo.module.workflow["gone"].google_cloud_run_v2_job.this[9]`},
		{Address: `module.repo.module.workflow["gone"].google_secret_manager_secret_iam_member.job["x"]`},
		{Address: `module.repo.google_secret_manager_secret.this["x"]`},
	}
	FillFromState(protectedState(t), bare)
	if bare[0].Protected {
		t.Error("a job whose state says deletion_protection = false is not protected")
	}
	if c := bare[0]; c.Job != "fugaro-acme-webapp-gone" || c.Region != "us-east5" {
		t.Errorf("the unprotected job filled %+v; want the state's own name and location", c)
	}
	if !bare[1].Protected {
		t.Error("a job whose state says deletion_protection = true is protected")
	}
	if !bare[2].Protected {
		t.Error("a job whose state has no deletion_protection attribute counts as protected")
	}
	if !bare[3].Protected || bare[3].Job != "" || bare[3].Region != "" {
		t.Errorf("a job the state does not hold: %+v; want protected, with no guessed name", bare[3])
	}
	if bare[4].Protected {
		t.Error("a grant is never protected")
	}
	if !bare[5].Protected || bare[5].Logical != "x" {
		t.Errorf("a container not in the state: %+v; want protected with its logical name from the address", bare[5])
	}

	// ProtectedRead tells a value apart from its absence, which is the one
	// distinction the refusal gate needs and Protected cannot carry: the
	// gate refuses only on a deletion_protection the state actually said
	// (design §3.1, review round 3).
	for i, want := range []bool{true, true, false, false, false, false} {
		if bare[i].ProtectedRead != want {
			t.Errorf("bare[%d] = %+v: ProtectedRead = %v, want %v", i, bare[i], bare[i].ProtectedRead, want)
		}
	}
	if bare[5].ProtectedRead {
		t.Error("a container's protection comes from its module, not from an attribute of the state")
	}
}

// A state that could not be read at all is the case the conservative default
// is for: `terraform show` failed, or answered with no values, and the run
// still has to treat every job as one an ordinary apply cannot delete.
func TestFillFromStateProtectsJobsWhenTheStateSaysNothing(t *testing.T) {
	for _, st := range []*tf.State{nil, {}} {
		rets := []Retirement{
			{Address: `module.repo.module.workflow["gone"].google_cloud_run_v2_job.this[0]`},
			{Address: `module.repo.google_secret_manager_secret.this["x"]`},
			{Address: `module.repo.module.workflow["gone"].google_storage_bucket_iam_member.job`},
		}
		FillFromState(st, rets)
		if !rets[0].Protected || !rets[1].Protected {
			t.Errorf("state %+v: %+v; want every job and container protected", st, rets)
		}
		if rets[2].Protected {
			t.Errorf("state %+v: a grant is never protected: %+v", st, rets[2])
		}
	}
}

// protectedState is a three-job state: one whose protection is already
// false, one whose state says true, and one that carries no
// deletion_protection attribute at all (an older
// provider, or a job the state lost the attribute for).
func protectedState(t *testing.T) *tf.State {
	t.Helper()
	const state = `{
	  "format_version": "1.0",
	  "values": {
	    "root_module": {
	      "child_modules": [
	        {
	          "address": "module.repo",
	          "child_modules": [
	            {
	              "address": "module.repo.module.workflow[\"gone\"]",
	              "resources": [
	                {
	                  "address": "module.repo.module.workflow[\"gone\"].google_cloud_run_v2_job.this[0]",
	                  "mode": "managed",
	                  "type": "google_cloud_run_v2_job",
	                  "name": "this",
	                  "index": 0,
	                  "values": {"name": "fugaro-acme-webapp-gone", "location": "us-east5", "deletion_protection": false}
	                },
	                {
	                  "address": "module.repo.module.workflow[\"gone\"].google_cloud_run_v2_job.this[1]",
	                  "mode": "managed",
	                  "type": "google_cloud_run_v2_job",
	                  "name": "this",
	                  "index": 1,
	                  "values": {"name": "fugaro-acme-webapp-gone-2", "location": "us-east5", "deletion_protection": true}
	                },
	                {
	                  "address": "module.repo.module.workflow[\"gone\"].google_cloud_run_v2_job.this[2]",
	                  "mode": "managed",
	                  "type": "google_cloud_run_v2_job",
	                  "name": "this",
	                  "index": 2,
	                  "values": {"name": "fugaro-acme-webapp-gone-3", "location": "us-east5"}
	                }
	              ]
	            }
	          ]
	        }
	      ]
	    }
	  }
	}`
	var st tf.State
	if err := json.Unmarshal([]byte(state), &st); err != nil {
		t.Fatal(err)
	}
	return &st
}

// Retirements is a pure set difference: the same inputs give the same
// answer, in address order, whatever order the state listed them in, and an
// address the state holds twice is one retirement.
func TestRetirementsIsASortedSetDifference(t *testing.T) {
	st := originState(t)
	spec := originSpec(t, `agent: { auth: api-key }`)
	first := Retirements(st.Addresses(), spec)

	reversed := slices.Clone(st.Addresses())
	slices.Reverse(reversed)
	reversed = append(reversed, `module.repo.google_secret_manager_secret.this["claude-oauth-token"]`)
	second := Retirements(reversed, spec)

	if len(first) != len(second) {
		t.Fatalf("a repeated address changed the set: %d vs %d", len(first), len(second))
	}
	for i := range first {
		if first[i].Address != second[i].Address {
			t.Fatalf("the order of the state's addresses changed the result: %s vs %s", first[i].Address, second[i].Address)
		}
	}
	if !slices.IsSortedFunc(first, func(a, b Retirement) int { return strings.Compare(a.Address, b.Address) }) {
		t.Error("Retirements must be sorted by address")
	}
	// An empty state retires nothing, and a state that is exactly the spec
	// retires nothing either.
	if got := Retirements(nil, spec); len(got) != 0 {
		t.Errorf("an empty state retired %v", got)
	}
	if got := Retirements(spec.Addresses(), spec); len(got) != 0 {
		t.Errorf("a state that is the spec retired %v", got)
	}
}

// A retirement of the registry is protected the way a container is:
// state-removed, never destroyed. The module carried a
// lifecycle.prevent_destroy for it until ground-rules DG3 took it off every
// registry of the tree (D3430); what protects it now is this package's own
// promise (KeptRegistry). The address is fixed
// (`google_artifact_registry_repository.images`), so no config change in the
// inventory retires it while the root still manages it -- the rule is
// asserted where it lives rather than through a spec that cannot reach it.
func TestFillFromStateProtectsTheRegistry(t *testing.T) {
	rets := []Retirement{{Address: "module.repo.google_artifact_registry_repository.images"}}
	FillFromState(originState(t), rets)
	if !rets[0].Protected {
		t.Error("the registry carries prevent_destroy, so it is protected")
	}
	if rets[0].Logical != "" || rets[0].Job != "" || rets[0].Region != "" || rets[0].SecretID != "" {
		t.Errorf("the registry filled %+v; it has none of those attributes", rets[0])
	}
	if got := retirement("module.repo.google_artifact_registry_repository.images", RepoSpec{RegistryPath: "us-docker.pkg.dev/acme/images"}); got.Kind != "image registry" || got.Kept == "" {
		t.Errorf("retirement = %+v, want the registry's own words", got)
	}
}

// The kinds are the design's vocabulary, and every address of the origin's
// state gets one: an address this package cannot classify is still a
// retirement (the state manages it and the spec does not), and it says so
// rather than being dropped.
func TestRetirementsClassifiesEveryAddress(t *testing.T) {
	st := originState(t)
	spec := originSpec(t, `agent: { auth: api-key }`)
	known := map[string]bool{
		"workflow job": true, "check job": true, "Scheduler job": true, "service account": true,
		"IAM member": true, "secret accessor": true, "bucket grant": true, "secret container": true,
		"image registry": true,
	}
	for _, r := range Retirements(st.Addresses(), spec) {
		if r.Kind == "" {
			t.Errorf("%s: no Kind", r.Address)
		}
		if r.Cause == "" {
			t.Errorf("%s: no Cause", r.Address)
		}
		if !known[r.Kind] && r.Kind != "resource" {
			t.Errorf("%s: Kind = %q, outside the design's vocabulary", r.Address, r.Kind)
		}
	}
	// An address from another root, or one of a type this package has never
	// seen, is still retired — with the generic words, never silently
	// dropped.
	got := Retirements([]string{"module.other.google_compute_instance.vm[0]"}, spec)
	if len(got) != 1 || got[0].Kind != "resource" || got[0].Cause == "" {
		t.Errorf("Retirements = %+v, want one generic retirement", got)
	}
}

// The spec's own map decides the container causes: a workflow-only secret
// that no workflow mounts any more is not an agent credential, and its
// cause must not claim it is.
func TestRetirementsWorkflowOnlySecretCause(t *testing.T) {
	st := originState(t)
	// The config keeps go and drops nothing, but a workflow-only secret the
	// state holds is no longer mounted: n/a for the origin, so the address
	// is added to the state by hand.
	spec := originSpec(t, `agent: { auth: api-key }`)
	state := append(slices.Clone(st.Addresses()),
		`module.repo.google_secret_manager_secret.this["acme-deploy-token"]`,
		`module.repo.google_secret_manager_secret_iam_member.operator["acme-deploy-token `+originMember+` viewer"]`,
	)
	rets := Retirements(state, spec)
	want := "no workflow mounts acme-deploy-token any more"
	var seen int
	for _, r := range rets {
		if !strings.Contains(r.Address, "acme-deploy-token") {
			continue
		}
		seen++
		if r.Cause != want {
			t.Errorf("%s: Cause = %q, want %q", r.Address, r.Cause, want)
		}
	}
	if seen != 2 {
		t.Errorf("retired %d addresses for the unmounted workflow secret, want 2", seen)
	}
	// The reserved namespace is what makes a secret an agent credential:
	// claude-oauth-token itself, and every claude-oauth-token-<name>.
	for _, logical := range []string{"claude-oauth-token", "claude-oauth-token-bmb"} {
		got := Retirements([]string{`module.repo.google_secret_manager_secret.this["` + logical + `"]`}, spec)
		if len(got) != 1 {
			t.Fatalf("%s: %d retirements", logical, len(got))
		}
		if want := "no job mounts the Claude credential " + logical + " any more"; got[0].Cause != want {
			t.Errorf("%s: Cause = %q, want %q", logical, got[0].Cause, want)
		}
	}
}

// The registry's row is a retirement in every state that holds one -- under a
// root this repository's modules do not use (a moved module, a hand-written or
// adopted state) and this root's own alike, which plans no registry at all any
// more. It stays a retirement then, protected and with the promise that no plan
// deletes an image, which is the direction a destructive flow has to err
// towards (design §2 row G; review round 4 asked what this row is for).
// registryCause says why, where the operator reads it
// (TestRegistryRetirementSaysItsCause).
func TestRetirementsKeepsARegistryAddressUnderAnotherRoot(t *testing.T) {
	spec := originSpec(t, `agent: { auth: api-key }`)
	got := Retirements([]string{"google_artifact_registry_repository.images"}, spec)
	if len(got) != 1 {
		t.Fatalf("Retirements = %+v, want the registry retired", got)
	}
	if got[0].Kind != "image registry" {
		t.Errorf("Kind = %q, want the registry's own kind", got[0].Kind)
	}
	if got[0].Kept != KeptRegistry {
		t.Errorf("Kept = %q, want %q: the promise that the registry and its images stay", got[0].Kept, KeptRegistry)
	}
	// prevent_destroy is the module's, not an attribute of the state, so this
	// is decided by the address alone -- and it has to be, or the removal set
	// would release a resource no apply may then delete.
	FillFromState(nil, got)
	if !got[0].Protected {
		t.Error("a registry address was left unprotected")
	}
}

// TestRegistryRetirementSaysItsCause pins the registry's row's one reason, in
// the operator's own words, for both shapes of address a state can hold: a
// repository the catalog covers and a foreign root's. The cause is what the
// retirement summary prints under "Why:" (CLAUDE.md: a skip says its real
// cause).
func TestRegistryRetirementSaysItsCause(t *testing.T) {
	catalog, err := Repo(budgetInputs(t, catalogBlock))
	if err != nil {
		t.Fatal(err)
	}
	own := originSpec(t, `agent: { auth: api-key }`)
	const want = "the repository runs no image of its own, so it plans no registry"
	for _, tc := range []struct {
		name string
		addr string
		spec RepoSpec
	}{
		{
			name: "the catalog covers the repository",
			addr: "module.repo.google_artifact_registry_repository.images",
			spec: catalog,
		},
		{
			name: "the state holds it under another root",
			addr: "google_artifact_registry_repository.images",
			spec: own,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Retirements([]string{tc.addr}, tc.spec)
			if len(got) != 1 {
				t.Fatalf("Retirements = %+v, want the registry retired", got)
			}
			if got[0].Cause != want {
				t.Errorf("Cause = %q, want %q", got[0].Cause, want)
			}
		})
	}
}

// The fixture state is a real `terraform show -json` shape: the fields this
// package decodes are where Terraform puts them, and every address the
// design enumerates is in it.
func TestOriginStateFixtureShape(t *testing.T) {
	st := originState(t)
	addrs := st.Addresses()
	if len(addrs) < 14 {
		t.Fatalf("the fixture state holds %d addresses, want the origin's own state", len(addrs))
	}
	for _, want := range originRetired() {
		if !slices.Contains(addrs, want) {
			t.Errorf("the fixture state does not hold %s", want)
		}
	}
	// The go_bmb job carries the attribute the removal set keys on, and the
	// containers carry the one the summary prints.
	var raw []byte
	raw, _ = json.Marshal(st)
	if !strings.Contains(string(raw), `"deletion_protection":true`) {
		t.Error("no resource in the fixture state carries deletion_protection")
	}
	// The fixture is the repository root's state: every address is in
	// module.repo, so it can never be mistaken for an installation's.
	for _, a := range addrs {
		if !strings.HasPrefix(a, "module.repo.") {
			t.Errorf("%s is outside module.repo", a)
		}
	}
	// And it holds nothing the labels would disagree with: the two
	// containers are the ones the design names.
	var containers []string
	for _, a := range addrs {
		if rest, ok := strings.CutPrefix(a, "module.repo.google_secret_manager_secret.this["); ok {
			containers = append(containers, strings.TrimSuffix(rest, "]"))
		}
	}
	slices.Sort(containers)
	want := []string{`"claude-oauth-token"`, `"claude-oauth-token-bmb"`, `"github-app-key"`}
	if !slices.Equal(containers, want) {
		t.Errorf("containers = %v, want %v", containers, want)
	}
	// The retired variant's job name is the one the spec derives for it, so
	// the fixture is the origin's real name rather than a placeholder.
	if got := gcp.JobName("acme/webapp", "go_bmb"); !strings.Contains(string(raw), got) {
		t.Errorf("no resource in the fixture state is named %s (the spec's own derived name)", got)
	}
}

// --- Removals and RetireAllowDelete (plan Task 3)

// originRetirements is the origin's retirement set, with the state's own
// attribute values filled in: what Task 5 hands both functions.
func originRetirements(t *testing.T) []Retirement {
	t.Helper()
	st := originState(t)
	rets := Retirements(st.Addresses(), originSpec(t, `agent: { auth: api-key }`))
	FillFromState(st, rets)
	return rets
}

// removalsWant are the five addresses of the origin that leave the state
// before the plan: the two prevent_destroy containers, the two jobs whose
// state still says deletion_protection = true (the orphaned variant's and the
// daily check's) and the registry.
func removalsWant() []string {
	return []string{
		`module.repo.google_artifact_registry_repository.images`,
		`module.repo.google_cloud_run_v2_job.check[0]`,
		`module.repo.google_secret_manager_secret.this["claude-oauth-token"]`,
		`module.repo.google_secret_manager_secret.this["claude-oauth-token-bmb"]`,
		`module.repo.module.workflow["go_bmb"].google_cloud_run_v2_job.this[0]`,
	}
}

// The origin's 29 retired addresses in, the protected 5 out. The other 24
// stay in state so the plan deletes them: taking them out here would plan
// zero deletes and leave a service account, its IAM members and a bucket
// grant alive in GCP with nothing managing them (design §4.2a).
func TestRemovalsKeepsTheAddressesTheApplyMustDelete(t *testing.T) {
	st := originState(t)
	rets := originRetirements(t)
	got := Removals(st.Addresses(), rets)
	want := removalsWant()
	if !slices.Equal(got, want) {
		t.Fatalf("Removals = %q\nwant %q", got, want)
	}
	// Named one by one, because the failure mode is silent: a too-wide
	// Removals produces a clean plan and leftovers in GCP.
	for _, a := range []string{
		`module.repo.module.workflow["go_bmb"].google_service_account.job`,
		`module.repo.module.workflow["go_bmb"].google_service_account_iam_member.operator["` + originMember + `"]`,
		`module.repo.module.workflow["go_bmb"].google_cloud_run_v2_job_iam_member.launcher["` + originMember + `"]`,
		`module.repo.module.workflow["go_bmb"].google_secret_manager_secret_iam_member.job["claude-oauth-token-bmb"]`,
		`module.repo.module.workflow["go_bmb"].google_storage_bucket_iam_member.job`,
		`module.repo.module.workflow["go"].google_secret_manager_secret_iam_member.job["claude-oauth-token"]`,
		`module.repo.google_secret_manager_secret_iam_member.operator["claude-oauth-token ` + originMember + ` viewer"]`,
	} {
		if slices.Contains(got, a) {
			t.Errorf("Removals returned %s; the apply must delete it", a)
		}
		if !slices.ContainsFunc(rets, func(r Retirement) bool { return r.Address == a }) {
			t.Errorf("fixture bug: %s is not in the retirement set", a)
		}
	}
	// And the arithmetic of the origin: 29 retired, 5 state-removed, 24 left
	// for the apply.
	if len(rets) != 29 || len(got) != 5 {
		t.Errorf("the origin is 29 retired and 5 state-removed; got %d and %d", len(rets), len(got))
	}
	// The guard, over a plan that deletes exactly the retirement set, allows
	// exactly the deletes the removal left behind -- and refuses anything
	// else. This is the pair Task 5 wires together.
	var p tf.Plan
	for _, r := range rets {
		if slices.Contains(got, r.Address) {
			continue
		}
		p.ResourceChanges = append(p.ResourceChanges, change(r.Address, "delete"))
	}
	const stray = "module.repo.google_service_account.stray"
	p.ResourceChanges = append(p.ResourceChanges, change(stray, "delete"))
	allow := RetireAllowDelete(&p, rets)
	if want := len(rets) - len(got); len(allow) != want {
		t.Errorf("the guard's allow-list has %d addresses, want the %d the apply deletes: %v", len(allow), want, allow)
	}
	// D3431: the class decides, and the retirement's own set is what the caller
	// takes out of the plan before the class rule reads it. What the set does
	// not name stays in the plan the guard reads — and is refused, because a
	// change whose type the table does not classify is the fail-closed
	// direction.
	judged := tf.WithoutRemovals(&p, allow)
	if !slices.ContainsFunc(judged.ResourceChanges, func(rc tf.ResourceChange) bool {
		return rc.Address == stray
	}) {
		t.Error("the plan the guard reads no longer carries the delete the retirement's set does not name")
	}
	if err := tf.Guard(judged, tf.RemovalFacts{}); err == nil || !strings.Contains(err.Error(), "google_service_account.stray") {
		t.Errorf("the guard allowed a delete outside the retirement set: %v", err)
	}
}

// The resume mechanism (Review Focus 6): an address an earlier run already
// removed is never passed to state rm again, because the filter is what
// keeps the common path clean and the runner would fail on it.
func TestRemovalsSkipsWhatIsAlreadyGone(t *testing.T) {
	st := originState(t)
	rets := originRetirements(t)

	// A run that got as far as the first container and died: that address
	// is out of the state, the rest are not.
	gone := `module.repo.google_secret_manager_secret.this["claude-oauth-token"]`
	var state []string
	for _, a := range st.Addresses() {
		if a != gone {
			state = append(state, a)
		}
	}
	got := Removals(state, rets)
	want := slices.DeleteFunc(slices.Clone(removalsWant()), func(a string) bool { return a == gone })
	if !slices.Equal(got, want) {
		t.Errorf("Removals = %q\nwant %q", got, want)
	}
	// Every one of them gone: a rerun of a run that finished the removals
	// passes nothing at all.
	if got := Removals(nil, rets); len(got) != 0 {
		t.Errorf("an empty state: Removals = %q, want nothing", got)
	}
	all := append(slices.Clone(want), gone)
	if got := Removals(slices.DeleteFunc(slices.Clone(st.Addresses()), func(a string) bool {
		return slices.Contains(all, a)
	}), rets); len(got) != 0 {
		t.Errorf("every protected address already removed: Removals = %q, want nothing", got)
	}
}

// The other direction: every retired container still in state is returned
// (prevent_destroy), and so is every retired job whose state says
// deletion_protection = true — because neither can be deleted by an apply.
func TestRemovalsReturnsEveryProtectedAddressStillInState(t *testing.T) {
	st := originState(t)
	rets := originRetirements(t)
	state := st.Addresses()
	got := Removals(state, rets)
	for _, r := range rets {
		want := r.Protected && slices.Contains(state, r.Address)
		if slices.Contains(got, r.Address) != want {
			t.Errorf("%s: returned %v, want %v (protected %v, in state %v)",
				r.Address, slices.Contains(got, r.Address), want, r.Protected, slices.Contains(state, r.Address))
		}
	}
	// A protected address the state has already lost is not returned: there
	// is nothing to remove, and state rm of it would fail.
	if got := Removals(nil, []Retirement{{
		Address:   `module.repo.google_secret_manager_secret.this["x"]`,
		Protected: true,
	}}); len(got) != 0 {
		t.Errorf("a protected address the state lost: Removals = %q, want nothing", got)
	}
}

// Review B4's invariant, and the reason the rule is per-address rather than
// a property of the set: two retirements differing only in Protected must
// give different answers. The unprotected one is the user who followed
// gcp-setup.md and lowered the protection before editing fugaro.yaml; the
// apply deletes that job, and state-removing it would leave it alive in GCP
// with nothing managing it.
func TestRemovalsKeepsAnUnprotectedJobForTheApply(t *testing.T) {
	addr := `module.repo.module.workflow["go_bmb"].google_cloud_run_v2_job.this[0]`
	state := []string{addr}
	protected := []Retirement{{Address: addr, Kind: "workflow job", Protected: true}}
	unprotected := []Retirement{{Address: addr, Kind: "workflow job", Protected: false}}
	if got := Removals(state, protected); !slices.Equal(got, state) {
		t.Errorf("a protected job: Removals = %q, want it removed from state", got)
	}
	if got := Removals(state, unprotected); len(got) != 0 {
		t.Errorf("an unprotected job: Removals = %q, want it left for the apply", got)
	}

	// The same difference read from the state, so the two functions cannot
	// disagree: only the job whose values say deletion_protection = true is
	// returned.
	pair := []Retirement{
		{Address: `module.repo.module.workflow["gone"].google_cloud_run_v2_job.this[0]`},
		{Address: `module.repo.module.workflow["gone"].google_cloud_run_v2_job.this[1]`},
	}
	FillFromState(protectedState(t), pair)
	if pair[0].Protected || !pair[1].Protected {
		t.Fatalf("fixture bug: %+v / %+v", pair[0], pair[1])
	}
	state = []string{pair[0].Address, pair[1].Address}
	if got := Removals(state, pair); !slices.Equal(got, []string{pair[1].Address}) {
		t.Errorf("Removals = %q, want only the protected job", got)
	}
}

// Sorted, per-address, and never a string that could be read as a flag or
// as "every address": StateRm refuses both, so Removals never hands it one.
func TestRemovalsIsSortedAndNeverTakesAFlagLookingAddress(t *testing.T) {
	state := []string{
		`module.repo.module.workflow["go_bmb"].google_cloud_run_v2_job.this[0]`,
		`module.repo.google_secret_manager_secret.this["a"]`,
		`module.repo.google_secret_manager_secret.this["b"]`,
	}
	rets := []Retirement{
		{Address: state[0], Protected: true},
		{Address: state[1], Protected: true},
		{Address: state[2], Protected: true},
		{Address: "", Protected: true},
		{Address: "-chdir=/tmp", Protected: true},
		{Address: "-state=other.tfstate", Protected: true},
	}
	got := Removals(append(slices.Clone(state), "", "-chdir=/tmp", "-state=other.tfstate"), rets)
	slices.Sort(state)
	if !slices.Equal(got, state) {
		t.Errorf("Removals = %q, want %q", got, state)
	}
	if !slices.IsSorted(got) {
		t.Error("Removals must be sorted")
	}
	// Every address it returns is one it was given: it invents none.
	for _, a := range got {
		if !slices.Contains(state, a) {
			t.Errorf("Removals returned %q, which was not in the state", a)
		}
	}
	if got := Removals(nil, nil); len(got) != 0 {
		t.Errorf("no state and no retirements: Removals = %q", got)
	}
}

// Review D2's second line of defence: Removals filters, but a race (a
// hand-run state rm in another terminal, a partial earlier failure) can
// still make one address vanish between ShowState and the call. The runner
// reports "No matching objects found"; the removal reports that address as
// already gone and finishes the rest. The filter is the mechanism and this
// is the tolerance, and neither replaces the other.
func TestStateRmToleratesAnAddressThatWentAwayBetweenShowStateAndTheCall(t *testing.T) {
	ctx := context.Background()
	addrs := removalsWant()
	var called []string
	stateRm := func(_ context.Context, got ...string) error {
		if len(got) != 1 {
			t.Errorf("state rm called with %d addresses at once (%q); the removal is per-address", len(got), got)
		}
		called = append(called, got[0])
		if got[0] == addrs[1] {
			// Exactly what terraform prints for an address the state no
			// longer holds (internal/e2e/init_test.go:1243 records the same
			// text for the same case).
			return &tf.ExitError{Command: "state rm", Code: 1,
				Stderr: "Error: Invalid target address\n\nNo matching objects found. To view the available instances, use \"terraform state list\".\n"}
		}
		return nil
	}
	removed, gone, err := RemoveFromState(ctx, stateRm, addrs)
	if err != nil {
		t.Fatalf("a vanished address turned the removal into a failure: %v", err)
	}
	if want := append(slices.Clone(addrs[:1]), addrs[2:]...); !slices.Equal(removed, want) {
		t.Errorf("removed = %q, want %q: every address but the one that was already gone", removed, want)
	}
	if !slices.Equal(gone, []string{addrs[1]}) {
		t.Errorf("gone = %q, want the address the state had already lost", gone)
	}
	// It kept going: the address after the vanished one was still removed,
	// in order.
	if !slices.Equal(called, addrs) {
		t.Errorf("state rm was called with %q, want every address in order", called)
	}

	// A real failure is not tolerated, and the caller still learns how far
	// the removal got (design §6's half-failure).
	called = nil
	failed := func(_ context.Context, got ...string) error {
		called = append(called, got[0])
		if got[0] == addrs[1] {
			return &tf.ExitError{Command: "state rm", Code: 1, Stderr: "Error: the state is locked"}
		}
		return nil
	}
	removed, gone, err = RemoveFromState(ctx, failed, addrs)
	if err == nil {
		t.Fatal("a state rm that really failed was tolerated")
	}
	if !slices.Equal(removed, []string{addrs[0]}) || len(gone) != 0 {
		t.Errorf("removed = %q, gone = %q; want the first address removed and nothing tolerated", removed, gone)
	}
	if !slices.Equal(called, addrs[:2]) {
		t.Errorf("the removal kept going after a real failure: %q", called)
	}
	// The text alone is not enough: only terraform's own state rm reports it.
	if _, _, err := RemoveFromState(ctx, func(context.Context, ...string) error {
		return &tf.ExitError{Command: "plan", Code: 1, Stderr: "No matching objects found"}
	}, addrs[:1]); err == nil {
		t.Error("an error from a command that is not state rm was tolerated")
	}
	if _, _, err := RemoveFromState(ctx, func(context.Context, ...string) error {
		return errors.New("no matching objects found")
	}, addrs[:1]); err == nil {
		t.Error("an error that is not terraform's was tolerated")
	}
	// Nothing to do is not an error, and nothing is called.
	removed, gone, err = RemoveFromState(ctx, func(context.Context, ...string) error {
		t.Error("state rm called with no addresses")
		return nil
	}, nil)
	if err != nil || len(removed) != 0 || len(gone) != 0 {
		t.Errorf("an empty removal: %q %q %v", removed, gone, err)
	}
}

// Review Focus 1: a retirement the summary did not name is allowed through.
// The allow-list is the retirement set's own addresses, and nothing else --
// so the guard still refuses a delete the retirement never predicted.
func TestRetireAllowDeleteNeverAllowsAnUnnamedAddress(t *testing.T) {
	rets := originRetirements(t)
	extra := "module.repo.google_service_account.stray"
	// The retirement-set rows this plan deletes are the ones a retirement
	// really deletes: a grant and a service account of the variant that left
	// the configuration. The containers are in the set too, and the point of
	// this test is the addresses it does NOT name, so they are left out here
	// (TestRetireAllowDeleteNeverAllowsAKeptRow is their own case).
	svc := `module.repo.module.workflow["go_bmb"].google_service_account.job`
	bucket := `module.repo.module.workflow["go_bmb"].google_storage_bucket_iam_member.job`
	p := &tf.Plan{ResourceChanges: []tf.ResourceChange{
		change(svc, "delete"),
		change(bucket, "delete"),
		change(extra, "delete"),
		// Not deletes at all: an update, a create, a read, a no-op.
		change(`module.repo.module.workflow["go"].google_cloud_run_v2_job.this[0]`, "update"),
		change(`module.repo.google_secret_manager_secret.this["anthropic-api-key"]`, "create"),
		change(`module.repo.google_artifact_registry_repository.images`, "read"),
		change(`module.repo.google_service_account.build`, "no-op"),
		// A delete of an address that merely looks like one in the set: the
		// same resource with another key.
		change(`module.repo.google_secret_manager_secret.this["claude-oauth-token-bmbx"]`, "delete"),
	}}
	allow := RetireAllowDelete(p, rets)
	want := []string{bucket, svc}
	slices.Sort(want)
	if !slices.Equal(allow, want) {
		t.Fatalf("allow = %q\nwant %q", allow, want)
	}
	if err := tf.Guard(tf.WithoutRemovals(p, allow), tf.RemovalFacts{}); err == nil || !strings.Contains(err.Error(), extra) {
		t.Errorf("the guard with the retirement's allow-list: %v", err)
	}
	// A plan with nothing of the retirement's in it allows nothing at all,
	// and a nil plan is not a panic.
	if got := RetireAllowDelete(p, nil); len(got) != 0 {
		t.Errorf("no retirements: allow = %q", got)
	}
	if got := RetireAllowDelete(nil, rets); len(got) != 0 {
		t.Errorf("no plan: allow = %q", got)
	}
}

// The third wall of "Fugaro never deletes a secret or a secret version"
// (design §6): the rows a retirement keeps -- a secret container and the
// registry, the two whose module declaration carries the
// lifecycle.prevent_destroy that aborts a plan -- are never in the allow-list,
// however the plan came by their delete. Terraform refuses such a plan before
// the guard sees it, which is exactly why this is one line and not a
// mechanism; it is pinned so no later widening of the allow-list can make
// fugaro the thing that permits it.
func TestRetireAllowDeleteNeverAllowsAKeptRow(t *testing.T) {
	rets := originRetirements(t)
	containers := []string{
		`module.repo.google_secret_manager_secret.this["claude-oauth-token"]`,
		`module.repo.google_secret_manager_secret.this["claude-oauth-token-bmb"]`,
	}
	registry := `module.repo.google_artifact_registry_repository.images`
	svc := `module.repo.module.workflow["go_bmb"].google_service_account.job`
	// Both containers are in the set and both are kept: the spec stopped
	// mounting them and the state still has them.
	for _, c := range containers {
		if !slices.ContainsFunc(rets, func(r Retirement) bool { return r.Address == c && r.Kept == KeptSecret }) {
			t.Fatalf("fixture bug: %s is not a kept secret container", c)
		}
	}
	// A kept row the state-derived set does not carry -- the registry, which
	// the configuration still produces -- is the same rule: Kept is what
	// counts, not which of the two sources produced the row.
	rets = append(rets, Retirement{Address: registry, Kind: "image registry", Kept: KeptRegistry})
	p := &tf.Plan{ResourceChanges: []tf.ResourceChange{
		change(containers[0], "delete"),
		change(containers[1], "delete", "create"),
		change(registry, "delete", "create"),
		change(svc, "delete"),
	}}
	allow := RetireAllowDelete(p, rets)
	if !slices.Equal(allow, []string{svc}) {
		t.Fatalf("allow = %q, want only the variant's service account", allow)
	}
	err := tf.Guard(tf.WithoutRemovals(p, allow), tf.RemovalFacts{})
	if err == nil {
		t.Fatalf("the guard allowed the plan with no allow-list entry for the kept rows: %v", allow)
	}
	for _, kept := range append(containers, registry) {
		if !strings.Contains(err.Error(), kept) {
			t.Errorf("the guard's refusal does not name %s: %v", kept, err)
		}
	}
}

// And the other half: the replaces a transition really needs are allowed.
// A replace is ["delete","create"], so it is a delete of an address in the
// set; anything else the plan does to a retired address is not a delete and
// needs no permission.
func TestRetireAllowDeleteAllowsTheReplacesTheTransitionNeeds(t *testing.T) {
	rets := originRetirements(t)
	accessor := `module.repo.module.workflow["go"].google_secret_manager_secret_iam_member.job["claude-oauth-token"]`
	job := `module.repo.module.workflow["go_bmb"].google_cloud_run_v2_job.this[0]`
	p := &tf.Plan{ResourceChanges: []tf.ResourceChange{
		change(accessor, "delete", "create"),
		change(job, "delete"),
		change(`module.repo.module.workflow["go"].google_service_account.job`, "update"),
		change(`module.repo.google_secret_manager_secret.this["claude-oauth-token"]`, "forget"),
	}}
	allow := RetireAllowDelete(p, rets)
	want := []string{accessor, job}
	slices.Sort(want)
	if !slices.Equal(allow, want) {
		t.Errorf("allow = %q\nwant %q", allow, want)
	}
	// The guard accepts it: the replaces and the deletes are the
	// retirement's own, an update of a surviving resource is not a delete,
	// and a forget action -- from a removed block, which destroys nothing --
	// is allowed whatever the allow-list says. That last one is why the
	// retirement's mechanic could be a removed block at all, and why it is
	// not: state rm is the proven one (P3).
	if err := tf.Guard(tf.WithoutRemovals(p, allow), tf.RemovalFacts{}); err != nil {
		t.Errorf("the guard refused the retirement's own plan: %v", err)
	}
	// The allow-list is the guard's, not the plan's: an address the plan
	// deletes twice appears once.
	p.ResourceChanges = append(p.ResourceChanges, change(job, "delete"))
	if got := RetireAllowDelete(p, rets); !slices.Equal(got, want) {
		t.Errorf("allow = %q, want %q with no repeats", got, want)
	}
}

// The other side of "never an address the set does not name": the address a
// plan spells a retired row with is the counted form of the one the set names,
// and the two are one object. A whole root's set is read off a state the
// release behind wrote (X) while its destroy plan, after the module's moved
// blocks, can only spell it X[0] -- so the allow-list has to bridge the two,
// or every repository root refuses to retire on the first update after the
// count, which is the update that retires every root (AS2/J5a; CLAUDE.md's
// HARD RULE that update is the whole upgrade). What the mapping may not do is
// admit a delete the move does not explain: an index the state never held is
// still nobody's.
func TestRetireAllowDeleteFollowsTheModulesMove(t *testing.T) {
	st := originState(t)
	rets := RootRetirements(st, originSpec(t, `agent: { auth: api-key }`))
	const (
		stateRegistry = "module.repo.google_artifact_registry_repository.images"
		stateBuild    = "module.repo.google_service_account.build"
		planRegistry  = stateRegistry + "[0]"
		planBuild     = stateBuild + "[0]"
	)
	for _, a := range []string{stateRegistry, stateBuild} {
		if !slices.ContainsFunc(rets, func(r Retirement) bool { return r.Address == a && r.Kept == "" }) {
			t.Fatalf("fixture bug: %s is not a row the root's retirement deletes", a)
		}
	}
	p := &tf.Plan{ResourceChanges: []tf.ResourceChange{
		change(planRegistry, "delete"),
		change(planBuild, "delete"),
		// The module counts one instance, so no move explains this one.
		change(stateRegistry+"[1]", "delete"),
	}}
	allow := RetireAllowDelete(p, rets)
	want := []string{planBuild, planRegistry}
	slices.Sort(want)
	if !slices.Equal(allow, want) {
		t.Errorf("allow = %q\nwant %q", allow, want)
	}
	if err := tf.Guard(tf.WithoutRemovals(p, allow), tf.RemovalFacts{}); err == nil {
		t.Errorf("the guard admitted the plan with no allowance of the retirement's for %s[1]", stateRegistry)
	}
}

// --- Task 4: Orphans and RetireSet ---------------------------------------

// liveJob is one Cloud Run job as the labels make it, with this
// repository's own marks and the ones its kind carries besides.
func liveJob(t *testing.T, f *cloud, spec RepoSpec, name string, extra map[string]string) {
	t.Helper()
	labels := map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: spec.Label}
	maps.Copy(labels, extra)
	f.run.SetJob(name, labels, "us-east5-docker.pkg.dev/proj-1234/fugaro/acme-webapp:"+name)
}

// liveContainer is one Secret Manager container as `fugaro secrets set`
// wrote it: the container's own labels, and the logical name it holds.
func liveContainer(f *cloud, spec RepoSpec, id, logical string) {
	f.sm.Seed(id, map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: spec.Label, gcp.LabelSecret: logical}, []byte("value"))
}

// The labels are the second source of truth (design §3.1a): an orphan is
// found without any state at all, which is what makes the deletion resumable
// after a run removed the address from the state and then failed.
func TestOrphansReadsTheLabelsNotTheState(t *testing.T) {
	f := newCloud(t)
	spec := originSpec(t, `agent: { auth: api-key }`)
	const name = "fugaro-acme-webapp-go-bmb-56f1e9f74859"
	liveJob(t, f, spec, name, map[string]string{gcp.LabelWorkflow: "go_bmb"})

	rets, notes, warnings, err := Orphans(context.Background(), f.c, spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %q, want none: every call was answered", warnings)
	}
	if len(notes) != 0 {
		t.Errorf("notes = %+v, want none", notes)
	}
	if len(rets) != 1 {
		t.Fatalf("Orphans = %+v, want the one labelled job", rets)
	}
	r := rets[0]
	if r.Address != workflowJobAddress("go_bmb") || r.Kind != "workflow job" {
		t.Errorf("%+v: want the workflow job's own address and kind", r)
	}
	if r.Job != name || r.Region != spec.Region {
		t.Errorf("Job = %q, Region = %q; want the live job's name and the region it was listed in", r.Job, r.Region)
	}
	if !r.Protected || !strings.Contains(r.Cause, "bmb") {
		t.Errorf("%+v: want it protected, with the account the config dropped named", r)
	}
}

// A job of a variant the spec still builds is not an orphan, whatever the
// state says: the repo label alone is shared by every variant, so matching
// on it would delete a surviving variant's job (Review Focus 7).
func TestOrphansNeverReturnsASurvivingVariant(t *testing.T) {
	f := newCloud(t)
	spec := originSpec(t, `agent: { auth: api-key }`)
	liveJob(t, f, spec, "fugaro-acme-webapp-go-abc", map[string]string{gcp.LabelWorkflow: "go"})
	if _, live := spec.Workflows["go"]; !live {
		t.Fatal("fixture bug: the spec builds go")
	}

	rets, _, _, err := Orphans(context.Background(), f.c, spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rets) != 0 {
		t.Fatalf("Orphans = %+v, want nothing: the variant is still deployed", rets)
	}
}

// The check job carries fugaro_role and no fugaro_workflow at all, so it
// needs its own rule: a rule written for workflow jobs alone would leave a
// retired check job alive forever. A repository checks no image of its own any
// more (D3817), so a live one is an orphan whatever fugaro.yaml still says
// about checking.
func TestOrphansCheckJobIsAlwaysAnOrphan(t *testing.T) {
	for _, tc := range []struct {
		name string
		spec RepoSpec
	}{
		{name: "every check off", spec: originSpecCfg(t, noCheckCfg(`agent: { auth: api-key }`))},
		{name: "the workflow still checked", spec: originSpec(t, `agent: { auth: api-key }`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCloud(t)
			if tc.spec.Check != nil {
				t.Fatal("fixture bug: no spec plans a check job any more")
			}
			liveJob(t, f, tc.spec, "fugarochk-acme-webapp-abc", map[string]string{gcp.LabelRole: gcp.RoleCheck})

			rets, _, _, err := Orphans(context.Background(), f.c, tc.spec, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(rets) != 1 || rets[0].Kind != "check job" || rets[0].Job != "fugarochk-acme-webapp-abc" {
				t.Fatalf("Orphans = %+v, want the check job, under fugaro_role=check", rets)
			}
			if rets[0].Address != checkJobAddress() {
				t.Errorf("address = %q, want the check job's own", rets[0].Address)
			}
			if want := "the repository checks no image of its own, so it plans no check job"; !strings.Contains(rets[0].Cause, want) {
				t.Errorf("Cause = %q, want %q", rets[0].Cause, want)
			}
		})
	}
}

// The two rules do not bleed into one another: a job the workflow rule
// judges is not judged by its role, and a job of neither kind is not ours at
// all.
func TestOrphansWorkflowJobRuleIgnoresAFugaroRole(t *testing.T) {
	f := newCloud(t)
	spec := originSpec(t, `agent: { auth: api-key }`)
	// A live variant, with a role label beside its workflow one.
	liveJob(t, f, spec, "fugaro-acme-webapp-go-abc", map[string]string{gcp.LabelWorkflow: "go", gcp.LabelRole: gcp.RoleCheck})
	// Someone else's job in our project, with none of our labels.
	f.run.SetJob("another-team-job", map[string]string{"team": "other"}, "img:1")

	rets, _, _, err := Orphans(context.Background(), f.c, spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rets) != 0 {
		t.Fatalf("Orphans = %+v, want nothing", rets)
	}
}

// A container the current retirement releases still has its address in the
// state, so it is a retirement with the plain-words promise: the design's
// KEPT block.
//
// The spec here is the one the caller read, not the one Readiness handed the
// plan: the CLI passes the unioned spec, and the union produces the address,
// which is the case the test below composes. This one is the floor under it.
func TestOrphansReturnsALabelledContainerNoLongerMounted(t *testing.T) {
	f := newCloud(t)
	spec := originSpec(t, `agent: { auth: api-key }`)
	liveContainer(f, spec, "claude-oauth-token", "claude-oauth-token")

	state := []string{secretContainerAddress("claude-oauth-token")}
	rets, notes, _, err := Orphans(context.Background(), f.c, spec, state)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 0 {
		t.Errorf("notes = %+v, want none: the state still holds the container", notes)
	}
	if len(rets) != 1 {
		t.Fatalf("Orphans = %+v, want the container", rets)
	}
	r := rets[0]
	if r.Kind != "secret container" || r.Logical != "claude-oauth-token" || r.SecretID != "claude-oauth-token" {
		t.Errorf("%+v: want the container, its logical name and its ID", r)
	}
	if r.Kept != KeptSecret || !r.Protected {
		t.Errorf("%+v: want the promise and prevent_destroy's protection", r)
	}
}

// The same container, with the spec Readiness actually hands the plan: the
// union has put the logical name back into spec.Secrets (N4), so
// spec.Addresses() produces the container's address, DiscoverRepo writes an
// import for it and the plan re-creates it. It is adopted, not released --
// design §3.2's "with the union there is no KEPT block in this case" -- and
// nothing may hand its address to the state removal, because that would leave
// a live container unmanaged if the run stopped before the apply (§1: "the
// containers are not removed from anything").
//
// This is the composition of the two tests around it: the state-side
// TestRetirementsOriginTransitionWithTheUnion says a unioned container is
// adopted, and the test above says the label side returns it. Readiness does
// both, and the answer is a note.
func TestOrphansAdoptedContainerIsANoteNotARetirement(t *testing.T) {
	f := newCloud(t)
	spec := originSpec(t, `agent: { auth: api-key }`)
	// What Readiness does with Existing.ExtraSecrets: a live, correctly
	// labelled container is a key of the map the module's for_each reads.
	spec.Secrets["claude-oauth-token"] = "fugaro-aurora-claude-oauth-token"
	liveContainer(f, spec, "claude-oauth-token", "claude-oauth-token")

	state := []string{secretContainerAddress("claude-oauth-token")}
	rets, notes, _, err := Orphans(context.Background(), f.c, spec, state)
	if err != nil {
		t.Fatal(err)
	}
	if len(rets) != 0 {
		t.Errorf("Orphans = %+v, want none: the union makes the plan produce the address", rets)
	}
	if len(notes) != 1 || notes[0].Logical != "claude-oauth-token" {
		t.Fatalf("notes = %+v, want the container as a note", notes)
	}
	if n := len(Removals(state, rets)); n != 0 {
		t.Errorf("Removals = %d addresses, want none: an adopted container is not removed from the state", n)
	}
}

// The convergence rule (review B3): a container an *earlier* retirement
// already released is remembered by nothing but its labels, and there is
// nothing left to do about it. It is a note, so RetireSet is empty, the
// summary is not printed, the gate does not open and --retire is not
// suggested -- the test that stops the recurring summary.
func TestOrphansKeptContainerAloneIsANoteNotARetirement(t *testing.T) {
	f := newCloud(t)
	spec := originSpec(t, `agent: { auth: api-key }`)
	liveContainer(f, spec, "claude-oauth-token", "claude-oauth-token")
	liveContainer(f, spec, "claude-oauth-token-bmb", "claude-oauth-token-bmb")

	rets, notes, _, err := Orphans(context.Background(), f.c, spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rets) != 0 {
		t.Errorf("retirements = %+v, want none: an already-released container is not retired again", rets)
	}
	if len(notes) != 2 {
		t.Fatalf("notes = %+v, want the two the state no longer holds", notes)
	}
	if got := RetireSet(rets, nil); len(got) != 0 {
		t.Errorf("RetireSet = %+v, want empty: a note never makes the set", got)
	}
	for _, n := range notes {
		if n.Kept != KeptSecret || n.SecretID == "" {
			t.Errorf("%+v: a note still carries the promise and the ID the run prints", n)
		}
	}
}

// The container rule asks the spec's own mounts, not the Secrets map
// (design §3.1a, review round 3). Readiness unions every live,
// correctly-labelled container back into spec.Secrets (its ExtraSecrets
// rule, #329), so a map test would skip every container the label list can
// possibly return -- the map holds them all by construction -- and the note
// this call exists to print (a container an earlier retirement released)
// would be unreachable in the real flow.
//
// What the mounts answer is the question §3.1a asks: does any job of the
// configuration still mount this name? A container nothing mounts is what
// the user has to be told about, once and without a retirement.
//
// The union's other half is why the state cannot turn one of these into a
// retirement (review round 7): the same rule that puts the logical name back
// into spec.Secrets puts the address back into spec.Addresses(), so the plan
// re-produces the container and adopts it. The state's own copy of the row
// is the resource the plan keeps, not a leftover, and removing it from the
// state would leave a live container unmanaged. Every container the labels
// find is therefore a note, whether the state holds it or not.
func TestOrphansAsksTheMountsNotTheUnionedSecretsMap(t *testing.T) {
	f := newCloud(t)
	spec := originSpec(t, `agent: { auth: api-key }`)
	// What Readiness does with the live labelled containers it found: both
	// go back into Secrets, one of them (bmb) with no mount left anywhere.
	spec.Secrets["claude-oauth-token-bmb"] = "claude-oauth-token-bmb"
	spec.Secrets["anthropic-api-key"] = "anthropic-api-key"
	// The api-key spec mounts this one, so the union and the mount agree and
	// the container is nobody's: the plan keeps and mounts it.
	liveContainer(f, spec, "anthropic-api-key", "anthropic-api-key")
	// bmb is the convergence case: the union put it back into the plan (it
	// carries prevent_destroy and may not be destroyed), no job mounts it
	// any more, and the state no longer holds it -- exactly the kept
	// container an earlier retirement released.
	liveContainer(f, spec, "claude-oauth-token-bmb", "claude-oauth-token-bmb")
	// And one the labels find that the spec does not know at all: no union
	// covers it either, so it is a note too.
	liveContainer(f, spec, "released-token", "released-token")

	rets, notes, _, err := Orphans(context.Background(), f.c, spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rets) != 0 {
		t.Errorf("rets = %+v, want none: the state holds none of them", rets)
	}
	var got []string
	for _, n := range notes {
		got = append(got, n.Logical)
	}
	if !slices.Equal(got, []string{"anthropic-api-key", "claude-oauth-token-bmb", "released-token"}) {
		t.Errorf("notes = %q, want the two containers no job mounts, and not the one the spec mounts", got)
	}
	for _, n := range notes {
		if n.Kept != KeptSecret || n.SecretID == "" {
			t.Errorf("%+v: a note still carries the promise and the ID the run prints", n)
		}
	}
	// The state does not turn it into a retirement: the union produced its
	// address, so the same run's plan adopts the container it would have
	// removed from the state.
	held := []string{secretContainerAddress("claude-oauth-token-bmb")}
	rets, notes, _, err = Orphans(context.Background(), f.c, spec, held)
	if err != nil {
		t.Fatal(err)
	}
	if len(rets) != 0 {
		t.Errorf("rets = %+v, want none: the state-held container is adopted by the union, not released", rets)
	}
	if n := len(Removals(held, rets)); n != 0 {
		t.Errorf("Removals = %d addresses, want none: nothing label-found is removed from the state", n)
	}
	got = got[:0]
	for _, n := range notes {
		got = append(got, n.Logical)
	}
	if !slices.Equal(got, []string{"anthropic-api-key", "claude-oauth-token-bmb", "released-token"}) {
		t.Errorf("notes = %q, want the same two: the state does not change what a note is", got)
	}
}

// The secret half is a new call, and it must be a label-filtered list: the
// discovery path Gets each logical name of spec.Secrets, which can only find
// a container the new spec still produces (design §3.1a). So the test reads
// the recorded request, not merely the result.
func TestOrphansListsSecretsByLabelNotByExpectedName(t *testing.T) {
	f := newCloud(t)
	spec := originSpec(t, `agent: { auth: api-key }`)
	mounted := ""
	for logical := range spec.Secrets {
		mounted = logical
	}
	if mounted == "" {
		t.Fatal("fixture bug: the api-key spec mounts something")
	}
	liveContainer(f, spec, mounted, mounted)                           // still mounted: not an orphan
	liveContainer(f, spec, "claude-oauth-token", "claude-oauth-token") // no longer mounted
	liveContainer(f, spec, "unrelated", "")                            // ours, but holds no logical name

	rets, notes, _, err := Orphans(context.Background(), f.c, spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range append(append([]Retirement{}, rets...), notes...) {
		got = append(got, r.SecretID)
	}
	if !slices.Equal(got, []string{"claude-oauth-token"}) {
		t.Errorf("found %q, want only the container no spec.Secrets entry names", got)
	}

	var filters []string
	for _, req := range f.sm.Requests() {
		if req.Method != "GET" || !strings.HasSuffix(req.Path, "/secrets") {
			continue
		}
		q, err := url.ParseQuery(req.Query)
		if err != nil {
			t.Fatal(err)
		}
		filters = append(filters, q.Get("filter"))
	}
	want := "labels.fugaro=managed AND labels.fugaro_repo=" + spec.Label
	if !slices.Equal(filters, []string{want}) {
		t.Errorf("the list filters were %q, want exactly %q: a Get by logical name cannot find an orphan", filters, want)
	}
}

// A refused label call is a false-negative risk, never a silent one (design
// §3.1a): the warning names the call, the permission and the gcloud command
// that answers by hand, the run continues with the state-derived set, and
// "nothing could be checked" cannot be read as "there is nothing to retire".
func TestOrphansReportsARefusedLabelCallInsteadOfSilence(t *testing.T) {
	f := newCloud(t)
	spec := originSpec(t, `agent: { auth: api-key }`)
	f.run.FailListWith = 403
	f.sm.FailListWith = 403

	rets, notes, warnings, err := Orphans(context.Background(), f.c, spec, nil)
	if err != nil {
		t.Fatalf("a refused read is not an error: %v", err)
	}
	if len(rets) != 0 || len(notes) != 0 {
		t.Fatalf("Orphans = %+v / %+v, want the state-derived set only (empty here)", rets, notes)
	}
	if len(warnings) != 2 {
		t.Fatalf("warnings = %q, want one per call", warnings)
	}
	for i, want := range []struct{ call, permission, gcloud string }{
		{"the repository's Cloud Run jobs", "run.jobs.list", "gcloud run jobs list --project " + spec.GCPProject},
		{"the repository's secrets", "secretmanager.secrets.list", "gcloud secrets list --project " + spec.GCPProject},
	} {
		w := warnings[i]
		for _, part := range []string{want.call, want.permission, want.gcloud, "will not be named"} {
			if !strings.Contains(w, part) {
				t.Errorf("warning %d = %q, want it to name %q", i+1, w, part)
			}
		}
	}
	// And the caller can tell the two apart: an empty set with a warning is
	// not an empty set with none.
	if warnings == nil {
		t.Error("warnings must not be nil-and-indistinguishable from a clean run")
	}
}

// Orphans is read-only, and it needs nothing but the clients the repository
// root already builds: a jobs.list and a secrets.list, and no delete, patch
// or run anywhere. It runs under --plan-only too, because listing changes
// nothing.
func TestOrphansIsReadOnlyAndNeedsOneClient(t *testing.T) {
	f := newCloud(t)
	spec := originSpec(t, `agent: { auth: api-key }`)
	liveJob(t, f, spec, "fugaro-acme-webapp-go-bmb-56f1e9f74859", map[string]string{gcp.LabelWorkflow: "go_bmb"})
	liveContainer(f, spec, "claude-oauth-token", "claude-oauth-token")
	f.run.SetJobFaults(gcpfake.JobFaults{})
	f.run.FailDeleteWith = 0

	if _, _, _, err := Orphans(context.Background(), f.c, spec, []string{secretContainerAddress("claude-oauth-token")}); err != nil {
		t.Fatal(err)
	}
	for _, req := range append(f.run.Requests(), f.sm.Requests()...) {
		if req.Method != "GET" {
			t.Errorf("Orphans made a %s %s: it is read-only", req.Method, req.Path)
		}
	}
	if len(f.run.Requests()) != 1 || len(f.sm.Requests()) != 1 {
		t.Errorf("calls = %d jobs + %d secrets, want exactly one of each", len(f.run.Requests()), len(f.sm.Requests()))
	}
	if got := f.sm.Deleted(); len(got) != 0 {
		t.Errorf("Deleted = %q: fugaro never deletes a secret", got)
	}
	if got := f.sm.Destroyed(); len(got) != 0 {
		t.Errorf("Destroyed = %q: fugaro never destroys a version", got)
	}
	if got := f.run.JobDeletes(); len(got) != 0 {
		t.Errorf("JobDeletes = %q: discovery deletes nothing", got)
	}
}

// The union: deduplicated by address, with the fields Orphans read live
// winning, and the state's own reading of protection kept -- the state is
// what says whether an ordinary apply can delete the address at all.
func TestRetireSetDeduplicatesAndPrefersTheLiveFields(t *testing.T) {
	job := workflowJobAddress("go_bmb")
	fromState := []Retirement{
		{Address: job, Kind: "workflow job", Cause: "from the state", Protected: false},
		{Address: `module.repo.module.workflow["go_bmb"].google_service_account.job`, Kind: "service account"},
	}
	fromLabels := []Retirement{
		{Address: job, Kind: "workflow job", Job: "fugaro-acme-webapp-go-bmb-56f1e9f74859", Region: "us-east5", Protected: true},
		{Address: checkJobAddress(), Kind: "check job", Job: "fugarochk-acme-webapp-abc", Region: "us-east5", Protected: true},
	}
	got := RetireSet(fromLabels, fromState)
	if len(got) != 3 {
		t.Fatalf("RetireSet = %+v, want three rows", got)
	}
	// Sorted by address, so module.repo.google_… comes before
	// module.repo.module.workflow[…]: the check job, the deduplicated
	// workflow job, the state's own service account.
	if got[0].Address != checkJobAddress() || got[0].Kind != "check job" || got[0].Job != "fugarochk-acme-webapp-abc" {
		t.Errorf("%+v: an address only the labels know is added as it is", got[0])
	}
	if got[1].Address != job {
		t.Fatalf("the union is not the set of addresses: %+v", got)
	}
	if got[1].Job != "fugaro-acme-webapp-go-bmb-56f1e9f74859" || got[1].Region != "us-east5" {
		t.Errorf("%+v: the live fields must win", got[1])
	}
	if got[1].Protected || got[1].Cause != "from the state" {
		t.Errorf("%+v: protection and the cause stay the state's own", got[1])
	}
	// A row the state holds and the labels do not is not dropped.
	if got[2].Address != fromState[1].Address {
		t.Errorf("%+v: the state's own rows are kept", got)
	}
}

// A note is not a retirement: the container an earlier run left behind is
// still in Secret Manager with nothing managing it, which the run says in its
// own line -- but it is not an address to remove, delete or confirm, so it
// never reaches the set the gate, the summary and --retire are decided on.
//
// The set is non-empty here (the state's own row for a job) and Orphans'
// two lists are checked against each other, so the assertion can fail: a set
// that was empty, or a fixture with no retirements at all, would contain no
// note whatever the code did (review round 4).
func TestRetireSetNeverCountsANote(t *testing.T) {
	f := newCloud(t)
	spec := originSpec(t, `agent: { auth: api-key }`)
	liveContainer(f, spec, "claude-oauth-token", "claude-oauth-token")
	rets, notes, _, err := Orphans(context.Background(), f.c, spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) == 0 {
		t.Fatal("fixture bug: the container must come back as a note")
	}
	for _, n := range notes {
		for _, r := range rets {
			if r.Address == n.Address {
				t.Errorf("%s is both a retirement and a note: %+v", n.Address, rets)
			}
		}
	}

	state := []Retirement{{
		Address: workflowJobAddress("app"), Kind: "workflow job",
		Job: "fugaro-acme-webapp-app-1", Region: "us-east5", Protected: true,
	}}
	got := RetireSet(rets, state)
	if len(got) != 1 || got[0].Address != state[0].Address {
		t.Fatalf("RetireSet = %+v, want the state's own retirement alone", got)
	}
	for _, n := range notes {
		if slices.ContainsFunc(got, func(r Retirement) bool { return r.Address == n.Address }) {
			t.Errorf("the note %s is in the retirement set: %+v", n.Address, got)
		}
	}
}

// --- The mix's own convergence (B2)

// TestDeployedSecretIDsReadsEveryJobsMounts: the read G4's delete decision is
// made from, on the shapes a real installation's jobs have — a job mounting
// one container, a job mounting none, and both kinds of env entry in one list
// (a plain value beside a mount). Every job of the installation is read, not
// only the ones this installation's own labels name: a job of the release
// behind is the one a copy has to stay alive for.
func TestDeployedSecretIDsReadsEveryJobsMounts(t *testing.T) {
	f := newCloud(t)
	spec := InstallationSpec{Project: "proj-1234", FugaroProject: "acme", Region: "us-east5"}
	copyID := gcp.ProjectSecretID("acme", "npm-token")
	f.run.AddJob("fugaro-acme-app-app", "2", "4Gi")
	f.run.SetJobSecretRefs("fugaro-acme-app-app", map[string]string{"NPM_TOKEN": copyID})
	f.run.SetJobEnv("fugaro-acme-app-app", map[string]string{"PLAIN": "a-value"})
	// A job with no mount at all, and one that mounts a container of another
	// repository: neither names this installation's copy.
	f.run.AddJob("fugaro-acme-api-api", "2", "4Gi")
	f.run.SetJobEnv("fugaro-acme-api-api", map[string]string{"OTHER": "a-value"})

	ids, answered, warning := DeployedSecretIDs(context.Background(), f.c, spec)
	if warning != "" {
		t.Fatalf("the read answered %q for a listing that worked", warning)
	}
	if !answered {
		t.Fatalf("the read answered %v for a listing that worked, want the IDs to be the installation's own mounts", ids)
	}
	if len(ids) != 1 || !ids[copyID] {
		t.Fatalf("ids = %v, want exactly %s", ids, copyID)
	}
}

// TestDeployedSecretIDsWithoutAClientWarns: no client is a question that was
// never asked, so it answers like a refused listing — no IDs and the warning —
// and never the empty set a caller reads as "nothing names it" before deleting
// a container.
func TestDeployedSecretIDsWithoutAClientWarns(t *testing.T) {
	spec := InstallationSpec{Project: "proj-1234", FugaroProject: "acme", Region: "us-east5"}
	for name, c := range map[string]*Clients{"no clients": nil, "no run client": {}} {
		ids, answered, warning := DeployedSecretIDs(context.Background(), c, spec)
		if answered || len(ids) != 0 || warning == "" {
			t.Fatalf("%s answered %v with warning %q, want no IDs and the warning", name, ids, warning)
		}
		if !strings.Contains(warning, "gcloud run jobs list") {
			t.Errorf("%s: the warning names no way to check by hand: %q", name, warning)
		}
	}
}

// --- RootRetirements (M2, D2303)

// TestRootRetirementsReturnsEveryAddressOfTheRoot: a whole root's retirement is
// the state's own addresses and nothing else -- the set difference Retirements
// computes is the wrong question here, because the repository's fugaro.yaml
// still declares every workflow whose jobs are going (M2, D2303).
//
// Four facts are pinned, and the last three are what the flow does with the
// rows: every address of the state is in the set; a job is a "workflow job"
// (what the Cloud Run API delete keys on) even though its variant is still
// deployed, which is exactly the address the ordinary set difference refuses to
// call one (M3); the registry carries no promise and is not protected, so the
// plan's own delete covers it; and the secret containers are unchanged, kept
// and protected, so the state removal takes them out and nothing destroys them.
func TestRootRetirementsReturnsEveryAddressOfTheRoot(t *testing.T) {
	spec := originSpec(t, `agent: { auth: api-key }`)
	st := originState(t)
	rets := RootRetirements(st, spec)
	if len(rets) != len(st.Addresses()) {
		t.Fatalf("RootRetirements returned %d rows for a state of %d addresses", len(rets), len(st.Addresses()))
	}
	at := map[string]Retirement{}
	for _, r := range rets {
		at[r.Address] = r
	}
	for _, a := range st.Addresses() {
		if _, ok := at[a]; !ok {
			t.Errorf("the state holds %s and the root's retirement does not name it", a)
		}
	}
	const (
		// The fixture state is the one the release behind wrote, and IM3's
		// count moved this address to images[0] afterwards: the row is
		// classified the same either way (retirement reads the type and the
		// name), and what the flow does with it is what this test is about.
		registry  = "module.repo.google_artifact_registry_repository.images"
		container = `module.repo.google_secret_manager_secret.this["claude-oauth-token"]`
		liveJob   = `module.repo.module.workflow["go"].google_cloud_run_v2_job.this[0]`
		checkJob  = "module.repo.google_cloud_run_v2_job.check[0]"
	)
	for _, a := range []string{liveJob, checkJob} {
		if got := at[a].Kind; got != "workflow job" && got != "check job" {
			t.Errorf("%s: Kind = %q, want the kind the API delete keys on", a, got)
		}
		if _, ok := JobDeleteLabels(spec, at[a]); !ok {
			t.Errorf("%s: the API delete has no label set for it, so a protected one would be left alive with nothing managing it", a)
		}
	}
	if r := at[registry]; r.Kept != "" || r.Protected {
		t.Errorf("the registry row is Kept=%q Protected=%v, want neither: the root's registry is destroyed by the plan", r.Kept, r.Protected)
	}
	if r := at[container]; r.Kept != KeptSecret || !r.Protected {
		t.Errorf("the container row is Kept=%q Protected=%v, want M1's promise and a state removal", r.Kept, r.Protected)
	}
	for _, r := range rets {
		if r.Cause != RootRetiredCause {
			t.Errorf("%s: Cause = %q, want the one sentence every row of this set carries", r.Address, r.Cause)
		}
	}
	// The removal set is what the flow state-removes before the destroy plan:
	// the containers and the protected jobs, and NOT the registry, which the
	// plan has to be able to delete.
	removals := Removals(st.Addresses(), rets)
	if !slices.Contains(removals, container) || !slices.Contains(removals, liveJob) {
		t.Errorf("Removals = %q, want the containers and the protected jobs", removals)
	}
	if slices.Contains(removals, registry) {
		t.Errorf("Removals names the registry (%q): taking it out of the state would leave it alive, unmanaged and undeleted", removals)
	}
	// And the split puts the registry and every job where the flow expects
	// them: the registry in the apply's group, the jobs in the API's.
	api, apply, kept := RetireSplit(st.Addresses(), spec, rets)
	for _, want := range []string{liveJob, checkJob} {
		if !slices.ContainsFunc(api, func(r Retirement) bool { return r.Address == want }) {
			t.Errorf("%s is not in the API group (%+v)", want, api)
		}
	}
	if !slices.ContainsFunc(apply, func(r Retirement) bool { return r.Address == registry }) {
		t.Errorf("the registry is not in the apply group: %+v", apply)
	}
	if len(kept) != 3 {
		t.Errorf("kept = %d rows, want the origin's three secret containers", len(kept))
	}
}

// TestRetireBuildAccountWaitsOnOpenLease: the whole-root retirement destroys
// the repository's build account, so a build of that repository still running
// holds the retirement for a later update (D3816, BuildInFlight). The account's
// own address is what the hold is for, and the hold is read from the
// repository's OWN build leases -- so a lease of another repository, one past
// its deadline, and a settled or released one are all nothing to wait for, and
// a read that fails holds.
func TestRetireBuildAccountWaitsOnOpenLease(t *testing.T) {
	spec := originSpec(t, `agent: { auth: api-key }`)
	if spec.Slug == "" {
		t.Fatal("the spec names no slug, so a build lease could not be read for it")
	}
	// The retirement the hold is about really does carry the account: this is
	// the row a destroy plan deletes, and the reason a build under it may not
	// be taken away.
	const account = "module.repo.google_service_account.build"
	rets := RootRetirements(originState(t), spec)
	if !slices.ContainsFunc(rets, func(r Retirement) bool { return r.Address == account }) {
		t.Fatalf("the root's retirement does not name %s, so there is nothing for the hold to be about", account)
	}

	f := gcpfake.NewRTDB(t)
	db, err := rtdb.New(f.URL, rtdb.Auth{IDToken: func() string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now()
	put := func(slug, id string, l budget.BuildLease) {
		l.Repo, l.ID = slug, id
		f.Set(budget.PathBuildLease(slug, id), l)
	}

	// No lease at all: nothing to wait for, and the retirement is unchanged.
	if lease, running, warning := BuildInFlight(ctx, db, spec, now); running || warning != "" {
		t.Fatalf("with no lease: running=%v warning=%q lease=%+v, want neither", running, warning, lease)
	}
	// A build of this repository, still inside its deadline: the account stays.
	put(spec.Slug, "b-1", budget.BuildLease{State: budget.BuildLeaseOpen, By: "owner@example.com", Exp: now.Add(time.Hour).UnixMilli()})
	lease, running, warning := BuildInFlight(ctx, db, spec, now)
	if !running || warning != "" {
		t.Fatalf("with an open lease: running=%v warning=%q, want a build to wait for", running, warning)
	}
	if lease.ID != "b-1" || lease.By != "owner@example.com" {
		t.Errorf("the lease the hold names is %+v, want the one the database holds", lease)
	}
	// Another repository's build is not this one's.
	other := spec
	other.Slug = spec.Slug + "-other"
	if _, running, _ := BuildInFlight(ctx, db, other, now); running {
		t.Error("another repository's open lease held this repository's retirement")
	}
	// A lease past its deadline is a build the reclaim gives back, not one to
	// wait for; a settled or released one is a build that ended.
	put(spec.Slug, "b-1", budget.BuildLease{State: budget.BuildLeaseOpen, Exp: now.Add(-time.Minute).UnixMilli()})
	if _, running, _ := BuildInFlight(ctx, db, spec, now); running {
		t.Error("a lease past its deadline held the retirement: that build is the reclaim's")
	}
	for _, state := range []string{budget.BuildLeaseSettled, budget.BuildLeaseReleased} {
		put(spec.Slug, "b-1", budget.BuildLease{State: state, Exp: now.Add(time.Hour).UnixMilli()})
		if _, running, _ := BuildInFlight(ctx, db, spec, now); running {
			t.Errorf("a %s lease held the retirement, want a build that ended to hold nothing", state)
		}
	}
	// The read that fails holds too, and names the repository whose build
	// nobody could see: the account may not be destroyed under it.
	f.DenyRead(budget.PathBuildLeases(spec.Slug))
	if _, running, warning := BuildInFlight(ctx, db, spec, now); running || !strings.Contains(warning, spec.Name) {
		t.Errorf("an unreadable database: running=%v warning=%q, want a hold naming %s", running, warning, spec.Name)
	}
	// An installation with no budget backend has no lease to read at all.
	if _, running, warning := BuildInFlight(ctx, nil, spec, now); running || warning != "" {
		t.Errorf("no database: running=%v warning=%q, want the caller's own answer", running, warning)
	}
}

// TestLiftRegistryPreventDestroyLiftsTheBlockItFindsAndRefusesAGuess: a copy
// of the module with no block -- what the release behind writes since
// ground-rules DG3 (D3430, an Artifact Registry repository is recreatable) --
// has nothing to lift and is left byte for byte alone; a copy that does carry
// the block, a tree from a release before DG3, has it taken out and nothing
// else changed; and a copy that carries it more than once is refused rather
// than edited.
//
// The copy is a fixture since ground-rules UO6: the module is the release
// behind's own, left in the repository root's workdir and opened there
// (ReuseWorkdir), so what this reads is never a tree the binary ships -- it
// ships none. The fixture is that module's registry resource, its blockless
// form being the one DG3 left.
func TestLiftRegistryPreventDestroyLiftsTheBlockItFindsAndRefusesAGuess(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gcp", "modules", "repo", "registry.tf")
	before := []byte(`resource "google_artifact_registry_repository" "images" {
  count = var.repo.derived_image ? 1 : 0

  project       = var.project
  location      = var.region
  repository_id = var.repo.registry.repository_id
  format        = "DOCKER"
}

resource "google_artifact_registry_repository_iam_member" "build_images" {
  count = var.repo.derived_image ? 1 : 0

  role   = "roles/artifactregistry.writer"
  member = "serviceAccount:${google_service_account.build[0].email}"
}
`)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "gcp", "roots", "repo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, before, 0o600); err != nil {
		t.Fatal(err)
	}
	wd, err := ReuseWorkdir(dir, "repo")
	if err != nil {
		t.Fatal(err)
	}
	// Nothing to lift: the destroy plan of the whole-root retirement runs on
	// the module as the release behind wrote it, and the file comes back
	// unchanged.
	if err := LiftRegistryPreventDestroy(wd); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("lifting a block that is not there rewrote the module:\n--- want ---\n%s\n--- got ---\n%s", before, after)
	}
	// A copy from before DG3: the block goes out of the resource, byte for
	// byte the one block, with the resource, its cleanup policies and the
	// grants below it untouched.
	guarded := strings.Replace(string(before),
		`resource "google_artifact_registry_repository" "images" {`+"\n",
		`resource "google_artifact_registry_repository" "images" {`+registryPreventDestroy, 1)
	if !strings.Contains(guarded, registryPreventDestroy) {
		t.Fatalf("fixture bug: the guarded copy does not carry the block:\n%s", guarded)
	}
	if err := os.WriteFile(path, []byte(guarded), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := LiftRegistryPreventDestroy(wd); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil {
		t.Fatal(err)
	} else if string(got) != string(before) {
		t.Errorf("the rewrite changed more than the block:\n--- want ---\n%s\n--- got ---\n%s", before, got)
	}
	// A module that is not the one this function knows: two blocks are a
	// refusal, not "whichever lifecycle block is there" being dropped.
	twice := strings.Replace(guarded, registryPreventDestroy, registryPreventDestroy+registryPreventDestroy, 1)
	if err := os.WriteFile(path, []byte(twice), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := LiftRegistryPreventDestroy(wd); err == nil {
		t.Error("lifting a module that carries the block twice succeeded, want a refusal")
	} else if b, err := os.ReadFile(path); err != nil {
		t.Fatal(err)
	} else if string(b) != twice {
		t.Error("the refusal rewrote the module anyway")
	}
}

// TestRootRetirementsIgnoresTheSpecsOwnAddresses is the difference from
// Retirements, stated as a test: a shared repository's spec still produces
// every address of its root (its fugaro.yaml declares its workflows), and the
// whole root is retired anyway -- the state decides, never the difference.
func TestRootRetirementsIgnoresTheSpecsOwnAddresses(t *testing.T) {
	spec := originSpec(t, `agent: { auth: api-key }`)
	st := originState(t)
	if got := Retirements(st.Addresses(), spec); len(got) == len(st.Addresses()) {
		t.Fatalf("fixture bug: the spec produces nothing the state holds, so this test cannot tell the two sets apart")
	}
	if got := RootRetirements(st, spec); len(got) != len(st.Addresses()) {
		t.Errorf("RootRetirements = %d rows, want the state's %d addresses whatever the spec produces", len(got), len(st.Addresses()))
	}
}

// TestLegacyBuildAccountIDNamesTheReleaseBehind pins the frozen derivation: an
// installation updated from a release that planned per-repository build
// accounts still holds one under google_service_account.build, and the row
// that retires it must name it exactly as that release created it, or an
// operator is told the wrong account leaves. The literal is the one the gcp
// package's own TestNewNamesOfRealSlugs pinned before the derivation moved
// here with the build chain (D3817).
func TestLegacyBuildAccountIDNamesTheReleaseBehind(t *testing.T) {
	slug, err := task.Slug("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := legacyBuildAccountID(slug), "fugaro-b-acme-sandbox-78cbc6a5"; got != want {
		t.Errorf("legacyBuildAccountID(%q) = %q, want %q", slug, got, want)
	}
}
