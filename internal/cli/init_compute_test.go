package cli

//fugaro:labels init

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// The compute stage (design compute-backend §8.1 task 6). It is the owner's
// step, and the only step that is neither a project, a secret nor a checkout's
// own file: what it provisions is money (a NAT's hours, a billable image build)
// and permanent, so its confirmation is a person at a real terminal, with
// nothing typed at them (T7, docs/no-prompt-policy), and no flag reaches it
// (T11).
//
// The rig is the whole converge with --provision-batch: the run accounts come
// from the project (a service account carrying a Fugaro job display name), the
// installation's outputs come from the fake terraform, and the Scheduler fake
// records the preload rebuild.

// computePin is the base image the installation pins: through the remote
// repository, the shape 57a measured on 2026-10-15 (§7.2). It is the image
// the preload pulls onto the boot image, so the pin must be there for the
// root to have anything to build from.
const computePin = "us-east5-docker.pkg.dev/proj-1234/" + infra.GhcrRegistry + "/acme/fugaro-base:1.2.3"

// computeSocketGIDLabel is the label name the stage reads back through the
// root's outputs (infra.ComputeOutputs.PreloadSocketGIDLabel). It is spelled
// here rather than imported because it is the module's string and not this
// package's: the module publishes it and
// TestComputeModuleRecordsTheSocketGID holds the three files together.
const computeSocketGIDLabel = "socket-gid"

// computeRig is the ordinary init rig with a state bucket, a base pin, a run
// account and the preload rebuild's job, ready for --provision-batch.
func computeRig(t *testing.T) *initRig {
	t.Helper()
	r := newInitRig(t)
	computeReady(t, r)
	return r
}

// computeReady is what a rig needs beyond the installation for this stage: the
// state bucket (this root has a state of its own), the pinned base image, the
// run account a repository root would have created, the preload rebuild's job,
// and the root's own outputs. It is apart from computeRig so a test whose
// installation is a rig of its own -- one whose roles the grants node holds --
// can have the same extras.
func computeReady(t *testing.T, r *initRig) {
	t.Helper()
	computeReadyWith(t, r, computePin)
}

// computeReadyWith is computeReady for an installation whose base image is the
// caller's own: the rig's own pin is the release pin through the remote
// repository, and a test about the batch block needs a base of the
// installation's own registry (an empty pin is an installation that has none).
// The root's outputs follow the pin, since the family is derived from it
// (infra.PreloadedImage).
func computeReadyWith(t *testing.T, r *initRig, pin string) {
	t.Helper()
	r.stateBucket()
	// The installation's pin, recorded by the run that pinned it.
	if pin != "" {
		r.appendConfig(t, "base_images:\n  "+config.BaseKind+": "+pin+"\n")
	}
	// The run-class account a repository root would have created: the only
	// kind of account the compute root accepts as a run account.
	r.iam.AddServiceAccount(initProject, "fugaro-acme-web@proj-1234.iam.gserviceaccount.com", "Fugaro job acme/sandbox web")
	// The rebuild job the compute root creates; the stage starts it once the
	// apply is done. It lives in the SCHEDULER region and not in the
	// installation's, which is the whole point of that input: Cloud Scheduler
	// does not serve us-east5 (the rig's region), so the module creates the
	// job in us-east4 -- the location gcp.SchedulerRegion names for it -- and
	// a stage that started it in the installation's region would be asking
	// for a job that is not there.
	r.sched.SetJob(initProject, "us-east4", infra.PreloadSchedulerJob,
		"https://cloudbuild.googleapis.com/v1/projects/proj-1234/builds", "fugaro-preload@proj-1234.iam.gserviceaccount.com")
	// The compute root's own outputs. They are scripted for this root alone:
	// the installation's answer is a different one (a root's name is the
	// script key's suffix).
	r.script["output@compute"] = map[string]any{"stdout": computeOutputsJSONFor(t, pin)}
	// The machine's login unit is this release's, so the converge's unit step
	// (O9) has nothing to do. It is part of the rig rather than of a test: a
	// plan-only run plans the FIRST stage with something to do, so a rig whose
	// unit were missing would take that slot from the compute stage and the
	// guard these tests drive would never be planned — the refusal below would
	// pass for a reason it does not name.
	unitFileAt(t, currentUnit(t).Text, time.Now())
	r.save(t)
}

// computeOutputsJSON is what the compute root's `terraform output -json`
// answers: the image the preload built, and the names the stage reports.
func computeOutputsJSON(t *testing.T) string {
	t.Helper()
	return computeOutputsJSONFor(t, computePin)
}

