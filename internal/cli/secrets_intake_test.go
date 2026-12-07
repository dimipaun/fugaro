package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/intake"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/secretname"
)

// The fixture's installation: a credentials service URL in the shape Cloud Run
// serves one (localcfg holds the block to that shape), and the intake's own
// address, which is the same host with the service's leading label swapped.
// Neither is a credential: both are a deployment's published addresses.
const (
	intakeTestCredentialsURL = "https://fugaro-credentials-abcde-uc.a.run.app"
	intakeTestIntakeURL      = "https://fugaro-intake-abcde-uc.a.run.app"
)

// intakeTestValue is the value the value-handling tests type at stdin. It is
// spelled as what it is, a fake, for the reason run_slip_test.go's fake
// launcher token is: no test in this tree carries a secret-shaped literal.
const intakeTestValue = "fake-intake-value-not-a-credential"

// intakeFixture writes the project config the intake commands read: one
// installation whose credentials service is deployed.
func intakeFixture(t *testing.T) {
	t.Helper()
	path := isolateProjects(t, t.TempDir())
	cfg := "version: 1\nname: aurora\ngcp_project: proj-1234\nregion: us-east5\nruns_bucket: fugaro-runs-proj-1234\n" +
		"credentials_service:\n  url: " + intakeTestCredentialsURL + "\n"
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUGARO_CONFIG", path)
}

// intakeSeen is one call the commands made, as the fake below recorded it.
type intakeSeen struct {
	URL  string
	Call secretsIntakeCall
}

// fakeIntake replaces the one seam every intake call goes through with one that
// records the calls and answers through reply. No test reaches a service, and
// the recording is what a test judges the client by.
func fakeIntakeCalls(t *testing.T, reply func(c secretsIntakeCall)) *[]intakeSeen {
	t.Helper()
	seen := &[]intakeSeen{}
	prev := secretsIntakeDo
	secretsIntakeDo = func(_ context.Context, url string, c secretsIntakeCall) error {
		*seen = append(*seen, intakeSeen{URL: url, Call: c})
		if reply != nil {
			reply(c)
		}
		return nil
	}
	t.Cleanup(func() { secretsIntakeDo = prev })
	return seen
}

// intakeJSONCase is one of the intake families' --json fixtures
// (report_json_fixtures_test.go): the rig is the installation's own config —
// the credentials service whose address the intake's own is read from — and the
// one seam every call goes through, so the run reaches the document the command
// prints with no service, no token and no value on the wire.
func intakeUserJSONCase(verb, stdin string, reads bool) jsonCase {
	return intakeJSONCase(intake.ScopeUser, verb, stdin, reads)
}

func intakeSharedJSONCase(verb, stdin string, reads bool) jsonCase {
	return intakeJSONCase(intake.ScopeShared, verb, stdin, reads)
}

func intakeJSONCase(scope intake.Scope, verb, stdin string, reads bool) jsonCase {
	argv := []string{"secrets", intakeScopeWord(scope), verb}
	if verb != "ls" {
		argv = append(argv, "github-token")
	}
	return jsonCase{
		stdin: stdin,
		reads: reads,
		run: func(t *testing.T) []string {
			intakeFixture(t)
			fakeIntakeCalls(t, intakeAnswerFor(scope))
			return argv
		},
	}
}

// intakeAnswerFor fills whichever of the intake's three answers the verb asked
// for, the way the route the command called would have: the document is the
// service's own (internal/intake), so what --json prints is what the intake
// would have written.
func intakeAnswerFor(scope intake.Scope) func(c secretsIntakeCall) {
	return func(c secretsIntakeCall) {
		switch out := c.Out.(type) {
		case *intake.SecretAnswer:
			*out = intake.SecretAnswer{ID: intakeTestID(scope), Version: "3", Created: true}
		case *intake.ListAnswer:
			*out = intake.ListAnswer{Secrets: []intake.ListedSecret{
				{ID: intakeTestID(scope), Name: "github-token", Scope: scope, Created: time.Date(2026, 3, 4, 5, 6, 0, 0, time.UTC)},
			}}
		case *intake.DeleteAnswer:
			*out = intake.DeleteAnswer{Deleted: []string{intakeTestID(scope)}}
		}
	}
}

// intakeTestID is the secret ID one scope's grammar builds for the name the
// fixtures store, which is what the intake answers with.
func intakeTestID(scope intake.Scope) string {
	if scope == intake.ScopeShared {
		return secretname.ProjectPrefix + "github-token"
	}
	return secretname.UserPrefix + "1234_github-token"
}

// TestLsPrintsNamesAndDates: `fugaro secrets user ls` and its `shared` twin ask
// the intake for the caller's own prefix and print what a listing is — the
// names and the dates — with no value anywhere, and against the installation's
// intake address rather than anything the caller typed.
func TestLsPrintsNamesAndDates(t *testing.T) {
	intakeFixture(t)
	made := time.Date(2026, 3, 4, 5, 6, 0, 0, time.UTC)
	seen := fakeIntakeCalls(t, func(c secretsIntakeCall) {
		ans, ok := c.Out.(*intake.ListAnswer)
		if !ok {
			t.Fatalf("the list call asks for %T, want the intake's own ListAnswer (the body the route answers with)", c.Out)
		}
		*ans = intake.ListAnswer{Secrets: []intake.ListedSecret{
			{ID: "fugaro_u_1234_github-token", Name: "github-token", Scope: intake.ScopeUser, Created: made},
			{ID: "fugaro_u_1234_npm-token", Name: "npm-token", Scope: intake.ScopeUser, Created: made.Add(time.Hour)},
		}}
	})

	out, _, err := execute(t, "secrets", "user", "ls")
	if err != nil {
		t.Fatalf("secrets user ls: %v\n%s", err, out)
	}
	for _, want := range []string{"NAME", "CREATED", "github-token", "npm-token", "2026-03-04 05:06", "2026-03-04 06:06"} {
		if !strings.Contains(out, want) {
			t.Errorf("the listing does not carry %q:\n%s", want, out)
		}
	}
	if len(*seen) != 1 {
		t.Fatalf("the command made %d calls, want one", len(*seen))
	}
	got := (*seen)[0]
	if got.URL != intakeTestIntakeURL {
		t.Errorf("the listing asked %s, want the installation's intake (%s): the address is the installation's own and never a flag", got.URL, intakeTestIntakeURL)
	}
	if got.Call.Path != intake.ListPath {
		t.Errorf("the listing asked %q, want the intake's list route (%q)", got.Call.Path, intake.ListPath)
	}
	if req, ok := got.Call.Body.(intake.ListRequest); !ok || req.Scope != intake.ScopeUser {
		t.Errorf("the listing sent %#v, want the caller's own scope (%q)", got.Call.Body, intake.ScopeUser)
	}

	// --json is the same answer as a document, and still no value.
	*seen = (*seen)[:0]
	jout, _, err := execute(t, "secrets", "user", "ls", "--json")
	if err != nil {
		t.Fatalf("secrets user ls --json: %v\n%s", err, jout)
	}
	var doc intake.ListAnswer
	if err := json.Unmarshal([]byte(jout), &doc); err != nil {
		t.Fatalf("--json printed %q, want the intake's own listing document: %v", jout, err)
	}
	if len(doc.Secrets) != 2 || doc.Secrets[0].Name != "github-token" || !doc.Secrets[0].Created.Equal(made) {
		t.Errorf("--json printed %+v, want the two names and dates the intake answered", doc)
	}

	// And the shared scope asks for the project's prefix instead.
	*seen = (*seen)[:0]
	if _, _, err := execute(t, "secrets", "shared", "ls"); err != nil {
		t.Fatalf("secrets shared ls: %v", err)
	}
	if len(*seen) != 1 {
		t.Fatalf("secrets shared ls made %d calls, want one", len(*seen))
	}
	if req, ok := (*seen)[0].Call.Body.(intake.ListRequest); !ok || req.Scope != intake.ScopeShared {
		t.Errorf("secrets shared ls sent %#v, want the project-shared scope (%q)", (*seen)[0].Call.Body, intake.ScopeShared)
	}
}

