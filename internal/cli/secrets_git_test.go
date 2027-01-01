package cli

//fugaro:labels creds

import (
	"bytes"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

func TestSecretsSetRefusesGitName(t *testing.T) {
	for _, name := range []string{config.BitbucketSecret, config.GitHubAppKeySecret} {
		for _, extra := range [][]string{nil, {"--project-wide"}, {"--repo", "acme/app"}} {
			f := credsFixtureFor(t)
			f.seed(t, []byte(config.ClaudeOAuthToken+": "+credsValue(t, "existing")+"\n"))
			ours := credsValue(t, "ours")

			// The refusal comes before the value is read and before the cloud is
			// opened: a reader spy and a request count pin both.
			spy := &readerSpy{Reader: strings.NewReader(ours + "\n")}
			cmd := NewRootCmd()
			var o, e bytes.Buffer
			cmd.SetIn(spy)
			cmd.SetOut(&o)
			cmd.SetErr(&e)
			cmd.SetArgs(append([]string{"secrets", "set", name}, extra...))
			err := cmd.Execute()
			out, errOut := o.String(), e.String()
			if spy.read {
				t.Fatalf("%s %v: the value was read before the refusal", name, extra)
			}
			if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "creds set "+name) {
				t.Fatalf("secrets set %s %v = %v, want the creds set refusal", name, extra, err)
			}
			if strings.Contains(err.Error(), "\n") {
				t.Errorf("the refusal is not one line: %q", err)
			}
			if n := len(f.Requests()); n != 0 || f.writes() != 0 {
				t.Fatalf("%s: %d request(s) after the refusal", name, n)
			}
			assertNoValue(t, out+errOut+err.Error(), ours)
		}
	}
}

// TestSecretsSetRefusesGitNameBeforeOpeningTheCloud: with no installation to
// open, a refusal that came after openCloud would be a different error.
func TestSecretsSetRefusesGitNameBeforeOpeningTheCloud(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	_, _, err := executeStdin(t, "x\n", "secrets", "set", config.BitbucketSecret)
	if err == nil || !strings.Contains(err.Error(), "creds set "+config.BitbucketSecret) {
		t.Fatalf("err = %v, want the creds set refusal", err)
	}
}

// TestSecretsSetRefusesAClaudeToken: runs are served an account's token from the
// credentials bundle, so every spelling is refused before the value is read or
// the cloud is opened, naming the command that stores it there.
func TestSecretsSetRefusesAClaudeToken(t *testing.T) {
	old := selfCommand
	selfCommand = func() string { return "fugaro" }
	t.Cleanup(func() { selfCommand = old })
	for name, want := range map[string]string{
		config.ClaudeOAuthToken:                   "fugaro creds set claude-oauth-token",
		config.ClaudeOAuthTokenPrefix + "team-a":  "accounts add team-a --shared",
		config.ClaudeOAuthTokenPrefix + "unknown": "accounts add unknown --shared",
	} {
		for _, extra := range [][]string{nil, {"--project-wide"}, {"--repo", "acme/app"}} {
			sm := secretsFixture(t)
			spy := &readerSpy{Reader: strings.NewReader(tokenValue)}
			cmd := NewRootCmd()
			var out bytes.Buffer
			cmd.SetIn(spy)
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs(append([]string{"secrets", "set", name}, extra...))
			err := cmd.Execute()
			if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), want) || len(err.Error()) > 140 {
				t.Fatalf("secrets set %s %v = %v, want a short refusal naming %q", name, extra, err, want)
			}
			if spy.read || len(sm.Requests()) != 0 {
				t.Fatalf("%s %v: the value was read (%v) or %d request(s) sent", name, extra, spy.read, len(sm.Requests()))
			}
		}
	}
}