// computeOutputsJSONFor is computeOutputsJSON for an installation whose base
// pin is the caller's: the preloaded family is derived from that pin
// (infra.PreloadedImage), which is what the module's own local computes.
func computeOutputsJSONFor(t *testing.T, pin string) string {
	t.Helper()
	vals := map[string]string{
		"preload_image": infra.PreloadedImage(pin),
		// The label each generation records its socket gid under. A name and
		// not a value: the gid is read off the builder VM by the build and
		// written onto the image it makes (preload.sh), so no root output can
		// carry it and this root's answer is the key the read-back needs.
		"preload_socket_gid_label": computeSocketGIDLabel,
		"reaper_account":           infra.ReaperAccountID + "@" + initProject + ".iam.gserviceaccount.com",
		"reaper_role":              "projects/" + initProject + "/roles/" + infra.ReaperRoleID,
		"preload_account":          infra.PreloadAccountID + "@" + initProject + ".iam.gserviceaccount.com",
		"preload_scheduler_job":    infra.PreloadSchedulerJob,
		"network":                  infra.DefaultNetwork(initProject),
		"subnetwork":               infra.DefaultSubnetwork(initProject, "us-east5"),
	}
	out := map[string]any{}
	for k, v := range vals {
		out[k] = map[string]any{"value": v, "type": "string", "sensitive": false}
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// computeCalls are the terraform subcommands run in the compute root's own
// workdir, in order. The rig's calls() reads the args alone, and the workdir
// is what tells this root's calls from the installation's.
func computeCalls(t *testing.T, r *initRig) [][]string {
	t.Helper()
	dir, err := infra.ComputeWorkdir(os.Getenv, initProject)
	if err != nil {
		t.Fatal(err)
	}
	// Both sides resolved: faketerraform records os.Getwd(), which answers a
	// path with every symlink followed, and the workdir is built from
	// $XDG_STATE_HOME (under $TMPDIR in the rig). On macOS those differ --
	// /var is a symlink to /private/var -- so an unresolved comparison finds
	// none of this root's calls.
	dir = resolvedPath(dir)
	b, err := os.ReadFile(r.log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out [][]string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line == "" {
			continue
		}
		var c struct {
			Args []string `json:"args"`
			Dir  string   `json:"dir"`
		}
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatal(err)
		}
		if d := resolvedPath(c.Dir); d == dir || strings.HasPrefix(d, dir+string(filepath.Separator)) {
			out = append(out, c.Args)
		}
	}
	return out
}

// resolvedPath is path with the symlinks in it followed. A path that does not
// exist is returned as it is: only the comparison needs it resolved, not the
// caller.
func resolvedPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

// subcommands are the subcommands of calls, in order.
func subcommands(calls [][]string) []string {
	var out []string
	for _, c := range calls {
		out = append(out, c[0])
	}
	return out
}

// The whole stage: a run that asks for the provisioning and types the
// project's name plans the root, shows the summary, applies it in the root's
// own workdir and state prefix, and starts the preload rebuild at once.
func TestComputeStageProvisionsAfterATypedConfirmation(t *testing.T) {
	r := computeRig(t)
	fakeTerminal(t)
	out, _, err := executeStdin(t, initProjectName+"\n", "setup", "--provision-batch")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	calls := computeCalls(t, r)
	if got := subcommands(calls); !slices.Equal(got, []string{"version", "init", "plan", "show", "apply", "output"}) {
		t.Fatalf("terraform calls in the compute workdir = %q\n%s", got, out)
	}
	init := calls[1]
	if !slices.Contains(init, "-backend-config=prefix="+infra.StatePrefixCompute) {
		t.Errorf("the compute root does not have a state of its own: %q", init)
	}
	if runs := r.sched.Runs(); len(runs) != 1 || !strings.Contains(runs[0], infra.PreloadSchedulerJob) {
		t.Errorf("the preload rebuild was started %v, want once", runs)
	}
	if !strings.Contains(out, "provisions the Batch compute backend") {
		t.Errorf("the confirmation did not say what it provisions:\n%s", out)
	}
	// The parenthetical is the plan's own counts sentence and nothing after
	// it. counts.String() already ends in "updates", so a literal suffix left
	// in the format string renders "…(0 imports, 14 creates, 0 updates to
	// create)" on the one screen that authorizes billable resources.
	if !regexp.MustCompile(`scheduled Cloud Build \(\d+ imports, \d+ creates, \d+ updates(, \d+ deletes, \d+ replaces)?\)`).MatchString(out) {
		t.Errorf("the confirmation's counts are not the plan's own sentence:\n%s", out)
	}
	if !strings.Contains(out, infra.PreloadedImage(computePin)) {
		t.Errorf("the preloaded image's name was not reported:\n%s", out)
	}
	// The socket gid's label travels with the image's name, and the stage says
	// so on the screen that reports the provisioning: a run's `--group-add`
	// needs the gid the image records under that label, and a stage that
	// dropped the key would leave the read-back (Check 57b, `doctor`) with the
	// family alone. The value itself is the build's, never the stage's.
	if !strings.Contains(out, computeSocketGIDLabel) {
		t.Errorf("the socket gid's label was not reported:\n%s", out)
	}
	// The tfvars are the installation's own readings, not the defaults: the
	// run accounts come from the project, the repository and the roles from
	// the installation's outputs, and the COS family from Google's project.
	vars := computeTfvars(t, r)
	for k, want := range map[string]any{
		"project":              initProject,
		"region":               "us-east5",
		"run_accounts":         []any{"serviceAccount:fugaro-acme-web@proj-1234.iam.gserviceaccount.com"},
		"registry_repository":  infra.GhcrRegistry,
		"base_image":           computePin,
		"base_project":         "batch-custom-image",
		"base_family":          "batch-cos-stable-official",
		"build_submitter_role": "projects/" + initProject + "/roles/fugaroBuildSubmitter",
		// The window the scheduled rebuild replaces a stale image inside.
		"preload_refresh_days": infra.PreloadRefreshDaysDefault,
		"network":              "projects/" + initProject + "/global/networks/default",
		"subnetwork":           "projects/" + initProject + "/regions/us-east5/subnetworks/default",
		// The scheduler region, resolved and not defaulted: the config names
		// none, and Cloud Scheduler does not serve the installation's us-east5,
		// so the root's Scheduler jobs are created in the nearest location it
		// does serve (gcp.SchedulerRegion). The installation's region is NOT
		// this value, and a tfvars that wrote it there is an apply that fails
		// at the reaper's sweep.
		"scheduler_region": "us-east4",
	} {
		if got := vars[k]; !equalJSON(got, want) {
			t.Errorf("tfvars[%q] = %v, want %v", k, got, want)
		}
	}
}

// TestComputeRootTakesTheLaunchersTheModuleGrants: the compute root's
// var.launchers is the run's whole launcher list -- the operators the derive
// builds, the admins among them, because an admin operates too -- and it is the
// same list the installation and repository roots take
// (infra.tfvars.go's launchersWithOperators). The two lists still reach this
// root apart, and its var.operators hold actAs on the preload account and
// nothing else (modules/compute/iam.tf, design compute-backend §8.1 task 6), but
// the admins are NOT subtracted back out of var.launchers: a member on both
// lists would lose roles/batch.jobsEditor relative to the shape before the
// rename, and an installation whose two lists hold the same person -- the roster
// defaultMembers writes for a one-person installation, and where the migration's
// collapse to the highest role leaves every launcher who was also an operator
// (update_access.go's highestProject) -- would provision a launcher list of
// nobody.
//
// Mutation (subtract the admins here again, roles.go's removed launcherOnly):
// the one-person case below plans a launcher list of nobody and fails, and the
// first case loses the admin.
func TestComputeRootTakesTheLaunchersTheModuleGrants(t *testing.T) {
	t.Run("the signed-in operators' account", func(t *testing.T) {
		const person = "fugaro-person-operator@proj-1234.iam.gserviceaccount.com"
		r, _ := accessRig(t, nil, nil, nil, nil)
		r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"person_operator_account": person})}
		computeReady(t, r)
		fakeTerminal(t)
		out, _, err := executeStdin(t, "", "setup", "--provision-batch")
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := members(computeTfvars(t, r)["launchers"]); !slices.Contains(got, "serviceAccount:"+person) {
			t.Errorf("the compute root's launchers are %v, want %s among them", got, person)
		}
	})
	t.Run("a launcher and an admin", func(t *testing.T) {
		const launcher, admin = "user:run@example.com", "user:root@example.com"
		// The installation's own outputs hold both, which is what an
		// installation whose roles moved to the node looks like: the derive's
		// two lists are the node's, and a run told about both is a run whose
		// review announced them (update_access.go's heldAccess).
		r, db := accessRig(t, nil, nil, []string{launcher, admin}, []string{admin})
		db.Set(accesslib.PathNode, accessNodeDoc(
			projectGrant(launcher, accesslib.RoleOperator),
			projectGrant(admin, accesslib.RoleAdmin)))
		computeReady(t, r)
		fakeTerminal(t)
		out, _, err := executeStdin(t, "", "setup", "--provision-batch")
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		// The compute root's own variable: the whole launcher list, which is
		// what the module's launcher grant is for_each over, and the admins
		// where the module expects the operators.
		vars := computeTfvars(t, r)
		if got := members(vars["launchers"]); !slices.Equal(got, []string{admin, launcher}) {
			t.Errorf("the compute root's launchers are %v, want %v: the module grants roles/batch.jobsEditor and serviceAccountUser on the run accounts to this list, and an admin operates too\n%s",
				got, []string{admin, launcher}, out)
		}
		if got := members(vars["operators"]); !slices.Equal(got, []string{admin}) {
			t.Errorf("the compute root's operators are %v, want %v: they hold actAs on the preload account\n%s", got, []string{admin}, out)
		}
		// And the installation's own apply is untouched by that reading: its
		// launchers are the two lists unioned, which is what they were before
		// the rename and what an operator who may cancel a run needs
		// (launchersWithOperators).
		v := r.tfvars(t)
		if got := members(v["launchers"]); !slices.Equal(got, []string{admin, launcher}) {
			t.Errorf("the installation's launchers are %v, want %v: the rename moves no IAM there either\n%s",
				got, []string{admin, launcher}, out)
		}
		if got := members(v["operators"]); !slices.Equal(got, []string{admin}) {
			t.Errorf("the installation's operators are %v, want %v\n%s", got, []string{admin}, out)
		}
	})

	t.Run("an admin group", func(t *testing.T) {
		// The derive takes the group as an admin alone; the module refuses a
		// service account among its launchers.
		got := batchLaunchers([]string{"user:run@example.com"}, []string{"group:admins@example.com", "user:run@example.com", "serviceAccount:ci@proj-1234.iam.gserviceaccount.com"})
		if want := []string{"group:admins@example.com", "user:run@example.com"}; !slices.Equal(got, want) {
			t.Errorf("the launchers are %v, want %v", got, want)
		}
		const root, group = "user:root@example.com", "group:admins@example.com"
		r, db := accessRig(t, nil, []string{group}, []string{group, root}, []string{group, root})
		db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(root, accesslib.RoleAdmin)))
		computeReady(t, r)
		fakeTerminal(t)
		if out, _, err := executeStdin(t, "", "setup", "--provision-batch"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := members(computeTfvars(t, r)["launchers"]); !slices.Equal(got, []string{group, root}) {
			t.Errorf("the compute root's launchers are %v, want the admin group among them", got)
		}
	})

	t.Run("one person on both lists", func(t *testing.T) {
		// The one-person installation: the migration collapses a launcher who
		// was also an operator into the one admin grant, and the derive puts
		// that member back in both lists, so the config's terraform.operators
		// and terraform.admins name the same person.
		const me = "user:me@example.com"
		r, db := accessRig(t, nil, nil, []string{me}, []string{me})
		db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(me, accesslib.RoleAdmin)))
		computeReady(t, r)
		fakeTerminal(t)
		out, _, err := executeStdin(t, "", "setup", "--provision-batch")
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := members(computeTfvars(t, r)["launchers"]); !slices.Equal(got, []string{me}) {
			t.Errorf("the compute root's launchers are %v, want %v: a member on both lists keeps the launcher grant, or a one-person installation provisions nobody who can start a run\n%s",
				got, []string{me}, out)
		}
	})
}

