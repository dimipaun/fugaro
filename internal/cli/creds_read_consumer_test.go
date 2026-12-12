package cli

//fugaro:labels creds

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/credsvc"
)

// TestCredsSetRefusesReadConsumer: the Bitbucket read consumer is no credential
// the service holds (D3903), so its old name is the generic NAME refusal and
// nothing is read or written.
func TestCredsSetRefusesReadConsumer(t *testing.T) {
	skew := newRunServiceSkew(t)
	f, _ := credsSkewFixture(t, "none", skew)
	f.seed(t, []byte("claude-oauth-token: "+credsValue(t, "existing")+"\n"))
	before := f.value(t)

	value := "key: " + credsValue(t, "k") + "\nsecret: " + credsValue(t, "s") + "\nworkspace: w\n"
	out, _, err := executeStdin(t, value, "creds", "set", credsvc.BitbucketReadConsumerSecret)
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("creds set %s = %v, want a user error", credsvc.BitbucketReadConsumerSecret, err)
	}
	if !strings.Contains(err.Error(), "the NAME must be a credential the credentials service holds") {
		t.Errorf("the refusal is %v, want the NAME refusal", err)
	}
	for _, s := range []string{credsValue(t, "k"), credsValue(t, "s")} {
		if strings.Contains(err.Error(), s) || strings.Contains(out, s) {
			t.Errorf("the refusal repeated the value: stdout %q, err %v", out, err)
		}
	}
	if n := f.writes(); n != 0 {
		t.Fatalf("%d version(s) written, want none", n)
	}
	if got := f.value(t); got != before {
		t.Errorf("the document changed: %q", got)
	}
}
