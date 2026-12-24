package cli

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/identitywire"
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
		remote(&rtdb.Error{Op: "GET", Status: 503}): orchestrator.DepDatabase,
		userErr("the item names no repository"):     "",
	} {
		if got := orchestrator.ErrKind(tagLaunchError(err)).Dependency; got != want {
			t.Errorf("%v: %q, want %q", err, got, want)
		}
	}
}

// The launch probe is the first call a routed launch makes of the service.
func TestLauncherTagsDependencyOfTheProbe(t *testing.T) {
	f := newLauncherFixture(t)
	l := f.launcher(t)
	prev := launchRouteCall
	t.Cleanup(func() { launchRouteCall = prev })
	spec := orchestrator.Spec{ItemID: "wi-1", Title: "Start the run", Repo: "acme/app", Recipe: "standard", Brief: "Start the run."}
	for i, c := range []struct {
		status int
		body   string
		err    error
		want   orchestrator.FailureKind
	}{
		{err: errors.New("the credentials service did not answer"), want: orchestrator.FailureInfrastructure},
		{status: 503, body: `{"error":"state_unavailable"}`, want: orchestrator.FailureInfrastructure},
		{status: 502, body: `<html>`, want: orchestrator.FailureInfrastructure},
		{status: 200, body: `{"admitted":false}`, want: orchestrator.FailureWork},
	} {
		launchRouteCall = func(context.Context, *launchIssuer, identitywire.LaunchRequest, time.Duration) (int, []byte, error) {
			return c.status, []byte(c.body), c.err
		}
		_, err := l.Launch(context.Background(), spec, fmt.Sprintf("20261109-10150%d-abcd", i))
		if got := orchestrator.ErrKind(err); got.Dependency != orchestrator.DepCredentialsService || got.Kind != c.want {
			t.Errorf("probe %d %q %v: %+v (%v), want %s", c.status, c.body, c.err, got, err, c.want)
		}
	}
}

func TestLauncherTagsDependencyOfTheTicketAsk(t *testing.T) {
	prev := ticketSleep
	t.Cleanup(func() { ticketSleep = prev })
	ticketSleep = func(context.Context, time.Duration) error { return nil }
	gone := httptest.NewServer(nil)
	gone.Close()
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":"state_unavailable"}`))
	}))
	t.Cleanup(refusing.Close)
	identity := func(context.Context, string) (personMint, error) { return personMint{Token: "t"}, nil }
	for _, url := range []string{gone.URL, refusing.URL} {
		i := &launchIssuer{service: url, now: time.Now(), identity: identity}
		_, err := i.askRetry(context.Background(), identitywire.TicketRequest{})
		got := orchestrator.ErrKind(tagLaunchError(err))
		if got.Dependency != orchestrator.DepCredentialsService || got.Kind != orchestrator.FailureInfrastructure {
			t.Errorf("%s: %+v (%v)", url, got, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	i := &launchIssuer{service: gone.URL, now: time.Now(), identity: identity}
	_, err := i.askRetry(ctx, identitywire.TicketRequest{})
	if got := orchestrator.ErrKind(tagLaunchError(err)); got.Kind != orchestrator.FailureWork {
		t.Errorf("a cancelled ask: %+v (%v)", got, err)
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
