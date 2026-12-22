package credsvc

import (
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// The service resolves access from the node's crafts and never reads an
// effort, so a node whose crafts carry one serves exactly as before (P1, D4644).
func TestCredsvcServesNodeWithCraftEffort(t *testing.T) {
	block := poolCraftBlock(
		`{"name": "`+config.AnthropicSecret+`", "type": "anthropic"},
			{"name": "`+testPoolAccount+`", "type": "claude-oauth"}`,
		config.AnthropicSecret, testPoolAccount)
	block = strings.Replace(block, `"coder": {`, `"coder": {"effort": "high", `, 1)
	s := poolSvc(t, `"credentials": {"fallback": "auto"}, `+block+`, "subscription_spread": true`)
	resp, body := s.call(t, callBody("craft-effort"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the call is %d, want it served: %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get(HeaderCredential); got != testPoolAccount {
		t.Errorf("%s = %q, want %q", HeaderCredential, got, testPoolAccount)
	}
}
