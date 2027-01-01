package credsvc

// I1's end-to-end test: the pairing, the session, the restore and the
// cross-class mount, run against the REAL verifier and the real credsvc over a
// fake Realtime Database, with fakes only at two true edges — the identity
// project (an assertion this test signs with a key the verifier's pins hold,
// and an unreachable key-set URL for the one outage case) and the
// signer (a fake that renders a token and signs nothing).
//
// It is deliberately not a third copy of the per-route tests
// (mobile_restore_test, mobile_session_test): those read one route's rules off
// one handler with the seams recorded. What this file reads is the JOIN — a
// phone that pairs through the mounted public service, holds the session it was
// answered, refreshes it, has the refresh replayed, restores another device,
// meets a strict project, and meets an identity project that is unreachable.
// The stores, the verifier, the policy and the handlers are the deployed ones;
// only the far side of a socket is a fake.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/assertion"
	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/mobilesession"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// The fixture's own values. None of them is a credential: the signing key is
// drawn here and never leaves the test, and the accounts are ordinary addresses.
const (
	mobileE2EEndpoint  = "https://mobile.e2e.test"
	mobileE2EProjectID = "e2e-project"
	mobileE2EAPIKey    = "an-api-key-a-project-publishes"
	mobileE2EEmail     = "owner@e2e.test"
	mobileE2ESignKID   = "e2e-signing-key-1"
	mobileE2EIssuer    = "https://identity.e2e.test"
	mobileE2EFirebase  = "e2e-firebase"
)

// mobileE2EFixture is one installation's public service, wired from the deployed
// handlers over a fake database.
type mobileE2EFixture struct {
	t        *testing.T
	db       *gcpfake.RTDB
	client   *rtdb.Client
	server   *Server
	now      func() time.Time
	pins     assertion.Pins
	signKey  ed25519.PrivateKey
	implicit []string
	// googleKeys verifies the Google ID token of the self-code route.
	googleKeys KeySource
	// hook, audit and logs are what the pairing's own tests drive and read.
	hook  *hookedDB
	audit *bytes.Buffer
	logs  *bytes.Buffer
	// computers and lent are the computer routes' deployment and token lender.
	computers ComputerDeployment
	lent      fakePersonTokens
}

// newMobileE2E builds the public service: the real verifier over the real claim
// store, the real stores over the fake database, the real policy and the real
// routes, mounted the way `credentials serve --mobile` mounts them.
func newMobileE2E(t *testing.T) *mobileE2EFixture {
	t.Helper()
	db := gcpfake.NewRTDB(t)
	client := newMobileDB(t, db)

	signPub, signKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("drawing the identity signer's key: %v", err)
	}
	rootPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("drawing the identity root's key: %v", err)
	}
	pins := assertion.Pins{
		Issuer:    mobileE2EIssuer,
		JWKSURL:   mobileE2EIssuer + "/.well-known/key-set.jws",
		RootKeyID: "e2e-root-key",
		RootKey:   rootPub,
		Keys: []assertion.PinnedKey{{
			KID:      mobileE2ESignKID,
			Key:      signPub,
			NotAfter: time.Now().Add(24 * time.Hour),
		}},
		SeqFloor: 1,
	}

	f := &mobileE2EFixture{
		t:          t,
		db:         db,
		client:     client,
		now:        time.Now,
		pins:       pins,
		signKey:    signKey,
		implicit:   []string{"user:" + mobileE2EEmail},
		googleKeys: staticKeys{testJobKid: &testKey().PublicKey},
		hook:       &hookedDB{DB: client},
		logs:       &bytes.Buffer{},
	}
	f.db.Set(mobilesession.EnabledPath, true)
	f.publishPolicy(false)
	f.publishConsumerKey()
	f.server = f.buildServer()
	return f
}