// The installation's own scheduler_region wins over the nearest location Cloud
// Scheduler serves, and the stage starts the rebuild in the region it named:
// that is the reading the history job and the daily image check already make
// of the config's field, and it is what lets an installation keep every
// schedule in one place it chose.
func TestComputeStageTakesTheConfigsSchedulerRegion(t *testing.T) {
	r := computeRig(t)
	r.appendConfig(t, "scheduler_region: us-central1\n")
	// The rebuild the stage starts lives where the config says, not where the
	// rig's own region would have put it.
	r.sched.SetJob(initProject, "us-central1", infra.PreloadSchedulerJob,
		"https://cloudbuild.googleapis.com/v1/projects/proj-1234/builds", "fugaro-preload@proj-1234.iam.gserviceaccount.com")
	r.save(t)
	fakeTerminal(t)
	out, _, err := executeStdin(t, initProjectName+"\n", "setup", "--provision-batch")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := computeTfvars(t, r)["scheduler_region"]; !equalJSON(got, "us-central1") {
		t.Errorf("tfvars[scheduler_region] = %v, want the config's own us-central1", got)
	}
	if runs := r.sched.Runs(); len(runs) != 1 || !strings.Contains(runs[0], "/locations/us-central1/") {
		t.Errorf("the rebuild was started %v, want once in us-central1: the job lives where the config put it", runs)
	}
}

