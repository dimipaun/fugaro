package runner_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/runmsg"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
)

const appBefore, appAfter = "1\n2\n3\n4\n5\n6\n7\n8\n9\n", "1\n2\n3\n4\ntheirs\n6\n7\n8\n9\n"

func editsApp(t *testing.T, dir string) {
	t.Helper()
	testutil.WriteFiles(t, dir, map[string]string{"app.txt": appAfter})
	testutil.Git(t, dir, "commit", "--quiet", "-am", "Person edits app.txt")
}

// personHarness is a pull request on which a person changed app.txt, a file of
// the base, after the first run. It returns their commit.
func personHarness(t *testing.T) (*fuHarness, string) {
	t.Helper()
	h := followUpHarness(t, "", func(h *harness) {
		commitToRemote(t, h, func(dir string) { testutil.WriteFiles(t, dir, map[string]string{"app.txt": appBefore}) })
	})
	return h, h.personDoes(t, func(dir string) { editsApp(t, dir) })
}

// launched writes the follow-up's launch.json, as the CLI does.
func (h *fuHarness) launched(t *testing.T, instructed bool) {
	t.Helper()
	if err := h.store.WriteLaunch(context.Background(), &runstore.Launch{Version: 1, PersonInstructed: instructed}); err != nil {
		t.Fatal(err)
	}
}

// doing is a coder stage that runs script and then verifies.
func doing(script string) step {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, script)
		verifyTest(t, ctx, req)
		return agent.Result{CostUSD: 1}, nil
	}
}

const (
	undoApp       = "printf '1\\n2\\n3\\n4\\n5\\n6\\n7\\n8\\n9\\n' > app.txt"
	undoCommitted = undoApp + " && git commit -qam 'Back to the brief'"
	// dropTheirs takes the person's commit, the branch's last, off it.
	dropTheirs = "git reset -q --hard HEAD~1 && echo mine > mine.txt && git add mine.txt && git commit -qm Mine"
)

// wantNotPushed checks a run whose push was refused: how it ended, and that the
// branch and the pull request are as the person left them but for one note.
func (h *fuHarness) wantNotPushed(t *testing.T, rec *runstore.Record, err error, before string, status runstore.Status, says string) {
	t.Helper()
	if err != nil || rec.Status != status || rec.Outcome != runstore.OutcomeDraft || rec.PushedHead != "" || rec.PushingHead != "" {
		t.Fatalf("rec = %+v, err = %v; want %s/draft and nothing pushed", rec, err, status)
	}
	if !strings.Contains(rec.Reason, says) {
		t.Fatalf("reason %q, want %q", rec.Reason, says)
	}
	if status == runstore.StatusFailed && (rec.FailureClass != failure.Unclassified || utf8.RuneCountInString(rec.Reason) > 140) {
		t.Fatalf("class %q, reason %q", rec.FailureClass, rec.Reason)
	}
	if got := h.remoteTip(t); got != before {
		t.Fatalf("the branch moved: %s -> %s", before, got)
	}
	if h.state(t).PRs[0].Draft != (h.first.Outcome != runstore.OutcomeReady) {
		t.Fatal("the pull request's state changed")
	}
	var notes []string
	for _, c := range h.posted(t) {
		if id, ok := gitprov.ReportRun(c); ok && id == rec.RunID {
			notes = append(notes, c)
		}
	}
	if len(notes) != 1 || !strings.Contains(notes[0], says) {
		t.Fatalf("notes = %q, want one saying %q", notes, says)
	}
	if line, _, _ := strings.Cut(notes[0], "\n"); utf8.RuneCountInString(line) > 140 {
		t.Fatalf("the note's line has %d characters: %q", utf8.RuneCountInString(line), line)
	}
	if _, err := h.store.ReadFile(context.Background(), "work.bundle"); err != nil {
		t.Fatalf("the work was not saved: %v", err)
	}
}

func undid(commit string) string {
	return "the run undid a person's commit " + commit[:7] + " (app.txt), so nothing was pushed"
}