// buildServer wires the deployed handlers over the fixture's database and
// returns the server a mobile-mode deployment would run.
func (f *mobileE2EFixture) buildServer() *Server {
	t := f.t
	audit, lines := newAudit(t)
	f.audit = lines

	claims := RTDBClaimStore{DB: f.client}
	// The identity project's key-set URL is unreachable: the pinned key is what
	// makes a pairing work without it (O7), and the outage case below is the
	// one that reads the URL.
	verifier, err := assertion.New(claims,
		assertion.WithPins(f.pins),
		assertion.WithHTTPClient(&http.Client{Transport: e2eUnreachableTransport{}}),
		assertion.WithSeqFloorStore(assertion.MemorySeqFloor()))
	if err != nil {
		t.Fatalf("the assertion verifier: %v", err)
	}

	refresh := RTDBRefreshStore{DB: f.hook}
	devices := RTDBDevices{DB: f.client}
	nodes := NewMobileDevices(f.client)
	members := NewMobileMemberStore(f.client, nil)
	records := RTDBAccess{DB: f.client}
	policy := RTDBPolicy{DB: f.client}
	minter := e2eMinter{now: f.now}
	project := MobileProjectConfig{
		ProjectID:   mobileE2EProjectID,
		Endpoint:    mobileE2EEndpoint,
		DatabaseURL: "https://e2e-db.firebaseio.com",
		APIKey:      mobileE2EAPIKey,
	}
	admit := NewMobilePolicy(MobilePolicyConfig{
		Switch:         NewMobileSwitch(f.hook),
		Policy:         policy,
		Records:        records,
		Members:        members,
		ImplicitAdmins: f.implicit,
		Now:            f.now,
	})
	pair := NewMobilePairDeps(f.hook, MobilePairConfig{
		Verifier:       verifier,
		Refresh:        refresh,
		Minter:         minter,
		Policy:         policy,
		Records:        records,
		ImplicitAdmins: f.implicit,
		Project:        project,
		GoogleKeys:     f.googleKeys,
		DeviceTokens:   NewMobileDeviceTokens(f.googleKeys, mobileE2EFirebase, devices, f.now),
	})
	session, err := NewMobileSession(MobileSessionConfig{
		Project: mobileE2EProjectID,
		Refresh: refresh,
		Mint:    minter,
		Devices: devices,
		Roster:  RTDBRoster{Records: records, Implicit: f.implicit},
		Policy:  policy,
		Switch:  NewMobileSwitch(f.hook),
		Audit:   audit,
		Log:     f.discardLog(),
	})
	if err != nil {
		t.Fatalf("the mobile session: %v", err)
	}
	challengeKey := make([]byte, mobileChallengeKeyBytes)
	if _, err := rand.Read(challengeKey); err != nil {
		t.Fatalf("drawing the challenge key: %v", err)
	}
	restore, err := NewMobileRestore(MobileRestore{
		Project:      project,
		ChallengeKey: challengeKey,
		Policy:       policy,
		Verifier:     verifier,
		Membership:   admit,
		Members:      members,
		Claims:       claims,
		Refresh:      refresh,
		Minter:       minter,
		Devices:      nodes,
		Closures:     NewMobileRestoreClosures(f.client),
		Audit:        audit,
		Log:          f.discardLog(),
	})
	if err != nil {
		t.Fatalf("the mobile restore: %v", err)
	}

	computers, err := NewComputers(ComputersConfig{
		Project:        project,
		ChallengeKey:   challengeKey,
		Deployment:     func(context.Context) (ComputerDeployment, error) { return f.computers, nil },
		DB:             f.hook,
		Verifier:       verifier,
		GoogleKeys:     f.googleKeys,
		Policy:         policy,
		Records:        records,
		ImplicitAdmins: f.implicit,
		Minter:         minter,
		Tokens:         &f.lent,
		Audit:          audit,
		Log:            slog.New(slog.NewTextHandler(f.logs, nil)),
		Now:            f.now,
	})
	if err != nil {
		t.Fatalf("the computer routes: %v", err)
	}

	srv, err := NewServer(Config{
		Log:      slog.New(slog.NewTextHandler(f.logs, nil)),
		AuditLog: f.discardLog().Handler(),
		Now:      f.now,
		Mobile: &MobileConfig{
			Pair:      pair,
			Session:   session,
			Restore:   restore,
			Computers: computers,
			Audit:     audit,
		},
	})
	if err != nil {
		t.Fatalf("the mobile service: %v", err)
	}
	return srv
}

