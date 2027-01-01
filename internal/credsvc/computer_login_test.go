package credsvc

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/computersession"
	"github.com/dimipaun/fugaro/internal/mobilesession"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const (
	computerSub      = "102938475610293847561"
	computerOtherSub = "102938475610293847562"
	computerService  = "https://credentials.e2e.test"
)

// fakePersonTokens records what was asked for and lends placeholders.
type fakePersonTokens struct {
	accounts []string
	err      error
}

func (p *fakePersonTokens) Lend(_ context.Context, account string, audiences []string) (string, time.Time, map[string]string, error) {
	p.accounts = append(p.accounts, account)
	if p.err != nil {
		return "", time.Time{}, nil, p.err
	}
	door := map[string]string{}
	for _, a := range audiences {
		door[a] = "door-of-" + account
	}
	return "lent-by-" + account, time.Now().Add(computersession.AccessTokenLifetime), door, nil
}

// newComputerE2E is an installation whose roster holds the fixture's person with
// role, with phones off and `fugaro login`'s deployment published.
func newComputerE2E(t *testing.T, role string) *mobileE2EFixture {
	t.Helper()
	f := newRosterE2E(t, role)
	f.db.Set(mobilesession.EnabledPath, false)
	f.computers = ComputerDeployment{GCPProject: "e2e-gcp", Region: "us-central1", Services: []string{computerService}, Config: "name: e2e\n"}
	return f
}

type computer struct {
	f    *mobileE2EFixture
	priv ed25519.PrivateKey
	key  string
}

func (f *mobileE2EFixture) newComputer() computer {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		f.t.Fatal(err)
	}
	return computer{f: f, priv: priv, key: base64.RawURLEncoding.EncodeToString(pub)}
}

func (f *mobileE2EFixture) computerChallenge() string {
	f.t.Helper()
	return decodeAnswer[computersession.ChallengeResponse](f.t, f.post(computersession.RouteChallenge, struct{}{})).Challenge
}

func asGoogle(c *mobilesession.Claims) { c.Provider, c.Subject = computersession.Provider, computerSub }

// request is a whole sign-in's body, bound to this computer's key.
func (c computer) request(nonce string, mutate ...func(*mobilesession.Claims)) computersession.LoginRequest {
	c.f.t.Helper()
	challenge := c.f.computerChallenge()
	return computersession.LoginRequest{
		Assertion: c.f.assertionFor(mobileE2ESignKID, mobileE2EEndpoint, computersession.Binding(challenge, c.key),
			append([]func(*mobilesession.Claims){asGoogle}, mutate...)...),
		Challenge: challenge, DevicePublicKey: c.key, Nonce: nonce, Label: "ana-laptop",
	}
}

func (c computer) login(nonce, gcloud string, mutate ...func(*mobilesession.Claims)) *httptest.ResponseRecorder {
	c.f.t.Helper()
	return c.f.post(computersession.RouteLogin, c.request(nonce, mutate...), func(r *http.Request) {
		if gcloud != "" {
			r.Header.Set(HeaderPersonIdentity, gcloud)
		}
	})
}

func (c computer) present(route, purpose, token string) *httptest.ResponseRecorder {
	sig := ed25519.Sign(c.priv, computersession.SignatureMessage(purpose, token))
	return c.f.post(route, computersession.RefreshRequest{RefreshToken: token, Signature: base64.RawURLEncoding.EncodeToString(sig)})
}

func (c computer) refresh(token string) *httptest.ResponseRecorder {
	return c.present(computersession.RouteRefresh, computersession.PurposeRefresh, token)
}

func wantComputer(t *testing.T, w *httptest.ResponseRecorder, want computersession.Code) {
	t.Helper()
	var e computersession.Error
	_ = json.Unmarshal(w.Body.Bytes(), &e)
	if want == "" && w.Code != http.StatusOK || want != "" && (w.Code != http.StatusForbidden || e.Code != want || e.Message == "") {
		t.Fatalf("answered %d %s, want %q", w.Code, w.Body, want)
	}
	if len(e.Message) > 140 {
		t.Errorf("%d bytes of message: %s", len(e.Message), e.Message)
	}
}

func (f *mobileE2EFixture) wantNoComputer() {
	f.t.Helper()
	for _, root := range []string{computersession.ComputersRoot, computersession.RefreshRoot} {
		if v := f.db.Value(root); v != nil {
			f.t.Errorf("%s still holds %v", root, v)
		}
	}
}

func (f *mobileE2EFixture) adminLink() string {
	return f.publishInviteIn(mobilesession.InviteSlotAdmin, f.now().Add(time.Hour))
}

