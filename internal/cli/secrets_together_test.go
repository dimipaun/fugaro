//go:build darwin || linux

package cli

//fugaro:labels secrets

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/credsvc"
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
		"a huge first value":   {two, strings.Repeat("x", 3*maxSecretBytes) + "\n" + togetherPass + "\n", "registry-username: the value is over"},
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
			if len(err.Error()) > 140 || strings.Contains(err.Error(), "the intake is away") || !strings.Contains(errOut, "the intake is away") {
				t.Errorf("the cause belongs on the step's line and not on the last one: %v\n%s", err, errOut)
			}
			noLeak(t, togetherUser, out, errOut)
		})
	}
}

// togetherIntake is a real HTTP intake behind the fixture's own address, and
// counts the sign-ins its calls made.
func togetherIntake(t *testing.T, h http.HandlerFunc) *int {
	t.Helper()
	togetherFixture(t, "")
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	signIns := new(int)
	prev := secretsIntakeIdentity
	t.Cleanup(func() { secretsIntakeIdentity = prev })
	secretsIntakeIdentity = func(context.Context, string, string) (personMint, error) {
		*signIns++
		return personMint{Token: fakeLauncherToken}, nil
	}
	secretsIntakeDo = func(ctx context.Context, _ string, c secretsIntakeCall) error {
		return secretsIntakeOver(ctx, srv.URL, c)
	}
	return signIns
}

func TestSecretsSetTogetherSignsInOnce(t *testing.T) {
	signIns := togetherIntake(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(intake.SecretAnswer{ID: "x", Version: "4"})
	})
	if _, errOut, err := executeStdin(t, togetherUser+"\n"+togetherPass+"\n", "secrets", "set", "registry-username", "registry-password"); err != nil {
		t.Fatalf("%v (%s)", err, errOut)
	}
	if *signIns != 1 {
		t.Errorf("%d sign-ins for two stores, want one", *signIns)
	}
}

func TestSecretsSetTogetherSaysAnUnansweredStoreMayHaveLanded(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"no answer":       func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"a gateway error": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusGatewayTimeout) },
		// The intake answers this when its audit line fails after the version was added.
		"an unrecorded store": func(w http.ResponseWriter, _ *http.Request) {
			credsvc.WriteWireError(w, credsvc.StatusUnavailable, credsvc.WireError{Error: intake.ErrorStateUnavailable, Message: "lost " + togetherUser})
		},
	} {
		t.Run(name, func(t *testing.T) {
			togetherIntake(t, h)
			_, _, err := executeStdin(t, togetherUser+"\n"+togetherPass+"\n", "secrets", "set", "registry-username", "registry-password")
			const want = "stored: none; maybe stored: registry-username; not tried: registry-password; run the same command again"
			if err == nil || err.Error() != want || ExitCode(err) != ExitRemoteError {
				t.Errorf("err = %v (exit %d), want %q and exit %d", err, ExitCode(err), want, ExitRemoteError)
			}
		})
	}
}

