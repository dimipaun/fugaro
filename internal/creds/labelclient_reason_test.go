package creds

import (
	"net/http"
	"strings"
	"testing"
)

func TestLabelClientKeepsReason(t *testing.T) {
	for _, tc := range []struct{ reason, want string }{
		{"rate-limited", "state_unavailable (rate-limited)"},
		{"a-newer-word", "state_unavailable (a-newer-word)"},
		{"Not a code: whatever", "state_unavailable"},
	} {
		f := newServiceFake(t)
		f.status = http.StatusServiceUnavailable
		f.answer = `{"error":"state_unavailable","reason":"` + tc.reason + `"}`
		_, err := labelClient(t, f).ListOpenPRLabels(t.Context())
		if err == nil || !strings.HasSuffix(err.Error(), tc.want) {
			t.Errorf("reason %q: error %v, want it to end in %q", tc.reason, err, tc.want)
		}
	}
}
