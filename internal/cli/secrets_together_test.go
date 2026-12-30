//go:build darwin || linux

package cli

//fugaro:labels secrets

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/intake"
	"github.com/dimipaun/fugaro/internal/secretname"
)

const (
	togetherUser = "registry-user-EXAMPLE"
	togetherPass = "registry-pass-EXAMPLE"
)

// togetherFixture is a project that shares two workflow secrets, and one its
// entry lists for nobody. The intake fails the store of the name failing.
func togetherFixture(t *testing.T, failing string) *[]intake.CreateRequest {
	t.Helper()
	secretsFixture(t)
	appCheckout(t)
	projectSecretFixture(t, "workflow_secrets:\n"+
		"  registry-username: { allow_data_to: [acme/app] }\n"+
		"  registry-password: { allow_data_to: [acme/app] }\n"+
		"  for-nobody: { allow_data_to: [] }\n"+
		"  for-web: { allow_data_to: [acme/web] }\n"+
		"credentials_service:\n  url: "+intakeTestCredentialsURL+"\n")
	sent := &[]intake.CreateRequest{}
	prev := secretsIntakeDo
	t.Cleanup(func() { secretsIntakeDo = prev })
	secretsIntakeDo = func(_ context.Context, _ string, c secretsIntakeCall) error {
		req := c.Body.(intake.CreateRequest)
		*sent = append(*sent, req)
		if req.Name == failing {
			return remote(errors.New("the intake is away"))
		}
		*c.Out.(*intake.SecretAnswer) = intake.SecretAnswer{ID: secretname.ProjectPrefix + req.Name, Version: "4"}
		return nil
	}
	return sent
}

func wantTogether(t *testing.T, sent []intake.CreateRequest) {
	t.Helper()
	want := [][2]string{{"registry-username", togetherUser}, {"registry-password", togetherPass}}
	if len(sent) != len(want) {
		t.Fatalf("%d stores, want %d", len(sent), len(want))
	}
	for i, w := range want {
		r := sent[i]
		if r.Name != w[0] || r.Value != base64.StdEncoding.EncodeToString([]byte(w[1])) || r.Scope != intake.ScopeShared || !r.WorkflowSecret {
			t.Errorf("store %d is of %s (scope %s, workflow %v), want %s with its own value", i+1, r.Name, r.Scope, r.WorkflowSecret, w[0])
		}
	}
}

func TestSecretsSetTogetherStoresInOrder(t *testing.T) {
	for name, stdin := range map[string]string{
		"final newline":    togetherUser + "\n" + togetherPass + "\n",
		"no final newline": togetherUser + "\n" + togetherPass,
		"CRLF":             togetherUser + "\r\n" + togetherPass + "\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			sent := togetherFixture(t, "")
			out, errOut, err := executeStdin(t, stdin, "secrets", "set", "registry-username", "registry-password")
			if err != nil {
				t.Fatalf("%v (%s)", err, errOut)
			}
			wantTogether(t, *sent)
			for _, n := range []string{"registry-username", "registry-password"} {
				if !strings.Contains(out, "version 4 in "+secretname.ProjectPrefix+n) {
					t.Errorf("stdout does not name the store of %s: %q", n, out)
				}
			}
			noLeak(t, togetherUser, out, errOut)
			noLeak(t, togetherPass, out, errOut)
		})
	}
}

func TestSecretsSetTogetherStoresNothingItRefuses(t *testing.T) {
	two := []string{"registry-username", "registry-password"}
	both := togetherUser + "\n" + togetherPass + "\n"
	for name, tc := range map[string]struct {
		args  []string
		stdin string
		want  string
	}{
		"a pasted value":       {[]string{"registry-username", togetherPass}, both, "name 2"},
		"a pasted value first": {[]string{togetherPass, "registry-username"}, both, "name 1"},
		"listed for nobody":    {[]string{"registry-username", "for-nobody"}, both, "name 2"},
		"not this checkout's":  {[]string{"registry-username", "for-web"}, both, "name 2"},
		"a name twice":         {[]string{"registry-username", "registry-username"}, both, "name 2"},
		"too few lines":        {two, togetherUser + "\n", "1 line"},
		"too many lines":       {two, both + "one-more\n", "2 names"},
		"no lines":             {two, "", "0 lines"},
		"a bad second value":   {two, togetherUser + "\n " + togetherPass + "\n", "registry-password"},
		"an empty value":       {two, "\n" + togetherPass + "\n", "registry-username"},
		"--repo":               {append(two[:2:2], "--repo", "acme/app"), both, "--repo"},
		"--allow-data-to":      {append(two[:2:2], "--allow-data-to", "acme/app"), both, "--allow-data-to"},
		"--dry-run":            {append(two[:2:2], "--dry-run"), both, "--dry-run"},
		"--expires":            {append(two[:2:2], "--expires", "2099-01-01"), both, "--expires"},
	} {
		t.Run(name, func(t *testing.T) {
			sent := togetherFixture(t, "")
			out, errOut, err := executeStdin(t, tc.stdin, append([]string{"secrets", "set"}, tc.args...)...)
			if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), tc.want) || len(err.Error()) > 140 {
				t.Errorf("err = %v (%d characters), want a short refusal naming %q", err, len(err.Error()), tc.want)
			}
			if len(*sent) != 0 {
				t.Errorf("%d stores after a refusal", len(*sent))
			}
			for _, v := range []string{togetherUser, togetherPass} {
				if strings.Contains(out+errOut+err.Error(), v) {
					t.Errorf("a value was printed: %q %q %v", out, errOut, err)
				}
			}
		})
	}
}

