package cli

//fugaro:labels login

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/computersession"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/googlecred"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mailbox/keychain"
	"github.com/dimipaun/fugaro/internal/mobilesession"
	"github.com/dimipaun/fugaro/internal/personsession"
	"github.com/dimipaun/fugaro/internal/testutil"
)

const loginEndpointURL = "https://fugaro-mobile-abcde-uc.a.run.app"

// loginWorld is a computer at a person's terminal, with a fake keychain and
// browser and the project's sign-in service.
type loginWorld struct {
	t      *testing.T
	store  *keychain.Fake
	config string
	// endpoint, project and gcp are the sign-in address and the project it answers for.
	endpoint, project, gcp string
	google                 *e2eKey
	// claims changes the front-door token's claims; frontDoor replaces the map.
	claims    func(map[string]any)
	frontDoor map[string]string
	// service is the address the front-door token is lent under.
	service string
	role    accesslib.Role
	refuse  computersession.Code
	logins  []computersession.LoginRequest
	proofs  []string
	logouts int
	pages   []string
	// answer is what the page sends to the loopback address, less the state.
	answer url.Values
	state  func(string) string
}

func newLoginWorld(t *testing.T) *loginWorld {
	t.Helper()
	noAgentSession(t)
	fakeTerminal(t)
	dir := t.TempDir()
	isolateProjects(t, dir)
	t.Setenv("HOME", dir)
	t.Setenv("FUGARO_CONFIG", "")
	t.Setenv(personADCPathEnv, "")
	t.Setenv("CLOUDSDK_CONFIG", filepath.Join(dir, "gcloud"))
	googlecred.Reset()
	t.Cleanup(googlecred.Reset)
	t.Chdir(dir)
	w := &loginWorld{
		t: t, store: &keychain.Fake{}, answer: url.Values{"assertion": {"signed.by.page"}}, state: func(s string) string { return s },
		service: pairInviteCredentialsURL, role: "operator", endpoint: loginEndpointURL, project: "belong", gcp: "fugaro-belong",
		config: validShared() + "user: someone@else.example\ncredentials_service:\n    url: " + pairInviteCredentialsURL + "\n",
	}
	w.google = newE2EKey(t, "google-1")
	t.Cleanup(checkoutNamedProjects.Clear)
	oldKeys := loginGoogleKeys
	t.Cleanup(func() { loginGoogleKeys = oldKeys })
	loginGoogleKeys = w.google
	oldStore, oldTransport, oldOpen, oldWait := personsession.Keychain, personsession.Transport, loginOpenBrowser, loginWait
	t.Cleanup(func() {
		personsession.Keychain, personsession.Transport, loginOpenBrowser, loginWait = oldStore, oldTransport, oldOpen, oldWait
	})
	personsession.Keychain = func() keychain.Store { return w.store }
	personsession.Transport = w
	loginOpenBrowser = w.browse
	(&personGcloudStub{lookPathErr: errors.New("no gcloud")}).use(t)
	personADCDocumentStub(t, "")
	// A sign-in installs the plugin: never the developer's.
	noClaudeOnPath(t)
	return w
}