func (f *mobileE2EFixture) closeComputers() {
	path, err := computersession.ClosedPath(mobileE2EEmail)
	if err != nil {
		f.t.Fatal(err)
	}
	f.db.Set(path, map[string]any{"at": f.now().UTC().Format(time.RFC3339Nano)})
}

func (f *mobileE2EFixture) recordedSub() any {
	path, err := computersession.MemberPath(mobileE2EEmail)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.db.Value(path + "/sub")
}

func TestComputerLoginProofs(t *testing.T) {
	t.Run("link", func(t *testing.T) {
		f := newComputerE2E(t, "operator")
		c := f.newComputer()
		nonce := f.adminLink()
		f.audit.Reset()
		req := c.request(nonce)
		got := decodeAnswer[computersession.LoginResponse](t, f.post(computersession.RouteLogin, req))
		account := "fugaro-person-operator@e2e-gcp.iam.gserviceaccount.com"
		if got.Role != access.RoleOperator || got.Email != mobileE2EEmail || got.Sub != computerSub || got.AccessToken != "lent-by-"+account ||
			got.FrontDoor[computerService] != "door-of-"+account || got.CustomToken == "" || got.RefreshToken == "" ||
			got.ProjectID != mobileE2EProjectID || got.GCPProject != "e2e-gcp" || got.Region != "us-central1" || got.APIKey != mobileE2EAPIKey || got.Config != "name: e2e\n" {
			t.Errorf("the answer is %+v", got)
		}
		lines := auditLines(t, f.audit)
		if len(lines) != 1 || auditField(lines[0], "purpose") != PurposeComputerLogin || auditField(lines[0], "status") != StatusOK ||
			auditField(lines[0], "caller") != mobileE2EEmail || auditField(lines[0], "role") != "operator" || auditField(lines[0], "device") == "" {
			t.Fatalf("the audit lines are %v", lines)
		}
		node, found, err := ComputerStore{DB: f.client}.Computer(context.Background(), auditField(lines[0], "device"))
		if err != nil || !found || node.Email != mobileE2EEmail || node.Sub != computerSub || node.Role != "operator" || node.PublicKey != c.key || node.Label != "ana-laptop" {
			t.Errorf("the node is %+v, %v, %v", node, found, err)
		}
		for _, secret := range []string{nonce, req.Assertion, got.RefreshToken, got.AccessToken, got.CustomToken, got.FrontDoor[computerService]} {
			if strings.Contains(f.audit.String()+f.logs.String()+f.snapshot(), secret) {
				t.Error("a token or the nonce was written down")
			}
		}
	})
	t.Run("gcloud, then recorded", func(t *testing.T) {
		f := newComputerE2E(t, "viewer")
		got := decodeAnswer[computersession.LoginResponse](t, f.newComputer().login("", f.googleToken()))
		if got.Role != access.RoleViewer || got.AccessToken != "lent-by-fugaro-person-viewer@e2e-gcp.iam.gserviceaccount.com" {
			t.Errorf("the answer is %+v", got.Tokens)
		}
		wantComputer(t, f.newComputer().login("", ""), "")
	})
	t.Run("none", func(t *testing.T) {
		f := newComputerE2E(t, "operator")
		wantComputer(t, f.newComputer().login("", ""), computersession.CodeNeedsLink)
		wantComputer(t, f.newComputer().login("", "not-a-token"), computersession.CodeNeedsLink)
		f.wantNoComputer()
	})
	t.Run("a phone's pairing is no proof", func(t *testing.T) {
		f := newComputerE2E(t, "operator")
		f.db.Set(mobilesession.EnabledPath, true)
		f.pair()
		wantComputer(t, f.newComputer().login("", ""), computersession.CodeNeedsLink)
	})
}

func TestComputerLoginStrictTakesOnlyALink(t *testing.T) {
	f := newComputerE2E(t, "operator")
	wantComputer(t, f.newComputer().login("", f.googleToken()), "")
	f.publishPolicy(true)
	wantComputer(t, f.newComputer().login("", f.googleToken()), computersession.CodeStrictNeedsLink)
	own := f.publishInviteIn(mobilesession.InviteSlotSelf, f.now().Add(time.Hour))
	wantComputer(t, f.newComputer().login(own, ""), computersession.CodeStrictNeedsLink)
	wantComputer(t, f.newComputer().login(f.adminLink(), ""), "")
}

