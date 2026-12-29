package credsvc

import (
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dimipaun/fugaro/internal/mobilesession"
)

func (f *mobileE2EFixture) refreshWith(priv ed25519.PrivateKey, token string) *httptest.ResponseRecorder {
	return f.post(mobilesession.RouteRefresh, mobilesession.RefreshRequest{
		RefreshToken: token, Signature: signature(priv, mobilesession.PurposeRefresh, token),
	})
}

func (f *mobileE2EFixture) snapshot() string {
	raw, err := json.Marshal(f.db.Value("config/admin"))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(raw)
}

// Off pauses a paired phone and nothing more: its refresh is refused with its own
// code, nothing of it is deleted, and the very same token works once it is on again.
func TestMobileSwitchOffPausesAPairedPhone(t *testing.T) {
	f := newMobileE2E(t)
	session, _, priv := f.pair()

	f.db.Set(mobilesession.EnabledPath, false)
	before := f.snapshot()
	f.audit.Reset()
	for range 3 {
		wantCode(t, f.refreshWith(priv, session.RefreshToken), mobilesession.CodeMobileDisabled)
	}
	if after := f.snapshot(); after != before {
		t.Errorf("a refused refresh changed the project's records:\n%s\n%s", before, after)
	}
	lines := auditLines(t, f.audit)
	if len(lines) != 3 {
		t.Fatalf("three refusals left %d audit lines", len(lines))
	}
	for _, l := range lines {
		if auditField(l, "purpose") != PurposeMobileRefresh || auditField(l, "status") != ReasonNotAdmitted || auditField(l, "caller") != mobileE2EEmail {
			t.Errorf("the audit line is %v", l)
		}
	}

	f.db.Set(mobilesession.EnabledPath, true)
	decodeAnswer[mobilesession.RefreshResponse](t, f.refreshWith(priv, session.RefreshToken))
}

// A switch nobody can read ends no phone, and admits none.
func TestMobileSwitchUnreadable(t *testing.T) {
	f := newMobileE2E(t)
	session, _, priv := f.pair()
	nonce := f.publishInvite()
	f.db.Set(mobilesession.EnabledPath, "maybe")
	before := f.snapshot()

	w := f.refreshWith(priv, session.RefreshToken)
	if w.Code != StatusUnavailable || e2eErrorCode(t, w) != "" {
		t.Errorf("the refresh answered %d %s, want an outage with no code", w.Code, w.Body)
	}
	if after := f.snapshot(); after != before {
		t.Error("an outage changed the project's records")
	}
	devices := f.deviceCount()
	if w := f.pairWith(nonce); w.Code == http.StatusOK || f.deviceCount() != devices {
		t.Errorf("a pairing was admitted: %d %s", w.Code, w.Body)
	}

	f.db.Set(mobilesession.EnabledPath, true)
	decodeAnswer[mobilesession.RefreshResponse](t, f.refreshWith(priv, session.RefreshToken))
	wantCode(t, f.pairWith(nonce), "")
}

// Off refuses every way a phone joins, a switch nobody set is off, and an invitation
// survives until the switch is on.
func TestMobileSwitchOffRefusesNewPhones(t *testing.T) {
	for name, value := range map[string]any{"off": false, "never set": nil} {
		t.Run(name, func(t *testing.T) {
			f := newMobileE2E(t)
			f.pair()
			nonce := f.publishInvite()
			f.db.Set(mobilesession.EnabledPath, value)
			devices := f.deviceCount()

			wantCode(t, f.pairWith(nonce), mobilesession.CodeMobileDisabled)
			wantCode(t, f.post(mobilesession.RouteInvite, mobilesession.InviteLookupRequest{
				Assertion: f.assertionFor(mobileE2ESignKID, mobileE2EEndpoint, nonce), Endpoint: mobileE2EEndpoint, Nonce: nonce,
			}), mobilesession.CodeMobileDisabled)
			challenge := f.challenge()
			wantCode(t, f.post(mobilesession.RouteRestore, mobilesession.RestoreRequest{
				Assertion: f.assertionFor(mobileE2ESignKID, mobileE2EEndpoint, challenge),
				Challenge: challenge, DevicePublicKey: e2eDeviceKey(t),
			}), mobilesession.CodeMobileDisabled)
			if got := f.deviceCount(); got != devices {
				t.Errorf("%d device nodes, want %d", got, devices)
			}

			f.db.Set(mobilesession.EnabledPath, true)
			wantCode(t, f.pairWith(nonce), "")
		})
	}
}

// A person may always sign their own phone out.
func TestMobileSwitchOffLeavesRevokeSelf(t *testing.T) {
	f := newMobileE2E(t)
	session, _, priv := f.pair()
	f.db.Set(mobilesession.EnabledPath, false)
	devices := f.deviceCount()
	w := f.post(mobilesession.RouteRevokeSelf, mobilesession.RevokeSelfRequest{
		RefreshToken: session.RefreshToken,
		Signature:    signature(priv, mobilesession.PurposeRevokeSelf, session.RefreshToken),
	})
	if w.Code != http.StatusOK || f.deviceCount() != devices-1 {
		t.Errorf("revoke-self answered %d and left %d devices: %s", w.Code, f.deviceCount(), w.Body)
	}
}
