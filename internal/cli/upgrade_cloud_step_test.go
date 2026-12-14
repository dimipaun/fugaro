package cli

//fugaro:labels upgrade

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// providersConfig is a providers and model_prices block the job-config-copy
// tests append to the rig's local config (the shape docs/multi-model.md
// §2 shows): one provider, openrouter, allowed to see acme/app's code, and
// one price override.
const providersConfig = "providers:\n  openrouter: { kind: anthropic-compat, base_url: https://openrouter.ai/api, auth: bearer, secret: openrouter-api-key, models: [\"deepseek/*\"], allow_data_to: [acme/app] }\n" +
	"model_prices:\n  deepseek/deepseek-v4-flash: { input_per_m: 0.14, output_per_m: 0.28 }\n"

// stubCurrentRefresh appends base_images and build records that make
// acme/app's refresh plan current (TestUpgradeRerunWhenCurrentIsNothingToDo's
// setup), so a run at a person's own terminal reaches jobConfigCopyNote
// without being asked to confirm anything.
func stubCurrentRefresh(t *testing.T, r *anchorModeRig) {
	t.Helper()
	r.appendConfig(t, "base_images: {base: "+managedRef("base", "0.5.1")+"}\n")
	putWorkflowRecordFrom("app", "0.5.1", managedRef("base", "0.5.1"))
	putWorkflowRecordFrom("api", "0.5.1", managedRef("base", "0.5.1"))
}

// runCloudStep is the cloud step itself, which is what most of the cases below
// are about: U4 of docs/plugin-user-scope/implementation-plan.md retires
// `fugaro update` and the step answers to the converge's checkout stage now
// (init_checkout_upgrade.go), so they drive it the way the stage does — the
// door's own command and flags (newUpdateCmdWith, so a flag a case passes is
// read exactly as the door reads it), the step context the engine builds for it
// (stepCtx), the step's own line (printStep) and the exit a failed step gives
// the run. What went with the command is the loop over several paths, the
// per-checkout summary and the checkout's own "nothing to do" line: `fugaro
// update` onboards one repository, and the mode that answers read-only is
// `fugaro update --check`, which the cases that are about that mode go through.
func runCloudStep(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	out, errOut := &syncBuf{}, &syncBuf{}
	o := &initOptions{}
	cmd := newUpdateCmdWith(o)
	cmd.SetContext(context.Background())
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(out)
	cmd.SetErr(errOut)
	if err := cmd.ParseFlags(args); err != nil {
		t.Fatalf("fugaro update %q: %v", args, err)
	}
	path := "."
	if rest := cmd.Flags().Args(); len(rest) > 0 {
		path = rest[0]
	}
	loc, ok := pluginwire.Locate(path)
	if !ok {
		t.Fatalf("%s is not in a checkout, so there is no checkout for the step to run on", path)
	}
	u := &stepCtx{cmd: cmd, w: out, loc: loc,
		o: stepOptions{yes: o.yes, refresh: refreshOptions{
			imageSource: o.imageSource, expectDigests: o.expectDigests, cloud: o.cloud,
			in: cmd.InOrStdin(), out: out}},
		agent: agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin()))}
	r := cloudStep(context.Background(), u)
	r.name = "cloud"
	printStep(out, r)
	if r.state != stepFailed {
		return out.String(), errOut.String(), nil
	}
	code := r.code
	if code == 0 {
		code = ExitUserError
	}
	return out.String(), errOut.String(), &ExitError{Code: code, Err: errors.New(r.reason)}
}

