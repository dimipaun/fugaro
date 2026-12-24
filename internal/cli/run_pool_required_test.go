package cli

//fugaro:labels run

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/routing"
)

func TestChainRequiresPool(t *testing.T) {
	pool := routing.Source{Kind: routing.KindLauncherPool}
	key := routing.Source{Kind: routing.KindAnthropic, Admit: []string{"acme/app"}}
	mixed := routing.Table{{Match: "claude-*", Chain: []routing.Source{pool, key}}}
	two := routing.Table{{Match: "claude-a", Chain: []routing.Source{pool, key}}, {Match: "claude-b", Chain: []routing.Source{pool}}}
	for name, tc := range map[string]struct {
		table  routing.Table
		models []string
		repo   string
		want   bool
	}{
		"pool only":        {routing.Table{{Match: "claude-*", Chain: []routing.Source{pool}}}, []string{"claude-a"}, "acme/app", true},
		"fallback":         {mixed, []string{"claude-a"}, "acme/app", false},
		"admit is ignored": {mixed, []string{"claude-a"}, "acme/other", false},
		"one of two":       {two, []string{"claude-a", "claude-b"}, "acme/app", true},
		"no models":        {two, nil, "acme/app", false},
	} {
		if got := chainRequiresPool(tc.table, tc.models, tc.repo); got != tc.want {
			t.Errorf("%s: chainRequiresPool = %v, want %v", name, got, tc.want)
		}
	}
}

const poolOnlyTable = "model_routing:\n  - {match: \"claude-*\", chain: [{kind: launcher-pool}]}\ncrafts:\n  coder: {model: claude-sonnet-5-5}\n"

func poolOnlyRig(t *testing.T) *slipLaunchRig {
	t.Helper()
	return newSlipLaunchRigOver(t, func(t *testing.T, f *launchBudgetFixture) {
		f.appendConfig(t, poolOnlyTable)
		projectJobCheckoutYAML(t, cascadeLaunchYAML)
	})
}

// refused launches with the grant answered by answer and holds the launch to
// failing with want, starting nothing and releasing its claim.
func (r *slipLaunchRig) refused(t *testing.T, want string, answer func(credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error)) {
	t.Helper()
	prev := slipGrant
	slipGrant = func(_ context.Context, _ string, req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		r.req, r.calls = req, r.calls+1
		return answer(req)
	}
	t.Cleanup(func() { slipGrant = prev })
	_, err := launchRun(context.Background(), r.env, appSlug, r.spec, time.Now())
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("the launch answered %v, want a refusal saying %q", err, want)
	}
	if r.rec.env != nil {
		t.Errorf("a refused launch started an execution with %v", r.rec.env)
	}
	// A claim left behind would answer the retry "already-launched".
	res, err := launchRun(context.Background(), r.env, appSlug, r.spec, time.Now())
	if err == nil {
		t.Errorf("the retry answered %+v, want the refusal again: the claim is released", res)
	}
}

func TestALaunchThatNeedsAPoolNeverStartsWithoutASlip(t *testing.T) {
	const line = "you have no pool: add your token with fugaro accounts add, or check fugaro accounts pool ls and designate one"
	granted := func(req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	}
	fails := func(err error) func(credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return func(credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
			return credsvc.SlipGrantResponse{}, err
		}
	}
	for name, tc := range map[string]struct {
		setup  func(*testing.T, *slipLaunchRig)
		answer func(credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error)
		want   string
	}{
		"no pool":      {answer: fails(&noPoolError{line}), want: line},
		"grant failed": {answer: fails(errors.New("the service could not be reached")), want: "got no slip: the service could not be reached"},
		"route absent": {answer: fails(fmt.Errorf("%w: 404", errSlipRouteAbsent)), want: "run fugaro update"},
		"unusable id":  {answer: fails(nil), want: "no usable slip id"},
		"names unreadable": {setup: func(t *testing.T, r *slipLaunchRig) {
			r.env.lc.Crafts.Review.Access = "someone-elses-key"
		}, answer: granted, want: "crafts.review.access"},
	} {
		t.Run(name, func(t *testing.T) {
			r := poolOnlyRig(t)
			if tc.setup != nil {
				tc.setup(t, r)
			}
			r.refused(t, tc.want, tc.answer)
		})
	}
}

// A launch that requires a pool and has nothing to ask a slip of is refused.
func TestANeededPoolWithNoSlipToAskForIsRefused(t *testing.T) {
	r := poolOnlyRig(t)
	served := []string{envCredentialsServiceURL + "=" + launchCredsURL}
	for want, tc := range map[string]struct {
		env            []string
		deployedReview bool
	}{
		"a review-only job gets none": {served, true},
		"has no credentials service":  {nil, false},
	} {
		_, err := launchSlipEnv(context.Background(), r.env, r.spec, appSlug, "a@p.iam.gserviceaccount.com", tc.env, tc.deployedReview)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("launchSlipEnv answered %v, want a refusal saying %q", err, want)
		}
	}
}

func TestANeededPoolIsSaidToTheService(t *testing.T) {
	r := poolOnlyRig(t)
	r.launch(t, func(req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	})
	if !r.req.PoolRequired {
		t.Errorf("the grant call asked %+v, want pool_required", r.req)
	}
}

func TestAResumeSendsNoPoolRequired(t *testing.T) {
	r := poolOnlyRig(t)
	r.spec.Resumes = "20261110-090000-abcd"
	prev := slipGrant
	t.Cleanup(func() { slipGrant = prev })
	slipGrant = func(_ context.Context, _ string, req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		r.req, r.calls = req, r.calls+1
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	}
	if _, err := runSlipEnv(context.Background(), r.env, r.spec, appSlug, "a@p.iam.gserviceaccount.com", launchCredsURL); err != nil {
		t.Fatal(err)
	}
	if r.calls != 1 || r.req.PoolRequired {
		t.Errorf("a resume made %d calls with %+v, want one with no pool_required", r.calls, r.req)
	}
}

func TestTheGrantCallReadsAPoolRefusal(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(credsvc.StatusRequestRefused)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	prev := slipIdentity
	slipIdentity = func(context.Context, string) (personMint, error) { return personMint{Token: fakeLauncherToken}, nil }
	t.Cleanup(func() { slipIdentity = prev })
	req := credsvc.SlipGrantRequest{Slug: appSlug, PoolRequired: true}

	body = `{"error":"no_pool","message":"you have no pool: add one"}`
	_, err := slipGrantOverService(context.Background(), srv.URL, req)
	var none *noPoolError
	if !errors.As(err, &none) || none.line != "you have no pool: add one" {
		t.Errorf("a no_pool answer read as %v, want the service's line", err)
	}
	// What a service of the release before answers to the new member.
	body = `{"error":"request_refused","message":"refused: the body is not one JSON object of this route's fields"}`
	if _, err := slipGrantOverService(context.Background(), srv.URL, req); !errors.Is(err, errSlipRouteAbsent) {
		t.Errorf("an older service's answer read as %v, want the version skew", err)
	}
}
