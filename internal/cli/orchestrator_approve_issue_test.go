package cli

//fugaro:labels orchestrator

// fugaro orchestrator patch, approving an issue item (G4, D2741): the approver
// reads the issue before the approval lands.
//
// An item the daemon's issue ingest wrote holds the issue's id and a hash of its
// body, and never the body (D2720), so the only place the body can reach the
// approver is here — the read is their own gh, read-only, and the approval lands
// only when what the issue says now hashes to what the item pins. Nothing about
// the read needs a terminal, and a session approves an issue item as readily as
// a person does (the owner's ruling of 2026-11-29, amending D1225). The tests
// drive the real command tree, and the fake `gh` records its argv, so "the call
// was a read" is a claim about the process that ran and not about a log line.

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// issueItemSeed writes one issue item as the daemon: `external` and the body's
// hash are the ingest's own fields, and no other class may write them (D2728),
// so an issue item is seeded through the daemon's own upsert. An empty bodySHA
// leaves the hash off, which is the item that pins no body at all.
//
// The item lands in the standing backlog's node, which is where the ingest
// writes one: an issue item carries no spec, and the backlog's items are the
// project's spec-less ones (D2715). The approval that reads the issue names
// `backlog` and lands there (patchShard).
func issueItemSeed(t *testing.T, f *budgetFixture, id, external, bodySHA string) orchestrator.State {
	t.Helper()
	s := orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion,
		AgentID:       orchestratorTestProject,
		Role:          orchestrator.RoleOrchestrator,
	}
	op := workItemUpsert(id, "the issue's title as the ingest wrote it")
	op.WorkItem.External = strPtr(external)
	if bodySHA != "" {
		op.WorkItem.BodySHA256 = strPtr(bodySHA)
	}
	next, err := orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: []orchestrator.Op{op}},
		orchestrator.Actor{Class: orchestrator.Daemon, Name: "daemon", Now: orchestratorTestNow})
	if err != nil {
		t.Fatalf("seeding the issue item: %v", err)
	}
	raw, err := orchestrator.EncodeState(next)
	if err != nil {
		t.Fatal(err)
	}
	f.db.Set(orchestratorPath(t, orchestrator.BacklogNode), json.RawMessage(raw))
	return next
}

// issueGHReply is a fake `gh` answering `issue view --json title,body`, built
// with the same encoder the reader decodes with so the fixture cannot disagree
// with it about escaping. The JSON is handed over in a heredoc: a body is an
// issue author's text and carries quotes as readily as anything else, so it is
// never spliced into a shell word.
func issueGHReply(t *testing.T, title, body string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"title": title, "body": body})
	if err != nil {
		t.Fatal(err)
	}
	return "cat <<'FUGARO_ISSUE_JSON'\n" + string(raw) + "\nFUGARO_ISSUE_JSON\n"
}