// upgradeRigWithGitHubAppID is upgradeRig with acme/app's github_app_id set
// and the runs bucket switched to a file:// directory of the test's own,
// carrying the installation's project marker. Every other upgrade test
// stubs the refresh's own reload step (fakeSteps), which never actually
// computes a repository spec or opens the runs bucket, so it never needs
// either; jobConfigCopyNote calls infra.Workflow and openCloudFor directly,
// unstubbed, so it does (the rig's runs_bucket name has no real gs:// bucket
// behind it).
func upgradeRigWithGitHubAppID(t *testing.T) *anchorModeRig {
	t.Helper()
	fakeTerraform(t)
	convergeEnv(t, "0.5.1")
	r := newAnchorModeRig(t, refreshYAML, false)
	r.appendConfig(t, "  acme/app: { provider: github, workflows: [app], github_app_id: \"12345\" }\n")
	runs := t.TempDir()
	r.appendConfig(t, "bucket_url: file://"+runs+"\n")
	marker, err := json.Marshal(infra.ProjectMarker{Version: 1, Name: "aurora", GCPProject: "proj-1234"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(runs, "fugaro"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runs, "fugaro", "project.json"), marker, 0o644); err != nil {
		t.Fatal(err)
	}
	return r
}

// jobConfigCopyJobName is the job jobConfigCopyNote reads for acme/app's
// workflow (refreshYAML has two, "api" and "app", which sort in that order),
// at the default Claude account (gcp.JobName's variant collapses to the bare
// workflow name for it).
func jobConfigCopyJobName(t *testing.T, workflow string) string {
	t.Helper()
	slug, err := task.Slug("github", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	return gcp.JobName(slug, workflow)
}

// jobConfigCopyBaseline is a deployed job's env when it was last deployed
// from exactly today's local config and fugaro.yaml: the GitHub App ID and
// the budget mode (upgradeRigWithGitHubAppID's rig sets no budget, providers
// or model_prices by default). The GitHub App ID is compared like every other
// local-config field now (review follow-up, PR #324), and the mode is one
// whatever the config holds (AB5: every job names it, and a config with no
// budget block names observe), so every job-config-copy test below starts
// here and adds only the one field it means to test, rather than risk an
// incidental "added FUGARO_GITHUB_APP_ID" or "added FUGARO_BUDGET_MODE" diff
// it never meant to exercise.
func jobConfigCopyBaseline() map[string]string {
	return map[string]string{"FUGARO_GITHUB_APP_ID": "12345", infra.BudgetModeEnv: "observe"}
}

// setJobConfigCopyEnv creates (or replaces) the fake job jobConfigCopyNote
// reads for workflow, with jobConfigCopyBaseline merged with extra (extra
// wins on a shared key).
func setJobConfigCopyEnv(t *testing.T, r *anchorModeRig, workflow string, extra map[string]string) {
	t.Helper()
	job := jobConfigCopyJobName(t, workflow)
	r.run.SetJob(job, nil, "img")
	env := jobConfigCopyBaseline()
	maps.Copy(env, extra)
	r.run.SetJobEnv(job, env)
}

// TestJobConfigCopyMountNoteIsSilentWithoutAProjectScopeName: the clause is
// about the names this repository may mount from the project's container, so
// with none of them there is nothing it could tell a reader and it returns
// "" — a note that stayed silent when every name resolves to the
// repository's own container, which is what makes the mount-only case above
// worth printing at all.
func TestJobConfigCopyMountNoteIsSilentWithoutAProjectScopeName(t *testing.T) {
	if got := jobConfigCopyMountNote(nil); got != "" {
		t.Errorf("the mount clause is not silent with no project-scope name: %q", got)
	}
	if got := jobConfigCopyMountNote([]string{}); got != "" {
		t.Errorf("the mount clause is not silent with an empty list: %q", got)
	}
	if got := jobConfigCopyMountNote([]string{"github-app-key"}); !strings.Contains(got, "github-app-key") {
		t.Errorf("the mount clause does not name the project-scope name: %q", got)
	}
}

// TestUpgradeCloudCopyNoteNeverReadsTheCloudUnderCheck: --check makes no cloud
// call (U6); the job-config-copy note must not change that, even when
// providers and model_prices are configured, by reading the fake Cloud Run
// server directly. A coding agent's session has its own test
// (TestUpgradeInAnAgentSessionRunsTheCloudStep): since AG5c it runs the step,
// and the note is read there like anywhere else.
//
// Mutation (run, restore): in cloudStep's --check branch, call
// jobConfigCopyNote(ctx, ...) directly instead of only printing
// checkJobCopyCaveat: this test fails, finding a request on r.run.
// Both rigs below use upgradeRigWithGitHubAppID, not the plain upgradeRig:
// its working file:// bucket and github_app_id let jobConfigCopyNote run to
// completion (reaching r.run) if it were wrongly called here, so
// r.run.Requests() actually catches a violation instead of the call merely
// failing earlier at an unrelated, un-faked gs:// bucket.
//
// Mutation (verified, run and restored): in cloudStep's --check branch, also
// call `jobConfigCopyNote(ctx, u.loc.Root, u.o.refresh.cloud)` and print it:
// the "check" subtest fails, finding two GET requests on r.run (the job's
// FUGARO_MODEL_PROVIDERS and FUGARO_MODEL_PRICES).
func TestUpgradeCloudCopyNoteNeverReadsTheCloudUnderCheckOrAgent(t *testing.T) {
	t.Run("check", func(t *testing.T) {
		r := upgradeRigWithGitHubAppID(t)
		r.appendConfig(t, providersConfig)
		stubCurrentRefresh(t, r)
		setJobConfigCopyEnv(t, r, "api", nil)
		out, _, err := executeStdin(t, "", "update", "--check")
		if ExitCode(err) != ExitUserError {
			t.Fatalf("exit %d\n%s", ExitCode(err), out)
		}
		if !strings.Contains(out, "note: "+checkJobCopyCaveat) {
			t.Fatalf("missing the --check caveat:\n%s", out)
		}
		if len(r.run.Requests()) != 0 {
			t.Fatalf("--check read the cloud: %+v", r.run.Requests())
		}
	})
}

// TestUpgradeCloudCheckCaveatFiresEvenWithAnEmptyLocalConfig: the caveat
// used to key off whether the local config currently sets providers or
// model_prices, so an owner who had just removed every provider locally
// (the job may still carry the old ones) saw nothing under --check; it now
// fires whenever a real cloud step would run, whatever the local config
// currently holds.
//
// Mutation (verified, run and restored): put back
// `&& (len(lc.Providers) > 0 || len(lc.ModelPrices) > 0)` on the printed
// branch in cloudStep: this test fails, finding no caveat.
func TestUpgradeCloudCheckCaveatFiresEvenWithAnEmptyLocalConfig(t *testing.T) {
	r, _ := upgradeRig(t) // refreshYAML's local config sets no providers, model_prices or budget at all
	fakeSteps(t, "", nil)
	out, _, err := executeStdin(t, "", "update", "--check")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d\n%s", ExitCode(err), out)
	}
	if !strings.Contains(out, "note: "+checkJobCopyCaveat) {
		t.Fatalf("missing the --check caveat with an empty local config:\n%s", out)
	}
	if len(r.run.Requests()) != 0 {
		t.Fatalf("--check read the cloud: %+v", r.run.Requests())
	}
}

// TestJobConfigCopyNoteReportsCloudFailedInsteadOfGoingSilent: review
// follow-up (PR #324, NIT): jobConfigCopyNote returned "" for any non-nil
// verdict from resolveCloudRepo, treating a real cloudFailed error (a bad
// fugaro.yaml or origin, an unreadable local config) the same as a U9 skip
// (no fugaro.yaml, a teammate checkout): silence that looks like "the
// copies match". Calls jobConfigCopyNote directly (not through the full
// upgrade command, whose own earlier cloudCheck call would normally catch
// the same cloudFailed condition first and stop the checkout before
// jobConfigCopyNote ever runs): this isolates the one path where
// resolveCloudRepo's own verdict reaches jobConfigCopyNote's v != nil
// branch, whatever lets it get there in a real run (a file changing between
// the cloud step's own check and this one, for instance).
//
// Mutation (verified, run and restored): change `if v.state == cloudFailed`
// to `if false`: this test fails, finding "".
func TestJobConfigCopyNoteReportsCloudFailedInsteadOfGoingSilent(t *testing.T) {
	upgradeRigWithGitHubAppID(t)
	loc, ok := pluginwire.Locate(".")
	if !ok {
		t.Fatal("not a checkout")
	}
	testutil.Git(t, loc.Root, "remote", "remove", "origin")
	line, detail := jobConfigCopyNote(t.Context(), loc.Root, cloudOptions{})
	if !strings.Contains(line, "could not check the job's config copy (") {
		t.Fatalf("jobConfigCopyNote = %q, want a could-not-check line for resolveCloudRepo's cloudFailed", line)
	}
	if !strings.Contains(detail, "could not check the job's config copy (") {
		t.Fatalf("jobConfigCopyNote detail = %q, want the same could-not-check sentence the line carries", detail)
	}
}

// upgradeRig is an onboarded checkout of acme/app (two workflows, both on
// the one base kind) whose local config records no base image yet, at
// version 0.5.1, with no claude; it returns the rig and the checkout's top
// as the checkout stage sees it.
func upgradeRig(t *testing.T) (*anchorModeRig, string) {
	t.Helper()
	fakeTerraform(t) // builds with go, which convergeEnv takes off PATH
	convergeEnv(t, "0.5.1")
	r := newAnchorModeRig(t, refreshYAML, true)
	loc, ok := pluginwire.Locate(".")
	if !ok {
		t.Fatal("the rig is not a checkout")
	}
	return r, loc.Root
}

// The cloud step's own half of AG5c is TestAgentMayApply's arm: the step runs
// the refresh in a coding agent's session like any other run, and the refusal
// that named the command to run in a terminal is gone.

func TestUpgradeCheckSeesTheCloudWithoutTouchingIt(t *testing.T) {
	r, root := upgradeRig(t)
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(t.TempDir(), "none.json"))
	noRecordReads(t)
	ran := fakeSteps(t, "", nil)
	out, _, err := executeStdin(t, "", "update", "--check")
	// The step reads the project's own list (U10): one repository here, named
	// with its own verdict.
	if ExitCode(err) != ExitUserError || !strings.Contains(out, "cloud: stale: 1 repository: 1 stale; acme/app: base images to move: base: none recorded; this release pins it by digest through proj-1234/fugaro-ghcr") {
		t.Fatalf("exit %d\n%s", ExitCode(err), out)
	}
	if len(*ran) != 0 || len(r.calls(t)) != 0 {
		t.Fatalf("the cloud was touched: %q", *ran)
	}
	if _, err := os.Stat(filepath.Join(root, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Fatal("--check wrote the settings")
	}
}

// TestUpgradeHandsTheRefreshTheDoorsOwnOptions: the step hands the refresh the
// options the door parsed and nothing of its own — the run's own answer, which
// is no answer at all: the person at the terminal confirms a step and nothing
// is typed, so the options carry yes false. The order the run took its steps in
// and its per-checkout summary were the retired command's (U4): the converge
// decides the order now, and its own tests pin it.
func TestUpgradeHandsTheRefreshTheDoorsOwnOptions(t *testing.T) {
	_, _ = upgradeRig(t)
	var seen *initOptions
	old := newRefreshSteps
	newRefreshSteps = func(r *initRun, e *initEngine, p *refreshPlan) refreshSteps {
		seen = r.o
		return refreshSteps{
			base:     func(context.Context) error { return nil },
			reload:   func(context.Context) (*refreshTarget, error) { return &refreshTarget{lc: p.lc, cfg: p.cfg}, nil },
			checkJob: func(context.Context, *refreshTarget) error { return nil },
			builds:   func(context.Context, *refreshTarget) error { return nil },
		}
	}
	t.Cleanup(func() { newRefreshSteps = old })
	fakeTerminal(t)
	out, _, err := runCloudStep(t)
	if err != nil || seen == nil || seen.yes || !strings.Contains(out, "cloud: done") {
		t.Fatalf("%v, options %+v\n%s", err, seen, out)
	}
}

// TestCloudFailureNamesTheRerunLine: a failing refresh fails the step, in one
// line naming the refresh's own stop and the command that runs this checkout
// again — the door and the flags the user passed, the checkout named with the
// flag this door names one with (--repo). The "once that is fixed, rerun:" line
// beside it was the retired command's summary (U4).
func TestCloudFailureNamesTheRerunLine(t *testing.T) {
	_, root := upgradeRig(t)
	fakeSteps(t, "check job", &ExitError{Code: ExitRemoteError, Err: errors.New("Cloud Run refused the update")})
	fakeTerminal(t)
	out, _, err := runCloudStep(t)
	if ExitCode(err) != ExitRemoteError {
		t.Fatalf("exit %d\n%s", ExitCode(err), out)
	}
	for _, want := range []string{
		"cloud: failed: Cloud Run refused the update; fugaro image refresh stopped at step 3 (check job), steps finished: preflight, base; once that is fixed, rerun fugaro update --repo " + root + ": finished steps say No changes",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "in this checkout") {
		t.Errorf("the stop names refresh's own rerun:\n%s", out)
	}
}

func TestUpgradeTeammateSkipsTheCloud(t *testing.T) {
	_, _ = upgradeRig(t)
	ran := fakeSteps(t, "", nil)
	out, _, err := runCloudStep(t, "--config", filepath.Join(t.TempDir(), "none.yaml"))
	if err != nil || len(*ran) != 0 || !strings.Contains(out, "cloud: skipped: no local project config selects this checkout") {
		t.Fatalf("%v, steps %q\n%s", err, *ran, out)
	}
}

// TestUpgradeRerunWhenCurrentIsNothingToDo: with this release's own pin
// recorded and nothing to rebuild, the cloud step is current — no base to copy
// and no build — and the write path touches neither terraform nor the registry.
// The line the run printed about the checkout ("nothing to do") was the retired
// command's; what the checkout is left as, byte for byte, is what this case is
// about (U2 of docs/plugin-user-scope/implementation-plan.md, D949).
func TestUpgradeRerunWhenCurrentIsNothingToDo(t *testing.T) {
	r, root := upgradeRig(t)
	// This release's own pin, recorded with the owner it is checked
	// against: the entry is current, so nothing is copied and nothing is
	// rebuilt (design §3.6).
	r.appendConfig(t, "image_source: ghcr.io/"+refreshOwner+"\nbase_images: {base: "+pinnedRef("base", "0.5.1")+"}\n")
	putWorkflowRecordFrom("app", "0.5.1", pinnedRef("base", "0.5.1"))
	putWorkflowRecordFrom("api", "0.5.1", pinnedRef("base", "0.5.1"))
	settings := filepath.Join(root, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(wiredAt("v0.5.1")), 0o644); err != nil {
		t.Fatal(err)
	}
	fakeSteps(t, "", nil)
	fakeTerminal(t)
	out, _, err := runCloudStep(t)
	if err != nil || convergeRead(t, settings) != wiredAt("v0.5.1") ||
		!strings.Contains(out, "cloud: current: no base image to pin and no image to rebuild") {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(r.calls(t)) != 0 || len(r.ar.Requests()) != 0 {
		t.Fatalf("the cloud touched terraform or the registry:\n%s", out)
	}
}

// TestUpgradeCloudCheckFailureIsAFailedStep: a real local-file error
// (cloudFailed) stops the checkout in every mode, --check included, never a
// skip (binding note from past reviews of this feature); the refresh itself
// is never attempted when cloudCheck already found the checkout broken.
func TestUpgradeCloudCheckFailureIsAFailedStep(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		exit int
	}{
		{"check", []string{"--check"}, ExitUserError},
		{"the plain door", []string{}, ExitUserError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, root := upgradeRig(t)
			testutil.Git(t, root, "remote", "remove", "origin")
			ran := fakeSteps(t, "", nil)
			out, _, err := runCloudStep(t, tc.args...)
			if ExitCode(err) != tc.exit || !strings.Contains(out, "cloud: failed:") || !strings.Contains(out, "origin") ||
				strings.Contains(out, "stopped at step 1") {
				t.Fatalf("exit %d, want %d\n%s", ExitCode(err), tc.exit, out)
			}
			if len(*ran) != 0 {
				t.Fatalf("the refresh ran after cloudCheck already found a real error: %q", *ran)
			}
		})
	}
}

