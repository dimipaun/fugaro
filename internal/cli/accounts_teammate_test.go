package cli

//fugaro:labels accounts

// A teammate has no local config: the commands that keep their own token select
// the project as `fugaro run` does (docs/issue-6668, D5060), so what these tests
// hold is where the person's token goes, and that nothing goes anywhere else.

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/api/googleapi"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/intake"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/routing"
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
	edit   *[]editSeen
	intake *[]intakeSeen
	rm     *[]string
}

func (c teammateCalls) none(t *testing.T) {
	t.Helper()
	if len(*c.pool)+len(*c.edit)+len(*c.intake)+len(*c.rm) != 0 {
		t.Errorf("a service was called: pool %v, edit %v, intake %v, rm %v", *c.pool, *c.edit, *c.intake, *c.rm)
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
		edit: fakePersonalPoolEdit(t),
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
	edits, intakes, rms := 1, 0, 0
	switch name {
	case "accounts add":
		intakes = 1
	case "accounts pool rm":
		edits, rms = 0, 1
	}
	if len(*c.pool) != 0 || len(*c.edit) != edits || len(*c.intake) != intakes || len(*c.rm) != rms {
		t.Fatalf("calls: pool %v, edit %v, intake %v, rm %v; want 0, %d, %d, %d", *c.pool, *c.edit, *c.intake, *c.rm, edits, intakes, rms)
	}
	for _, p := range *c.edit {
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
			if err == nil || !strings.Contains(err.Error(), "run `fugaro project join <gcp-project>`") {
				t.Errorf("err = %v", err)
			}
			calls.none(t)
		})
	}
}

// forbidTheBucket answers every open of the runs bucket with a 403.
func forbidTheBucket() {
	sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) {
		return nil, &googleapi.Error{Code: http.StatusForbidden}
	}
}

// A refused read of aurora's bucket ends the command: it never goes on to
// borealis, the one project this machine has a config for.
func TestTeammateRefusedTheBucketCallsNoService(t *testing.T) {
	for name, args := range teammateCommands {
		t.Run(name, func(t *testing.T) {
			_, calls := teammateRig(t, fenceOwnAddress, false)
			writeProject(t, "borealis", "other-proj")
			forbidTheBucket()
			_, _, err := executeStdin(t, addToken()+"\n", args...)
			if err == nil || !strings.Contains(err.Error(), "no access to gs://fugaro-runs-proj-1234") {
				t.Errorf("err = %v, want the bucket's refusal", err)
			}
			calls.none(t)
		})
	}
}

// fakeListAt records the address each list of the caller's own pools went to.
func fakeListAt(t *testing.T) *[]string {
	t.Helper()
	seen := &[]string{}
	prev := accountsPoolPersonalListDo
	accountsPoolPersonalListDo = func(_ context.Context, url string) ([]credsvc.PersonalPoolRecord, error) {
		*seen = append(*seen, url)
		return []credsvc.PersonalPoolRecord{minePool()}, nil
	}
	t.Cleanup(func() { accountsPoolPersonalListDo = prev })
	return seen
}