func (f *mobileE2EFixture) discardLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// publishPolicy writes the project's published policy, accepting the
// password provider, and the strict switch the caller names.
func (f *mobileE2EFixture) publishPolicy(strict bool) {
	doc := fmt.Sprintf(`{
		"version": %d,
		"budget": %s,
		"allow_repos": ["%s", "%s"],
		"accounts": {
			"default": {"allow_repos": ["%s", "%s"]},
			"%s": {"allow_repos": ["%s", "%s"]}
		},
		"credentials": {"fallback": "auto"},
		"mobile": {"strict_new_device": %v, "accepted_providers": ["password"]}
	}`,
		projectpolicy.Version, testBudgetDoc,
		testRepo, testOtherRepo,
		testRepo, testOtherRepo,
		testAccount, testRepo, testOtherRepo,
		strict,
	)
	decodeTestPolicy(f.t, doc)
	f.db.Set(projectpolicy.PathShared(), json.RawMessage(doc))
}

// publishConsumerKey writes the mailbox consumer's public key the pairing
// answers to the phone (O12, O16).
func (f *mobileE2EFixture) publishConsumerKey() {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		f.t.Fatalf("drawing the consumer key: %v", err)
	}
	f.db.Set(mobileConsumerKeyPath, map[string]any{
		"v":          mobileConsumerKeyVersion,
		"public_key": base64.RawURLEncoding.EncodeToString(pub),
	})
}

// publishInvite writes one invitation for the fixture's own address and answers
// its nonce.
func (f *mobileE2EFixture) publishInvite() string {
	return f.publishInviteIn(mobilesession.InviteSlotAdmin, f.now().Add(mobilesession.InviteLifetime))
}

// publishInviteIn writes one invitation into a slot of the fixture's own address.
func (f *mobileE2EFixture) publishInviteIn(slot mobilesession.InviteSlot, expires time.Time) string {
	nonce := e2eRandom(f.t, 16)
	f.db.Set(invitePath(f.t, slot), mobilesession.Invite{
		V:         mobilesession.InviteVersion,
		Email:     mobileE2EEmail,
		NonceHash: mobilesession.InviteNonceHash(nonce),
		ExpiresAt: expires.UTC(),
	})
	return nonce
}

// assertionFor signs a compact EdDSA assertion bound to one audience and one
// challenge, with the claims the identity project would have verified.
func (f *mobileE2EFixture) assertionFor(kid, audience, challenge string, mutate ...func(*mobilesession.Claims)) string {
	now := f.now().Unix()
	claims := mobilesession.Claims{
		Issuer:        f.pins.Issuer,
		Audience:      audience,
		Subject:       "e2e-subject-1",
		Email:         mobileE2EEmail,
		EmailVerified: true,
		Provider:      "password",
		AuthTime:      now,
		JTI:           e2eRandom(f.t, 16),
		IssuedAt:      now,
		ExpiresAt:     now + int64((90 * time.Second).Seconds()),
		Challenge:     challenge,
	}
	for _, m := range mutate {
		m(&claims)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		f.t.Fatalf("marshalling the assertion's claims: %v", err)
	}
	header, err := json.Marshal(map[string]string{"alg": "EdDSA", "kid": kid, "typ": "JWT"})
	if err != nil {
		f.t.Fatalf("marshalling the assertion's header: %v", err)
	}
	signing := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	sig := ed25519.Sign(f.signKey, []byte(signing))
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// post sends one mobile call to the fixture's service and returns the recorder.
func (f *mobileE2EFixture) post(path string, body any, mutate ...func(*http.Request)) *httptest.ResponseRecorder {
	raw, err := json.Marshal(body)
	if err != nil {
		f.t.Fatalf("marshalling a request body: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	for _, m := range mutate {
		m(req)
	}
	w := httptest.NewRecorder()
	f.server.ServeHTTP(w, req)
	return w
}

// pair is one whole pairing: an invitation, a device key, the assertion bound to
// the invite's nonce and the answer the service gave.
func (f *mobileE2EFixture) pair() (mobilesession.SessionResponse, ed25519.PublicKey, ed25519.PrivateKey) {
	nonce := f.publishInvite()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		f.t.Fatalf("drawing a device key: %v", err)
	}
	w := f.post(mobilesession.RoutePair, mobilesession.PairRequest{
		Assertion:       f.assertionFor(mobileE2ESignKID, mobileE2EEndpoint, nonce),
		Endpoint:        mobileE2EEndpoint,
		Nonce:           nonce,
		DevicePublicKey: base64.RawURLEncoding.EncodeToString(pub),
	})
	if w.Code != http.StatusOK {
		f.t.Fatalf("the pairing answered %d, want 200: %s", w.Code, w.Body.String())
	}
	var got mobilesession.SessionResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		f.t.Fatalf("the pairing's answer is not a session: %v", err)
	}
	return got, pub, priv
}

