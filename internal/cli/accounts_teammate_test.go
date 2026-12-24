package cli

//fugaro:labels accounts

// A teammate has no local config: the commands that keep their own token select
// the project as `fugaro run` does (docs/issue-6668, D5060), so what these tests
// hold is where the person's token goes, and that nothing goes anywhere else.

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/intake"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

const (
	teammateLegacyIntake = "https://fugaro-intake-123456789012.us-east5.run.app"
	// teammateDocIntake is not the address the credentials service's swaps to,
	// so a test can tell which of the two was used.
	teammateDocIntake = "https://fugaro-intake-abcde-uc.a.run.app"
)

// teammateCalls is every address the three commands sent something to.
type teammateCalls struct {
	pool   *[]poolSeen
	intake *[]intakeSeen
	rm     *[]string
}

func (c teammateCalls) none(t *testing.T) {
	t.Helper()
	if len(*c.pool)+len(*c.intake)+len(*c.rm) != 0 {
		t.Errorf("a service was called: pool %v, intake %v, rm %v", *c.pool, *c.intake, *c.rm)
	}
}

func fakeTeammateCalls(t *testing.T) teammateCalls {
	t.Helper()
	fakePersonalPoolRead(t, "mine", []string{"one"})
	rm := &[]string{}
	prev := accountsPoolPersonalRmDo
	accountsPoolPersonalRmDo = func(_ context.Context, url, _ string) (bool, error) {
		*rm = append(*rm, url)
		return true, nil
	}
	t.Cleanup(func() { accountsPoolPersonalRmDo = prev })
	return teammateCalls{
		pool: fakePersonalPool(t, credsvc.PersonalPoolRecord{}),
		intake: fakeIntakeCalls(t, func(c secretsIntakeCall) {
			if a, ok := c.Out.(*intake.SecretAnswer); ok {
				*a = intake.SecretAnswer{ID: "fugaro_u_102938475610293847561_two", Version: "1"}
			}
		}),
		rm: rm,
	}
}

// teammateRig is a machine with no local config in a checkout of aurora, whose
// published config names the credentials service at named; the installation's own
// is fenceOwnAddress. With doc, the project document is published too.
func teammateRig(t *testing.T, named string, doc bool) (*cloudFixture, teammateCalls) {
	t.Helper()
	published := auroraShared() + "credentials_service:\n    url: " + named + "\n"
	f := sharedEnd2EndWith(t, published)
	if doc {
		published += "intake:\n    url: " + teammateDocIntake + "\n"
		path := filepath.Join(strings.TrimPrefix(f.bucket, "file://"), filepath.FromSlash(infra.ProjectConfigObject))
		if err := os.WriteFile(path, []byte(published), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f.run.AddServiceURI(infra.CredentialsServiceName, fenceOwnAddress)
	base, err := url.Parse(f.budget.DB.URL)
	if err != nil {
		t.Fatal(err)
	}
	budgetTransport = carryToFake{base: base, rt: http.DefaultTransport}
	t.Cleanup(func() { budgetTransport = nil })
	t.Chdir(gitCheckout(t, filepath.Join(f.dir, "app"), "version: 1\nproject: aurora\ngcp_project: proj-1234\n"))
	return f, fakeTeammateCalls(t)
}

var teammateCommands = map[string][]string{
	"accounts add":      {"accounts", "add", "two"},
	"accounts pool add": {"accounts", "pool", "add", "mine", "two"},
	"accounts pool rm":  {"accounts", "pool", "rm", "mine"},
}

// reachedAurora asserts the command called aurora's own services and no other.
func (c teammateCalls) reachedAurora(t *testing.T, name, intakeURL string) {
	t.Helper()
	pools, intakes, rms := 1, 0, 0
	switch name {
	case "accounts add":
		intakes = 1
	case "accounts pool rm":
		pools, rms = 0, 1
	}
	if len(*c.pool) != pools || len(*c.intake) != intakes || len(*c.rm) != rms {
		t.Fatalf("calls: pool %v, intake %v, rm %v; want %d, %d, %d", *c.pool, *c.intake, *c.rm, pools, intakes, rms)
	}
	for _, p := range *c.pool {
		if p.URL != fenceOwnAddress {
			t.Errorf("the pool was recorded at %s, want %s", p.URL, fenceOwnAddress)
		}
	}
	for _, i := range *c.intake {
		if i.URL != intakeURL {
			t.Errorf("the token was stored at %s, want %s", i.URL, intakeURL)
		}
	}
	for _, u := range *c.rm {
		if u != fenceOwnAddress {
			t.Errorf("the pool was removed at %s, want %s", u, fenceOwnAddress)
		}
	}
}

func TestTeammateStoresTheirOwnToken(t *testing.T) {
	for file, want := range map[string]string{"legacy file": teammateLegacyIntake, "project document": teammateDocIntake} {
		for name, args := range teammateCommands {
			t.Run(name+"/"+file, func(t *testing.T) {
				_, calls := teammateRig(t, fenceOwnAddress, file == "project document")
				out, errOut, err := executeStdin(t, addToken()+"\n", args...)
				if err != nil {
					t.Fatalf("%v: %v\n%s%s", args, err, out, errOut)
				}
				calls.reachedAurora(t, name, want)
				if strings.Contains(out+errOut, addToken()) {
					t.Error("the token was printed")
				}
				if projects, _ := localcfg.Projects(os.Getenv); len(projects) != 0 {
					t.Errorf("a local config was written: %v", projects)
				}
			})
		}
	}
}

// With borealis alone configured on the machine, a command in aurora's checkout
// acts on aurora: a token stored in borealis would be served to its runs.
func TestPersonalAddFollowsTheCheckout(t *testing.T) {
	for name, args := range teammateCommands {
		t.Run(name, func(t *testing.T) {
			_, calls := teammateRig(t, fenceOwnAddress, false)
			path := writeProject(t, "borealis", "other-proj")
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			raw = append(raw, "credentials_service:\n  url: "+fenceForgedAddress+"\n"...)
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			if out, errOut, err := executeStdin(t, addToken()+"\n", args...); err != nil {
				t.Fatalf("%v: %v\n%s%s", args, err, out, errOut)
			}
			calls.reachedAurora(t, name, teammateLegacyIntake)
		})
	}
}

func TestTeammateAgentSessionFetchesNothing(t *testing.T) {
	for _, env := range []string{"CLAUDECODE", "FUGARO_RUN"} {
		for name, args := range teammateCommands {
			t.Run(name+"/"+env, func(t *testing.T) {
				_, calls := teammateRig(t, fenceOwnAddress, false)
				t.Setenv(env, "1")
				sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) {
					t.Error("the runs bucket was opened")
					return nil, os.ErrPermission
				}
				if _, _, err := executeStdin(t, addToken()+"\n", args...); err == nil || !strings.Contains(err.Error(), "nothing was ") {
					t.Errorf("err = %v, want the session's refusal", err)
				}
				calls.none(t)
			})
		}
	}
}

func TestTeammateTamperedAddressIsRefused(t *testing.T) {
	for name, args := range teammateCommands {
		t.Run(name, func(t *testing.T) {
			_, calls := teammateRig(t, fenceForgedAddress, false)
			_, _, err := executeStdin(t, addToken()+"\n", args...)
			if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "not this installation's own credentials service") {
				t.Errorf("err = %v, want the address fence's refusal", err)
			}
			calls.none(t)
		})
	}
}