// browse is the page: it reads the fragment and calls the loopback address.
func (w *loginWorld) browse(page string) error {
	w.pages = append(w.pages, page)
	_, fragment, _ := strings.Cut(page, "#")
	raw, err := base64.RawURLEncoding.DecodeString(fragment)
	if err != nil {
		return err
	}
	var req struct {
		Port  int    `json:"port"`
		State string `json:"state"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return err
	}
	q := url.Values{"state": {w.state(req.State)}}
	for k, v := range w.answer {
		q[k] = v
	}
	resp, err := http.Get("http://127.0.0.1:" + strconv.Itoa(req.Port) + "/done?" + q.Encode())
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.Request.URL.RawQuery != "" {
		w.t.Errorf("the assertion stays in the address the browser keeps: %s", resp.Request.URL)
	}
	return nil
}

func (w *loginWorld) RoundTrip(r *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(r.Body)
	answer := func(status int, v any) (*http.Response, error) {
		data, _ := json.Marshal(v)
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(data))), Request: r}, nil
	}
	if r.URL.Scheme+"://"+r.URL.Host != w.endpoint || r.Header.Get("Authorization") != "" {
		w.t.Errorf("an unexpected call to %s", r.URL)
	}
	switch r.URL.Path {
	case computersession.RouteChallenge:
		return answer(200, computersession.ChallengeResponse{Challenge: "challenge-1"})
	case computersession.RouteLogin:
		var in computersession.LoginRequest
		_ = json.Unmarshal(body, &in)
		w.logins = append(w.logins, in)
		w.proofs = append(w.proofs, r.Header.Get("X-Fugaro-Person-Identity"))
		if w.refuse != "" {
			return answer(403, computersession.Error{Code: w.refuse, Message: "no"})
		}
		claims := map[string]any{
			"iss": "https://accounts.google.com", "aud": pairInviteCredentialsURL, "email_verified": true,
			"email": computersession.OperatorAccountID + "@fugaro-belong.iam.gserviceaccount.com",
			"iat":   time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
		}
		if w.claims != nil {
			w.claims(claims)
		}
		frontDoor := map[string]string{w.service: w.google.sign(w.t, claims)}
		if w.frontDoor != nil {
			frontDoor = w.frontDoor
		}
		return answer(200, computersession.LoginResponse{
			Tokens: computersession.Tokens{
				RefreshToken: "refresh-1", Role: w.role, Email: "ana@example.com", Sub: "100200300",
				AccessToken: "access-1", ExpiresAt: time.Now().Add(computersession.AccessTokenLifetime), CustomToken: "custom", FrontDoor: frontDoor,
			},
			ProjectID: w.project, GCPProject: w.gcp, Region: "us-east5", APIKey: "web-key", Config: w.config,
		})
	case computersession.RouteLogout:
		w.logouts++
		return answer(200, computersession.LogoutResponse{})
	}
	return answer(404, computersession.Error{})
}

func loginLink(t *testing.T, endpoint string) string {
	t.Helper()
	data, err := json.Marshal(mobilesession.InviteLink{V: mobilesession.InviteLinkVersion, Endpoint: endpoint, Nonce: "nonce-1"})
	if err != nil {
		t.Fatal(err)
	}
	return mobilesession.InviteLinkBase + "#" + base64.RawURLEncoding.EncodeToString(data)
}

func (w *loginWorld) configPath() string {
	w.t.Helper()
	path, err := localcfg.ProjectPath(os.Getenv, "belong")
	if err != nil {
		w.t.Fatal(err)
	}
	return path
}

func (w *loginWorld) writeConfig(text string) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(w.configPath()), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(w.configPath(), []byte(text), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *loginWorld) held() bool {
	w.t.Helper()
	_, ok, err := personsession.Open(w.t.Context(), "fugaro-belong")
	if err != nil {
		w.t.Fatal(err)
	}
	return ok
}

func TestLoginWithALink(t *testing.T) {
	w := newLoginWorld(t)
	out, errOut, err := execute(t, "login", loginLink(t, "https://FUGARO-mobile-abcde-uc.a.run.app:443/"))
	if err != nil {
		t.Fatal(err)
	}
	if out != "Signed in to belong (GCP project fugaro-belong) as ana@example.com (operator)\n" || !strings.Contains(errOut, "sign in at fugaro-mobile-abcde-uc.a.run.app.") {
		t.Errorf("stdout %q, stderr %q", out, errOut)
	}
	in := w.logins[0]
	if in.Nonce != "nonce-1" || in.Assertion != "signed.by.page" || w.proofs[0] != "" {
		t.Errorf("sent %+v with proof %q", in, w.proofs[0])
	}
	lc, err := localcfg.Load(w.configPath())
	if err != nil || lc.GCPProject != "fugaro-belong" || lc.User != "" {
		t.Errorf("the config is %+v, %v", lc, err)
	}
	if !w.held() {
		t.Error("no session is held")
	}
	// The next sign-in needs no link, and replaces the session.
	if _, _, err := execute(t, "login", "--project", "belong"); err != nil {
		t.Fatal(err)
	}
	if len(w.logins) != 2 || w.logins[1].Nonce != "" || w.logouts != 1 {
		t.Errorf("the second sign-in sent %+v, ending %d", w.logins[1:], w.logouts)
	}
}

func TestLoginWithGcloudProof(t *testing.T) {
	w := newLoginWorld(t)
	(&personGcloudStub{configOut: personGcloudLoggedIn, tokenOut: "google.id.token\n"}).use(t)
	before := w.config
	w.writeConfig(before)
	if _, _, err := execute(t, "login", "--project", "belong"); err != nil {
		t.Fatal(err)
	}
	if w.proofs[0] != "google.id.token" || w.logins[0].Nonce != "" {
		t.Errorf("sent %+v with proof %q", w.logins[0], w.proofs[0])
	}
	if now, err := os.ReadFile(w.configPath()); err != nil || string(now) != before {
		t.Errorf("the config changed: %v", err)
	}
	// A link's host never gets it.
	if _, _, err := execute(t, "login", loginLink(t, loginEndpointURL)); err != nil {
		t.Fatal(err)
	}
	if w.proofs[1] != "" {
		t.Error("the Google token went to a link's address")
	}
}

func TestLoginNeedsAFirstLink(t *testing.T) {
	w := newLoginWorld(t)
	_, _, err := execute(t, "login")
	if err == nil || !strings.Contains(err.Error(), "the link an admin sent you") {
		t.Errorf("no project and no link: %v", err)
	}
	w.refuse = computersession.CodeNeedsLink
	w.writeConfig(w.config)
	_, _, err = execute(t, "login", "--project", "belong")
	if err == nil || !strings.Contains(err.Error(), "admin's link") || w.held() {
		t.Errorf("a service that wants a link: %v", err)
	}
	w.refuse = computersession.CodeSignInAgain
	if _, _, err = execute(t, "login", "--project", "belong"); err == nil || strings.Contains(err.Error(), "session is over") {
		t.Errorf("an assertion that came too late: %v", err)
	}
}

func TestLoginRefusesABadLink(t *testing.T) {
	w := newLoginWorld(t)
	links := []string{"https://join.fugaro.dev/", "https://evil.example/#e30", loginLink(t, loginEndpointURL)[:60], mobilesession.InviteLinkBase + "#e30"}
	for _, endpoint := range []string{"http://service.example", "https://user@service.example", "https://service.example/%2E%2e/b",
		"https://127.0.0.1", "https://s\u00e9rvice.example", "https://service.example/?a", "https://service.example/a/../b", ""} {
		links = append(links, loginLink(t, endpoint))
	}
	for _, link := range links {
		if _, _, err := execute(t, "login", link); err == nil || len(err.Error()) > 140 {
			t.Errorf("%s: %v", link, err)
		}
	}
	if len(w.pages) != 0 {
		t.Error("a bad link opened a browser")
	}
}

func TestLoginNeverReplacesAConfig(t *testing.T) {
	w := newLoginWorld(t)
	for name, held := range map[string]string{
		"another GCP project":  strings.ReplaceAll(w.config, "fugaro-belong", "other-project"),
		"another sign-in host": strings.ReplaceAll(w.config, "credentials-abcde", "credentials-other"),
	} {
		w.writeConfig(held)
		_, _, err := execute(t, "login", loginLink(t, loginEndpointURL))
		if err == nil || w.held() {
			t.Errorf("%s: %v", name, err)
		}
		if now, err := os.ReadFile(w.configPath()); err != nil || string(now) != held {
			t.Errorf("%s: the config changed, %v", name, err)
		}
	}
	if w.logouts != 2 {
		t.Errorf("%d of the 2 unused sessions were ended", w.logouts)
	}
}

// A checkout names the project, this computer has no config of it, and a link's
// service claims to be it.
func TestLoginRefusesALinkThatOnlyClaimsAProject(t *testing.T) {
	const credentials = "url: " + pairInviteCredentialsURL
	claim := func(k string, v any) func(*loginWorld) {
		return func(w *loginWorld) { w.claims = func(c map[string]any) { c[k] = v } }
	}
	for name, c := range map[string]struct {
		attack func(*loginWorld)
		want   string
	}{
		"another project's account": {claim("email", computersession.OperatorAccountID+"@evil-project.iam.gserviceaccount.com"), "did not prove"},
		"the viewer's account":      {claim("email", computersession.ViewerAccountID+"@fugaro-belong.iam.gserviceaccount.com"), "did not prove"},
		"another audience":          {claim("aud", "https://fugaro-credentials-evil-uc.a.run.app"), "did not prove"},
		"another issuer":            {claim("iss", "https://securetoken.google.com/fugaro-belong"), "did not prove"},
		"an unverified email":       {claim("email_verified", false), "did not prove"},
		"an old token":              {claim("exp", time.Now().Add(-time.Minute).Unix()), "check its clock"},
		"a token from the future":   {claim("iat", time.Now().Add(time.Hour).Unix()), "check its clock"},
		"no token":                  {func(w *loginWorld) { w.frontDoor = map[string]string{} }, "did not prove"},
		"a token under another name": {func(w *loginWorld) {
			w.frontDoor = map[string]string{"https://fugaro-credentials-evil-uc.a.run.app": "x.y.z"}
		}, "did not prove"},
		"another key's signature":       {func(w *loginWorld) { loginGoogleKeys = newE2EKey(w.t, "google-1") }, "did not prove"},
		"a key Google does not publish": {func(w *loginWorld) { loginGoogleKeys = newE2EKey(w.t, "google-2") }, "did not prove"},
		"keys that cannot be read":      {func(*loginWorld) { loginGoogleKeys = noGoogleKeys{} }, "could not be read"},
		// Everything else is proven here, so only the address refuses.
		"another credentials service": {func(w *loginWorld) {
			const evil = "https://fugaro-credentials-evil-uc.a.run.app"
			w.config = strings.Replace(w.config, credentials, "url: "+evil, 1)
			w.claims = func(c map[string]any) { c["aud"] = evil }
			w.service = evil
		}, "does not name this sign-in address"},
		"no address to derive": {func(w *loginWorld) {
			const custom = "https://credentials.belong.example"
			w.config = strings.Replace(w.config, credentials, "url: "+custom, 1)
			w.claims = func(c map[string]any) { c["aud"] = custom }
			w.service = custom
		}, "does not name this sign-in address"},
		"no credentials service": {func(w *loginWorld) {
			w.config = strings.Replace(w.config, "credentials_service:\n    "+credentials+"\n", "", 1)
		}, "run fugaro update"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newLoginWorld(t)
			gcloud := (&personGcloudStub{configOut: personGcloudLoggedIn, tokenOut: "google.id.token\n"}).use(t)
			if err := os.WriteFile("fugaro.yaml", []byte("version: 1\nproject: belong\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			half := localcfg.LocalHalfPath(w.configPath())
			if err := os.MkdirAll(filepath.Dir(half), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(half, []byte("user: ana@example.com\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			c.attack(w)
			_, _, err := execute(t, "login", loginLink(t, loginEndpointURL))
			if err == nil || !strings.Contains(err.Error(), c.want) || len(err.Error()) > 140 {
				t.Errorf("%v", err)
			}
			files, err := os.ReadDir(filepath.Dir(half))
			if err != nil || len(files) != 1 || files[0].Name() != filepath.Base(half) {
				t.Errorf("the config directory holds %v, %v", files, err)
			}
			if len(w.store.Keys) != 0 || w.logouts != 1 {
				t.Errorf("%d items kept, %d sessions ended", len(w.store.Keys), w.logouts)
			}
			if len(w.proofs) != 1 || w.proofs[0] != "" || len(gcloud.args) != 0 {
				t.Errorf("gcloud was asked %v and %q was sent", gcloud.args, w.proofs)
			}
		})
	}
}

func TestLoginAsAViewer(t *testing.T) {
	w := newLoginWorld(t)
	w.role = "viewer"
	w.claims = func(c map[string]any) {
		c["email"] = computersession.ViewerAccountID + "@fugaro-belong.iam.gserviceaccount.com"
	}
	out, _, err := execute(t, "login", loginLink(t, loginEndpointURL))
	if err != nil || !strings.HasSuffix(out, "(viewer)\n") {
		t.Errorf("%q, %v", out, err)
	}
}

func TestLoginIgnoresTheServicesTrailingSlash(t *testing.T) {
	const slashed = pairInviteCredentialsURL + "/"
	for name, attack := range map[string]func(*loginWorld){
		"in the config": func(w *loginWorld) { w.config = strings.Replace(w.config, pairInviteCredentialsURL, slashed, 1) },
		"in the token": func(w *loginWorld) {
			w.service = slashed
			w.claims = func(c map[string]any) { c["aud"] = slashed }
		},
	} {
		w := newLoginWorld(t)
		attack(w)
		if _, _, err := execute(t, "login", loginLink(t, loginEndpointURL)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The config here names no address to compare, so the answer has to prove itself.
func TestLoginProvesAProjectWhoseConfigNamesNoAddress(t *testing.T) {
	w := newLoginWorld(t)
	old := strings.Replace(w.config, "credentials_service:\n    url: "+pairInviteCredentialsURL+"\n", "", 1)
	w.writeConfig(old)
	unchanged := func() {
		t.Helper()
		if now, err := os.ReadFile(w.configPath()); err != nil || string(now) != old {
			t.Errorf("the config changed, %v", err)
		}
	}
	w.frontDoor = map[string]string{}
	if _, _, err := execute(t, "login", loginLink(t, loginEndpointURL)); err == nil || w.held() || w.logouts != 1 {
		t.Errorf("no proof: %v, %d sessions ended", err, w.logouts)
	}
	unchanged()
	w.frontDoor = nil
	if _, _, err := execute(t, "login", loginLink(t, loginEndpointURL)); err != nil || !w.held() {
		t.Errorf("a proven link: %v", err)
	}
	unchanged()
	if linked, err := localcfg.LinkWritten(os.Getenv, "fugaro-belong"); err != nil || linked {
		t.Errorf("a config the link did not write is marked: %v, %v", linked, err)
	}
}

// linkedWorld is a computer whose config of belong a link wrote, in a repository
// whose fugaro.yaml is what checkout writes.
func linkedWorld(t *testing.T) (w *loginWorld, gcloud *personGcloudStub, checkout func(string)) {
	t.Helper()
	w = newLoginWorld(t)
	if _, _, err := execute(t, "login", loginLink(t, loginEndpointURL)); err != nil {
		t.Fatal(err)
	}
	testutil.IsolateGit(t)
	testutil.Git(t, ".", "init", "-q")
	gcloud = (&personGcloudStub{configOut: personGcloudLoggedIn, tokenOut: gcloudTokenFixture}).use(t)
	return w, gcloud, func(text string) {
		t.Helper()
		if text == "" {
			_ = os.Remove("fugaro.yaml")
			return
		}
		if err := os.WriteFile("fugaro.yaml", []byte("version: 2\n"+text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestACheckoutsProjectNameSelectsNoLinkWrittenConfig(t *testing.T) {
	_, _, checkout := linkedWorld(t)
	const nameOnly = "project: belong\n"
	for name, c := range map[string]struct {
		yaml, env string
		o         cloudOptions
		ok        bool
	}{
		"the name alone":            {yaml: nameOnly},
		"the name and the variable": {yaml: nameOnly, env: "fugaro-belong"},
		"the name and the flag":     {yaml: nameOnly, o: cloudOptions{gcpProject: "fugaro-belong"}, ok: true},
		"the name after the flag":   {yaml: nameOnly},
		"the name and --project":    {yaml: nameOnly, o: cloudOptions{project: "belong"}, ok: true},
		"both lines":                {yaml: nameOnly + "gcp_project: fugaro-belong\n", ok: true},
		"another GCP project":       {yaml: nameOnly + "gcp_project: other-project\n"},
		"no fugaro.yaml":            {ok: true},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "the name after the flag" {
				if err := localcfg.TrustTokenProject(os.Getenv, "fugaro-belong"); err != nil {
					t.Fatal(err)
				}
			}
			checkout(c.yaml)
			t.Setenv("FUGARO_GCP_PROJECT", c.env)
			_, lc, err := selectProject(t.Context(), c.o)
			if c.ok != (err == nil) || (c.ok && lc.GCPProject != "fugaro-belong") {
				t.Fatalf("selected %v, %v", lc, err)
			}
			if !c.ok && !strings.Contains(err.Error(), "gcp_project") {
				t.Errorf("the refusal does not say what to do: %v", err)
			}
			if c.yaml == nameOnly && !c.ok && !strings.Contains(err.Error(), "add `gcp_project: fugaro-belong` to fugaro.yaml") {
				t.Errorf("the refusal names no line to add: %v", err)
			}
		})
	}
	// The settings commands read the checkout only when they must.
	checkout(nameOnly)
	if _, _, err := settingsReadSelection(settingsWriteOptions{}); err == nil || !strings.Contains(err.Error(), "gcp_project: fugaro-belong") {
		t.Errorf("a settings command: %v", err)
	}
	checkout(nameOnly + "gcp_project: other-project\n")
	if _, _, err := settingsReadSelection(settingsWriteOptions{}); err == nil || !strings.Contains(err.Error(), "says gcp_project other-project") || strings.Contains(err.Error(), "add `") {
		t.Errorf("a settings command in another GCP project's checkout: %v", err)
	}
	checkout(nameOnly + "gcp_project: fugaro-belong\n")
	if _, _, err := settingsReadSelection(settingsWriteOptions{}); err != nil {
		t.Errorf("a settings command with both lines: %v", err)
	}
}

