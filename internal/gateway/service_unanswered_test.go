package gateway

import (
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/pricing"
)

// TestAnUnansweredProviderCallIsRelayedAndCharged (#6872): the credentials
// service's 502 for a provider it could not reach reaches the agent and halts
// nothing, and a call the provider may have received keeps its reservation on
// the tier it was sent on.
func TestAnUnansweredProviderCallIsRelayedAndCharged(t *testing.T) {
	body := msg(sonnet, 1000)
	w := worst(t, sonnet, body, 1000, "")
	for _, c := range []struct {
		name, tier     string
		used, notional pricing.Micros
	}{
		{"sent on a key", TierB, w, 0},
		{"sent on a subscription", TierA, 0, w},
		{"never sent", "", 0, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, f := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
				r := anthropicfake.Error(http.StatusBadGateway, "api_error", "fugaro: the model provider could not be reached")
				if c.tier != "" {
					r.Header = http.Header{UnansweredHeader: []string{c.tier}}
				}
				return r
			}, nil)
			resp, got := h.post(body)
			if resp.StatusCode != http.StatusBadGateway || !strings.Contains(got, "the model provider could not be reached") {
				t.Fatalf("the agent was answered %d %s, want the service's 502", resp.StatusCode, got)
			}
			if v := resp.Header.Get("x-should-retry"); v == "false" {
				t.Error("the agent was told not to retry")
			}
			if v := resp.Header.Values(UnansweredHeader); len(v) != 0 {
				t.Errorf("the agent was handed %s: %v", UnansweredHeader, v)
			}
			noHalt(t, h)
			if f.Count() != 1 {
				t.Errorf("the service was called %d times, want 1", f.Count())
			}
			if l := h.gw.Ledger(); l.Used != c.used || l.Notional != c.notional {
				t.Errorf("used %d, notional %d; want %d and %d", l.Used, l.Notional, c.used, c.notional)
			}
		})
	}
}