func TestAFixRoundsRevertIsNotPushed(t *testing.T) {
	for name, marked := range map[string]bool{"a person's own text": true, "no mark": false} {
		t.Run(name, func(t *testing.T) {
			h, theirs := personHarness(t)
			h.followUp(t, followID, runID, "Go on.")
			h.launched(t, marked)
			rec, err := h.run(t, implement("mine"), review("changes", 1), doing(undoCommitted), review("ship", 0))
			h.wantNotPushed(t, rec, err, theirs, runstore.StatusFailed, undid(theirs))
			// The implement stage of a marked run could have; a person of an
			// unmarked one is told how.
			if hint := strings.Contains(rec.Reason, "your own text"); hint == marked {
				t.Fatalf("reason %q, marked %v", rec.Reason, marked)
			}
		})
	}
	t.Run("a halt keeps its ending", func(t *testing.T) {
		h, theirs := personHarness(t)
		handle := watchRun(t)
		h.followUp(t, followID, runID, "Go on.")
		rec, err := h.run(t, implement("mine"), review("changes", 1), func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			shell(t, req, undoCommitted)
			return answeredStage(t, handle, time.Now().Add(time.Minute), "halt", time.Time{})(t, ctx, req)
		})
		h.wantNotPushed(t, rec, err, theirs, runstore.StatusHalted, undid(theirs))
	})
	t.Run("a cancel keeps its ending", func(t *testing.T) {
		h, theirs := personHarness(t)
		h.followUp(t, followID, runID, "Go on.")
		rec, err := h.run(t, implement("mine"), review("changes", 1), func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			shell(t, req, undoCommitted)
			if err := h.store.RequestCancel(context.Background()); err != nil {
				t.Fatal(err)
			}
			return blockUntilDone(t, ctx, req)
		})
		h.wantNotPushed(t, rec, err, theirs, runstore.StatusCancelled, undid(theirs))
	})
}