// signature is a device key's proof of possession over one value, in the
// contract's one spelling.
func signature(priv ed25519.PrivateKey, purpose mobilesession.SignaturePurpose, value string) string {
	msg := mobilesession.SignatureMessage(purpose, value)
	if msg == nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, msg))
}

// TestMobileE2ETheWholeFlow is the join: pairing, refresh, rotation replay,
// revoke, restore, strict mode and an identity-project outage, all through the
// mounted public service.
func TestMobileE2ETheWholeFlow(t *testing.T) {
	f := newMobileE2E(t)

	// --- pair ---
	session, _, priv := f.pair()
	if session.ProjectID != mobileE2EProjectID || session.Endpoint != mobileE2EEndpoint {
		t.Fatalf("the pairing answered project %q endpoint %q, want this deployment's", session.ProjectID, session.Endpoint)
	}
	if session.Role != "admin" {
		t.Fatalf("the pairing answered role %q, want the roster's admin for an implicit member", session.Role)
	}
	if session.RefreshToken == "" || session.CustomToken == "" {
		t.Fatalf("the pairing answered no credential: refresh %v custom %v", session.RefreshToken != "", session.CustomToken != "")
	}
	if session.ConsumerPublicKey == "" {
		t.Fatal("the pairing answered no consumer key, so the phone would pin nothing")
	}
	if session.APIKey != mobileE2EAPIKey {
		t.Fatalf("the pairing answered API key %q, want the deployment's", session.APIKey)
	}

	// --- refresh: the successor replaces the token ---
	w := f.post(mobilesession.RouteRefresh, mobilesession.RefreshRequest{
		RefreshToken: session.RefreshToken,
		Signature:    signature(priv, mobilesession.PurposeRefresh, session.RefreshToken),
	})
	if w.Code != http.StatusOK {
		t.Fatalf("the refresh answered %d, want 200: %s", w.Code, w.Body.String())
	}
	var refreshed mobilesession.RefreshResponse
	if err := json.Unmarshal(w.Body.Bytes(), &refreshed); err != nil {
		t.Fatalf("the refresh's answer is not a refresh: %v", err)
	}
	if refreshed.RefreshToken == "" || refreshed.RefreshToken == session.RefreshToken {
		t.Fatalf("the refresh answered token %q, which is not a successor of the presented one", refreshed.RefreshToken)
	}

	// --- a lost answer: the previous token is taken again, and voids the successor
	// nobody used (D2783 as amended). Then the new one is used, and the first token
	// is an old one whose replay ends the whole family (F32).
	refresh := func(token string) *httptest.ResponseRecorder {
		return f.post(mobilesession.RouteRefresh, mobilesession.RefreshRequest{
			RefreshToken: token, Signature: signature(priv, mobilesession.PurposeRefresh, token),
		})
	}
	_, stranger, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	w = f.post(mobilesession.RouteRefresh, mobilesession.RefreshRequest{
		RefreshToken: session.RefreshToken,
		Signature:    signature(stranger, mobilesession.PurposeRefresh, session.RefreshToken),
	})
	if w.Code != mobileRefusalStatus {
		t.Fatalf("the previous token with another key's signature answered %d, want %d", w.Code, mobileRefusalStatus)
	}
	refreshed = decodeAnswer[mobilesession.RefreshResponse](t, refresh(session.RefreshToken))
	refreshed = decodeAnswer[mobilesession.RefreshResponse](t, refresh(refreshed.RefreshToken))
	w = refresh(session.RefreshToken)
	if w.Code != mobileRefusalStatus {
		t.Fatalf("replaying the spent refresh token answered %d, want %d: a replayed token must not be admitted", w.Code, mobileRefusalStatus)
	}
	if code := e2eErrorCode(t, w); code != mobilesession.CodeDeviceRevoked {
		t.Fatalf("the replay's refusal carried code %q, want %q", code, mobilesession.CodeDeviceRevoked)
	}
	// The replay ended the family, so the successor the honest phone holds is
	// dead too — the cost a stolen token's replay must put on the thief and the
	// device alike.
	w = f.post(mobilesession.RouteRefresh, mobilesession.RefreshRequest{
		RefreshToken: refreshed.RefreshToken,
		Signature:    signature(priv, mobilesession.PurposeRefresh, refreshed.RefreshToken),
	})
	if w.Code != mobileRefusalStatus {
		t.Fatalf("the successor after a replay answered %d, want %d: the replay must end the whole family", w.Code, mobileRefusalStatus)
	}

	// --- revoke-self: the caller's own family ends ---
	revokeSession, _, revokePriv := f.pair()
	w = f.post(mobilesession.RouteRevokeSelf, mobilesession.RevokeSelfRequest{
		RefreshToken: revokeSession.RefreshToken,
		Signature:    signature(revokePriv, mobilesession.PurposeRevokeSelf, revokeSession.RefreshToken),
	})
	if w.Code != http.StatusOK {
		t.Fatalf("revoke-self answered %d, want 200: %s", w.Code, w.Body.String())
	}
	// The family is gone, so a refresh of the same token is refused.
	w = f.post(mobilesession.RouteRefresh, mobilesession.RefreshRequest{
		RefreshToken: revokeSession.RefreshToken,
		Signature:    signature(revokePriv, mobilesession.PurposeRefresh, revokeSession.RefreshToken),
	})
	if w.Code != mobileRefusalStatus {
		t.Fatalf("refreshing a revoked family answered %d, want %d", w.Code, mobileRefusalStatus)
	}

	// --- restore: a second device takes a session bound to a challenge ---
	restoreSession, _, restorePriv := f.restore()
	if restoreSession.RefreshToken == "" || restoreSession.CustomToken == "" {
		t.Fatalf("the restore answered no credential: refresh %v custom %v", restoreSession.RefreshToken != "", restoreSession.CustomToken != "")
	}
	if restoreSession.Role != "admin" {
		t.Fatalf("the restore answered role %q, want the roster's admin", restoreSession.Role)
	}
	// The restored device holds a working session.
	w = f.post(mobilesession.RouteRefresh, mobilesession.RefreshRequest{
		RefreshToken: restoreSession.RefreshToken,
		Signature:    signature(restorePriv, mobilesession.PurposeRefresh, restoreSession.RefreshToken),
	})
	if w.Code != http.StatusOK {
		t.Fatalf("refreshing a restored device answered %d, want 200: %s", w.Code, w.Body.String())
	}

	// --- strict mode: a project that asks for a QR refuses the restore ---
	f.publishPolicy(true)
	challenge := f.challenge()
	w = f.post(mobilesession.RouteRestore, mobilesession.RestoreRequest{
		Assertion:       f.assertionFor(mobileE2ESignKID, mobileE2EEndpoint, challenge),
		Challenge:       challenge,
		DevicePublicKey: e2eDeviceKey(t),
	})
	if w.Code != mobileRefusalStatus {
		t.Fatalf("a strict project's restore answered %d, want %d", w.Code, mobileRefusalStatus)
	}
	if code := e2eErrorCode(t, w); code != mobilesession.CodeStrictNewDeviceNeedsQR {
		t.Fatalf("the strict refusal carried code %q, want %q", code, mobilesession.CodeStrictNewDeviceNeedsQR)
	}
	f.publishPolicy(false)

	// --- identity-project outage: an assertion the verifier cannot check is
	// refused, and nothing is written ---
	inviteNonce := f.publishInvite()
	before := f.deviceCount()
	w = f.post(mobilesession.RoutePair, mobilesession.PairRequest{
		Assertion:       f.assertionFor("a-key-id-no-pin-holds", mobileE2EEndpoint, inviteNonce),
		Endpoint:        mobileE2EEndpoint,
		Nonce:           inviteNonce,
		DevicePublicKey: e2eDeviceKey(t),
	})
	if w.Code != mobileRefusalStatus {
		t.Fatalf("a pairing during an identity outage answered %d, want %d: an unverifiable assertion must not admit a phone", w.Code, mobileRefusalStatus)
	}
	if code := e2eErrorCode(t, w); code != mobilesession.CodeNotAMember {
		t.Fatalf("the outage's refusal carried code %q, want %q", code, mobilesession.CodeNotAMember)
	}
	if after := f.deviceCount(); after != before {
		t.Fatalf("the outage wrote %d device node(s), want none: an assertion that did not verify must leave no device", after-before)
	}
}

