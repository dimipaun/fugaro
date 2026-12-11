package cli

//fugaro:labels creds

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
)

func TestSecretsSetGitNameWritesBundle(t *testing.T) {
	f := credsFixtureFor(t)
	f.seed(t, []byte(config.ClaudeOAuthToken+": "+credsValue(t, "existing")+"\n"))
	ours := credsValue(t, "bbtoken")

	out, errOut, err := executeStdin(t, ours+"\n", "secrets", "set", config.BitbucketSecret)
	if err != nil {
		t.Fatalf("secrets set %s = %v (stderr %q)", config.BitbucketSecret, err, errOut)
	}
	if n := f.writes(); n != 1 {
		t.Fatalf("%d bundle version(s) written, want 1", n)
	}
	b, err := credsvc.ParseBundle(f.Latest(f.id))
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := b.BitbucketToken(); !ok || e.Value() != ours {
		t.Errorf("the bundle does not hold the token piped in")
	}
	if !strings.Contains(errOut, "credentials service's bundle") {
		t.Errorf("the bundle write is not said: %q", errOut)
	}
	assertNoValue(t, out+errOut, ours)
}

func TestSecretsSetGitNameRefusesAgent(t *testing.T) {
	for _, name := range []string{config.BitbucketSecret, config.GitHubAppKeySecret} {
		f := credsFixtureFor(t)
		f.seed(t, []byte(config.ClaudeOAuthToken+": "+credsValue(t, "existing")+"\n"))
		t.Setenv("CLAUDECODE", "1")

		_, _, err := executeStdin(t, credsValue(t, "ours")+"\n", "secrets", "set", name)
		if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "CLAUDECODE") {
			t.Fatalf("secrets set %s in an agent's session = %v, want the creds refusal", name, err)
		}
		if n := len(f.Requests()); n != 0 || f.writes() != 0 {
			t.Fatalf("%s: %d request(s) from an agent's session", name, n)
		}
	}
}

func TestSecretsSetGitHubAppKeyWritesBundle(t *testing.T) {
	f := credsFixtureFor(t)
	f.seed(t, []byte(config.ClaudeOAuthToken+": "+credsValue(t, "existing")+"\n"))
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	value := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))

	out, errOut, err := executeStdin(t, value, "secrets", "set", config.GitHubAppKeySecret)
	if err != nil {
		t.Fatalf("secrets set %s = %v (stderr %q)", config.GitHubAppKeySecret, err, errOut)
	}
	if n := f.writes(); n != 1 {
		t.Fatalf("%d bundle version(s) written, want 1", n)
	}
	b, err := credsvc.ParseBundle(f.Latest(f.id))
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := b.AppKey(); !ok || e.Value() != strings.TrimSuffix(value, "\n") {
		t.Error("the bundle does not hold the key piped in")
	}
	if !strings.Contains(errOut, "credentials service's bundle") {
		t.Errorf("the bundle write is not said: %q", errOut)
	}
	assertNoValue(t, out+errOut, strings.TrimSuffix(value, "\n"))
}