// TestSetRefusedInAgentSession: every intake verb is refused inside a coding
// agent's session and inside a run's own process, before anything is read and
// before the service is reached (F9, F12): a person's own Google ID token is
// what the intake verifies, and an agent holds that person's credentials.
func TestSetRefusedInAgentSession(t *testing.T) {
	for _, tc := range []struct {
		name     string
		env      string
		envValue string
		args     []string
		value    string
	}{
		{"an agent's session stores", "CLAUDECODE", "", []string{"secrets", "user", "set", "github-token"}, intakeTestValue},
		{"an agent's session lists", "CLAUDECODE", "", []string{"secrets", "user", "ls"}, ""},
		{"a run's process stores", "FUGARO_RUN", "", []string{"secrets", "shared", "set", "npm-token"}, intakeTestValue},
		{"a run's process removes", "CLOUD_RUN_JOB", "", []string{"secrets", "shared", "rm", "npm-token"}, ""},
		// The third refusal in the order: with http2debug on, Go prints the
		// request — the caller's own token in its header — to stderr, so the
		// command is refused before the token is minted at all.
		{"Go would print the request", "GODEBUG", "http2debug=2", []string{"secrets", "user", "set", "github-token"}, intakeTestValue},
	} {
		t.Run(tc.name, func(t *testing.T) {
			intakeFixture(t)
			envValue := tc.envValue
			if envValue == "" {
				envValue = "1"
			}
			t.Setenv(tc.env, envValue)
			seen := fakeIntakeCalls(t, nil)

			out, _, err := executeStdin(t, tc.value+"\n", tc.args...)
			if err == nil {
				t.Fatalf("%s was answered with success (%s is set): %s", strings.Join(tc.args, " "), tc.env, out)
			}
			if ExitCode(err) != ExitUserError {
				t.Errorf("exit %d, want %d (a refusal of the session, not a failure): %v", ExitCode(err), ExitUserError, err)
			}
			if !strings.Contains(err.Error(), tc.env) {
				t.Errorf("the refusal does not name the marker that refused it: %v", err)
			}
			if len(*seen) != 0 {
				t.Errorf("%s reached the intake: the refusal is the client's own and it comes first", strings.Join(tc.args, " "))
			}
			if tc.value != "" && strings.Contains(out, tc.value) {
				t.Errorf("the refusal echoed the value: %s", out)
			}
		})
	}
}

// TestValueNeverInArgsOrEnv: the value comes from stdin (or the hidden prompt a
// terminal gets) and from nowhere else — never an argument, never a flag, never
// the environment — and it reaches the intake in the request body, base64 as
// Secret Manager's own payloads are.
func TestValueNeverInArgsOrEnv(t *testing.T) {
	intakeFixture(t)
	seen := fakeIntakeCalls(t, nil)

	// An argument is refused, and the value is in no sentence and no output.
	// The value on stdin is what makes this a pin on the argument guard rather
	// than on an empty read: with the guard gone the run would store what stdin
	// carries, under the name the argument took, and the call below is what
	// says it does not.
	out, errOut, err := executeStdin(t, intakeTestValue+"\n", "secrets", "user", "set", "github-token", intakeTestValue)
	if err == nil {
		t.Fatal("a value passed as an argument was accepted: arguments land in shell history and process lists")
	}
	if len(*seen) != 0 {
		t.Fatalf("a refused invocation reached the intake (%d calls)", len(*seen))
	}
	for _, s := range []string{out, errOut, err.Error()} {
		if strings.Contains(s, intakeTestValue) {
			t.Errorf("the value was echoed back: %q", s)
		}
	}
	if !strings.Contains(err.Error(), "never as an argument") {
		t.Errorf("the refusal does not say what was wrong with the invocation: %v", err)
	}

	// A value-shaped flag: pflag quotes an unknown flag back, which is why the
	// family sets its own flag error (creds_test.go holds fugaro creds to the
	// same case). The value is in no sentence, and nothing is sent.
	out, errOut, err = execute(t, "secrets", "user", "set", "github-token", "--"+intakeTestValue)
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("a value-shaped flag answered %v, want the family's own refusal", err)
	}
	for _, s := range []string{out, errOut, err.Error()} {
		if strings.Contains(s, intakeTestValue) {
			t.Errorf("the value-shaped flag was echoed back: %q", s)
		}
	}
	// The family's own sentence and not the parent's: `secrets` answers an
	// unknown flag with the flags its own verbs take (--repo, --project-wide,
	// --allow-data-to …), which are not this family's.
	if !strings.Contains(err.Error(), "unknown or malformed flag; secrets user commands take --json") {
		t.Errorf("the flag error is not the family's own: %v", err)
	}
	if len(*seen) != 0 {
		t.Errorf("a refused flag still reached the intake (%d calls)", len(*seen))
	}

	// The environment is not a source either: a value sitting in one is not
	// read, and what stdin carries is what the intake is sent.
	const envValue = "fake-environment-value-not-a-credential"
	t.Setenv("FUGARO_SECRET_VALUE", envValue)
	t.Setenv("FUGARO_VALUE", envValue)
	*seen = (*seen)[:0]
	if _, _, err := executeStdin(t, intakeTestValue+"\n", "secrets", "user", "set", "github-token"); err != nil {
		t.Fatalf("storing from stdin: %v", err)
	}
	if len(*seen) != 1 {
		t.Fatalf("the store made %d calls, want one", len(*seen))
	}
	req, ok := (*seen)[0].Call.Body.(intake.CreateRequest)
	if !ok {
		t.Fatalf("the store sent %#v, want the intake's CreateRequest", (*seen)[0].Call.Body)
	}
	if req.Name != "github-token" || req.Scope != intake.ScopeUser {
		t.Errorf("the store sent %+v, want the name the caller typed in their own scope", req)
	}
	if want := base64.StdEncoding.EncodeToString([]byte(intakeTestValue)); req.Value != want {
		t.Errorf("the store sent a value the intake cannot read back from stdin: the body is base64 of what was typed (%t)", req.Value != want)
	}
	if strings.Contains(req.Value, envValue) || req.Value == base64.StdEncoding.EncodeToString([]byte(envValue)) {
		t.Errorf("the store read the value out of the environment: a value comes from stdin and a hidden prompt only")
	}

	// And with nothing on stdin it refuses rather than falling back to the
	// environment, and reaches nothing.
	*seen = (*seen)[:0]
	_, _, err = executeStdin(t, "", "secrets", "user", "set", "github-token")
	if err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("an empty stdin with a value in the environment answered %v, want the empty-value refusal", err)
	}
	if len(*seen) != 0 {
		t.Errorf("the refusal still called the intake: nothing may be stored")
	}
}

// TestTheIntakeFamilyTakesOneLineValues: a value that spans lines is refused,
// and the refusal names the command that stores one rather than a name this
// family writes and the intake refuses again — `github-app-key` is a reserved
// platform kind (R7), so the PEM the old family stores under it has no business
// here, and the set help says so.
func TestTheIntakeFamilyTakesOneLineValues(t *testing.T) {
	intakeFixture(t)
	seen := fakeIntakeCalls(t, nil)
	const pem = "-----BEGIN PRIVATE KEY-----\nfake-pem-body-not-a-credential\n-----END PRIVATE KEY-----\n"

	_, _, err := executeStdin(t, pem, "secrets", "user", "set", "deploy-key")
	if err == nil {
		t.Fatal("a value spanning several lines was accepted: no name this family writes may carry one")
	}
	if !strings.Contains(err.Error(), "spans several lines") {
		t.Errorf("the refusal does not say what was wrong with the value: %v", err)
	}
	if !strings.Contains(err.Error(), "fugaro secrets set "+multilineSecret) {
		t.Errorf("the refusal does not name the command that stores a PEM: %v", err)
	}
	if len(*seen) != 0 {
		t.Errorf("a refused value still reached the intake (%d calls)", len(*seen))
	}
}