// restore runs one whole restore: a challenge, an assertion bound to it, and the
// new device's key.
func (f *mobileE2EFixture) restore() (mobilesession.SessionResponse, ed25519.PublicKey, ed25519.PrivateKey) {
	challenge := f.challenge()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		f.t.Fatalf("drawing a device key: %v", err)
	}
	w := f.post(mobilesession.RouteRestore, mobilesession.RestoreRequest{
		Assertion:       f.assertionFor(mobileE2ESignKID, mobileE2EEndpoint, challenge),
		Challenge:       challenge,
		DevicePublicKey: base64.RawURLEncoding.EncodeToString(pub),
	})
	if w.Code != http.StatusOK {
		f.t.Fatalf("the restore answered %d, want 200: %s", w.Code, w.Body.String())
	}
	var got mobilesession.SessionResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		f.t.Fatalf("the restore's answer is not a session: %v", err)
	}
	return got, pub, priv
}

// challenge requests one restore challenge from the mounted route.
func (f *mobileE2EFixture) challenge() string {
	w := f.post(mobilesession.RouteRestoreChallenge, mobilesession.RestoreChallengeRequest{})
	if w.Code != http.StatusOK {
		f.t.Fatalf("the challenge route answered %d, want 200: %s", w.Code, w.Body.String())
	}
	var got mobilesession.RestoreChallengeResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		f.t.Fatalf("the challenge answer is not a challenge: %v", err)
	}
	if got.Challenge == "" {
		f.t.Fatal("the challenge route answered no challenge")
	}
	return got.Challenge
}

