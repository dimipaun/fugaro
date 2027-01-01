package cli

//fugaro:labels login

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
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
	"golang.org/x/oauth2"
	"google.golang.org/api/impersonate"
	"google.golang.org/api/option"
	runapi "google.golang.org/api/run/v2"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/computersession"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/googlecred"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mailbox/keychain"
	"github.com/dimipaun/fugaro/internal/personsession"
)

const seamProject = "fugaro-belong"

// seamService answers the sign-in service's calls and Firebase's.
type seamService struct {
	role     accesslib.Role
	door     string // the private service it lends a front-door token for
	lifetime time.Duration
	refused  bool
	lent     int
}

func (s *seamService) person() string {
	return "h." + base64.RawURLEncoding.EncodeToString([]byte(`{"iss":"https://securetoken.google.com/fp","sub":"uid-1"}`)) + ".s"
}

func (s *seamService) RoundTrip(r *http.Request) (*http.Response, error) {
	answer := func(status int, v any) (*http.Response, error) {
		data, _ := json.Marshal(v)
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(data)), Request: r}, nil
	}
	if r.URL.Host == "identitytoolkit.googleapis.com" {
		return answer(200, map[string]string{"idToken": s.person(), "expiresIn": "3600"})
	}
	if s.refused {
		return answer(403, computersession.Error{Code: computersession.CodeSignInAgain})
	}
	if r.URL.Path == computersession.RouteChallenge {
		return answer(200, computersession.ChallengeResponse{Challenge: "challenge-1"})
	}
	s.lent++
	tokens := computersession.Tokens{
		RefreshToken: fmt.Sprint("refresh-", s.lent), Role: s.role, Email: "ana@example.com", Sub: "100200300",
		AccessToken: fmt.Sprint("access-", s.lent), ExpiresAt: time.Now().Add(s.lifetime), CustomToken: "custom",
		FrontDoor: map[string]string{s.door: "door-token"},
	}
	switch r.URL.Path {
	case computersession.RouteLogin:
		return answer(200, computersession.LoginResponse{Tokens: tokens, ProjectID: "belong", GCPProject: seamProject, APIKey: "web-key"})
	case computersession.RouteRefresh:
		return answer(200, tokens)
	}
	return answer(404, computersession.Error{})
}

// seamWorld is a computer with no Google credential, a project one can sign in
// to, and an empty keychain. reads counts how often the keychain was opened.
func seamWorld(t *testing.T) (lc *localcfg.Config, svc *seamService, reads *int) {
	t.Helper()
	dir := t.TempDir()
	isolateProjects(t, dir)
	t.Setenv(personADCPathEnv, "")
	t.Setenv("CLOUDSDK_CONFIG", filepath.Join(dir, "gcloud"))
	store, reads := &keychain.Fake{}, new(int)
	svc = &seamService{role: accesslib.RoleOperator, door: pairInviteCredentialsURL, lifetime: computersession.AccessTokenLifetime}
	oldStore, oldTransport, oldConverge := personsession.Keychain, personsession.Transport, convergeRun.Load()
	t.Cleanup(func() {
		personsession.Keychain, personsession.Transport = oldStore, oldTransport
		convergeRun.Store(oldConverge)
		googlecred.Reset()
	})
	personsession.Keychain = func() keychain.Store { *reads++; return store }
	personsession.Transport = svc
	convergeRun.Store(false)
	googlecred.Reset()
	return seamConfig("belong", seamProject, pairInviteCredentialsURL), svc, reads
}

func seamConfig(name, project, service string) *localcfg.Config {
	return &localcfg.Config{Name: name, GCPProject: project, User: "someone@else.example",
		CredentialsService: &localcfg.CredentialsService{URL: service},
		Budget:             &localcfg.Budget{RTDBURL: "https://" + project + "-default-rtdb.firebaseio.com"}}
}

