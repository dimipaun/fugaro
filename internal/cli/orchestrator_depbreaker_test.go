package cli

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// A daemon with no identity token reached nothing, so no service is out.
func TestBreakerIgnoresAFailedMint(t *testing.T) {
	ctx := context.Background()
	noToken := func(context.Context) (string, error) { return "", context.DeadlineExceeded }
	labels := serviceLabelHost{&creds.ServiceLabeler{URL: "https://svc.example", Repository: "acme/app", AppID: "1", IDToken: noToken}, orchestrator.DepGitHub}
	_, _, labelErr := labels.PRLabels(ctx, 7)
	b := &orchestrator.Breakers{}
	issues := serviceIssueAdapter{breakers: b, issues: &creds.ServiceIssues{URL: "https://svc.example", Repository: "acme/app", AppID: "1", IDToken: noToken}}
	_, issueErr := issues.ListOpen(ctx)

	prev := ticketSleep
	t.Cleanup(func() { ticketSleep = prev })
	ticketSleep = func(context.Context, time.Duration) error { return nil }
	i := &launchIssuer{service: "https://svc.example", now: time.Now(), identity: func(context.Context, string) (personMint, error) {
		return personMint{}, errors.New("no metadata server")
	}}
	_, ticketErr := i.askRetry(ctx, identitywire.TicketRequest{})

	for _, err := range []error{labelErr, issueErr, tagLaunchError(ticketErr)} {
		if got := orchestrator.ErrKind(err); err == nil || got.Dependency != "" {
			t.Errorf("a failed mint: %+v (%v)", got, err)
		}
	}
	if got := b.Snapshot(); len(got) != 0 {
		t.Errorf("breakers %v", got)
	}
}

func TestBreakerFedByTheRunListerExecutionRead(t *testing.T) {
	f := newLauncherFixture(t)
	l := &orchestratorRunLister{env: f.launcher(t).env, breakers: &orchestrator.Breakers{}}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	name := "projects/" + l.env.lc.GCPProject + "/locations/" + l.env.lc.Region + "/jobs/fugaro-app/executions/fugaro-app-x1"
	_, _ = l.executionOver(ctx, appSlug, "20261109-101500-abcd", &runstore.Launch{Execution: name})
	if got := l.breakers.Snapshot()["cloud-run"]; got.State != "open" {
		t.Errorf("breakers %v", l.breakers.Snapshot())
	}
}
