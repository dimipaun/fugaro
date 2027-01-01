package credsvc

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"net/http"
	"testing"

	"github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/computersession"
	"github.com/dimipaun/fugaro/internal/mobilesession"
)

func (f *mobileE2EFixture) signedIn() (computer, string) {
	f.t.Helper()
	c := f.newComputer()
	got := decodeAnswer[computersession.LoginResponse](f.t, c.login(f.adminLink(), ""))
	f.audit.Reset()
	return c, got.RefreshToken
}

func TestComputerRefreshRereadsTheRole(t *testing.T) {
	f := newComputerE2E(t, "operator")
	c, token := f.signedIn()
	f.grant("viewer")
	got := decodeAnswer[computersession.Tokens](t, c.refresh(token))
	if got.Role != access.RoleViewer || got.AccessToken != "lent-by-fugaro-person-viewer@e2e-gcp.iam.gserviceaccount.com" || got.Sub != computerSub {
		t.Errorf("the refresh answered %+v", got)
	}
	lines := auditLines(t, f.audit)
	if len(lines) != 1 || auditField(lines[0], "status") != StatusOK || auditField(lines[0], "purpose") != PurposeComputerRefresh || auditField(lines[0], "role") != "viewer" {
		t.Errorf("the audit lines are %v", lines)
	}

	f.grant("")
	f.audit.Reset()
	wantComputer(t, c.refresh(got.RefreshToken), computersession.CodeNotAMember)
	f.wantNoComputer()
	if lines := auditLines(t, f.audit); len(lines) != 1 || auditField(lines[0], "status") != ReasonNotAdmitted {
		t.Errorf("the audit lines are %v, want one refusal", lines)
	}
}

func TestComputerRefreshLostAnswer(t *testing.T) {
	f := newComputerE2E(t, "operator")
	c, first := f.signedIn()
	decodeAnswer[computersession.Tokens](t, c.refresh(first)) // its answer is lost
	second := decodeAnswer[computersession.Tokens](t, c.refresh(first)).RefreshToken

	// A token this service could not lend costs the session nothing either.
	f.lent.err = errors.New("refused")
	if w := c.refresh(second); w.Code != StatusUnavailable {
		t.Fatalf("answered %d %s", w.Code, w.Body)
	}
	f.lent.err = nil
	third := decodeAnswer[computersession.Tokens](t, c.refresh(second)).RefreshToken
	decodeAnswer[computersession.Tokens](t, c.refresh(third))

	f.audit.Reset()
	wantComputer(t, c.refresh(first), computersession.CodeSignInAgain)
	f.wantNoComputer()
	if lines := auditLines(t, f.audit); len(lines) != 1 || auditField(lines[0], "status") != ReasonNotAdmitted {
		t.Errorf("the audit lines are %v, want one refusal", lines)
	}
}

// A caller without the computer's key ends nothing and leaves no line.
func TestComputerSessionNeedsTheKey(t *testing.T) {
	f := newComputerE2E(t, "operator")
	c, token := f.signedIn()
	thief := f.newComputer()
	wantComputer(t, thief.refresh(token), computersession.CodeSignInAgain)
	wantComputer(t, thief.present(computersession.RouteLogout, computersession.PurposeLogout, token), computersession.CodeSignInAgain)
	wantComputer(t, c.present(computersession.RouteLogout, computersession.PurposeRefresh, token), computersession.CodeSignInAgain)
	if f.audit.Len() != 0 {
		t.Errorf("an unproven caller was audited: %s", f.audit)
	}
	wantComputer(t, c.refresh(token), "")
}

func TestComputerLogoutEndsTheSession(t *testing.T) {
	f := newComputerE2E(t, "operator")
	c, token := f.signedIn()
	f.grant("") // a removed person may still sign out
	wantComputer(t, c.present(computersession.RouteLogout, computersession.PurposeLogout, token), "")
	f.wantNoComputer()
	if lines := auditLines(t, f.audit); len(lines) != 1 || auditField(lines[0], "purpose") != PurposeComputerLogout || auditField(lines[0], "status") != StatusOK {
		t.Errorf("the audit lines are %v", lines)
	}
	wantComputer(t, c.refresh(token), computersession.CodeSignInAgain)
}

// Neither side's routes use the other's session, or end it.
func TestComputerAndPhoneSessionsStayApart(t *testing.T) {
	f := newComputerE2E(t, "operator")
	f.db.Set(mobilesession.EnabledPath, true)
	session, _, phoneKey := f.pair()
	c, token := f.signedIn()
	before := f.snapshot()

	wantCode(t, f.refreshWith(c.priv, token), mobilesession.CodeDeviceRevoked)
	wantCode(t, f.post(mobilesession.RouteRevokeSelf, mobilesession.RevokeSelfRequest{
		RefreshToken: token, Signature: signature(c.priv, mobilesession.PurposeRevokeSelf, token),
	}), mobilesession.CodeDeviceRevoked)
	phone := computer{f: f, priv: phoneKey}
	wantComputer(t, phone.refresh(session.RefreshToken), computersession.CodeSignInAgain)
	wantComputer(t, phone.present(computersession.RouteLogout, computersession.PurposeLogout, session.RefreshToken), computersession.CodeSignInAgain)

	if f.snapshot() != before {
		t.Error("one side's call changed the other's records")
	}
	if w := f.refreshWith(phoneKey, session.RefreshToken); w.Code != http.StatusOK {
		t.Errorf("the phone's own refresh answered %d %s", w.Code, w.Body)
	}
	wantComputer(t, c.refresh(token), "")
}

// A client that hangs up once its session is refused still leaves no session.
func TestComputerRefreshCleansUpAfterAHangUp(t *testing.T) {
	f := newComputerE2E(t, "operator")
	c, token := f.signedIn()
	f.grant("")
	ctx, hangUp := context.WithCancel(t.Context())
	f.hook.before = func(string, any) error { hangUp(); return nil }
	sig := ed25519.Sign(c.priv, computersession.SignatureMessage(computersession.PurposeRefresh, token))
	f.post(computersession.RouteRefresh, computersession.RefreshRequest{RefreshToken: token, Signature: base64.RawURLEncoding.EncodeToString(sig)},
		func(r *http.Request) { *r = *r.WithContext(ctx) })
	if ctx.Err() == nil {
		t.Fatal("the client never hung up")
	}
	f.wantNoComputer()
}