// deviceCount reads how many device nodes the fixture's database holds.
func (f *mobileE2EFixture) deviceCount() int {
	value, _ := f.db.Value(rules.PathDevices).(map[string]any)
	return len(value)
}

// TestMobileE2ETheMountIsCrossClass pins F31's property at the mount and not in
// a handler: the default service mounts no mobile route, the mobile service
// mounts no credentials route, every existing caller class is refused on a
// mobile route, and a mobile caller is refused on every existing route.
func TestMobileE2ETheMountIsCrossClass(t *testing.T) {
	f := newMobileE2E(t)
	d := newSvc(t)

	existingRoutes := []string{
		MessagesPath, CountTokensPath, ProviderRoutePath, ProviderCountTokensPath,
		MintPath, ContextTokenPath, ActionsTokenPath, SignPath, VerifyPath,
		GitHubReadPath, MergeMintPath, LabelPath, IssuePath,
		SlipPath, SlipClaimPath, WorkflowSecretsPath, StorageTokenPath, BuildTokenPath,
		PoolDesignatePath, PersonalPoolPath, PersonalPoolGetPath, PersonalPoolListPath, PersonalPoolRmPath, PersonalPoolEditPath,
		PauseCancelPath, runstore.PausePath,
		identitywire.TicketPath, identitywire.ClaimPath, identitywire.PairingPath,
		identitywire.DevicePath, identitywire.ProbePath, identitywire.SessionPath, identitywire.JobPath,
	}
	mobileRoutes := mobilesession.Routes()

	// Every existing route is a 404 on the public service, and the sentence
	// names the mobile route set rather than the private one.
	for _, path := range existingRoutes {
		w := f.post(path, map[string]any{})
		if w.Code != http.StatusNotFound {
			t.Errorf("the mobile service answered %s %d, want 404: it mounts the mobile routes and no credentials route", path, w.Code)
			continue
		}
		if typ := e2eWireErrorType(t, w); typ != "not_found" {
			t.Errorf("the mobile service refused %s with %q, want not_found", path, typ)
		}
	}

	// Every mobile route is a 404 on the default service: it mounts none of them.
	for _, path := range mobileRoutes {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader([]byte(`{}`)))
		w := httptest.NewRecorder()
		d.server.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Errorf("the default service answered the mobile route %s %d, want 404: it mounts no mobile route", path, w.Code)
		}
	}

	// Every existing caller class is refused on a mobile route: a bearer, a run
	// identity and a job header are how the service's other callers present
	// themselves, and a mobile route takes none of them.
	for _, path := range mobileRoutes {
		for _, refusal := range []struct {
			name   string
			header string
			value  string
			typ    string
		}{
			{"a bearer", "Authorization", "Bearer a-job-id-token", ErrorUnverifiedJobIdentity},
			{"a run identity", HeaderRunIdentity, "a-run-identity", ErrorUnverifiedRunIdentity},
			{"a job header", HeaderRunJob, "a-job", ErrorUnverifiedRunIdentity},
		} {
			w := f.post(path, map[string]any{}, func(r *http.Request) { r.Header.Set(refusal.header, refusal.value) })
			if w.Code == http.StatusOK {
				t.Errorf("the mobile route %s answered %s 200, want a refusal: a mobile route takes no bearer, no run identity and no job", path, refusal.name)
				continue
			}
			if typ := e2eWireErrorType(t, w); typ != refusal.typ {
				t.Errorf("the mobile route %s refused %s with %q, want %q", path, refusal.name, typ, refusal.typ)
			}
		}
		// ... and a GET is not the shape either: a mobile call is a POST.
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		f.server.ServeHTTP(w, req)
		if w.Code == http.StatusOK {
			t.Errorf("the mobile route %s answered a GET 200, want a refusal", path)
		}
	}
}

