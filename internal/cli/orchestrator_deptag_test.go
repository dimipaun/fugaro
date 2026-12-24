package cli

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/runstore"
)

func TestLauncherTagsDependency(t *testing.T) {
	f := newLauncherFixture(t)
	f.run.FailRunWith = http.StatusServiceUnavailable
	spec := orchestrator.Spec{ItemID: "wi-1", Title: "Start the run", Repo: "acme/app", Recipe: "standard", Brief: "Start the run."}
	_, err := f.launcher(t).Launch(context.Background(), spec, "20261109-101500-abcd")
	if got := orchestrator.ErrKind(err); got.Dependency != orchestrator.DepCloudRun || got.Kind != orchestrator.FailureInfrastructure {
		t.Errorf("a job start that answered 503: %+v (%v)", got, err)
	}
}

func TestLauncherTagsDependencyByType(t *testing.T) {
	for err, want := range map[error]orchestrator.Dependency{
		remote(&rtdb.Error{Op: "GET", Status: 503}):                orchestrator.DepDatabase,
		&ticketUnanswered{err: errors.New("no ticket was issued")}: orchestrator.DepCredentialsService,
		userErr("the item names no repository"):                    "",
	} {
		if got := orchestrator.ErrKind(tagLaunchError(err)).Dependency; got != want {
			t.Errorf("%v: %q, want %q", err, got, want)
		}
	}
}

// failingLabelHost is a label host over a service that answers every call with
// status and body.
func failingLabelHost(t *testing.T, status int, body string) serviceLabelHost {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return serviceLabelHost{&creds.ServiceLabeler{
		URL: srv.URL, Repository: "acme/app", AppID: "1",
		IDToken: func(context.Context) (string, error) { return "t", nil },
	}, orchestrator.DepGitHub}
}

func TestReadersTagTheirDependency(t *testing.T) {
	ctx := context.Background()
	for body, want := range map[string]orchestrator.Failure{
		`{"error":"state_unavailable","class":"upstream","upstream_status":502}`: {Dependency: orchestrator.DepGitHub, Kind: orchestrator.FailureInfrastructure},
		`{"error":"state_unavailable"}`:                                          {Dependency: orchestrator.DepCredentialsService, Kind: orchestrator.FailureInfrastructure},
	} {
		h := failingLabelHost(t, http.StatusServiceUnavailable, body)
		reader := &orchestratorMergeReader{hosts: &orchestratorLabelHosts{opened: map[string]gitprov.Labeler{"acme/app": h}}}
		_, _, listErr := reader.ListOpen(ctx, "acme/app")
		_, stateErr := reader.State(ctx, "acme/app", 7)
		for _, err := range []error{listErr, stateErr, h.AddLabels(ctx, 7, "20261109-101500-abcd", []string{"fugaro:running"})} {
			if got := orchestrator.ErrKind(err); got != want {
				t.Errorf("%s: %+v (%v), want %+v", body, got, err, want)
			}
		}
		issues := &orchestratorIssueReads{opened: map[string]*creds.ServiceIssues{"acme/app": {
			URL: h.l.(*creds.ServiceLabeler).URL, Repository: "acme/app", AppID: "1", IDToken: h.l.(*creds.ServiceLabeler).IDToken,
		}}}
		_, err := issues.issue(ctx, "acme/app", 7)
		if got := orchestrator.ErrKind(err); got != want {
			t.Errorf("an issue read, %s: %+v (%v), want %+v", body, got, err, want)
		}
	}
}

func TestReadersTagTheirDependencyRunLister(t *testing.T) {
	f := newLauncherFixture(t)
	l := &orchestratorRunLister{env: f.launcher(t).env}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	name := "projects/" + l.env.lc.GCPProject + "/locations/" + l.env.lc.Region + "/jobs/fugaro-app/executions/fugaro-app-x1"
	_, err := l.executionOver(ctx, appSlug, "20261109-101500-abcd", &runstore.Launch{Execution: name})
	if got := orchestrator.ErrKind(err); got.Dependency != orchestrator.DepCloudRun || got.Kind != orchestrator.FailureInfrastructure {
		t.Errorf("an execution read past its deadline: %+v (%v)", got, err)
	}
}