// TestUpgradeCloudFailedFailsInAnAgentSession: since AG5c the cloud step reads
// its verdict in every session, so a real local-file error (a checkout with no
// origin) is a failed step there too rather than a skip, exactly as it is on a
// terminal with a marker-less run (TestUpgradeCloudCheckFailureIsAFailedStep).
func TestUpgradeCloudFailedFailsInAnAgentSession(t *testing.T) {
	_, root := upgradeRig(t)
	testutil.Git(t, root, "remote", "remove", "origin")
	t.Setenv("CLAUDECODE", "1")
	ran := fakeSteps(t, "", nil)
	out, _, err := runCloudStep(t)
	if ExitCode(err) != ExitUserError || !strings.Contains(out, "cloud: failed:") || !strings.Contains(out, "origin") {
		t.Fatalf("exit %d, want %d\n%s", ExitCode(err), ExitUserError, out)
	}
	if len(*ran) != 0 {
		t.Fatalf("the refresh ran after cloudCheck already found a real error: %q", *ran)
	}
}

// TestUpgradeRefreshesTheNamedCheckoutNotTheWorkingDirectory: run from
// another directory, `fugaro update --repo <root>` refreshes root — the
// checkout the door named, not the one the process is sitting in.
// Mutation (run, restore): in cloudStep, ro.dir = "" instead of u.loc.Root.
func TestUpgradeRefreshesTheNamedCheckoutNotTheWorkingDirectory(t *testing.T) {
	_, root := upgradeRig(t)
	t.Chdir(t.TempDir())
	ran := fakeSteps(t, "", nil)
	fakeTerminal(t)
	out, _, err := runCloudStep(t, root)
	if err != nil || len(*ran) == 0 || !strings.Contains(out, "cloud: done") || !strings.Contains(out, "fugaro image refresh of acme/app is done") {
		t.Fatalf("%v, steps %q\n%s", err, *ran, out)
	}
}

