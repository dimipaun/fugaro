package cli

//fugaro:labels update

import (
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/mirror"
)

func TestShortImageRef(t *testing.T) {
	full := "us-east5-docker.pkg.dev/some-project/fugaro-base/fugaro-base:0.43.0@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	for ref, want := range map[string]string{
		full:                       "fugaro-base 0.43.0 @0123456",
		"host/repo/app:1.2":        "app 1.2",
		"host/repo/app@sha256:abc": "app @abc",
		"app":                      "app",
	} {
		if got := shortImageRef(ref); got != want {
			t.Errorf("shortImageRef(%q) = %q, want %q", ref, got, want)
		}
	}
}

func TestImagesStageSummary(t *testing.T) {
	r := newImagesRig(t, "1.2.3")
	fakeTerminal(t)
	out, _, err := executeStdin(t, "", "setup", "--base", "base")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "Pinning the release images base 1.2.3") {
		t.Errorf("the images step does not say what it did:\n%s", out)
	}
	// The CONFIRM block keeps the full reference: a prompt is never shortened.
	if strings.Contains(out, "base base: pin "+r.pinnedBase("base", "1.2.3")) || !strings.Contains(out, "base base: pin fugaro-base 1.2.3 @") {
		t.Errorf("the plan line is not short:\n%s", out)
	}
}

func TestCatalogRebuildShowsProgress(t *testing.T) {
	_, built, _ := catalogStaleRig(t, releaseBehindBuild(), thisReleaseBuild())
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("exit %d:\n%s\n%s", ExitCode(err), out, errOut)
	}
	if len(*built) != 1 {
		t.Fatalf("built %v, want one entry", *built)
	}
	for _, want := range []string{"rebuilding 1/1 server", "1/1 server took ", "Rebuilding the catalog images 1 catalog image rebuilt"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}

func TestShowLineVariants(t *testing.T) {
	const old = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	const cur = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	src := mirror.Ref{Host: "ghcr.io", Repo: "owner/history", Tag: "1.2.3"}
	dst := mirror.Ref{Host: "us-east5-docker.pkg.dev", Repo: "proj/fugaro-base/history", Tag: "1.2.3"}
	for name, c := range map[string]struct {
		plan mirror.Plan
		verb string
	}{
		"replaces": {mirror.Plan{DestDigest: old}, "REPLACES 1111111 with 2222222"},
		"earlier":  {mirror.Plan{DestDigest: old, OwnEarlier: true}, "moves it from an earlier release's image 1111111 to this release's 2222222"},
	} {
		t.Run(name, func(t *testing.T) {
			c.plan.Digest = cur
			p := planned{item: imageItem{label: "history", src: src, dst: dst}, plan: &c.plan}
			screen, log := showLine(p, true), showLine(p, false)
			if !strings.Contains(screen, c.verb) || strings.Contains(screen, "us-east5-docker.pkg.dev") {
				t.Errorf("the screen line is not short:\n%s", screen)
			}
			if !strings.Contains(log, old) || !strings.Contains(log, "us-east5-docker.pkg.dev/proj/fugaro-base/history:1.2.3") {
				t.Errorf("the log line is not full:\n%s", log)
			}
		})
	}
}

func TestCatalogRebuildCountsEntries(t *testing.T) {
	_, built, _ := catalogPoolRig(t, releaseBehindBuild(), releaseBehindBuild())
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("exit %d:\n%s\n%s", ExitCode(err), out, errOut)
	}
	if len(*built) != 2 {
		t.Fatalf("built %v, want both entries", *built)
	}
	for _, want := range []string{"rebuilding 1/2 app", "rebuilding 2/2 app"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}

func TestShortLineIsOnScreenOnceAndFullLineInLogOnce(t *testing.T) {
	tr := newTeeRun(t, updateDoor.name)
	closeUpdate := tr.open(t)
	tr.r.sayShort("  pin app 1 @0123456\n", "  pin host/p/app:1@sha256:0123456789\n")
	logged := closeUpdate()
	if tr.screen.Len() != 0 || strings.Count(logged, "sha256:0123456789") != 1 {
		t.Errorf("the update screen shows a plain image line, or the log lacks it once:\nscreen:\n%s\nlog:\n%s", tr.screen, logged)
	}
	tr = newTeeRun(t, "setup")
	closeLog := tr.open(t)
	tr.r.sayShort("  pin app 1 @0123456\n", "  pin host/p/app:1@sha256:0123456789\n")
	log := closeLog()
	if n := strings.Count(tr.screen.String(), "pin app 1 @0123456"); n != 1 || strings.Contains(tr.screen.String(), "sha256:") {
		t.Errorf("screen:\n%s", tr.screen)
	}
	if n := strings.Count(log, "sha256:0123456789"); n != 1 || strings.Contains(log, "@0123456\n") {
		t.Errorf("log:\n%s", log)
	}
}

func TestCatalogFailedEntryHasNoTookLine(t *testing.T) {
	catalogPoolRig(t, releaseBehindBuild())
	prev := catalogRebuild
	catalogRebuild = func(*cobra.Command, string, imageBuildOptions) error { return errors.New("build failed") }
	t.Cleanup(func() { catalogRebuild = prev })
	fakeTerminal(t)
	out, errOut, _ := executeStdin(t, "", "update")
	all := out + errOut
	if !strings.Contains(all, "rebuilding 1/1 app0") || !strings.Contains(all, "did not finish") {
		t.Fatalf("the run did not try and fail the entry:\n%s", all)
	}
	if strings.Contains(all, " took ") {
		t.Errorf("a failed entry prints a took line:\n%s", all)
	}
}