// After an admin's disconnect only an admin's link signs in, and that clears it.
func TestComputerLoginAfterADisconnect(t *testing.T) {
	f := newComputerE2E(t, "operator")
	wantComputer(t, f.newComputer().login("", f.googleToken()), "")
	f.closeComputers()
	wantComputer(t, f.newComputer().login("", f.googleToken()), computersession.CodeNeedsLink)
	own := f.publishInviteIn(mobilesession.InviteSlotSelf, f.now().Add(time.Hour))
	wantComputer(t, f.newComputer().login(own, ""), computersession.CodeNeedsLink)
	wantComputer(t, f.newComputer().login(f.adminLink(), ""), "")
	wantComputer(t, f.newComputer().login("", ""), "")
}

func TestComputerLoginRefusesAnotherSub(t *testing.T) {
	f := newComputerE2E(t, "operator")
	wantComputer(t, f.newComputer().login("", f.googleToken(claim("sub", computerOtherSub))), computersession.CodeNeedsLink)
	f.wantNoComputer()

	// An address that moved to another Google account stays the first one's, whatever the proof.
	wantComputer(t, f.newComputer().login("", f.googleToken()), "")
	other := func(c *mobilesession.Claims) { c.Subject = computerOtherSub }
	wantComputer(t, f.newComputer().login(f.adminLink(), "", other), computersession.CodeNotAMember)
	wantComputer(t, f.newComputer().login("", f.googleToken(claim("sub", computerOtherSub)), other), computersession.CodeNotAMember)
	if f.recordedSub() != computerSub {
		t.Errorf("the record now names %v", f.recordedSub())
	}
}

func TestComputerLoginRefusesARepoOnlyRole(t *testing.T) {
	f := newComputerE2E(t, "operator")
	f.db.Set(access.PathNode, map[string]any{"grants": []any{map[string]any{
		"user": "user:" + mobileE2EEmail, "role": "admin", "scope": "github/acme/app",
	}}})
	wantComputer(t, f.newComputer().login(f.adminLink(), ""), computersession.CodeRepoRoleOnly)
	f.grant("")
	wantComputer(t, f.newComputer().login(f.adminLink(), ""), computersession.CodeNotAMember)
	f.wantNoComputer()
}

func TestComputerLoginRefusesACopiedAssertion(t *testing.T) {
	f := newComputerE2E(t, "operator")
	owner, thief := f.newComputer(), f.newComputer()
	req := owner.request(f.adminLink())
	stolen := req
	stolen.DevicePublicKey = thief.key
	wantComputer(t, f.post(computersession.RouteLogin, stolen), computersession.CodeSignInAgain)
	wantComputer(t, f.post(computersession.RouteLogin, req), "")
	wantComputer(t, f.post(computersession.RouteLogin, req), computersession.CodeSignInAgain)
}

func TestComputerLoginChecksTheChallenge(t *testing.T) {
	f := newComputerE2E(t, "operator")
	c := f.newComputer()
	link := f.adminLink()
	for name, challenge := range map[string]string{
		"invented": mobileChallengeValue(make([]byte, mobileChallengeKeyBytes), make([]byte, mobileChallengeNonceBytes), f.now()),
		"stale": mobileChallengeValue(f.server.mobile.computers.ChallengeKey, make([]byte, mobileChallengeNonceBytes),
			f.now().Add(-mobilesession.ChallengeLifetime-time.Second)),
	} {
		t.Run(name, func(t *testing.T) {
			wantComputer(t, f.post(computersession.RouteLogin, computersession.LoginRequest{
				Assertion: f.assertionFor(mobileE2ESignKID, mobileE2EEndpoint, computersession.Binding(challenge, c.key), asGoogle),
				Challenge: challenge, DevicePublicKey: c.key, Nonce: link,
			}), computersession.CodeSignInAgain)
		})
	}
	f.wantNoComputer()
}

func TestOneLinkAdmitsOneComputerAndOnePhone(t *testing.T) {
	for name, phoneFirst := range map[string]bool{"phone first": true, "computer first": false} {
		t.Run(name, func(t *testing.T) {
			f := newComputerE2E(t, "operator")
			f.db.Set(mobilesession.EnabledPath, true)
			nonce := f.adminLink()
			phone := func() { wantCode(t, f.pairWith(nonce), "") }
			if phoneFirst {
				phone()
			}
			wantComputer(t, f.newComputer().login(nonce, ""), "")
			if !phoneFirst {
				phone()
			}
			wantComputer(t, f.newComputer().login(nonce, ""), computersession.CodeInviteUsed)
			wantCode(t, f.pairWith(nonce), mobilesession.CodeInviteUsed)
		})
	}
}