// A teammate's role grants no run.services.get, so the check is one note and the
// command goes on (F7).
func TestTeammateWhoCannotReadTheServiceGetsANote(t *testing.T) {
	for name, args := range teammateCommands {
		t.Run(name, func(t *testing.T) {
			_, calls := teammateRig(t, fenceOwnAddress, false)
			forbidden, fetch := fenceAPIServer(t, http.StatusForbidden, "Permission denied."), sharedFetch
			sharedFetch = func(ctx context.Context, getenv func(string) string, now time.Time, name, gcp string) (*localcfg.Config, string, error) {
				c, note, err := fetch(ctx, getenv, now, name, gcp)
				if err == nil {
					c.Endpoints.Run = forbidden
				}
				return c, note, err
			}
			_, errOut, err := executeStdin(t, addToken()+"\n", args...)
			if err != nil {
				t.Fatalf("%v: %v\n%s", args, err, errOut)
			}
			if n := strings.Count(errOut, "could not be read, so the address"); n != 1 {
				t.Errorf("%d notes, want one:\n%s", n, errOut)
			}
			calls.reachedAurora(t, name, teammateLegacyIntake)
		})
	}
}

// --shared writes the local config, so it still needs one and never fetches the
// published one.
func TestTeammateSharedStillNeedsALocalConfig(t *testing.T) {
	for name, args := range map[string][]string{
		"accounts add":      {"accounts", "add", "two", "--shared"},
		"accounts pool add": {"accounts", "pool", "add", "team", "two", "--shared"},
		"accounts pool rm":  {"accounts", "pool", "rm", "team", "--shared"},
	} {
		t.Run(name, func(t *testing.T) {
			_, calls := teammateRig(t, fenceOwnAddress, false)
			sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) {
				t.Error("the runs bucket was opened")
				return nil, os.ErrPermission
			}
			_, _, err := executeStdin(t, addToken()+"\n", args...)
			if err == nil || !strings.Contains(err.Error(), "no project config; see `fugaro setup --config-only`") {
				t.Errorf("err = %v, want today's refusal", err)
			}
			calls.none(t)
		})
	}
}

func TestTeammateOutsideACheckoutIsToldWhereToRunIt(t *testing.T) {
	for name, args := range teammateCommands {
		t.Run(name, func(t *testing.T) {
			_, calls := teammateRig(t, fenceOwnAddress, false)
			t.Chdir(t.TempDir())
			_, _, err := executeStdin(t, addToken()+"\n", args...)
			if err == nil || !strings.Contains(err.Error(), "run this in a checkout whose fugaro.yaml has `gcp_project:`") {
				t.Errorf("err = %v", err)
			}
			calls.none(t)
		})
	}
}