func TestSecretsSetTogetherSaysAFailedConnectionStoredNothing(t *testing.T) {
	togetherIntake(t, nil)
	gone := httptest.NewServer(nil)
	gone.Close()
	secretsIntakeDo = func(ctx context.Context, _ string, c secretsIntakeCall) error {
		return secretsIntakeOver(ctx, gone.URL, c)
	}
	_, _, err := executeStdin(t, togetherUser+"\n"+togetherPass+"\n", "secrets", "set", "registry-username", "registry-password")
	const want = "stored: none; failed: registry-username; not tried: registry-password; run the same command again"
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func TestSecretsSetTogetherSignsInAgainNearExpiry(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	old := personMintNow
	personMintNow = func() time.Time { return now }
	t.Cleanup(func() { personMintNow = old })
	var presented []string
	togetherIntake(t, func(w http.ResponseWriter, r *http.Request) {
		presented = append(presented, r.Header.Get(credsvc.HeaderPersonIdentity))
		now = now.Add(time.Hour)
		_ = json.NewEncoder(w).Encode(intake.SecretAnswer{ID: "x", Version: "4"})
	})
	secretsIntakeIdentity = func(context.Context, string, string) (personMint, error) {
		return personMint{Token: personJWTFixture(t, now.Add(time.Hour))}, nil
	}
	if _, errOut, err := executeStdin(t, togetherUser+"\n"+togetherPass+"\n", "secrets", "set", "registry-username", "registry-password"); err != nil {
		t.Fatalf("%v (%s)", err, errOut)
	}
	if len(presented) != 2 || presented[0] == presented[1] {
		t.Errorf("the second store presented an expired sign-in (%d calls)", len(presented))
	}
}

// A sign-in the service refuses is presented once: the next store presents the
// one that worked, and where neither does nothing more is tried.
func TestSecretsSetTogetherPresentsARefusedSignInOnce(t *testing.T) {
	for name, tc := range map[string]struct {
		accepted string
		calls    []string
		want     string
	}{
		"the second works": {gcloudTokenFixture, []string{adcTokenFixture, gcloudTokenFixture, gcloudTokenFixture}, ""},
		"neither works":    {"", []string{adcTokenFixture, gcloudTokenFixture}, "stored: none; failed: registry-username; not tried: registry-password; run the same command again"},
	} {
		t.Run(name, func(t *testing.T) {
			var calls []string
			togetherIntake(t, func(w http.ResponseWriter, r *http.Request) {
				tok := r.Header.Get(credsvc.HeaderPersonIdentity)
				calls = append(calls, tok)
				if tok != tc.accepted {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				_ = json.NewEncoder(w).Encode(intake.SecretAnswer{ID: "x", Version: "4"})
			})
			secretsIntakeIdentity = func(context.Context, string, string) (personMint, error) {
				return personMint{Token: adcTokenFixture, Gcloud: func(context.Context) (string, error) { return gcloudTokenFixture, nil }}, nil
			}
			_, _, err := executeStdin(t, togetherUser+"\n"+togetherPass+"\n", "secrets", "set", "registry-username", "registry-password")
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != tc.want {
				t.Errorf("err = %q, want %q", got, tc.want)
			}
			if !slices.Equal(calls, tc.calls) {
				t.Errorf("the intake was presented %q, want %q", calls, tc.calls)
			}
		})
	}
}

// Every command that stores through the intake: a value the answer repeats is
// printed by none of its lines, its document or its error.
func TestIntakeStoreNeverPrintsAnEchoedValue(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte(togetherUser))
	for name, h := range map[string]http.HandlerFunc{
		"refused": func(w http.ResponseWriter, _ *http.Request) {
			credsvc.WriteWireError(w, http.StatusBadRequest, credsvc.WireError{Error: intake.ErrorRequestRefused, Message: "refused " + togetherUser + " " + encoded})
		},
		"unavailable": func(w http.ResponseWriter, _ *http.Request) {
			credsvc.WriteWireError(w, credsvc.StatusUnavailable, credsvc.WireError{Error: intake.ErrorStateUnavailable, Message: "lost " + togetherUser})
		},
		"stored": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(intake.SecretAnswer{ID: "in-" + togetherUser, Version: encoded})
		},
	} {
		for _, args := range [][]string{{"secrets", "set", "registry-username"}, {"secrets", "user", "set", "registry-username"}} {
			for _, mode := range [][]string{nil, {"--json"}} {
				t.Run(name+" "+strings.Join(append(args[1:len(args):len(args)], mode...), " "), func(t *testing.T) {
					togetherIntake(t, h)
					out, errOut, err := executeStdin(t, togetherUser+"\n", append(args[:len(args):len(args)], mode...)...)
					if (err == nil) != (name == "stored") {
						t.Fatalf("err = %v", err)
					}
					texts := []string{out, errOut}
					if err != nil {
						texts = append(texts, err.Error())
					}
					if !strings.Contains(strings.Join(texts, ""), "[REDACTED]") {
						t.Errorf("the echo reached no text, so this proves nothing: %q", texts)
					}
					noLeak(t, togetherUser, texts...)
				})
			}
		}
	}
}

// A login's value is often a word of its own container's name, which must be
// printed whole.
func TestIntakeStoreKeepsTheContainersName(t *testing.T) {
	const id = secretname.ProjectPrefix + "registry-username"
	togetherIntake(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(intake.SecretAnswer{ID: id, Version: "4"})
	})
	out, errOut, err := executeStdin(t, "registry\n", "secrets", "set", "registry-username", "--json")
	if err != nil || !strings.Contains(out, `"secret": "`+id+`"`) {
		t.Errorf("the document lost the container's name: %v %q (%s)", err, out, errOut)
	}
}

// An owner in the container's name that is the value itself is an echo.
func TestIntakeStoreRedactsAValueEchoedAsTheOwner(t *testing.T) {
	const digits = "123456789012345678901"
	togetherIntake(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(intake.SecretAnswer{ID: secretname.UserPrefix + digits + "_registry-username", Version: "4"})
	})
	out, errOut, err := executeStdin(t, digits+"\n", "secrets", "set", "registry-username", "--json")
	if err != nil || !strings.Contains(out, "[REDACTED]") {
		t.Fatalf("%v: %q (%s)", err, out, errOut)
	}
	noLeak(t, digits, out, errOut)
}

