package modelprice

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const (
	modelA  = "acme/alpha-1"
	modelB  = "acme/beta-1:free"
	pathA   = "/api/v1/models/acme/alpha-1/endpoints"
	pathB   = "/api/v1/models/acme/beta-1:free/endpoints"
	pathZDR = "/api/v1/endpoints/zdr"
)

// serve answers each path with its body, and 404 for any other.
func serve(t *testing.T, bodies map[string]string) (*httptest.Server, Route) {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := bodies[r.URL.EscapedPath()]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, body)
	}))
	t.Cleanup(s.Close)
	return s, Route{BaseURL: s.URL + "/api"}
}

// row is one endpoint; pricing is the inside of its pricing object.
func row(tag, pricing string) string {
	return fmt.Sprintf(`{"tag":%q,"pricing":{"discount":0,%s},"uptime":1}`, tag, pricing)
}

// flat prices every token kind the same, so an endpoint costs 11.064M tokens
// times the price.
func flat(price string) string {
	return fmt.Sprintf(`"prompt":%q,"completion":%q,"input_cache_read":%q`, price, price, price)
}

func endpoints(rows ...string) string {
	return `{"data":{"endpoints":[` + strings.Join(rows, ",") + `]}}`
}

func wantUSD(t *testing.T, got map[string]float64, model string, want float64) {
	t.Helper()
	if usd, ok := got[model]; !ok || math.Abs(usd-want) > want*1e-9 {
		t.Errorf("%s = %v, want %v", model, got, want)
	}
}

func estimate(t *testing.T, s *httptest.Server, r Route, models ...string) map[string]float64 {
	t.Helper()
	got, err := Estimate(t.Context(), s.Client(), r, models)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestEstimateWeighsCheapEndpoints(t *testing.T) {
	// Costs are 11.064 and 22.128: (1/c + 1/2c) / (1/c² + 1/4c²) = 1.2c.
	s, r := serve(t, map[string]string{
		pathA: endpoints(row("one", flat("0.000001")), row("two", flat("0.000002"))),
		pathB: endpoints(row("one", flat("0.000003"))),
	})
	got := estimate(t, s, r, modelA, modelB)
	wantUSD(t, got, modelA, 1.2*11.064)
	wantUSD(t, got, modelB, 33.192)

	s, r = serve(t, map[string]string{pathA: endpoints(
		row("one", flat("0.000001")), row("one", flat("0.000002")), row("one", flat("0.0000015")))})
	wantUSD(t, estimate(t, s, r, modelA), modelA, 22.128)
}

func TestEstimateCountsCachedInput(t *testing.T) {
	s, r := serve(t, map[string]string{
		pathA: endpoints(row("one", `"prompt":"0.000001","completion":"0.000001"`)),
		pathB: endpoints(row("one", `"prompt":"0.000002","completion":"0.000001","input_cache_read":"0.0000001"`)),
	})
	got := estimate(t, s, r, modelA, modelB)
	wantUSD(t, got, modelA, 11.064)
	wantUSD(t, got, modelB, 0.4+1.08+0.064)

	for _, cached := range []string{`"0"`, `"-1"`, `"NaN"`, `null`, `0.1`} {
		s, r := serve(t, map[string]string{pathA: endpoints(
			row("one", `"prompt":"0.000001","completion":"0.000001","input_cache_read":`+cached))})
		wantUSD(t, estimate(t, s, r, modelA), modelA, 11.064)
	}
}

func TestEstimateZDR(t *testing.T) {
	bodies := map[string]string{
		pathA: endpoints(row("keeps", flat("0.000001")), row("zero", flat("0.000002"))),
		pathZDR: `{"data":[{"model_id":"acme/alpha-1","tag":"zero"},` +
			`{"model_id":"acme/other","tag":"keeps"}]}`,
	}
	s, r := serve(t, bodies)
	r.RequireZDR = true
	wantUSD(t, estimate(t, s, r, modelA), modelA, 22.128)

	bodies[pathZDR] = `{"data":[]}`
	if got, err := Estimate(t.Context(), s.Client(), r, []string{modelA}); err == nil {
		t.Errorf("no zero-retention endpoint: got %v, want an error", got)
	}
	delete(bodies, pathZDR)
	if got, err := Estimate(t.Context(), s.Client(), r, []string{modelA}); err == nil {
		t.Errorf("no zero-retention list: got %v, want an error", got)
	}
}

func TestEstimateAddsAPercentageFee(t *testing.T) {
	s, r := serve(t, map[string]string{pathA: endpoints(row("one", flat("0.000001")))})
	r.FeePct = 5.5
	wantUSD(t, estimate(t, s, r, modelA), modelA, 11.064*1.055)
}

func TestEstimateLeavesOutAnUnpricedEndpoint(t *testing.T) {
	good := row("good", flat("0.000001"))
	for _, bad := range []string{`"0"`, `"-0.000001"`, `"NaN"`, `"Inf"`, `"1e999"`, `"free"`, `""`, `null`, `0.000001`} {
		for _, pricing := range []string{
			`"completion":"0.000001","prompt":` + bad,
			`"prompt":"0.000001","completion":` + bad,
		} {
			s, r := serve(t, map[string]string{pathA: endpoints(row("bad", pricing), good)})
			wantUSD(t, estimate(t, s, r, modelA), modelA, 11.064)
		}
	}
	s, r := serve(t, map[string]string{pathA: endpoints(
		row("bad", `"prompt":"0.0000001"`), row("bad", `"completion":"0.0000001"`),
		`{"tag":"none"}`, row("", flat("0.0000001")), good)})
	wantUSD(t, estimate(t, s, r, modelA), modelA, 11.064)
}

func TestEstimateFailures(t *testing.T) {
	good := endpoints(row("one", flat("0.000001")))
	for name, tc := range map[string]struct{ body, want string }{
		"bad JSON":     {`{"data":`, "unexpected end"},
		"wrong shape":  {`{"data":[]}`, ": unexpected response shape"},
		"no endpoint":  {endpoints(), "no priced endpoint"},
		"none priced":  {endpoints(row("one", flat("0"))), "no priced endpoint"},
		"not finite":   {endpoints(row("one", flat("1e308"))), "not a usable price"},
		"over the cap": {good + strings.Repeat(" ", maxBody), "8 MiB"},
	} {
		t.Run(name, func(t *testing.T) {
			s, r := serve(t, map[string]string{pathA: tc.body, pathB: good})
			got, err := Estimate(t.Context(), s.Client(), r, []string{modelB, modelA})
			if err == nil || got != nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), modelA) {
				t.Errorf("got %v, %v; want an error naming %s and %q", got, err, modelA, tc.want)
			}
		})
	}
	t.Run("404", func(t *testing.T) {
		s, r := serve(t, map[string]string{pathB: good})
		_, err := Estimate(t.Context(), s.Client(), r, []string{modelA, modelB})
		if err == nil || err.Error() != "prices of acme/alpha-1: HTTP 404" {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("timeout", func(t *testing.T) {
		s := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
		defer s.Close()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		_, err := Estimate(ctx, s.Client(), Route{BaseURL: s.URL}, []string{modelA})
		if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), s.URL) {
			t.Errorf("err = %v, want the deadline without the URL", err)
		}
	})
	t.Run("model ID", func(t *testing.T) {
		s := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			t.Errorf("a request was sent to %s", r.URL)
		}))
		defer s.Close()
		for _, id := range []string{"", "acme/", "/acme", "acme//x", "../x", "acme/../../x", "acme/."} {
			if _, err := Estimate(t.Context(), s.Client(), Route{BaseURL: s.URL}, []string{id}); err == nil {
				t.Errorf("%q: want an error", id)
			}
		}
	})
}

