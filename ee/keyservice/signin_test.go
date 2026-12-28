// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See ee/LICENSE for the terms.

package keyservice

// The licence site's sign-in, authorize and device code (K2.4; spec §11.3,
// §11.4; D2144, TN3). Every test here drives the routes through the handler,
// because what these routes owe is an answer to a caller: the uniform refusal,
// the code that is good once, the key handed to the account whose verified
// address bought the licence.
//
// The ID tokens are signed by a key generated as the test runs and never read
// from a file (.claude/rules/ee.md, R5: no private half in a fixture), and they
// are verified by the coordinator's own verifier rather than by a stand-in for
// one. That is the point of the wiring below: what these tests pin is that the
// intake reads the licence project's tokens by the rules `mcpauth` already
// states — the audience, the issuer, the verified address — so a second
// implementation of them would pass a stub here and fail this file.

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/ee/coordinator/mcpauth"
)

const (
	// licenceProject is the owner's licence project (TN3, D2144): the Firebase
	// project whose tokens the site's sign-in reads, and the audience every
	// admitted token carries. It is not a secret and it is not a customer's
	// workspace project — that distinction is what the sign-in is for.
	licenceProject = "fugaro-licence-test"
	// anotherProject is an installation this service must not read a token for,
	// and anotherKeyID is a key id the licence project does not publish.
	anotherProject = "another-installation-test"
	anotherKeyID   = "published-key-not-this-one"
	licenceKeyID   = "published-key-1"

	// signInUID and signInAddress are the identity an admitted token carries,
	// and the address is the buyer's: a licence is bought by an address
	// (`buyerAddress`), and the account that holds it is the account whose
	// **verified** address is that one.
	signInUID     = "person-1"
	signInAddress = "buyer@acme.example"
	signInOrg     = "acme.example"

	// The CLI's loopback listener (K3.3): the literal address, the port it
	// bound, and the path §11.3's redirect lands on. Neither the port nor the
	// origin is real.
	loopbackPort   = "8765"
	loopbackTarget = "http://127.0.0.1:" + loopbackPort + callbackPath
	signInState    = "the-clis-own-state-0123456789"

	// hostileRedirect is where an authorize request that named it would send the
	// code if this service ever echoed a caller's own target back.
	hostileRedirect = "http://collect.example/callback"
)

// signInKey is the licence project's signing key, generated once for the whole
// file: a 2048-bit keygen is the slowest thing here and no test needs its own.
var signInKey = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic("keyservice test: generating the licence project's key: " + err.Error())
	}
	return key
})

// publishedKeys is the licence project's published key set in a test. It is the
// shape `mcpauth.KeySource` names, with the same "not here" answer the real one
// gives, and it holds a public half alone (R5).
type publishedKeys map[string]*rsa.PublicKey

func (p publishedKeys) Key(_ context.Context, kid string) (*rsa.PublicKey, error) {
	key, known := p[kid]
	if !known {
		return nil, fmt.Errorf("%w: the licence project publishes no key with that id", mcpauth.ErrUnknownKeyID)
	}
	return key, nil
}

