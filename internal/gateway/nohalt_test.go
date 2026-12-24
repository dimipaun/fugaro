package gateway

import (
	"context"
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/pricing"
)

var sideStage = Stage{Name: "test-selector", Model: haiku}

func (h *harness) beginSide() (string, func() StageReport) {
	h.t.Helper()
	token, end, err := h.gw.BeginSide(sideStage)
	if err != nil {
		h.t.Fatal(err)
	}
	return token, end
}

// A side call that does not fit under the run cap is refused, nothing is
// halted, and the live stage goes on.
func TestNoHaltStage(t *testing.T) {
	h := newHarnessWith(t, enforceCap(20_000), okReplies(2)...)
	token, end := h.beginSide()
	resp, body := h.post(msg(haiku, 60_000), "x-api-key", token)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	noHalt(t, h)
	if rep := end(); rep.Calls != 0 {
		t.Fatalf("side report: %+v", rep)
	}
	if h.fake.Count() != 0 {
		t.Fatal("a refused call was forwarded")
	}
	if resp, body := h.post(msg(sonnet, 100)); resp.StatusCode != http.StatusOK {
		t.Fatalf("the live stage after the refusal: %d %s", resp.StatusCode, body)
	}
	// Every other stage halts as before.
	h.post(msg(sonnet, 60_000))
	if got := haltOf(t, h); got.Reason != "run_cap" {
		t.Fatalf("halt = %+v", got)
	}
}

// The side stage has its own credential, models and report; the live stage
// keeps its own, and both spend from one ledger.
func TestSideCallKeepsStage(t *testing.T) {
	h := newHarnessWith(t, enforceCap(math.MaxInt32),
		anthropicfake.MessageOK(haiku, smallUsage), anthropicfake.MessageOK(sonnet, smallUsage))
	token, end := h.beginSide()
	if _, _, err := h.gw.BeginSide(sideStage); err == nil {
		t.Fatal("two side stages open at once")
	}
	// An agent's call cannot use the side stage: its token is the run's, so
	// it is held to the live stage's pins.
	if resp, _ := h.post(msg(opus, 100)); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("agent call on another model: %d", resp.StatusCode)
	}
	if resp, _ := h.post(msg(sonnet, 100), "x-api-key", token); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("side call on the live stage's model: %d", resp.StatusCode)
	}
	if resp, body := h.post(msg(haiku, 100), "x-api-key", token); resp.StatusCode != http.StatusOK {
		t.Fatalf("side call: %d %s", resp.StatusCode, body)
	}
	side := end()
	if side.Calls != 1 || side.Used <= 0 {
		t.Fatalf("side report: %+v", side)
	}
	if resp, _ := h.post(msg(haiku, 100), "x-api-key", token); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("the side token after end: %d", resp.StatusCode)
	}
	if resp, body := h.post(msg(sonnet, 100)); resp.StatusCode != http.StatusOK {
		t.Fatalf("live stage: %d %s", resp.StatusCode, body)
	}
	live := h.gw.EndStage()
	if live.Calls != 1 || h.gw.Ledger().Used != live.Used+side.Used {
		t.Fatalf("live %+v, side %+v, ledger %+v", live, side, h.gw.Ledger())
	}
}

// Under a lease no cap refusal of a side call halts, in either mode; a kill
// switch still does.
func TestNoHaltStageLease(t *testing.T) {
	for _, reason := range []string{"run_cap", "repo_daily_cap", "global_daily_cap", "no_cap", "kill_switch"} {
		t.Run(reason, func(t *testing.T) {
			l := &fakeLease{err: func(pricing.Micros) error { return &Refusal{Reason: reason, Scope: "run"} }}
			h := newHarnessWith(t, withLease(l, Enforce))
			token, end := h.beginSide()
			defer end()
			if resp, body := h.post(msg(haiku, 100), "x-api-key", token); resp.StatusCode != http.StatusForbidden {
				t.Fatalf("status %d: %s", resp.StatusCode, body)
			}
			if reason == "kill_switch" {
				if got := haltOf(t, h); got.Reason != reason {
					t.Fatalf("halt = %+v", got)
				}
				return
			}
			noHalt(t, h)
		})
	}
}

// A stage call waiting on the top-up a side call asked for is not halted by
// the side call's refusal: it asks for its own, smaller, need.
func TestNoHaltStageSharedTopUp(t *testing.T) {
	l := &fakeLease{gate: make(chan struct{}), entered: make(chan struct{}, 1)}
	l.err = func(need pricing.Micros) error {
		if need > 100_000 {
			return &Refusal{Reason: "run_cap", Scope: "run"}
		}
		return nil
	}
	h := newHarnessWith(t, withLease(l, Enforce), okReplies(1)...)
	token, end := h.beginSide()
	defer end()
	side := make(chan int, 1)
	go func() {
		resp, _ := h.post(msg(haiku, 60_000), "x-api-key", token)
		side <- resp.StatusCode
	}()
	<-l.entered
	live := make(chan int, 1)
	go func() {
		resp, _ := h.do(h.request(context.Background(), "/v1/messages", msg(sonnet, 100), "x-api-key", h.gw.Token()))
		live <- resp.StatusCode
	}()
	// Long enough for the live call to join the flight; nothing observes that.
	time.Sleep(200 * time.Millisecond)
	close(l.gate)
	if got := <-side; got != http.StatusForbidden {
		t.Fatalf("side status %d", got)
	}
	if got := <-live; got != http.StatusOK {
		t.Fatalf("live status %d", got)
	}
	noHalt(t, h)
}

// A service refusal of a side call neither halts the run nor reaches the
// run's hook, which would end the live stage.
func TestNoHaltStageService(t *testing.T) {
	for _, body := range []string{
		`{"error":"exhausted_until","reset_at":"2030-01-01T00:00:00Z"}`,
		`{"error":"state_unavailable"}`,
	} {
		answered := 0
		h, _ := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
			return anthropicfake.Reply{Status: http.StatusServiceUnavailable, Body: body}
		}, func(o *Options) { o.OnServiceAnswer = func(ServiceAnswer) { answered++ } })
		token, end := h.beginSide()
		resp, _ := h.post(msg(haiku, 100), "x-api-key", token)
		end()
		if resp.StatusCode != http.StatusBadGateway || answered != 0 {
			t.Fatalf("%s: status %d, %d answers", body, resp.StatusCode, answered)
		}
		if halt, ok := h.halted(); ok {
			t.Fatalf("%s: halted %+v", body, halt)
		}
	}
}

type stopSide struct{}

func (stopSide) Begin(StageLimitView) {}
func (stopSide) Stop(v StageLimitView) StageStop {
	if v.Stage.Name == sideStage.Name {
		return StageStop{Reason: "expected_exceeded"}
	}
	return StageStop{}
}

// A stage limit refusing a side call stops no stage and halts nothing.
func TestNoHaltStageLimit(t *testing.T) {
	h := newHarnessWith(t, func(o *Options) { enforceCap(math.MaxInt32)(o); o.StageLimit = stopSide{} }, okReplies(1)...)
	token, end := h.beginSide()
	defer end()
	if resp, _ := h.post(msg(haiku, 100), "x-api-key", token); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("side call: %d", resp.StatusCode)
	}
	noHalt(t, h)
	if resp, body := h.post(msg(sonnet, 100)); resp.StatusCode != http.StatusOK {
		t.Fatalf("live stage: %d %s", resp.StatusCode, body)
	}
}