func seamSignIn(t *testing.T) {
	t.Helper()
	login, err := personsession.Begin(t.Context(), loginEndpointURL)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := login.Finish(t.Context(), "assertion", "", "", "test")
	if err == nil {
		err = login.Store(t.Context(), answer)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func seamGcloudLogin(t *testing.T) {
	t.Helper()
	path, err := adcFile()
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o700)
	}
	if err == nil {
		err = os.WriteFile(path, []byte(`{"type":"authorized_user"}`), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestSeamOrder(t *testing.T) {
	for name, c := range map[string]struct {
		signedIn, gcloud, env, converge, noKeychain bool
		session                                     bool
		reads                                       int
	}{
		"nothing":                       {reads: 1},
		"a session":                     {signedIn: true, session: true, reads: 1},
		"a session and gcloud":          {signedIn: true, gcloud: true, session: true, reads: 1},
		"gcloud alone, no keychain":     {gcloud: true},
		"the environment before all":    {signedIn: true, env: true},
		"setup acts as gcloud's login":  {signedIn: true, gcloud: true, converge: true},
		"setup with a session alone":    {signedIn: true, converge: true, session: true, reads: 1},
		"a computer with no keychain":   {noKeychain: true, reads: 1},
		"no keychain, and gcloud there": {noKeychain: true, gcloud: true},
	} {
		t.Run(name, func(t *testing.T) {
			lc, _, reads := seamWorld(t)
			if c.signedIn {
				seamSignIn(t)
			}
			if c.gcloud {
				seamGcloudLogin(t)
			}
			if c.env {
				t.Setenv(personADCPathEnv, "/nonexistent/key.json")
			}
			if c.noKeychain {
				personsession.Keychain = func() keychain.Store { *reads++; return &keychain.Fake{Backend: keychain.ErrBackend} }
			}
			convergeRun.Store(c.converge)
			*reads = 0
			registerSession(lc)
			if *reads != 0 {
				t.Error("selecting a project read the keychain")
			}
			for _, address := range []string{seamProject, lc.BucketURL(), lc.CredentialsService.URL, lc.Budget.RTDBURL,
				strings.Replace(lc.CredentialsService.URL, "credentials", "intake", 1)} {
				if got := googlecred.For(address) != nil; got != c.session {
					t.Errorf("%s is on a session: %v, want %v", address, got, c.session)
				}
			}
			if *reads != c.reads {
				t.Errorf("the keychain was opened %d times, want %d", *reads, c.reads)
			}
		})
	}
}

func TestAdminWithGcloudUsesGcloud(t *testing.T) {
	for _, gcloud := range []bool{true, false} {
		lc, svc, _ := seamWorld(t)
		svc.role = accesslib.RoleAdmin
		seamSignIn(t)
		if gcloud {
			seamGcloudLogin(t)
		}
		registerSession(lc)
		if got := sessionOf(lc) != nil; got == gcloud {
			t.Errorf("an admin with gcloud %v is on a session: %v", gcloud, got)
		}
	}
}

// TestSeamKeepsProjectsApart: the daemon serves several projects in one process.
func TestSeamKeepsProjectsApart(t *testing.T) {
	lc, _, _ := seamWorld(t)
	seamSignIn(t)
	other := seamConfig("other", "other-project", "https://fugaro-credentials-zzzzz-uc.a.run.app")
	registerSession(lc)
	registerSession(other)
	if sessionOf(lc) == nil {
		t.Fatal("the signed-in project has no session")
	}
	for _, address := range []string{other.GCPProject, other.BucketURL(), other.CredentialsService.URL, other.Budget.RTDBURL} {
		if googlecred.For(address) != nil {
			t.Errorf("%s answers with another project's session", address)
		}
	}
}

func TestSeamNeedsAServiceToSignInAt(t *testing.T) {
	lc, _, reads := seamWorld(t)
	seamSignIn(t)
	*reads = 0
	lc.CredentialsService = nil
	registerSession(lc)
	if sessionOf(lc) != nil || *reads != 0 {
		t.Errorf("a project with no service has a session, keychain opened %d times", *reads)
	}
}

func TestSeamRenewsAHeldSource(t *testing.T) {
	lc, svc, _ := seamWorld(t)
	svc.lifetime = time.Minute // under the margin a token is renewed at
	seamSignIn(t)
	registerSession(lc)
	ctx, cancel := context.WithCancel(t.Context())
	src, err := googlecred.TokenSource(ctx, lc.Budget.RTDBURL)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	first, err := src.Token()
	if err != nil {
		t.Fatal(err)
	}
	second, err := src.Token()
	if err != nil || first.AccessToken == second.AccessToken {
		t.Errorf("the source gave %v twice, %v", first, err)
	}
}

// TestSeamClients: the shared clients carry the session's token, and name no
// quota project, which its account may not hold.
func TestSeamClients(t *testing.T) {
	seen := map[string]http.Header{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen[r.URL.Path] = r.Header.Clone()
		_, _ = w.Write([]byte("{}"))
	}))
	defer srv.Close()
	lc, _, _ := seamWorld(t)
	seamSignIn(t)
	registerSession(lc)
	lc.Endpoints.Run, lc.Region = srv.URL, "us-east5"
	for name, call := range map[string]func() error{
		"doctor": func() error {
			svc, err := runapi.NewService(t.Context(), doctorAPIOpts(lc, srv.URL)...)
			if err == nil {
				_, err = svc.Projects.Locations.Services.Get("projects/p/locations/l/services/doctor").Do()
			}
			return err
		},
		"the retried read": func() error {
			_, err := installationCredentialsServiceURI(t.Context(), lc)
			return err
		},
		"the backend": func() error {
			be, err := gcp.New(t.Context(), gcpOptions(lc))
			if err == nil {
				_, err = be.List(t.Context(), backend.ListFilter{})
			}
			return err
		},
	} {
		clear(seen)
		err := call()
		if len(seen) == 0 {
			t.Errorf("%s made no call: %v", name, err)
		}
		for path, h := range seen {
			if h.Get("Authorization") != "Bearer access-1" || h.Get("X-Goog-User-Project") != "" {
				t.Errorf("%s: %s carried %q for %q", name, path, h.Get("Authorization"), h.Get("X-Goog-User-Project"))
			}
		}
	}
}

func TestRequestedByIsThePersonNotTheAccount(t *testing.T) {
	const person = "ana@example.com"
	lc, _, _ := seamWorld(t)
	seamSignIn(t)
	registerSession(lc)
	sharedAccount := func(context.Context) (string, error) { return "", accesslib.ErrServiceAccount }
	for name, who := range map[string]func() (string, error){
		"requested_by": func() (string, error) { return lc.Me(t.Context()) },
		"the login":    func() (string, error) { return authenticatedUser(t.Context(), lc) },
		"the member": func() (string, error) {
			m, err := callerOf(t.Context(), lc, sharedAccount)
			return strings.TrimPrefix(m, "user:"), err
		},
		"the relay": func() (string, error) { return personEmailOf(lc.CredentialsService.URL, "opaque"), nil },
	} {
		if got, err := who(); err != nil || got != person {
			t.Errorf("%s is %q, %v", name, got, err)
		}
	}
	if who := launcherPrincipals(t.Context(), lc.CredentialsService.URL); len(who) != 1 || who[0].ID != "100200300" {
		t.Errorf("the launcher's principal is %+v", who)
	}
	// Work already queued is under the configured name, so signing in keeps it.
	for user, want := range map[string]string{"someone@else.example": "someone@else.example", "": person} {
		c := *lc
		c.User = user
		if got, err := queuePerson(t.Context(), &c); err != nil || got != want {
			t.Errorf("the queue of user %q is %q, %v", user, got, err)
		}
	}
	// Without a session everything is as it was.
	googlecred.Reset()
	if got, err := lc.Me(t.Context()); err != nil || got != "someone@else.example" {
		t.Errorf("requested_by with no session is %q, %v", got, err)
	}
	if _, err := callerOf(t.Context(), lc, sharedAccount); !errors.Is(err, accesslib.ErrServiceAccount) {
		t.Errorf("a real service account answered %v", err)
	}
}

// TestSessionPersonCalls is TestPersonCallsPresentTheTokenInBothHeaders for a
// session: the shared account's token opens the door, the person's names them.
func TestSessionPersonCalls(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		http.Error(w, `{"error":"x","message":"x"}`, http.StatusForbidden)
	}))
	defer srv.Close()
	_, svc, _ := seamWorld(t)
	svc.door = srv.URL
	seamSignIn(t)
	googlecred.Register(seamProject, func() googlecred.Provider { return openSession(seamProject) }, srv.URL)
	(&personGcloudStub{lookPathErr: errors.New("gcloud was asked")}).use(t)
	_ = cancelPauseOver(t.Context(), srv.URL, credsvc.PauseCancelRequest{Slug: "a", Run: "20261120-090000-abcd"})
	if a, p := got.Get("Authorization"), got.Get(credsvc.HeaderPersonIdentity); a != "Bearer door-token" || p != svc.person() {
		t.Errorf("Authorization %q, person %q", a, p)
	}
	// Signing in again proves nothing with the session it replaces.
	login := newLoginCmd()
	(&cobra.Command{Use: "fugaro"}).AddCommand(login)
	if m, err := personIdentity(withManagedCommand(t.Context(), login), srv.URL, "x"); err == nil {
		t.Errorf("fugaro login got the session's own token: %v", m.Token == svc.person())
	}
}