// signIDToken is one ID token as the licence project's own signer would produce
// it: a compact RS256 JWT.
func signIDToken(t *testing.T, key *rsa.PrivateKey, kid, alg string, claims map[string]any) string {
	t.Helper()
	header, err := json.Marshal(map[string]any{"alg": alg, "kid": kid, "typ": "JWT"})
	if err != nil {
		t.Fatalf("marshalling the header: %v", err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshalling the claims: %v", err)
	}
	signing := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	sum := sha256.Sum256([]byte(signing))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("signing the token: %v", err)
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(signature)
}

// licenceClaims is a token the site's sign-in admits: the identity the licence
// project's signer produced, inside the window the fixture's clock is at.
func (f *fixture) licenceClaims(project string) map[string]any {
	return map[string]any{
		"iss":            "https://securetoken.google.com/" + project,
		"aud":            project,
		"sub":            signInUID,
		"user_id":        signInUID,
		"email":          signInAddress,
		"email_verified": true,
		"iat":            f.now.Add(-time.Minute).Unix(),
		"exp":            f.now.Add(time.Hour).Unix(),
	}
}

// acceptedToken is the one-liner the ordinary case is written against: the
// licence project's own token for the buyer's address.
func (f *fixture) acceptedToken(t *testing.T) string {
	t.Helper()
	return signIDToken(t, signInKey(), licenceKeyID, "RS256", f.licenceClaims(licenceProject))
}

// tokenWith is the same token with one claim changed, which is how a test names
// the rule it is about rather than the shape of a token.
func (f *fixture) tokenWith(t *testing.T, claim string, value any) string {
	t.Helper()
	claims := f.licenceClaims(licenceProject)
	claims[claim] = value
	return signIDToken(t, signInKey(), licenceKeyID, "RS256", claims)
}

// licenceSignIn is the coordinator's verifier behind the portal's seam
// (`Deps.SignIn`, api.go): the flows call the one verifier the SPA's API also
// reaches, and what answers them in these tests is the code that really pins the
// audience, the issuer and `email_verified` rather than a stub that agrees with
// the routes. P1.3's `portalauth.go` is the production half of this pairing, and
// it carries the provider and the tenant the portal's `Caller` adds; these flows
// read the address and nothing else, which is what the purchaser binding is.
type licenceSignIn struct {
	*mcpauth.Verifier
	// now is the clock the freshness rule is measured against, which is the
	// fixture's (f.clock), the way the verifier's own verify clock is.
	now func() time.Time
}

func (v licenceSignIn) Verify(ctx context.Context, idToken string) (Caller, error) {
	identity, err := v.Verifier.VerifyIDToken(ctx, idToken)
	if err != nil {
		return Caller{}, err
	}
	return Caller{UID: identity.UID, Email: identity.Email}, nil
}

// RequireSSO is the rule itself and not this double's, which is how
// keyservice_test.go's spy answers it too: the flows this verifier is wired for
// reach no route that applies one, and the caller Verify builds here carries no
// provider — a rule that did reach it would refuse, which is the answer a
// double that claims no sign-in method owes.
func (v licenceSignIn) RequireSSO(caller Caller, rule SSORule) error {
	return ssoRefuses(signInOf(caller), rule)
}

// FreshWithin is the rule itself for the same reason, and with the same answer:
// the flows this verifier is wired for reach no route that asks for a step-up,
// and the caller Verify builds here attests no sign-in instant — a rule that did
// reach it would refuse, which is the answer a double that claims no sign-in
// time owes.
func (v licenceSignIn) FreshWithin(caller Caller, within time.Duration) error {
	now := time.Now
	if v.now != nil {
		now = v.now
	}
	return freshSignIn(signInOf(caller), within, now())
}

// signingIn is the fixture with the two doors these routes need wired: the
// licence project's own verifier behind Deps.SignIn, and a v1 minter behind
// Deps.MintsV1 — the same minter the fixture signs with, so a key a test reads
// back is one ee/licence's verifier accepts.
func signingIn(t *testing.T) (*fixture, *v1Spy) {
	t.Helper()
	return signingInWithin(t, Limits{Requests: 50, Window: time.Hour})
}

// signingInWithin is the same fixture with the intake's own rate the test's,
// which is what a test about the throttle needs and no other test ever meets.
func signingInWithin(t *testing.T, limits Limits) (*fixture, *v1Spy) {
	t.Helper()
	return signingInWith(t, func(f *fixture) { f.cfg.Throttle = limits })
}

// signingInWith is the fixture the two above are built on, with one more edit
// for the tests about the store. The mint is the one write on this path, so what
// a store that refuses the write — or that takes longer over it than the poll
// interval — does to a code is a thing only a swapped store can show.
func signingInWith(t *testing.T, edit func(*fixture)) (*fixture, *v1Spy) {
	t.Helper()
	spy := &v1Spy{}
	f := newFixtureWith(t, Production, func(f *fixture) {
		spy.inner = Minter{Signer: f.signer, Keys: f.keys, Environment: f.env, Now: f.clock}
		f.deps.MintsV1 = spy
		f.cfg.Throttle = Limits{Requests: 50, Window: time.Hour}
		verifier, err := mcpauth.NewVerifier(licenceProject,
			publishedKeys{licenceKeyID: &signInKey().PublicKey},
			mcpauth.WithVerifyClock(f.clock))
		if err != nil {
			t.Fatalf("building the licence project's verifier: %v", err)
		}
		f.deps.SignIn = licenceSignIn{Verifier: verifier, now: f.clock}
		edit(f)
	})
	return f, spy
}

// subscribed is the fixture with a subscription the buyer's address bought:
// what the purchaser binding binds to. The purchase is the merchant's own event
// (§5.1), so the subscription, the record and the buyer's address are the ones
// the paid path really writes rather than ones a test invented.
func subscribed(t *testing.T) (*fixture, *v1Spy) {
	t.Helper()
	f, spy := signingIn(t)
	f.purchase("evt-signin", signInOrg, 5, 365)
	return f, spy
}

// subscribedWithStore is `subscribed` behind a store of the test's choosing,
// built around the fixture's own store so the subscription the merchant's
// purchase wrote is the one the mint reads back. The purchase is delivered
// before the swap and the intake is built again around it, so the store the
// wrapper sits on has the purchase in it and every write through the wrapper is
// this flow's own.
func subscribedWithStore(t *testing.T, wrap func(*fixture, *Memory) Store) (*fixture, *v1Spy) {
	t.Helper()
	f, spy := signingInWith(t, func(*fixture) {})
	f.purchase("evt-signin", signInOrg, 5, 365)
	f.deps.Store = wrap(f, f.store)
	f.start()
	return f, spy
}

// slowIssuances is the store as a deployment whose write outlives the poll
// interval: the fixture's clock moves by what the write "took", so a test can
// put the next poll a full interval behind the first one's claim while the first
// one's mint is still running.
type slowIssuances struct {
	*Memory
	took    time.Duration
	advance func(time.Duration)
}

func (s *slowIssuances) SaveIssuance(ctx context.Context, r Record) error {
	if err := s.Memory.SaveIssuance(ctx, r); err != nil {
		return err
	}
	s.advance(s.took)
	return nil
}

// freshVerifier is a PKCE verifier generated as the test runs: 256 bits of the
// system's randomness, which is what the CLI's own verifier is (RFC 7636's
// bound is 43 characters, and this is exactly that).
func freshVerifier(t *testing.T) string {
	t.Helper()
	return freshSecret(t)
}

// pkceChallengeOf is the S256 challenge a verifier is exchanged against.
func pkceChallengeOf(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// authorizeQuery is the query the CLI sends to §11.3's route (K3.3's URL): the
// loopback port, its own state and the challenge.
func authorizeQuery(verifier string) url.Values {
	return url.Values{
		"port":                  {loopbackPort},
		"state":                 {signInState},
		"code_challenge":        {pkceChallengeOf(verifier)},
		"code_challenge_method": {pkceMethod},
	}
}

// signedIn submits the sign-in form the way the site's page does.
func (f *fixture) signedIn(t *testing.T, token, verifier string) *httptest.ResponseRecorder {
	t.Helper()
	form := authorizeQuery(verifier)
	form.Set("redirect_uri", loopbackTarget)
	form.Set("id_token", token)
	return f.post(RouteAuthorize, form)
}

// redirected reads §11.3's step 4 back: the code and the state out of the
// Location header, and the target they were sent to — which every caller of
// this helper also checks is the CLI's own listener and nothing else.
func redirected(t *testing.T, rec *httptest.ResponseRecorder) (code, state, target string) {
	t.Helper()
	if rec.Code != http.StatusFound {
		t.Fatalf("the sign-in answered %d, want %d", rec.Code, http.StatusFound)
	}
	address, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parsing the redirect %q: %v", rec.Header().Get("Location"), err)
	}
	query := address.Query()
	return query.Get("code"), query.Get("state"), address.Scheme + "://" + address.Host + address.Path
}

// exchanged exchanges one authorize code for the bundle, with the verifier the
// challenge was made from.
func (f *fixture) exchanged(code, verifier string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.postJSON(RouteToken, map[string]string{"code": code, "code_verifier": verifier})
}

// bundle is the two lines every issue path shows once (D2135): the key and the
// secret that replaces it.
type bundle struct {
	Key           string `json:"key"`
	RenewalSecret string `json:"renewal_secret"`
}

// decodeBundle reads one of these routes' answers as the CLI reads it.
func decodeBundle(t *testing.T, rec *httptest.ResponseRecorder) bundle {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("the exchange answered %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var answer bundle
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("reading the answer %q: %v", rec.Body.String(), err)
	}
	if answer.Key == "" || answer.RenewalSecret == "" {
		t.Fatalf("the answer %q carries no key and no renewal secret", rec.Body.String())
	}
	return answer
}

// signInBundle runs §11.3's flow once for the fixture's own purchaser and reads
// the bundle the exchange answers, which is what a second sign-in is compared
// against.
func (f *fixture) signInBundle(t *testing.T) bundle {
	t.Helper()
	verifier := freshVerifier(t)
	code, _, _ := redirected(t, f.signedIn(t, f.acceptedToken(t), verifier))
	return decodeBundle(t, f.exchanged(code, verifier))
}

// postJSON submits one of the flow's program-to-program calls.
func (f *fixture) postJSON(route string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.postJSONFrom(applicantIP, route, body)
}

func (f *fixture) postJSONFrom(ip, route string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		f.t.Fatalf("marshalling the call: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, intakeOrigin+route, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = ip
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

// TestAuthorizeRefusesANonLoopbackRedirect is §11.3's redirect target pinned:
// the code is a bearer credential for one exchange, and one sent to an address
// a caller can still choose is the key itself. So the target is the literal
// loopback address the CLI's listener is on, on the path the spec writes, and
// every spelling that is another address — a name, another scheme, a query, a
// port that is not a port, two spellings that disagree — is refused before
// anything is signed in.
func TestAuthorizeRefusesANonLoopbackRedirect(t *testing.T) {
	f, _ := signingIn(t)
	verifier := freshVerifier(t)
	cases := map[string]url.Values{
		"another host":                withRedirect("http://collect.example/callback", ""),
		"another scheme":              withRedirect("https://127.0.0.1:"+loopbackPort+callbackPath, ""),
		"a name and not an address":   withRedirect("http://localhost:"+loopbackPort+callbackPath, ""),
		"another path":                withRedirect("http://127.0.0.1:"+loopbackPort+"/elsewhere", ""),
		"a query on the target":       withRedirect(loopbackTarget+"?extra=1", ""),
		"a fragment":                  withRedirect(loopbackTarget+"#x", ""),
		"credentials in the target":   withRedirect("http://user@127.0.0.1:"+loopbackPort+callbackPath, ""),
		"a port that is not one":      withRedirect("", "80x"),
		"a port out of range":         withRedirect("", "70000"),
		"a port of zero":              withRedirect("", "0"),
		"a padded port":               withRedirect("", " "+loopbackPort),
		"two spellings that disagree": withRedirect("http://127.0.0.1:9999"+callbackPath, loopbackPort),
	}
	for name, query := range cases {
		query.Set("state", signInState)
		query.Set("code_challenge", pkceChallengeOf(verifier))
		query.Set("code_challenge_method", pkceMethod)
		if rec := f.get(RouteAuthorize, query); rec.Code != http.StatusForbidden {
			t.Errorf("the authorize form with %s answered %d, want %d: %s", name, rec.Code, http.StatusForbidden, rec.Body.String())
		}
	}
	// The address this service does send a code to is the one it rebuilt from
	// the port, and never a value the caller wrote: what the form carries back
	// is the literal loopback target and nothing else.
	rec := f.get(RouteAuthorize, authorizeQuery(verifier))
	if rec.Code != http.StatusOK {
		t.Fatalf("the loopback target's own form answered %d, want %d", rec.Code, http.StatusOK)
	}
	if body := rec.Body.String(); !strings.Contains(body, loopbackTarget) {
		t.Errorf("the sign-in form does not carry the listener's own target %q: %s", loopbackTarget, body)
	}
}

// withRedirect is the same query with one spelling of the target set: the
// redirect_uri, the port, or both.
func withRedirect(redirectURI, port string) url.Values {
	query := url.Values{}
	if redirectURI != "" {
		query.Set("redirect_uri", redirectURI)
	}
	if port != "" {
		query.Set("port", port)
	}
	return query
}

// TestAuthorizeKeepsTheStateAndSendsTheCodeToTheListener: the state is the
// CLI's own value, handed over and compared by it when the callback arrives, so
// it comes back exactly as it was sent, and the code comes back with it to the
// listener the CLI is on.
func TestAuthorizeKeepsTheStateAndSendsTheCodeToTheListener(t *testing.T) {
	f, spy := subscribed(t)
	verifier := freshVerifier(t)
	form := f.get(RouteAuthorize, authorizeQuery(verifier))
	if form.Code != http.StatusOK {
		t.Fatalf("the sign-in form answered %d, want %d", form.Code, http.StatusOK)
	}
	// The form carries the person's token back, so it is not a page a shared
	// cache holds.
	if cache := form.Header().Get("Cache-Control"); cache != "no-store" {
		t.Errorf("the sign-in page is cacheable (%q), and it carries the person's own token", cache)
	}
	rec := f.signedIn(t, f.acceptedToken(t), verifier)
	code, state, target := redirected(t, rec)
	if state != signInState {
		t.Errorf("the redirect carries the state %q, want the one the CLI sent (%q): the CLI compares it, and a value this service chose is one it cannot check", state, signInState)
	}
	if target != loopbackTarget {
		t.Errorf("the code was sent to %q, want %q", target, loopbackTarget)
	}
	if code == "" {
		t.Fatal("the redirect carries no code")
	}
	// Nothing is minted at the sign-in: a browser that never follows the
	// redirect — the ordinary ending of a person who changes their mind —
	// leaves a code with a five-minute life and no key behind it.
	if spy.minted() != 0 {
		t.Errorf("the sign-in itself minted %d key(s), want none: the key is minted at the exchange", spy.minted())
	}
}

// TestTheAuthorizeFormAllowsTheLoopbackItSendsTheCodeTo: the sign-in is a form
// submission that is answered with a 302 to the CLI's listener, and a browser
// checks `form-action` against the redirect a submission leads to as well as
// against the form's own action (CSP3, and Chrome implements it). A policy of
// `'self'` alone therefore fails where no handler can see it — the browser drops
// the redirect and K3.3's listener waits for a code nothing sent — so the
// authorize page allows the one origin this request's own redirect lands on, and
// the pages that answer with a page keep the rule whole.
func TestTheAuthorizeFormAllowsTheLoopbackItSendsTheCodeTo(t *testing.T) {
	f, _ := subscribed(t)
	verifier := freshVerifier(t)
	form := f.get(RouteAuthorize, authorizeQuery(verifier))
	if form.Code != http.StatusOK {
		t.Fatalf("the sign-in form answered %d, want %d", form.Code, http.StatusOK)
	}
	policy := form.Header().Get("Content-Security-Policy")
	// The origin the page allows is read off the redirect the same form's
	// submission really makes, so a change to one without the other is caught
	// rather than agreed with.
	_, _, target := redirected(t, f.signedIn(t, f.acceptedToken(t), verifier))
	address, err := url.Parse(target)
	if err != nil {
		t.Fatalf("parsing the sign-in's own target %q: %v", target, err)
	}
	if want := "form-action 'self' " + address.Scheme + "://" + address.Host; !strings.Contains(policy, want) {
		t.Errorf("the sign-in page's policy %q does not allow %q, which is where its own submission is redirected: a browser drops that redirect and the CLI's listener waits for a code nothing sent", policy, want)
	}
	if strings.Contains(policy, "127.0.0.1:*") {
		t.Errorf("the sign-in page allows every loopback port (%q), and its redirect goes to the one this request validated: the policy names that origin and no other", policy)
	}
	// §11.4's pages answer with a page and never with a redirect, so they keep
	// the three rules whole.
	device := f.get(RouteDeviceApprove, url.Values{})
	if device.Code != http.StatusOK {
		t.Fatalf("the device form answered %d, want %d", device.Code, http.StatusOK)
	}
	if got := device.Header().Get("Content-Security-Policy"); got != signInCSP {
		t.Errorf("the device form's policy is %q, want %q", got, signInCSP)
	}
	start := f.startDevice(t, "acme-laptop")
	confirm := f.post(RouteDeviceApprove, url.Values{
		"user_code": {start.UserCode},
		"id_token":  {f.acceptedToken(t)},
	})
	if confirm.Code != http.StatusOK {
		t.Fatalf("the confirmation page answered %d, want %d: %s", confirm.Code, http.StatusOK, confirm.Body.String())
	}
	if got := confirm.Header().Get("Content-Security-Policy"); got != signInCSP {
		t.Errorf("the confirmation page's policy is %q, want %q: it is the page the licence is handed over from and it answers with itself", got, signInCSP)
	}
}

// TestCodeExchangeRefusesAHostileTarget is the other half of the redirect
// rule, and the one that matters: the exchange takes no target at all. A
// request that names one — a caller trying to move its own code to an address
// of its choosing — is refused for the field these routes never read, and the
// only listener a code was ever bound to is the loopback one the sign-in
// validated.
func TestCodeExchangeRefusesAHostileTarget(t *testing.T) {
	f, _ := subscribed(t)
	verifier := freshVerifier(t)
	code, _, _ := redirected(t, f.signedIn(t, f.acceptedToken(t), verifier))
	rec := f.postJSON(RouteToken, map[string]string{
		"code":          code,
		"code_verifier": verifier,
		"redirect_uri":  hostileRedirect,
	})
	if rec.Code == http.StatusOK {
		t.Fatalf("the exchange read a redirect target out of the request: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "127.0.0.1") || strings.Contains(rec.Body.String(), hostileRedirect) {
		t.Errorf("the refusal names a target: %s", rec.Body.String())
	}
	// The code is still the CLI's: a request that was refused for its own
	// unknown field spent nothing.
	if rec := f.exchanged(code, verifier); rec.Code != http.StatusOK {
		t.Errorf("the exchange answered %d after a request naming an unknown field was refused, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
}

// TestCodeExchangeMintsThePurchasersLicence: the exchange is where the key is
// minted, and what it mints is the subscription the account's own address
// bought — the workspace the checkout bound (TN2), the seats and the term it
// bought, and the rest of the term the customer is in rather than a fresh
// period nobody paid for.
func TestCodeExchangeMintsThePurchasersLicence(t *testing.T) {
	f, spy := subscribed(t)
	verifier := freshVerifier(t)
	code, _, _ := redirected(t, f.signedIn(t, f.acceptedToken(t), verifier))
	answer := decodeBundle(t, f.exchanged(code, verifier))
	if spy.minted() != 1 {
		t.Fatalf("the exchange minted %d key(s), want one", spy.minted())
	}
	asked := spy.asked[0]
	if asked.WorkspaceID != workspaceID {
		t.Errorf("the key binds to the workspace %q, want %q", asked.WorkspaceID, workspaceID)
	}
	if asked.Organisation != signInOrg || asked.Seats != 5 {
		t.Errorf("the key is minted for %q with %d seat(s), want the subscription's own (%q, 5)", asked.Organisation, asked.Seats, signInOrg)
	}
	if asked.Policy != PolicyTeamAnnual {
		t.Errorf("the key is minted under %q, want %q: the row the subscription's term is sold under", asked.Policy, PolicyTeamAnnual)
	}
	if asked.TermDays != 365 {
		t.Errorf("the key covers %d day(s), want the 365 the subscription has: a sign-in covers the rest of the paid term and never a fresh one", asked.TermDays)
	}
	// The key is a real one, read back through the released verifier, and it
	// carries the workspace the checkout bound.
	claims := v1Verified(t, f, answer.Key)
	if claims.WorkspaceID != workspaceID {
		t.Errorf("the key's own claim names the workspace %q, want %q", claims.WorkspaceID, workspaceID)
	}
	// The renewal secret is the one the key carries the hash of (D2135): the
	// record is what a renewal reads, and a secret beside a key is live only if
	// the two agree.
	state, held, err := f.store.KeyState(context.Background(), claims.KeyID)
	if err != nil || !held {
		t.Fatalf("the key's state is not in the store (%v)", err)
	}
	if state.RenewalSecretHash != secretHash(answer.RenewalSecret) {
		t.Error("the renewal secret handed to the account is not the one the key's state holds the hash of")
	}
	records := f.records()
	last := records[len(records)-1]
	if !strings.HasPrefix(last.Source, "signin:") || last.Email != signInAddress {
		t.Errorf("the record written is %q for %q, want a sign-in record for %q", last.Source, last.Email, signInAddress)
	}
}

// TestCodeIsSingleUse: an authorization code is good once. The second exchange
// of the same code — the shape of a code read off a log or out of a browser's
// history — is refused, and the refusal is the sign-in's own uniform sentence,
// which says nothing about whether the code was ever real.
func TestCodeIsSingleUse(t *testing.T) {
	f, spy := subscribed(t)
	verifier := freshVerifier(t)
	code, _, _ := redirected(t, f.signedIn(t, f.acceptedToken(t), verifier))
	first := decodeBundle(t, f.exchanged(code, verifier))
	second := f.exchanged(code, verifier)
	if second.Code != http.StatusForbidden {
		t.Fatalf("the second exchange of one code answered %d, want %d: %s", second.Code, http.StatusForbidden, second.Body.String())
	}
	if body := strings.TrimSpace(second.Body.String()); body != refuseSignIn {
		t.Errorf("the second exchange was refused with %q, want the uniform sentence %q", body, refuseSignIn)
	}
	if spy.minted() != 1 {
		t.Errorf("the code was exchanged twice and minted %d key(s), want one", spy.minted())
	}
	// The first exchange is the one that worked: a second exchange answers
	// nothing about the key it handed over.
	if strings.Contains(second.Body.String(), first.Key) {
		t.Error("the refusal of a spent code repeats the key the first exchange handed over")
	}
}

// TestAuthorizeCodeLivesFiveMinutes: the code's window is the other bound on it
// and it is checked in the same locked read as the spent flag, so a code past it
// mints nothing — and the refusal is the sign-in's own uniform sentence, which
// says nothing about whether the code was ever real.
func TestAuthorizeCodeLivesFiveMinutes(t *testing.T) {
	f, spy := subscribed(t)
	verifier := freshVerifier(t)
	expired, _, _ := redirected(t, f.signedIn(t, f.acceptedToken(t), verifier))
	f.advance(authorizeCodeTTL)
	late := f.exchanged(expired, verifier)
	if late.Code != http.StatusForbidden {
		t.Errorf("an exchange after the code's life answered %d, want %d: %s", late.Code, http.StatusForbidden, late.Body.String())
	}
	if body := strings.TrimSpace(late.Body.String()); body != refuseSignIn {
		t.Errorf("an expired code was refused with %q, want the uniform sentence %q", body, refuseSignIn)
	}
	if spy.minted() != 0 {
		t.Errorf("an expired code minted %d key(s), want none", spy.minted())
	}
	// A second inside the window is still the window: what the route refuses is
	// an expired code and not every exchange that arrives late.
	fresh, _, _ := redirected(t, f.signedIn(t, f.acceptedToken(t), verifier))
	f.advance(authorizeCodeTTL - time.Second)
	decodeBundle(t, f.exchanged(fresh, verifier))
}

// TestCodeExchangeHandsTheCodeBackWhenTheMintFails: the code is spent before the
// key is minted, so a mint that failed has to hand it back — otherwise a person
// whose exchange failed on the service's side signs in at the terminal all over
// again because the minter was briefly unhappy. Handing it back is safe because
// the code is only ever spent by a caller that proved the verifier, and the
// retry has to prove it again.
func TestCodeExchangeHandsTheCodeBackWhenTheMintFails(t *testing.T) {
	f, _ := subscribedWithStore(t, func(_ *fixture, store *Memory) Store {
		return &failingIssuances{Memory: store, refuse: 1}
	})
	verifier := freshVerifier(t)
	code, _, _ := redirected(t, f.signedIn(t, f.acceptedToken(t), verifier))
	failed := f.exchanged(code, verifier)
	if failed.Code == http.StatusOK {
		t.Fatalf("an exchange whose mint failed answered %d: %s", failed.Code, failed.Body.String())
	}
	// The same code and the same verifier: the sign-in is not asked for again.
	answer := decodeBundle(t, f.exchanged(code, verifier))
	if claims := v1Verified(t, f, answer.Key); claims.WorkspaceID != workspaceID {
		t.Errorf("the retried exchange minted for the workspace %q, want %q", claims.WorkspaceID, workspaceID)
	}
}

// TestCodeAndDeviceAnswersAreNotCacheable: every answer these routes give that
// carries a credential is `no-store` — the exchange's key and its renewal
// secret, the device start's device code and the short code a person types, and
// both of the poll's. Nothing else would notice the header going: a shared cache
// holding one of them is a key, or a code that buys one, handed to whoever asks
// for that URL next.
func TestCodeAndDeviceAnswersAreNotCacheable(t *testing.T) {
	f, _ := subscribed(t)
	verifier := freshVerifier(t)
	code, _, _ := redirected(t, f.signedIn(t, f.acceptedToken(t), verifier))
	notCacheable := func(what string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != http.StatusOK {
			t.Fatalf("%s answered %d, want %d: %s", what, rec.Code, http.StatusOK, rec.Body.String())
		}
		if cache := rec.Header().Get("Cache-Control"); cache != "no-store" {
			t.Errorf("%s is cacheable (%q), and what it carries is a credential", what, cache)
		}
	}
	exchange := f.exchanged(code, verifier)
	notCacheable("the exchange's answer", exchange)
	if !strings.Contains(exchange.Body.String(), `"renewal_secret"`) {
		t.Fatalf("the exchange's answer carries no renewal secret to keep out of a cache: %s", exchange.Body.String())
	}
	start := f.postJSON(RouteDeviceStart, map[string]string{"installation": "acme-laptop"})
	notCacheable("the device start's answer", start)
	var started deviceStartAnswer
	if err := json.Unmarshal(start.Body.Bytes(), &started); err != nil {
		t.Fatalf("reading the start's answer %q: %v", start.Body.String(), err)
	}
	if started.DeviceCode == "" || started.UserCode == "" {
		t.Fatalf("the start's answer carries no code to keep out of a cache: %s", start.Body.String())
	}
	f.advance(devicePollInterval)
	pending := f.pollDevice(t, started.DeviceCode)
	notCacheable("a poll waiting for its person", pending)
	f.approveDevice(t, started.UserCode, f.acceptedToken(t))
	f.advance(devicePollInterval)
	answered := f.pollDevice(t, started.DeviceCode)
	notCacheable("the poll's answer", answered)
	if !strings.Contains(answered.Body.String(), `"renewal_secret"`) {
		t.Fatalf("the poll's answer carries no renewal secret to keep out of a cache: %s", answered.Body.String())
	}
}

// TestCodeExchangeRefusesAnAccountHoldingNoLicence: the purchaser binding cuts
// both ways, and this is the other one. A token for an address that never
// bought anything — a stranger's, or an address this service has never seen —
// is a verified sign-in that holds nothing to hand a key for.
func TestCodeExchangeRefusesAnAccountHoldingNoLicence(t *testing.T) {
	f, spy := subscribed(t)
	verifier := freshVerifier(t)
	token := f.tokenWith(t, "email", "stranger@elsewhere.example")
	rec := f.signedIn(t, token, verifier)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a sign-in for an address holding no licence answered %d, want %d: %s", rec.Code, http.StatusForbidden, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "stranger@elsewhere.example") {
		t.Errorf("the refusal repeats the address that holds nothing: %s", rec.Body.String())
	}
	if spy.minted() != 0 {
		t.Errorf("an account holding no licence minted %d key(s), want none", spy.minted())
	}
}

// TestPKCEVerifierIsRequired: the challenge is what binds the code to the
// client that asked for it, so the exchange needs the verifier — and the check
// is made *before* the code is spent, so a caller who has read a code and not
// the verifier cannot burn the holder's flow. `plain` is refused at the door
// for the same reason: a plain challenge is the verifier itself.
func TestPKCEVerifierIsRequired(t *testing.T) {
	f, spy := subscribed(t)
	verifier := freshVerifier(t)
	code, _, _ := redirected(t, f.signedIn(t, f.acceptedToken(t), verifier))
	presented := map[string]string{
		"no verifier at all":           "",
		"another client's verifier":    freshVerifier(t),
		"a verifier that is too short": "short",
	}
	for name, wrong := range presented {
		rec := f.exchanged(code, wrong)
		if rec.Code != http.StatusForbidden {
			t.Errorf("the exchange with %s answered %d, want %d: %s", name, rec.Code, http.StatusForbidden, rec.Body.String())
		}
		if body := strings.TrimSpace(rec.Body.String()); body != refuseSignIn {
			t.Errorf("the exchange with %s was refused with %q, want the uniform sentence", name, body)
		}
	}
	if spy.minted() != 0 {
		t.Errorf("a wrong verifier minted %d key(s), want none", spy.minted())
	}
	// A refusal spends nothing: the holder's own exchange still works, which is
	// what makes a wrong verifier a failed guess rather than a denial of the
	// person's own sign-in.
	decodeBundle(t, f.exchanged(code, verifier))
	// The plain method is refused before a code exists to protect.
	plain := authorizeQuery(verifier)
	plain.Set("code_challenge", verifier)
	plain.Set("code_challenge_method", "plain")
	if rec := f.get(RouteAuthorize, plain); rec.Code != http.StatusForbidden {
		t.Errorf("the authorize form with a plain challenge answered %d, want %d: a plain challenge is the verifier, and a caller that could ask for one could exchange a code it read out of a URL", rec.Code, http.StatusForbidden)
	}
}

// TestDeviceCodeNamesTheInstallationBeforeItApproves: §11.4's second step is
// two requests, and the first is the one that names what is asking. The name is
// a stranger's text and the page shows it as text — escaped, so a name carrying
// markup is a name and not a document — which is the whole of the defence
// against a code typed somewhere other than where it was printed.
func TestDeviceCodeNamesTheInstallationBeforeItApproves(t *testing.T) {
	f, spy := subscribed(t)
	start := f.startDevice(t, "acme-laptop <script>alert(1)</script>")
	confirm := f.post(RouteDeviceApprove, url.Values{
		"user_code": {start.UserCode},
		"id_token":  {f.acceptedToken(t)},
	})
	if confirm.Code != http.StatusOK {
		t.Fatalf("the confirmation page answered %d, want %d: %s", confirm.Code, http.StatusOK, confirm.Body.String())
	}
	body := confirm.Body.String()
	if !strings.Contains(body, "acme-laptop") {
		t.Errorf("the confirmation page does not name the installation that is asking: %s", body)
	}
	if strings.Contains(body, "<script>") {
		t.Errorf("the confirmation page rendered the installation's own text as markup: %s", body)
	}
	if strings.Contains(body, start.DeviceCode) {
		t.Error("the confirmation page carries the device code, which is the CLI's own secret and not the person's to hold")
	}
	if spy.minted() != 0 {
		t.Errorf("naming the installation minted %d key(s), want none: the key is minted at the poll", spy.minted())
	}
	// Nothing is approved until the person confirms, so a terminal that is never
	// answered is never handed a licence.
	if rec := f.pollDevice(t, start.DeviceCode); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), DevicePending) {
		t.Errorf("the poll before the confirmation answered %d: %s, want %s", rec.Code, rec.Body.String(), DevicePending)
	}
}

// TestDeviceCodeApproveRefusesASignInItCannotVerify: the approve route is the
// door a typed user code opens, and what is behind it is a licence — so the
// guard that the person asking for one is **signed in** is what binds the
// handover to an account rather than to whoever completes a code. Every token
// the licence project did not sign, or signed for an address its holder never
// proved, or did not issue at all is refused with the sign-in's own uniform
// sentence, on the request that renders the confirmation as much as on the one
// that approves, and the code is left waiting.
func TestDeviceCodeApproveRefusesASignInItCannotVerify(t *testing.T) {
	f, spy := subscribed(t)
	cases := map[string]string{
		"another project's token":            signIDToken(t, signInKey(), licenceKeyID, "RS256", f.licenceClaims(anotherProject)),
		"an address its holder never proved": f.tokenWith(t, "email_verified", false),
		"not a token at all":                 "not-a-token",
	}
	for name, token := range cases {
		start := f.startDevice(t, "acme-laptop")
		confirm := f.post(RouteDeviceApprove, url.Values{"user_code": {start.UserCode}, "id_token": {token}})
		if confirm.Code != http.StatusForbidden {
			t.Errorf("%s: the confirmation page answered %d, want %d: %s", name, confirm.Code, http.StatusForbidden, confirm.Body.String())
		}
		if body := strings.TrimSpace(confirm.Body.String()); body != refuseSignIn {
			t.Errorf("%s: the confirmation was refused with %q, want the uniform sentence %q", name, body, refuseSignIn)
		}
		done := f.post(RouteDeviceApprove, url.Values{
			"user_code": {start.UserCode},
			"id_token":  {token},
			"confirm":   {"1"},
		})
		if done.Code != http.StatusForbidden {
			t.Errorf("%s: the approval answered %d, want %d: %s", name, done.Code, http.StatusForbidden, done.Body.String())
		}
		// Nothing was approved: the code the terminal is holding is still
		// waiting for a person, and no key exists behind it.
		f.advance(devicePollInterval)
		if rec := f.pollDevice(t, start.DeviceCode); !strings.Contains(rec.Body.String(), DevicePending) {
			t.Errorf("%s: the poll answered %d %s, want %s: the code was approved without a sign-in", name, rec.Code, rec.Body.String(), DevicePending)
		}
	}
	if spy.minted() != 0 {
		t.Errorf("a sign-in that did not verify minted %d key(s), want none", spy.minted())
	}
}

// TestDeviceCodeApproveRefusesAnAccountHoldingNoLicence is the other half of the
// same guard: a verified sign-in is not a licence. An address that bought
// nothing is refused at the confirmation — before the page that names the
// installation is rendered at all — so the code stays unapproved rather than
// binding a subscription the account does not hold.
func TestDeviceCodeApproveRefusesAnAccountHoldingNoLicence(t *testing.T) {
	f, spy := subscribed(t)
	start := f.startDevice(t, "acme-laptop")
	stranger := f.tokenWith(t, "email", "stranger@elsewhere.example")
	confirm := f.post(RouteDeviceApprove, url.Values{"user_code": {start.UserCode}, "id_token": {stranger}})
	if confirm.Code != http.StatusForbidden {
		t.Fatalf("the confirmation page answered %d for an account holding no licence, want %d: %s", confirm.Code, http.StatusForbidden, confirm.Body.String())
	}
	if body := strings.TrimSpace(confirm.Body.String()); body != refuseNoLicence {
		t.Errorf("the confirmation was refused with %q, want %q", body, refuseNoLicence)
	}
	if strings.Contains(confirm.Body.String(), "acme-laptop") {
		t.Error("the page named the requesting installation to an account that holds no licence")
	}
	done := f.post(RouteDeviceApprove, url.Values{
		"user_code": {start.UserCode},
		"id_token":  {stranger},
		"confirm":   {"1"},
	})
	if done.Code != http.StatusForbidden {
		t.Errorf("the approval answered %d, want %d: %s", done.Code, http.StatusForbidden, done.Body.String())
	}
	// The code is still nobody's: an account with no licence cannot bind this
	// installation to a subscription it does not hold.
	f.advance(devicePollInterval)
	if rec := f.pollDevice(t, start.DeviceCode); !strings.Contains(rec.Body.String(), DevicePending) {
		t.Errorf("the poll answered %d %s, want %s: the code was approved for an account holding no licence", rec.Code, rec.Body.String(), DevicePending)
	}
	if spy.minted() != 0 {
		t.Errorf("an account holding no licence minted %d key(s), want none", spy.minted())
	}
}

// TestDeviceCodeAnswersTheKeyOnceApproved is §11.4 end to end: the CLI starts,
// the person signs in and confirms, and the poll that follows is answered with
// the bundle — once. What is minted is the same account's subscription as the
// browser flow's, because it is the same binding: the key goes to the account
// whose verified address bought the licence, whichever door it came through.
func TestDeviceCodeAnswersTheKeyOnceApproved(t *testing.T) {
	f, spy := subscribed(t)
	start := f.startDevice(t, "acme-laptop")
	f.advance(devicePollInterval)
	if rec := f.pollDevice(t, start.DeviceCode); !strings.Contains(rec.Body.String(), DevicePending) {
		t.Fatalf("the first poll answered %s, want %s: nobody has approved the code yet", rec.Body.String(), DevicePending)
	}
	f.approveDevice(t, start.UserCode, f.acceptedToken(t))
	f.advance(devicePollInterval)
	answer := f.pollBundle(t, start.DeviceCode)
	claims := v1Verified(t, f, answer.Key)
	if claims.WorkspaceID != workspaceID {
		t.Errorf("the key the device flow handed over names the workspace %q, want %q", claims.WorkspaceID, workspaceID)
	}
	if asked := spy.asked[0]; asked.TermDays != 365 || asked.Seats != 5 {
		t.Errorf("the device flow minted %d day(s) for %d seat(s), want the subscription's own (365, 5)", asked.TermDays, asked.Seats)
	}
	// The code answers once. A second poll is a code this service is not
	// holding, and it is refused rather than answered twice: the bundle is a
	// bearer credential and a second copy is a second holder.
	f.advance(devicePollInterval)
	again := f.pollDevice(t, start.DeviceCode)
	if again.Code != http.StatusForbidden {
		t.Errorf("the second poll of an answered code answered %d, want %d: %s", again.Code, http.StatusForbidden, again.Body.String())
	}
	if strings.Contains(again.Body.String(), answer.Key) {
		t.Error("the second poll repeated the key")
	}
	// The verification address is built from the intake's own origin and not
	// from anything a caller sent (§7.2), so a caller cannot point a person's
	// browser anywhere it likes.
	if !strings.HasPrefix(start.VerificationURI, intakeOrigin) {
		t.Errorf("the verification address is %q, want one built from the intake's own origin %q", start.VerificationURI, intakeOrigin)
	}
}

// TestDeviceCodeAnswersOneKeyWhenItsMintOutlivesThePoll: the approved code is
// taken out of the table **before** the key is minted, so a second poll that
// arrives while the first one's mint is still running finds nothing. A code
// dropped only after the mint returns would hand a second key to a second poll,
// and a store slower than the five-second interval the start advertises is all
// it takes: one approval, two bearer credentials.
func TestDeviceCodeAnswersOneKeyWhenItsMintOutlivesThePoll(t *testing.T) {
	f, spy := subscribedWithStore(t, func(f *fixture, store *Memory) Store {
		return &slowIssuances{Memory: store, took: devicePollInterval, advance: f.advance}
	})
	start := f.startDevice(t, "acme-laptop")
	f.approveDevice(t, start.UserCode, f.acceptedToken(t))
	f.advance(devicePollInterval)
	first := f.pollBundle(t, start.DeviceCode)
	// The mint took a whole interval, so this poll is inside the code's life and
	// past the rate the start asked for: it reaches the code, and the code is
	// gone.
	again := f.pollDevice(t, start.DeviceCode)
	if again.Code != http.StatusForbidden {
		t.Errorf("a poll arriving behind a slow mint answered %d, want %d: %s", again.Code, http.StatusForbidden, again.Body.String())
	}
	if body := strings.TrimSpace(again.Body.String()); body != refuseDevice {
		t.Errorf("the second poll was refused with %q, want %q", body, refuseDevice)
	}
	if strings.Contains(again.Body.String(), first.Key) {
		t.Error("the second poll repeated the key the first one was answered with")
	}
	if spy.minted() != 1 {
		t.Errorf("one approval minted %d key(s), want one", spy.minted())
	}
}

// TestDeviceCodeHandsItsCodeBackWhenTheMintFails is the other half of taking the
// code before the mint: a poll that failed hands it back, because the person
// approved this installation once and the key that failed is one nobody
// received. Without the hand-back the terminal polls a code this service has
// dropped and is told, for the rest of the ten minutes, that its approval was
// never there.
func TestDeviceCodeHandsItsCodeBackWhenTheMintFails(t *testing.T) {
	f, _ := subscribedWithStore(t, func(_ *fixture, store *Memory) Store {
		return &failingIssuances{Memory: store, refuse: 1}
	})
	start := f.startDevice(t, "acme-laptop")
	f.approveDevice(t, start.UserCode, f.acceptedToken(t))
	f.advance(devicePollInterval)
	failed := f.pollDevice(t, start.DeviceCode)
	if failed.Code == http.StatusOK {
		t.Fatalf("a poll whose mint failed answered %d: %s", failed.Code, failed.Body.String())
	}
	f.advance(devicePollInterval)
	answer := f.pollBundle(t, start.DeviceCode)
	if claims := v1Verified(t, f, answer.Key); claims.WorkspaceID != workspaceID {
		t.Errorf("the retried poll minted for the workspace %q, want %q", claims.WorkspaceID, workspaceID)
	}
}

// TestDeviceCodeExpiresAndIsRateLimited: the short code is eight characters, so
// what bounds a guess is not its entropy but its life and the rate it may be
// asked about — ten minutes and one poll every five seconds, which is what the
// start's own answer tells the CLI.
func TestDeviceCodeExpiresAndIsRateLimited(t *testing.T) {
	f, _ := subscribed(t)
	start := f.startDevice(t, "acme-laptop")
	if start.ExpiresIn != int(deviceCodeTTL/time.Second) || start.Interval != int(devicePollInterval/time.Second) {
		t.Errorf("the start answered expires_in=%d interval=%d, want %d and %d", start.ExpiresIn, start.Interval, int(deviceCodeTTL/time.Second), int(devicePollInterval/time.Second))
	}
	f.advance(devicePollInterval)
	f.pollDevice(t, start.DeviceCode)
	// A poll inside the interval is told to slow down rather than served, and
	// the answer names the interval the CLI is to wait.
	early := f.pollDevice(t, start.DeviceCode)
	if early.Code != http.StatusTooManyRequests {
		t.Fatalf("a poll inside the interval answered %d, want %d: %s", early.Code, http.StatusTooManyRequests, early.Body.String())
	}
	if retry := early.Header().Get("Retry-After"); retry != "5" {
		t.Errorf("the slow-down names %q seconds, want 5", retry)
	}
	// The code's own life is the bound, and it is the start's answer read back.
	f.advance(deviceCodeTTL)
	if rec := f.pollDevice(t, start.DeviceCode); rec.Code != http.StatusForbidden {
		t.Errorf("a poll after the code's life answered %d, want %d: %s", rec.Code, http.StatusForbidden, rec.Body.String())
	}
	// An expired code is not approved into existence either: the person's
	// confirmation reaches nothing.
	expired := f.startDevice(t, "acme-laptop")
	f.advance(deviceCodeTTL)
	done := f.post(RouteDeviceApprove, url.Values{
		"user_code": {expired.UserCode},
		"id_token":  {f.acceptedToken(t)},
		"confirm":   {"1"},
	})
	if done.Code == http.StatusOK {
		t.Errorf("a confirmation for an expired code answered %d: %s", done.Code, done.Body.String())
	}
}

// TestDeviceCodePollsForItsWholeLife: the start's answer tells the CLI to ask
// every five seconds for ten minutes, and the poll is not on the intake's own
// rate — that bucket is the intake's own (the fixture's is fifty an hour), and
// one sign-in's polls would empty it, ending the flow in the intake's uniform
// refusal and locking every caller behind the same address out of every door.
// What bounds the poll is the interval it keeps per code, so the whole life of
// one code is answered `pending` and the intake's other doors still answer
// beside it.
func TestDeviceCodePollsForItsWholeLife(t *testing.T) {
	f, _ := subscribed(t)
	start := f.startDevice(t, "acme-laptop")
	// One poll short of the code's life: the last one the CLI sends lands on the
	// instant the code expires, which is its own test.
	life := int(deviceCodeTTL/devicePollInterval) - 1
	for poll := 1; poll <= life; poll++ {
		f.advance(devicePollInterval)
		if rec := f.pollDevice(t, start.DeviceCode); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), DevicePending) {
			t.Fatalf("poll %d of the code's life answered %d %s, want %s", poll, rec.Code, rec.Body.String(), DevicePending)
		}
	}
	// The same address, still inside the intake's window: a sign-in must not
	// cost the person signing in — or anyone sharing their address — the
	// routes the intake's own rate bounds. A renewal naming no key is refused
	// on its shape (403), which is the answer the address's own bucket leaves
	// it; a spent bucket would be 429 before the body was read.
	if rec := f.raw(RouteRenew, "{}"); rec.Code != http.StatusForbidden {
		t.Errorf("a renewal from this address answered %d (%s) after a sign-in's polls, want 403: the poll is spending the intake's own rate", rec.Code, rec.Body.String())
	}
}

// TestDeviceCodePollsAreBounded: the poll is reachable by anyone and it reads
// the table every other route of the flow takes the same lock on, so what a
// stranger can make it do has to be bounded by something other than how many
// times they ask. Two things do it — a code this process is not holding is
// recorded nowhere, so the poll table holds one row per code the start route
// issued, and a caller above the poll's own rate is turned away before it reaches
// that table — and a flood of guesses must therefore leave every table exactly as
// it was, with the intake's own doors beside it still answering.
func TestDeviceCodePollsAreBounded(t *testing.T) {
	f, _ := subscribed(t)
	start := f.startDevice(t, "acme-laptop")
	// One poll of the live code, which is what a flow's own first poll does: the
	// table then holds what one running sign-in has it hold.
	if rec := f.pollDevice(t, start.DeviceCode); rec.Code != http.StatusOK {
		t.Fatalf("the flow's own first poll answered %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	before := f.codesHeld()
	// Codes this service never issued, until the poll's own rate says stop. Each
	// one is a guess at a 256-bit code, and it must cost the service a lookup and
	// nothing it keeps.
	at := 0
	for guess := 1; guess <= 400 && at == 0; guess++ {
		if rec := f.pollDevice(t, freshSecret(t)); rec.Code == http.StatusTooManyRequests {
			at = guess
		}
	}
	if at == 0 {
		t.Fatal("400 polls of codes this service never issued were all served: the poll has no rate of its own")
	}
	if after := f.codesHeld(); after != before {
		t.Errorf("a flood of %d polls left the flow holding %+v, want %+v: an unauthenticated poll is growing what every route of the flow locks", at, after, before)
	}
	// The poll's rate is its own bucket and not the intake's, so the flood above
	// must not have spent the allowance the address it came from shares with
	// every other door: a renewal from it is refused on its shape and not with
	// the limiter's answer.
	if rec := f.raw(RouteRenew, "{}"); rec.Code != http.StatusForbidden {
		t.Errorf("a renewal from this address answered %d (%s) after a flood of polls, want 403: the poll is spending the intake's own rate", rec.Code, rec.Body.String())
	}
}

// codeTables is how many rows the two flows are holding: the authorize codes,
// the device codes, and the poll bookkeeping. The test drives one request at a
// time, so this reads the maps without the lock the routes take.
type codeTables struct {
	codes   int
	devices int
	polls   int
}

func (f *fixture) codesHeld() codeTables {
	f.t.Helper()
	tables := f.svc.codes
	return codeTables{codes: len(tables.codes), devices: len(tables.devices), polls: len(tables.polls)}
}

// TestUnknownAndExpiredDeviceCodesAnswerAlike: the poll is reachable by anyone
// and the codes are short, so what it must never be is a way to ask whether a
// code exists. A code that was never issued and one that has run out are
// answered with the same status and the same sentence.
func TestUnknownAndExpiredDeviceCodesAnswerAlike(t *testing.T) {
	f, _ := subscribed(t)
	start := f.startDevice(t, "acme-laptop")
	f.advance(deviceCodeTTL)
	expired := f.pollDevice(t, start.DeviceCode)
	unknown := f.pollDevice(t, freshSecret(t))
	if unknown.Code != expired.Code || unknown.Body.String() != expired.Body.String() {
		t.Errorf("an unknown code is answered %d %q and an expired one %d %q: the difference is a lookup",
			unknown.Code, unknown.Body.String(), expired.Code, expired.Body.String())
	}
	if expired.Code != http.StatusForbidden {
		t.Errorf("an expired code answered %d, want %d", expired.Code, http.StatusForbidden)
	}
}

// TestTokenFromAnotherProjectIsRefused: the sign-in reads the **licence
// project's** tokens and no other project's (D2144, TN3). A token a customer's
// own workspace project signed — or another installation's — proves only that
// somebody controls that project, so it is refused before any claim in it is
// read, and the refusal repeats neither the token nor the audience that failed
// it.
func TestSignInFlowTokenFromAnotherProjectIsRefused(t *testing.T) {
	f, spy := subscribed(t)
	verifier := freshVerifier(t)
	token := signIDToken(t, signInKey(), licenceKeyID, "RS256", f.licenceClaims(anotherProject))
	rec := f.signedIn(t, token, verifier)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a token minted for another project answered %d, want %d: %s", rec.Code, http.StatusForbidden, rec.Body.String())
	}
	if body := strings.TrimSpace(rec.Body.String()); body != refuseSignIn {
		t.Errorf("the refusal is %q, want the uniform sentence", body)
	}
	if strings.Contains(rec.Body.String(), anotherProject) || strings.Contains(rec.Body.String(), token) {
		t.Errorf("the refusal names the token or the project that failed it: %s", rec.Body.String())
	}
	if spy.minted() != 0 {
		t.Errorf("another project's token minted %d key(s), want none", spy.minted())
	}
	// The same is true of the issuer, which is built from the same project id.
	wrongIssuer := f.tokenWith(t, "iss", "https://securetoken.google.com/"+anotherProject)
	if rec := f.signedIn(t, wrongIssuer, verifier); rec.Code != http.StatusForbidden {
		t.Errorf("a token another project issued answered %d, want %d", rec.Code, http.StatusForbidden)
	}
}

// TestARevokedLicenceGetsNoKeyAtSignIn: a refund leaves the subscription running
// (`withdrawn`), so what stops the sign-in is the licence's own status.
func TestARevokedLicenceGetsNoKeyAtSignIn(t *testing.T) {
	f, spy := signingIn(t)
	f.purchase("evt-signin", signInOrg, 5, 365)
	f.advance(time.Minute)
	newer := purchaseEvent("evt-newer", signInOrg, 5, 365)
	newer.Subscription, newer.WorkspaceID, newer.Email, newer.OccurredAt = "sub-newer", "ws-newer", signInAddress, f.now
	f.boughtEvent(t, newer)
	refund := func(subscription string) {
		t.Helper()
		if rec := f.event(Event{ID: "evt-refund-" + subscription, Type: EventRefund, Subscription: subscription}); rec.Code != http.StatusOK {
			t.Fatalf("the refund answered %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
		}
	}

	// The newest licence is refunded, so the one that still runs is answered.
	refund("sub-newer")
	v1Verified(t, f, f.signInBundle(t).Key)
	records := f.records()
	if last := records[len(records)-1]; last.Subscription != "sub-"+signInOrg {
		t.Errorf("the sign-in minted for %q, want the licence that still runs", last.Subscription)
	}

	// The refund lands between the code and its exchange.
	verifier := freshVerifier(t)
	code, _, _ := redirected(t, f.signedIn(t, f.acceptedToken(t), verifier))
	refund("sub-" + signInOrg)
	minted := spy.minted()
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"the exchange of an earlier code": f.exchanged(code, verifier),
		"a new sign-in":                   f.signedIn(t, f.acceptedToken(t), freshVerifier(t)),
	} {
		if body := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusForbidden || body != refuseNoLicence {
			t.Errorf("%s was answered %d %q, want %d %q", name, rec.Code, body, http.StatusForbidden, refuseNoLicence)
		}
	}
	if spy.minted() != minted {
		t.Errorf("a revoked licence minted %d key(s), want none", spy.minted()-minted)
	}
}

// refundedMidMint is a store whose refund lands after the key is made and before
// it is recorded.
type refundedMidMint struct {
	*Memory
	refund func()
}

func (s *refundedMidMint) SaveKeyState(ctx context.Context, state KeyState) error {
	s.refund()
	return s.Memory.SaveKeyState(ctx, state)
}

func TestARefundDuringTheSignInWithdrawsItsKey(t *testing.T) {
	f, spy := subscribedWithStore(t, func(f *fixture, store *Memory) Store {
		return &refundedMidMint{Memory: store, refund: func() {
			if rec := f.event(Event{ID: "evt-refund", Type: EventRefund, Subscription: "sub-" + signInOrg}); rec.Code != http.StatusOK {
				t.Errorf("the refund answered %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
			}
		}}
	})
	verifier := freshVerifier(t)
	code, _, _ := redirected(t, f.signedIn(t, f.acceptedToken(t), verifier))
	if rec := f.exchanged(code, verifier); rec.Code != http.StatusForbidden || spy.minted() != 1 {
		t.Errorf("the exchange was answered %d after %d mint(s), want %d after one", rec.Code, spy.minted(), http.StatusForbidden)
	}
	records := f.records()
	last, withdrawn := records[len(records)-1], false
	for _, entry := range f.revocations() {
		withdrawn = withdrawn || entry.KeyID == last.KeyID
	}
	if !strings.HasPrefix(last.Source, "signin:") || !withdrawn {
		t.Errorf("the key of %q is not on the revocation list", last.Source)
	}
}

func TestACancelledSubscriptionGetsNoKeyAtSignIn(t *testing.T) {
	f, _ := subscribed(t)
	f.event(Event{ID: "evt-cancel", Type: EventCancellation, Organisation: signInOrg})
	f.advance(time.Hour)
	rec := f.signedIn(t, f.acceptedToken(t), freshVerifier(t))
	if body := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusForbidden || body != refuseNoLicence {
		t.Errorf("the sign-in was answered %d %q, want %d %q", rec.Code, body, http.StatusForbidden, refuseNoLicence)
	}
}

// TestTokenFromASecondSignInLeavesTheEarlierKeyLive: K2.3's rule for a
// re-download is that the new bundle replaces the secret the account already
// holds, and neither of this flow's two issue paths — the exchange and the
// device poll — rotates anything today.
//
// The link a rotation would read **does** exist for a key this flow minted:
// signInSource writes `signin:<subscription>:<key id>`, which is what a scan of
// the subscription's issuances would find. What does not exist is that link for
// the licence's other keys: the key a paid licence's binding mints is recorded
// under the binding's own source (workspaces.go's `bindingPrefix`), a seat
// change's and the merchant's own renewal under the merchant's event or the key
// they rotated (renew.go's `rotationSource`), and none of them is the `signin:`
// link this flow's rotation reads. So a rotation written here would be half of
// K2.3's rule: it would end the bundle an earlier **sign-in** handed out and
// leave the licence's other bundles live beside it, still renewable, which is
// eviction a leaked key survives. What a second sign-in should do to a key
// another machine is already renewing is a decision about what a re-download
// is, and it is reported rather than invented.
//
// This test pins both halves of what is true today, and it is the one to turn
// around when the decision lands: making a sign-in rotate shows up as the first
// key no longer renewing below, and recording which key a subscription holds
// shows up as the purchase's record or state carrying the subscription. The
// portal has already made that decision and put the rotation on its own tasks —
// the binding (P3.1's `TestRebindRotatesTheSecret`) and the reveal (P3.2's
// `TestRevealRotatesTheSecret`, the 24-hour handover of D2182 as amended) — so
// what this test is waiting on is P3.1/P3.2 landing, not a repair here.
func TestTokenFromASecondSignInLeavesTheEarlierKeyLive(t *testing.T) {
	f, spy := subscribed(t)
	purchased := f.records()[0]
	before, held, err := f.store.KeyState(context.Background(), purchased.KeyID)
	if err != nil || !held {
		t.Fatalf("reading the purchase's key state back (%v, held=%v)", err, held)
	}
	first := f.signInBundle(t)
	second := f.signInBundle(t)
	if spy.minted() != 2 {
		t.Fatalf("two sign-ins minted %d key(s), want two", spy.minted())
	}
	if first.Key == second.Key {
		t.Fatalf("the second sign-in answered the same key %s, so there is nothing here about what a re-download does", first.Key)
	}
	firstClaims := v1Verified(t, f, first.Key)
	// The link exists, for this flow's own key: a rotation scanning the
	// subscription's issuances would find the key the new one succeeds.
	records := f.records()
	linked := false
	for _, record := range records {
		if record.Source == signInSource("sub-"+signInOrg, firstClaims.KeyID) {
			linked = true
		}
	}
	if !linked {
		t.Fatalf("no issuance carries %q: the link a rotation would read is not written", signInSource("sub-"+signInOrg, firstClaims.KeyID))
	}
	// And the record the licence's own key was minted under is the binding's
	// source, `binding:<entitlement id>:<nonce>` (workspaces.go) and never the
	// merchant's event id: the purchase mints nothing at all (D2196), so the
	// event a customer paid by names no record here.
	if !strings.HasPrefix(purchased.Source, bindingPrefix) {
		t.Errorf("the licence's key was recorded as %q, want a %q source: the binding is the act that mints a paid licence's key, and the purchase itself mints nothing (D2196)", purchased.Source, bindingPrefix)
	}
	for _, record := range records {
		if record.KeyID == purchased.KeyID && record.Source != purchased.Source {
			t.Errorf("the purchase's key has a second record %q, so a rotation can reach the merchant's key too: turn this test around", record.Source)
		}
	}
	// Both bundles are live after the second sign-in: the earlier sign-in's key
	// is on no revocation list and still renews with the secret it handed out,
	// and the purchase's key state is the one the purchase wrote — no rotation
	// touched either, which is what a leaked bundle survives today.
	if listed := f.revocations(); len(listed) != 0 {
		t.Errorf("the revocation list holds %+v, want nothing: neither sign-in revoked a key", listed)
	}
	after, held, err := f.store.KeyState(context.Background(), purchased.KeyID)
	if err != nil || !held {
		t.Fatalf("the purchase's key state after two sign-ins (%v, held=%v)", err, held)
	}
	if after.RenewalSecretHash != before.RenewalSecretHash {
		t.Errorf("the purchase's key carries %q now, want the secret the purchase handed out: a sign-in rotated a key it was not handed", after.RenewalSecretHash)
	}
	f.inTheRenewalWindow(t, firstClaims.KeyID)
	renewed := answerOf(t, f.call(RouteRenew, RenewalCall{
		KeyID:         firstClaims.KeyID,
		WorkspaceID:   workspaceID,
		RenewalSecret: first.RenewalSecret,
	}))
	if renewed.Key == "" {
		t.Errorf("the first sign-in's key was answered %+v, want a successor: the secret a leak holds still renews after a sign-in", renewed)
	}
}

// TestTokenFromAnUnverifiedEmailIsRefused: the purchaser binding is the
// address, so a token asserting an address its holder never proved must not
// reach a key — otherwise anybody could bind themselves to somebody else's
// licence by typing their address into a Firebase account. The verifier refuses
// it, and it is refused before this service reads a claim: the account the
// sign-in answers is the **verified** one or there is no sign-in.
func TestTokenFromAnUnverifiedEmailIsRefused(t *testing.T) {
	f, spy := subscribed(t)
	verifier := freshVerifier(t)
	unverified := f.tokenWith(t, "email_verified", false)
	if rec := f.signedIn(t, unverified, verifier); rec.Code != http.StatusForbidden {
		t.Errorf("a token whose address is unverified answered %d, want %d: %s", rec.Code, http.StatusForbidden, rec.Body.String())
	}
	// A missing claim is not a verified one either: the binding reads a claim
	// that is true and never a claim that is merely absent.
	absent := f.licenceClaims(licenceProject)
	delete(absent, "email_verified")
	if rec := f.signedIn(t, signIDToken(t, signInKey(), licenceKeyID, "RS256", absent), verifier); rec.Code != http.StatusForbidden {
		t.Errorf("a token with no email_verified claim answered %d, want %d", rec.Code, http.StatusForbidden)
	}
	// A token with no address at all: without one there is nothing to bind the
	// key to.
	none := f.licenceClaims(licenceProject)
	delete(none, "email")
	if rec := f.signedIn(t, signIDToken(t, signInKey(), licenceKeyID, "RS256", none), verifier); rec.Code != http.StatusForbidden {
		t.Errorf("a token asserting no address answered %d, want %d", rec.Code, http.StatusForbidden)
	}
	if spy.minted() != 0 {
		t.Errorf("an unverified address minted %d key(s), want none", spy.minted())
	}
}

// TestTokenFromASignerTheProjectDoesNotPublishIsRefused: a token that is
// well-formed and inside its window and signed by a key the licence project
// does not publish — or signed another way — is refused, and the refusal is the
// same uniform sentence as every other.
func TestTokenFromASignerTheProjectDoesNotPublishIsRefused(t *testing.T) {
	f, spy := subscribed(t)
	verifier := freshVerifier(t)
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generating another key: %v", err)
	}
	cases := map[string]string{
		"a key id the project does not publish": signIDToken(t, signInKey(), anotherKeyID, "RS256", f.licenceClaims(licenceProject)),
		"another key's signature":               signIDToken(t, other, licenceKeyID, "RS256", f.licenceClaims(licenceProject)),
		"a token signed another way":            signIDToken(t, signInKey(), licenceKeyID, "HS256", f.licenceClaims(licenceProject)),
		"not a token at all":                    "not-a-token",
	}
	for name, token := range cases {
		rec := f.signedIn(t, token, verifier)
		if rec.Code != http.StatusForbidden {
			t.Errorf("the sign-in with %s answered %d, want %d: %s", name, rec.Code, http.StatusForbidden, rec.Body.String())
		}
		if body := strings.TrimSpace(rec.Body.String()); body != refuseSignIn {
			t.Errorf("the sign-in with %s was refused with %q, want the uniform sentence", name, body)
		}
	}
	if spy.minted() != 0 {
		t.Errorf("a token this project did not sign minted %d key(s), want none", spy.minted())
	}
}

// TestNoVerifierConfiguredRefusesEverySignIn: `Deps.SignIn` is the portal's seam
// (P1.0, P1.3) and a deployment may start without one — New refuses a missing
// seam only for the routes that deployment mounts, and the §11 routes reach the
// seam only at the moment a form carries a token. What such a deployment must
// never do is answer a finished sign-in, so both of §11's doors refuse every
// caller with the sign-in's own uniform sentence — the one a person would have
// been given anyway — and nothing is minted, approved or kept.
//
// The seam is cleared on the running service rather than left out of the
// deployment, because in this binary New refuses a nil one whatever is mounted:
// P1.0's own probe route (api_test.go) declares `needSignIn`, and the deployment
// this test is about is one that mounts no such route. The flows read the field
// per request, so clearing it is the deployment.
func TestNoVerifierConfiguredRefusesEverySignIn(t *testing.T) {
	f, spy := subscribed(t)
	f.svc.signIn = nil
	verifier := freshVerifier(t)

	// The door still opens: the form is static and what is missing is the check,
	// which is answered where the token would have been read.
	if form := f.get(RouteAuthorize, authorizeQuery(verifier)); form.Code != http.StatusOK {
		t.Fatalf("the sign-in form answered %d with no verifier configured, want %d: %s", form.Code, http.StatusOK, form.Body.String())
	}
	rec := f.signedIn(t, f.acceptedToken(t), verifier)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("the sign-in answered %d with no verifier configured, want %d: %s", rec.Code, http.StatusForbidden, rec.Body.String())
	}
	// The sentence is the sign-in's own and not the one about a licence: the
	// account here holds one, and a service that cannot check a token must say
	// the same thing to it as to a stranger rather than report what it found.
	if body := strings.TrimSpace(rec.Body.String()); body != refuseSignIn {
		t.Errorf("the sign-in was refused with %q, want the uniform sentence %q", body, refuseSignIn)
	}
	if held := f.codesHeld(); held.codes != 0 {
		t.Errorf("the refused sign-in left %d authorize code(s) behind, want none: a code is a bundle waiting to be collected", held.codes)
	}

	// §11.4's other door, at both of its steps: the code the terminal is holding
	// stays unapproved, so its poll is still told to wait.
	start := f.startDevice(t, "acme-laptop")
	confirm := f.post(RouteDeviceApprove, url.Values{"user_code": {start.UserCode}, "id_token": {f.acceptedToken(t)}})
	if confirm.Code != http.StatusForbidden {
		t.Fatalf("the confirmation page answered %d with no verifier configured, want %d: %s", confirm.Code, http.StatusForbidden, confirm.Body.String())
	}
	if body := strings.TrimSpace(confirm.Body.String()); body != refuseSignIn {
		t.Errorf("the confirmation was refused with %q, want the uniform sentence %q", body, refuseSignIn)
	}
	done := f.post(RouteDeviceApprove, url.Values{
		"user_code": {start.UserCode},
		"id_token":  {f.acceptedToken(t)},
		"confirm":   {"1"},
	})
	if done.Code != http.StatusForbidden {
		t.Fatalf("the approval answered %d with no verifier configured, want %d: %s", done.Code, http.StatusForbidden, done.Body.String())
	}
	f.advance(devicePollInterval)
	if rec := f.pollDevice(t, start.DeviceCode); !strings.Contains(rec.Body.String(), DevicePending) {
		t.Errorf("the poll answered %d %s with no verifier configured, want %s: the code was approved without a sign-in", rec.Code, rec.Body.String(), DevicePending)
	}
	if spy.minted() != 0 {
		t.Errorf("a deployment holding no verifier minted %d key(s), want none", spy.minted())
	}
}

// deviceStartAnswer is §11.4's first answer as K3.3's CLI reads it.
type deviceStartAnswer struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
}

