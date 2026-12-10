package cli

//fugaro:labels run

// run_image_floor_test.go is VI5 (D3467): no task reaches a runner too old to
// upgrade itself. A runner picks up the release it must run as from the task's
// own stamp (VS2, VS5), and a runner older than selfupgrade.MinRunner refuses
// such a task at bootstrap — a container paid for that dies before its first
// stage. So the floor is judged twice, from the one fact both halves read: the
// base image a job image's build record names.
//
// `fugaro update` rebuilds a catalog entry below it eagerly and waits, beside
// the entry whose epoch is behind (TestBelowFloorRebuildsEagerly); a launch
// onto such an image is refused in one line naming `fugaro update`, in
// createTask, which every launch path stores its task through
// (TestLaunchRefusesBelowFloor, TestEveryLauncherRefusesBelowFloor). A base
// that names no release at all is not judged either way — a dev build, a
// hand-pushed image — and says so in the log (TestUnreadableBaseNotRefused,
// TestUnreadableBaseNotRebuilt), and a release exactly at the floor launches
// (TestAtFloorLaunches): the floor is a minimum, not a target.
//
// Every case that wants the gate asked runs as a release (useVersion), because
// the floor is asked of the stamp and a development build writes none (D3449,
// TestDevBuildIsNotHeldToTheFloor). They run as the fixtures' own release
// (stampRelease), so both sides read one release and a launch is refused
// exactly when its task would ask an upgrade the image's runner cannot make.
//
// The base every case below is a release of its own, one below the floor
// (belowFloorBase) or the floor itself (atFloorBase), so what a case measures
// is the floor and never a neighbouring gate: every other *Since gate a launch
// carries is at or below 0.27.0, and an image one release under the floor
// passes all of them.

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/selfupgrade"
)

// floorBase is a base image at release, spelled the way every build record
// spells one (the fixtures' releaseIdentity and releasePolicy are the same shape).
func floorBase(rel string) string { return "ghcr.io/dimipaun/fugaro-base:" + rel }

// belowFloorBase is a release one behind the floor: an image whose runner
// cannot upgrade itself, and — being one release above every other gate's
// since — one no other refusal in a launch's path fires on.
func belowFloorBase(t *testing.T) string {
	t.Helper()
	return floorBase(shiftRelease(t, selfupgrade.MinRunner, -1))
}

// atFloorBase is the floor itself.
func atFloorBase() string { return floorBase(selfupgrade.MinRunner) }

// noTaskFor reports whether runID, under slug, stored no task.json: every case
// here holds a refused launch to having written nothing, and the slug matters
// (a run under one repository's slug is not stored under another's).
func noTaskFor(t *testing.T, f *cloudFixture, slug, runID string) bool {
	t.Helper()
	_, err := runstore.Open(fileEnv(t, f).bucket.Bucket, slug, runID).ReadTask(t.Context())
	return errors.Is(err, runstore.ErrNotFound)
}

// TestBelowFloorRebuildsEagerly: a catalog entry whose record is current on
// the epoch and recent, built FROM a base one release below the runner floor,
// is an image every launch onto it has to refuse — so `fugaro update` rebuilds
// it here, through the same eager path the entry behind the epoch takes and
// waits for it (D3467). Without the floor in catalogRecordStale this run
// rebuilds nothing, says "No changes" over an entry no launch may start on,
// and the person is left with a run that never gets past the launcher.
func TestBelowFloorRebuildsEagerly(t *testing.T) {
	below := catalogBuild{base: belowFloorBase(t), epoch: imagecheck.BaseEpoch}
	_, built, _ := catalogStaleRig(t, below, thisReleaseBuild())

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("an installation whose catalog entry is below the runner floor does not reach this release with `fugaro update` alone (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	if got := strings.Join(*built, ","); got != "server" {
		t.Errorf("the run rebuilt %q, want the entry below the floor (server): the epoch of its record is this release's, and only its base is behind", got)
	}
	all := out + errOut
	if want := "rebuilt 1 catalog image(s) FROM this release's base image: server"; !strings.Contains(all, want) {
		t.Errorf("the run does not say %q, so an entry every launch has to refuse is left behind in silence:\n%s", want, all)
	}
	if strings.Contains(all, "not covered") {
		t.Errorf("a run that rebuilt the entry below the floor left a step behind:\n%s", all)
	}
}

