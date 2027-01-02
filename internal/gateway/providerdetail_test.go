package gateway

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
)

func TestProviderErrorDetail(t *testing.T) {
	const sent = "plainsecretvalue"
	body := `{"error":{"code":400,"message":"Provider returned error for ` + sent + `","metadata":{"raw":"{\"message\":\"context_management: clear_thinking_20251015 not allowed for claude-sonnet-5.5; key sk-or-v1-abc...def or ab12cd34ef56gh78 or xy****9z api_key=sk-or-v1-qqqq...wwww gsk_rrrr...tttt sk-or-v1-uuuu…iiii ***opp9\"}"}}}`
	got := providerErrorDetail([]byte(body), sent)
	for _, keep := range []string{"400", "Provider returned error", "context_management", "clear_thinking_20251015", "claude-sonnet-5.5"} {
		if !strings.Contains(got, keep) {
			t.Errorf("lost %q: %s", keep, got)
		}
	}
	for _, leak := range []string{sent, "sk-or", "abc", "ab12cd34", "9z", "qqqq", "wwww", "tttt", "iiii", "opp9"} {
		if strings.Contains(got, leak) {
			t.Errorf("kept %q: %s", leak, got)
		}
	}
	if got := providerErrorDetail([]byte("<html>ab12cd34ef56gh78"), sent); got != "" {
		t.Errorf("a body that is not an error object: %q", got)
	}
	long := `{"error":{"message":"` + strings.Repeat("no ", 500) + `"}}`
	if got := providerErrorDetail([]byte(long)); len(got) > maxProviderDetail {
		t.Errorf("length %d", len(got))
	}
}

// The cause reaches the operator's log and not the agent, and the key neither.
func TestProviderRefusalIsLogged(t *testing.T) {
	r := newRouted(t, "bearer", routedStage, anthropicfake.Reply{Status: 400,
		Body: `{"error":{"code":400,"message":"max_tokens is too large, key ` + providerKey + `"}}`})
	_, b := r.post(msg(dsModel, 100))
	got, _ := r.logs.lastCall(t)["provider_error"].(string)
	if !strings.Contains(got, "max_tokens is too large") || strings.Contains(r.logs.String(), providerKey) || strings.Contains(b, "too large") {
		t.Errorf("logged %q, answered %s", got, b)
	}
}
