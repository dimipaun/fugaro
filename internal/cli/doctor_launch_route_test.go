package cli

//fugaro:labels doctor

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

func launchRouteConfig() *localcfg.Config {
	return &localcfg.Config{CredentialsService: &localcfg.CredentialsService{URL: "https://fugaro-credentials-abc-uc.a.run.app"}}
}

func askLaunchRoute(t *testing.T, status int, body []byte, callErr error) (doctorCheck, []identitywire.LaunchRequest) {
	t.Helper()
	var seen []identitywire.LaunchRequest
	prev := launchRouteCall
	launchRouteCall = func(_ context.Context, _ *launchIssuer, req identitywire.LaunchRequest, _ time.Duration) (int, []byte, error) {
		seen = append(seen, req)
		return status, body, callErr
	}
	t.Cleanup(func() { launchRouteCall = prev })
	out := doctorLaunchRouteProbe(context.Background(), launchRouteConfig())
	if len(out) != 1 {
		t.Fatalf("checks = %d, want 1", len(out))
	}
	if len(seen) != 1 || !seen[0].Probe || !reflect.DeepEqual(seen[0], identitywire.LaunchRequest{Probe: true}) {
		t.Fatalf("the check must send one bare probe, sent %+v", seen)
	}
	return out[0], seen
}

func wireErr(typ string) []byte {
	return jsonBody(map[string]string{"error": typ, "message": identitywire.LaunchRefusalMessage("x")})
}

func TestDoctorLaunchProbeAdmitted(t *testing.T) {
	c, _ := askLaunchRoute(t, http.StatusOK, jsonBody(identitywire.LaunchResponse{Admitted: true}), nil)
	if !c.OK || c.Severity != "info" || c.ID != "launch-route" {
		t.Fatalf("admitted = %+v", c)
	}
}

func TestDoctorLaunchProbeNotServedIsInfoNotAFailure(t *testing.T) {
	for name, status := range map[string]int{"404": http.StatusNotFound, "405": http.StatusMethodNotAllowed, "503": http.StatusServiceUnavailable} {
		body := []byte("{}")
		if status == http.StatusServiceUnavailable {
			body = wireErr(identitywire.RefusalNotServed)
		}
		c, _ := askLaunchRoute(t, status, body, nil)
		if c.OK || c.Severity != "info" || !strings.Contains(c.Fix, "update") || checksFail([]doctorCheck{c}, true) {
			t.Errorf("%s: not served = %+v", name, c)
		}
	}
}

func TestDoctorLaunchProbeRefusalWarns(t *testing.T) {
	c, _ := askLaunchRoute(t, credsvc.StatusRequestRefused, wireErr(identitywire.LaunchNotAdmitted), nil)
	reason, _ := identitywire.LaunchReason(identitywire.LaunchNotAdmitted)
	if c.Severity != "warning" || !strings.Contains(c.Problem, reason) || c.Fix == "" {
		t.Fatalf("refusal = %+v", c)
	}
}

func TestDoctorLaunchProbeUnreachableAndUnusableWarn(t *testing.T) {
	c, _ := askLaunchRoute(t, 0, nil, errors.New("the credentials service did not answer"))
	if c.Severity != "warning" || !strings.Contains(c.Problem, "did not answer") {
		t.Fatalf("unreachable = %+v", c)
	}
	c, _ = askLaunchRoute(t, http.StatusOK, []byte("not json"), nil)
	if c.Severity != "warning" || !strings.Contains(c.Problem, "unusable") {
		t.Fatalf("unusable = %+v", c)
	}
	c, _ = askLaunchRoute(t, http.StatusOK, jsonBody(identitywire.LaunchResponse{}), nil)
	if c.Severity != "warning" {
		t.Fatalf("200 without admitted = %+v", c)
	}
}

func TestDoctorLaunchProbeNoServiceAsksNothing(t *testing.T) {
	prev := launchRouteCall
	launchRouteCall = func(context.Context, *launchIssuer, identitywire.LaunchRequest, time.Duration) (int, []byte, error) {
		t.Error("asked a service that is not configured")
		return 0, nil, nil
	}
	t.Cleanup(func() { launchRouteCall = prev })
	if out := doctorLaunchRouteProbe(context.Background(), &localcfg.Config{}); len(out) != 0 {
		t.Fatalf("checks = %+v", out)
	}
}

func TestDoctorLaunchProbeLinesAreShort(t *testing.T) {
	cases := []struct {
		status int
		body   []byte
		err    error
	}{
		{http.StatusOK, jsonBody(identitywire.LaunchResponse{Admitted: true}), nil},
		{http.StatusNotFound, nil, nil},
		{credsvc.StatusRequestRefused, wireErr(identitywire.LaunchRejected), nil},
		{credsvc.StatusRequestRefused, wireErr(identitywire.LaunchNotAdmitted), nil},
		{http.StatusOK, []byte("x"), nil},
		{0, nil, errors.New("the credentials service did not answer")},
	}
	for _, tc := range cases {
		c, _ := askLaunchRoute(t, tc.status, tc.body, tc.err)
		if n := len(c.Problem); n > 140 {
			t.Errorf("problem is %d characters: %q", n, c.Problem)
		}
		if n := len(c.Fix); n > 140 {
			t.Errorf("fix is %d characters: %q", n, c.Fix)
		}
	}
}