// TestTheIntakeCallIsTheRoutesOwnCall: the call itself, against a service a
// test runs — the route the intake declares, the caller's own Google ID token
// as the bearer, a body carrying the value base64 (Secret Manager's own
// payloads are) and an answer read strictly, with the intake's typed refusals
// coming back as this CLI's and a service that does not serve the routes named
// as the deployment it is.
func TestTheIntakeCallIsTheRoutesOwnCall(t *testing.T) {
	var (
		path, auth, person string
		body               intake.CreateRequest
		status             int
		answer             any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		person = r.Header.Get(credsvc.HeaderPersonIdentity)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case status == http.StatusNotFound:
			http.NotFound(w, r)
		case status != 0:
			credsvc.WriteWireError(w, status, credsvc.WireError{Error: intake.ErrorNotAdmin})
		default:
			_ = json.NewEncoder(w).Encode(answer)
		}
	}))
	t.Cleanup(srv.Close)
	prevIdentity := secretsIntakeIdentity
	secretsIntakeIdentity = func(context.Context, string, string) (personMint, error) {
		return personMint{Token: fakeLauncherToken}, nil
	}
	t.Cleanup(func() { secretsIntakeIdentity = prevIdentity })

	value := []byte(intakeTestValue)
	req := intake.CreateRequest{Scope: intake.ScopeUser, Name: "github-token", Value: base64.StdEncoding.EncodeToString(value)}
	var got intake.SecretAnswer
	answer = intake.SecretAnswer{ID: "fugaro_u_1234_github-token", Version: "3", Created: true}
	if err := secretsIntakeOver(context.Background(), srv.URL, secretsIntakeCall{
		Path: intake.CreatePath, What: "a secret of yours is stored", Body: req, Out: &got,
	}); err != nil {
		t.Fatalf("the call failed against a service that answers the route: %v", err)
	}
	if path != intake.CreatePath {
		t.Errorf("the call asked %q, want the intake's create route (%q)", path, intake.CreatePath)
	}
	if auth != "Bearer "+fakeLauncherToken {
		t.Errorf("the call presented %q, want the caller's own Google ID token: the intake's launcher class verifies that token and no other identity", auth)
	}
	// The token travels in the identity header too: Cloud Run's front end
	// consumes the ID token in Authorization for the invoker check and hands the
	// intake that header changed, so the intake reads the person's token here
	// (credsvc.PersonBearerFromHTTP, the credentials service's own person rule).
	if person != fakeLauncherToken {
		t.Errorf("the call presented %s=%q, want the caller's own Google ID token: behind the front end the intake reads it there, not from Authorization", credsvc.HeaderPersonIdentity, person)
	}
	if body.Name != req.Name || body.Scope != req.Scope || body.Value != req.Value {
		t.Errorf("the call sent %+v, want the request it was given (%+v)", body, req)
	}
	if got.ID != "fugaro_u_1234_github-token" || got.Version != "3" || !got.Created {
		t.Errorf("the call read %+v, want the answer the service gave", got)
	}

	// An address with a trailing slash is the same address: the check admits
	// one, and the route appended to it is the intake's own path rather than
	// one with the slash doubled.
	path = ""
	if err := secretsIntakeOver(context.Background(), srv.URL+"/", secretsIntakeCall{
		Path: intake.CreatePath, Body: req, Out: &got,
	}); err != nil {
		t.Errorf("the call to the same address with a trailing slash failed: %v", err)
	}
	if path != intake.CreatePath {
		t.Errorf("the address with a trailing slash asked %q, want the intake's route (%q)", path, intake.CreatePath)
	}

	// The intake's own refusal is what the caller reads, and it is a user error.
	status = http.StatusForbidden
	err := secretsIntakeOver(context.Background(), srv.URL, secretsIntakeCall{Path: intake.ListPath, Body: intake.ListRequest{Scope: intake.ScopeShared}, Out: &intake.ListAnswer{}})
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("a refusal by the intake answered %v (exit %d), want the user's own error", err, ExitCode(err))
	}
	if !strings.Contains(err.Error(), intake.ErrorNotAdmin) {
		t.Errorf("the refusal does not name the intake's own type: %v", err)
	}

	// A service that does not serve the routes is the deployment, not the
	// caller: it is named with the command that deploys the intake.
	status = http.StatusNotFound
	err = secretsIntakeOver(context.Background(), srv.URL, secretsIntakeCall{Path: intake.ListPath, Body: intake.ListRequest{Scope: intake.ScopeUser}, Out: &intake.ListAnswer{}})
	if err == nil || !strings.Contains(err.Error(), "fugaro update") {
		t.Errorf("a service that does not serve the intake's routes answered %v, want the refusal that names `fugaro update`", err)
	}

}