// The workdir rig logs is the one os.Getwd() answers, and that path has every
// symlink in it followed, while the workdir this test computes is built from
// $XDG_STATE_HOME. On macOS those differ -- $TMPDIR is /var/..., which is a
// symlink to /private/var -- so an unresolved comparison finds none of this
// root's calls and the stage's own calls read as the installation's.
func TestComputeStageFindsItsWorkdirThroughASymlink(t *testing.T) {
	r := computeRig(t)
	// The same case on any platform: the rig's own state home, reached
	// through a link. mkdir through it creates the real directory, and the
	// path the stage computes keeps the link while the rig records what
	// os.Getwd() answers.
	link := filepath.Join(t.TempDir(), "state-root")
	if err := os.Symlink(r.dir, link); err != nil {
		t.Skipf("this host makes no symlink: %v", err)
	}
	t.Setenv("XDG_STATE_HOME", filepath.Join(link, "xdg_state_home"))
	fakeTerminal(t)
	out, _, err := executeStdin(t, initProjectName+"\n", "setup", "--provision-batch")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	calls := computeCalls(t, r)
	if got := subcommands(calls); !slices.Contains(got, "apply") {
		t.Errorf("the compute root's calls are not found through a symlinked state home: %q\n%s", got, out)
	}
}

// computeTfvars is the compute root's terraform.tfvars.json.
func computeTfvars(t *testing.T, r *initRig) map[string]any {
	t.Helper()
	dir, err := infra.ComputeWorkdir(os.Getenv, initProject)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "gcp", "roots", "compute", "terraform.tfvars.json"))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func equalJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// TestComputeStageLeavesTheApplyInAnAgentSession: the apply of the compute root
// stays the person's, and since D3425 the fence is the class's — the
// money-or-permanent confirmation — and not a refusal the stage writes itself.
// A coding agent's session reads the root and plans it, then the apply is left
// for the person with the command they would run (`fugaro setup
// --provision-batch`): no apply, no output read back, and no preload rebuild
// started, which is what a session that typed nothing would otherwise spend.
//
// The terminal is not what decides it: the same session with a terminal on its
// stdin is left the same way, because a coding agent's session is not the
// person at the terminal (initflow.PersonAtTheTerminal).
func TestComputeStageLeavesTheApplyInAnAgentSession(t *testing.T) {
	for _, tc := range []struct {
		name     string
		terminal bool
	}{
		{"no terminal", false},
		{"a terminal", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := computeRig(t)
			s := newComputeStage(rigEngine(t, r, &initOptions{door: updateDoor.name, provisionBatch: true}))
			if tc.terminal {
				fakeTerminal(t)
			} else {
				noTerminal(t)
			}
			agentSession(t)
			_, err := s.Apply(context.Background(), initflow.Env{Interactive: true})
			var ny *initflow.NeedsYouError
			if !errors.As(err, &ny) {
				t.Fatalf("a coding agent's session did not leave the compute step for the person: %v", err)
			}
			calls := subcommands(computeCalls(t, r))
			if !slices.Contains(calls, "plan") {
				t.Fatalf("the stage did not plan the root it was asked about: %q", calls)
			}
			if slices.Contains(calls, "apply") {
				t.Fatalf("a coding agent's session applied the compute root: %q", calls)
			}
			if runs := r.sched.Runs(); len(runs) != 0 {
				t.Errorf("a coding agent's session started the preload rebuild: %v", runs)
			}
			left := s.Left()
			if len(left.Commands) != 1 || !strings.Contains(left.Commands[0], "--provision-batch") {
				t.Errorf("the step the session leaves does not name the owner's own command: %+v", left)
			}
		})
	}
}

// The person at the terminal is the whole of the confirmation, and nothing is
// typed at them (T7, docs/no-prompt-policy): the flag that used to stand in for
// them is gone (T11), so an empty stdin applies the root and starts its preload
// rebuild, with what it provisions shown on the screen that authorizes it.
func TestComputeStageAppliesAtTheTerminalWithNothingTyped(t *testing.T) {
	r := computeRig(t)
	fakeTerminal(t)
	out, _, err := executeStdin(t, "", "setup", "--provision-batch")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if calls := subcommands(computeCalls(t, r)); !slices.Contains(calls, "apply") {
		t.Fatalf("the compute root was not applied at a terminal with nothing typed: %q\n%s", calls, out)
	}
	if runs := r.sched.Runs(); len(runs) != 1 {
		t.Errorf("the preload rebuild was started %v, want once by the run that applied", runs)
	}
	if !strings.Contains(out, "provisions the Batch compute backend") {
		t.Errorf("what the step provisions was not shown before it was confirmed:\n%s", out)
	}
}