// startDevice is §11.4's first call.
func (f *fixture) startDevice(t *testing.T, installation string) deviceStartAnswer {
	t.Helper()
	rec := f.postJSON(RouteDeviceStart, map[string]string{"installation": installation})
	if rec.Code != http.StatusOK {
		t.Fatalf("the device start answered %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var answer deviceStartAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("reading the start's answer %q: %v", rec.Body.String(), err)
	}
	if answer.DeviceCode == "" || answer.UserCode == "" || answer.VerificationURI == "" {
		t.Fatalf("the start's answer %q is missing something the CLI needs", rec.Body.String())
	}
	return answer
}

// pollDevice is §11.4's third call.
func (f *fixture) pollDevice(t *testing.T, device string) *httptest.ResponseRecorder {
	t.Helper()
	return f.postJSON(RouteDevicePoll, map[string]string{"device_code": device})
}

// pollBundle is a poll that is answered with the bundle.
func (f *fixture) pollBundle(t *testing.T, device string) bundle {
	t.Helper()
	rec := f.pollDevice(t, device)
	if !strings.Contains(rec.Body.String(), DeviceOK) {
		t.Fatalf("the poll answered %d %s, want the bundle: the code was approved", rec.Code, rec.Body.String())
	}
	var answer bundle
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("reading the poll's answer %q: %v", rec.Body.String(), err)
	}
	if answer.Key == "" || answer.RenewalSecret == "" {
		t.Fatalf("the poll's answer %q carries no key and no renewal secret", rec.Body.String())
	}
	return answer
}

