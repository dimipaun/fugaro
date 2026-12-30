package runner_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// personDoes runs edit in another clone of the run's branch, pushes what it
// left, and returns the branch's new head.
func (h *fuHarness) personDoes(t *testing.T, edit func(dir string)) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "person")
	testutil.Git(t, filepath.Dir(dir), "clone", "--quiet", "--branch", "fugaro/"+runID, h.remote, dir)
	edit(dir)
	testutil.Git(t, dir, "push", "--quiet", "--force", "origin", "HEAD:refs/heads/fugaro/"+runID)
	return testutil.Git(t, dir, "rev-parse", "HEAD")
}

// personCommits pushes one commit adding name to the run's branch.
func (h *fuHarness) personCommits(t *testing.T, name string) string {
	t.Helper()
	return h.personDoes(t, func(dir string) { addFile(t, dir, name) })
}

func addFile(t *testing.T, dir, name string) {
	t.Helper()
	testutil.WriteFiles(t, dir, map[string]string{name: name + "\n"})
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "--quiet", "-m", "Person adds "+name)
}

// follows runs a follow-up of previous that commits a file of its own.
func (h *fuHarness) follows(t *testing.T, id, previous string, steps ...step) *runstore.Record {
	t.Helper()
	h.followUp(t, id, previous, "Go on.")
	if len(steps) == 0 {
		steps = []step{implement("work-" + id), review("ship", 0)}
	}
	rec, err := h.run(t, steps...)
	mustReady(t, rec, err)
	return rec
}