// intakeBehindFrontEnd is a fake intake behind Cloud Run's front end: it
// replaces Authorization as the front end does and then reads the caller with
// the rule the intake reads it with (credsvc.PersonBearerFromHTTP), answering
// 403 for a call that presents no token in the identity header and the route's
// own document otherwise. It is the deployment the client actually faces, and
// the whole point of the header the client now sends.
func intakeBehindFrontEnd(t *testing.T, answer any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Authorization", "front-end-rewritten")
		if tok, err := credsvc.PersonBearerFromHTTP(r); err != nil || tok != fakeLauncherToken {
			credsvc.WriteWireError(w, http.StatusForbidden, credsvc.WireError{Error: intake.ErrorUnverifiedLauncher})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(answer)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestTheIntakeClientCarriesTheTokenEveryRouteReads: each of the intake's four
// routes, driven through the real client against a service behind the front
// end. The call is accepted only because the client sends the caller's token in
// the identity header beside Authorization, which is what every other person
// call does (TestPersonCallsPresentTheTokenInBothHeaders).
func TestTheIntakeClientCarriesTheTokenEveryRouteReads(t *testing.T) {
	prevIdentity := secretsIntakeIdentity
	secretsIntakeIdentity = func(context.Context, string, string) (personMint, error) {
		return personMint{Token: fakeLauncherToken}, nil
	}
	t.Cleanup(func() { secretsIntakeIdentity = prevIdentity })

	value := base64.StdEncoding.EncodeToString([]byte(intakeTestValue))
	for _, tc := range []struct {
		name   string
		path   string
		body   any
		answer any
		out    any
	}{
		{"create", intake.CreatePath,
			intake.CreateRequest{Scope: intake.ScopeUser, Name: "github-token", Value: value},
			intake.SecretAnswer{ID: "fugaro_u_1234_github-token", Version: "1", Created: true}, &intake.SecretAnswer{}},
		{"version", intake.VersionPath,
			intake.CreateRequest{Scope: intake.ScopeUser, Name: "github-token", Value: value},
			intake.SecretAnswer{ID: "fugaro_u_1234_github-token", Version: "2"}, &intake.SecretAnswer{}},
		{"list", intake.ListPath,
			intake.ListRequest{Scope: intake.ScopeUser},
			intake.ListAnswer{Secrets: []intake.ListedSecret{{ID: "fugaro_u_1234_github-token", Name: "github-token", Scope: intake.ScopeUser}}}, &intake.ListAnswer{}},
		{"delete", intake.DeletePath,
			intake.DeleteRequest{Scope: intake.ScopeUser, Name: "github-token"},
			intake.DeleteAnswer{Deleted: []string{"fugaro_u_1234_github-token"}}, &intake.DeleteAnswer{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := intakeBehindFrontEnd(t, tc.answer)
			if err := secretsIntakeOver(context.Background(), srv.URL, secretsIntakeCall{Path: tc.path, Body: tc.body, Out: tc.out}); err != nil {
				t.Fatalf("the %s route was refused with the headers the client sends: %v", tc.name, err)
			}
		})
	}
}

// TestTheIntakeRefusesACallWithoutTheIdentityHeader is the other half: the same
// service refuses a call that carries only the Authorization the front end
// replaced, which is every call the client would have made before it sent the
// identity header.
func TestTheIntakeRefusesACallWithoutTheIdentityHeader(t *testing.T) {
	srv := intakeBehindFrontEnd(t, intake.ListAnswer{})
	req, err := http.NewRequest(http.MethodPost, srv.URL+intake.ListPath, strings.NewReader(`{"scope":"user"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+fakeLauncherToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a call with no %s header: got %d, want 403: the intake reads the token there behind the front end", credsvc.HeaderPersonIdentity, resp.StatusCode)
	}
}

// TestTheIntakeCallRefusesAnAnswerItDoesNotReadWhole: the answer is read
// strictly in both directions Convention 6 names — a field this release does not
// know, and a second document after the first — as the intake's own reader
// refuses them on the request side. An answer is the service's text and this
// call is the only reader of it, so what it will not read it must not half-read.
func TestTheIntakeCallRefusesAnAnswerItDoesNotReadWhole(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	prevIdentity := secretsIntakeIdentity
	secretsIntakeIdentity = func(context.Context, string, string) (personMint, error) {
		return personMint{Token: fakeLauncherToken}, nil
	}
	t.Cleanup(func() { secretsIntakeIdentity = prevIdentity })
	call := secretsIntakeCall{
		Path: intake.CreatePath,
		Body: intake.CreateRequest{Scope: intake.ScopeUser, Name: "github-token", Value: base64.StdEncoding.EncodeToString([]byte(intakeTestValue))},
	}

	const one = `{"id":"fugaro_u_1234_github-token","version":"3","created":true}`
	body = one
	call.Out = &intake.SecretAnswer{}
	if err := secretsIntakeOver(context.Background(), srv.URL, call); err != nil {
		t.Errorf("the intake's own answer was refused: %v", err)
	}

	body = one + ` ` + one
	call.Out = &intake.SecretAnswer{}
	err := secretsIntakeOver(context.Background(), srv.URL, call)
	if err == nil || !strings.Contains(err.Error(), "more than one document") {
		t.Errorf("an answer carrying two documents was read as %v, want the refusal of a second one", err)
	}

	body = `{"id":"fugaro_u_1234_github-token","version":"3","created":true,"unknown":1}`
	call.Out = &intake.SecretAnswer{}
	err = secretsIntakeOver(context.Background(), srv.URL, call)
	if err == nil || !strings.Contains(err.Error(), "not the document this call reads") {
		t.Errorf("an answer carrying a field this release does not know was read as %v, want the refusal of the shape", err)
	}
}

// TestTheIntakeCallReadsABoundedAnswer: the answer is another writer's and it is
// rendered into this process's memory, so its size is judged before its shape —
// a service that answers without end cannot make this CLI hold it
// (run_slip_test.go's grant test is the same one for the launcher's own call).
// The document is grown in a field the strict decode reads, so the size alone
// is what refuses the second answer and not an unknown one.
func TestTheIntakeCallReadsABoundedAnswer(t *testing.T) {
	const id = "fugaro_u_1234_github-token"
	base, err := json.Marshal(intake.SecretAnswer{ID: id, Version: "3", Created: true})
	if err != nil {
		t.Fatal(err)
	}
	answer := func(extra int) string {
		pad := maxIntakeAnswerBytes - len(base) + extra
		if pad < 0 {
			t.Fatalf("the answer's own shape is %d bytes, larger than the bound (%d)", len(base), maxIntakeAnswerBytes)
		}
		doc, err := json.Marshal(intake.SecretAnswer{ID: id + strings.Repeat("a", pad), Version: "3", Created: true})
		if err != nil {
			t.Fatal(err)
		}
		return string(doc)
	}
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	prevIdentity := secretsIntakeIdentity
	secretsIntakeIdentity = func(context.Context, string, string) (personMint, error) {
		return personMint{Token: fakeLauncherToken}, nil
	}
	t.Cleanup(func() { secretsIntakeIdentity = prevIdentity })
	call := secretsIntakeCall{
		Path: intake.CreatePath,
		Body: intake.CreateRequest{Scope: intake.ScopeUser, Name: "github-token", Value: base64.StdEncoding.EncodeToString([]byte(intakeTestValue))},
	}

	body = answer(0)
	if len(body) != maxIntakeAnswerBytes {
		t.Fatalf("the fixture is %d bytes, want exactly the bound (%d)", len(body), maxIntakeAnswerBytes)
	}
	var got intake.SecretAnswer
	call.Out = &got
	if err := secretsIntakeOver(context.Background(), srv.URL, call); err != nil || !strings.HasPrefix(got.ID, id) {
		t.Errorf("an answer of exactly %d bytes was read as %+v, %v, want the document it carries: %d is the bound, not one past it", len(body), got, err, maxIntakeAnswerBytes)
	}

	body = answer(1)
	call.Out = &intake.SecretAnswer{}
	err = secretsIntakeOver(context.Background(), srv.URL, call)
	if err == nil || !strings.Contains(err.Error(), "larger than this call's") {
		t.Errorf("an answer of %d bytes was read as %v, want the refusal of an answer larger than this call's (%d bytes)", len(body), err, maxIntakeAnswerBytes)
	}
}

// TestTheIntakeCallSendsABoundedRequest: the request is a document the intake
// reads under its own bound, so this side judges it by a bound of its own
// before it sends anything. The case that decides that bound is the largest
// request a person may legally make — a value at Secret Manager's 64 KiB under
// a name at its own longest — because a bound the least bit tighter than the
// intake's would refuse that person's secret here, before it is ever sent, and
// answer them with a sentence about the name. The document is grown in the
// name, which is the only part of it a person can make large: a value over
// 64 KiB is refused before this, by the read that took it
// (TestTheIntakeCallReadsABoundedAnswer is the same test for the answer).
//
// Mutation (verified, run and restored): relax the check by the one byte —
// `len(payload) > maxIntakeBodyBytes+1` — and the last case is sent instead of
// refused; write the duplicated envelope as 1<<8 and the first case is refused
// here before anything is sent, which is a person's legal secret refused.
func TestTheIntakeCallSendsABoundedRequest(t *testing.T) {
	// A name at Secret Manager's longest, over a value at its own: what a
	// person may store, and the request the bound must admit.
	const longestName = 255
	value := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("v"), maxSecretBytes))
	request := func(name string) intake.CreateRequest {
		return intake.CreateRequest{Scope: intake.ScopeUser, Name: name, Value: value}
	}
	// document grows the name until the document is exactly the bound plus
	// extra: 'a' is one byte in JSON however many of them there are, so the
	// document grows with the name one for one. The bound itself is not named
	// here — a test that computed its own would agree with a wrong one.
	document := func(extra int) intake.CreateRequest {
		base, err := json.Marshal(request(strings.Repeat("a", longestName)))
		if err != nil {
			t.Fatal(err)
		}
		grow := maxIntakeBodyBytes + extra - len(base)
		if grow < 0 {
			t.Fatalf("the largest secret a person may store is a %d-byte request, over this call's bound of %d: it would be refused here, before it was sent", len(base), maxIntakeBodyBytes)
		}
		return request(strings.Repeat("a", longestName+grow))
	}

	for _, tc := range []struct {
		name string
		req  intake.CreateRequest
		// want is the refusal's own words for a request that must not be sent,
		// and empty for one that must be.
		want string
	}{
		{"a value at Secret Manager's longest under a name at its own", request(strings.Repeat("a", longestName)), ""},
		{"a request exactly the bound's size", document(0), ""},
		{"a request one byte past it", document(1), "larger than the intake reads"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var (
				mints, reached int
				sent           intake.CreateRequest
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reached++
				raw, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(raw, &sent)
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(intake.SecretAnswer{ID: "fugaro_u_1234_github-token", Version: "3", Created: true})
			}))
			t.Cleanup(srv.Close)
			prevIdentity := secretsIntakeIdentity
			secretsIntakeIdentity = func(context.Context, string, string) (personMint, error) {
				mints++
				return personMint{Token: fakeLauncherToken}, nil
			}
			t.Cleanup(func() { secretsIntakeIdentity = prevIdentity })

			raw, err := json.Marshal(tc.req)
			if err != nil {
				t.Fatal(err)
			}
			var got intake.SecretAnswer
			err = secretsIntakeDo(context.Background(), srv.URL, secretsIntakeCall{
				Path: intake.CreatePath, What: "a secret of yours is stored", Body: tc.req, Out: &got,
			})

			if tc.want == "" {
				if err != nil {
					t.Fatalf("a request of %d bytes was refused, want it inside this call's bound of %d: %v", len(raw), maxIntakeBodyBytes, err)
				}
				if reached != 1 {
					t.Errorf("a request of %d bytes reached the service %d times, want once: it is inside the bound of %d", len(raw), reached, maxIntakeBodyBytes)
				}
				if sent.Name != tc.req.Name || sent.Value != tc.req.Value {
					t.Errorf("the service read a name of %d bytes and a value of %d, want the %d and %d the call was given", len(sent.Name), len(sent.Value), len(tc.req.Name), len(tc.req.Value))
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("a request of %d bytes was answered %v, want the refusal that names a body %q (the bound is %d)", len(raw), err, tc.want, maxIntakeBodyBytes)
			}
			if ExitCode(err) != ExitUserError {
				t.Errorf("the refusal of an oversized request exits %d, want the user's own error", ExitCode(err))
			}
			if mints != 0 {
				t.Errorf("the caller's own token was minted %d times for a request that was never sent, want none: the bound is judged before a credential is asked for", mints)
			}
			if reached != 0 {
				t.Errorf("a request this call's bound refuses reached the service %d times, want none", reached)
			}
		})
	}
}

// TestTheIntakeCallDoesNotFollowARedirect: a 3xx is not an answer, and the
// request holds the caller's own Google ID token in a header a redirect would
// carry to whatever host the Location named. The second server here is exactly
// that host, and it must never be reached (run_slip_test.go's grant test is the
// same one for the launcher's own call).
//
// Every 3xx is asked, because they differ in what a client that followed one
// would do with this request: 302 and 303 turn the POST into a GET at the new
// host, which is the token carried to it in the header and the body dropped,
// and 307 and 308 send the POST there whole. A client that wants the token to
// reach only the service it judged sends it nowhere else under any of them.
//
// Mutation (verified, run and restored): drop the CheckRedirect from
// secretsIntakeClient and this fails on the request that reached it.
func TestTheIntakeCallDoesNotFollowARedirect(t *testing.T) {
	for _, code := range []int{
		http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect,
	} {
		reached := 0
		elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reached++
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(intake.SecretAnswer{ID: "fugaro_u_1234_github-token", Version: "3", Created: true})
		}))
		t.Cleanup(elsewhere.Close)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, elsewhere.URL+intake.CreatePath, code)
		}))
		t.Cleanup(srv.Close)
		prevIdentity := secretsIntakeIdentity
		secretsIntakeIdentity = func(context.Context, string, string) (personMint, error) {
			return personMint{Token: fakeLauncherToken}, nil
		}
		t.Cleanup(func() { secretsIntakeIdentity = prevIdentity })

		var answer intake.SecretAnswer
		err := secretsIntakeOver(context.Background(), srv.URL, secretsIntakeCall{
			Path: intake.CreatePath,
			What: "a secret of yours is stored",
			Body: intake.CreateRequest{Scope: intake.ScopeUser, Name: "github-token", Value: base64.StdEncoding.EncodeToString([]byte(intakeTestValue))},
			Out:  &answer,
		})
		if err == nil {
			t.Errorf("the call followed a %d, want a refusal: the caller's own identity token is a bearer credential and the redirect names the host it would go to", code)
		}
		if reached != 0 {
			t.Errorf("a %d reached the host the Location named (%d requests), want none: the token in the header is the person's own", code, reached)
		}
	}
}

// TestTheIntakeCallRefusesAURLItWillNotSendATokenTo: the call carries the
// caller's own Google ID token, which is a bearer credential, so the address it
// is sent to is judged before anything is minted: https, or http on a loopback
// address, which is a test's own service. A URL that is more than a scheme and
// a host is refused too — the route is appended to it, and a base path, a query
// or a fragment would decide where this token goes. The rule is
// checkSlipServiceURL's, and this is its table for the intake's address.
//
// Mutation (verified, run and restored): `return nil` as the first statement of
// checkIntakeServiceURL and this fails on the plain-http cases.
func TestTheIntakeCallRefusesAURLItWillNotSendATokenTo(t *testing.T) {
	for _, c := range []struct {
		url  string
		want bool
	}{
		{"https://intake.example.com", true},
		{"https://intake.example.com/", true},
		{"https://intake.example.com:8443", true},
		{"http://127.0.0.1:8080", true},
		{"http://localhost:8080", true},
		{"http://intake.example.com", false},
		{"http://10.0.0.1", false},
		{"https://intake.example.com/v1", false},
		{"https://intake.example.com?x=1", false},
		{"https://intake.example.com#f", false},
		{"https://user:pass@intake.example.com", false},
		{"intake.example.com", false},
		{"", false},
	} {
		err := checkIntakeServiceURL(c.url)
		if (err == nil) != c.want {
			t.Errorf("checkIntakeServiceURL(%q) = %v, want refused = %v: this URL is where the caller's own identity token would be sent", c.url, err, !c.want)
		}
		if err != nil && strings.Contains(err.Error(), c.url) && c.url != "" {
			t.Errorf("the refusal of %q repeats the URL: %v", c.url, err)
		}
	}
}

// TestIntakeAddressIsTheServicesOwnLabelOver: the intake's address is read from
// the installation's own credentials service address, and every way that can
// fail is a refusal naming the step that fixes it rather than a call to a host
// that answers nobody.
func TestIntakeAddressIsTheServicesOwnLabelOver(t *testing.T) {
	lc := func(u string) *localcfg.Config {
		if u == "" {
			return &localcfg.Config{}
		}
		return &localcfg.Config{CredentialsService: &localcfg.CredentialsService{URL: u}}
	}
	got, err := intakeURLOf(lc(intakeTestCredentialsURL))
	if err != nil || got != intakeTestIntakeURL {
		t.Errorf("the intake's address = %q, %v; want %q: both are Cloud Run services of one installation and differ in the service's own label", got, err, intakeTestIntakeURL)
	}
	for _, tc := range []struct {
		name string
		lc   *localcfg.Config
		want string
	}{
		{"no credentials service block", lc(""), "fugaro update"},
		{"an address that is not Cloud Run's", lc("https://credentials.example.com"), "fugaro update"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := intakeURLOf(tc.lc); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("intakeURLOf answered %q, %v; want a refusal naming %q", got, err, tc.want)
			}
		})
	}
}

// TestIntakeURLReadsTheRecordedKey: the intake's address is the one `fugaro
// update` recorded in the project's own config (intake.url, D3770), and it is
// read first: the swap below it is only for a config an older release wrote,
// where the key does not exist yet. An installation whose intake was deployed
// on its own records one and has no credentials service at all, and that one
// key is the whole of its address (docs/intake-standalone §5).
func TestIntakeURLReadsTheRecordedKey(t *testing.T) {
	// A host the swap would not answer with, so a reader can tell which source
	// was read.
	const recorded = "https://fugaro-intake-zxwvu-uc.a.run.app"
	t.Run("preferred over the swap", func(t *testing.T) {
		got, err := intakeURLOf(&localcfg.Config{
			Intake:             &localcfg.IntakeService{URL: recorded},
			CredentialsService: &localcfg.CredentialsService{URL: intakeTestCredentialsURL},
		})
		if err != nil || got != recorded {
			t.Errorf("the intake's address = %q, %v; want the recorded %q and never the swap's %q", got, err, recorded, intakeTestIntakeURL)
		}
	})
	t.Run("with no credentials service", func(t *testing.T) {
		got, err := intakeURLOf(&localcfg.Config{Intake: &localcfg.IntakeService{URL: recorded}})
		if err != nil || got != recorded {
			t.Errorf("the intake's address = %q, %v; want the recorded %q: an installation whose intake stands alone records one", got, err, recorded)
		}
	})
	// An absent block and one with an empty url are not the same thing (R8),
	// but neither is a source: an empty url does not win over the swap.
	t.Run("an empty url is not a source", func(t *testing.T) {
		got, err := intakeURLOf(&localcfg.Config{
			Intake:             &localcfg.IntakeService{},
			CredentialsService: &localcfg.CredentialsService{URL: intakeTestCredentialsURL},
		})
		if err != nil || got != intakeTestIntakeURL {
			t.Errorf("the intake's address = %q, %v; want the swap's %q: an empty url is not a recorded address", got, err, intakeTestIntakeURL)
		}
	})
}

// TestIntakeURLFallsBackToTheSwap: a config an older release wrote carries no
// intake block, and the address is still the swap of the credentials service's
// own label (D3770) — the fallback that keeps a teammate's existing config
// working until their next `fugaro update`.
func TestIntakeURLFallsBackToTheSwap(t *testing.T) {
	got, err := intakeURLOf(&localcfg.Config{CredentialsService: &localcfg.CredentialsService{URL: intakeTestCredentialsURL}})
	if err != nil || got != intakeTestIntakeURL {
		t.Errorf("the intake's address = %q, %v; want the swap %q: a config with no recorded intake url falls back to it", got, err, intakeTestIntakeURL)
	}
}

// The installations a test's machine holds beside the fixture's own: a second
// project's, which a call must never be answered at, and the decoy a member's
// pin names as the workspace's service — the address whose own label swap would
// be an intake address if a pin were a source (R13).
const (
	intakeTestOtherCredentialsURL = "https://fugaro-credentials-fghij-uc.a.run.app"
	intakeTestOtherIntakeURL      = "https://fugaro-intake-fghij-uc.a.run.app"
	intakeTestDecoyCredentialsURL = "https://fugaro-credentials-klmno-uc.a.run.app"
	intakeTestDecoyIntakeURL      = "https://fugaro-intake-klmno-uc.a.run.app"
)

// writeIntakeProject writes one project config whose installation has a
// credentials service at creds: the block, and nothing else, that the intake's
// own address is read out of. creds empty writes a project config with no such
// block, which is a machine that has an installation config but took no
// credential from its service.
func writeIntakeProject(t *testing.T, name, creds string) {
	t.Helper()
	path, err := localcfg.ProjectPath(os.Getenv, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	gcp := name + "-1234"
	cfg := "version: 1\nname: " + name + "\ngcp_project: " + gcp + "\nregion: us-east5\nruns_bucket: fugaro-runs-" + gcp + "\n"
	if creds != "" {
		cfg += "credentials_service:\n  url: " + creds + "\n"
	}
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
}

// writeStandaloneIntakeProject writes one project config whose installation
// records an intake address and has no credentials service: the state
// docs/intake-standalone gives an installation whose intake was deployed on its
// own. It sets FUGARO_CONFIG to the file, so a command with no --project reads
// this one installation.
func writeStandaloneIntakeProject(t *testing.T, name, intakeURL string) {
	t.Helper()
	path, err := localcfg.ProjectPath(os.Getenv, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	gcp := name + "-1234"
	cfg := "version: 1\nname: " + name + "\ngcp_project: " + gcp + "\nregion: us-east5\nruns_bucket: fugaro-runs-" + gcp + "\n" +
		"intake:\n  url: " + intakeURL + "\n"
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUGARO_CONFIG", path)
}

// TestSecretsSetReachesAStandaloneIntake: on an installation whose intake was
// deployed on its own — the project's config records intake.url and no
// credentials service — `fugaro secrets set` reads the recorded address and
// reaches the intake there (spec §5). The value comes from stdin and the call
// carries the caller's own scope, exactly as it does beside a service.
func TestSecretsSetReachesAStandaloneIntake(t *testing.T) {
	isolateProjects(t, t.TempDir())
	writeStandaloneIntakeProject(t, "aurora", intakeTestIntakeURL)
	seen := fakeIntakeCalls(t, intakeAnswerFor(intake.ScopeUser))

	out, _, err := executeStdin(t, intakeTestValue+"\n", "secrets", "user", "set", "github-token")
	if err != nil {
		t.Fatalf("secrets user set on a standalone intake: %v\n%s", err, out)
	}
	if !strings.Contains(out, "stored github-token") {
		t.Errorf("the store printed %q, want the line that names what was written", out)
	}
	if len(*seen) != 1 {
		t.Fatalf("the store made %d calls, want one", len(*seen))
	}
	got := (*seen)[0]
	if got.URL != intakeTestIntakeURL {
		t.Errorf("the store asked %s, want the recorded address %s", got.URL, intakeTestIntakeURL)
	}
	if req, ok := got.Call.Body.(intake.CreateRequest); !ok || req.Scope != intake.ScopeUser || req.Name != "github-token" {
		t.Errorf("the store sent %#v, want the caller's own scope and the name that was typed", got.Call.Body)
	}
}

// writeIntakeMemberProject writes one member's project config: an installation
// whose credentials service is at creds (no block at all when creds is empty),
// pinned to a workspace whose own credentials service is at pinAddress. Both
// addresses are in the one file, so a test can say which of them a reader of
// the intake's address used.
func writeIntakeMemberProject(t *testing.T, name, creds, pinAddress, workspace string) {
	t.Helper()
	path, err := localcfg.ProjectPath(os.Getenv, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	gcp := name + "-1234"
	pin := "workspace: " + workspace + "\nworkspace_pin:\n" +
		"  firebase_project: " + workspace + "-1234\n" +
		// The issuer is never free: validateWorkspace holds it to exactly this
		// project's securetoken issuer, so the fixture is built with the same
		// function the loader checks it against.
		"  issuer: " + localcfg.WorkspaceIssuer(workspace+"-1234") + "\n" +
		"  assertion_key: marker-assertion-key\n" +
		"  service_account: fugaro-workspace@" + workspace + "-1234.iam.gserviceaccount.com\n" +
		"  service_address: " + pinAddress + "\n"
	cfg := "version: 1\nname: " + name + "\ngcp_project: " + gcp + "\nregion: us-east5\nruns_bucket: fugaro-runs-" + gcp + "\n"
	if creds != "" {
		cfg += "credentials_service:\n  url: " + creds + "\n"
	}
	if err := os.WriteFile(path, []byte(cfg+pin), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestSecretsUserSetReachesTheWorkspacesIntake: a person who is no launcher of
// the workspace's project stores, lists and removes at the workspace's intake
// by naming the project with the existing --project and nothing else (D3148).
// The address is read out of that project's own config on the person's machine
// — the file the workspace's owner hands out, as any project's config travels
// (R13) — the value comes from stdin, and the client asks the intake no
// launcher question of its own: the intake is what admits the roster's people
// (WC3, D2971), and a check here would be a second and weaker copy of the
// service's.
func TestSecretsUserSetReachesTheWorkspacesIntake(t *testing.T) {
	isolateProjects(t, t.TempDir())
	// The machine holds two project configs, as a member's does: the
	// workspace's own, and the person's own project's. The address is the one
	// the project named carries.
	const works, own = "heimdall", "vidar"
	writeIntakeProject(t, works, intakeTestCredentialsURL)
	writeIntakeProject(t, own, intakeTestOtherCredentialsURL)
	seen := fakeIntakeCalls(t, intakeAnswerFor(intake.ScopeUser))

	out, _, err := executeStdin(t, intakeTestValue+"\n", "secrets", "user", "set", "claude-oauth-token", "--project", works)
	if err != nil {
		t.Fatalf("secrets user set --project %s: %v", works, err)
	}
	if !strings.Contains(out, "stored claude-oauth-token") {
		t.Errorf("the store printed %q, want the line that names what was written", out)
	}
	if len(*seen) != 1 {
		t.Fatalf("the store made %d calls, want one", len(*seen))
	}
	got := (*seen)[0]
	if got.URL != intakeTestIntakeURL {
		t.Errorf("the store asked %s, want %s (the intake of the project named, read out of its own config; %s is the other config's)", got.URL, intakeTestIntakeURL, intakeTestOtherIntakeURL)
	}
	req, ok := got.Call.Body.(intake.CreateRequest)
	if !ok || req.Scope != intake.ScopeUser || req.Name != "claude-oauth-token" {
		t.Fatalf("the store sent %#v, want the caller's own scope and the name that was typed", got.Call.Body)
	}
	if want := base64.StdEncoding.EncodeToString([]byte(intakeTestValue)); req.Value != want {
		t.Errorf("the store sent a value that is not base64 of what stdin carried: a value comes from stdin only")
	}

	// The family's other two verbs reach the same address, so one project name
	// is the whole of what the person has to know.
	for _, v := range []struct {
		args []string
		path string
	}{
		{[]string{"secrets", "user", "ls", "--project", works}, intake.ListPath},
		{[]string{"secrets", "user", "rm", "claude-oauth-token", "--project", works}, intake.DeletePath},
	} {
		*seen = (*seen)[:0]
		if _, _, err := execute(t, v.args...); err != nil {
			t.Fatalf("%s: %v", strings.Join(v.args, " "), err)
		}
		if len(*seen) != 1 {
			t.Fatalf("%s made %d calls, want one", strings.Join(v.args, " "), len(*seen))
		}
		if u, p := (*seen)[0].URL, (*seen)[0].Call.Path; u != intakeTestIntakeURL || p != v.path {
			t.Errorf("%s asked %s on %s, want %s on %s", strings.Join(v.args, " "), u, p, intakeTestIntakeURL, v.path)
		}
	}

	// And a coding agent's session is refused as it is for every verb of the
	// family: the intake verifies the person's own Google ID token, which an
	// agent's session holds a copy of (F9).
	t.Setenv("CLAUDECODE", "1")
	*seen = (*seen)[:0]
	if _, _, err := execute(t, "secrets", "user", "ls", "--project", works); err == nil || ExitCode(err) != ExitUserError {
		t.Errorf("an agent's session answered %v (exit %d), want the session's own refusal", err, ExitCode(err))
	}
	if len(*seen) != 0 {
		t.Errorf("an agent's session reached the intake: nothing was listed")
	}
}

// TestTheIntakeAddressIsNeverAMembers: the intake's address is the workspace's
// own, and the two sources that are not the project's own config file are
// refused by name — a member's pin, which carries the workspace's service
// address as the member's own value and never as the intake's (R13), and the
// config an installation publishes to its runs bucket, which anyone who can
// write that bucket can edit (the owner's answer to the threat model's finding
// 3). Nothing resolves a workspace's name to a project either: --workspace is
// not a flag of this family (D3148).
func TestTheIntakeAddressIsNeverAMembers(t *testing.T) {
	t.Run("a member's pin is not the address", func(t *testing.T) {
		// The member's own project config carries both candidate addresses:
		// its own installation's credentials service, and the workspace's that
		// the pin names. Only the first may be swapped into an intake address.
		isolateProjects(t, t.TempDir())
		const member, works = "vidar", "heimdall"
		writeIntakeMemberProject(t, member, intakeTestOtherCredentialsURL, intakeTestDecoyCredentialsURL, works)
		seen := fakeIntakeCalls(t, intakeAnswerFor(intake.ScopeUser))

		if _, _, err := execute(t, "secrets", "user", "ls", "--project", member); err != nil {
			t.Fatalf("secrets user ls --project %s: %v", member, err)
		}
		if len(*seen) != 1 {
			t.Fatalf("the listing made %d calls, want one", len(*seen))
		}
		if got := (*seen)[0].URL; got != intakeTestOtherIntakeURL {
			t.Errorf("the listing asked %s, want %s: the address comes out of the project's own config, never out of the workspace's service address a member's pin names (%s)", got, intakeTestOtherIntakeURL, intakeTestDecoyIntakeURL)
		}

		// The same config without a credentials service has no address at all:
		// the pin beside it is not one, so the command refuses rather than
		// reading a second source, and sends nothing anywhere.
		writeIntakeMemberProject(t, member, "", intakeTestDecoyCredentialsURL, works)
		*seen = (*seen)[:0]
		_, _, err := execute(t, "secrets", "user", "ls", "--project", member)
		if err == nil || ExitCode(err) != ExitUserError {
			t.Fatalf("a config with no credentials service answered %v (exit %d), want a refusal: there is no address to read", err, ExitCode(err))
		}
		if !strings.Contains(err.Error(), "no secrets intake address") {
			t.Errorf("the refusal does not name what is missing: %v", err)
		}
		if len(*seen) != 0 {
			t.Errorf("the caller's own token was sent to an address a member's pin named (%d calls), want none", len(*seen))
		}
	})

	t.Run("the published config is not the address", func(t *testing.T) {
		// Anyone who can write the runs bucket writes the published config,
		// credentials_service.url included. Its host is Cloud Run's own and
		// carries the project number, so nothing in this tree can check it —
		// which localcfg's own shape check says — so a person with no config of
		// their own for the project is refused rather than aimed at whatever
		// that file names.
		f := sharedEnd2EndWith(t, auroraShared()+"credentials_service:\n  url: "+intakeTestCredentialsURL+"\n")
		seen := fakeIntakeCalls(t, intakeAnswerFor(intake.ScopeUser))
		t.Chdir(gitCheckout(t, filepath.Join(f.dir, "app"), "version: 1\nproject: aurora\ngcp_project: proj-1234\n"))

		_, _, err := execute(t, "secrets", "user", "ls")
		if err == nil || ExitCode(err) != ExitUserError {
			t.Fatalf("a config taken from the published file answered %v (exit %d), want a refusal", err, ExitCode(err))
		}
		for _, want := range []string{"credentials_service.url", "--config"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal must say %q: %v", want, err)
			}
		}
		if len(*seen) != 0 {
			t.Errorf("the caller's own token was sent to an address the published config named (%d calls), want none", len(*seen))
		}
	})

	t.Run("there is no --workspace flag", func(t *testing.T) {
		// D3148: nothing resolves a workspace's name to a project, so the
		// person names the project and there is no second name to get wrong.
		isolateProjects(t, t.TempDir())
		writeIntakeProject(t, "heimdall", intakeTestCredentialsURL)
		seen := fakeIntakeCalls(t, intakeAnswerFor(intake.ScopeUser))
		_, _, err := executeStdin(t, intakeTestValue+"\n", "secrets", "user", "set", "claude-oauth-token", "--workspace", "heimdall")
		if err == nil || ExitCode(err) != ExitUserError {
			t.Fatalf("--workspace answered %v (exit %d), want the family's own unknown-flag refusal", err, ExitCode(err))
		}
		if !strings.Contains(err.Error(), "unknown or malformed flag; secrets user commands take --json") {
			t.Errorf("the refusal is not the family's own: %v", err)
		}
		if len(*seen) != 0 {
			t.Errorf("a --workspace invocation reached the intake, want none")
		}
	})
}

// TestTheIntakesRefusalNamesTheRoster: the refusal a workspace's intake makes
// of the caller's identity is read as what that admission is — the roster, and
// the owner's `fugaro update` that publishes it — so a person it refuses is
// told the two things they can act on instead of only that they are not one of
// the installation's launchers (WC3, D2971). A refusal that is not about the
// caller's identity says nothing of a roster: this client cannot tell a
// workspace's project from an ordinary installation's, so the sentence is a
// rule and its readings, and a type that is about somebody else's permission
// gets none of it.
func TestTheIntakesRefusalNamesTheRoster(t *testing.T) {
	var refuse credsvc.WireError
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		credsvc.WriteWireError(w, credsvc.StatusUnverified, refuse)
	}))
	t.Cleanup(srv.Close)
	prevIdentity := secretsIntakeIdentity
	secretsIntakeIdentity = func(context.Context, string, string) (personMint, error) {
		return personMint{Token: fakeLauncherToken}, nil
	}
	t.Cleanup(func() { secretsIntakeIdentity = prevIdentity })
	call := func() error {
		return secretsIntakeOver(context.Background(), srv.URL, secretsIntakeCall{
			Path: intake.ListPath, Body: intake.ListRequest{Scope: intake.ScopeUser}, Out: &intake.ListAnswer{},
		})
	}

	refuse = credsvc.WireError{Error: intake.ErrorUnverifiedLauncher, Message: "the caller is not one of this installation's launchers"}
	err := call()
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("the intake's refusal of the caller answered %v (exit %d), want the user's own error", err, ExitCode(err))
	}
	for _, want := range []string{
		"the caller is not one of this installation's launchers",
		"the intake of a workspace's project admits the people on the workspace's roster",
		"not on that roster yet",
		"since the workspace's owner last ran `fugaro update`",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal must say %q: %v", want, err)
		}
	}

	// The shared prefix's own refusal: a caller who is not an admin. It is not
	// the roster's answer, and the sentence would be a wrong one here.
	refuse = credsvc.WireError{Error: intake.ErrorNotAdmin, Message: "the caller is not on the admin list"}
	err = call()
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("the intake's refusal of a non-admin answered %v (exit %d), want the user's own error", err, ExitCode(err))
	}
	if strings.Contains(err.Error(), "roster") {
		t.Errorf("a refusal that is not about the caller's identity names a roster: %v", err)
	}
}

// intakeWaitsLine is the one sentence a writer says after it stored a value
// through an intake that stands alone: nothing serves the value until a
// credentials service is deployed, and the line names what still refuses one
// (R10, D3771). The refusal below it is CredentialsInstallationFacts' own.
const intakeWaitsLine = "the value is served once the credentials service is deployed"

// standaloneWorkflowIntakeFixture makes the selected installation one whose
// intake stands alone and whose checkout declares npm-token: the config records
// intake.url and no credentials service, and no Firebase backend, so
// infra.CredentialsInstallationFacts refuses it and nothing serves a value
// stored through the intake until a service is deployed (R10). It is the cloud
// fixture's config — a file-backed runs bucket and a fake Secret Manager, which
// the workflow's own path reads — with the service and the database taken out.
func standaloneWorkflowIntakeFixture(t *testing.T) {
	t.Helper()
	sm := gcpfake.NewSecrets(t)
	f := newCloudFixture(t, "secret_manager: "+sm.URL+"/")
	providerKeyEndpoint(t, f.run, newRunServiceSkew(t))
	f.noBudget(t)
	dropConfigBlock(t, os.Getenv("FUGARO_CONFIG"), "credentials_service:")
	appendConfig(t, "workflow_secrets:\n  npm-token: { allow_data_to: [acme/app] }\n"+
		"intake:\n  url: "+intakeTestIntakeURL+"\n")
}

// TestIntakeWriteSaysWhatItWaitsFor: a value written through the intake on an
// installation whose own config names no credentials service is served by
// nobody until one is deployed, so every writer that can reach the intake —
// `secrets user set`, `secrets shared set`, a workflow's `secrets set` and
// `accounts pool contribute` — says so in one line on stderr after the value is
// stored, naming what still refuses the service (R10, D3771). The line is on
// stderr so a --json document on stdout stays the answer alone.
func TestIntakeWriteSaysWhatItWaitsFor(t *testing.T) {
	answerShared := func(c secretsIntakeCall) {
		if a, ok := c.Out.(*intake.SecretAnswer); ok {
			*a = intake.SecretAnswer{ID: intakeTestID(intake.ScopeShared), Version: "2", Created: true}
		}
	}
	cases := []struct {
		name  string
		argv  []string
		fixt  func(t *testing.T) func(secretsIntakeCall)
		calls int
	}{
		{
			name: "secrets user set",
			argv: []string{"secrets", "user", "set", "github-token"},
			fixt: func(t *testing.T) func(secretsIntakeCall) {
				isolateProjects(t, t.TempDir())
				writeStandaloneIntakeProject(t, "aurora", intakeTestIntakeURL)
				return intakeAnswerFor(intake.ScopeUser)
			},
			calls: 1,
		},
		{
			name: "secrets shared set",
			argv: []string{"secrets", "shared", "set", "github-token"},
			fixt: func(t *testing.T) func(secretsIntakeCall) {
				isolateProjects(t, t.TempDir())
				writeStandaloneIntakeProject(t, "aurora", intakeTestIntakeURL)
				return intakeAnswerFor(intake.ScopeShared)
			},
			calls: 1,
		},
		{
			name: "a workflow's secrets set",
			argv: []string{"secrets", "set", "npm-token"},
			fixt: func(t *testing.T) func(secretsIntakeCall) {
				standaloneWorkflowIntakeFixture(t)
				appCheckout(t)
				return intakeAnswerForID(secretname.ProjectPrefix + "npm-token")
			},
			calls: 1,
		},
		{
			name: "accounts pool contribute",
			argv: []string{"accounts", "pool", "contribute", "--to", "team", "--member", "alice"},
			fixt: func(t *testing.T) func(secretsIntakeCall) {
				isolateProjects(t, t.TempDir())
				writeStandaloneIntakeProject(t, "aurora", intakeTestIntakeURL)
				return answerShared
			},
			calls: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			answer := tc.fixt(t)
			seen := fakeIntakeCalls(t, answer)
			_, errOut, err := executeStdin(t, intakeTestValue+"\n", tc.argv...)
			if err != nil {
				t.Fatalf("%s: %v (%s)", tc.name, err, errOut)
			}
			if len(*seen) != tc.calls {
				t.Fatalf("%s made %d intake calls, want the one that stored the value", tc.name, len(*seen))
			}
			if !strings.Contains(errOut, intakeWaitsLine) {
				t.Errorf("%s does not say on stderr what the stored value waits for: %q", tc.name, errOut)
			}
			// The line names what CredentialsInstallationFacts still refuses,
			// derived from it and never a hard-coded reason (R10): the fixture
			// names no Firebase backend, which is the refusal the line carries.
			if !strings.Contains(errOut, "Firebase") {
				t.Errorf("%s does not name what still refuses the credentials service: %q", tc.name, errOut)
			}
		})
	}
}

// TestIntakeWriteSaysNothingWithTheService: on an installation whose config
// names a credentials service, the value a writer stored through the intake is
// served, and no writer says otherwise: the line is for the installation whose
// intake stands alone, and printing it beside the service would be a false
// account of what was written (R10).
func TestIntakeWriteSaysNothingWithTheService(t *testing.T) {
	answerShared := func(c secretsIntakeCall) {
		if a, ok := c.Out.(*intake.SecretAnswer); ok {
			*a = intake.SecretAnswer{ID: intakeTestID(intake.ScopeShared), Version: "2", Created: true}
		}
	}
	cases := []struct {
		name string
		argv []string
		fixt func(t *testing.T) func(secretsIntakeCall)
	}{
		{
			name: "secrets user set",
			argv: []string{"secrets", "user", "set", "github-token"},
			fixt: func(t *testing.T) func(secretsIntakeCall) {
				intakeFixture(t)
				return intakeAnswerFor(intake.ScopeUser)
			},
		},
		{
			name: "secrets shared set",
			argv: []string{"secrets", "shared", "set", "github-token"},
			fixt: func(t *testing.T) func(secretsIntakeCall) {
				intakeFixture(t)
				return intakeAnswerFor(intake.ScopeShared)
			},
		},
		{
			name: "a workflow's secrets set",
			argv: []string{"secrets", "set", "npm-token"},
			fixt: func(t *testing.T) func(secretsIntakeCall) {
				secretsFixture(t)
				projectSecretFixture(t, "workflow_secrets:\n  npm-token: { allow_data_to: [acme/app] }\n")
				appCheckout(t)
				return intakeAnswerForID(secretname.ProjectPrefix + "npm-token")
			},
		},
		{
			name: "accounts pool contribute",
			argv: []string{"accounts", "pool", "contribute", "--to", "team", "--member", "alice"},
			fixt: func(t *testing.T) func(secretsIntakeCall) {
				intakeFixture(t)
				return answerShared
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			answer := tc.fixt(t)
			seen := fakeIntakeCalls(t, answer)
			_, errOut, err := executeStdin(t, intakeTestValue+"\n", tc.argv...)
			if err != nil {
				t.Fatalf("%s: %v (%s)", tc.name, err, errOut)
			}
			if len(*seen) != 1 {
				t.Fatalf("%s made %d intake calls, want the one that stored the value", tc.name, len(*seen))
			}
			if strings.Contains(errOut, intakeWaitsLine) {
				t.Errorf("%s says a stored value waits for a credentials service that its config already names: %q", tc.name, errOut)
			}
		})
	}
}