// The project document carries the shared pools and the legacy file never does,
// so the list says which it has and never that none are defined (D5062).
func TestTeammateListsTheirOwnPools(t *testing.T) {
	for _, file := range []string{"legacy file", "project document"} {
		for _, asJSON := range []bool{false, true} {
			name := file + "/table"
			args := []string{"accounts", "pool", "ls"}
			if asJSON {
				name, args = file+"/json", append(args, "--json")
			}
			t.Run(name, func(t *testing.T) {
				doc := file == "project document"
				pkg, err := os.Getwd()
				if err != nil {
					t.Fatal(err)
				}
				f, _ := teammateRig(t, fenceOwnAddress, doc)
				if doc {
					path := filepath.Join(strings.TrimPrefix(f.bucket, "file://"), filepath.FromSlash(infra.ProjectConfigObject))
					raw, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, append(raw, accountsPoolCredentials+accountsPoolLsPools...), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				sm, fetch := gcpfake.NewSecrets(t), sharedFetch
				seedProxyBundle(t, sm, []byte(config.ClaudeOAuthToken+"-oauth-one: "+credsValue(t, "one")+"\n"))
				sharedFetch = func(ctx context.Context, getenv func(string) string, now time.Time, name, gcp string) (*localcfg.Config, string, error) {
					c, note, err := fetch(ctx, getenv, now, name, gcp)
					if err == nil {
						c.Endpoints.SecretManager = sm.URL + "/"
					}
					return c, note, err
				}
				listed := fakeListAt(t)

				out, errOut, err := execute(t, args...)
				if err != nil {
					t.Fatalf("%v: %v\n%s%s", args, err, out, errOut)
				}
				if len(*listed) != 1 || (*listed)[0] != fenceOwnAddress {
					t.Errorf("own pools were read at %v, want %s once", *listed, fenceOwnAddress)
				}
				line := out
				if asJSON {
					line = errOut
					t.Chdir(pkg) // the schema is read relative to the package
					poolLsMatchesTheSchema(t, out)
					var got routing.PoolListDoc
					if err := json.Unmarshal([]byte(out), &got); err != nil {
						t.Fatalf("not a document: %v\n%s", err, out)
					}
					shared := 0
					if doc {
						shared = 2
					}
					if got.Project != "aurora" || len(got.Pools) != shared || len(got.PersonalPools) != 1 || got.PersonalPools[0].Name != "mine" {
						t.Errorf("want aurora with %d shared pools and mine:\n%s", shared, out)
					}
				} else {
					if !strings.Contains(out, "pools for project aurora\n") || !strings.Contains(out, "one, two") {
						t.Errorf("want aurora, not offline, and the caller's own pool:\n%s", out)
					}
					if strings.Contains(out, "oauth-one, oauth-two") != doc {
						t.Errorf("shared pools listed = %v, want %v:\n%s", !doc, doc, out)
					}
				}
				if strings.Contains(line, publishedNoPools) == doc || strings.Contains(out+errOut, "shared pools: none") {
					t.Errorf("the no-shared-pools line is wrong for the %s:\n%s", file, line)
				}
			})
		}
	}
}

// A read that failed is an error, never an empty list, and never another
// project's pools.
func TestPoolLsSaysAFailedSharedRead(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T) []string{
		"in the checkout": func(*testing.T) []string { return nil },
		"--project outside one": func(t *testing.T) []string {
			t.Chdir(t.TempDir())
			return []string{"--project", "aurora", "--gcp-project", "proj-1234"}
		},
		"FUGARO_PROJECT outside one": func(t *testing.T) []string {
			t.Chdir(t.TempDir())
			t.Setenv("FUGARO_PROJECT", "aurora")
			return []string{"--gcp-project", "proj-1234"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			teammateRig(t, fenceOwnAddress, false)
			writeProject(t, "borealis", "other-proj")
			forbidTheBucket()
			listed := fakeListAt(t)
			out, _, err := execute(t, append([]string{"accounts", "pool", "ls"}, setup(t)...)...)
			if err == nil || !strings.Contains(err.Error(), "no access to gs://fugaro-runs-proj-1234") {
				t.Errorf("err = %v, want the bucket's refusal", err)
			}
			if out != "" || len(*listed) != 0 {
				t.Errorf("a list was printed or read (%v):\n%s", *listed, out)
			}
		})
	}
}

func TestTeammatePoolLsRefusesATamperedAddress(t *testing.T) {
	teammateRig(t, fenceForgedAddress, false)
	listed := fakeListAt(t)
	_, _, err := execute(t, "accounts", "pool", "ls")
	if err == nil || !strings.Contains(err.Error(), "not this installation's own credentials service") {
		t.Errorf("err = %v, want the address fence's refusal", err)
	}
	if len(*listed) != 0 {
		t.Errorf("own pools were read at %v", *listed)
	}
}

// joinedAurora is a teammate outside any checkout whose default is beta and who
// joined aurora: a token stored in beta would be served to beta's runs.
func joinedAurora(t *testing.T) teammateCalls {
	t.Helper()
	_, calls := teammateRig(t, fenceOwnAddress, false)
	t.Chdir(t.TempDir())
	writeProject(t, "beta", "beta-proj")
	if err := localcfg.WriteDefaultProject(os.Getenv, "beta"); err != nil {
		t.Fatal(err)
	}
	if err := localcfg.SaveJoined(os.Getenv, "aurora", "proj-1234"); err != nil {
		t.Fatal(err)
	}
	return calls
}