// TestUpgradePassesTheCloudFlagsToTheRefresh: --config, --project, --region,
// --workflow, --image-source and --expect-digest reach the refresh.
// Mutation (run, restore): in cloudStep, ro := refreshOptions{} instead of
// u.o.refresh.
func TestUpgradePassesTheCloudFlagsToTheRefresh(t *testing.T) {
	r, _ := upgradeRig(t)
	var seen *initOptions
	var plan *refreshPlan
	old := newRefreshSteps
	newRefreshSteps = func(run *initRun, e *initEngine, p *refreshPlan) refreshSteps {
		seen, plan = run.o, p
		return refreshSteps{
			base:     func(context.Context) error { return nil },
			reload:   func(context.Context) (*refreshTarget, error) { return &refreshTarget{lc: p.lc, cfg: p.cfg}, nil },
			checkJob: func(context.Context, *refreshTarget) error { return nil },
			builds:   func(context.Context, *refreshTarget) error { return nil },
		}
	}
	t.Cleanup(func() { newRefreshSteps = old })
	fakeTerminal(t)
	digest := "go=sha256:" + strings.Repeat("a", 64)
	out, _, err := runCloudStep(t, "--config", r.cfg, "--project", "aurora", "--region", "us-east5",
		"--image-source", "ghcr.io/acme", "--expect-digest", digest)
	if err != nil || seen == nil {
		t.Fatalf("%v\n%s", err, out)
	}
	c := seen.cloud
	if c.config != r.cfg || c.project != "aurora" || c.region != "us-east5" || seen.imageSource != "ghcr.io/acme" ||
		len(seen.expectDigests) != 1 || seen.expectDigests[0] != digest {
		t.Fatalf("flags not passed: cloud %+v, image source %q, digests %q", c, seen.imageSource, seen.expectDigests)
	}
	// --workflow was the retired command's, and the checkout stage's refresh
	// options carry none (init_checkout_upgrade.go): the converge's cloud step
	// refreshes every workflow in fugaro.yaml, and picking one is `fugaro image
	// refresh --workflow`'s own (U4).
	if len(plan.workflows) != 2 {
		t.Fatalf("workflows %q, want every workflow in the file", plan.workflows)
	}
}