// TestMobileE2ETheClaimStoreSpendsOnce pins the store's own contract, which the
// routes only ever spend a value through once: the second claim of a value must
// be refused, so a jti or a challenge replayed against another instance is not
// admitted (F39). The route tests reach this store for the first use alone and
// read the spent branch against a fake, so a Claim that always answered true
// passes every one of them; this is what makes that break fail.
func TestMobileE2ETheClaimStoreSpendsOnce(t *testing.T) {
	db := gcpfake.NewRTDB(t)
	client := newMobileDB(t, db)
	now := time.Now()
	store := RTDBClaimStore{DB: client, Now: func() time.Time { return now }}

	const key = "a-value-one-call-claims"
	spent, err := store.Claim(context.Background(), mobilesession.NamespaceChallenge, key, time.Minute)
	if err != nil {
		t.Fatalf("the first claim: %v", err)
	}
	if !spent {
		t.Fatal("the first claim of a value answered false, want true")
	}
	again, err := store.Claim(context.Background(), mobilesession.NamespaceChallenge, key, time.Minute)
	if err != nil {
		t.Fatalf("the replayed claim: %v", err)
	}
	if again {
		t.Fatal("replaying a spent value answered true, want false: a single-use value is single-use across instances")
	}

	// The two namespaces are two stores: the same key spent under the jti one
	// does not spend it under the challenge one.
	if spent, err := store.Claim(context.Background(), mobilesession.NamespaceJTI, key, time.Minute); err != nil || !spent {
		t.Fatalf("the same key under the other namespace answered (%v, %v), want a fresh claim", spent, err)
	}

	// A record is forgotten once it expires, so the store does not grow forever
	// and a stale record cannot refuse an honest reuse.
	now = now.Add(2 * time.Minute)
	if spent, err := store.Claim(context.Background(), mobilesession.NamespaceChallenge, key, time.Minute); err != nil || !spent {
		t.Fatalf("a value after its record expired answered (%v, %v), want a fresh claim", spent, err)
	}

	// A namespace no constant names is refused rather than inventing a store.
	if _, err := store.Claim(context.Background(), "some-other-store", key, time.Minute); err == nil {
		t.Fatal("an unknown namespace was accepted, want a refusal")
	}
	if _, err := store.Claim(context.Background(), mobilesession.NamespaceJTI, "", time.Minute); err == nil {
		t.Fatal("an empty key was accepted, want a refusal")
	}
}