func TestAccountsAddStoresInTheNamedProject(t *testing.T) {
	calls := joinedAurora(t)
	out, errOut, err := executeStdin(t, addToken()+"\n", "accounts", "add", "two", "--project", "aurora")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	calls.reachedAurora(t, "accounts add", teammateLegacyIntake)
}

func TestAccountsAddRetryNamesTheProject(t *testing.T) {
	joinedAurora(t)
	prev := accountsPoolPersonalEditDo
	accountsPoolPersonalEditDo = func(context.Context, string, credsvc.PersonalPoolEditRequest) (credsvc.PersonalPoolEditAnswer, error) {
		return credsvc.PersonalPoolEditAnswer{}, userErr("the credentials service cannot edit a pool yet (404): run `fugaro update`")
	}
	t.Cleanup(func() { accountsPoolPersonalEditDo = prev })
	_, _, err := executeStdin(t, addToken()+"\n", "accounts", "add", "two", "--pool", "team", "--project", "aurora")
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want the edit's refusal", err)
	}
	for _, w := range []string{"`fugaro accounts add two --pool team --project aurora`", "`fugaro update --project aurora`"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("the error lacks %s: %v", w, err)
		}
	}
	if strings.Contains(err.Error(), "pool add") {
		t.Errorf("the error names a command with no --project: %v", err)
	}
}

func TestAccountsAddSharedTakesTheProject(t *testing.T) {
	rig := accountsAddFixture(t, accountsAddLocal)
	accountsAddCheckout(t, "acme/app")
	beta := writeProject(t, "beta", "beta-proj")
	if err := localcfg.WriteDefaultProject(os.Getenv, "beta"); err != nil {
		t.Fatal(err)
	}
	aurora := writeProject(t, "aurora", "proj-1234")
	if err := os.WriteFile(aurora, []byte(readFileString(t, rig)), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUGARO_CONFIG", "")
	before := readFileString(t, beta)
	ownerAtTheTerminal(t)

	out, errOut, err := executeStdin(t, addToken()+"\n", "accounts", "add", "two", "--shared", "--project", "aurora")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if !strings.Contains(readFileString(t, aurora), "two") || readFileString(t, beta) != before {
		t.Errorf("aurora's file alone was to be written:\n%s", out)
	}
	// The read-back and the last line are aurora's too.
	for _, w := range []string{"may use: default, legacy, two", "fugaro run --project aurora --pool"} {
		if !strings.Contains(out, w) {
			t.Errorf("the answer lacks %q:\n%s", w, out)
		}
	}
}

func TestAccountsAddSharedRefusesAnotherProjectsCheckout(t *testing.T) {
	for _, project := range []string{"beta", "aurora"} {
		t.Run("checkout of "+project, func(t *testing.T) {
			rig := newAddRigWith(t, accountsAddLocal)
			aurora := writeProject(t, "aurora", "proj-1234")
			if err := os.WriteFile(aurora, []byte(readFileString(t, rig.cfg)), 0o600); err != nil {
				t.Fatal(err)
			}
			beta := writeProject(t, "beta", "beta-proj")
			t.Setenv("FUGARO_CONFIG", "")
			t.Chdir(gitCheckout(t, filepath.Join(t.TempDir(), "app"), "version: 1\nproject: "+project+"\n"))
			ownerAtTheTerminal(t)
			before := []string{readFileString(t, aurora), readFileString(t, beta)}
			calls := len(rig.db.Credentials())

			stdin := strings.NewReader(addToken() + "\n")
			cmd := NewRootCmd()
			var out bytes.Buffer
			cmd.SetIn(stdin)
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs([]string{"accounts", "add", "two", "--shared", "--project", "aurora"})
			err := cmd.Execute()

			if project == "aurora" {
				if err != nil || readFileString(t, aurora) == before[0] {
					t.Fatalf("the checkout's own project was not written: %v\n%s", err, out.String())
				}
				return
			}
			if err == nil || ExitCode(err) != ExitUserError || err.Error() != "this checkout belongs to project beta; --project says aurora" {
				t.Fatalf("err = %v, want the checkout's refusal\n%s", err, out.String())
			}
			if readFileString(t, aurora) != before[0] || readFileString(t, beta) != before[1] {
				t.Error("a project config was written")
			}
			if n := len(rig.db.Credentials()) - calls; n != 0 {
				t.Errorf("%d database requests", n)
			}
			if stdin.Len() != int(stdin.Size()) {
				t.Error("the token was read")
			}
		})
	}
}