func TestAPersonMayAskForARevert(t *testing.T) {
	asked := func(t *testing.T, steps ...step) (*fuHarness, *runstore.Record, error) {
		h, _ := personHarness(t)
		h.followUp(t, followID, runID, "Revert the edit of app.txt.")
		h.launched(t, true)
		rec, err := h.run(t, steps...)
		return h, rec, err
	}
	pushedApp := func(t *testing.T, h *fuHarness, want string) {
		t.Helper()
		if got := testutil.Git(t, h.remote, "show", "fugaro/"+runID+":app.txt"); got+"\n" != want {
			t.Fatalf("app.txt on the branch:\n%s", got)
		}
	}
	t.Run("committed", func(t *testing.T) {
		h, rec, err := asked(t, doing(undoCommitted), review("ship", 0))
		mustReady(t, rec, err)
		pushedApp(t, h, appBefore)
	})
	t.Run("uncommitted", func(t *testing.T) {
		// Finalize commits what the stages left, so this one ends a draft.
		h, rec, err := asked(t, doing(undoApp), review("ship", 0))
		if err != nil || rec.PushedHead == "" {
			t.Fatalf("rec = %+v, err = %v", rec, err)
		}
		pushedApp(t, h, appBefore)
	})
	t.Run("a dropped commit", func(t *testing.T) {
		h, rec, err := asked(t, doing(dropTheirs), review("ship", 0))
		mustReady(t, rec, err)
		pushedApp(t, h, appBefore)
		wantNoList(t, h)
	})
	t.Run("a reworded commit", func(t *testing.T) {
		h, rec, err := asked(t, doing("git commit -q --amend -m Reworded"), review("ship", 0))
		mustReady(t, rec, err)
		pushedApp(t, h, appAfter)
		wantNoList(t, h)
		// The next run cannot tell whose the reworded commit is.
		h.follows(t, follow2ID, followID)
		stored, err := h.store.ReadRecord(context.Background())
		if err != nil || !stored.FollowUp.PersonCommitsUnsure {
			t.Fatalf("follow_up = %+v, err = %v; want an unsure list", stored.FollowUp, err)
		}
		h.wantList(t, true, h.branchCommits(t, rec.PushedHead)...)
	})
	t.Run("a fix stage's second undo", func(t *testing.T) {
		h, _ := personHarness(t)
		two := h.personDoes(t, func(dir string) {
			testutil.WriteFiles(t, dir, map[string]string{"app.txt": "1\ntwo\n3\n4\ntheirs\n6\n7\neight\n9\n"})
			testutil.Git(t, dir, "commit", "--quiet", "-am", "Person edits app.txt twice more")
		})
		h.followUp(t, followID, runID, "Put line 5 back.")
		h.launched(t, true)
		rec, err := h.run(t, doing("perl -pi -e 's/theirs/5/' app.txt && git commit -qam 'As asked'"), review("changes", 1),
			doing("perl -pi -e 's/eight/8/' app.txt && git commit -qam 'Not asked'"), review("ship", 0))
		h.wantNotPushed(t, rec, err, two, runstore.StatusFailed, undid(two))
	})
	// The implement stage touches what it was not asked to undo, and a later
	// stage takes that out: R8 allows the implement stage's undo alone.
	t.Run("a fix stage deletes what implement edited", func(t *testing.T) {
		h, _ := personHarness(t)
		added := h.personDoes(t, func(dir string) {
			testutil.WriteFiles(t, dir, map[string]string{"app.txt": strings.Replace(appAfter, "7\n", "7\nf {\n  a\n  b\n}\n", 1)})
			testutil.Git(t, dir, "commit", "--quiet", "-am", "Person adds f")
		})
		h.followUp(t, followID, runID, "Make b better.")
		h.launched(t, true)
		rec, err := h.run(t, doing("perl -pi -e 's/^  b/  better/' app.txt && git commit -qam Better"), review("changes", 1),
			doing("perl -ni -e 'print unless /^f/../^}/' app.txt && git commit -qam 'Out of scope'"), review("ship", 0))
		h.wantNotPushed(t, rec, err, added, runstore.StatusFailed, undid(added))
	})
	t.Run("a fix stage deletes a second hunk implement edited", func(t *testing.T) {
		h, _ := personHarness(t)
		two := h.personDoes(t, func(dir string) {
			testutil.WriteFiles(t, dir, map[string]string{"app.txt": "1\ntwo\n3\n4\ntheirs\n6\n7\nf {\n  a\n}\n8\n9\n"})
			testutil.Git(t, dir, "commit", "--quiet", "-am", "Person edits line 2 and adds f")
		})
		h.followUp(t, followID, runID, "Put line 2 back, and make a better.")
		h.launched(t, true)
		rec, err := h.run(t, doing("perl -pi -e 's/^two/2/; s/^  a/  better/' app.txt && git commit -qam 'As asked'"), review("changes", 1),
			doing("perl -ni -e 'print unless /^f/../^}/' app.txt && git commit -qam 'Out of scope'"), review("ship", 0))
		h.wantNotPushed(t, rec, err, two, runstore.StatusFailed, undid(two))
	})
	t.Run("a fix stage edits the same file elsewhere", func(t *testing.T) {
		h, rec, err := asked(t, doing(undoCommitted), review("changes", 1), doing("perl -pi -e 's/^9/nine/' app.txt && git commit -qam Nine"), review("ship", 0))
		mustReady(t, rec, err)
		pushedApp(t, h, strings.Replace(appBefore, "9", "nine", 1))
	})
	t.Run("paused inside the stage", func(t *testing.T) {
		h, _ := pausingHarness(t, "Revert the edit of app.txt.")
		h.launched(t, true)
		rec, err := h.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			shell(t, req, undoApp)
			return pausedStage(h)(t, ctx, req)
		})
		if err != nil || rec.Status != runstore.StatusPaused || rec.PushedHead == "" {
			t.Fatalf("rec = %+v, err = %v; want a pause that pushed", rec, err)
		}
		pushedApp(t, h, appBefore)
	})
}

// pausedStage is a coder stage its launcher's pause stops.
func pausedStage(h *fuHarness) step {
	return withSession(h.stoppedAt(followID, "pause", agent.YieldAtQuietPoint, runmsg.FlagPause), "", pauseSessionBody)
}