func TestSeamChecksTheAddressFirst(t *testing.T) {
	lc, _, _ := seamWorld(t)
	seamSignIn(t)
	registerSession(lc)
	refusal := errors.New("not the installation's own")
	a := newSharedAddress(lc, func() io.Writer { return io.Discard })
	t.Cleanup(func() { forgetSharedAddress(lc.CredentialsService.URL) })
	a.start.Do(func() { a.err = refusal; close(a.done) })
	if _, err := personIdentity(t.Context(), lc.CredentialsService.URL, "x"); !errors.Is(err, refusal) {
		t.Errorf("a session's token was minted for a refused address: %v", err)
	}
}

// TestSeamEndedSessionPassesNoAddress: a check an ended session could not make is
// no pass, or a gcloud token could follow it to an address nobody checked.
func TestSeamEndedSessionPassesNoAddress(t *testing.T) {
	lc, svc, _ := seamWorld(t)
	svc.lifetime = time.Minute // under the margin a token is renewed at
	seamSignIn(t)
	registerSession(lc)
	svc.refused = true
	lc.Region, lc.Endpoints.Run = "us-east5", "http://127.0.0.1:1"
	var note strings.Builder
	err := verifyInstallationServiceAddress(t.Context(), lc, &note)
	if err == nil || err.Error() != "not signed in: run fugaro login" || note.Len() != 0 {
		t.Errorf("an ended session: %v, note %q", err, note.String())
	}
}