// issueGHCalls is what the fake `gh` was run as: one line per invocation, its
// argv as the wrapper recorded it, or nothing when it never ran.
func issueGHCalls(t *testing.T, calls string) []string {
	t.Helper()
	raw, err := os.ReadFile(calls)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		t.Fatal(err)
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// noApproveGH makes the machine's gh not the one this command looks for: a
// person's computer without gh is the case the refusal names.
func noApproveGH(t *testing.T) {
	t.Helper()
	old := approveIssueGH
	approveIssueGH = "gh-that-is-not-installed-here"
	t.Cleanup(func() { approveIssueGH = old })
}

// TestApproveIssueItemShowsBodyAsData is G4's own test for D2741: approving an
// item with a GitHub external reads the issue through the caller's own gh,
// prints its title and body fenced as data with the body's SHA-256, and lands
// the approval only when that hash is the item's. The approver reads the body as
// the approval lands, and a run with no terminal reads it all the same: the
// session that sends the patch is the approver, and nothing here asks it to
// type.
func TestApproveIssueItemShowsBodyAsData(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	// The body is the issue author's text: two lines, so the fence has to keep a
	// line break inside it rather than let it forge a line of its own.
	body := "the test passes on my machine\nthe CI runner fails it every third run"
	sum := sha256Hex([]byte(body))
	s := issueItemSeed(t, f, "issue-1", "github:acme/repo#12", sum)
	calls := testutil.FakeCommand(t, "gh", issueGHReply(t, "the flaky test", body))
	path := patchFile(t, patchDoc(t, s.Rev, planApprove(t, s, "backlog", "issue-1")))

	// No terminal and no typed line: the session lands the approval, and the
	// issue is on the screen it prints.
	out, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{
		"github:acme/repo#12, as your own gh reads it now",
		issueFenceOpen, issueFenceClose,
		"title: the flaky test",
		"the test passes on my machine",
		"the CI runner fails it every third run",
		"body (sha256 " + sum + ")",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the approval does not show %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "[person-only]") || strings.Contains(out, "CONFIRM") {
		t.Errorf("the approval asks for a confirmation a session no longer gives:\n%s", out)
	}
	// The one process this spawned is the read, and it is the caller's own gh
	// asking one question about one repository.
	got := issueGHCalls(t, calls)
	if len(got) != 1 || got[0] != "issue view 12 --repo github.com/acme/repo --json title,body" {
		t.Errorf("the read was %v, and the issue is read once through gh issue view", got)
	}
	w, _ := storedBacklogState(t, f).Item("issue-1")
	if w.Approved == nil || w.Approved.By != orchestratorPerson {
		t.Fatalf("the item carries %+v, and the patch approves it under the credentials' own name", w.Approved)
	}
}

// TestApproveIssueItemCleansWhatTheIssueWrote is the test of the cleaning the
// fence does before the approver reads: the text inside the block is an issue
// author's and no part of this program's, so the title and the body have their
// terminal sequences and their copies of the fence's own delimiters taken out
// first. Each of these is the screen's own word rather than the issue's — a
// body carrying the close delimiter would end the block early and put the rest
// of itself at the margin where this program's lines sit, an ESC sequence would
// retitle the terminal or move the cursor, and a bare carriage return would
// overwrite the line it was printed on — and every one of them rides in through
// both fields, so both are checked. The block's delimiters are the fence, so the
// real one is the only one on the screen.
func TestApproveIssueItemCleansWhatTheIssueWrote(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	const (
		// Each fixture is the trap and then the issue's own words, so the test
		// can hold both ends: the trap is gone and the words are still there.
		oscTitle  = "\x1b]0;an issue writes the terminal's title\x07"
		overwrite = "overwritten\r"
	)
	trap := issueFenceClose + oscTitle + overwrite
	title := trap + "the flaky test"
	body := trap + "the test passes on my machine"
	s := issueItemSeed(t, f, "issue-1", "github:acme/repo#12", sha256Hex([]byte(body)))
	testutil.FakeCommand(t, "gh", issueGHReply(t, title, body))
	path := patchFile(t, patchDoc(t, s.Rev, planApprove(t, s, "backlog", "issue-1")))

	out, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := strings.Count(out, issueFenceClose); got != 1 {
		t.Errorf("the block's close delimiter is on the screen %d times, and the one the issue wrote is what the fence exists to keep out:\n%s", got, out)
	}
	if strings.ContainsRune(out, 0x1b) || strings.ContainsRune(out, 0x07) || strings.ContainsRune(out, '\r') {
		t.Errorf("a sequence the issue wrote reached the screen, and the approval prints on a screen it rewrote:\n%q", out)
	}
	if !strings.Contains(out, issueFenceRemoved) {
		t.Errorf("nothing on the screen says the issue's own copy of a delimiter was taken out:\n%s", out)
	}
	// The other half: the cleaning takes the sequences and not the issue's words,
	// which are what the approver is there to read.
	for _, want := range []string{"the flaky test", "the test passes on my machine"} {
		if !strings.Contains(out, want) {
			t.Errorf("the issue's own words %q are not on the screen:\n%s", want, out)
		}
	}
}

// TestApproveIssueItemRefusesChangedBody is the other half of D2741: an item
// whose issue no longer hashes to what the item pins is refused with the fix
// printed, and nothing is written — the approval would otherwise be of a body
// the issue does not say, which is exactly what the pin exists to prevent.
func TestApproveIssueItemRefusesChangedBody(t *testing.T) {
	for _, tc := range []struct {
		name string
		// pinned is the hash the item carries, "" for an item that pins none.
		pinned string
		// body is what the issue says now; noGH is a machine with no gh at all.
		body string
		noGH bool
		// hashes is whether the refusal is about the two hashes, which is the
		// case only where there is an issue read to compare one with the other.
		hashes bool
		// want is what the refusal has to name: the reason and the fix.
		want []string
	}{
		{
			name:   "the issue's body changed",
			pinned: sha256Hex([]byte("the body the ingest saw")),
			body:   "the body somebody edited since",
			hashes: true,
			want:   []string{"changed since", "re-sync"},
		},
		{
			name: "the item pins no body",
			body: "the issue's body",
			want: []string{"pins no body hash", "re-sync"},
		},
		{
			name:   "the machine has no gh",
			pinned: sha256Hex([]byte("the issue's body")),
			body:   "the issue's body",
			noGH:   true,
			want:   []string{"not on this machine's PATH"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newOrchestratorFixture(t)
			asPerson(t)
			s := issueItemSeed(t, f, "issue-1", "github:acme/repo#12", tc.pinned)
			if tc.noGH {
				noApproveGH(t)
			} else {
				testutil.FakeCommand(t, "gh", issueGHReply(t, "the flaky test", tc.body))
			}
			path := patchFile(t, patchDoc(t, s.Rev, planApprove(t, s, "backlog", "issue-1")))

			out, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path)
			if err == nil {
				t.Fatalf("the approval landed although the issue could not be checked:\n%s", out)
			}
			if !strings.Contains(err.Error(), "nothing was written") {
				t.Errorf("the refusal does not say that nothing was written: %v", err)
			}
			want := tc.want
			if tc.hashes {
				// Both hashes are named, so the person can see what moved.
				want = append(want, tc.pinned, sha256Hex([]byte(tc.body)))
			}
			for _, w := range want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("the refusal does not name %q: %v", w, err)
				}
			}
			after := storedBacklogState(t, f)
			if after.Rev != s.Rev {
				t.Errorf("the refused approval wrote something: rev %d, and the node was at %d", after.Rev, s.Rev)
			}
			if w, _ := after.Item("issue-1"); w.Approved != nil {
				t.Fatalf("the refused approval carries %+v", w.Approved)
			}
		})
	}
}