func TestComputerLoginUndoesWhenRemovedMidway(t *testing.T) {
	for name, c := range map[string]struct {
		midway func(f *mobileE2EFixture)
		want   computersession.Code
	}{
		"removed":         {func(f *mobileE2EFixture) { f.grant("") }, computersession.CodeNotAMember},
		"disconnected":    {func(f *mobileE2EFixture) { f.closeComputers() }, computersession.CodeNeedsLink},
		"lending refused": {func(f *mobileE2EFixture) { f.lent.err = errors.New("refused") }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := newComputerE2E(t, "operator")
			nonce := f.adminLink()
			f.hook.after = func(path string, _ any) error {
				if path == computersession.ComputersRoot {
					f.hook.after = nil
					c.midway(f)
				}
				return nil
			}
			f.audit.Reset()
			w := f.newComputer().login(nonce, "")
			if c.want != "" {
				wantComputer(t, w, c.want)
				if f.recordedSub() != nil {
					t.Error("the first-use identity is still recorded")
				}
			} else if w.Code != StatusUnavailable {
				t.Errorf("answered %d %s", w.Code, w.Body)
			}
			f.wantNoComputer()
			if lines := auditLines(t, f.audit); len(lines) != 1 || auditField(lines[0], "status") == StatusOK {
				t.Errorf("the audit lines are %v, want one refusal", lines)
			}
			node, _ := f.db.Value(invitePath(t, mobilesession.InviteSlotAdmin)).(map[string]any)
			if node == nil || node["computer_used_by"] != nil {
				t.Errorf("the invitation was not put back: %v", node)
			}
		})
	}
}

func TestComputerRoutesIgnoreThePhoneSwitch(t *testing.T) {
	f := newComputerE2E(t, "operator")
	c := f.newComputer()
	for _, on := range []any{false, nil, "maybe"} {
		f.db.Set(mobilesession.EnabledPath, on)
		got := decodeAnswer[computersession.LoginResponse](t, c.login(f.adminLink(), ""))
		wantComputer(t, c.refresh(got.RefreshToken), "")
	}
}

func TestPhoneRoutesStillObeyTheSwitch(t *testing.T) {
	f := newComputerE2E(t, "operator")
	nonce := f.adminLink()
	wantCode(t, f.pairWith(nonce), mobilesession.CodeMobileDisabled)
	f.db.Set(mobilesession.EnabledPath, true)
	wantCode(t, f.pairWith(nonce), "")
}

// Until `fugaro update` publishes the deployment, computers wait and phones work.
func TestComputerRoutesWaitForTheDeployment(t *testing.T) {
	full := ComputerDeployment{GCPProject: "p", Region: "r", Services: []string{computerService}, Config: "c"}
	for _, miss := range []func(*ComputerDeployment){
		func(d *ComputerDeployment) { *d = ComputerDeployment{} },
		func(d *ComputerDeployment) { d.GCPProject = "" },
		func(d *ComputerDeployment) { d.Region = "" },
		func(d *ComputerDeployment) { d.Services = nil },
		func(d *ComputerDeployment) { d.Config = "" },
	} {
		f := newComputerE2E(t, "operator")
		f.computers = full
		miss(&f.computers)
		for _, route := range computersession.Routes() {
			if w := f.post(route, struct{}{}); w.Code != StatusUnavailable {
				t.Errorf("%s answered %d %s", route, w.Code, w.Body)
			}
		}
		f.db.Set(mobilesession.EnabledPath, true)
		wantCode(t, f.pairWith(f.adminLink()), "")
	}
}

// The person header is the login's alone, and no computer route takes a bearer or a run.
func TestComputerRoutesTakeNoOtherCaller(t *testing.T) {
	f := newComputerE2E(t, "operator")
	tok := f.googleToken()
	for _, route := range computersession.Routes() {
		for _, header := range []string{"Authorization", HeaderPersonIdentity, HeaderRunIdentity, HeaderRunJob} {
			if route == computersession.RouteLogin && header == HeaderPersonIdentity {
				continue
			}
			w := f.post(route, struct{}{}, func(r *http.Request) { r.Header.Set(header, "Bearer "+tok) })
			if w.Code != StatusUnverified {
				t.Errorf("%s with %s answered %d %s", route, header, w.Code, w.Body)
			}
		}
	}
}