// approveDevice is the person's two steps: the code typed, then the
// confirmation read and submitted.
func (f *fixture) approveDevice(t *testing.T, userCode, token string) {
	t.Helper()
	confirm := f.post(RouteDeviceApprove, url.Values{"user_code": {userCode}, "id_token": {token}})
	if confirm.Code != http.StatusOK {
		t.Fatalf("the confirmation page answered %d, want %d: %s", confirm.Code, http.StatusOK, confirm.Body.String())
	}
	done := f.post(RouteDeviceApprove, url.Values{
		"user_code": {userCode},
		"id_token":  {token},
		"confirm":   {"1"},
	})
	if done.Code != http.StatusOK {
		t.Fatalf("the confirmation answered %d, want %d: %s", done.Code, http.StatusOK, done.Body.String())
	}
}

// The portal's own two doors of the same flows (P3.5). K2.4's routes are the
// CLI's and the pages this repository serves; the SPA's screens are served from
// the portal's origin, where Hosting rewrites `/api/**` to this service and
// nothing else (F21), so what those pages reach is the API's faces of the same
// two steps. The tests below drive them the way the screens do: the authorize
// page's one JSON call, which is answered with the address it navigates to, and
// the device page's two JSON calls with the caller's ID token in a bearer
// header.

// apiAuthorize is the SPA's authorize page's one call: the four parameters the
// terminal sent and the token the session answered, in the JSON body the page's
// own client sends. No bearer header is set, because the token of this step is
// the body's field on both faces (AuthorizeCall) — a case that also wanted to
// pin that a header is ignored would be pinning an encoding rather than a
// decision.
func (f *fixture) apiAuthorize(call map[string]string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.apiAs("", RouteAPIAuthorize, call)
}

