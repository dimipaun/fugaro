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

	"github.com/dimipaun/fugaro/internal/computersession"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mailbox/keychain"
	"github.com/dimipaun/fugaro/internal/mobilesession"
	"github.com/dimipaun/fugaro/internal/personsession"
)

const loginEndpointURL = "https://fugaro-mobile-abcde-uc.a.run.app"

// loginWorld is a computer at a person's terminal, with a fake keychain and
// browser and the project's sign-in service.
type loginWorld struct {
	t      *testing.T
	store  *keychain.Fake
	config string
	google *e2eKey
	// claims changes the front-door token's claims; frontDoor replaces the map.
	claims    func(map[string]any)
	frontDoor map[string]string
	// service is the address the front-door token is lent under.
	service string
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
	t.Chdir(dir)
	w := &loginWorld{
		t: t, store: &keychain.Fake{}, answer: url.Values{"assertion": {"signed.by.page"}}, state: func(s string) string { return s },
		service: pairInviteCredentialsURL,
		config:  validShared() + "user: someone@else.example\ncredentials_service:\n    url: " + pairInviteCredentialsURL + "\n",
	}
	w.google = newE2EKey(t, "google-1")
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
	if r.URL.Scheme+"://"+r.URL.Host != loginEndpointURL || r.Header.Get("Authorization") != "" {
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
				RefreshToken: "refresh-1", Role: "operator", Email: "ana@example.com", Sub: "100200300",
				AccessToken: "access-1", ExpiresAt: time.Now().Add(computersession.AccessTokenLifetime), CustomToken: "custom", FrontDoor: frontDoor,
			},
			ProjectID: "belong", GCPProject: "fugaro-belong", Region: "us-east5", APIKey: "web-key", Config: w.config,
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
	if out != "Signed in to belong as ana@example.com (operator)\n" || !strings.Contains(errOut, "sign in at fugaro-mobile-abcde-uc.a.run.app.") {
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
	for _, endpoint := range []string{"http://service.example", "https://user@service.example", "https://service.example/a b", "https://service.example/%C3%A9",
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
		"an old token":              {claim("exp", time.Now().Add(-time.Minute).Unix()), "did not prove"},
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
		}, "does not name this sign-in address"},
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
			if seen[err.Error()] || strings.Contains(err.Error(), "reported a failure") {
				t.Errorf("%v has no message of its own: %v", a, err)
			}
			seen[err.Error()] = true
		}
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
