package cli

//fugaro:labels pause

// PR22's CLI half: `fugaro pause RUN` asks a running run to suspend itself at
// its next safe point (docs/model-credentials-routing, contract-pause).
//
// The ask is two writes and nothing else. The launcher's own record — who asked
// and the instant the run comes back at — is the credentials service's, written
// through its pause-request route, because the service is what honours it at
// the /pause the run later makes and what resumes the chain at that instant
// (R8, D3189). The run's own half is one message carrying the pause flag on the
// channel `fugaro tell` uses (runmsg, F25), which the runner reads at its next
// quiet point and answers by suspending exactly as it does for a refused
// credential. Every refusal is made before either write, so a refused ask
// leaves the run's prefix and the service's own record as they were.
//
// The world is tell_test.go's: the launch-budget fixture, one launched run
// whose record the test writes, and the roles database for the cases about who
// may ask.

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/runmsg"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

const pauseAskRunID = "20261206-184138-abcd"

// pauseSeen is one pause-request call the command made, as the fake recorded it.
type pauseSeen struct {
	URL string
	Req credsvc.PauseRequestCall
}

// fakePauseRequests replaces the one seam the launcher's pause goes through. No
// test mints a real identity token or reaches a service.
func fakePauseRequests(t *testing.T) *[]pauseSeen {
	t.Helper()
	seen := &[]pauseSeen{}
	prev := pauseRequestDo
	pauseRequestDo = func(_ context.Context, url string, req credsvc.PauseRequestCall) error {
		*seen = append(*seen, pauseSeen{URL: url, Req: req})
		return nil
	}
	t.Cleanup(func() { pauseRequestDo = prev })
	return seen
}

// pauseRecord is the record of a run that is working and whose runner honours
// the pause flag: the stage it is in, the status it carries while it works, and
// the message block a current runner advertises (F25). Its fields are the ones
// pause reads, and the rest are what a running record carries.
func pauseRecord(id string) *runstore.Record {
	return &runstore.Record{Version: 1, RunID: id, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusRunning, Stage: "implement",
		Messages: &runmsg.Record{Accepting: true, Format: runmsg.Format,
			Flags: []string{runmsg.FlagNow, runmsg.FlagWrapUp, runmsg.FlagPause}}}
}

// pauseRig is the world an asking case runs in: the cloud fixture with a
// credentials service configured, one launched run in flight, that run's record
// as the case asks for, and the seam stubbed. rec nil lands a run that has
// written no record yet.
func pauseRig(t *testing.T, rec *runstore.Record) (*cloudFixture, string) {
	t.Helper()
	f := newCloudFixture(t)
	f.appendConfig(t, "credentials_service: { url: "+intakeTestCredentialsURL+" }\n")
	id := pauseAskRunID
	exec := seedRun(t, f, id, "", "someone@example.com", true)
	f.run.SetState(exec, backend.StateRunning)
	if rec != nil {
		writeRecord(t, f, id, rec)
	}
	return f, id
}

// pauseRef is how a case names the run: the full form, which is what pause
// takes without a lookup.
func pauseRef(id string) string { return appSlug + "/" + id }

// pausedRequestNode stores the credentials service's mark for a pause the
// launcher asked for: pausedNode with the node's own `reason` member, which is
// the whole of what tells a requested pause from a refusal's (contract-pause,
// PauseMemberReason).
func pausedRequestNode(t *testing.T, f *cloudFixture, id, chain string, resumeAt time.Time) {
	t.Helper()
	n := runstore.PauseNode{
		Launcher: "112233445566778899", ResumeAt: resumeAt.UnixMilli(),
		Chain: chain, PausedSeconds: 600, Reason: runstore.PauseReasonRequested,
	}
	raw, err := n.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	f.budget.DB.Set(runstore.PauseNodePath(appSlug, id), json.RawMessage(raw))
}