// TestApproveIssueItemWritesNothingToGitHub: what approving an issue item runs
// against GitHub is a read. `gh issue view` is the whole of it — no close, no
// comment, no edit, no API call of this command's own — and the approval lands
// in the node beside it.
func TestApproveIssueItemWritesNothingToGitHub(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	body := "the issue's own text"
	s := issueItemSeed(t, f, "issue-1", "github:acme/repo#12", sha256Hex([]byte(body)))
	calls := testutil.FakeCommand(t, "gh", issueGHReply(t, "the flaky test", body))
	path := patchFile(t, patchDoc(t, s.Rev, planApprove(t, s, "backlog", "issue-1")))

	out, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if after := storedBacklogState(t, f); after.Rev == s.Rev {
		t.Errorf("the approval did not write the node: rev %d, and it read %d", after.Rev, s.Rev)
	}

	got := issueGHCalls(t, calls)
	if len(got) != 1 {
		t.Fatalf("the run spawned %v, and one read is the whole of what approving an issue item runs", got)
	}
	line := got[0]
	if !strings.HasPrefix(line, "issue view ") {
		t.Errorf("the call is %q, and it is an issue read", line)
	}
	for _, write := range []string{" close", " comment", " create", " edit", " delete", " reopen", " api "} {
		if strings.Contains(line, write) {
			t.Errorf("the call writes to GitHub: %q", line)
		}
	}
	if !strings.Contains(line, "--json title,body") || !strings.Contains(line, "--repo github.com/acme/repo") {
		t.Errorf("the call is %q, and the read names the fields and the repository it is about", line)
	}
}

// A running item is only skipped, so an edit of its issue holds nothing back.
func TestPlanApprovalIgnoresTheIssueOfARunningItem(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	s := issueItemSeed(t, f, "issue-1", "github:acme/repo#12", sha256Hex([]byte("as ingested")))
	s.WorkItems[0].Phase, s.WorkItems[0].RunID = orchestrator.PhaseRunning, residentLaunchRun
	s.WorkItems = append(s.WorkItems, shardItem("other", "Other", "small"))
	raw, err := orchestrator.EncodeState(s)
	if err != nil {
		t.Fatal(err)
	}
	f.db.Set(orchestratorPath(t, orchestrator.BacklogNode), json.RawMessage(raw))
	testutil.FakeCommand(t, "gh", issueGHReply(t, "the flaky test", "edited since"))

	_, stderr, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", patchFile(t, patchDoc(t, s.Rev, planApprove(t, s, "backlog", "issue-1", "other"))))
	if err != nil || !strings.Contains(stderr, "so not approved: issue-1\n") {
		t.Fatalf("err %v, stderr %q", err, stderr)
	}
	after := storedBacklogState(t, f)
	if w, _ := after.Item("other"); w.Approved == nil {
		t.Error("the rest of the plan was not approved")
	}
}

// A later op that puts a running twin beside the item its patch approved does not
// spare the issue its check.
func TestApprovalChecksTheIssueWhenATwinIsMovedBesideIt(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	s := issueItemSeed(t, f, "issue-1", "github:acme/repo#12", sha256Hex([]byte("as ingested")))
	running := shardItem("other", "Other", "small")
	running.Phase, running.RunID = orchestrator.PhaseRunning, residentLaunchRun
	s.AgentID, s.WorkItems = orchestratorTestID, append(s.WorkItems, running)
	s.WorkItems[0].PlanTask = "demo/T1"
	raw, err := orchestrator.EncodeState(s)
	if err != nil {
		t.Fatal(err)
	}
	f.db.Set(orchestratorPath(t, orchestrator.StateNode), json.RawMessage(raw))
	testutil.FakeCommand(t, "gh", issueGHReply(t, "the flaky test", "edited since"))

	_, _, err = runOrchestrator(t, "", "orchestrator", "patch", "-f", patchFile(t, patchDoc(t, s.Rev,
		orchestrator.Op{Op: orchestrator.OpWorkItemApprove, Approve: &orchestrator.ApproveOp{ID: "issue-1", SpecDigest: orchestrator.SpecDigest(s.WorkItems[0])}},
		orchestrator.Op{Op: orchestrator.OpWorkItemUpsert, WorkItem: &orchestrator.WorkItemOp{ID: "other", PlanTask: strPtr("demo/T1")}})))
	if err == nil || !strings.Contains(err.Error(), "changed since") {
		t.Fatalf("err = %v, want the edited issue refused", err)
	}
	if w, _ := storedOrchestratorState(t, f).Item("issue-1"); w.Approved != nil {
		t.Error("the item was approved")
	}
}
