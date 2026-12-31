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
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/task"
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

func TestDoctorProbeHeldIsNotAWarning(t *testing.T) {
	c, _ := askLaunchRoute(t, http.StatusServiceUnavailable, wireErr(identitywire.LaunchHeld), nil)
	if c.ID != "launch-route" || c.OK || c.Severity != "info" || c.Problem != "new runs are on hold" || c.blocksRuns == "" ||
		strings.Contains(c.Fix, "update") || checksFail([]doctorCheck{c}, true) {
		t.Errorf("held = %+v", c)
	}
}

func TestDoctorHold(t *testing.T) {
	_, db := doctorPolicyRig(t, doctorPolicy(nil), "repos:\n  acme/app: { provider: github, base_branch: main, workflows: [web] }\n")
	holds := func() (out []doctorCheck) {
		t.Helper()
		for _, c := range doctorJSON(t).Checks {
			if c.ID == "hold" {
				out = append(out, c)
			}
		}
		return out
	}
	if got := holds(); len(got) != 0 {
		t.Fatalf("no hold, and doctor says %+v", got)
	}
	setHold(db, budget.PathHoldGlobal, time.Time{})
	setHold(db, budget.PathHoldRepo(appSlug), time.Time{})
	setHold(db, budget.PathHoldRepo("gh-acme-unlisted"), time.Time{})
	got := holds()
	if len(got) != 3 {
		t.Fatalf("holds = %+v, want three", got)
	}
	for i, want := range []struct{ problem, fix string }{
		{holdSays, "run `fugaro project hold --lift`"},
		{`new runs of acme/app are on hold: "Upgrading" (dana, `, "run `fugaro project hold --lift --repo acme/app`"},
		{`new runs of gh-acme-unlisted are on hold: `, "run `fugaro project hold --lift --repo` in a checkout of gh-acme-unlisted"},
	} {
		if c := got[i]; c.OK || c.Severity != "info" || !strings.HasPrefix(c.Problem, want.problem) || c.Fix != want.fix || len(c.Problem) > 140 {
			t.Errorf("hold %d = %+v, want %+v", i, c, want)
		}
	}
	if checksFail(got, true) {
		t.Error("a hold fails doctor")
	}
	// The first sentence of a reason is not the hold.
	db.Set(budget.PathHoldGlobal, map[string]any{"on": true, "by": "dana@example.com", "at": time.Now().UnixMilli(),
		"reason": "Upgrading to 0.53.0. Back soon", "until": time.Now().Add(time.Hour).UnixMilli()})
	// A long one is whole too.
	db.Set(budget.PathHoldRepo(appSlug), map[string]any{"on": true, "by": "dana@example.com", "at": time.Now().Add(-48 * time.Hour).UnixMilli(),
		"reason": strings.Repeat("why ", 20), "until": time.Now().Add(48 * time.Hour).UnixMilli()})
	got = holds()
	for _, args := range [][]string{nil, {"--all"}} {
		out, _, _ := execute(t, append([]string{"doctor", "--dir", t.TempDir()}, args...)...)
		for _, c := range got {
			if n := strings.Count(out, "! hold  "+c.Problem); n != 1 {
				t.Errorf("doctor %v has %q on %d lines, want one:\n%s", args, c.Problem, n, out)
			}
			if !strings.Contains(out, "  fix: "+c.Fix+"\n") {
				t.Errorf("doctor %v does not print %q:\n%s", args, c.Fix, out)
			}
		}
	}
	says(t, got[0].Problem, `"Upgrading to 0.53.0. Back soon" (dana, `, ", until ")
}

// The longest slug a repository can have still leaves every lift line short.
func TestHoldLiftOfAnUnlistedRepositoryIsShort(t *testing.T) {
	slug, err := task.Slug("github", "acme/"+strings.Repeat("a", 90))
	if err != nil {
		t.Fatal(err)
	}
	db := gcpfake.NewRTDB(t)
	setHold(db, budget.PathHoldRepo(slug), time.Time{})
	lc := &localcfg.Config{Budget: &localcfg.Budget{RTDBURL: db.URL}, Endpoints: localcfg.Endpoints{NoAuth: true}}
	checks := doctorHoldChecks(t.Context(), lc)
	if len(checks) != 1 {
		t.Fatalf("checks = %+v, want one", checks)
	}
	var out strings.Builder
	e := &initEngine{r: &initRun{w: &out}, lc: lc, inFlightPauses: pauseCounts{heldScope: "repo", heldSlug: slug}}
	e.sayServiceHeld("runs are in flight", true)
	for _, said := range []string{checks[0].Fix, out.String()} {
		if !strings.Contains(said, "in a checkout of "+slug) {
			t.Errorf("no word of which repository: %q", said)
		}
		for _, l := range strings.Split(said, "\n") {
			if utf8.RuneCountInString(l) > 140 {
				t.Errorf("a line is %d characters: %q", utf8.RuneCountInString(l), l)
			}
		}
	}
}