// TestUpgradeCheckBlockedIsAFailureWithTheRerunLine: a custom base blocks the
// refresh, so --check reports it stale (exit 1, never skipped), and the
// reason carries the command that clears the block. That command is the
// converge and not `--check` again (U10): the fix is the edit the reason
// names, which a check writes nothing of, so its rerun line is the plain
// `fugaro update`.
// Mutations (run, restore): M15 return stepSkipped for cloudBlocked in the
// --check switch; M17 pass "" as the rerun in cloudStep's cloudCheck call.
func TestUpgradeCheckBlockedIsAFailureWithTheRerunLine(t *testing.T) {
	r, root := upgradeRig(t)
	r.appendConfig(t, "base_images: {base: "+refreshHost+"/fugaro-base/fugaro-base:dev-abc}\n")
	ran := fakeSteps(t, "", nil)
	out, _, err := executeStdin(t, "", "update", "--check")
	if ExitCode(err) != ExitUserError || len(*ran) != 0 || !strings.Contains(out, "cloud: stale:") || strings.Contains(out, "cloud: skipped") {
		t.Fatalf("exit %d, steps %q\n%s", ExitCode(err), *ran, out)
	}
	if again := selfCommand() + " update"; !strings.Contains(out, again) || strings.Contains(out, "--check "+root) {
		t.Fatalf("the reason lacks the rerun line %q, or still names a --check rerun:\n%s", again, out)
	}
}

