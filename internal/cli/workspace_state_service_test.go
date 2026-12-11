package cli

//fugaro:labels workspace

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// serviceSave is a save of a Bitbucket designation whose host is the service's
// (stateServiceBitbucketHost), with the node publishing node.
func serviceSave(t *testing.T, svc *starterService, designated stateDesignation, node *projectpolicy.ReportsCommit) *wu15Save {
	t.Helper()
	s := wu15New(t, "")
	s.des.d = designated
	host := stateServiceHostFor(nil, "saving a state snapshot", func(context.Context) (*projectpolicy.Policy, error) {
		return &projectpolicy.Policy{ReportsCommit: node}, nil
	})
	if _, none := host.(stateNoServiceHost); !none {
		t.Fatal("a project with no service got a host")
	}
	url := svc.srv.URL
	s.w.hosts = stateHostsThrough(stateServiceBitbucketHost{
		url: url, published: func(context.Context) (*projectpolicy.Policy, error) {
			return &projectpolicy.Policy{ReportsCommit: node}, nil
		},
		identity: func(context.Context) (string, error) { return identityTokenFixture, nil },
	})
	return s
}

var serviceDesignation = stateDesignation{Repo: "acme/state", Dir: "docs/state", Provider: gitprov.KindBitbucket, Source: "the project layer"}

func TestStateSaveBitbucketThroughService(t *testing.T) {
	svc := newStarterService(t)
	asked := stubStarterSecrets(t, nil)
	s := serviceSave(t, svc, serviceDesignation, &projectpolicy.ReportsCommit{Repo: "acme/state", Dir: "docs/state"})

	got, err := s.w.Save(context.Background(), wu15Member())
	if err != nil {
		t.Fatalf("a save through the service failed: %v", err)
	}
	if got.PullRequest == "" || len(svc.acts) != 1 {
		t.Fatalf("pull request %q after %d acts, want one act", got.PullRequest, len(svc.acts))
	}
	a := svc.acts[0]
	if a.Act != creds.PersonActState || a.Repository != "acme/state" || a.Stamp == "" || strings.Contains(a.Stamp, "fugaro/") || a.File == "" {
		t.Errorf("act = %+v, want a state save of acme/state", a)
	}
	if len(*asked) != 0 {
		t.Errorf("the save read the secrets %v", *asked)
	}
}

func TestStateSaveLocalDesignationRefused(t *testing.T) {
	svc := newStarterService(t)
	other := serviceDesignation
	other.Dir = "docs/elsewhere"
	s := serviceSave(t, svc, other, &projectpolicy.ReportsCommit{Repo: "acme/state", Dir: "docs/state"})

	_, err := s.w.Save(context.Background(), wu15Member())
	if err == nil {
		t.Fatal("a save to a folder the node does not publish succeeded")
	}
	if !strings.Contains(err.Error(), "project policy publish") || strings.Contains(err.Error(), "secrets set") {
		t.Errorf("the refusal does not name `project policy publish`: %v", err)
	}
	if len(svc.acts) != 0 {
		t.Errorf("a refused save asked the service to push: %+v", svc.acts)
	}
}

func TestStateSaveAgentRefused(t *testing.T) {
	svc := newStarterService(t)
	s := serviceSave(t, svc, serviceDesignation, &projectpolicy.ReportsCommit{Repo: "acme/state", Dir: "docs/state"})
	s.env[agentMarkers[0]] = "1"

	if _, err := s.w.Save(context.Background(), wu15Member()); err == nil {
		t.Fatal("an agent's session saved state")
	}
	if len(svc.paths) != 0 {
		t.Errorf("a refused session reached the service: %v", svc.paths)
	}
}

// The act's own 503 refusals say their cause, not that the service is down.
func TestStateSaveActRefusalKeepsItsCause(t *testing.T) {
	svc := newStarterService(t)
	svc.refuse = "the branch was pushed and bitbucket.org refused the pull request: open it on Bitbucket"
	s := serviceSave(t, svc, serviceDesignation, &projectpolicy.ReportsCommit{Repo: "acme/state", Dir: "docs/state"})

	_, err := s.w.Save(context.Background(), wu15Member())
	if err == nil || !strings.Contains(err.Error(), "open it on Bitbucket") || strings.Contains(err.Error(), "doctor") {
		t.Errorf("the refusal = %v, want the service's own message", err)
	}
}