// A run that cannot ask does not even enter the stage: with no terminal the
// compute stage is left where it stands, and NOTHING of the compute root runs
// -- not its tfvars, not its init, not its plan.
//
// This is what the stage's noYes slot in initflow's order buys, and it is not
// the same guarantee as the stage's own confirmation: askTyped refuses a run
// with no terminal too, but only once Apply is under way, which is after plan()
// has written the root's tfvars and planned it. Losing noYes would not apply
// anything -- the confirmation still stops that -- so nothing else here would
// fail, which is why this test exists.
//
// The stage is driven on its own, as the single-stage tests drive theirs: a
// whole converge with no terminal stops at the first ordinary step (the
// installation's), which is that step's rule and not this one's.
func TestComputeStageIsLeftUnenteredWithoutATerminal(t *testing.T) {
	r := computeRig(t)
	noTerminal(t)
	e := rigEngine(t, r, &initOptions{door: setupDoor.name, provisionBatch: true})
	res, err := initflow.Run(t.Context(), []initflow.Stage{newComputeStage(e)}, e.options())
	if err != nil {
		t.Fatalf("the loop refused the step instead of leaving it for the owner: %v", err)
	}
	if stateOf(res, initflow.Compute) != initflow.NeedsYou || len(res.Left) != 1 {
		t.Fatalf("the step was not left for the owner: %+v %+v", res.Stages, res.Left)
	}
	if calls := computeCalls(t, r); len(calls) != 0 {
		t.Fatalf("a run that cannot confirm reached the compute root: %q", calls)
	}
	if runs := r.sched.Runs(); len(runs) != 0 {
		t.Errorf("the preload rebuild was started %v by a run that applied nothing", runs)
	}
}

// A plan that would delete something is refused unless --allow-delete names
// it: the stage never deletes what it did not create. Both guards are held to
// this — the one in Plan (the plan view) and the one in Apply (a real run) —
// because they are separate calls and a mutation that drops either one leaves
// the other's path untested.
//
// The delete is put in the COMPUTE root's plan ALONE (setPlanAt). Scripting it
// for every root, as this test first did, is answered by the installation
// stage's own guard before the compute stage ever plans: the test then passes
// for a reason it does not name, and deleting guard(...) from both of the
// compute stage's methods leaves it green (a review's mutation).
func TestComputeStageGuardsDeletes(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"the plan view", []string{"setup", "--plan-only", "--provision-batch"}},
		{"the apply", []string{"setup", "--provision-batch"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := computeRig(t)
			settingsBucketUnread(t)
			// The machine serves this project, so the login unit has nothing to
			// do and the plan runs past it into the compute stage: an opt-in the
			// config does not carry is a step of its own, and a step the plan
			// still has to take is what a later stage's plan waits for.
			optTheRigIn(t, r)
			// The installation plans cleanly, so the run reaches the compute
			// stage: the refusal below can only be that stage's.
			r.setPlanAt(t, "installation")
			r.setPlanAt(t, "compute", change("module.compute.google_compute_router_nat.this", "delete", "create"))
			fakeTerminal(t)
			out, _, err := executeStdin(t, initProjectName+"\n", tc.args...)
			// The rig's installation is a managed project's (newInitRig's
			// marks), so the refusal is the owner's own sentence and not the
			// flag-and-hints text a project nothing flags gets: the address is
			// what says this refusal is that stage's guard, and the unmanaged
			// text is pinned by TestManagedInitRefusalNamesNoFlag.
			if err == nil || !strings.Contains(err.Error(), "module.compute.google_compute_router_nat.this") {
				t.Fatalf("err = %v, want the compute stage's guard refusal naming the address:\n%s", err, out)
			}
			if !strings.Contains(err.Error(), initManagedDeleteAdvice) {
				t.Errorf("the refusal is not the guard's managed text:\n%s", err)
			}
			if calls := subcommands(computeCalls(t, r)); slices.Contains(calls, "apply") {
				t.Fatalf("a plan that deletes was applied: %q", calls)
			}
		})
	}
}

// Nothing to do is "No changes", not an apply: a second run of the stage is a
// no-op, which is what makes it safe to rerun after a partial failure.
func TestComputeStageNoChanges(t *testing.T) {
	r := computeRig(t)
	r.script["plan"] = map[string]any{"exit": 0} // an empty plan, everywhere
	r.save(t)
	fakeTerminal(t)
	out, _, err := executeStdin(t, initProjectName+"\n", "setup", "--provision-batch")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if calls := subcommands(computeCalls(t, r)); slices.Contains(calls, "apply") {
		t.Fatalf("an empty plan was applied: %q", calls)
	}
	// The stage's own word for nothing to do is the run's account, so it is the
	// log's and the screen is the step's line (§9.2).
	if all := out + newestLog(t, "setup"); !strings.Contains(all, "No changes: the compute backend's provisioning matches the plan.") {
		t.Errorf("the empty plan was not reported:\n%s", all)
	}
}

