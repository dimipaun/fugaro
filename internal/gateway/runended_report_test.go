package gateway

import (
	"io"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
)

// The model route and the git forward tell the run of a run_ended refusal, as
// Service.Post does, and still answer their caller.
func TestRunEndedReported(t *testing.T) {
	const body = `{"error":"run_ended","message":"the run has ended"}`
	var told atomic.Int32
	hook := func() { told.Add(1) }

	h, _ := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
		return anthropicfake.Reply{Status: http.StatusForbidden, Body: body}
	}, func(o *Options) { o.Upstream.Service.RunEnded = hook })
	h.post(`{"model":"` + sonnet + `","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`)
	if n := told.Swap(0); n != 1 {
		t.Errorf("model route: told %d times, want 1", n)
	}

	svc := newForwardService(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, body)
	})
	f := startForward(t, svc.url, func(o *GitForwardOptions) { o.Identity.RunEnded = hook })
	if _, got := forwardGet(t, f, nil); got != body {
		t.Errorf("git forward relayed %q", got)
	}
	if n := told.Load(); n != 1 {
		t.Errorf("git forward: told %d times, want 1", n)
	}
}