func TestAGcloudLoginNeverReachesALinkWrittenProjectUnnamed(t *testing.T) {
	w, gcloud, checkout := linkedWorld(t)
	// An admin with both logins, whose commands stay on gcloud's.
	w.role = accesslib.RoleAdmin
	if _, _, err := execute(t, "login", loginLink(t, loginEndpointURL)); err != nil {
		t.Fatal(err)
	}
	seamGcloudLogin(t)
	googlecred.Reset()
	oldToken, oldOK := googleToken, googleLoginOK.Load()
	t.Cleanup(func() { googleToken = oldToken; googleLoginOK.Store(oldOK) })
	googleToken = func(context.Context) error { return nil }
	googleLoginOK.Store(false)
	both := "project: belong\ngcp_project: fugaro-belong\n"
	try := func(o cloudOptions) (mint, open error) {
		t.Helper()
		_, lc, err := selectProject(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		_, mint = personIdentity(t.Context(), pairInviteCredentialsURL, "a test asks")
		if refused := launchAskRefusal(t, pairInviteCredentialsURL); (refused == nil) != (mint == nil) {
			t.Errorf("a launch's ask: %v, a mint: %v", refused, mint)
		}
		if secret := checkTokenTrust(t.Context(), lc.GCPProject); (secret == nil) != (mint == nil) {
			t.Errorf("a secret's write: %v, a mint: %v", secret, mint)
		}
		return mint, checkSignIn(t.Context(), lc)
	}
	for _, yaml := range []string{both, ""} {
		checkout(yaml)
		// The second open finds the login already checked.
		for range 2 {
			mint, open := try(cloudOptions{})
			for _, err := range []error{mint, open} {
				if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "only a sign-in link names") || !strings.Contains(err.Error(), "`fugaro runs ls --gcp-project fugaro-belong`") {
					t.Errorf("with %q: %v", yaml, err)
				}
			}
		}
	}
	// Naming the file is not naming the project.
	path, err := localcfg.ProjectPath(os.Getenv, "belong")
	if err != nil {
		t.Fatal(err)
	}
	if mint, _ := try(cloudOptions{config: path}); mint == nil {
		t.Error("--config on the link's own file trusted it")
	}
	t.Setenv("FUGARO_CONFIG", path)
	if mint, _ := try(cloudOptions{}); mint == nil {
		t.Error("FUGARO_CONFIG on the link's own file trusted it")
	}
	t.Setenv("FUGARO_CONFIG", "")
	if len(gcloud.args) != 0 {
		t.Errorf("gcloud was run before a refusal: %v", gcloud.args)
	}

	if mint, open := try(cloudOptions{gcpProject: "fugaro-belong"}); mint != nil || open != nil {
		t.Errorf("the person named it: %v, %v", mint, open)
	}
	if mint, open := try(cloudOptions{}); mint != nil || open != nil {
		t.Errorf("the next command: %v, %v", mint, open)
	}
}