// TestSeamUpdateLogin: whose login a signed-in operator's update acts with.
func TestSeamUpdateLogin(t *testing.T) {
	lapsed := &oauth2.RetrieveError{Response: &http.Response{StatusCode: http.StatusBadRequest}}
	unread := callerRoleAnswer{Converges: true}
	owner := callerRoleAnswer{Member: "user:owner@example.com", Role: whoamiRoleNone, Converges: true}
	for name, c := range map[string]struct {
		login   error
		gcloud  callerRoleAnswer
		role    accesslib.Role
		flag    string
		linked  bool
		session bool
		why     string
	}{
		"a lapsed gcloud login": {login: lapsed, role: accesslib.RoleOperator, session: true,
			why: "your gcloud login has ended"},
		"a login with no access": {gcloud: unread, role: accesslib.RoleOperator, session: true,
			why: "your gcloud login could not read a role on this project"},
		"a project only a link names": {gcloud: owner, role: accesslib.RoleOperator, linked: true, session: true,
			why: "a sign-in link named this project, and you have not confirmed it for gcloud"},
		"an owner with no admin grant":   {gcloud: owner, role: accesslib.RoleOperator},
		"an admin's lapsed login":        {login: lapsed, role: accesslib.RoleAdmin},
		"a flag the machine cannot take": {login: lapsed, role: accesslib.RoleOperator, flag: "repo"},
	} {
		t.Run(name, func(t *testing.T) {
			lc, svc, _ := seamWorld(t)
			svc.role = c.role
			seamSignIn(t)
			seamGcloudLogin(t)
			stubGoogleToken(t, c.login)
			old := gcloudRole
			gcloudRole = func(context.Context, *localcfg.Config) callerRoleAnswer {
				if c.linked {
					t.Error("gcloud's token went to a project only a link names")
				}
				return c.gcloud
			}
			if c.linked {
				if err := localcfg.NoteLinkWritten(os.Getenv, seamProject); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() { gcloudRole = old })
			cmd := newUpdateCmd()
			cmd.SetContext(t.Context())
			if c.flag != "" {
				if err := cmd.Flags().Set(c.flag, "true"); err != nil {
					t.Fatal(err)
				}
			}
			convergeRun.Store(true)
			registerSession(lc)
			if sessionOf(lc) != nil {
				t.Fatal("update began on the session")
			}
			who := updateOnSession(cmd, lc)
			if (who != nil) != c.session || (sessionOf(lc) != nil) != c.session {
				t.Fatalf("update acts as %+v, on a session %v; want %v", who, sessionOf(lc) != nil, c.session)
			}
			if c.session && *who != (callerRoleAnswer{Member: "user:ana@example.com", Role: "operator", Why: c.why}) {
				t.Errorf("update acts as %+v", who)
			}
		})
	}
}