func TestEstimateStopsAtTheFirstFailure(t *testing.T) {
	waiting, released := make(chan struct{}), make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == pathB {
			close(waiting)
			<-r.Context().Done()
			close(released)
			return
		}
		<-waiting
		http.NotFound(w, r)
	}))
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err := Estimate(ctx, s.Client(), Route{BaseURL: s.URL + "/api"}, []string{modelB, modelA})
	if err == nil || err.Error() != "prices of acme/alpha-1: HTTP 404" {
		t.Errorf("err = %v, want the first failure", err)
	}
	select {
	case <-released:
	case <-ctx.Done():
		t.Error("the other read was not cancelled")
	}
}

func TestEstimateEscapesTheModelID(t *testing.T) {
	s, r := serve(t, map[string]string{
		"/api/v1/models/acme/x%3Fy%23z%25/endpoints": endpoints(row("one", flat("0.000001"))),
	})
	wantUSD(t, estimate(t, s, r, "acme/x?y#z%"), "acme/x?y#z%", 11.064)
}

func TestEstimateSendsNoCredential(t *testing.T) {
	good := endpoints(row("one", flat("0.000001")))
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, h := range []string{"Authorization", "X-Api-Key", "Cookie", "Referer"} {
			if v := r.Header.Get(h); v != "" {
				t.Errorf("%s was sent", h)
			}
		}
		if r.Method != http.MethodGet || r.URL.RawQuery != "" || r.ContentLength > 0 {
			t.Errorf("request = %s %s", r.Method, r.URL)
		}
		fmt.Fprint(w, good)
	}))
	defer s.Close()
	c := s.Client()
	c.Jar, _ = cookiejar.New(nil)
	u, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	c.Jar.SetCookies(u, []*http.Cookie{{Name: "session", Value: "x"}})
	estimate(t, s, Route{BaseURL: s.URL}, modelA)

	if _, err := Estimate(t.Context(), c, Route{BaseURL: strings.Replace(s.URL, "://", "://user@", 1)}, []string{modelA}); err == nil {
		t.Error("a base URL with a user name: want an error")
	}
}

func TestEstimateFollowsNoRedirect(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the redirect was followed")
	}))
	defer other.Close()
	s := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusFound))
	defer s.Close()
	_, err := Estimate(t.Context(), s.Client(), Route{BaseURL: s.URL}, []string{modelA})
	if err == nil || !strings.Contains(err.Error(), "HTTP 302") {
		t.Errorf("err = %v, want HTTP 302", err)
	}
}