// pausingHarness is personHarness for a follow-up the credentials service can
// suspend, with its task stored.
func pausingHarness(t *testing.T, text string) (*fuHarness, string) {
	t.Helper()
	b := pauseRun(t, &pauseService{})
	b.messagesOn()
	runner.SetCredsWait(t, noWait(t))
	h := &fuHarness{harness: b.harness, statePath: filepath.Join(t.TempDir(), "fake.json")}
	h.provider.SelfID, h.provider.Path = fugaroSelf, h.statePath
	commitToRemote(t, h.harness, func(dir string) { testutil.WriteFiles(t, dir, map[string]string{"app.txt": appBefore}) })
	rec, err := h.run(t, commitOnly("feature"), review("ship", 0))
	if err != nil || rec.PushedHead == "" || rec.PR == nil {
		t.Fatalf("first run: rec = %+v, err = %v", rec, err)
	}
	h.first = rec
	theirs := h.personDoes(t, func(dir string) { editsApp(t, dir) })
	h.followUpMinted(t, b, followID, runID, text)
	return h, theirs
}

func TestAPauseDoesNotPushARevert(t *testing.T) {
	h, theirs := pausingHarness(t, "Go on.")
	h.launched(t, true)
	rec, err := h.run(t, withSession(implement("mine"), "", pauseSessionBody), review("changes", 1),
		func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			shell(t, req, undoApp)
			return pausedStage(h)(t, ctx, req)
		})
	h.wantNotPushed(t, rec, err, theirs, runstore.StatusHalted, undid(theirs))
	if rec.Halt == nil || rec.Halt.Reason != runstore.HaltNoCredential {
		t.Fatalf("halt = %+v", rec.Halt)
	}
}

// wantNoList checks that the last run left no list a later one would trust.
func wantNoList(t *testing.T, h *fuHarness) {
	t.Helper()
	stored, err := h.store.ReadRecord(context.Background())
	if err != nil || stored.FollowUp.PersonCommits != nil || !stored.FollowUp.PersonCommitsUnsure {
		t.Fatalf("follow_up = %+v, err = %v; want no list, and unsure", stored.FollowUp, err)
	}
}

