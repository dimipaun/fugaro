package gateway

import (
	"context"
	"errors"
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

// A side token that is no longer open is refused, never served as the live
// stage, on every kind of upstream.
func TestNoHaltStageEndedToken(t *testing.T) {
	for name, h := range map[string]*harness{
		"anthropic": newHarnessWith(t, enforceCap(math.MaxInt32)),
		"vertex":    newVertexHarness(t),
	} {
		path, body := "/v1/messages", msg(sonnet, 100)
		if name == "vertex" {
			path, body = vertexPath("proj-1234", "us-east5", sonnet, "rawPredict"), vertexBody(100)
		}
		first, end := h.beginSide()
		end()
		_, end = h.beginSide() // another one open does not revive it
		resp, got := h.do(h.request(context.Background(), path, body, "x-api-key", first))
		end()
		if resp.StatusCode != http.StatusUnauthorized || h.fake.Count() != 0 {
			t.Fatalf("%s: %d %s", name, resp.StatusCode, got)
		}
		noHalt(t, h)
	}
}

// What a side call holds under a lease never halts the live stage: its call
// is told to retry.
func TestNoHaltStageSideReservation(t *testing.T) {
	release := make(chan struct{})
	l := &fakeLease{}
	l.err = func(pricing.Micros) error {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.granted > 0 {
			return &Refusal{Reason: "run_cap", Scope: "run"}
		}
		return nil
	}
	h := newHarnessWith(t, withLease(l, Enforce))
	h.fake.Func = func(*http.Request, []byte) anthropicfake.Reply {
		<-release
		return anthropicfake.MessageOK(haiku, smallUsage)
	}
	token, end := h.beginSide()
	defer end()
	side := make(chan int, 1)
	go func() {
		resp, _ := h.post(msg(haiku, 60_000), "x-api-key", token)
		side <- resp.StatusCode
	}()
	waitFor(t, "the side call upstream", func() bool { return h.fake.Count() == 1 })
	resp, body := h.post(msg(sonnet, 100_000))
	close(release)
	<-side
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("live call: %d %s", resp.StatusCode, body)
	}
	noHalt(t, h)
	// With nothing held by a side call, the same refusal halts as before.
	h.post(msg(sonnet, 100_000))
	if got := haltOf(t, h); got.Reason != "run_cap" {
		t.Fatalf("halt = %+v", got)
	}
}

// A side call that cannot reach the service, or cannot identify itself to it,
// halts nothing and does not reach the run's hook.
func TestNoHaltStageServiceDown(t *testing.T) {
	for name, edit := range map[string]func(*Options){
		"unreachable": func(o *Options) { o.Upstream.BaseURL = "http://127.0.0.1:1" },
		"unidentified": func(o *Options) {
			o.Upstream.Service.IDToken = func(context.Context) (string, error) { return "", errors.New("no metadata server") }
		},
	} {
		answered := 0
		h, _ := newServiceStub(t, nil, func(o *Options) {
			edit(o)
			o.OnServiceAnswer = func(ServiceAnswer) { answered++ }
		})
		token, end := h.beginSide()
		resp, body := h.post(msg(haiku, 100), "x-api-key", token)
		end()
		if resp.StatusCode != http.StatusBadGateway || answered != 0 {
			t.Fatalf("%s: %d %s, %d answers", name, resp.StatusCode, body, answered)
		}
		if halt, ok := h.halted(); ok {
			t.Fatalf("%s: halted %+v", name, halt)
		}
	}
}

// A side call to the service names its own stage, not the live one.
func TestSideCallKeepsStageHeader(t *testing.T) {
	h, f := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply { return serviceOK(TierB, "repo-a") },
		func(o *Options) { o.ChainServed = true })
	token, end := h.beginSide()
	defer end()
	h.post(msg(haiku, 100), "x-api-key", token)
	if got := f.Seen()[0].Header.Get(HeaderStage); got != sideStage.Name {
		t.Fatalf("stage header %q", got)
	}
}