// TestLaunchRefusesBelowFloor: a launch onto a job image built from a base
// below the runner floor is refused before the task is written, in one line
// naming `fugaro update` — the command whose images stage rebuilds it. A
// refusal that left a task behind would be a run the platform starts on a
// container that dies at bootstrap, which is the cost this gate exists to
// stop paying.
func TestLaunchRefusesBelowFloor(t *testing.T) {
	useVersion(t, stampRelease)
	f := stampLaunchFixture(t)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), config.ImplicitWorkflow, belowFloorBase(t))
	run := wallRunID(t, -2*time.Hour, "f10a")

	_, errOut, err := execute(t, "run", "--run-id", run, "A task")
	if err == nil {
		t.Fatalf("a launch onto a job image below the runner floor was accepted:\n%s", errOut)
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Errorf("exit %d, want %d: the image is the person's to rebuild, not a remote failure:\n%s", got, ExitUserError, errOut)
	}
	msg := err.Error()
	if !strings.Contains(msg, "fugaro update") {
		t.Errorf("the refusal does not name the command that rebuilds the image: %v", err)
	}
	if !strings.Contains(msg, "too old to upgrade") {
		t.Errorf("the refusal is not the runner floor's, so it names some other gate's cause: %v", err)
	}
	if strings.Contains(msg, "\n") {
		t.Errorf("the refusal is more than one line: %q", msg)
	}
	if !noTaskStored(t, f, run) {
		t.Error("the refused launch stored a task: the run would start on the image the gate just refused")
	}
}

// TestDevBuildIsNotHeldToTheFloor: the floor is the stamp's gate, so a
// development build — which stamps nothing (D3449) — is not held to it. Its
// task asks no upgrade, so no runner dies of one: the launch goes onto the same
// image the refusal above stops, and the log says nothing, because there is
// nothing to say (the fields an image's older runner cannot read are dropped by
// the skew gates beside this one). This is the boundary of the refusal, and it
// is deliberate: a gate that refused here would stop every developer launching
// from a source build onto an installation whose images are older than 0.30.0.
func TestDevBuildIsNotHeldToTheFloor(t *testing.T) {
	if releaseVersion() != "" {
		t.Fatalf("this build's version is %q, which releaseVersion reads as a release: the case below would be gated", Version)
	}
	f := stampLaunchFixture(t)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), config.ImplicitWorkflow, belowFloorBase(t))
	run := wallRunID(t, -2*time.Hour, "f66f")

	_, errOut, err := execute(t, "run", "--run-id", run, "A task")
	if err != nil {
		t.Fatalf("a development build's launch onto an image below the floor was refused (exit %d):\n%s", ExitCode(err), errOut)
	}
	if spec := readSpecOf(t, f, mustSlug("github", "acme/other"), run); spec.CLIVersion != "" {
		t.Errorf("the stored task carries cli_version %q, want none: a development build stamps nothing (D3449), which is why the floor is not asked of it", spec.CLIVersion)
	}
	if strings.Contains(errOut, "too old to upgrade") || strings.Contains(errOut, "not checked") {
		t.Errorf("the launch says something about a floor it does not ask:\n%s", errOut)
	}
}

// TestEveryLauncherRefusesBelowFloor: the floor is judged in createTask, the
// one place every launch path stores its task, so all five paths — the
// command, a follow-up, a review, the orchestrator and a cloud diagnosis —
// refuse the same image, and none of them leaves a task behind. A path that
// stored its own task outside createTask would be the one hole in this, which
// is the hole run_stamp_test.go's five paths watch for the stamp. Each path
// runs as a release, the way run_stamp_test.go's does: the floor is asked of
// the stamp, and a development build writes none (D3449).
func TestEveryLauncherRefusesBelowFloor(t *testing.T) {
	t.Run("run", func(t *testing.T) {
		useVersion(t, stampRelease)
		f := stampLaunchFixture(t)
		slug := mustSlug("github", "acme/other")
		writeBuildRecord(t, f, slug, config.ImplicitWorkflow, belowFloorBase(t))
		run := wallRunID(t, -2*time.Hour, "f11a")
		_, _, err := execute(t, "run", "--run-id", run, "A task")
		refusedFloor(t, err, noTaskFor(t, f, slug, run))
	})

	t.Run("follow-up", func(t *testing.T) {
		useVersion(t, stampRelease)
		f := newCloudFixture(t)
		seedRoot(t, f, rootID, time.Now().Add(-72*time.Hour))
		writeBuildRecord(t, f, appSlug, "web", belowFloorBase(t))
		_, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "also rename x")
		refusedFloor(t, err, noTaskFor(t, f, appSlug, fuID))
	})

	t.Run("review", func(t *testing.T) {
		useVersion(t, stampRelease)
		f := newCloudFixture(t)
		writeBuildRecord(t, f, appSlug, "web", belowFloorBase(t))
		run := wallRunID(t, -time.Hour, "f22b")
		_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", run, "--recipe", "review-only", "--pr", "7")
		refusedFloor(t, err, noTaskFor(t, f, appSlug, run))
	})

	t.Run("orchestrator", func(t *testing.T) {
		useVersion(t, stampRelease)
		f := newLauncherFixture(t)
		writeBuildRecord(t, f.cloudFixture, appSlug, "web", belowFloorBase(t))
		run := wallRunID(t, -30*time.Minute, "f33c")
		spec := orchestrator.Spec{ItemID: "vi5", Title: "the floor stops the daemon too", Repo: "acme/app",
			Recipe: "standard", RigorTier: "medium", Brief: "Refuse the image."}
		_, err := f.launcher(t).Launch(t.Context(), spec, run)
		_, readErr := f.runStore(t, run).ReadTask(t.Context())
		refusedFloor(t, err, errors.Is(readErr, runstore.ErrNotFound))
	})

	t.Run("troubleshoot", func(t *testing.T) {
		useVersion(t, stampRelease)
		f, job := tcLaunchFixture(t)
		writeBuildRecord(t, f.cloudFixture, job.slug, job.spec.Workflow, belowFloorBase(t))
		_, err := tcLaunch(t, job)
		refusedFloor(t, err, noTaskFor(t, f.cloudFixture, job.slug, job.spec.RunID))
	})
}