// TestPauseAsksARunningRun is PR22's red step: the launcher's ask records the
// instant with the credentials service, sends the run one pause-flagged
// message, and reports the ask. Nothing of the run is ended here — the run
// reads the ask at its next quiet point and suspends itself — so the record,
// the execution and the cancel marker are all untouched.
func TestPauseAsksARunningRun(t *testing.T) {
	f, id := pauseRig(t, pauseRecord(pauseAskRunID))
	seen := fakePauseRequests(t)
	before := time.Now().UTC()

	out, errOut, err := execute(t, "pause", "--json", pauseRef(id))
	if err != nil {
		t.Fatalf("pause: %v (%s)", err, errOut)
	}
	var res pauseResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("pause --json is not a pause result: %v\n%s", err, out)
	}
	if res.Run != pauseRef(id) || res.Project == "" || res.Seq < 1 {
		t.Fatalf("pause reports %+v, want the run, the project and the message's number", res)
	}

	// One call, to the installation's own service, naming the run and the
	// instant — and the instant is the one the command printed, because the
	// service is what resumes the chain at it and the two surfaces may never
	// disagree about when that is.
	if len(*seen) != 1 {
		t.Fatalf("the command made %d pause-request calls, want one", len(*seen))
	}
	got := (*seen)[0]
	if got.URL != intakeTestCredentialsURL {
		t.Errorf("the ask went to %s, want the installation's own credentials service (%s)", got.URL, intakeTestCredentialsURL)
	}
	if got.Req.Slug != appSlug || got.Req.Run != id {
		t.Errorf("the ask named %s/%s, want %s/%s", got.Req.Slug, got.Req.Run, appSlug, id)
	}
	at, err := time.Parse(time.RFC3339, res.ResumeAt)
	if err != nil {
		t.Fatalf("resume_at %q is not an instant: %v", res.ResumeAt, err)
	}
	if want := before.Add(pauseDefaultFor); at.Before(want.Add(-time.Minute)) || at.After(want.Add(time.Minute)) {
		t.Errorf("resume_at = %s, want about an hour from now (%s): the default is one hour when the launcher names neither flag", at.Format(time.RFC3339), want.Format(time.RFC3339))
	}
	if d := got.Req.ResumeAt - at.UnixMilli(); d < -1000 || d > 1000 {
		t.Errorf("the service was told %d ms and the command printed %s (%d ms apart): the two may not disagree about when the run comes back",
			got.Req.ResumeAt, at.Format(time.RFC3339), d)
	}

	// The run's own half: exactly one message, at the path RM0 defines, asking
	// for the pause flag and saying what it is.
	if keys := tellPrefixKeys(t, f, id); len(keys) != 1 || keys[0] != runmsg.Path(appSlug, id, res.Seq) {
		t.Fatalf("the run's message prefix holds %v, want exactly %s", keys, runmsg.Path(appSlug, id, res.Seq))
	}
	m := tellSent(t, f, id, res.Seq)
	if len(m.Flags) != 1 || m.Flags[0] != runmsg.FlagPause {
		t.Errorf("message flags = %v, want exactly %q: the runner reads the stop out of the flag and never out of the text", m.Flags, runmsg.FlagPause)
	}
	if m.Text != pauseAskText {
		t.Errorf("message text = %q, want %q", m.Text, pauseAskText)
	}
	if m.Version != runmsg.Format {
		t.Errorf("message version = %d, want the format the run advertised (%d)", m.Version, runmsg.Format)
	}

	// The ask is the whole of what the CLI does: a pause is taken by the run
	// itself, so nothing of it is ended, cancelled or marked here.
	if cancelled(t, f, id) {
		t.Error("pause wrote the cancel marker: the ask stops the run at its own quiet point and ends nothing")
	}
	human, _, err := execute(t, "pause", pauseRef(id))
	if err != nil {
		t.Fatalf("pause: %v (%s)", err, human)
	}
	// The second command takes its own instant, a second or so after the first,
	// so the line is compared within two seconds, never for equal text.
	humanAt, perr := time.Parse(time.RFC3339, regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ`).FindString(human))
	if !strings.Contains(human, task.ShortRun(pauseRef(id))) || perr != nil || humanAt.Sub(at).Abs() > 2*time.Second {
		t.Errorf("the line does not name the run and the instant it comes back at:\n%s", human)
	}
}

// TestPauseWhen is the instant --until and --for name, and the refusals of the
// two values that name none: a --until that is not an instant, a --for that is
// not a length, and the length zero (which is nothing to wait for rather than a
// pause). The command refuses the two flags together itself, which is a test of
// the command (TestPauseUntilAndForTogetherAreRefused).
func TestPauseWhen(t *testing.T) {
	now := time.Date(2026, 12, 6, 18, 41, 38, 0, time.UTC)
	at, err := pauseWhen("", "", now)
	if err != nil || !at.Equal(now.Add(pauseDefaultFor)) {
		t.Errorf("pauseWhen with neither flag = %v, %v, want an hour from now", at, err)
	}
	at, err = pauseWhen("", "90m", now)
	if err != nil || !at.Equal(now.Add(90*time.Minute)) {
		t.Errorf("pauseWhen --for 90m = %v, %v, want 90 minutes from now", at, err)
	}
	// --until is an instant of its own, with its own offset, and it is the
	// instant the service holds: the zone is normalised to UTC and the moment
	// is not moved.
	at, err = pauseWhen("2026-12-07T02:00:00+02:00", "", now)
	if err != nil || !at.Equal(time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("pauseWhen --until with an offset = %v, %v, want the same moment in UTC", at, err)
	}
	for _, tc := range []struct{ name, until, forDur string }{
		{"a --until that is not an instant", "tomorrow", ""},
		{"a --for that is not a length", "", "4"},
		{"a --for of nothing", "", "0"},
		{"a --for that runs backwards", "", "-1h"},
	} {
		if _, err := pauseWhen(tc.until, tc.forDur, now); err == nil {
			t.Errorf("pauseWhen accepted %s", tc.name)
		}
	}
}

// TestPauseForReachesTheService: a length is measured once, by the command, and
// what travels is the instant — the service holds one instant per pause and
// never a length to count from its own clock.
func TestPauseForReachesTheService(t *testing.T) {
	_, id := pauseRig(t, pauseRecord(pauseAskRunID))
	seen := fakePauseRequests(t)
	before := time.Now().UTC()

	out, _, err := execute(t, "pause", "--for", "90m", pauseRef(id))
	if err != nil {
		t.Fatalf("pause --for 90m: %v\n%s", err, out)
	}
	if len(*seen) != 1 {
		t.Fatalf("the command made %d pause-request calls, want one", len(*seen))
	}
	at := time.UnixMilli((*seen)[0].Req.ResumeAt).UTC()
	if want := before.Add(90 * time.Minute); at.Before(want.Add(-time.Minute)) || at.After(want.Add(time.Minute)) {
		t.Errorf("the service was told %s, want about 90 minutes from now (%s)", at.Format(time.RFC3339), want.Format(time.RFC3339))
	}
	// The two flags together ask for two different instants, so the command
	// refuses them itself, before anything is read or written.
	seen2 := fakePauseRequests(t)
	_, _, err = execute(t, "pause", "--for", "90m", "--until", "2026-12-07T02:00:00Z", pauseRef(id))
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("pause with both flags: err = %v (exit %d), want a refusal", err, ExitCode(err))
	}
	if len(*seen2) != 0 {
		t.Errorf("the refused ask called the service %d times", len(*seen2))
	}
}

// TestPauseRefusesAViewer: pausing takes the role cancel takes (D3197 applied
// to the launcher's own pause too), so a viewer at the run's repository is
// refused before the service is asked and before any message is written.
func TestPauseRefusesAViewer(t *testing.T) {
	noAgentSession(t)
	f := newLaunchBudget(t, "off")
	f.appendConfig(t, "credentials_service: { url: "+intakeTestCredentialsURL+" }\n")
	accessRunNode(t, f, userStored(t, accessViewer, accesslib.RoleViewer, accessRepoA))
	accessRunAs(t, accessViewer)
	const id = pauseAskRunID
	exec := seedRun(t, f.cloudFixture, id, "", "someone@example.com", true)
	f.run.SetState(exec, backend.StateRunning)
	writeRecord(t, f.cloudFixture, id, pauseRecord(id))
	seen := fakePauseRequests(t)

	_, _, err := execute(t, "pause", "--json", pauseRef(id))
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("the viewer's pause: err = %v (exit %d), want a refusal", err, ExitCode(err))
	}
	for _, want := range []string{
		"nothing was paused", "cancelling " + accessRepoA, "needs the role operator", "holds the role viewer",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if len(*seen) != 0 {
		t.Errorf("a refused ask called the service %d times: the record of an instant nothing honours is a pause that outlives its run", len(*seen))
	}
	if keys := tellPrefixKeys(t, f.cloudFixture, id); len(keys) != 0 {
		t.Errorf("a refused ask wrote a message anyway: %v", keys)
	}
}

// TestPauseRefusesStagesAndStates: the refusals that need no service, each
// before anything is recorded — a run in a stage a resumed run cannot enter, a
// run that is already paused, and a run that has finished. Each names the run
// and the fact that refused it, and each leaves both halves of the ask
// unwritten.
func TestPauseRefusesStagesAndStates(t *testing.T) {
	for _, tc := range []struct {
		name string
		rec  *runstore.Record
		want []string
	}{
		{
			name: "a finalize-stage run",
			rec: func() *runstore.Record {
				r := pauseRecord(pauseAskRunID)
				r.Stage = "finalize"
				return r
			}(),
			want: []string{"cannot suspend", "finalize", "a resumed run cannot enter it", "Nothing was paused", "fugaro cancel"},
		},
		{
			name: "a writeback-stage run",
			rec: func() *runstore.Record {
				r := pauseRecord(pauseAskRunID)
				r.Stage = "writeback"
				return r
			}(),
			want: []string{"writeback", "Nothing was paused"},
		},
		{
			name: "an already-paused run",
			rec: func() *runstore.Record {
				r := pauseRecord(pauseAskRunID)
				r.Status = runstore.StatusPaused
				return r
			}(),
			want: []string{"already paused", "Nothing was paused"},
		},
		{
			name: "a finished run",
			rec: func() *runstore.Record {
				r := pauseRecord(pauseAskRunID)
				r.Status = runstore.StatusSucceeded
				r.Outcome = runstore.OutcomeReady
				return r
			}(),
			want: []string{"has finished", "Nothing was paused"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, id := pauseRig(t, tc.rec)
			seen := fakePauseRequests(t)

			_, _, err := execute(t, "pause", "--json", pauseRef(id))
			if err == nil || ExitCode(err) != ExitUserError {
				t.Fatalf("pause of %s: err = %v (exit %d), want a refusal", tc.name, err, ExitCode(err))
			}
			for _, want := range append([]string{task.ShortRun(id)}, tc.want...) {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not say %q: %v", want, err)
				}
			}
			if len(*seen) != 0 {
				t.Errorf("%s: a refused ask called the service %d times", tc.name, len(*seen))
			}
			if keys := tellPrefixKeys(t, f, id); len(keys) != 0 {
				t.Errorf("%s: a refused ask wrote a message anyway: %v", tc.name, keys)
			}
		})
	}
}

// TestPauseRefusesARunnerWithoutTheFlag: a runner that does not read messages
// at all, one whose recipe has no coder stage, and one whose record lists no
// pause flag. Each would take the message as ordinary text or never read it,
// and each refusal names the release or the block that would change it (F24,
// F25).
func TestPauseRefusesARunnerWithoutTheFlag(t *testing.T) {
	for _, tc := range []struct {
		name string
		rec  *runstore.Record
		want []string
	}{
		{
			name: "a runner that reads no messages",
			rec: func() *runstore.Record {
				r := pauseRecord(pauseAskRunID)
				r.Messages = nil
				return r
			}(),
			want: []string{"does not read messages", "before Fugaro " + messagesSince, "fugaro update", "Nothing was paused"},
		},
		{
			name: "a recipe with no coder stage",
			rec: func() *runstore.Record {
				r := pauseRecord(pauseAskRunID)
				r.Messages = &runmsg.Record{Accepting: false, Format: runmsg.Format}
				return r
			}(),
			want: []string{"reads no messages", "Nothing was paused"},
		},
		{
			name: "a runner that honours no pause",
			rec: func() *runstore.Record {
				r := pauseRecord(pauseAskRunID)
				r.Messages = &runmsg.Record{Accepting: true, Format: runmsg.Format,
					Flags: []string{runmsg.FlagNow, runmsg.FlagWrapUp}}
				return r
			}(),
			want: []string{"does not honour a pause", "fugaro update", "Nothing was paused"},
		},
		{
			name: "a record with no run record yet",
			rec:  nil,
			want: []string{"has no run record yet", "Nothing was paused"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, id := pauseRig(t, tc.rec)
			seen := fakePauseRequests(t)

			_, _, err := execute(t, "pause", "--json", pauseRef(id))
			if err == nil || ExitCode(err) != ExitUserError {
				t.Fatalf("pause of %s: err = %v (exit %d), want a refusal", tc.name, err, ExitCode(err))
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not say %q: %v", want, err)
				}
			}
			if len(*seen) != 0 {
				t.Errorf("%s: a refused ask called the service %d times", tc.name, len(*seen))
			}
			if keys := tellPrefixKeys(t, f, id); len(keys) != 0 {
				t.Errorf("%s: a refused ask wrote a message anyway: %v", tc.name, keys)
			}
		})
	}
}

// TestPauseTakesNoEnding: as cancel and tell do, pause acts on a full run ID or
// <slug>/<run-id> and an ending pauses nothing (D1710). The ending is looked up
// among the live runs and answered with each full ID to paste, which is the
// same rule the other two commands that act on one specific run follow — and a
// full ID of the same run is what the ask actually goes through.
func TestPauseTakesNoEnding(t *testing.T) {
	f, id := pauseRig(t, pauseRecord(pauseAskRunID))
	f.budget.DB.Set("agents/"+appSlug+"/"+id, map[string]any{"repo": "acme/app", "workflow": "web"})
	seen := fakePauseRequests(t)

	_, _, err := execute(t, "pause", "--json", task.ShortRun(id))
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("pause with the run's own ending: err = %v (exit %d), want a refusal", err, ExitCode(err))
	}
	for _, want := range []string{pauseRef(id), "pass one of the full run IDs above"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the ending's refusal does not say %q: %v", want, err)
		}
	}
	if len(*seen) != 0 {
		t.Errorf("an ending called the service %d times: an ending never yields a run here", len(*seen))
	}
	if keys := tellPrefixKeys(t, f, id); len(keys) != 0 {
		t.Errorf("an ending wrote a message anyway: %v", keys)
	}

	if _, _, err := execute(t, "pause", "--json", pauseRef(id)); err != nil {
		t.Fatalf("pause with the full ID: %v", err)
	}
	if len(*seen) != 1 || (*seen)[0].Req.Run != id {
		t.Fatalf("the full ID named %+v, want the one run %s", *seen, id)
	}
	_, _, err = execute(t, "pause", "--json", "ffff")
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("an ending naming no live run: err = %v (exit %d), want a refusal", err, ExitCode(err))
	}
}

// TestRunsLsAndDiagnoseShowARequestedPause: a pause the launcher asked for is
// shown as `paused (requested)` beside its resume instant — in the listing, in
// the listing's document, and in one run's diagnosis — which is what tells it
// from a refusal's pause, the two being different things to do about
// (contract-pause, PauseMemberReason).
func TestRunsLsAndDiagnoseShowARequestedPause(t *testing.T) {
	f := newCloudFixture(t)
	at := lsNow().UTC().Truncate(time.Second)
	resume := at.Add(time.Hour).Truncate(time.Second)
	requested := wallRunIDAt(0, "164000", "7d3e")
	refused := wallRunIDAt(0, "165000", "beef")
	pausedRun(t, f, requested, "", 0, at)
	pausedRequestNode(t, f, requested, requested, resume)
	pausedRun(t, f, refused, "", 0, at)
	pausedNode(t, f, refused, refused, resume, false)

	t.Run("--json", func(t *testing.T) {
		got, _ := lsJSON(t, "--since", "0")
		row, ok := findRow(got.Runs, requested)
		if !ok {
			t.Fatalf("runs ls did not list %s", requested)
		}
		if row.Status != string(runstore.StatusPaused) || row.PauseReason != runstore.PauseReasonRequested {
			t.Errorf("the requested pause = status %q reason %q, want %q %q", row.Status, row.PauseReason, runstore.StatusPaused, runstore.PauseReasonRequested)
		}
		if row.ResumeAt == nil || !row.ResumeAt.Equal(resume) {
			t.Errorf("resume_at = %v, want %s", row.ResumeAt, resume.Format(time.RFC3339))
		}
		// A refusal's pause is the word alone: the reason is what says a
		// launcher asked, and a node that carries none claims none.
		other, ok := findRow(got.Runs, refused)
		if !ok {
			t.Fatalf("runs ls did not list %s", refused)
		}
		if other.Status != string(runstore.StatusPaused) || other.PauseReason != "" {
			t.Errorf("the refusal's pause = status %q reason %q, want the word alone", other.Status, other.PauseReason)
		}
		if got := string(rowJSON(t, requested, "--since", "0")["pause_reason"]); got != `"`+runstore.PauseReasonRequested+`"` {
			t.Errorf("pause_reason on the wire = %s, want %q", got, runstore.PauseReasonRequested)
		}
	})

	t.Run("the text table", func(t *testing.T) {
		out, _, err := execute(t, "runs", "ls", "--since", "0")
		if err != nil {
			t.Fatal(err)
		}
		if want := "paused (" + runstore.PauseReasonRequested + ")"; !strings.Contains(rowLine(t, out, requested), want) {
			t.Errorf("the requested pause's line does not carry %q:\n%s", want, rowLine(t, out, requested))
		}
		if strings.Contains(rowLine(t, out, refused), runstore.PauseReasonRequested) {
			t.Errorf("the refusal's paused line claims a request:\n%s", rowLine(t, out, refused))
		}
	})

	t.Run("diagnose", func(t *testing.T) {
		out, errOut, err := execute(t, "diagnose", "--json", requested)
		if err != nil {
			t.Fatalf("diagnose: %v (%s)", err, errOut)
		}
		var d Diagnosis
		if err := json.Unmarshal([]byte(out), &d); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		if d.Row.PauseReason != runstore.PauseReasonRequested {
			t.Errorf("diagnose's row carries pause_reason %q, want %q", d.Row.PauseReason, runstore.PauseReasonRequested)
		}
		human, _, err := execute(t, "diagnose", requested)
		if err != nil {
			t.Fatal(err)
		}
		if want := "Status:   paused (" + runstore.PauseReasonRequested + ")"; !strings.Contains(human, want) {
			t.Errorf("the diagnosis does not carry %q:\n%s", want, human)
		}
	})
}

// pauseAskTextIsTheRunsOwnLine pins the one sentence a requested pause leaves
// in the run's own prefix: it names no instant, because the instant is the
// service's own record of the launcher's ask and not the run's (D3189).
func TestPauseAskTextNamesNoInstant(t *testing.T) {
	if strings.ContainsAny(pauseAskText, "0123456789") {
		t.Errorf("the ask's text carries a figure (%q): the instant belongs to the service's record, and the run never reads it", pauseAskText)
	}
}