func TestAnUnmarkedImplementRevertIsNotPushed(t *testing.T) {
	for name, script := range map[string]string{"committed": undoCommitted, "uncommitted": undoApp} {
		t.Run(name, func(t *testing.T) {
			h, theirs := personHarness(t)
			h.followUp(t, followID, runID, "")
			rec, err := h.run(t, doing(script), review("ship", 0))
			h.wantNotPushed(t, rec, err, theirs, runstore.StatusFailed, undid(theirs))
		})
	}
	t.Run("honest work around it", func(t *testing.T) {
		h, _ := personHarness(t)
		h.follows(t, followID, runID, doing("perl -pi -e 's/^theirs/theirs, better/; s/^9/nine/' app.txt && git commit -qam 'Go on'"), review("ship", 0))
	})
	deletesApp := func(t *testing.T, h *fuHarness) {
		commitToRemote(t, h.harness, func(dir string) { testutil.Git(t, dir, "rm", "-q", "app.txt") })
	}
	t.Run("a merge of the base that deletes the file", func(t *testing.T) {
		h, _ := personHarness(t)
		deletesApp(t, h)
		h.follows(t, followID, runID, doing("git merge -q --no-edit origin/main || { git rm -q app.txt; git commit -q --no-edit; }"), review("ship", 0))
	})
	t.Run("the file deleted, with no merge of the base", func(t *testing.T) {
		h, theirs := personHarness(t)
		deletesApp(t, h)
		h.followUp(t, followID, runID, "")
		rec, err := h.run(t, doing("git rm -q app.txt && git commit -qm 'Not needed'"), review("ship", 0))
		h.wantNotPushed(t, rec, err, theirs, runstore.StatusFailed, undid(theirs))
	})
	noMain := func(h *fuHarness) string { return "git --git-dir='" + h.remote + "' update-ref -d refs/heads/main" }
	t.Run("the file deleted, with a base that cannot be read", func(t *testing.T) {
		h, theirs := personHarness(t)
		h.followUp(t, followID, runID, "")
		rec, err := h.run(t, doing("git rm -q app.txt && git commit -qm 'Not needed' && "+noMain(h)), review("ship", 0))
		h.wantNotPushed(t, rec, err, theirs, runstore.StatusFailed, "could not be checked, so nothing was pushed")
	})
	// The configured base is not asked once the pull request's explains it all.
	t.Run("a merge of the pull request's base, with a stale configured one", func(t *testing.T) {
		h, _ := personHarness(t)
		dir := filepath.Join(t.TempDir(), "next")
		testutil.Git(t, filepath.Dir(dir), "clone", "--quiet", h.remote, dir)
		testutil.Git(t, dir, "rm", "-q", "app.txt")
		testutil.Git(t, dir, "commit", "--quiet", "-m", "Not needed")
		testutil.Git(t, dir, "push", "--quiet", "origin", "HEAD:refs/heads/next")
		h.editState(t, func(st *fake.State) { st.PRs[0].Spec.Base = "next" })
		h.followUp(t, followID, runID, "")
		rec, err := h.run(t, doing("git fetch -q origin next && { git merge -q --no-edit FETCH_HEAD || { git rm -q app.txt; git commit -q --no-edit; }; } && "+noMain(h)), review("ship", 0))
		if err != nil || rec.PushedHead == "" || rec.PushedHead != h.remoteTip(t) {
			t.Fatalf("rec = %+v, err = %v; want the merge pushed", rec, err)
		}
	})
	t.Run("a merge of the base", func(t *testing.T) {
		h, _ := personHarness(t)
		commitToRemote(t, h.harness, func(dir string) {
			testutil.WriteFiles(t, dir, map[string]string{"app.txt": "0\n" + appBefore + "10\n"})
		})
		h.follows(t, followID, runID, doing("git merge -q --no-edit origin/main"), review("ship", 0))
	})
}

func TestARebaseThatDropsAPersonsCommitIsNotPushed(t *testing.T) {
	dropped := func(sha string) string {
		return "the run dropped a person's commit " + sha[:7] + ", so nothing was pushed"
	}
	baseEdits := func(t *testing.T, h *fuHarness, text string) {
		commitToRemote(t, h.harness, func(dir string) { testutil.WriteFiles(t, dir, map[string]string{"app.txt": text}) })
	}
	const theBases = "1\n2\n3\n4\nthe base's\n6\n7\n8\n9\n"
	t.Run("by a rebase run", func(t *testing.T) {
		h, theirs := personHarness(t)
		baseEdits(t, h, theBases)
		h.followUpRecipe(t, followID, runID, "Put it back on main.", rebaseTask(t))
		// The mark does not reach a rebase's conflict stage.
		h.launched(t, true)
		rec, err := h.run(t, doing("git checkout -q --ours app.txt"))
		h.wantNotPushed(t, rec, err, theirs, runstore.StatusFailed, dropped(theirs))
	})
	t.Run("by a follow-up's own agent", func(t *testing.T) {
		h, theirs := personHarness(t)
		baseEdits(t, h, theBases)
		h.followUp(t, followID, runID, "")
		rec, err := h.run(t, doing("git rebase -q origin/main || { git checkout -q --ours app.txt; git add app.txt; GIT_EDITOR=true git rebase --skip; }"), review("ship", 0))
		h.wantNotPushed(t, rec, err, theirs, runstore.StatusFailed, dropped(theirs))
	})
	// Two hunks, one of which takes the base's side of the conflict.
	const partly = "git rebase -q origin/main || { perl -0pi -e 's/<<<<<<<[^\\n]*\\n(.*?)=======\\n.*?>>>>>>>[^\\n]*\\n/$1/s' app.txt; git add app.txt; GIT_EDITOR=true git rebase --continue; }"
	longBase := appBefore + "a\nb\nc\nd\ne\nf\ng\nh\n"
	twoHunks := func(t *testing.T) (*fuHarness, string) {
		h := followUpHarness(t, "", func(h *harness) {
			commitToRemote(t, h, func(dir string) { testutil.WriteFiles(t, dir, map[string]string{"app.txt": longBase}) })
		})
		theirs := h.personDoes(t, func(dir string) {
			testutil.WriteFiles(t, dir, map[string]string{"app.txt": strings.NewReplacer("5\n", "theirs\n", "g\n", "G\n").Replace(longBase)})
			testutil.Git(t, dir, "commit", "--quiet", "-am", "Person edits app.txt twice")
		})
		baseEdits(t, h, strings.Replace(longBase, "5\n", "the base's\n", 1))
		return h, theirs
	}
	t.Run("in part, by a follow-up's own agent", func(t *testing.T) {
		h, theirs := twoHunks(t)
		h.followUp(t, followID, runID, "")
		rec, err := h.run(t, doing(partly), review("ship", 0))
		h.wantNotPushed(t, rec, err, theirs, runstore.StatusFailed, "the run dropped part of a person's commit "+theirs[:7]+" (app.txt), so nothing was pushed")
	})
	t.Run("in part, as the person asked", func(t *testing.T) {
		h, _ := twoHunks(t)
		h.followUp(t, followID, runID, "Rebase, and take main's line 5.")
		h.launched(t, true)
		rec, err := h.run(t, doing(partly), review("ship", 0))
		mustReady(t, rec, err)
	})
	t.Run("already on the base", func(t *testing.T) {
		h, _ := personHarness(t)
		baseEdits(t, h, appAfter)
		h.followUpRecipe(t, followID, runID, "Put it back on main.", rebaseTask(t))
		rec, err := h.run(t)
		if err != nil || rec.Status != runstore.StatusSucceeded || rec.PushedHead == "" {
			t.Fatalf("rec = %+v, err = %v", rec, err)
		}
	})
}

