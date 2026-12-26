package cli

//fugaro:labels resume

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// pauseRetryRig is a due pause, the daemon that resumes it, and a grant each test can
// spoil.
type pauseRetryRig struct {
	*daemonFixture
	d      *orchestratorDaemon
	p      pauseRun
	mu     sync.Mutex
	grants []string // the run of every grant asked for
	grant  func() error
}

func newPauseRetryRig(t *testing.T) *pauseRetryRig {
	t.Helper()
	r := &pauseRetryRig{daemonFixture: newDaemonFixture(t)}
	r.appendConfig(t, "credentials_service:\n  url: "+launchCredsURL+"\n"+poolOnlyTable)
	prev := slipGrant
	slipGrant = func(_ context.Context, _ string, req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if req.Resumes != "" {
			r.grants = append(r.grants, req.Run)
			if r.grant != nil {
				if err := r.grant(); err != nil {
					return credsvc.SlipGrantResponse{}, err
				}
			}
		}
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	}
	t.Cleanup(func() { slipGrant = prev })
	r.p = r.seedPausedRun(t, "20261109-101500-abcd", 9, time.Now().Add(-time.Hour))
	node := runstore.PauseNode{Launcher: "100000000000000000002", ResumeAt: r.p.resume.UnixMilli(), Chain: r.p.run}
	raw, err := node.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	r.db.Set(runstore.PauseNodePath(appSlug, r.p.run), json.RawMessage(raw))
	r.d, _ = r.daemon(t, "")
	return r
}

func (r *pauseRetryRig) launcherFor(d *orchestratorDaemon) *orchestratorPauseLauncher {
	return &orchestratorPauseLauncher{env: d.env, warn: d.warn, now: time.Now,
		identity: func(context.Context, string) (string, error) { return "fake-daemon-identity", nil }}
}