// TestUpgradeCheckCurrentCloudIsCurrent: every kind on this release's base
// is "current" under --check, not stale or skipped. The entry has to be
// this release's pin — the recorded owner and the digest through the remote
// repository — and not the copy an earlier CLI made at the same version,
// which is stale (B3, TestUpgradeSaysTheBaseMustMoveForACopiedEntryAtTheSameVersion).
// Mutation (run, restore): return stepStale for cloudCurrent in the --check
// switch.
func TestUpgradeCheckCurrentCloudIsCurrent(t *testing.T) {
	r, _ := upgradeRig(t)
	r.appendConfig(t, "image_source: ghcr.io/dimipaun\nbase_images: {base: "+pinnedRef("base", "0.5.1")+"}\n")
	fakeSteps(t, "", nil)
	out, _, err := executeStdin(t, "", "update", "--check")
	if !strings.Contains(out, "cloud: current:") {
		t.Fatalf("%v\n%s", err, out)
	}
}

// TestUpgradeSaysTheBaseMustMoveForACopiedEntryAtTheSameVersion is B3 on
// the check mode's offline path: an installation whose entry is the copy an
// earlier CLI made, at this very version, still needs the migration, so
// --check must not answer "no base image to pin and no image to rebuild"
// and leave it unmigrated. The reason names the shape rather than a value
// it does not have.
func TestUpgradeSaysTheBaseMustMoveForACopiedEntryAtTheSameVersion(t *testing.T) {
	r, _ := upgradeRig(t)
	r.appendConfig(t, "base_images: {base: "+managedRef("base", "0.5.1")+"}\n")
	fakeSteps(t, "", nil)
	out, _, err := executeStdin(t, "", "update", "--check")
	if ExitCode(err) != ExitUserError || !strings.Contains(out, "cloud: stale:") ||
		!strings.Contains(out, "base: "+managedRef("base", "0.5.1")+"; this release pins it by digest through proj-1234/fugaro-ghcr") {
		t.Fatalf("exit %d\n%s", ExitCode(err), out)
	}
}

// TestUpdateIgnoresBothImageNames: the deploy writes the catalog entry's name
// into the job under both spellings of the stamp for one release (D4067), from
// the published catalog, which the note's own spec is built without, so neither
// key may read as drift (it would print a STALE note on every plain update that
// running `update --repo .` never clears).
func TestUpdateIgnoresBothImageNames(t *testing.T) {
	job := map[string]string{infra.ImageNameEnv: "standard", infra.LegacyImageEntryEnv: "standard", "FUGARO_BUDGET_MODE": "enforce"}
	now := map[string]string{infra.ImageNameEnv: "", infra.LegacyImageEntryEnv: "", "FUGARO_BUDGET_MODE": "enforce"}
	if got := scalarConfigDiff(job, now); got != "" {
		t.Fatalf("an image-name stamp read as drift: %q", got)
	}
}