// e2eErrorCode reads the mobile contract's code out of a refusal.
func e2eErrorCode(t *testing.T, w *httptest.ResponseRecorder) mobilesession.Code {
	t.Helper()
	var e mobilesession.Error
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatalf("the refusal is not a mobile Error: %v (%s)", err, w.Body.String())
	}
	return e.Code
}

// e2eWireErrorType reads the wire error's type out of a refusal of the other
// class.
func e2eWireErrorType(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var e struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatalf("the refusal is not a wire Error: %v (%s)", err, w.Body.String())
	}
	return e.Error
}

// e2eRandom draws n random bytes as one unpadded base64url string.
func e2eRandom(t *testing.T, n int) string {
	t.Helper()
	raw := make([]byte, n)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		t.Fatalf("drawing %d random bytes: %v", n, err)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// e2eDeviceKey answers one fresh device public key, unpadded base64url.
func e2eDeviceKey(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("drawing a device key: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(pub)
}

// e2eMinter is the credentials service's session route, without the call.
type e2eMinter struct{ now func() time.Time }

func (m e2eMinter) Mint(ctx context.Context, req mobilesession.MintRequest) (mobilesession.CustomToken, error) {
	dev, err := token.MintDeviceForUID(ctx, e2eSigner{}, req.UID, string(req.Role), m.now())
	return mobilesession.CustomToken{Token: dev.Token, ExpiresAt: m.now().Add(token.Lifetime)}, err
}

// e2eSigner is the runs' signer, faked: it renders a claim set as a
// compact JWT with a placeholder signature and holds no grant, which is the one
// edge of this flow a test may fake (the real one is an IAM signJwt call).
type e2eSigner struct{}

func (e2eSigner) Email() string { return "fugaro-device@e2e.iam.gserviceaccount.com" }

func (e2eSigner) SignJWT(_ context.Context, payload []byte) (string, error) {
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", err
	}
	body, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	head := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	sig := base64.RawURLEncoding.EncodeToString([]byte("device-signature"))
	return head + "." + base64.RawURLEncoding.EncodeToString(body) + "." + sig, nil
}

var _ token.Signer = e2eSigner{}

// e2eUnreachableTransport is the identity project being down: every read of its
// key set fails at once, which is what the one outage case needs.
type e2eUnreachableTransport struct{}

func (e2eUnreachableTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("the identity project is unreachable")
}