func TestSignInRefusals(t *testing.T) {
	lc, svc, _ := seamWorld(t)
	stubGoogleToken(t, errNoGoogleLogin)
	registerSession(lc)
	want := func(when string, err error, words string) {
		t.Helper()
		if err == nil || err.Error() != words {
			t.Errorf("%s: %v, want %q", when, err, words)
		}
	}
	want("no credential", checkSignIn(t.Context(), lc), "not signed in: run fugaro login")
	want("setup", checkGoogleLogin(t.Context(), lc), "not signed in to Google: run gcloud auth application-default login")
	want("no service", checkSignIn(t.Context(), &localcfg.Config{}), "not signed in to Google: run gcloud auth application-default login")

	googlecred.Reset()
	svc.lifetime = time.Minute
	seamSignIn(t)
	registerSession(lc)
	if err := checkSignIn(t.Context(), lc); err != nil {
		t.Errorf("a session: %v", err)
	}
	svc.refused = true
	want("an ended session", checkSignIn(t.Context(), lc), "not signed in: run fugaro login")

	googlecred.Reset()
	seamGcloudLogin(t)
	if err := os.RemoveAll(filepath.Join(mustCacheDir(t), "fugaro", "sessions")); err != nil {
		t.Fatal(err)
	}
	registerSession(lc)
	want("a refused gcloud login", checkSignIn(t.Context(), lc), "not signed in to Google: run gcloud auth application-default login")
}

