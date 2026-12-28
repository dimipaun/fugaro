package credsvc

// A model provider that could not be reached (#6872): the run is answered
// something its agent retries, and never the refusal it halts on.

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
)

// assertRetryable holds an answer to the shape every gateway relays: a 5xx
// whose body is the model API's own error envelope and no refusal of ours.
func assertRetryable(t *testing.T, status int, body []byte) {
	t.Helper()
	if status != http.StatusBadGateway {
		t.Fatalf("the answer is %d %s, want %d", status, body, http.StatusBadGateway)
	}
	var e struct {
		Type  string `json:"type"`
		Error struct{ Type, Message string }
	}
	if err := json.Unmarshal(body, &e); err != nil || e.Type != "error" || e.Error.Type != "api_error" ||
		!strings.Contains(e.Error.Message, "could not be reached") {
		t.Errorf("the body is %s (%v), want the model API's error envelope naming the unreachable provider", body, err)
	}
}

func TestAnUnreachableProviderIsRetriedOnTheSameCredential(t *testing.T) {
	s, auditLog := auditSvc(t, nil)
	s.up.Script = []anthropicfake.Reply{{DropBeforeHeaders: true}, anthropicfake.MessageOK(testModel, testUsage)}

	resp, body := s.call(t, callBody("unreachable"))
	assertRetryable(t, resp.StatusCode, body)
	first := forwardLines(t, auditLog)
	if len(first) != 1 || first[0]["status"] != StatusProviderUnreachable {
		t.Fatalf("the audit lines are %v, want one %q", first, StatusProviderUnreachable)
	}
	if got := resp.Header.Get(gateway.UnansweredHeader); got == "" || got != first[0]["tier"] {
		t.Errorf("%s = %q, want the tier %v the call was sent on", gateway.UnansweredHeader, got, first[0]["tier"])
	}

	resp, body = s.call(t, callBody("unreachable"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the retry answered %d %s, want 200", resp.StatusCode, body)
	}
	lines := forwardLines(t, auditLog)
	if len(lines) != 2 || lines[1]["credential"] != first[0]["credential"] {
		t.Errorf("the retry's audit lines are %v, want it on the same credential", lines)
	}
}

// A request that never left the service cannot have been billed.
func TestAProviderThatWasNeverDialledIsNotMarked(t *testing.T) {
	s, _ := auditSvc(t, func(_ *svc, cfg *Config) {
		cfg.Client = &http.Client{Transport: failingTransport{err: errors.New("connection refused")}}
	})
	resp, body := s.call(t, callBody("refused-dial"))
	assertRetryable(t, resp.StatusCode, body)
	if got := resp.Header.Values(gateway.UnansweredHeader); len(got) != 0 {
		t.Errorf("%s = %v, want none", gateway.UnansweredHeader, got)
	}
}

func TestAnUnreachableProviderSettlesAtTheReservation(t *testing.T) {
	f := newWSMeterSvc(t, wsCapUSD, nil, wsPaidOnly(t))
	f.up.Script = []anthropicfake.Reply{{DropBeforeHeaders: true}}
	resp, body := f.call(t, callBody("ws-unreachable"))
	assertRetryable(t, resp.StatusCode, body)
	if room, want := f.wsRoom(t), f.watch.reservedAt(t, 0).Reserved; room.Settled != want || want == 0 || room.Reserved != 0 {
		t.Errorf("the month holds %v settled and %v reserved, want the whole reservation %v settled", room.Settled.USD(), room.Reserved.USD(), want.USD())
	}
}

func TestARefusedDialReleasesTheReservation(t *testing.T) {
	f := newWSMeterSvc(t, wsCapUSD, nil, wsPaidOnly(t))
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
	// The real transport and a real refused connection, so the error is Go's own.
	f.server.cfg.Client = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, l.Addr().String())
	}}}
	resp, body := f.call(t, callBody("ws-refused-dial"))
	assertRetryable(t, resp.StatusCode, body)
	if room := f.wsRoom(t); room.Settled != 0 || room.Reserved != 0 {
		t.Errorf("the month holds %v settled and %v reserved, want the reservation released", room.Settled.USD(), room.Reserved.USD())
	}
}

// The transport's retry of a dropped reused connection can end in a refused
// dial after the provider already has the first attempt.
func TestARefusedRetryDialAfterTheHeadersWentOutSettles(t *testing.T) {
	f := newWSMeterSvc(t, wsCapUSD, nil, wsPaidOnly(t))
	f.server.cfg.Client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		httptrace.ContextClientTrace(r.Context()).WroteHeaders()
		return nil, &net.OpError{Op: "dial", Err: errors.New("connection refused")}
	})}
	resp, body := f.call(t, callBody("ws-retry-dial"))
	assertRetryable(t, resp.StatusCode, body)
	if room := f.wsRoom(t); room.Settled == 0 || room.Reserved != 0 {
		t.Errorf("the month holds %v settled and %v reserved, want the reservation settled", room.Settled.USD(), room.Reserved.USD())
	}
}

// An attempt whose cost cannot be recorded must not be retried.
func TestAnUnreachableProviderWhoseSettleFailsStillHalts(t *testing.T) {
	f := newWSMeterSvc(t, wsCapUSD, func(db budget.WorkspaceSpendDB) budget.WorkspaceSpendDB {
		return &wsDenyNthDB{WorkspaceSpendDB: db, n: 2}
	}, wsPaidOnly(t))
	f.up.Script = []anthropicfake.Reply{{DropBeforeHeaders: true}}
	resp, body := f.call(t, callBody("ws-unreachable-settle"))
	if resp.StatusCode != StatusUnavailable {
		t.Fatalf("the answer is %d %s, want %d", resp.StatusCode, body, StatusUnavailable)
	}
	if e := refusal(t, resp.StatusCode, body); e.Error != ErrorStateUnavailable {
		t.Errorf("the refusal is %q, want %q", e.Error, ErrorStateUnavailable)
	}
	if got, _ := gateway.WorkspaceRefusal(resp.Header); got != gateway.WorkspaceRefusalSettle {
		t.Errorf("the refusal is marked %q, want %q", got, gateway.WorkspaceRefusalSettle)
	}
}

func TestACallTheCallerCancelledIsNotAnUnreachableProvider(t *testing.T) {
	s, auditLog := auditSvc(t, func(_ *svc, cfg *Config) {
		cfg.Client = &http.Client{Transport: failingTransport{err: context.Canceled}}
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	id := Identity{Slug: s.slug, Run: s.run, Job: s.job, JobAccount: testJobSA}
	_, err := s.server.sendRequest(ctx, &call{}, sentRequest{dest: "https://api.anthropic.com/v1/messages", header: http.Header{}, tier: creds.TierB})
	if err == nil {
		t.Fatal("the cancelled call was answered")
	}
	rec := httptest.NewRecorder()
	s.server.refuseSend(ctx, rec, id, PurposeForward, "", "", err)
	if rec.Code != StatusUnavailable {
		t.Errorf("the answer is %d, want %d", rec.Code, StatusUnavailable)
	}
	if lines := forwardLines(t, auditLog); len(lines) != 1 || lines[0]["status"] == StatusProviderUnreachable {
		t.Errorf("the audit lines are %v, want one that does not name the provider", lines)
	}
}