func TestSecretsSetTogetherRefusesAnAgentSession(t *testing.T) {
	sent := togetherFixture(t, "")
	t.Setenv("CLAUDECODE", "1")
	_, _, err := executeStdin(t, togetherUser+"\n"+togetherPass+"\n", "secrets", "set", "registry-username", "registry-password")
	if err == nil || len(*sent) != 0 {
		t.Errorf("err = %v after %d stores, want a refusal and none", err, len(*sent))
	}
}

func TestSecretsSetTogetherProjectWideNeedsNoCheckout(t *testing.T) {
	sent := togetherFixture(t, "")
	_, errOut, err := executeStdin(t, togetherUser+"\n"+togetherPass+"\n", "secrets", "set", "registry-username", "for-web", "--project-wide")
	if err != nil || len(*sent) != 2 {
		t.Errorf("err = %v after %d stores, want both (%s)", err, len(*sent), errOut)
	}
}

func TestSecretsSetTogetherNeedsAProjectAdmin(t *testing.T) {
	f := accessFixture(t, false)
	sm := gcpfake.NewSecrets(t)
	f.rewriteConfig(t, "endpoints: { no_auth: true }", "endpoints: { secret_manager: "+sm.URL+"/, no_auth: true }")
	f.appendConfig(t, "workflow_secrets:\n  registry-username: { allow_data_to: [acme/app] }\n  registry-password: { allow_data_to: [acme/app] }\n"+
		"credentials_service:\n  url: "+intakeTestCredentialsURL+"\n")
	accessAs(t, f.db, accessAdminAddr,
		userStored(t, accessMember(t, accessAdminAddr), accesslib.RoleAdmin, accessRepoCanon))
	seen := fakeIntakeCalls(t, nil)
	_, _, err := executeStdin(t, togetherUser+"\n"+togetherPass+"\n", "secrets", "set", "registry-username", "registry-password", "--project-wide")
	accessRefused(t, err, "nothing was written", "admin at project scope", accessRepoCanon)
	if len(*seen) != 0 {
		t.Errorf("%d stores after the refusal", len(*seen))
	}
}

func TestSecretsSetTogetherSaysWhatAFailureLeft(t *testing.T) {
	for failing, want := range map[string]string{
		"registry-username": "stored: none; failed: registry-username; not tried: registry-password",
		"registry-password": "stored: registry-username; failed: registry-password",
	} {
		t.Run(failing, func(t *testing.T) {
			sent := togetherFixture(t, failing)
			out, errOut, err := executeStdin(t, togetherUser+"\n"+togetherPass+"\n", "secrets", "set", "registry-username", "registry-password", "--json")
			if ExitCode(err) != ExitCode(remote(errors.New("x"))) || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "run the same command again") {
				t.Errorf("err = %v, want the store's own exit code and %q", err, want)
			}
			if last := (*sent)[len(*sent)-1].Name; last != failing {
				t.Errorf("%s was stored after %s failed", last, failing)
			}
			var doc struct {
				Project string
				Secrets []struct{ Secret, Version string }
			}
			if err := json.Unmarshal([]byte(out), &doc); err != nil {
				t.Fatalf("stdout is not one document: %v: %q", err, out)
			}
			if doc.Project != "aurora" || doc.Secrets == nil || len(doc.Secrets) != len(*sent)-1 {
				t.Errorf("the document is %+v, want the %d stored", doc, len(*sent)-1)
			}
			noLeak(t, togetherUser, out, errOut)
		})
	}
}

func TestSecretsSetTogetherPromptsForEachName(t *testing.T) {
	sent := togetherFixture(t, "")
	f := newTTY(t)
	cmd := NewRootCmd()
	var out bytes.Buffer
	cmd.SetIn(f.tty)
	cmd.SetOut(&out)
	cmd.SetErr(f.tty)
	cmd.SetArgs([]string{"secrets", "set", "registry-username", "registry-password"})
	done := make(chan error, 1)
	go func() { done <- cmd.Execute() }()
	for _, v := range [][2]string{{"registry-username", togetherUser}, {"registry-password", togetherPass}} {
		for deadline := time.Now().Add(5 * time.Second); !strings.Contains(f.displayed(), "value for "+v[0]); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("no prompt for %s: %q", v[0], f.displayed())
			}
		}
		f.waitEcho(t, false)
		if _, err := f.master.WriteString(v[1] + "\n"); err != nil {
			t.Fatal(err)
		}
	}
	if err := <-done; err != nil {
		t.Fatalf("%v (%s)", err, f.displayed())
	}
	wantTogether(t, *sent)
	noLeak(t, togetherUser, out.String(), f.displayed())
	noLeak(t, togetherPass, out.String(), f.displayed())
}