func TestAnUnreadCheckIsNotPushed(t *testing.T) {
	h, theirs := personHarness(t)
	h.followUp(t, followID, runID, "Go on.")
	runner.FailPersonCheck(t, errors.New("git broke, token "+plantedSecret))
	rec, err := h.run(t, implement("mine"), review("ship", 0))
	h.wantNotPushed(t, rec, err, theirs, runstore.StatusFailed, "could not be checked, so nothing was pushed")
	if strings.Contains(rec.Reason, plantedSecret) {
		t.Fatalf("the reason holds a secret: %q", rec.Reason)
	}
}

// A first run and one with an empty list never reach the check.
func TestAFirstRunChecksNothing(t *testing.T) {
	reads := runner.FailPersonCheck(t, errors.New("the check ran"))
	h := followUpHarness(t, "", nil)
	h.follows(t, followID, runID)
	h.wantList(t, false)
	if n := reads(); n != 0 {
		t.Fatalf("%d reads for a person's commits, want none", n)
	}
}

func TestAnUndoIsNotPushedInOneShortLine(t *testing.T) {
	const commit = "1a2b3c4d5e6f"
	for path, want := range map[string]string{
		"app.go":                        "the run undid a person's commit 1a2b3c4 (app.go), so nothing was pushed; to allow it, launch with your own text",
		"":                              "the run undid a person's commit 1a2b3c4, so nothing was pushed; to allow it, launch with your own text",
		strings.Repeat("d", 40) + ".go": "the run undid a person's commit 1a2b3c4 (" + strings.Repeat("d", 40) + ".go), so nothing was pushed",
	} {
		if got := runner.UndoneRefusal(commit, path); got != want {
			t.Errorf("%q:\n%s, want\n%s", path, got, want)
		}
	}
	got := runner.UndoneRefusal(commit, strings.Repeat("deep_dir/", 40)+"app.go")
	if n := utf8.RuneCountInString("**Fugaro:** " + got + "."); n > 140 || !strings.HasSuffix(got, "), so nothing was pushed") {
		t.Errorf("%d characters: %s", n, got)
	}
}
