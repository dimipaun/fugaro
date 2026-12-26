package cli

//fugaro:labels orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"golang.org/x/oauth2"
)

type residentPauses struct{ paused []orchestrator.PausedRun }

func (p *residentPauses) Pauses(context.Context) ([]orchestrator.PausedRun, error) {
	return p.paused, nil
}

type residentResumer struct {
	asked  []orchestrator.ResumeRequest
	refuse error
}

func (r *residentResumer) Resume(_ context.Context, q orchestrator.ResumeRequest) (string, error) {
	r.asked = append(r.asked, q)
	if r.refuse != nil {
		return "", r.refuse
	}
	return "20261215-120500-beef", nil
}

func (r *residentResumer) Close(context.Context, orchestrator.ResumeRequest, string) error {
	return nil
}

// residentResumeTick serves one tick over a store at the given time, with the
// pause at resumeAt and the node the test names beside it.
func residentResumeTick(t *testing.T, store *fakeOrchestratorStore, resumeAt time.Time, l *residentResumer) (orchestratorPass, string) {
	t.Helper()
	raw, err := json.Marshal(runstore.PauseNode{
		Launcher: "launcher@example.invalid", Pool: "shared", ResumeAt: resumeAt.UnixMilli(),
		Chain: "20261215-090000-abcd", PausedSeconds: 600,
	})
	if err != nil {
		t.Fatal(err)
	}
	pauses := &residentPauses{paused: []orchestrator.PausedRun{{
		Slug: "acme/web", Run: "20261215-090000-abcd", Node: raw, Status: runstore.StatusPaused,
	}}}
	var log bytes.Buffer
	srv, err := newResidentOrchestrator(orchestratorConfig{
		id: "aurora", db: store, launch: &fakeResidentLauncher{}, log: runner.NewLogger(&log),
		resume: func(context.Context) (orchestrator.PauseReader, orchestrator.ResumeLauncher, func(), error) {
			return pauses, l, nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, orchestratorTickPath, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("the tick answered %d: %s", rec.Code, log.String())
	}
	var pass orchestratorPass
	if err := json.Unmarshal(rec.Body.Bytes(), &pass); err != nil {
		t.Fatal(err)
	}
	return pass, log.String()
}

func TestResidentTickResumesADuePause(t *testing.T) {
	at := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	l := &residentResumer{}
	pass, _ := residentResumeTick(t, &fakeOrchestratorStore{at: at}, at.Add(-time.Minute), l)
	if pass.Resumed != 1 || len(l.asked) != 1 {
		t.Errorf("resumed %d, asked %d, want one due pause resumed", pass.Resumed, len(l.asked))
	}
}

func TestResidentTickLeavesAPauseThatIsNotDue(t *testing.T) {
	at := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	l := &residentResumer{}
	pass, _ := residentResumeTick(t, &fakeOrchestratorStore{at: at}, at.Add(time.Hour), l)
	if pass.Resumed != 0 || len(l.asked) != 0 {
		t.Errorf("resumed %d, asked %d, want a pause not yet due left alone", pass.Resumed, len(l.asked))
	}
}

func TestResidentResumeStopsOnTheSwitch(t *testing.T) {
	at := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	l := &residentResumer{}
	on := &fakeOrchestratorStore{at: at, docs: map[string]string{budget.PathKillGlobal: `{"on":true,"by":"owner"}`}}
	if pass, _ := residentResumeTick(t, on, at.Add(-time.Minute), l); pass.Resumed != 0 || len(l.asked) != 0 {
		t.Errorf("the switch is on and the tick resumed %d (asked %d)", pass.Resumed, len(l.asked))
	}
	unreadable := &fakeOrchestratorStore{at: at, errs: map[string]error{budget.PathKillGlobal: errors.New("down")}}
	if pass, _ := residentResumeTick(t, unreadable, at.Add(-time.Minute), l); pass.Resumed != 0 || len(l.asked) != 0 {
		t.Errorf("the switch is unreadable and the tick resumed %d (asked %d)", pass.Resumed, len(l.asked))
	}
}

func TestResidentResumeStopsWhenTheClockIsUnreadable(t *testing.T) {
	l := &residentResumer{}
	pass, _ := residentResumeTick(t, &fakeOrchestratorStore{}, time.Now().Add(-time.Hour), l)
	if pass.Resumed != 0 || len(l.asked) != 0 {
		t.Errorf("the clock is unreadable and the tick resumed %d (asked %d)", pass.Resumed, len(l.asked))
	}
}

func TestResidentResumeRefusalIsOneWarning(t *testing.T) {
	at := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	l := &residentResumer{refuse: errors.New("the service refused")}
	pass, logged := residentResumeTick(t, &fakeOrchestratorStore{at: at}, at.Add(-time.Minute), l)
	if n := strings.Count(logged, "could not resume a pause"); n != 1 {
		t.Errorf("logged %d refusal warnings, want 1: %s", n, logged)
	}
	if pass.Resumed != 0 || !strings.Contains(logged, orchestratorPassLine) {
		t.Errorf("resumed %d; the pass must still end with its line: %s", pass.Resumed, logged)
	}
}

// residentResumeWired resumes one due pause through the production builder, as
// the service does: no configured user, no git, the identity from the metadata
// server.
func residentResumeWired(t *testing.T) orchestrator.ResumeOutcome {
	t.Helper()
	ctx := context.Background()
	f := newDaemonFixture(t)
	d, _ := f.daemon(t, "")
	f.seedPausedRun(t, "20261109-101500-abcd", 9, time.Now().Add(-time.Hour))
	meta := ticketMetadataServer(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	f.route.presentIdentity()
	open := func(ctx context.Context) (*cloudEnv, error) {
		lc, _, err := openBudget(ctx, cloudOptions{})
		if err != nil {
			return nil, err
		}
		lc.User = ""
		return openCloudFor(ctx, lc)
	}
	pauses, launcher, done, err := residentResumeSeams(d.db, open, io.Discard)(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	// The CI read before a resume is the orchestrator's too, never a person's.
	if id := launcher.(*orchestratorPauseLauncher).env.ciIdentity; id == nil {
		t.Error("the resume reads CI as a person")
	} else if tok, err := id(ctx, "https://creds.example.run.app"); err != nil || tok != residentTicketIdentity {
		t.Errorf("the resume's CI identity is not the metadata server's account: %v", err)
	}
	out, err := orchestrator.ResumePauses(ctx, pauses, launcher, orchestrator.Caps{}, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	meta.mu.Lock()
	reads := meta.reads
	meta.mu.Unlock()
	if reads == 0 {
		t.Error("the resume never read its identity from the metadata server")
	}
	if out.Resumed == 1 {
		// The fixture's own seeding launched the paused run first; the resume is the last.
		sent := f.route.launches()
		req := sent[len(sent)-1]
		if len(sent) != 2 || req.Run == "20261109-101500-abcd" || req.Resumes != "20261109-101500-abcd" || req.Attempt != "" {
			t.Errorf("the resume's request names resumes %q and attempt %q, want the paused run and no attempt: the orchestrator sends exactly one", req.Resumes, req.Attempt)
		}
		if who := f.route.presentedTo()[len(f.route.requests())-1]; who != residentTicketIdentity {
			t.Errorf("the resume was presented as %q, want the metadata server's account", who)
		}
	}
	return out
}

func TestResidentResumeWorksWithNoUserAndNoGit(t *testing.T) {
	if out := residentResumeWired(t); out.Resumed != 1 {
		t.Fatalf("resumed %d (refused: %v), want the due pause resumed with no configured user and no git", out.Resumed, out.Refused)
	}
}

func TestResidentConfigWiresTheResumeSeam(t *testing.T) {
	orchestratorTest = &orchestratorWiring{tokens: func(context.Context) (oauth2.TokenSource, error) {
		return oauth2.StaticTokenSource(&oauth2.Token{}), nil
	}}
	t.Cleanup(func() { orchestratorTest = nil })
	cfg, err := orchestratorServiceConfig(context.Background(), envFrom(orchestratorServeEnv), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.resume == nil {
		t.Fatal("the production configuration has no resume seam, so no pause is ever resumed")
	}
}