// handedOver reads what the API answers a sign-in that landed: the address the
// page navigates to and the two things it carries, in the shape `redirected`
// reads the page's own redirect in. Both faces send the terminal the same
// address, and this is the one the SPA's page is given rather than sent to
// (apiAuthorize).
func handedOver(t *testing.T, rec *httptest.ResponseRecorder) (code, state, target string) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("the sign-in answered %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != apiJSONType {
		t.Errorf("the handover's content type is %q, want %q: the page navigates to a field of it", got, apiJSONType)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("the handover's Cache-Control is %q, want no-store: the answer carries a code", got)
	}
	var answer AuthorizeHandover
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("reading the handover %q: %v", rec.Body.String(), err)
	}
	address, err := url.Parse(answer.Redirect)
	if err != nil {
		t.Fatalf("parsing the handover's address %q: %v", answer.Redirect, err)
	}
	query := address.Query()
	return query.Get("code"), query.Get("state"), address.Scheme + "://" + address.Host + address.Path
}

// apiAs is one of the API's two doors reached the way the SPA's own client
// reaches it (P1.0, client.ts): a JSON body and the caller's ID token in the
// Authorization header, never a field of the body.
func (f *fixture) apiAs(token, path string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		f.t.Fatalf("marshalling the call: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, intakeOrigin+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.RemoteAddr = applicantIP
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

// refusalBody is the API's one refusal shape read back (api.go's `apiError`).
type refusalBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// readAPIRefusal reads one of the API's refusals and answers the sentence: what
// the SPA's client hands a screen is the message, and the status and the
// sentence are the whole of what a caller is told.
func readAPIRefusal(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) string {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("the API answered %d, want %d: %s", rec.Code, wantStatus, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != apiJSONType {
		t.Errorf("the refusal's content type is %q, want %q: the SPA parses one shape", got, apiJSONType)
	}
	var fault refusalBody
	if err := json.Unmarshal(rec.Body.Bytes(), &fault); err != nil {
		t.Fatalf("reading the refusal %q: %v", rec.Body.String(), err)
	}
	if fault.Error.Code != wantCode {
		t.Errorf("the refusal's code is %q, want %q: %s", fault.Error.Code, wantCode, rec.Body.String())
	}
	if fault.Error.Message == "" {
		t.Errorf("the refusal %q carries no sentence for a person to read", rec.Body.String())
	}
	return fault.Error.Message
}

// approveDeviceAPI is the SPA's page's two calls: the code read back, and then
// the handover.
func (f *fixture) approveDeviceAPI(t *testing.T, userCode, token string) {
	f.t.Helper()
	read := f.apiAs(token, RouteAPIDevice, map[string]string{"user_code": typedCode(userCode)})
	if read.Code != http.StatusOK {
		t.Fatalf("reading the code back answered %d, want %d: %s", read.Code, http.StatusOK, read.Body.String())
	}
	done := f.apiAs(token, RouteAPIDevice, map[string]any{"user_code": userCode, "confirm": true})
	if done.Code != http.StatusNoContent {
		t.Fatalf("the handover answered %d, want %d: %s", done.Code, http.StatusNoContent, done.Body.String())
	}
}

// typedCode is a user code as a person types it: what the terminal is showing,
// without the group separator and in whatever case they wrote it.
func typedCode(shown string) string {
	return strings.ToLower(strings.ReplaceAll(shown, "-", ""))
}

// TestTheSPAsDoorsAreTheAPIsOwn: the two screens reach these addresses from the
// portal's origin, so a route outside the subtree Hosting rewrites to this
// service is a route no screen of the SPA can ever reach, and a path under that
// subtree that no area registered is answered `no_route` — which a screen reads
// as the portal failing rather than as anything a person did.
func TestTheSPAsDoorsAreTheAPIsOwn(t *testing.T) {
	f, _ := subscribed(t)
	for _, path := range []string{RouteAPIAuthorize, RouteAPIDevice} {
		if !strings.HasPrefix(path, apiPrefix) {
			t.Errorf("the SPA's door %s is not under %s, the subtree Hosting rewrites to this service", path, apiPrefix)
		}
		if _, known := apiRoutes.lookup(http.MethodPost, path); !known {
			t.Errorf("the API's table holds no POST %s: the SPA's page is answered no_route", path)
		}
	}
	// A method the route does not answer is the API's own refusal and not the
	// subtree's missing path: what is registered is registered for its method.
	if rec := f.api(http.MethodGet, RouteAPIDevice, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("a GET on %s answered %d, want %d: %s", RouteAPIDevice, rec.Code, http.StatusMethodNotAllowed, rec.Body.String())
	}
}

// TestAPIAuthorizeIsTheSignInTheSPAsPageSubmits: §11.3 end to end on the SPA's
// face. The page sends the callback, the state, the challenge and the token its
// session answered, and the answer is the address of the terminal's listener
// carrying a code the terminal really exchanges — a bundle at the end of it,
// which is what a licence login is for.
//
// What the page does with that address is navigate to it, and that is the whole
// reason this face answers an address instead of redirecting: the portal's own
// policy is `form-action 'self'` and a browser checks it against where a
// submission ends, so a page under it cannot be sent to a loopback listener by
// one — the address it navigates to is not a submission and no policy of the
// portal's governs it. Whatever the portal's policy narrows, this answer is
// complete on its own.
func TestAPIAuthorizeIsTheSignInTheSPAsPageSubmits(t *testing.T) {
	f, spy := subscribed(t)
	verifier := freshVerifier(t)
	code, state, target := handedOver(t, f.apiAuthorize(map[string]string{
		"redirect_uri":          loopbackTarget,
		"state":                 signInState,
		"code_challenge":        pkceChallengeOf(verifier),
		"code_challenge_method": pkceMethod,
		"id_token":              f.acceptedToken(t),
	}))
	if target != loopbackTarget || state != signInState {
		t.Fatalf("the sign-in sent the terminal %q with state %q, want %q and %q", target, state, loopbackTarget, signInState)
	}
	f.exchanged(code, verifier)
	if spy.minted() != 1 {
		t.Errorf("the sign-in minted %d key(s) where the bundle is the exchange's, want 1", spy.minted())
	}
	// The other half of the same door: a page a person reloaded sends the code's
	// exchange again and is refused, because a code is good once.
	if again := f.exchanged(code, verifier); again.Code != http.StatusForbidden {
		t.Errorf("a second exchange of the same code answered %d, want %d", again.Code, http.StatusForbidden)
	}
}

// TestAPIAuthorizeRefusesInTheAPIsOwnShape: every refusal before a sign-in is
// verified is one sentence in the API's own error shape (a screen shows the
// sentence the API wrote, and a body it cannot parse is reported as the portal
// failing), and the sentence says nothing — not the parameter that was wrong
// and not whether the address is one this service knows — because a refusal is
// reachable by anyone and an answer that narrowed a guess would be a lookup.
func TestAPIAuthorizeRefusesInTheAPIsOwnShape(t *testing.T) {
	f, _ := subscribed(t)
	verifier := freshVerifier(t)
	intact := func() map[string]string {
		return map[string]string{
			"redirect_uri":          loopbackTarget,
			"state":                 signInState,
			"code_challenge":        pkceChallengeOf(verifier),
			"code_challenge_method": pkceMethod,
			"id_token":              f.acceptedToken(t),
		}
	}
	cases := map[string]func(map[string]string){
		"a target that is not the listener": func(call map[string]string) { call["redirect_uri"] = hostileRedirect },
		"no state":                          func(call map[string]string) { call["state"] = "" },
		"a challenge method this service does not take": func(call map[string]string) {
			call["code_challenge_method"] = "plain"
		},
		"a challenge that is too short": func(call map[string]string) { call["code_challenge"] = "short" },
		"a token another project signed": func(call map[string]string) {
			call["id_token"] = f.tokenWith(t, "aud", anotherProject)
		},
		"no token at all": func(call map[string]string) { call["id_token"] = "" },
		// A field this step does not read is a body it cannot read at all, which
		// is the same refusal: what a caller's mistake was is not something
		// these routes tell (readCall).
		"a field this step does not read": func(call map[string]string) { call["port"] = "53123" },
	}
	sentences := map[string]int{}
	for _, spoil := range cases {
		call := intact()
		spoil(call)
		sentences[readAPIRefusal(t, f.apiAuthorize(call), http.StatusForbidden, signInRefusedCode)]++
	}
	if len(sentences) != 1 || sentences[refuseSignIn] != len(cases) {
		t.Errorf("the sign-in's refusals say %v, want the one uniform sentence %q for every one of them", sentences, refuseSignIn)
	}
	if held := f.codesHeld(); held.codes != 0 {
		t.Errorf("the refused sign-ins left %d authorize code(s) behind, want none: a code is a bundle waiting to be collected", held.codes)
	}
}

// TestAPIAuthorizeTellsAVerifiedAccountWithNoLicence: the one refusal a verified
// caller is told plainly, in the API's shape and with a code of its own — what
// the account holds and what the record says are the service's to repair, and
// the person is told what to do about it.
func TestAPIAuthorizeTellsAVerifiedAccountWithNoLicence(t *testing.T) {
	f, _ := signingIn(t)
	verifier := freshVerifier(t)
	message := readAPIRefusal(t, f.apiAuthorize(map[string]string{
		"redirect_uri":          loopbackTarget,
		"state":                 signInState,
		"code_challenge":        pkceChallengeOf(verifier),
		"code_challenge_method": pkceMethod,
		"id_token":              f.acceptedToken(t),
	}), http.StatusForbidden, noLicenceRefusedCode)
	if message != refuseNoLicence {
		t.Errorf("the refusal says %q, want %q", message, refuseNoLicence)
	}
}

// TestAPIDeviceIsTheFlowTheSPAsPageDrives: §11.4 end to end through the two
// calls the SPA's page makes — the code typed and read back as the name the
// installation gave, and then the handover, which is what the terminal's next
// poll collects. The read approves nothing, the page shows the code as this
// service read it rather than the text that was typed, and the same code is not
// handed over twice.
func TestAPIDeviceIsTheFlowTheSPAsPageDrives(t *testing.T) {
	f, spy := subscribed(t)
	start := f.startDevice(t, "acme-laptop")
	token := f.acceptedToken(t)

	lookup := f.apiAs(token, RouteAPIDevice, map[string]string{"user_code": typedCode(start.UserCode)})
	if lookup.Code != http.StatusOK {
		t.Fatalf("reading the code back answered %d, want %d: %s", lookup.Code, http.StatusOK, lookup.Body.String())
	}
	var ask DeviceAsk
	if err := json.Unmarshal(lookup.Body.Bytes(), &ask); err != nil {
		t.Fatalf("reading the answer %q: %v", lookup.Body.String(), err)
	}
	if ask.Installation != "acme-laptop" {
		t.Errorf("the answer names %q, want the installation the code was started for", ask.Installation)
	}
	if ask.Organisation != signInOrg {
		t.Errorf("the answer names the organisation %q, want the account's own %q", ask.Organisation, signInOrg)
	}
	if ask.UserCode != start.UserCode {
		t.Errorf("the answer carries the code %q, want the code as this service read it %q: the page confirms what it is about and not what was typed", ask.UserCode, start.UserCode)
	}

	// A read is a read: the terminal is still told to wait, and no key has been
	// minted for a code a person has only looked at.
	f.advance(devicePollInterval)
	if rec := f.pollDevice(t, start.DeviceCode); !strings.Contains(rec.Body.String(), DevicePending) {
		t.Errorf("the poll answered %d %s after the code was only read back, want %s", rec.Code, rec.Body.String(), DevicePending)
	}
	if spy.minted() != 0 {
		t.Errorf("reading a code back minted %d key(s), want none", spy.minted())
	}

	done := f.apiAs(token, RouteAPIDevice, map[string]any{"user_code": ask.UserCode, "confirm": true})
	if done.Code != http.StatusNoContent {
		t.Fatalf("the handover answered %d, want %d: %s", done.Code, http.StatusNoContent, done.Body.String())
	}
	if done.Body.Len() != 0 {
		t.Errorf("the handover answered a body %q, want none: what the key is and who it is for is the terminal's answer, not this page's", done.Body.String())
	}
	f.advance(devicePollInterval)
	f.pollBundle(t, start.DeviceCode)
	if spy.minted() != 1 {
		t.Errorf("the approved code minted %d key(s), want 1", spy.minted())
	}
	// The code is spent by the terminal's poll: the same page cannot hand the
	// same code over again.
	second := f.apiAs(token, RouteAPIDevice, map[string]any{"user_code": ask.UserCode, "confirm": true})
	readAPIRefusal(t, second, http.StatusForbidden, deviceRefusedCode)
}

// TestAPIDeviceAnswersARepeatedConfirmFromTheSameApprover: the SPA's page
// confirms the code and then binds the licence, and a binding that failed leaves
// the person on the page with the button still there (`device.tsx`'s `approve`,
// which says the click retries the binding). A page cannot tell a network
// failure after the service acted from a refusal, so what that click sends is
// the confirm again — and the same approver's second confirm is answered as the
// first was rather than as a code this service is not holding, because a
// refusal there would leave the binding never retried.
//
// Who may repeat it is only the approver: an account whose licence is another's
// asks about a code that already carries one and is refused as an unknown code,
// one person's approval never being overwritten by another's. And the repeat
// outlives nothing — the terminal's poll takes the approved code out in the read
// that finds it, so one approval still answers one key.
func TestAPIDeviceAnswersARepeatedConfirmFromTheSameApprover(t *testing.T) {
	f, spy := subscribed(t)
	f.purchase("evt-other", "other.example", 5, 365)
	start := f.startDevice(t, "acme-laptop")
	token := f.acceptedToken(t)

	read := f.apiAs(token, RouteAPIDevice, map[string]string{"user_code": typedCode(start.UserCode)})
	if read.Code != http.StatusOK {
		t.Fatalf("reading the code back answered %d, want %d: %s", read.Code, http.StatusOK, read.Body.String())
	}
	var ask DeviceAsk
	if err := json.Unmarshal(read.Body.Bytes(), &ask); err != nil {
		t.Fatalf("reading the answer %q: %v", read.Body.String(), err)
	}

	for attempt := 1; attempt <= 2; attempt++ {
		confirm := f.apiAs(token, RouteAPIDevice, map[string]any{"user_code": ask.UserCode, "confirm": true})
		if confirm.Code != http.StatusNoContent {
			t.Fatalf("confirm %d answered %d, want %d: clicking again is the page's retry and not a refusal: %s", attempt, confirm.Code, http.StatusNoContent, confirm.Body.String())
		}
	}

	// The other account holds a licence of its own — the second purchase above
	// — so what refuses it is the code's own approver and not a missing
	// subscription: the refusal is the one a code this service is not holding
	// gets, and the code stays the first account's.
	other := f.tokenWith(t, "email", buyerAddress("other.example"))
	readAPIRefusal(t,
		f.apiAs(other, RouteAPIDevice, map[string]any{"user_code": ask.UserCode, "confirm": true}),
		http.StatusForbidden, deviceRefusedCode)

	// And the repeat outlived nothing: the terminal's poll collects the one key
	// its person approved, and the code is gone with it.
	f.pollBundle(t, start.DeviceCode)
	f.advance(devicePollInterval)
	if again := f.pollDevice(t, start.DeviceCode); again.Code != http.StatusForbidden {
		t.Errorf("a second poll of the answered code answered %d, want %d: %s", again.Code, http.StatusForbidden, again.Body.String())
	}
	if spy.minted() != 1 {
		t.Errorf("one approval minted %d key(s), want one", spy.minted())
	}
}

// TestAPIDeviceRefusesTheSameAccountsNewerSubscription: a code carries the
// account that answered it AND the subscription that account's licence was
// under, and a repeat is answered as the first answer was only when both are
// still the approver's. An account that buys again holds a newer subscription —
// the one accountLicence answers, and the one a handover would mint for — so a
// code this account already approved stands for a licence it no longer holds,
// and the confirm is refused exactly as another account's is. One person's
// approval is never re-read under a subscription they did not answer for.
func TestAPIDeviceRefusesTheSameAccountsNewerSubscription(t *testing.T) {
	f, spy := subscribed(t)
	start := f.startDevice(t, "acme-laptop")
	token := f.acceptedToken(t)

	read := f.apiAs(token, RouteAPIDevice, map[string]string{"user_code": typedCode(start.UserCode)})
	if read.Code != http.StatusOK {
		t.Fatalf("reading the code back answered %d, want %d: %s", read.Code, http.StatusOK, read.Body.String())
	}
	var ask DeviceAsk
	if err := json.Unmarshal(read.Body.Bytes(), &ask); err != nil {
		t.Fatalf("reading the answer %q: %v", read.Body.String(), err)
	}
	if done := f.apiAs(token, RouteAPIDevice, map[string]any{"user_code": ask.UserCode, "confirm": true}); done.Code != http.StatusNoContent {
		t.Fatalf("the handover answered %d, want %d: %s", done.Code, http.StatusNoContent, done.Body.String())
	}

	// The same buyer's address buys again, under a subscription of its own and
	// later than the first: the licence accountLicence answers for that address
	// is now the newer one, and not the one the code carries.
	if rec := f.event(Event{
		ID: "evt-signin-again", Type: EventPurchase, OccurredAt: f.now.Add(time.Minute),
		Subscription: "sub-acme.example-again", Organisation: signInOrg, Seats: 5, TermDays: 365,
	}); rec.Code != http.StatusOK {
		t.Fatalf("the second purchase was answered %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if held, found, err := f.svc.accountLicence(context.Background(), signInAddress); err != nil || !found || held.ID != "sub-acme.example-again" {
		t.Fatalf("the account's licence is %q (found=%v, err=%v), want the newer subscription: what the confirm below is refused for", held.ID, found, err)
	}

	readAPIRefusal(t,
		f.apiAs(token, RouteAPIDevice, map[string]any{"user_code": ask.UserCode, "confirm": true}),
		http.StatusForbidden, deviceRefusedCode)

	// The code is still the licence the first confirm answered for and the
	// terminal collects the one key that approval stands for: the refusal
	// re-read nothing.
	f.pollBundle(t, start.DeviceCode)
	if spy.minted() != 1 {
		t.Errorf("the code minted %d key(s), want the one its first approval stands for", spy.minted())
	}
}

// TestAPIDeviceRefusesAnotherAccountOnTheSameSubscription: the other half of the
// same sentence. The subscription a code carries is the account's own licence,
// and the account half is not the subscription's to answer. A subscription the
// store now holds under another buyer's address — the same subscription id, a
// purchase that named another address — is what accountLicence answers for that
// other account, so a code that account never approved is refused exactly as a
// code this service is not holding, though the subscription it carries is the
// one that account's own licence names.
func TestAPIDeviceRefusesAnotherAccountOnTheSameSubscription(t *testing.T) {
	f, spy := subscribed(t)
	start := f.startDevice(t, "acme-laptop")
	token := f.acceptedToken(t)

	read := f.apiAs(token, RouteAPIDevice, map[string]string{"user_code": typedCode(start.UserCode)})
	if read.Code != http.StatusOK {
		t.Fatalf("reading the code back answered %d, want %d: %s", read.Code, http.StatusOK, read.Body.String())
	}
	var ask DeviceAsk
	if err := json.Unmarshal(read.Body.Bytes(), &ask); err != nil {
		t.Fatalf("reading the answer %q: %v", read.Body.String(), err)
	}
	if done := f.apiAs(token, RouteAPIDevice, map[string]any{"user_code": ask.UserCode, "confirm": true}); done.Code != http.StatusNoContent {
		t.Fatalf("the handover answered %d, want %d: %s", done.Code, http.StatusNoContent, done.Body.String())
	}

	// The subscription the store holds now names another buyer's address: the
	// same subscription, and the licence it stands for is another account's.
	if rec := f.event(Event{
		ID: "evt-signin-moved", Type: EventPurchase, OccurredAt: f.now.Add(time.Minute),
		Subscription: "sub-acme.example", Organisation: "other.example", Email: buyerAddress("other.example"), Seats: 5, TermDays: 365,
	}); rec.Code != http.StatusOK {
		t.Fatalf("the purchase that moved the subscription was answered %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if held, found, err := f.svc.accountLicence(context.Background(), buyerAddress("other.example")); err != nil || !found || held.ID != "sub-acme.example" {
		t.Fatalf("the other account's licence is %q (found=%v, err=%v), want the code's own subscription: what the confirm below is refused for", held.ID, found, err)
	}

	other := f.tokenWith(t, "email", buyerAddress("other.example"))
	readAPIRefusal(t,
		f.apiAs(other, RouteAPIDevice, map[string]any{"user_code": ask.UserCode, "confirm": true}),
		http.StatusForbidden, deviceRefusedCode)

	// And the refusal handed nothing over: the code is still the first account's
	// and no key was minted for the second.
	if spy.minted() != 0 {
		t.Errorf("a confirm another account was refused for minted %d key(s), want none", spy.minted())
	}
}

// TestAPIDeviceRefusesWhatItWillNotApprove: the device step's refusals on the
// API's face. A sign-in that does not verify is the uniform sentence whatever
// was wrong with it; a request that is not the one this step reads and a code
// this service is not holding are one uniform refusal over a code space small
// enough that a probe must not narrow it.
func TestAPIDeviceRefusesWhatItWillNotApprove(t *testing.T) {
	f, _ := subscribed(t)
	token := f.acceptedToken(t)
	start := f.startDevice(t, "acme-laptop")
	unknown, err := newUserCode()
	if err != nil {
		t.Fatalf("generating a code nothing is waiting on: %v", err)
	}
	cases := []struct {
		name    string
		token   string
		body    any
		code    string
		message string
	}{
		{"no token at all", "", map[string]string{"user_code": start.UserCode}, signInRefusedCode, refuseSignIn},
		{"a token another project signed", f.tokenWith(t, "aud", anotherProject), map[string]string{"user_code": start.UserCode}, signInRefusedCode, refuseSignIn},
		{"a body that is not this shape", token, map[string]any{"user_code": start.UserCode, "organisation": "somewhere-else.example"}, deviceRefusedCode, refuseDevice},
		{"a code that is not one", token, map[string]string{"user_code": "not-a-code"}, deviceRefusedCode, refuseDevice},
		{"a code nothing is waiting on", token, map[string]string{"user_code": groupCode(unknown)}, deviceRefusedCode, refuseDevice},
	}
	for _, tc := range cases {
		message := readAPIRefusal(t, f.apiAs(tc.token, RouteAPIDevice, tc.body), http.StatusForbidden, tc.code)
		if message != tc.message {
			t.Errorf("%s: the refusal says %q, want %q", tc.name, message, tc.message)
		}
	}
	// Nothing above approved the terminal's code, and each refusal is a request
	// the service read and acted on nothing of.
	f.advance(devicePollInterval)
	if rec := f.pollDevice(t, start.DeviceCode); !strings.Contains(rec.Body.String(), DevicePending) {
		t.Errorf("the poll answered %d %s, want %s: a refusal approved the code", rec.Code, rec.Body.String(), DevicePending)
	}
}

// TestAPIDeviceTellsAVerifiedAccountWithNoLicence: the device step's one plainly
// told refusal, and it approves nothing — a code whose person holds no licence
// stays waiting for somebody who does.
func TestAPIDeviceTellsAVerifiedAccountWithNoLicence(t *testing.T) {
	f, _ := signingIn(t)
	start := f.startDevice(t, "acme-laptop")
	message := readAPIRefusal(t,
		f.apiAs(f.acceptedToken(t), RouteAPIDevice, map[string]string{"user_code": start.UserCode}),
		http.StatusForbidden, noLicenceRefusedCode)
	if message != refuseNoLicence {
		t.Errorf("the refusal says %q, want %q", message, refuseNoLicence)
	}
	// And the approval is refused the same way rather than approved: what the
	// account lacks is a licence, which is true of both of the step's requests.
	readAPIRefusal(t,
		f.apiAs(f.acceptedToken(t), RouteAPIDevice, map[string]any{"user_code": start.UserCode, "confirm": true}),
		http.StatusForbidden, noLicenceRefusedCode)
	f.advance(devicePollInterval)
	if rec := f.pollDevice(t, start.DeviceCode); !strings.Contains(rec.Body.String(), DevicePending) {
		t.Errorf("the poll answered %d %s, want %s: a refused account approved the code", rec.Code, rec.Body.String(), DevicePending)
	}
}

// TestTheTwoDoorsOfAStepDecideAlike: the CLI's route and the SPA's are one flow
// with two faces, and what a test can hold them to is that the same request gets
// the same decision through either — a code the terminal exchanges, a code the
// terminal's poll collects, and the same refusal for a fault neither takes. The
// faces are what differ (a sentence in a page's body, the API's error object);
// no decision is.
func TestTheTwoDoorsOfAStepDecideAlike(t *testing.T) {
	f, _ := subscribed(t)
	token := f.acceptedToken(t)

	pageVerifier, apiVerifier := freshVerifier(t), freshVerifier(t)
	pageCode, _, _ := redirected(t, f.signedIn(t, token, pageVerifier))
	apiCode, _, _ := handedOver(t, f.apiAuthorize(map[string]string{
		"redirect_uri":          loopbackTarget,
		"state":                 signInState,
		"code_challenge":        pkceChallengeOf(apiVerifier),
		"code_challenge_method": pkceMethod,
		"id_token":              token,
	}))
	f.exchanged(pageCode, pageVerifier)
	f.exchanged(apiCode, apiVerifier)

	page := f.startDevice(t, "acme-laptop")
	spa := f.startDevice(t, "acme-laptop")
	f.approveDevice(t, page.UserCode, token)
	f.approveDeviceAPI(t, spa.UserCode, token)
	f.pollBundle(t, page.DeviceCode)
	f.pollBundle(t, spa.DeviceCode)

	// One fault, two faces: a code that is not one is refused by both, and the
	// page's sentence and the API's are the same words.
	pageRefusal := f.post(RouteDeviceApprove, url.Values{"user_code": {"not-a-code"}, "id_token": {token}})
	if pageRefusal.Code != http.StatusForbidden || strings.TrimSpace(pageRefusal.Body.String()) != refuseDevice {
		t.Errorf("the page answered %d %q for a code that is not one, want %d %q", pageRefusal.Code, strings.TrimSpace(pageRefusal.Body.String()), http.StatusForbidden, refuseDevice)
	}
	if message := readAPIRefusal(t, f.apiAs(token, RouteAPIDevice, map[string]string{"user_code": "not-a-code"}), http.StatusForbidden, deviceRefusedCode); message != refuseDevice {
		t.Errorf("the API says %q for the same fault, and the page says %q: one refusal is one wording", message, refuseDevice)
	}
}

// TestSignInKeyIsBoundToTheCustomersProject: the portal sells for its own
// workspace id, and only a key bound to the project verifies there.
func TestSignInKeyIsBoundToTheCustomersProject(t *testing.T) {
	f, spy := signingIn(t)
	const portalWorkspace = "ws-portal-1"
	bought := purchaseEvent("evt-signin", signInOrg, 5, 365)
	bought.WorkspaceID, bought.Email = portalWorkspace, signInAddress
	f.boughtEvent(t, bought)

	verifier := freshVerifier(t)
	code, _, _ := redirected(t, f.signedIn(t, f.acceptedToken(t), verifier))
	early := f.exchanged(code, verifier)
	if body := strings.TrimSpace(early.Body.String()); early.Code != http.StatusForbidden || body != refuseUnbound {
		t.Errorf("a sign-in before the binding was answered %d %q, want %d %q", early.Code, body, http.StatusForbidden, refuseUnbound)
	}
	if spy.minted() != 0 {
		t.Errorf("a sign-in before the binding minted %d key(s), want none", spy.minted())
	}
	// The device page approves and then links, so a poll in between waits.
	start := f.startDevice(t, "acme-laptop")
	f.approveDevice(t, start.UserCode, f.acceptedToken(t))
	if waiting := f.pollDevice(t, start.DeviceCode); waiting.Code != http.StatusOK || !strings.Contains(waiting.Body.String(), DevicePending) {
		t.Errorf("a poll before the binding was answered %d %s, want %q", waiting.Code, waiting.Body.String(), DevicePending)
	}

	f.bind(signInOrg, "sub-"+signInOrg)
	f.advance(devicePollInterval)
	v1Verified(t, f, f.pollBundle(t, start.DeviceCode).Key)
	if claims := v1Verified(t, f, f.signInBundle(t).Key); claims.WorkspaceID != workspaceID {
		t.Errorf("the key is bound to %q, want the project %q", claims.WorkspaceID, workspaceID)
	}
	records := f.records()
	state, held, err := f.store.KeyState(context.Background(), records[len(records)-1].KeyID)
	if err != nil || !held || state.WorkspaceID != workspaceID {
		t.Errorf("the key's state names %q (held=%v, err=%v), want %q: a renewal binds to it", state.WorkspaceID, held, err, workspaceID)
	}

	// A licence bought again is for the same workspace, still linked.
	f.advance(time.Minute)
	bought.ID, bought.Subscription, bought.OccurredAt = "evt-again", "sub-again", f.now
	f.boughtEvent(t, bought)
	again := v1Verified(t, f, f.signInBundle(t).Key)
	if again.WorkspaceID != workspaceID {
		t.Errorf("the new licence's key is bound to %q, want the project %q", again.WorkspaceID, workspaceID)
	}
	// Its first binding moves nothing, so a terminal's new key stays good.
	f.bind(signInOrg, "sub-again")
	if listed := f.revocations(); len(listed) != 0 {
		t.Errorf("a first binding to the same project revoked %+v, want nothing", listed)
	}

	// One that names another project ends the key of the project it leaves.
	f.advance(time.Minute)
	bought.ID, bought.Subscription, bought.OccurredAt = "evt-moved", "sub-moved", f.now
	f.boughtEvent(t, bought)
	left := v1Verified(t, f, f.signInBundle(t).Key)
	origin, _, err := f.svc.origin(context.Background(), "sub-moved")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.bindEntitlement(context.Background(), f.signIn.caller, origin.EntitlementID, "acme-other"); err != nil {
		t.Fatalf("binding to another project: %v", err)
	}
	if listed := f.revocations(); len(listed) != 1 || listed[0].KeyID != left.KeyID {
		t.Errorf("the binding to another project revoked %+v, want only the sign-in key %s", listed, left.KeyID)
	}
}

// A licence record that is gone is the store's fault: logged, and never "link it".
func TestSignInWithAMissingLicenceRecordIsNotUnbound(t *testing.T) {
	f, spy := signingIn(t)
	bought := purchaseEvent("evt-signin", signInOrg, 5, 365)
	bought.Email = signInAddress
	f.boughtEvent(t, bought)
	licence := f.onlyEntitlement(t).ID
	if err := f.svc.docs.Update(context.Background(), func(ctx context.Context, tx Tx) error {
		return tx.Delete(ctx, entitlementsCollection, licence)
	}); err != nil {
		t.Fatal(err)
	}
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	rec := f.signedIn(t, f.acceptedToken(t), freshVerifier(t))
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), refuseUnbound) {
		t.Errorf("the sign-in was answered %d %q, want a 500 that does not say to link", rec.Code, rec.Body)
	}
	if !strings.Contains(logged.String(), licence) {
		t.Errorf("the log does not name the missing licence %s: %q", licence, logged.String())
	}
	if spy.minted() != 0 {
		t.Errorf("minted %d key(s), want none", spy.minted())
	}
}