// launchAskRefusal is the trust refusal of a launch's ask, nil where it got as far
// as its mint.
func launchAskRefusal(t *testing.T, service string) error {
	t.Helper()
	minted := false
	i := &launchIssuer{service: service, identity: func(context.Context, string) (personMint, error) {
		minted = true
		return personMint{}, errors.New("the test mints nothing")
	}}
	_, err := i.ask(t.Context(), identitywire.TicketRequest{})
	if minted {
		return nil
	}
	return err
}

// A new person with a link and no gcloud works in an ordinary checkout at once.
func TestASessionNeedsNoTrustInItsOwnProject(t *testing.T) {
	w, _, checkout := linkedWorld(t)
	(&personGcloudStub{lookPathErr: errors.New("no gcloud")}).use(t)
	checkout("project: belong\ngcp_project: fugaro-belong\n")
	_, lc, err := selectProject(t.Context(), cloudOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s, ok, err := personsession.Open(t.Context(), lc.GCPProject)
	if err != nil || !ok {
		t.Fatalf("no session: %v", err)
	}
	if tok, err := s.TokenSource(t.Context()).Token(); err != nil || tok.AccessToken != "access-1" {
		t.Errorf("the access token: %v", err)
	}
	if tok, err := s.FrontDoorToken(t.Context(), configuredCredentialsServiceURL(lc)); err != nil || tok == "" {
		t.Errorf("the front door's: %v", err)
	}
	if err := checkSignIn(t.Context(), lc); err != nil {
		t.Errorf("a command: %v", err)
	}
	googleLoginOK.Store(true)
	t.Cleanup(func() { googleLoginOK.Store(false) })
	if err := checkGoogleLogin(t.Context(), lc); err == nil || !strings.Contains(err.Error(), "only a sign-in link names") {
		t.Errorf("a session vouched for gcloud's login: %v", err)
	}
	if err := checkTokenTrust(t.Context(), lc.GCPProject); err != nil {
		t.Errorf("a secret's write: %v", err)
	}
	personsession.Transport = &seamService{role: accesslib.RoleOperator, door: pairInviteCredentialsURL, lifetime: computersession.AccessTokenLifetime}
	mints := func(service string) error {
		t.Helper()
		_, err := personIdentity(t.Context(), service, "a test asks")
		if refused := launchAskRefusal(t, service); (refused == nil) != (err == nil) {
			t.Errorf("a launch's ask of %s: %v, a mint: %v", service, refused, err)
		}
		return err
	}
	if err := mints(pairInviteCredentialsURL); err != nil {
		t.Errorf("the session's own project: %v", err)
	}
	// Another project in this process, on a link's word and with no session, is
	// lent nothing, and takes nothing from this one.
	const other = "https://fugaro-credentials-other-uc.a.run.app"
	if err := localcfg.NoteLinkWritten(os.Getenv, "other-project"); err != nil {
		t.Fatal(err)
	}
	second := seamConfig("other", "other-project", other)
	noteLinkedProject(second)
	registerSession(second)
	if err := mints(other); err == nil || !strings.Contains(err.Error(), "only a sign-in link names") {
		t.Errorf("the other project: %v", err)
	}
	if err := mints(pairInviteCredentialsURL); err != nil {
		t.Errorf("the session's own project, after another: %v", err)
	}
	if err := checkGoogleLogin(t.Context(), second); err == nil {
		t.Error("the login check lent the session's skip to another project")
	}
	personsession.Transport = w
	// And signs in again with no link and no flag.
	if _, _, err := execute(t, "login"); err != nil || len(w.logins) != 2 {
		t.Errorf("signing in again: %v", err)
	}
}

type noGoogleKeys struct{}

func (noGoogleKeys) Key(context.Context, string) (*rsa.PublicKey, error) {
	return nil, credsvc.ErrUnavailable
}

func TestLoginRefusesAWrongState(t *testing.T) {
	w := newLoginWorld(t)
	w.state = func(string) string { return "somebody-elses" }
	loginWait = 200 * time.Millisecond
	_, _, err := execute(t, "login", loginLink(t, loginEndpointURL))
	if err == nil || !strings.Contains(err.Error(), "nobody signed in") || len(w.logins) != 0 {
		t.Errorf("a wrong state: %v, %d sign-ins", err, len(w.logins))
	}
}

func TestLoginRefusedInAnAgentSession(t *testing.T) {
	w := newLoginWorld(t)
	t.Setenv("CLAUDECODE", "1")
	if _, _, err := execute(t, "login", loginLink(t, loginEndpointURL)); err == nil || len(w.pages) != 0 {
		t.Errorf("an agent's session: %v", err)
	}
	t.Setenv("CLAUDECODE", "")
	noTerminal(t)
	if _, _, err := execute(t, "login", loginLink(t, loginEndpointURL)); err == nil || len(w.pages) != 0 {
		t.Errorf("no terminal: %v", err)
	}
}

func TestLoginNeedsAKeychain(t *testing.T) {
	w := newLoginWorld(t)
	w.store.Backend = keychain.ErrBackend
	_, _, err := execute(t, "login", loginLink(t, loginEndpointURL))
	if err == nil || !strings.Contains(err.Error(), "keychain") || len(w.pages) != 0 {
		t.Errorf("no keychain: %v", err)
	}
}

// A new person's computer ends up as `project join` leaves it, but for the login unit.
func TestLoginInstallsThePlugin(t *testing.T) {
	w := newLoginWorld(t)
	unit := fakeUnitService(t)
	claude := testutil.NewClaudePluginFake(t, "[]", "[]")
	releaseUpdate(t)
	claude.On(t, "plugins", userInstall(Version), argsInstall...)
	useFakeClaude(t, claude)
	fakeTerminal(t)
	out, errOut, err := execute(t, "login", loginLink(t, loginEndpointURL))
	if err != nil || strings.Count(out, "\n") != 1 || !w.held() {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if len(claude.Changes(t)) == 0 || strings.Contains(errOut, "is not installed") {
		t.Errorf("the plugin was not installed:\n%s", errOut)
	}
	if _, err := os.Stat(currentUnit(t).Path); !os.IsNotExist(err) || len(unit.reloads) != 0 {
		t.Errorf("a login unit was installed: %v", err)
	}
}

func TestLoginStandsWhenThePluginFails(t *testing.T) {
	w := newLoginWorld(t)
	releaseUpdate(t)
	claudeLookPath = func(string) (string, error) { return "/nonexistent/claude", nil }
	fakeTerminal(t)
	_, errOut, err := execute(t, "login", loginLink(t, loginEndpointURL))
	if err != nil || !w.held() || w.logouts != 0 {
		t.Errorf("the sign-in did not stand: %v, %d ended", err, w.logouts)
	}
	if !strings.Contains(errOut, "the Claude Code plugin is not installed; `fugaro update` installs it: ") {
		t.Errorf("nothing says what to run:\n%s", errOut)
	}
}

func joinBelong(t *testing.T, name, gcp string) {
	t.Helper()
	if err := errors.Join(localcfg.SaveJoined(os.Getenv, name, gcp), localcfg.TrustTokenProject(os.Getenv, gcp)); err != nil {
		t.Fatal(err)
	}
}

// The person's own word for the project stays, and so does the daemon's service.
func TestLoginToAJoinedProject(t *testing.T) {
	w := newLoginWorld(t)
	joinBelong(t, "belong", "fugaro-belong")
	if _, _, err := execute(t, "login", loginLink(t, loginEndpointURL)); err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(w.configPath())
	if err != nil || !lc.OrchestratorDaemon {
		t.Errorf("the daemon would stop serving it: %v", err)
	}
	if linked, err := localcfg.LinkWritten(os.Getenv, "fugaro-belong"); err != nil || linked {
		t.Errorf("a joined project counts as a link's: %v, %v", linked, err)
	}
	if out, _, err := execute(t, "project", "leave", "belong"); err != nil || !strings.Contains(out, "signed out of belong\nleft belong") {
		t.Fatalf("leave: %v\n%s", err, out)
	}
	known, err := localcfg.KnownProjects(os.Getenv)
	if err != nil || len(known) != 0 || w.held() || w.logouts != 1 {
		t.Errorf("after leaving: %v, %v, signed in %v, %d ended", known, err, w.held(), w.logouts)
	}
}

func TestLoginRefusesAnotherProjectThanTheJoined(t *testing.T) {
	for name, join := range map[string][2]string{"the name": {"belong", "other-project"}, "the GCP project": {"other", "fugaro-belong"}} {
		w := newLoginWorld(t)
		joinBelong(t, join[0], join[1])
		_, _, err := execute(t, "login", loginLink(t, loginEndpointURL))
		if err == nil || !strings.Contains(err.Error(), "`fugaro project leave "+join[0]+"`") || w.held() {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Stat(w.configPath()); !os.IsNotExist(err) {
			t.Errorf("%s: a config was written: %v", name, err)
		}
	}
}

func TestLoginToASecondProjectKeepsTheFirst(t *testing.T) {
	newLoginWorld(t)
	writeProject(t, "beta", "beta-proj")
	if _, _, err := execute(t, "login", loginLink(t, loginEndpointURL)); err != nil {
		t.Fatal(err)
	}
	wantDefault(t, "beta")
}

func TestLeaveAfterALogin(t *testing.T) {
	w := newLoginWorld(t)
	if _, _, err := execute(t, "login", loginLink(t, loginEndpointURL)); err != nil {
		t.Fatal(err)
	}
	own, err := os.ReadFile(w.configPath())
	if err != nil {
		t.Fatal(err)
	}
	// An admin's update since makes it a project that is set up here.
	w.writeConfig(string(own) + "terraform:\n    admins: [user:ana@example.com]\n")
	if _, _, err := execute(t, "project", "leave", "belong"); err == nil || !strings.Contains(err.Error(), "it is set up here") || !w.held() {
		t.Errorf("an admin's config: %v", err)
	}
	w.writeConfig(string(own))
	out, _, err := execute(t, "project", "leave", "belong")
	if err != nil || !strings.HasPrefix(out, "signed out of belong\nleft belong") || w.held() || w.logouts != 1 {
		t.Fatalf("%v, %d ended\n%s", err, w.logouts, out)
	}
	for _, recorded := range []func(func(string) string, string) (bool, error){localcfg.LinkWritten, localcfg.LoginWritten} {
		if on, err := recorded(os.Getenv, "fugaro-belong"); err != nil || on {
			t.Errorf("a record of the config stays: %v, %v", on, err)
		}
	}
	if _, err := os.Stat(w.configPath()); !os.IsNotExist(err) {
		t.Errorf("the config stays: %v", err)
	}
	if kept, _ := filepath.Glob(w.configPath() + ".bak-*"); len(kept) != 1 {
		t.Errorf("backups %v, want one", kept)
	}
}

// A leave that stopped once the config was gone is finished by the next one, and
// another project's records stay.
func TestLeaveAgainClearsWhatAStoppedLeaveLeft(t *testing.T) {
	w := newLoginWorld(t)
	if _, _, err := execute(t, "login", loginLink(t, loginEndpointURL)); err != nil {
		t.Fatal(err)
	}
	writeProject(t, "borealis", "proj-5678")
	if err := localcfg.NoteLoginWritten(os.Getenv, "proj-5678"); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.RemoveAll(w.configPath()), os.RemoveAll(localcfg.LocalHalfPath(w.configPath()))); err != nil {
		t.Fatal(err)
	}
	again := func() {
		t.Helper()
		if out, _, err := execute(t, "project", "leave", "belong"); err != nil || out != "belong is not joined here\n" {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	// A config that does not load may be any project's, so every record stays.
	broken := writeProject(t, "cirrus", "proj-9999")
	if err := os.WriteFile(broken, []byte("version: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	again()
	if on, err := localcfg.LoginWritten(os.Getenv, "fugaro-belong"); err != nil || !on {
		t.Errorf("beside a broken config the record went: %v, %v", on, err)
	}
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}
	again()
	for gcp, want := range map[string]bool{"fugaro-belong": false, "proj-5678": true} {
		if on, err := localcfg.LoginWritten(os.Getenv, gcp); err != nil || on != want {
			t.Errorf("%s recorded: %v, %v, want %v", gcp, on, err, want)
		}
	}
	if on, err := localcfg.LinkWritten(os.Getenv, "fugaro-belong"); err != nil || on {
		t.Errorf("the link's record stays: %v, %v", on, err)
	}
}

func TestLeaveWithAnUnreadableKeychain(t *testing.T) {
	w := newLoginWorld(t)
	if _, _, err := execute(t, "login", loginLink(t, loginEndpointURL)); err != nil {
		t.Fatal(err)
	}
	w.store.Backend = keychain.ErrBackend
	out, errOut, err := execute(t, "project", "leave", "belong")
	if err != nil || !strings.HasPrefix(out, "left belong") || !strings.Contains(errOut, "belong's sign-in could not be cleared from the keychain: ") || !strings.Contains(errOut, "delete its item fugaro-fugaro-belong-session\n") {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if _, err := os.Stat(w.configPath()); !os.IsNotExist(err) {
		t.Errorf("the config stays: %v", err)
	}
}

func TestLogoutEndsBothSides(t *testing.T) {
	w := newLoginWorld(t)
	if _, _, err := execute(t, "login", loginLink(t, loginEndpointURL)); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "logout", "--project", "belong")
	if err != nil || out != "Signed out of belong\n" || w.logouts != 1 || len(w.store.Keys) != 0 {
		t.Errorf("%q, %v, %d ended, keeping %v", out, err, w.logouts, w.store.Keys)
	}
	if _, err := os.Stat(w.configPath()); err != nil {
		t.Error("the project's config went too")
	}
	if out, _, err := execute(t, "logout", "--project", "belong"); err != nil || !strings.Contains(out, "not signed in") {
		t.Errorf("again: %q, %v", out, err)
	}
}

// The page's own test, join/computer.test.mjs, reads the same vectors.
func TestLoginAgreesWithThePage(t *testing.T) {
	data, err := os.ReadFile("../computersession/testdata/page.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Request struct {
			Endpoint, Challenge, State string
			Port                       int
		}
		URL, Callback string
		Answers       []map[string]string
		Endpoints     []string
	}
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	got, err := loginPageURL(v.Request.Endpoint, v.Request.Challenge, v.Request.State, v.Request.Port)
	if err != nil || got != v.URL {
		t.Errorf("the page's address is %s, %v", got, err)
	}
	if want := "http://127.0.0.1:" + strconv.Itoa(v.Request.Port) + loginCallbackPath; v.Callback != want {
		t.Errorf("the page answers at %s, not %s", v.Callback, want)
	}
	seen := map[string]bool{}
	for _, a := range v.Answers {
		assertion, err := loginAssertion(url.Values{"error": {a["error"]}, "assertion": {a["assertion"]}})
		if (err == nil) != (a["error"] == "") || assertion != a["assertion"] {
			t.Errorf("%v reads as %q, %v", a, assertion, err)
		}
		if err != nil {
			if len(err.Error()) > 140 || seen[err.Error()] || strings.Contains(err.Error(), "reported a failure") {
				t.Errorf("%v has no short message of its own: %v", a, err)
			}
			seen[err.Error()] = true
		}
	}
	// An older CLI meets a newer page's code the same way.
	for why, shown := range map[string]bool{"INVALID_CONTINUE_URI": true, "call this number": false, "\x1b[2J": false} {
		_, err := loginAssertion(url.Values{"error": {"refused"}, "reason": {why}})
		if err == nil || strings.Contains(err.Error(), why) != shown {
			t.Errorf("a refusal for %q: %v", why, err)
		}
	}
	if _, err := loginAssertion(url.Values{"error": {"a_later_code"}}); err == nil {
		t.Error("an unknown code signs somebody in")
	}
	var spelled []string
	for _, e := range v.Endpoints {
		s, _ := loginEndpoint(e)
		spelled = append(spelled, s)
	}
	if !slices.Equal(spelled, v.Endpoints) {
		t.Errorf("the endpoints read as %q", spelled)
	}
}

func TestASecondLinkMarksItsConfigAgain(t *testing.T) {
	linkedWorld(t)
	linked := func() bool {
		t.Helper()
		on, err := localcfg.LinkWritten(os.Getenv, "fugaro-belong")
		if err != nil {
			t.Fatal(err)
		}
		return on
	}
	if err := localcfg.ForgetLoginWritten(os.Getenv, "fugaro-belong"); err != nil {
		t.Fatal(err)
	}
	again := func() {
		t.Helper()
		if _, _, err := execute(t, "login", loginLink(t, loginEndpointURL)); err != nil {
			t.Fatal(err)
		}
	}
	if again(); linked() {
		t.Error("a config no sign-in wrote is marked")
	}
	if err := localcfg.NoteLoginWritten(os.Getenv, "fugaro-belong"); err != nil {
		t.Fatal(err)
	}
	if again(); !linked() {
		t.Error("the deleted mark was not put back")
	}
}

// An ended session cannot check the address a published config names, and the
// answer must not be the command that was just run.
func TestLoginAfterAnEndedSessionNamesAWayOut(t *testing.T) {
	_, svc, _ := seamWorld(t)
	noAgentSession(t)
	fakeTerminal(t)
	lc, err := parseProjectDoc([]byte(validShared()+"credentials_service:\n    url: "+pairInviteCredentialsURL+"\n"),
		SharedAnchor{Name: "belong", GCPProject: seamProject, Bucket: "fugaro-runs-" + seamProject})
	if err != nil {
		t.Fatal(err)
	}
	svc.lifetime = time.Minute // under the margin a token is renewed at
	seamSignIn(t)
	svc.refused = true
	lc.Endpoints.Run = "http://127.0.0.1:1"
	old := sharedFetch
	t.Cleanup(func() { sharedFetch = old; forgetSharedAddress(lc.CredentialsService.URL) })
	sharedFetch = func(context.Context, func(string) string, time.Time, string, string) (*localcfg.Config, string, error) {
		return lc, "", nil
	}
	_, _, err = execute(t, "login", "--project", "belong", "--gcp-project", seamProject)
	if err == nil || !strings.Contains(err.Error(), "run fugaro logout, then fugaro login") {
		t.Errorf("fugaro login answered %v", err)
	}
}