func TestComputerRefusalsWriteOneAuditLine(t *testing.T) {
	f := newComputerE2E(t, "operator")
	spent := f.adminLink()
	wantComputer(t, f.newComputer().login(spent, ""), "")
	for name, c := range map[string]struct {
		nonce  string
		mutate func(*mobilesession.Claims)
		want   computersession.Code
	}{
		"another provider": {"", func(c *mobilesession.Claims) { c.Provider = "password" }, computersession.CodeGoogleOnly},
		"no numeric id":    {"", func(c *mobilesession.Claims) { c.Subject = "abc" }, computersession.CodeGoogleOnly},
		"too long an id":   {"", func(c *mobilesession.Claims) { c.Subject = strings.Repeat("1", 22) }, computersession.CodeGoogleOnly},
		"unverified":       {"", unverified, computersession.CodeNotAMember},
		"a stranger":       {"", func(c *mobilesession.Claims) { c.Email = "other@e2e.test" }, computersession.CodeNotAMember},
		"used link":        {spent, func(*mobilesession.Claims) {}, computersession.CodeInviteUsed},
		"unknown link":     {"never-issued", func(*mobilesession.Claims) {}, computersession.CodeInviteVoid},
	} {
		t.Run(name, func(t *testing.T) {
			before := f.db.Value(computersession.ComputersRoot)
			f.audit.Reset()
			wantComputer(t, f.newComputer().login(c.nonce, "", c.mutate), c.want)
			lines := auditLines(t, f.audit)
			if len(lines) != 1 || auditField(lines[0], "status") != ReasonNotAdmitted || auditField(lines[0], "purpose") != PurposeComputerLogin {
				t.Errorf("the audit lines are %v, want one refusal", lines)
			}
			if after := f.db.Value(computersession.ComputersRoot); !reflect.DeepEqual(before, after) {
				t.Error("a refusal changed the computers")
			}
		})
	}
	expired := f.publishInviteIn(mobilesession.InviteSlotAdmin, f.now().Add(-time.Second))
	wantComputer(t, f.newComputer().login(expired, ""), computersession.CodeInviteExpired)
}

func TestComputerLoginUndoesWhenStrictTurnsOnMidway(t *testing.T) {
	for name, proof := range map[string]func(f *mobileE2EFixture) (nonce, gcloud string){
		"gcloud": func(f *mobileE2EFixture) (string, string) { return "", f.googleToken() },
		"the member's own code": func(f *mobileE2EFixture) (string, string) {
			return f.publishInviteIn(mobilesession.InviteSlotSelf, f.now().Add(time.Hour)), ""
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newComputerE2E(t, "operator")
			nonce, gcloud := proof(f)
			f.hook.after = func(path string, _ any) error {
				if path == computersession.ComputersRoot {
					f.hook.after = nil
					f.publishPolicy(true)
				}
				return nil
			}
			wantComputer(t, f.newComputer().login(nonce, gcloud), computersession.CodeStrictNeedsLink)
			f.wantNoComputer()
			if node, _ := f.db.Value(invitePath(t, mobilesession.InviteSlotSelf)).(map[string]any); node["computer_used_by"] != nil {
				t.Error("the code was not put back")
			}
		})
	}
}

func TestComputerLoginChecksTheSignInsAge(t *testing.T) {
	f := newComputerE2E(t, "operator")
	signedInAgo := func(age time.Duration) func(*mobilesession.Claims) {
		return func(c *mobilesession.Claims) { c.AuthTime = f.now().Add(-age).Unix() }
	}
	link := f.adminLink()
	f.audit.Reset()
	wantComputer(t, f.newComputer().login(link, "", signedInAgo(projectpolicy.DefaultMobileMaxAuthAge+time.Minute)), computersession.CodeSignInAgain)
	f.wantNoComputer()
	if lines := auditLines(t, f.audit); len(lines) != 1 || auditField(lines[0], "status") != ReasonNotAdmitted {
		t.Errorf("the audit lines are %v, want one refusal", lines)
	}
	wantComputer(t, f.newComputer().login(link, "", signedInAgo(projectpolicy.DefaultMobileMaxAuthAge-time.Minute)), "")
}

func TestComputerLoginLogsWhyAnAssertionFailed(t *testing.T) {
	f := newComputerE2E(t, "operator")
	req := f.newComputer().request(f.adminLink(), func(c *mobilesession.Claims) { c.Audience = "https://other.example" })
	wantComputer(t, f.post(computersession.RouteLogin, req), computersession.CodeSignInAgain)
	logs := f.logs.String()
	if !strings.Contains(logs, "was not verified") || !strings.Contains(logs, "assertion refused (aud)") {
		t.Errorf("the log does not say why: %s", logs)
	}
	for _, part := range strings.Split(req.Assertion, ".") {
		if strings.Contains(logs, part) {
			t.Error("the log holds a part of the assertion")
		}
	}
}