// tick is one pass of the daemon over its pauses.
func (r *pauseRetryRig) tick(t *testing.T, l orchestrator.ResumeLauncher) orchestrator.ResumeOutcome {
	t.Helper()
	out, err := orchestrator.ResumePauses(context.Background(), r.pauses(t, r.d, nil), l, orchestrator.Caps{}, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// resumes is every launch the service was sent for the pause.
func (r *pauseRetryRig) resumes() (runs []string) {
	for _, q := range r.route.launches() {
		if q.Resumes == r.p.run {
			runs = append(runs, q.Run)
		}
	}
	return runs
}

func (r *pauseRetryRig) index(t *testing.T, resumer string) {
	t.Helper()
	if err := runstore.PutResumeIndex(context.Background(), r.pausesBucket(t), runstore.ResumeIndexEntry{
		Slug: appSlug, PausedRun: r.p.run, Resumer: resumer, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

func (r *pauseRetryRig) claim(t *testing.T, run string, age time.Duration) {
	t.Helper()
	raw, _ := json.Marshal(runstore.Claim{Holder: "dead/1/1", At: time.Now().Add(-age)})
	if err := r.runStore(t, run).PutFile(context.Background(), "launching", raw, "application/json"); err != nil {
		t.Fatal(err)
	}
}

func wantShortLine(t *testing.T, err error) {
	t.Helper()
	if n := len(err.Error()); n > 140 {
		t.Errorf("the line is %d characters, want at most 140: %v", n, err)
	}
}

// Every attempt is of one run, whichever step the one before it stopped at.
func TestAFailedResumeIsRetriedAsTheSameRun(t *testing.T) {
	for name, spoil := range map[string]func(*pauseRetryRig){
		"the grant is refused": func(r *pauseRetryRig) {
			r.grant = func() error { r.grant = nil; return errors.New("the grant was refused") }
		},
		"the launch is refused": func(r *pauseRetryRig) {
			r.route.answerLaunch(func(identitywire.LaunchRequest) (int, []byte) {
				r.route.answerLaunch(nil)
				return routeRefusal(identitywire.LaunchNoScope)
			})
		},
		"the launch is answered 503": func(r *pauseRetryRig) {
			r.route.answerLaunch(func(identitywire.LaunchRequest) (int, []byte) {
				r.route.answerLaunch(nil)
				return http.StatusServiceUnavailable, jsonBody(credsvc.WireError{Error: credsvc.ErrorStateUnavailable})
			})
		},
		"cut after the grant": func(r *pauseRetryRig) {
			r.grant = func() error { r.grant = nil; panic("the daemon died") }
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newPauseRetryRig(t)
			spoil(r)
			l := r.launcherFor(r.d)
			func() {
				defer func() { _ = recover() }()
				if out := r.tick(t, l); out.Resumed != 0 || len(out.Refused) != 1 {
					t.Fatalf("the first tick: %+v, want one failed resume", out)
				} else {
					wantShortLine(t, out.Refused[0])
				}
			}()
			if len(r.grants) != 1 {
				t.Fatalf("the first tick asked for the grants %v, want one", r.grants)
			}
			first := r.grants[0]
			if _, err := r.runStore(t, first).ReadClaim(context.Background()); err == nil {
				// A launch whose end nobody knows holds its claim until it is stale.
				if out := r.tick(t, l); out.Resumed != 0 || len(out.Refused) != 0 || len(r.grants) != 1 {
					t.Fatalf("a tick while the claim is live: %+v, grants %v, want nothing asked and nothing said", out, r.grants)
				}
				r.claim(t, first, 2*claimTTL)
			}
			if out := r.tick(t, l); out.Resumed != 1 || len(out.Refused) != 0 {
				t.Fatalf("the next tick: %+v, want the pause resumed", out)
			}
			if out := r.tick(t, l); out.Resumed != 0 {
				t.Fatalf("a third tick resumed the pause again: %+v", out)
			}
			for _, run := range append(r.grants, r.resumes()...) {
				if run != first {
					t.Errorf("a retry was made as run %s, want the first attempt's %s", run, first)
				}
			}
			if n := len(r.run.Executions()); n != 2 {
				t.Errorf("%d executions, want the paused run's and its one resume", n)
			}
		})
	}
}

// Two daemons and `fugaro resume` beside them start one run, on a bucket whose
// conditional writes are atomic as the real one's are.
func TestTwoCallersResumeAsOneRun(t *testing.T) {
	r := newPauseRetryRig(t)
	shortWait(t)
	ctx := context.Background()
	env := memEnv(t, r.cloudFixture)
	from := r.pausesBucket(t)
	for it := from.List(nil); ; {
		o, err := it.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		raw, err := from.ReadAll(ctx, o.Key)
		if err != nil {
			t.Fatal(err)
		}
		if err := env.bucket.Bucket.WriteAll(ctx, o.Key, raw, nil); err != nil {
			t.Fatal(err)
		}
	}
	mine := func() *cloudEnv { return &cloudEnv{lc: env.lc, bucket: env.bucket, be: env.be} }
	daemon := func() error {
		l := r.launcherFor(&orchestratorDaemon{env: mine(), warn: io.Discard})
		_, err := l.Resume(ctx, orchestrator.ResumeRequest{Slug: appSlug, Run: r.p.run,
			Node: runstore.PauseNode{Launcher: "100000000000000000002", ResumeAt: r.p.resume.UnixMilli()}})
		return err
	}
	person := func() error {
		return resumeRun(ctx, mine(), &resumeOptions{}, appSlug+"/"+r.p.run, io.Discard, io.Discard, nil)
	}
	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i, call := range []func() error{daemon, daemon, person} {
		wg.Add(1)
		go func() { defer wg.Done(); errs[i] = call() }()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil && !errors.Is(err, orchestrator.ErrPauseLeft) && !errors.Is(err, orchestrator.ErrPauseAlreadyResumed) && !errors.As(err, new(*launchGoing)) {
			t.Errorf("a caller that lost: %v", err)
		}
	}
	e, err := runstore.ReadResumeIndex(ctx, env.bucket.Bucket, appSlug, r.p.run)
	if err != nil || e == nil {
		t.Fatalf("the index entry: %+v, %v", e, err)
	}
	if n := len(r.run.Executions()); n != 2 {
		t.Errorf("%d executions, want the paused run's and one resume", n)
	}
	for _, run := range r.grants {
		if run != e.Resumer {
			t.Errorf("run %s was granted beside %s", run, e.Resumer)
		}
	}
}

// An ambiguous launch that really started is found once its claim is stale, and
// `launched` is no failure.
func TestAStartedResumeIsNotStartedAgain(t *testing.T) {
	t.Run("the start was lost", func(t *testing.T) {
		r := newPauseRetryRig(t)
		l := r.launcherFor(r.d)
		if out := r.tick(t, l); out.Resumed != 1 {
			t.Fatalf("the resume: %+v", out)
		}
		run := r.grants[0]
		if err := r.runStore(t, run).DeleteFile(context.Background(), "launch.json"); err != nil {
			t.Fatal(err)
		}
		r.claim(t, run, 2*claimTTL)
		for _, x := range r.run.Executions() {
			r.run.SetState(x, backend.StateRunning)
		}
		if out := r.tick(t, l); out.Resumed != 0 {
			t.Errorf("the tick: %+v, want nothing resumed", out)
		}
		if n := len(r.run.Executions()); n != 2 || len(r.grants) != 1 {
			t.Errorf("%d executions and %d grants, want the one resume", n, len(r.grants))
		}
	})
	t.Run("the service answers launched", func(t *testing.T) {
		r := newPauseRetryRig(t)
		r.route.answerLaunch(func(identitywire.LaunchRequest) (int, []byte) { return routeRefusal(identitywire.LaunchLaunched) })
		if out := r.tick(t, r.launcherFor(r.d)); out.Resumed != 0 || len(out.Refused) != 0 {
			t.Errorf("the tick: %+v, want nothing resumed and nothing said", out)
		}
		_, _, err := execute(t, "resume", r.p.run)
		if err == nil || !strings.Contains(err.Error(), task.ShortRun(r.grants[0])+" was already launched") {
			t.Fatalf("fugaro resume = %v, want it to name the launched run", err)
		}
		wantShortLine(t, err)
	})
}

func TestALiveClaimHoldsTheRetryQuietly(t *testing.T) {
	r := newPauseRetryRig(t)
	const run = "20261109-111500-beef"
	r.index(t, run)
	r.claim(t, run, time.Minute)
	if out := r.tick(t, r.launcherFor(r.d)); out.Resumed != 0 || len(out.Refused) != 0 {
		t.Errorf("the tick: %+v, want nothing resumed and nothing said", out)
	}
	_, _, err := execute(t, "resume", r.p.run)
	if err == nil || !strings.Contains(err.Error(), "already launched") {
		t.Fatalf("fugaro resume = %v, want the launch in flight named", err)
	}
	wantShortLine(t, err)
	if len(r.grants) != 0 || len(r.resumes()) != 0 {
		t.Errorf("grants %v, launches %v, want nothing asked", r.grants, r.resumes())
	}
}

// refusedForGood is a tick and a hand resume that must ask for nothing and say
// in one line how to end the pause.
func (r *pauseRetryRig) refusedForGood(t *testing.T) {
	t.Helper()
	r.refusedNaming(t, "`fugaro cancel "+r.p.run+"`", "newer fugaro")
}

// refusedNaming is a pause the daemon and `fugaro resume` both refuse to resume
// with want in the line and without not, and that the daemon says once.
func (r *pauseRetryRig) refusedNaming(t *testing.T, want, not string) {
	t.Helper()
	l := r.launcherFor(r.d)
	l.tries = &resumeTries{}
	out := r.tick(t, l)
	if out.Resumed != 0 || len(out.Refused) != 1 {
		t.Fatalf("the tick: %+v, want one refusal", out)
	}
	_, _, err := execute(t, "resume", r.p.run)
	for by, err := range map[string]error{"the daemon": out.Refused[0], "fugaro resume": err} {
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), not) {
			t.Errorf("%s says %v, want %q in it and %q not", by, err, want, not)
			continue
		}
		wantShortLine(t, err)
	}
	if out := r.tick(t, l); len(out.Refused) != 0 {
		t.Errorf("the next tick says it again: %v", out.Refused)
	}
	if len(r.grants) != 0 || len(r.resumes()) != 0 || len(r.run.Executions()) != 1 {
		t.Errorf("grants %v, launches %v, want nothing asked", r.grants, r.resumes())
	}
}

// An entry that names somebody else's run is no resume of it.
func TestAForgedIndexEntryStartsNothing(t *testing.T) {
	t.Run("another run", func(t *testing.T) {
		r := newPauseRetryRig(t)
		const victim = "20261109-101600-dead"
		s := r.runStore(t, victim)
		if err := s.CreateTask(context.Background(), &task.Spec{Version: 1, RunID: victim, Repo: "acme/app", Ref: "main", Workflow: "web", Title: "x", Task: "x"}); err != nil {
			t.Fatal(err)
		}
		r.index(t, victim)
		r.refusedForGood(t)
	})
	t.Run("the paused run itself", func(t *testing.T) {
		r := newPauseRetryRig(t)
		r.index(t, r.p.run)
		r.claim(t, r.p.run, 2*claimTTL)
		r.refusedForGood(t)
	})
}

// A stored task the resume would not have written is not launched.
func TestAForgedTaskIsNotLaunched(t *testing.T) {
	for name, forge := range map[string]func(*task.Spec){
		"its words":        func(s *task.Spec) { s.Task = "push something else" },
		"its repositories": func(s *task.Spec) { s.ContextRepos = []string{"acme/secret"} },
	} {
		t.Run(name, func(t *testing.T) {
			r := newPauseRetryRig(t)
			resumer := r.seedResumerTask(t, r.p)
			s := r.runStore(t, resumer)
			spec, err := s.ReadTask(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			forge(spec)
			if err := s.WriteTask(context.Background(), spec); err != nil {
				t.Fatal(err)
			}
			r.index(t, resumer)
			r.refusedForGood(t)
		})
	}
}

// A stored task with a field this release does not know is a newer release's own
// resume, so the upgrade comes first and the cancel is only to give up; one that is not JSON is nobody's.
func TestAStoredResumeThisReleaseCannotRead(t *testing.T) {
	const upgrade = "needs a newer fugaro: `brew upgrade dimipaun/tap/fugaro && fugaro update`; to give up, `fugaro cancel "
	newer := func(raw []byte) []byte { return append([]byte(`{"later_field":true,`), raw[1:]...) }
	for name, tc := range map[string]struct {
		edit      func(raw []byte) []byte
		want, not string
		paused    bool // the paused run's own task, not its resume's
	}{
		// Valid JSON that fails this release's own rules may pass a newer one's.
		"refused by this release's rules": {func(raw []byte) []byte { return bytes.Replace(raw, []byte(`"fugaro/`), []byte(`"fugaro/other-`), 1) },
			upgrade, "holds another task", false},
		"from a newer fugaro":                       {newer, upgrade, "holds another task", false},
		"the paused run's task from a newer fugaro": {newer, upgrade, "unknown field", true},
		"not JSON": {func([]byte) []byte { return []byte("{") }, "`fugaro cancel ", "newer fugaro", false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newPauseRetryRig(t)
			resumer := r.seedResumerTask(t, r.p)
			s := r.runStore(t, resumer)
			if tc.paused {
				s = r.runStore(t, r.p.run)
			}
			raw, err := s.ReadFile(context.Background(), "task.json")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.PutFile(context.Background(), "task.json", tc.edit(raw), "application/json"); err != nil {
				t.Fatal(err)
			}
			r.index(t, resumer)
			r.refusedNaming(t, tc.want, tc.not)
		})
	}
}

// A resume that is running is left alone, whatever its task holds.
func TestAStartedResumeFromANewerFugaroIsLeftAlone(t *testing.T) {
	r := newPauseRetryRig(t)
	resumer := r.seedResumerTask(t, r.p)
	s := r.runStore(t, resumer)
	raw, err := s.ReadFile(context.Background(), "task.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutFile(context.Background(), "task.json", append([]byte(`{"later_field":true,`), raw[1:]...), "application/json"); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteLaunch(context.Background(), &runstore.Launch{Version: 1, RunID: resumer, LaunchedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	r.index(t, resumer)
	if out := r.tick(t, r.launcherFor(r.d)); out.Resumed != 0 || len(out.Refused) != 0 {
		t.Errorf("the tick: %+v, want nothing said", out)
	}
	if out, _, err := execute(t, "resume", r.p.run); err != nil || !strings.Contains(out, task.ShortRun(resumer)) {
		t.Errorf("fugaro resume: %v, want the run that is going named:\n%s", err, out)
	}
	if len(r.grants) != 0 || len(r.resumes()) != 0 {
		t.Errorf("grants %v, launches %v, want nothing asked", r.grants, r.resumes())
	}
}

func TestAnUnreadableIndexEntryAsksForNothing(t *testing.T) {
	r := newPauseRetryRig(t)
	key, err := runstore.ResumeIndexPath(appSlug, r.p.run)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.pausesBucket(t).WriteAll(context.Background(), key, []byte(`{"not":"an entry"}`), nil); err != nil {
		t.Fatal(err)
	}
	r.refusedForGood(t)
}

// A pause doctor names is brought back by the command doctor names.
func TestResumeByHandRetriesItsOwnRun(t *testing.T) {
	r := newResumeRig(t)
	const paused = "20261206-000100-abd1"
	pausedRunDue(t, r.f, paused, time.Now().UTC().Add(-pauseOverdue-time.Minute))
	r.refuse = errors.New("the credentials service did not answer")
	if _, _, err := execute(t, "resume", paused); err == nil {
		t.Fatal("the spoiled resume succeeded")
	}
	first := r.req.Run
	c, ok := doctorCheckByID(doctorJSON(t).Checks, pauseOverdueCheckID)
	if !ok || !strings.Contains(c.Fix, "fugaro resume "+task.ShortRun(paused)) {
		t.Fatalf("doctor says %+v, want the pause named with fugaro resume", c)
	}
	r.refuse = nil
	out, _, err := execute(t, "resume", task.ShortRun(paused))
	if err != nil || !strings.Contains(out, "as "+task.ShortRun(first)) || r.req.Run != first {
		t.Fatalf("the retry: %q, %v, granted as %s, want run %s", out, err, r.req.Run, first)
	}
	if c, ok := doctorCheckByID(doctorJSON(t).Checks, pauseOverdueCheckID); ok {
		t.Errorf("doctor still names the pause: %+v", c)
	}
	if out, _, err := execute(t, "resume", paused); err != nil || !strings.Contains(out, "already resumed as "+task.ShortRun(first)) {
		t.Errorf("a resume of the resumed pause: %q, %v", out, err)
	}
	if n := len(r.f.run.Executions()); n != 1 {
		t.Errorf("%d executions, want one", n)
	}
}

// A run an older release left on the pause with no index entry is taken over,
// and where another run holds the pause the way out is named.
func TestAPauseOf0490IsResumedOrNamesCancel(t *testing.T) {
	t.Run("a task that never started", func(t *testing.T) {
		r := newPauseRetryRig(t)
		run := r.seedResumerTask(t, r.p)
		if out := r.tick(t, r.launcherFor(r.d)); out.Resumed != 1 || len(r.grants) != 1 || r.grants[0] != run {
			t.Errorf("the tick: %+v, granted as %v, want run %s", out, r.grants, run)
		}
	})
	t.Run("a resume that started", func(t *testing.T) {
		r := newPauseRetryRig(t)
		run := r.seedResumerTask(t, r.p)
		if err := r.runStore(t, run).WriteLaunch(context.Background(), &runstore.Launch{Version: 1, RunID: run, LaunchedAt: r.p.resume}); err != nil {
			t.Fatal(err)
		}
		if out := r.tick(t, r.launcherFor(r.d)); out.Resumed != 0 || len(out.Refused) != 0 || len(r.grants) != 0 {
			t.Errorf("the tick: %+v, grants %v, want it left alone", out, r.grants)
		}
	})
	t.Run("held by a run with no task", func(t *testing.T) {
		r := newPauseRetryRig(t)
		r.grant = func() error { return orchestrator.ErrPauseAlreadyResumed }
		out := r.tick(t, r.launcherFor(r.d))
		if len(out.Refused) != 1 || !strings.Contains(out.Refused[0].Error(), "fugaro cancel "+r.p.run) {
			t.Fatalf("the tick: %+v, want fugaro cancel named", out)
		}
		wantShortLine(t, out.Refused[0])
	})
	// Only a service up to 0.49.0 refuses the run that holds the pause.
	t.Run("held by this very run, on an older service", func(t *testing.T) {
		r := newPauseRetryRig(t)
		r.grant = func() error {
			r.db.Set(creds.PathPause(appSlug, r.p.run)+"/resumed_by", r.grants[0])
			return orchestrator.ErrPauseAlreadyResumed
		}
		out := r.tick(t, r.launcherFor(r.d))
		if len(out.Refused) != 1 || !strings.Contains(out.Refused[0].Error(), "`fugaro update`") || strings.Contains(out.Refused[0].Error(), "fugaro cancel") {
			t.Fatalf("the tick: %+v, want fugaro update named", out)
		}
		wantShortLine(t, out.Refused[0])
	})
}

// The task of a run that could not be read may be the resumer's, so no run is
// indexed for good beside it.
func TestAnUnreadTaskIndexesNoResumer(t *testing.T) {
	r := newPauseRetryRig(t)
	other := r.seedResumerTask(t, r.p)
	gen := genObjectsOf(t, r.cloudFixture)
	gen.failing = map[string]bool{runstore.Open(nil, appSlug, other).Prefix() + "task.json": true}
	installGenBucket(t, r.cloudFixture, gen)
	d, _ := r.daemon(t, "")
	_, err := pauseResumer(context.Background(), d.env, appSlug, r.p.run, r.p.resume, time.Now())
	if err == nil || !strings.Contains(err.Error(), "the bucket did not answer") {
		t.Errorf("the resumer beside an unread task: %v, want the failed read", err)
	}
	if e, err := runstore.ReadResumeIndex(context.Background(), d.env.bucket.Bucket, appSlug, r.p.run); err != nil || e != nil {
		t.Errorf("the index names %+v (%v), want nothing", e, err)
	}
}

func TestALaunchGoingElsewhereIsOneShortLine(t *testing.T) {
	shortWait(t)
	r := newPauseRetryRig(t)
	run := wallRunID(t, 0, "c1c1")
	r.claim(t, run, time.Minute)
	for _, spec := range []*task.Spec{{RunID: run}, {RunID: run, Resumes: r.p.run}} {
		_, err := waitForLaunch(context.Background(), r.d.env, r.runStore(t, run), spec, appSlug+"/"+run, runstore.Claim{Holder: "h", At: time.Now()})
		if !errors.As(err, new(*launchGoing)) || !strings.Contains(err.Error(), "`"+retryLine(spec, appSlug+"/"+run)+"`") {
			t.Fatalf("waiting for another's launch: %v, want the line that tries again", err)
		}
		wantShortLine(t, err)
	}
}

// A resume that never works is said once and asked for at most every ten minutes.
func TestAResumeThatNeverWorksIsQuiet(t *testing.T) {
	r := newPauseRetryRig(t)
	r.grant = func() error { return errors.New("the grant was refused") }
	l := r.launcherFor(r.d)
	now := time.Now()
	l.now, l.tries = func() time.Time { return now }, &resumeTries{}
	said := 0
	for range 120 { // an hour of ticks
		said += len(r.tick(t, l).Refused)
		now = now.Add(30 * time.Second)
	}
	if said != 1 {
		t.Errorf("the failure was said %d times in an hour, want once", said)
	}
	if n := len(r.grants); n < 6 || n > 10 {
		t.Errorf("%d attempts in an hour, want 6 to 10", n)
	}
	r.grant = func() error { return errors.New("another cause") }
	now = now.Add(resumeRetryMax)
	if out := r.tick(t, l); len(out.Refused) != 1 {
		t.Errorf("a new cause: %+v, want it said", out)
	}
	r.grant = nil
	now = now.Add(resumeRetryMax)
	if out := r.tick(t, l); out.Resumed != 1 {
		t.Errorf("once it works: %+v, want the pause resumed", out)
	}
}