// --plan-only applies nothing, --provision-batch or not: not the compute
// root's apply, and not the preload rebuild Apply starts once it has applied.
//
// The work is scripted into the compute root alone so that this stage is the
// one the run plans, and the run's own account is then read to hold that: see
// the guard below.
func TestComputeStagePlanOnlyAppliesNothing(t *testing.T) {
	r := computeRig(t)
	settingsBucketUnread(t)
	r.setPlanAt(t, "installation")
	r.setPlanAt(t, "compute", change("module.compute.google_cloud_scheduler_job.preload_rebuild", "create"))
	fakeTerminal(t)
	out, _, err := executeStdin(t, "", "setup", "--plan-only", "--provision-batch", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// The guard that keeps the two assertions below honest, and the reason the
	// work is scripted into the compute root alone: initflow's preview plans
	// only the FIRST stage with something to do, so a change left in the
	// installation root (the rig's default) is what gets planned, and this
	// stage is reported as "will-do ... (after installation)" — a stage a
	// plan-only run never reaches. Both assertions below are green against a
	// Plan that starts the build in that case, which is exactly the mutation
	// they are here to catch; so the run has to be shown to have planned THIS
	// stage, with work in it, before either of them means anything.
	var res struct {
		Stages []struct {
			Name, State, Detail, After string
		} `json:"stages"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	compute := -1
	for i, s := range res.Stages {
		if s.Name == "compute" {
			compute = i
		}
	}
	if compute < 0 {
		t.Fatalf("the run has no compute stage:\n%s", out)
	}
	if s := res.Stages[compute]; s.State != "will-do" || s.After != "" || !strings.Contains(s.Detail, "creates") {
		t.Fatalf("the compute stage %+v is not the stage this plan-only run planned: it is the stage with work, and it is neither done nor waiting for another", s)
	}
	if calls := subcommands(computeCalls(t, r)); slices.Contains(calls, "apply") {
		t.Fatalf("--plan-only applied: %q", calls)
	}
	// And it starts nothing: the preload rebuild is Apply's last action, and
	// a plan is not the confirmation that earns it (the stage's own comment
	// puts the run after the apply). Asserted rather than assumed, because a
	// Plan that started the build would spend the image build a --plan-only
	// run was asked to cost nothing of.
	if runs := r.sched.Runs(); len(runs) != 0 {
		t.Fatalf("--plan-only ran the preload rebuild: %q", runs)
	}
}

// The stage is not registered unless the flag is given: an ordinary run never
// plans or touches the compute root, whatever the installation is. This is
// the INERT guarantee the design's rollout rests on.
func TestComputeStageIsBehindItsFlag(t *testing.T) {
	r := computeRig(t)
	fakeTerminal(t)
	if _, _, err := executeStdin(t, "", "setup"); err != nil {
		t.Fatal(err)
	}
	if calls := computeCalls(t, r); len(calls) != 0 {
		t.Fatalf("an ordinary run reached the compute root: %q", calls)
	}
}

// The flag is refused where it could only mislead: with --repo (another
// root's run) and with every flag that only reads or only stops
// (--forget, --print-vars, --config-only, --publish-config), so a
// run that named --provision-batch always means the apply it names. The
// check is asked
// directly: a --repo run resolves the checkout before it validates anything,
// and what is under test is the refusal, not the order of the checks.
func TestProvisionBatchFlagIsRefusedWhereItCannotApply(t *testing.T) {
	for _, o := range []*initOptions{{provisionBatch: true, repo: true}, {provisionBatch: true, forget: true},
		{provisionBatch: true, printVars: true}, {provisionBatch: true, configOnly: true},
		{provisionBatch: true, publishConfig: true}} {
		err := o.check()
		if err == nil || !strings.Contains(err.Error(), "--provision-batch") {
			t.Errorf("%+v: err = %v, want it refused", o, err)
		}
	}
}

// The --repo run's own check, and the one place a --repo run validates: it
// never reaches check(), which is why the pair has to be refused here too.
// Left unrefused, `fugaro update --repo --provision-batch` onboarded the
// repository and dropped the flag silently -- the user asked for an apply that
// costs money and got no apply and no word about it. The flag's own help says
// it excludes --repo, so the refusal names both.
func TestProvisionBatchIsRefusedOnTheRepoPath(t *testing.T) {
	o := &initOptions{provisionBatch: true, repo: true}
	err := o.checkRepo()
	if err == nil {
		t.Fatal("fugaro update --repo --provision-batch was accepted: the flag excludes --repo, and a flag that does nothing here must be refused, not ignored")
	}
	if !strings.Contains(err.Error(), "--provision-batch") || !strings.Contains(err.Error(), "--repo") {
		t.Fatalf("err = %v, want a refusal naming --provision-batch and --repo", err)
	}
}

// The registry repository the root is given is the one the installation's pin
// names, never the fugaro-base constant (§7.2): a grant aimed at the wrong
// repository leaves every agent unable to pull.
func TestRegistryRepositoryFollowsThePin(t *testing.T) {
	host := "us-east5-docker.pkg.dev/" + initProject
	lc := &localcfg.Config{Name: initProjectName, GCPProject: initProject, Region: "us-east5", RegistryHost: host}
	outs := infra.InstallationOutputs{BaseRegistry: infra.BaseRegistry, RegistryHost: host}
	if got := registryRepository(lc, outs); got != infra.BaseRegistry {
		t.Errorf("no pin: %q, want %q", got, infra.BaseRegistry)
	}
	lc.BaseImages = map[string]string{"base": host + "/" + infra.GhcrRegistry + "/acme/fugaro-base:1.2.3"}
	lc.ImageSource = "ghcr.io/acme"
	if got := registryRepository(lc, outs); got != infra.GhcrRegistry {
		t.Errorf("a pin through the remote: %q, want %q", got, infra.GhcrRegistry)
	}
	// A pin that does not go through the remote repository (an installation
	// that mirrors its base elsewhere) reads the installation's own answer.
	lc.BaseImages = map[string]string{"base": "eu.gcr.io/other/fugaro-base:1.2.3"}
	if got := registryRepository(lc, outs); got != infra.BaseRegistry {
		t.Errorf("a foreign pin: %q, want %q", got, infra.BaseRegistry)
	}
	// The host the pin is read against comes from the installation's outputs
	// when the local config does not carry it yet (a first run that also
	// provisions): reading it against an empty host would aim the grant at
	// the shared repository the pin does not go through (§7.2).
	lc.RegistryHost = ""
	lc.BaseImages = map[string]string{"base": host + "/" + infra.GhcrRegistry + "/acme/fugaro-base:1.2.3"}
	if got := registryRepository(lc, outs); got != infra.GhcrRegistry {
		t.Errorf("a first run's pin: %q, want %q", got, infra.GhcrRegistry)
	}
}

// jobsEditorChange is the launchers' Batch Job Editor grant as the compute
// root's plan would carry it, with conds as its condition blocks.
func jobsEditorChange(member string, conds []any) planChange {
	return planChange{"address": `module.compute.google_project_iam_member.launcher_jobs_editor["x"]`, "type": "google_project_iam_member",
		"change": map[string]any{"actions": []string{"create"}, "before": nil, "after": map[string]any{
			"project": initProject, "role": "roles/batch.jobsEditor", "member": member, "condition": conds}}}
}

// The compute root's grants are held to the compute module's rules
// (infra.ComputeCover's GrantsNotCovered): an unconditioned Batch Job Editor
// -- every Batch job in the project, with any image and any account -- is
// refused before anything is confirmed or applied, in the plan view and in
// the apply alike. The change is the COMPUTE root's alone, so the refusal can
// only be this stage's: deleting the check from either method fails here.
func TestComputeStageHoldsItsGrantsToTheCover(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"the plan view", []string{"setup", "--plan-only", "--provision-batch"}},
		{"the apply", []string{"setup", "--provision-batch"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := computeRig(t)
			settingsBucketUnread(t)
			// The opt-in of TestComputeStageGuardsDeletes's rig, for the same
			// reason: the plan has to reach the compute stage.
			optTheRigIn(t, r)
			r.setPlanAt(t, "installation")
			r.setPlanAt(t, "compute", jobsEditorChange("serviceAccount:"+infra.ReaperAccountID+"@"+initProject+".iam.gserviceaccount.com", []any{}))
			fakeTerminal(t)
			out, _, err := executeStdin(t, initProjectName+"\n", tc.args...)
			if err == nil || !strings.Contains(err.Error(), "the compute root's plan grants what the compute module does not") ||
				!strings.Contains(err.Error(), "launcher_jobs_editor") {
				t.Fatalf("err = %v, want the compute stage's grant refusal:\n%s", err, out)
			}
			if calls := subcommands(computeCalls(t, r)); slices.Contains(calls, "apply") {
				t.Fatalf("a plan with an uncovered grant was applied: %q", calls)
			}
		})
	}
}

// propagationStderr is what an apply says when a binding names a service
// account the same apply created a moment ago and IAM does not see yet
// (design compute-backend §7.2 finding 5). It is terraform's own shape -- the
// box, and the resource the diagnostic was applying -- which is what a person
// running terraform by hand reads; an apply fugaro runs pipes stderr, so what
// it really writes is the same diagnostic without the box, and the retry's
// closed list reads both (tf's TestPropagationFailureIsTheClosedList has a
// piped row). A one-line error nobody sees is not either of them.
const propagationStderr = "╷\n│ Error: Error applying IAM policy for project \"proj-1234\": Error setting IAM policy for project \"proj-1234\": googleapi: Error 400: Service account fugaro-reaper@proj-1234.iam.gserviceaccount.com does not exist., badRequest\n│ \n│   with module.compute.google_project_iam_member.reaper,\n│   on iam.tf line 88, in resource \"google_project_iam_member\" \"reaper\":\n│   88: resource \"google_project_iam_member\" \"reaper\" {\n│ \n╵\n"

// reaperGapPlan makes the compute root's plan hold the account the apply's own
// error names: the gap is only retryable against a plan that creates that
// resource in the same apply (tf.PropagationFailure), which is what an apply
// that lost the race to IAM was on.
func reaperGapPlan(t *testing.T, r *initRig) {
	t.Helper()
	r.setPlanAt(t, "compute", created("module.compute.google_service_account.reaper", "google_service_account",
		map[string]any{"account_id": infra.ReaperAccountID, "email": infra.ReaperAccountID + "@" + initProject + ".iam.gserviceaccount.com"}))
}

// A fresh account's bindings are retried, not given up on: an apply that fails
// because IAM does not see an account yet waits, re-plans, holds the new plan
// to the guard, the grant rules and the plan that was confirmed, and applies
// what is left -- without asking again, since what is left is part of what
// was confirmed.
func TestComputeStageRetriesIAMPropagation(t *testing.T) {
	noPropagationWaits(t)
	r := computeRig(t)
	reaperGapPlan(t, r)
	r.script["apply@compute"] = []any{map[string]any{"exit": 1, "stderr": propagationStderr}, map[string]any{"exit": 0}}
	r.save(t)
	fakeTerminal(t)
	out, _, err := executeStdin(t, initProjectName+"\n", "setup", "--provision-batch")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := subcommands(computeCalls(t, r)); !slices.Equal(got, []string{"version", "init", "plan", "show", "apply", "plan", "show", "apply", "output"}) {
		t.Fatalf("terraform calls in the compute workdir = %q, want one re-plan and one more apply\n%s", got, out)
	}
	if !strings.Contains(out, "retrying the compute step in 20s: Google had not yet caught up with a resource it just created (attempt 1 of 3)") {
		t.Errorf("the retry was not reported:\n%s", out)
	}
	if runs := r.sched.Runs(); len(runs) != 1 {
		t.Errorf("the preload rebuild was started %d times, want once after the retried apply", len(runs))
	}
}

// What the retry does not do: retry anything that is not a propagation gap,
// retry for ever, or apply a re-plan that holds more than was confirmed.
func TestComputeStageRetriesOnlyPropagation(t *testing.T) {
	t.Run("another failure", func(t *testing.T) {
		noPropagationWaits(t)
		r := computeRig(t)
		reaperGapPlan(t, r)
		r.script["apply@compute"] = map[string]any{"exit": 1, "stderr": "Error: quota exceeded"}
		r.save(t)
		fakeTerminal(t)
		_, _, err := executeStdin(t, initProjectName+"\n", "setup", "--provision-batch")
		if err == nil {
			t.Fatal("a failed apply succeeded")
		}
		if n := strings.Count(strings.Join(subcommands(computeCalls(t, r)), " "), "apply"); n != 1 {
			t.Errorf("applied %d times, want 1: only a propagation gap is retried", n)
		}
	})
	t.Run("a gap that never closes", func(t *testing.T) {
		noPropagationWaits(t)
		r := computeRig(t)
		reaperGapPlan(t, r)
		r.script["apply@compute"] = map[string]any{"exit": 1, "stderr": propagationStderr}
		r.save(t)
		fakeTerminal(t)
		_, _, err := executeStdin(t, initProjectName+"\n", "setup", "--provision-batch")
		if err == nil || !strings.Contains(err.Error(), "does not exist") {
			t.Fatalf("err = %v, want the last propagation error", err)
		}
		if n := strings.Count(strings.Join(subcommands(computeCalls(t, r)), " "), "apply"); n != len(propagationWaits)+1 {
			t.Errorf("applied %d times, want %d", n, len(propagationWaits)+1)
		}
	})
	t.Run("a re-plan with a grant member outside the cover", func(t *testing.T) {
		noPropagationWaits(t)
		r := computeRig(t)
		// The first plan is the gap's own AND one of the module's grants to a
		// run account the stage read, which the compute cover accepts. The
		// re-plan holds the SAME address with the same action and another
		// member: unconfirmed compares addresses and actions and cannot see
		// that, so the grant rules are the whole of what keeps a re-plan's
		// member inside the compute cover.
		reaper := created("module.compute.google_service_account.reaper", "google_service_account",
			map[string]any{"account_id": infra.ReaperAccountID, "email": infra.ReaperAccountID + "@" + initProject + ".iam.gserviceaccount.com"})
		grant := func(member string) planChange {
			return planChange{"address": "module.compute.google_project_iam_member.run_log_writer", "type": "google_project_iam_member",
				"change": map[string]any{"actions": []string{"create"}, "before": map[string]any{},
					"after": map[string]any{"project": initProject, "role": "roles/logging.logWriter", "member": member}}}
		}
		run := "serviceAccount:fugaro-acme-web@" + initProject + ".iam.gserviceaccount.com"
		r.script["show@compute"] = []any{
			map[string]any{"stdout": planJSON(t, reaper, grant(run))},
			map[string]any{"stdout": planJSON(t, reaper, grant("serviceAccount:stranger@"+initProject+".iam.gserviceaccount.com"))},
		}
		r.script["apply@compute"] = []any{map[string]any{"exit": 1, "stderr": propagationStderr}, map[string]any{"exit": 0}}
		r.save(t)
		fakeTerminal(t)
		out, _, err := executeStdin(t, initProjectName+"\n", "setup", "--provision-batch")
		if err == nil || !strings.Contains(err.Error(), "the compute root's plan grants what the compute module does not") ||
			!strings.Contains(err.Error(), "run_log_writer") {
			t.Fatalf("err = %v, want the compute stage's grant refusal for the re-plan's member:\n%s", err, out)
		}
		if n := strings.Count(strings.Join(subcommands(computeCalls(t, r)), " "), "apply"); n != 1 {
			t.Errorf("applied %d times, want 1: the re-plan was refused before it reached the apply", n)
		}
	})
	t.Run("a re-plan with something new", func(t *testing.T) {
		noPropagationWaits(t)
		r := computeRig(t)
		first := planJSON(t, created("module.compute.google_service_account.reaper", "google_service_account",
			map[string]any{"account_id": infra.ReaperAccountID}))
		second := planJSON(t, created("module.compute.google_service_account.reaper", "google_service_account",
			map[string]any{"account_id": infra.ReaperAccountID}),
			change("module.compute.google_compute_firewall.extra", "create"))
		r.script["show@compute"] = []any{map[string]any{"stdout": first}, map[string]any{"stdout": second}}
		r.script["apply@compute"] = []any{map[string]any{"exit": 1, "stderr": propagationStderr}, map[string]any{"exit": 0}}
		r.save(t)
		fakeTerminal(t)
		_, _, err := executeStdin(t, initProjectName+"\n", "setup", "--provision-batch")
		if err == nil || !strings.Contains(err.Error(), "google_compute_firewall.extra") {
			t.Fatalf("err = %v, want the retry refused for the change nobody confirmed", err)
		}
		if n := strings.Count(strings.Join(subcommands(computeCalls(t, r)), " "), "apply"); n != 1 {
			t.Errorf("applied %d times, want 1", n)
		}
	})
}

// settingsBucketUnread is a machine with a settings file and a bucket it cannot
// read: the layer stage is skipped, so a plan-only run plans the stage after it.
func settingsBucketUnread(t *testing.T) {
	t.Helper()
	layerPublishedRead = readPublishedLayer
	path := localLayerPath(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("# not the bare shell, which counts as no file\nversion: 1\nproject: aurora\ngcp_project: proj-1234\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}
