package credsvc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/mailbox"
	"github.com/dimipaun/fugaro/internal/mobilesession"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// googleToken is the ID token gcloud would mint for the fixture's own person.
func (f *mobileE2EFixture) googleToken(mutate ...func(map[string]any)) string {
	now := f.now()
	claims := map[string]any{
		"iss": "https://accounts.google.com", "aud": GcloudAudience, "sub": "102938475610293847561",
		"email": mobileE2EEmail, "email_verified": true,
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	}
	for _, m := range mutate {
		m(claims)
	}
	return signJWT(f.t, testKey(), testJobKid, claims)
}

func (f *mobileE2EFixture) selfCode(token string) *httptest.ResponseRecorder {
	return f.post(mobilesession.RouteSelfCode, struct{}{}, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) })
}

func claim(name string, v any) func(map[string]any) {
	return func(c map[string]any) { c[name] = v }
}

func decodeAnswer[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if w.Code != http.StatusOK {
		t.Fatalf("answered %d, want 200: %s", w.Code, w.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func (f *mobileE2EFixture) rosterSpells(addresses ...string) {
	var grants []any
	for _, a := range addresses {
		grants = append(grants, map[string]any{"user": "user:" + a, "role": "viewer", "scope": "project"})
	}
	f.db.Set(access.PathNode, map[string]any{"grants": grants})
}

func (f *mobileE2EFixture) pairWith(nonce string, mutate ...func(*mobilesession.Claims)) *httptest.ResponseRecorder {
	return f.post(mobilesession.RoutePair, mobilesession.PairRequest{
		Assertion: f.assertionFor(mobileE2ESignKID, mobileE2EEndpoint, nonce, mutate...),
		Endpoint:  mobileE2EEndpoint, Nonce: nonce, DevicePublicKey: e2eRandom(f.t, 32),
	})
}

// A viewer's own sign-in gets a code, and that code pairs their phone as a viewer.
func TestMobileSelfCodePairsTheCallersPhone(t *testing.T) {
	for name, header := range map[string]func(*http.Request, string){
		"Authorization":     func(r *http.Request, tok string) { r.Header.Set("Authorization", "Bearer "+tok) },
		"the person header": func(r *http.Request, tok string) { r.Header.Set(HeaderPersonIdentity, tok) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newRosterE2E(t, "viewer")
			admins := f.publishInvite()
			tok := f.googleToken(claim("aud", ADCAudience))
			before := f.now()
			w := f.post(mobilesession.RouteSelfCode, struct{}{}, func(r *http.Request) { header(r, tok) })
			after := f.now()
			got := decodeAnswer[mobilesession.SelfCodeResponse](t, w)
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Error("the code may be cached")
			}

			key, err := NewMobileDevices(f.client).ConsumerKey(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if got.Endpoint != mobileE2EEndpoint || got.Email != mobileE2EEmail || got.ConsumerKeyFingerprint != mailbox.ConsumerKeyFingerprint(rawKey(t, key)) {
				t.Errorf("the answer is %+v", got)
			}
			// The service cuts the time to a whole second, after `before` was read.
			if made := got.ExpiresAt.Add(-mobilesession.InviteLifetime); made.After(after) || made.Before(before.Add(-time.Second)) {
				t.Errorf("the code ends at %s, want %s after it was made", got.ExpiresAt, mobilesession.InviteLifetime)
			}
			node, _ := json.Marshal(f.db.Value(invitePath(t, mobilesession.InviteSlotSelf)))
			if !strings.Contains(string(node), mobilesession.InviteNonceHash(got.Nonce)) {
				t.Errorf("the self slot holds %s, want the nonce's hash", node)
			}
			if admin, _ := json.Marshal(f.db.Value(invitePath(t, mobilesession.InviteSlotAdmin))); !strings.Contains(string(admin), mobilesession.InviteNonceHash(admins)) {
				t.Errorf("the admin's slot now holds %s", admin)
			}
			lines := auditLines(t, f.audit)
			if len(lines) != 1 || auditField(lines[0], "purpose") != PurposeMobileSelfCode || auditField(lines[0], "status") != StatusOK {
				t.Fatalf("the audit lines are %v, want one OK", lines)
			}
			for _, written := range []string{string(node), f.audit.String(), f.logs.String()} {
				if strings.Contains(written, got.Nonce) || strings.Contains(written, tok) {
					t.Error("the nonce or the token was written down")
				}
			}

			session := decodeAnswer[mobilesession.SessionResponse](t, f.pairWith(got.Nonce))
			if session.Role != access.RoleViewer {
				t.Errorf("the phone paired as %q, want the roster's viewer", session.Role)
			}
			wantCode(t, f.pairWith(got.Nonce), mobilesession.CodeInviteUsed)
		})
	}
}

func rawKey(t *testing.T, encoded string) []byte {
	t.Helper()
	key, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// Asking again voids only the caller's earlier code.
func TestMobileSelfCodeReplacesTheEarlierOne(t *testing.T) {
	f := newRosterE2E(t, "viewer")
	admins := f.publishInvite()
	first := decodeAnswer[mobilesession.SelfCodeResponse](t, f.selfCode(f.googleToken()))
	second := decodeAnswer[mobilesession.SelfCodeResponse](t, f.selfCode(f.googleToken()))
	wantCode(t, f.pairWith(first.Nonce), mobilesession.CodeInviteVoid)
	wantCode(t, f.pairWith(second.Nonce), "")
	wantCode(t, f.pairWith(admins), "")
}

// Every refusal of a caller this service verified leaves one audit line, every
// refusal of one it did not leaves none, and no refusal writes a code.
func TestMobileSelfCodeRefusals(t *testing.T) {
	none := func(*mobileE2EFixture) {}
	for name, c := range map[string]struct {
		set    func(f *mobileE2EFixture)
		claims func(map[string]any)
		status int
		code   mobilesession.Code
		audit  string
	}{
		"a job's audience":               {none, claim("aud", mobileE2EEndpoint), StatusUnverified, "", ""},
		"an unverified address":          {none, claim("email_verified", false), StatusUnverified, "", ""},
		"an expired token":               {none, claim("exp", time.Now().Add(-time.Minute).Unix()), StatusUnverified, "", ""},
		"another issuer":                 {none, claim("iss", "https://issuer.e2e.test"), StatusUnverified, "", ""},
		"Google's keys are away":         {func(f *mobileE2EFixture) { f.googleKeys = errKeys{errors.New("no route")} }, nil, StatusUnavailable, "", ""},
		"a service account":              {func(f *mobileE2EFixture) { f.rosterSpells("robot@proj.iam.gserviceaccount.com") }, claim("email", "robot@proj.iam.gserviceaccount.com"), mobileRefusalStatus, mobilesession.CodeNotAMember, ReasonNotAdmitted},
		"somebody else":                  {none, claim("email", "other@e2e.test"), mobileRefusalStatus, mobilesession.CodeNotAMember, ReasonNotAdmitted},
		"removed from the roster":        {func(f *mobileE2EFixture) { f.grant("") }, nil, mobileRefusalStatus, mobilesession.CodeNotAMember, ReasonNotAdmitted},
		"a strict project":               {func(f *mobileE2EFixture) { f.publishPolicy(true) }, nil, mobileRefusalStatus, mobilesession.CodeStrictNeedsAdmin, ReasonNotAdmitted},
		"a stranger to a strict project": {func(f *mobileE2EFixture) { f.publishPolicy(true) }, claim("email", "other@e2e.test"), mobileRefusalStatus, mobilesession.CodeNotAMember, ReasonNotAdmitted},
		"mobile is off":                  {func(f *mobileE2EFixture) { f.db.Set(mobilesession.EnabledPath, false) }, nil, mobileRefusalStatus, mobilesession.CodeMobileDisabled, ReasonNotAdmitted},
		"nobody turned mobile on":        {func(f *mobileE2EFixture) { f.db.Set(mobilesession.EnabledPath, nil) }, nil, mobileRefusalStatus, mobilesession.CodeMobileDisabled, ReasonNotAdmitted},
		"the switch cannot be read":      {func(f *mobileE2EFixture) { f.db.Set(mobilesession.EnabledPath, "maybe") }, nil, StatusUnavailable, mobilesession.CodeNotAMember, ErrorStateUnavailable},
		"no published policy":            {func(f *mobileE2EFixture) { f.db.Set(projectpolicy.PathShared(), nil) }, nil, StatusUnavailable, mobilesession.CodeNotAMember, ErrorStateUnavailable},
		"no consumer key":                {func(f *mobileE2EFixture) { f.db.Set(mobileConsumerKeyPath, nil) }, nil, StatusUnavailable, mobilesession.CodeNotAMember, ErrorStateUnavailable},
		"two spellings":                  {func(f *mobileE2EFixture) { f.rosterSpells("Owner@e2e.test", mobileE2EEmail) }, nil, StatusUnavailable, mobilesession.CodeNotAMember, ErrorStateUnavailable},
		"the write fails": {func(f *mobileE2EFixture) {
			f.hook.before = func(string, any) error { return errors.New("no write") }
		}, nil, StatusUnavailable, mobilesession.CodeNotAMember, ErrorStateUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRosterE2E(t, "viewer")
			c.set(f)
			f.server = f.buildServer()
			if c.claims == nil {
				c.claims = func(map[string]any) {}
			}
			tok := f.googleToken(c.claims)
			w := f.selfCode(tok)
			if w.Code != c.status {
				t.Fatalf("answered %d, want %d: %s", w.Code, c.status, w.Body)
			}
			if c.code != "" && e2eErrorCode(t, w) != c.code {
				t.Errorf("answered %s, want %q", w.Body, c.code)
			}
			if c.audit == "" {
				if f.audit.Len() != 0 {
					t.Errorf("an unverified caller left %s", f.audit)
				}
			} else if lines := auditLines(t, f.audit); len(lines) != 1 || auditField(lines[0], "status") != c.audit || auditField(lines[0], "purpose") != PurposeMobileSelfCode {
				t.Errorf("the audit lines are %v, want one %q", lines, c.audit)
			}
			if f.db.Value(mobilesession.InviteRoot) != nil {
				t.Error("a refusal wrote a code")
			}
			if strings.Contains(f.logs.String()+f.audit.String()+w.Body.String(), tok) {
				t.Error("the token was written down")
			}
			if strings.Contains(f.logs.String()+w.Body.String(), "e2e.test") && name != "another issuer" {
				t.Errorf("an address reached the log or the answer: %s %s", f.logs, w.Body)
			}
		})
	}
}

// The request can name nobody, and a body over the limit is not read.
func TestMobileSelfCodeTakesAnEmptyBody(t *testing.T) {
	f := newRosterE2E(t, "viewer")
	for name, body := range map[string]any{
		"another address": map[string]string{"email": "other@e2e.test"},
		"a large body":    map[string]string{"pad": strings.Repeat("a", maxMobileRestoreBytes)},
	} {
		w := f.post(mobilesession.RouteSelfCode, body, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.googleToken()) })
		if w.Code != StatusRequestRefused || f.db.Value(mobilesession.InviteRoot) != nil {
			t.Errorf("%s: answered %d: %s", name, w.Code, w.Body)
		}
	}
}