// On Vertex the side call is told apart by its token alone: it runs on its own
// pins, and the agent's unauthenticated call stays on the live stage.
func TestSideCallKeepsStageVertex(t *testing.T) {
	h := newVertexHarness(t, anthropicfake.MessageOK(haiku, smallUsage), anthropicfake.MessageOK(sonnet, smallUsage))
	token, end := h.beginSide()
	resp, body := h.do(h.request(context.Background(), vertexPath("proj-1234", "us-east5", haiku, "rawPredict"), vertexBody(100), "x-api-key", token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("side call: %d %s", resp.StatusCode, body)
	}
	if got := h.fake.Seen()[0].Header.Get("x-api-key"); got != "" {
		t.Fatal("the side token was forwarded")
	}
	if resp, body := h.vertexPost(vertexPath("proj-1234", "us-east5", sonnet, "rawPredict"), vertexBody(100)); resp.StatusCode != http.StatusOK {
		t.Fatalf("agent call: %d %s", resp.StatusCode, body)
	}
	if rep := end(); rep.Calls != 1 {
		t.Fatalf("side report: %+v", rep)
	}
	if rep := h.gw.EndStage(); rep.Calls != 1 {
		t.Fatalf("live report: %+v", rep)
	}
}

// In observe mode a side call over the cap does not mark the run as one
// enforce would have halted.
func TestNoHaltStageObserve(t *testing.T) {
	h := newHarnessWith(t, func(o *Options) { o.Cap = 20_000 }, okReplies(2)...)
	token, end := h.beginSide()
	h.post(msg(haiku, 60_000), "x-api-key", token)
	if rep := end(); rep.WouldHalt != 1 {
		t.Fatalf("side report: %+v", rep)
	}
	h.post(msg(sonnet, 100))
	if rep := h.gw.EndStage(); rep.WouldHalt != 0 {
		t.Fatalf("live report: %+v", rep)
	}
}

// sideHolding opens a side call that holds its reservation (0.304) under a
// lease that answers its first grant, then every later one with refusal once
// gate is closed. release lets the side call finish.
func sideHolding(t *testing.T, refusal string) (h *harness, l *fakeLease, gate chan struct{}, release func()) {
	t.Helper()
	gate = make(chan struct{})
	upstream := make(chan struct{})
	l = &fakeLease{}
	l.err = func(pricing.Micros) error {
		l.mu.Lock()
		first := l.granted == 0
		l.mu.Unlock()
		if first {
			return nil
		}
		<-gate
		return &Refusal{Reason: refusal, Scope: "run"}
	}
	h = newHarnessWith(t, withLease(l, Enforce))
	h.fake.Func = func(*http.Request, []byte) anthropicfake.Reply {
		<-upstream
		return anthropicfake.MessageOK(haiku, smallUsage)
	}
	token, end := h.beginSide()
	side := make(chan struct{})
	go func() {
		defer close(side)
		h.post(msg(haiku, 60_000), "x-api-key", token)
	}()
	waitFor(t, "the side call upstream", func() bool { return h.fake.Count() == 1 })
	return h, l, gate, func() { close(upstream); <-side; end() }
}

// Two live calls sharing one top-up both see that a side call held budget when
// it was asked for, so neither halts, even once the side call has settled.
func TestNoHaltStageJoinedTopUp(t *testing.T) {
	h, l, gate, release := sideHolding(t, "run_cap")
	live := make(chan int, 2)
	call := func() {
		resp, _ := h.post(msg(sonnet, 100_000))
		live <- resp.StatusCode
	}
	go call()
	waitFor(t, "the live top-up", func() bool { return l.grantCalls() == 2 })
	release() // the side call settles while the top-up is still out
	go call()
	// Long enough for the second call to join it; nothing observes that.
	time.Sleep(200 * time.Millisecond)
	close(gate)
	for range 2 {
		if got := <-live; got != http.StatusTooManyRequests {
			t.Fatalf("live status %d", got)
		}
	}
	noHalt(t, h)
}

// A kill switch halts a stage call even while a side call holds budget.
func TestNoHaltStageKillSwitchWhileSideHolds(t *testing.T) {
	h, _, gate, release := sideHolding(t, "kill_switch")
	close(gate)
	resp, body := h.post(msg(sonnet, 100_000))
	release()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("live call: %d %s", resp.StatusCode, body)
	}
	if got := haltOf(t, h); got.Reason != "kill_switch" {
		t.Fatalf("halt = %+v", got)
	}
}