func mustCacheDir(t *testing.T) string {
	t.Helper()
	dir, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSeamDaemonIdentity(t *testing.T) {
	lc, _, _ := seamWorld(t)
	seamSignIn(t)
	registerSession(lc)
	old := orchestratorImpersonatedIDToken
	t.Cleanup(func() { orchestratorImpersonatedIDToken = old })
	asked := false
	orchestratorImpersonatedIDToken = func(_ context.Context, c impersonate.IDTokenConfig, _ ...option.ClientOption) (oauth2.TokenSource, error) {
		asked = c.IncludeEmail && c.Audience == lc.CredentialsService.URL
		return oauth2.StaticTokenSource(&oauth2.Token{}), nil
	}
	id := orchestratorIdentity{url: lc.CredentialsService.URL, account: "daemon@" + seamProject + ".iam.gserviceaccount.com"}
	if _, err := orchestratorIDTokenSource(t.Context(), id); err != nil || !asked {
		t.Errorf("the daemon's identity on a session: %v, asked %v", err, asked)
	}
}

// defaultCredentialFiles look a credential up themselves: they run in the cloud,
// or they are setup's and update's and act as the person's own Google account.
var defaultCredentialFiles = []string{
	"internal/googlecred/googlecred.go", // the seam
	"internal/access/resolve.go",        // callerOf stands before it
	"internal/budget/buildcost.go",      // a job's, by ServiceAccount
	"internal/cli/google_login.go", "internal/cli/init_members.go",
	"internal/cli/orchestrator_identity.go", // a session stands before it
	"internal/cli/managed_apply.go",
	"internal/cli/init_firebase.go", "internal/cli/init_images.go", "internal/cli/update_catalog_armhalf.go",
	"internal/cli/credentials_serve.go", "internal/cli/orchestrator_serve.go", "internal/cli/voice_serve.go",
	"internal/cli/history.go", "internal/cli/history_rollover.go",
	"internal/credsvc/identity_sign.go", "internal/credsvc/storagetoken.go", "internal/credsvc/vertex.go",
	"internal/runner/gateway.go", "internal/voicesvc/provider.go",
	"ee/coordinator/cli/coordinator.go", "ee/coordinator/cli/coordinator_serve.go",
	"ee/identitysvc/cmd/identitysvc/main.go", "ee/keyservice/deletion.go",
}

// TestNoStrayDefaultCredentials: a person's command takes its credential from
// googlecred. A reference counts and not only a call, since a variable may hold
// the function.
func TestNoStrayDefaultCredentials(t *testing.T) {
	root := filepath.Join("..", "..")
	var found []string
	for _, dir := range []string{"internal", "ee", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				if d != nil && d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return err
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			if usesDefaultCredentials(f) {
				rel, err := filepath.Rel(root, path)
				found = append(found, filepath.ToSlash(rel))
				return err
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range found {
		if !slices.Contains(defaultCredentialFiles, f) {
			t.Errorf("%s looks up Google's default credentials: use googlecred, or list it here with why", f)
		}
	}
	for _, f := range defaultCredentialFiles {
		if !slices.Contains(found, f) {
			t.Errorf("%s looks up no default credentials: take it off the list", f)
		}
	}
}

func usesDefaultCredentials(f *ast.File) (uses bool) {
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		x, ok := sel.X.(*ast.Ident)
		if ok && x.Name == "google" && slices.Contains([]string{"DefaultTokenSource", "FindDefaultCredentials", "DefaultClient",
			"DefaultTokenSourceWithParams", "FindDefaultCredentialsWithParams"}, sel.Sel.Name) {
			uses = true
		}
		return true
	})
	return uses
}

func TestAnAddressTwoProjectsNameGetsNoToken(t *testing.T) {
	lc, _, _ := seamWorld(t)
	(&personGcloudStub{configOut: personGcloudLoggedIn, tokenOut: gcloudTokenFixture}).use(t)
	registerSession(lc)
	if _, err := personIdentity(t.Context(), lc.CredentialsService.URL, "x"); err != nil {
		t.Fatal(err)
	}
	registerSession(seamConfig("other", "other-project", lc.CredentialsService.URL))
	if _, err := personIdentity(t.Context(), lc.CredentialsService.URL, "x"); err == nil || !strings.Contains(err.Error(), "two projects") {
		t.Errorf("a token was minted for it: %v", err)
	}
	if err := launchAskRefusal(t, lc.CredentialsService.URL); err == nil || !strings.Contains(err.Error(), "two projects") {
		t.Errorf("a launch asked it: %v", err)
	}
}

// Whoever signed in with `fugaro login` is told to do that again, and never to
// run gcloud, by the daemon and the verifier.
func TestAnEndedSessionNamesFugaroLogin(t *testing.T) {
	lc, svc, _ := seamWorld(t)
	svc.lifetime = time.Minute // under the margin a token is renewed at
	seamSignIn(t)
	registerSession(lc)
	mint := (&orchestratorMintStub{sourceErr: errors.New("impersonate: status code 403: denied")}).use(t)
	id := orchestratorIdentity{url: lc.CredentialsService.URL, account: "daemon@" + seamProject + ".iam.gserviceaccount.com"}
	if _, err := orchestratorIDToken(t.Context(), id); err == nil || !strings.Contains(err.Error(), "admin") {
		t.Errorf("a sign-in that may not act as the daemon: %v", err)
	}
	mint.sourceErr = errors.New("impersonate: unable to generate ID token: the network timed out")
	if _, err := orchestratorIDToken(t.Context(), id); err == nil || !strings.Contains(err.Error(), "timed out") || strings.Contains(err.Error(), "gcloud") || ExitCode(err) != ExitRemoteError {
		t.Errorf("a network failure: %v", err)
	}
	svc.refused = true
	_, daemon := orchestratorIDToken(t.Context(), id)
	_, verifier := impersonateVerifier(t.Context(), sessionOf(lc).TokenSource(t.Context()), "verifier@example.com", nil)
	for who, err := range map[string]error{"the daemon": daemon, "the verifier": verifier} {
		if err == nil || !strings.Contains(err.Error(), "run fugaro login") || strings.Contains(err.Error(), "gcloud") {
			t.Errorf("%s: %v", who, err)
		}
	}
}