// Every other route refuses the very token the self-code route admits.
func TestMobileOtherRoutesTakeNoGoogleToken(t *testing.T) {
	f := newRosterE2E(t, "viewer")
	tok := f.googleToken()
	for _, route := range mobilesession.Routes() {
		for header, value := range map[string]string{"Authorization": "Bearer " + tok, HeaderPersonIdentity: tok} {
			w := f.post(route, struct{}{}, func(r *http.Request) { r.Header.Set(header, value) })
			if route == mobilesession.RouteSelfCode {
				wantCode(t, w, "")
				continue
			}
			if w.Code != StatusUnverified || e2eWireErrorType(t, w) != ErrorUnverifiedJobIdentity {
				t.Errorf("%s answered %s with %d: %s", route, header, w.Code, w.Body)
			}
		}
	}
	if w := f.post(mobilesession.RouteSelfCode, struct{}{}); w.Code != StatusUnverified {
		t.Errorf("no token was answered %d", w.Code)
	}
}

// An address is one person whatever its case, on every route that reads the
// roster, and what is written is the roster's spelling.
func TestMobileAddressMatchesWhateverItsCase(t *testing.T) {
	const roster = "Owner@e2e.test"
	f := newRosterE2E(t, "viewer")
	f.rosterSpells(roster)
	inCaps := func(c *mobilesession.Claims) { c.Email = "OWNER@E2E.test" }

	got := decodeAnswer[mobilesession.SelfCodeResponse](t, f.selfCode(f.googleToken()))
	if got.Email != roster {
		t.Errorf("the code names %q, want the roster's %q", got.Email, roster)
	}
	lookup := f.post(mobilesession.RouteInvite, mobilesession.InviteLookupRequest{
		Assertion: f.assertionFor(mobileE2ESignKID, mobileE2EEndpoint, got.Nonce, inCaps), Endpoint: mobileE2EEndpoint, Nonce: got.Nonce,
	})
	wantCode(t, lookup, "")
	wantCode(t, f.pairWith(got.Nonce, inCaps), "")

	challenge := decodeAnswer[mobilesession.RestoreChallengeResponse](t, f.post(mobilesession.RouteRestoreChallenge, struct{}{})).Challenge
	wantCode(t, f.post(mobilesession.RouteRestore, mobilesession.RestoreRequest{
		Assertion: f.assertionFor(mobileE2ESignKID, mobileE2EEndpoint, challenge), Challenge: challenge, DevicePublicKey: e2eRandom(t, 32),
	}), "")

	devices, _ := json.Marshal(f.db.Value("config/admin/devices"))
	if n := strings.Count(string(devices), `"email":"`+roster+`"`); n != 2 {
		t.Errorf("%d devices carry the roster's spelling, want 2: %s", n, devices)
	}

	f.rosterSpells(roster, mobileE2EEmail)
	r := RTDBRoster{Records: RTDBAccess{DB: f.client}}
	if role, err := r.RoleAtProject(context.Background(), roster); !errors.Is(err, access.ErrAmbiguousMember) || role != access.RoleNone {
		t.Errorf("a roster with two spellings answered a refresh %q, %v", role, err)
	}
	nonce := f.publishInvite()
	wantCode(t, f.pairWith(nonce), mobilesession.CodeNotAMember)
	if node, _ := json.Marshal(f.db.Value(invitePath(t, mobilesession.InviteSlotAdmin))); strings.Contains(string(node), mobileInviteUsedBy) {
		t.Error("a refused pairing used the invitation up")
	}
}