// editRecord changes the stored record of run id.
func (h *fuHarness) editRecord(t *testing.T, id string, edit func(*runstore.Record)) {
	t.Helper()
	s := runstore.Open(h.bucket, repoSlug, id)
	rec, err := s.ReadRecord(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	edit(rec)
	if err := s.WriteRecord(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
}

func forgetList(rec *runstore.Record) {
	rec.FollowUp.PersonCommits, rec.FollowUp.PersonCommitsUnsure = nil, false
}

// wantList checks the record stored for the last run, as the next one reads it.
func (h *fuHarness) wantList(t *testing.T, unsure bool, want ...string) {
	t.Helper()
	rec, err := h.store.ReadRecord(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	fu := rec.FollowUp
	if fu == nil || fu.PersonCommits == nil {
		t.Fatalf("follow_up = %+v, want person_commits", fu)
	}
	if !slices.Equal(fu.PersonCommits, want) || fu.PersonCommitsUnsure != unsure {
		t.Fatalf("person_commits = %q (unsure %v), want %q (unsure %v)", fu.PersonCommits, fu.PersonCommitsUnsure, want, unsure)
	}
}

// branchCommits is every commit of the run's branch that is not on main.
func (h *fuHarness) branchCommits(t *testing.T, tip string) []string {
	t.Helper()
	return strings.Fields(testutil.Git(t, h.remote, "rev-list", "--reverse", "--no-merges", tip, "^refs/heads/main"))
}

func TestPersonCommits(t *testing.T) {
	t.Run("two follow-ups with a person's commits before each", func(t *testing.T) {
		h := followUpHarness(t, "", nil)
		a := h.personCommits(t, "a.txt")
		h.follows(t, followID, runID)
		h.wantList(t, false, a)
		b := h.personCommits(t, "b.txt")
		c := h.personCommits(t, "c.txt")
		h.follows(t, follow2ID, followID)
		h.wantList(t, false, a, b, c)
	})
	// The fixture's runs and its person commit under one name, so this is also
	// a run's commit under the launcher's own name.
	t.Run("no person's commit", func(t *testing.T) {
		h := followUpHarness(t, "", nil)
		h.follows(t, followID, runID)
		h.wantList(t, false)
		data, err := h.bucket.ReadAll(context.Background(), h.store.Prefix()+"result.json")
		if err != nil || !strings.Contains(strings.Join(strings.Fields(string(data)), ""), `"person_commits":[]`) {
			t.Fatalf("an empty list is not written as [] (%v):\n%s", err, data)
		}
	})
	t.Run("a base merge", func(t *testing.T) {
		h := followUpHarness(t, "", nil)
		commitToRemote(t, h.harness, func(dir string) { testutil.WriteFiles(t, dir, map[string]string{"base.txt": "base\n"}) })
		var a string
		h.personDoes(t, func(dir string) {
			addFile(t, dir, "a.txt")
			a = testutil.Git(t, dir, "rev-parse", "HEAD")
			testutil.Git(t, dir, "merge", "--quiet", "--no-edit", "origin/main")
		})
		h.follows(t, followID, runID)
		h.wantList(t, false, a)
	})
	t.Run("no list on the way", func(t *testing.T) {
		h := followUpHarness(t, "", nil)
		a := h.personCommits(t, "a.txt")
		h.follows(t, followID, runID)
		h.editRecord(t, followID, forgetList)
		b := h.personCommits(t, "b.txt")
		h.follows(t, follow2ID, followID)
		h.wantList(t, false, a, b)
	})
	t.Run("an unreadable record", func(t *testing.T) {
		h := followUpHarness(t, "", nil)
		h.personCommits(t, "a.txt")
		start := h.remoteTip(t)
		h.follows(t, followID, runID)
		h.editRecord(t, followID, forgetList)
		if err := h.bucket.Delete(context.Background(), runstore.Open(h.bucket, repoSlug, runID).Prefix()+"result.json"); err != nil {
			t.Fatal(err)
		}
		// The follow-up's own commit is explained by its record; nothing before it is.
		want := h.branchCommits(t, start)
		h.follows(t, follow2ID, followID)
		h.wantList(t, true, want...)
		// The mark is inherited.
		h.follows(t, follow3ID, follow2ID)
		h.wantList(t, true, want...)
	})
	t.Run("a force-push", func(t *testing.T) {
		h := followUpHarness(t, "", nil)
		tip := h.personDoes(t, func(dir string) {
			testutil.Git(t, dir, "commit", "--quiet", "--amend", "-m", "Reworded")
		})
		want := h.branchCommits(t, tip)
		h.follows(t, followID, runID)
		h.wantList(t, true, want...)
	})
	t.Run("a push cut short that landed", func(t *testing.T) {
		h := followUpHarness(t, "", nil)
		h.editRecord(t, runID, func(rec *runstore.Record) { rec.PushingHead, rec.PushedHead = rec.PushedHead, "" })
		a := h.personCommits(t, "a.txt")
		h.follows(t, followID, runID)
		h.wantList(t, false, a)
	})
	t.Run("a push cut short that did not land", func(t *testing.T) {
		h := followUpHarness(t, "", nil)
		h.editRecord(t, runID, func(rec *runstore.Record) { rec.PushingHead = strings.Repeat("a", 40) })
		h.follows(t, followID, runID)
		h.wantList(t, false)
		h.editRecord(t, followID, func(rec *runstore.Record) { rec.PushingHead = strings.Repeat("a", 40) })
		// That push may have landed and been replaced, so the commit is a
		// person's and the list is in doubt.
		a := h.personCommits(t, "a.txt")
		h.follows(t, follow2ID, followID)
		h.wantList(t, true, a)
	})
}

// A push that lands after its run stopped looking is that run's own, though the
// next run's task names an older one as the last that pushed.
func TestALatePushIsNotAPersons(t *testing.T) {
	// cut makes followID's push one that landed late.
	cut := func(rec *runstore.Record) { rec.CutHead, rec.PushedHead = rec.PushedHead, "" }
	retry := func(t *testing.T, h *fuHarness) {
		t.Helper()
		h.followUpRecipe(t, follow2ID, runID, "Go on.", nil, func(s *task.Spec) { s.PreviousRunNewest = false })
		rec, err := h.run(t, implement("retry"), review("ship", 0))
		mustReady(t, rec, err)
	}
	harness := func(t *testing.T) *fuHarness {
		h := followUpHarness(t, "", nil)
		h.deps.Bucket = blobx.Wrap(h.bucket)
		return h
	}
	t.Run("alone", func(t *testing.T) {
		h := harness(t)
		h.follows(t, followID, runID)
		h.editRecord(t, followID, cut)
		retry(t, h)
		h.wantList(t, false)
	})
	t.Run("between a person's commits", func(t *testing.T) {
		h := harness(t)
		a := h.personCommits(t, "a.txt")
		h.follows(t, followID, runID)
		h.editRecord(t, followID, cut)
		b := h.personCommits(t, "b.txt")
		retry(t, h)
		h.wantList(t, false, a, b)
	})
	t.Run("no list on the way", func(t *testing.T) {
		h := harness(t)
		a := h.personCommits(t, "a.txt")
		h.follows(t, followID, runID)
		h.editRecord(t, followID, func(rec *runstore.Record) { cut(rec); forgetList(rec) })
		retry(t, h)
		h.wantList(t, false, a)
	})
	t.Run("another branch's run", func(t *testing.T) {
		h := harness(t)
		h.follows(t, followID, runID)
		own := h.branchCommits(t, h.remoteTip(t))
		h.editRecord(t, followID, func(rec *runstore.Record) { cut(rec); rec.Branch = "fugaro/" + followID })
		retry(t, h)
		h.wantList(t, false, own[len(own)-1])
	})
	t.Run("an older run's, under a newer one that never landed", func(t *testing.T) {
		h := harness(t)
		h.follows(t, followID, runID)
		h.editRecord(t, followID, cut)
		const newerID = "20260927-093000-f009"
		if err := runstore.Open(h.bucket, repoSlug, newerID).WriteRecord(context.Background(), &runstore.Record{
			Version: 1, RunID: newerID, Branch: "fugaro/" + runID, CutHead: strings.Repeat("a", 40),
			FollowUp: &runstore.FollowUp{PR: 1, PreviousRun: runID, StartSHA: h.first.PushedHead},
		}); err != nil {
			t.Fatal(err)
		}
		retry(t, h)
		h.wantList(t, false)
	})
	for name, branch := range map[string]string{
		"an unreadable record":                     "fugaro/" + runID,
		"an unreadable record of another branch":   "fugaro/" + followID,
		"an unreadable record of a run with no PR": "",
	} {
		t.Run(name, func(t *testing.T) {
			h := harness(t)
			h.follows(t, followID, runID)
			own := h.branchCommits(t, h.remoteTip(t))
			store := runstore.Open(h.bucket, repoSlug, followID)
			spec, err := store.ReadTask(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if spec.Branch = branch; branch == "" {
				spec.PR, spec.PreviousRun, spec.PreviousRunNewest = 0, "", false
			}
			if err := store.WriteTask(context.Background(), spec); err != nil {
				t.Fatal(err)
			}
			if err := h.bucket.WriteAll(context.Background(), store.Prefix()+"result.json", []byte("{"), nil); err != nil {
				t.Fatal(err)
			}
			retry(t, h)
			h.wantList(t, branch == "fugaro/"+runID, own[len(own)-1])
		})
	}
	for name, newer := range map[string]int{"within the cap": runner.LateRunReads - 1, "past the cap": runner.LateRunReads} {
		t.Run(name, func(t *testing.T) {
			h := harness(t)
			h.follows(t, followID, runID)
			own := h.branchCommits(t, h.remoteTip(t))
			h.editRecord(t, followID, cut)
			for i := range newer {
				id := fmt.Sprintf("20260927-093000-%04x", i)
				if err := runstore.Open(h.bucket, repoSlug, id).WriteRecord(context.Background(),
					&runstore.Record{Version: 1, RunID: id, Branch: "fugaro/" + id}); err != nil {
					t.Fatal(err)
				}
			}
			retry(t, h)
			if newer < runner.LateRunReads {
				h.wantList(t, false)
			} else {
				h.wantList(t, true, own[len(own)-1])
			}
		})
	}
	t.Run("under a person's commit, its answer lost", func(t *testing.T) {
		h := harness(t)
		hook := filepath.Join(h.remote, "hooks", "post-receive")
		if err := os.WriteFile(hook, []byte("#!/bin/sh\nb=refs/heads/fugaro/"+runID+"\n"+
			"git update-ref $b $(git -c user.name=p -c user.email=p@example.com commit-tree \"$b^{tree}\" -p $b -m theirs)\nkill -9 $PPID\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		h.followUp(t, followID, runID, "Go on.")
		rec, err := h.run(t, implement("work"), review("ship", 0))
		if err != nil || rec.Outcome != runstore.OutcomeNone || rec.CutHead != "" || !slices.Equal(rec.CutHeads, []string{rec.HeadSHA}) {
			t.Fatalf("err = %v, record = %+v", err, rec)
		}
		if err := os.Remove(hook); err != nil {
			t.Fatal(err)
		}
		theirs := h.remoteTip(t)
		retry(t, h)
		h.wantList(t, false, theirs)
	})
	t.Run("one of several", func(t *testing.T) {
		h := harness(t)
		h.follows(t, followID, runID)
		h.editRecord(t, followID, func(rec *runstore.Record) {
			landed := rec.PushedHead
			rec.PushedHead, rec.CutHead = "", strings.Repeat("a", 40)
			// The agent went back to where the run started and pushed that too.
			rec.CutHeads = []string{landed, rec.FollowUp.StartSHA, rec.CutHead}
		})
		b := h.personCommits(t, "b.txt")
		retry(t, h)
		h.wantList(t, true, b)
	})
	t.Run("the previous run's own, over an earlier push", func(t *testing.T) {
		h := harness(t)
		h.follows(t, followID, runID)
		h.editRecord(t, followID, func(rec *runstore.Record) {
			rec.CutHead, rec.PushedHead = rec.PushedHead, rec.FollowUp.StartSHA
		})
		h.follows(t, follow2ID, followID)
		h.wantList(t, false)
	})
	t.Run("the previous run's own, that never landed", func(t *testing.T) {
		h := harness(t)
		h.editRecord(t, runID, func(rec *runstore.Record) { rec.CutHead = strings.Repeat("a", 40) })
		h.follows(t, followID, runID)
		h.wantList(t, false)
	})
}

func TestPersonCommitsSurviveARebase(t *testing.T) {
	moveBase := func(t *testing.T, h *fuHarness, name string) {
		commitToRemote(t, h.harness, func(dir string) { testutil.WriteFiles(t, dir, map[string]string{name: "the base's side\n"}) })
	}
	rebases := func(t *testing.T, h *fuHarness, steps ...step) *runstore.Record {
		t.Helper()
		h.followUpRecipe(t, followID, runID, "Put it back on main.", rebaseTask(t))
		rec, err := h.run(t, steps...)
		if err != nil || rec.Status != runstore.StatusSucceeded {
			t.Fatalf("rec = %+v, err = %v", rec, err)
		}
		return rec
	}
	agentRebases := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, "git rebase -q origin/main")
		return implement("mine")(t, ctx, req)
	}
	for _, tc := range []struct {
		name, base string
		person     bool
		run        func(t *testing.T, h *fuHarness) *runstore.Record
	}{
		{"by a rebase run, clean", "base.txt", true, func(t *testing.T, h *fuHarness) *runstore.Record { return rebases(t, h) }},
		{"by a rebase run, through a conflict", "a.txt", true, func(t *testing.T, h *fuHarness) *runstore.Record {
			return rebases(t, h, resolveTheFile("a.txt"))
		}},
		{"by a rebase run, no person's commit", "base.txt", false, func(t *testing.T, h *fuHarness) *runstore.Record { return rebases(t, h) }},
		{"by the follow-up's own agent", "base.txt", true, func(t *testing.T, h *fuHarness) *runstore.Record {
			return h.follows(t, followID, runID, agentRebases, review("ship", 0))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := followUpHarness(t, "", nil)
			var old []string
			if tc.person {
				old = append(old, h.personCommits(t, "a.txt"))
			}
			moveBase(t, h, tc.base)
			rec := tc.run(t, h)
			var renamed []string
			if tc.person {
				renamed = strings.Fields(testutil.Git(t, h.remote, "log", "--format=%H", "--grep=Person adds a.txt", rec.PushedHead))
				if len(renamed) != 1 || renamed[0] == old[0] {
					t.Fatalf("the person's commit is %q after the rebase, was %q", renamed, old)
				}
			}
			h.wantList(t, false, append(slices.Clone(old), renamed...)...)
			h.follows(t, follow2ID, followID)
			h.wantList(t, false, renamed...)
		})
	}
	t.Run("a push that did not land", func(t *testing.T) {
		h := followUpHarness(t, "", nil)
		a := h.personCommits(t, "a.txt")
		moveBase(t, h, "base.txt")
		rec := rebases(t, h)
		h.editRecord(t, followID, func(r *runstore.Record) { r.PushingHead, r.PushedHead = rec.PushedHead, "" })
		h.personDoes(t, func(dir string) { testutil.Git(t, dir, "reset", "--quiet", "--hard", a) })
		h.follows(t, follow2ID, followID)
		h.wantList(t, false, a)
	})
}

func TestAResumeKeepsPersonCommits(t *testing.T) {
	h := followUpHarness(t, "", nil)
	a := h.personCommits(t, "a.txt")
	h.editRecord(t, runID, func(rec *runstore.Record) {
		rec.FollowUp = &runstore.FollowUp{PR: 1, PreviousRun: followID, StartSHA: a, PersonCommits: []string{a}, PersonCommitsUnsure: true}
		rec.PushedHead = a
	})
	h.first.PushedHead = a
	paused(t, h, "implement")
	h.followUpSpec(t, resumeTask(h, "Carry the change on"))
	rec, err := h.run(t, implement("resumed"), review("ship", 0))
	mustReady(t, rec, err)
	h.wantList(t, true, a)
}

// Every review level reads the person's commits, and only a follow-up with a
// list has them.
func TestReviewPromptNamesPersonCommits(t *testing.T) {
	ships := []step{review("ship", 0), review("ship", 0), review("ship", 0)}
	h := followUpHarness(t, criticalLevelsCfg(t), nil, append([]step{implement("feature")}, ships...)...)
	const says = "They are part of the change"
	for _, call := range h.agent.calls {
		if strings.Contains(call.Prompt+call.AppendSystemPrompt, says) {
			t.Fatalf("a first run is told of a person's commits:\n%s", call.Prompt)
		}
	}
	h.follows(t, followID, runID, append([]step{implement("one")}, ships...)...)
	for _, call := range h.agent.calls {
		if strings.Contains(call.Prompt+call.AppendSystemPrompt, says) {
			t.Fatalf("a follow-up with no person's commit is told of some:\n%s", call.Prompt)
		}
	}
	a := h.personCommits(t, "a.txt")
	h.follows(t, follow2ID, followID, append([]step{implement("two")}, ships...)...)
	if len(h.agent.calls) != 4 {
		t.Fatalf("%d calls, want the implement stage and three reviews", len(h.agent.calls))
	}
	if sys := h.agent.calls[0].AppendSystemPrompt; !strings.Contains(sys, a) || !strings.Contains(sys, says) {
		t.Fatalf("the implement stage is not told of %s:\n%s", a, sys)
	}
	for i, call := range h.agent.calls[1:] {
		if !strings.Contains(call.Prompt, a) || !strings.Contains(call.Prompt, says) {
			t.Errorf("review level %d is not told of %s:\n%s", i+1, a, call.Prompt)
		}
	}
}
