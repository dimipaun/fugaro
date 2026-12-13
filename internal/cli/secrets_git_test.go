package cli

//fugaro:labels creds

import (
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

			out, errOut, err := executeStdin(t, ours+"\n", append([]string{"secrets", "set", name}, extra...)...)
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