// A sign-in accepted once and refused later is presented to no store after that.
func TestIntakeSignInRefusedLaterIsNotPresentedAgain(t *testing.T) {
	prev := secretsIntakeIdentity
	t.Cleanup(func() { secretsIntakeIdentity = prev })
	secretsIntakeIdentity = func(context.Context, string, string) (personMint, error) {
		return personMint{Token: adcTokenFixture, Gcloud: func(context.Context) (string, error) { return gcloudTokenFixture, nil }}, nil
	}
	ctx := withOneIntakeSignIn(t.Context())
	if _, err := intakeSignIn(ctx, "", ""); err != nil { // accepted, so its Gcloud is never asked
		t.Fatal(err)
	}
	second, err := intakeSignIn(ctx, "", "")
	if err != nil || second.Token != adcTokenFixture {
		t.Fatalf("second = %q, %v", second.Token, err)
	}
	if _, err := second.Gcloud(ctx); err != nil { // refused
		t.Fatal(err)
	}
	if third, err := intakeSignIn(ctx, "", ""); err != nil || third.Token != gcloudTokenFixture {
		t.Errorf("the third store presents %q (%v), want the sign-in that worked", third.Token, err)
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("stdout is closed") }

func TestSecretsSetTogetherTellsTheStoresFailureOverTheDocuments(t *testing.T) {
	togetherFixture(t, "registry-password")
	cmd := NewRootCmd()
	cmd.SetIn(strings.NewReader(togetherUser + "\n" + togetherPass + "\n"))
	cmd.SetOut(brokenWriter{})
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"secrets", "set", "registry-username", "registry-password", "--json"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "failed: registry-password") {
		t.Errorf("err = %v, want the store's failure", err)
	}
}

// Every flag of the command that several names do not take is refused, one
// added later included.
func TestSecretsSetTogetherRefusesEveryOtherFlag(t *testing.T) {
	taken := []string{"config", "project", "gcp-project", "region", "project-wide", "json"}
	set := func() *cobra.Command {
		cmd := newSecretsSetCmd()
		cmd.Flags().String("added-later", "", "")
		return cmd
	}
	set().Flags().VisitAll(func(f *pflag.Flag) {
		cmd := set()
		if err := cmd.Flags().Set(f.Name, map[string]string{"bool": "true", "int": "1"}[f.Value.Type()]); err != nil {
			t.Fatal(err)
		}
		err := refuseTogetherFlags(cmd)
		if slices.Contains(taken, f.Name) {
			if err != nil {
				t.Errorf("--%s is refused: %v", f.Name, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "--"+f.Name+" ") {
			t.Errorf("--%s with several names: %v, want a refusal naming it", f.Name, err)
		}
	})
}

// An intake that answers with the values it was sent is the worst case: none
// reaches the screen, the document, the error or the log.
func TestSecretsSetTogetherPrintsNoValue(t *testing.T) {
	for _, mode := range [][]string{nil, {"--json"}, {"--verbose"}} {
		t.Run("mode"+strings.Join(mode, ""), func(t *testing.T) {
			togetherFixture(t, "")
			state := t.TempDir()
			t.Setenv("XDG_STATE_HOME", state)
			secretsIntakeDo = func(_ context.Context, _ string, c secretsIntakeCall) error {
				req := c.Body.(intake.CreateRequest)
				if req.Name == "registry-password" {
					return remote(errors.New("refused " + togetherUser + " " + togetherPass + " " + req.Value))
				}
				*c.Out.(*intake.SecretAnswer) = intake.SecretAnswer{ID: "x", Version: "4"}
				return nil
			}
			out, errOut, err := executeStdin(t, togetherUser+"\n"+togetherPass+"\n",
				append([]string{"secrets", "set", "registry-username", "registry-password"}, mode...)...)
			if err == nil || !strings.Contains(err.Error(), "failed: registry-password") {
				t.Fatalf("err = %v, want the store's failure", err)
			}
			texts := []string{out, errOut, err.Error()}
			logs := 0
			if err := filepath.WalkDir(state, func(p string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				b, err := os.ReadFile(p)
				texts, logs = append(texts, string(b)), logs+1
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if logs == 0 || !strings.Contains(strings.Join(texts[3:], ""), "refused") {
				t.Errorf("the log does not hold the failure, so it proves nothing (%d files)", logs)
			}
			noLeak(t, togetherUser, texts...)
			noLeak(t, togetherPass, texts...)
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