// refusedFloor holds one launch path to the floor's refusal: the error is the
// gate's own, it names `fugaro update`, and no task was stored for the run.
func refusedFloor(t *testing.T, err error, noTask bool) {
	t.Helper()
	if err == nil {
		t.Fatal("the launch was accepted though the job image is below the runner floor")
	}
	if !strings.Contains(err.Error(), "too old to upgrade") || !strings.Contains(err.Error(), "fugaro update") {
		t.Errorf("the refusal is not the runner floor's, naming the command that rebuilds the image: %v", err)
	}
	if !noTask {
		t.Error("the refused launch stored a task")
	}
}

// TestAtFloorLaunches: the floor is a minimum and not a target. A job image
// built FROM the floor's own release launches — the launcher stamps the task
// with the release it ran as, which is what the runner upgrades itself to — and
// nothing in the log claims the image is behind. A gate that refused an image
// exactly at the floor would refuse the release the floor names, which is the
// one release the upgrade path is written for.
func TestAtFloorLaunches(t *testing.T) {
	useVersion(t, stampRelease)
	f := stampLaunchFixture(t)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), config.ImplicitWorkflow, atFloorBase())
	run := wallRunID(t, -2*time.Hour, "f44d")

	_, errOut, err := execute(t, "run", "--run-id", run, "A task")
	if err != nil {
		t.Fatalf("a launch onto a job image at the floor was refused (exit %d):\n%s", ExitCode(err), errOut)
	}
	if readSpecOf(t, f, mustSlug("github", "acme/other"), run).RunID != run {
		t.Error("the launch stored no task for the run")
	}
	if strings.Contains(errOut, "too old to upgrade") {
		t.Errorf("the launch warns that an image at the floor is behind:\n%s", errOut)
	}
}

// TestUnreadableBaseNotRefused: a record whose base names no release — a dev
// build, a hand-pushed image, a mirror with no release tag — is a runner
// nothing can place, and unknown is not older (CLAUDE.md): the launch goes, and
// the log says in one line that the floor was not judged. Refusing it would
// stop every installation building its own images, and the answer to whether
// such an image can read a stamped task is not in the record at all.
func TestUnreadableBaseNotRefused(t *testing.T) {
	useVersion(t, stampRelease)
	f := stampLaunchFixture(t)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), config.ImplicitWorkflow, devBase)
	run := wallRunID(t, -2*time.Hour, "f55e")

	_, errOut, err := execute(t, "run", "--run-id", run, "A task")
	if err != nil {
		t.Fatalf("a launch onto an image built from a base that names no release was refused (exit %d):\n%s", ExitCode(err), errOut)
	}
	if readSpecOf(t, f, mustSlug("github", "acme/other"), run).RunID != run {
		t.Error("the launch stored no task for the run")
	}
	if !strings.Contains(errOut, "not a release image") || !strings.Contains(errOut, "not checked") {
		t.Errorf("the launch says nothing about the floor it could not judge:\n%s", errOut)
	}
}

// TestUnreadableBaseNotRebuilt is the same fact on `update`'s side, and the
// other half of D3467: an entry whose record is current on the epoch and
// recent, built FROM a base that names no release, is rebuilt by nobody and
// refused to nobody — a nightly job's or the entry's own builder's business —
// and the stage says which entry it could not judge rather than leaving the
// person to guess why the catalog was untouched. Rebuilding it here would be a
// billable build on no evidence, and refusing a launch onto it would stop every
// installation that builds its own images.
func TestUnreadableBaseNotRebuilt(t *testing.T) {
	dev := catalogBuild{base: devBase, epoch: imagecheck.BaseEpoch}
	_, built, _ := catalogStaleRig(t, dev, thisReleaseBuild())

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("an entry on a base that names no release failed the run (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	if len(*built) != 0 {
		t.Errorf("the run rebuilt %q, want nothing: nothing places the runner that image holds", *built)
	}
	all := out + errOut
	if want := "server: built FROM a base whose release cannot be read"; !strings.Contains(all, want) {
		t.Errorf("the run does not say %q, so the person is left to guess why the catalog was untouched:\n%s", want, all)
	}
	if strings.Contains(all, "not covered") {
		t.Errorf("an entry nobody can judge was left as a step for the person:\n%s", all)
	}
}
