package cli

//fugaro:labels update

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
)

// The installation root's apply removes the coordinator's App-key mount, and a
// coordinator on the release behind's history image still reads that key: the
// tag moves first, so no tick runs between a job without the key and an image
// that needs it.
func TestUpdateMovesTheHistoryImageBeforeTheInstallationApply(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	r.src.publishRepos("dimipaun/fugaro-history", convergePrev, "history of "+convergePrev)
	r.holdAsCopied(t, convergePrev)
	publishCredentialsImage(t, r.imagesRig, convergeRelease)
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": credentialsServiceOutput(),
		"intake":              intakeServiceOutput(),
	})}
	r.script["plan@installation"] = map[string]any{"exit": 2}
	r.save(t)
	prev := r.dst.onTag
	r.dst.onTag = func(repo, tag string) {
		prev(repo, tag)
		if repo != initProject+"/fugaro-base/history" {
			return
		}
		line, _ := json.Marshal(tfCall{Args: []string{"TAG", repo + ":" + tag}})
		f, err := os.OpenFile(r.log, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		_, _ = f.Write(append(line, '\n'))
	}

	convergeOn(t, r, nil)

	tagAt, applyAt := -1, -1
	for i, c := range r.loggedCalls(t) {
		switch {
		case c.Args[0] == "TAG" && tagAt < 0:
			tagAt = i
		case c.Args[0] == "apply" && strings.HasSuffix(c.Dir, "installation") && applyAt < 0:
			applyAt = i
		}
	}
	if tagAt < 0 || applyAt < 0 {
		t.Fatalf("history tag at %d, installation apply at %d: want both", tagAt, applyAt)
	}
	if tagAt > applyAt {
		t.Errorf("the installation apply (call %d) ran before the history tag moved (call %d)", applyAt, tagAt)
	}
}

// The line saying why the root was not applied again is one line of at most
// 140 characters, whatever the stage's own reason runs to.
func TestReapplyInstallationSkipLineIsCapped(t *testing.T) {
	r := newInitRig(t)
	e := rigEngine(t, r, &initOptions{yes: true})

	if err := reapplyInstallation(t.Context(), e); err != nil {
		t.Fatal(err)
	}

	out := strings.TrimSpace(e.r.w.(fmt.Stringer).String())
	if !strings.HasPrefix(out, "installation not re-applied: ") || strings.Contains(out, "\n") || len([]rune(out)) > 140 {
		t.Errorf("the skip line is %d characters: %q", len([]rune(out)), out)
	}
}

func TestEntryNotPublishedNamesTheCause(t *testing.T) {
	if err := entryNotPublished(initflow.Outcome{Changed: true}); err != nil {
		t.Errorf("a publish that wrote is an error: %v", err)
	}
	if err := entryNotPublished(initflow.Outcome{Detail: "No changes"}); err != nil {
		t.Errorf("no changes is an error: %v", err)
	}
	err := entryNotPublished(initflow.Outcome{Detail: strings.Repeat("x", 300)})
	if err == nil || len(err.Error()) > 140 || !strings.Contains(err.Error(), "local config only") {
		t.Errorf("a skipped publish says %v", err)
	}
}

// convergedHistoryRig is a converged installation (the database is recorded,
// so the early copy is due) whose history:latest is the release behind's, and
// whose installation root has a plan to apply.
func convergedHistoryRig(t *testing.T) *convergeRig {
	t.Helper()
	r := newConvergeRig(t, v7Node())
	r.src.publishRepos("dimipaun/fugaro-history", convergePrev, "history of "+convergePrev)
	r.holdAsCopied(t, convergePrev)
	publishCredentialsImage(t, r.imagesRig, convergeRelease)
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": credentialsServiceOutput(),
		"intake":              intakeServiceOutput(),
	})}
	r.script["plan@installation"] = map[string]any{"exit": 2}
	r.save(t)
	return r
}

// tagFirst runs `update` and reports whether history:latest was written before
// the installation apply, which is the early copy; the images stage writes it
// after.
func tagFirst(t *testing.T, r *convergeRig, stdin string, args ...string) (early bool, out string) {
	t.Helper()
	prev := r.dst.onTag
	r.dst.onTag = func(repo, tag string) {
		prev(repo, tag)
		if repo != initProject+"/fugaro-base/history" {
			return
		}
		line, _ := json.Marshal(tfCall{Args: []string{"TAG", repo + ":" + tag}})
		f, err := os.OpenFile(r.log, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		_, _ = f.Write(append(line, '\n'))
	}
	currentRelease(t)
	o, e, _ := executeStdin(t, stdin, append([]string{"update"}, args...)...)
	tagAt, applyAt := -1, -1
	for i, c := range r.loggedCalls(t) {
		switch {
		case c.Args[0] == "TAG" && tagAt < 0:
			tagAt = i
		case c.Args[0] == "apply" && strings.HasSuffix(c.Dir, "installation") && applyAt < 0:
			applyAt = i
		}
	}
	return tagAt >= 0 && (applyAt < 0 || tagAt < applyAt), o + e
}

// The copy before the installation apply asks nothing, so it runs only where
// the images stage would have copied without asking: at a person's terminal.
// Everywhere that stage asks, refuses or leaves the step, it is left to it.
func TestUpdateEarlyHistoryCopyRunsOnlyWhereTheImagesStageWouldCopy(t *testing.T) {
	for name, tc := range map[string]struct {
		terminal bool
		env      string
		stdin    string
		args     []string
		foreign  bool
		managed  bool
		early    bool
		expect   string
	}{
		"a person's terminal":  {terminal: true, stdin: "aurora\n", early: true},
		"a coding agent":       {terminal: true, env: "CLAUDECODE", stdin: "aurora\n", managed: true},
		"--plan-only":          {terminal: true, stdin: "aurora\n", args: []string{"--plan-only"}},
		"--json":               {terminal: true, args: []string{"--json"}},
		"a pipe":               {},
		"--ask":                {terminal: true, stdin: askYes, args: []string{"--ask"}, expect: "image(s)"},
		"--replace-image":      {terminal: true, stdin: "aurora\n", args: []string{"--replace-image", "history"}, foreign: true},
		"a foreign image":      {terminal: true, stdin: "aurora\n", foreign: true},
		"--expect-digest base": {terminal: true, stdin: "aurora\n", args: []string{"--expect-digest", "base=sha256:" + strings.Repeat("a", 64)}},
	} {
		t.Run(name, func(t *testing.T) {
			r := convergedHistoryRig(t)
			if tc.foreign {
				r.holdForeign(t)
			}
			if tc.managed {
				// An unmanaged installation stops an agent's update before any
				// copy, which would leave the agent clause unpinned.
				r.managedRuns(t, initProjectName, initProject)
				isolateGateCredentials(t)
			}
			if tc.env != "" {
				t.Setenv(tc.env, "1")
			}
			if tc.terminal {
				fakeTerminal(t)
			} else {
				noTerminal(t)
			}
			early, out := tagFirst(t, r, tc.stdin, tc.args...)
			if early != tc.early {
				t.Errorf("history:latest written before the installation apply = %v, want %v\n%s", early, tc.early, out)
			}
			if tc.expect != "" && !strings.Contains(out, tc.expect) {
				t.Errorf("no %q in the output:\n%s", tc.expect, out)
			}
			if strings.Contains(out, "not moved before the apply") {
				t.Errorf("the early copy warned:\n%s", out)
			}
		})
	}
}
