package credsvc

// The invitation's rules (pairing-rules.md, R1 to R9, R11 and R12) through the
// mounted routes, over mobile_e2e_test.go's installation: the real verifier,
// stores and policy on a fake database.

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/mobileauth"
	"github.com/dimipaun/fugaro/internal/mobilesession"
)

const (
	adminSlot = mobilesession.InviteSlotAdmin
	selfSlot  = mobilesession.InviteSlotSelf
)

// hookedDB is the pairing's own database client with a say before and after each
// write: an error from before is a write that never left, one from after a write
// that landed and whose answer was lost.
type hookedDB struct {
	creds.DB
	before, after func(path string, v any) error
}

func (h *hookedDB) write(path string, v any, do func() error) error {
	if h.before != nil {
		if err := h.before(path, v); err != nil {
			return err
		}
	}
	if err := do(); err != nil {
		return err
	}
	if h.after != nil {
		return h.after(path, v)
	}
	return nil
}

func (h *hookedDB) PutIfMatch(ctx context.Context, path, etag string, v any) error {
	return h.write(path, v, func() error { return h.DB.PutIfMatch(ctx, path, etag, v) })
}

func (h *hookedDB) Patch(ctx context.Context, root string, updates map[string]any) error {
	return h.write(root, updates, func() error { return h.DB.Patch(ctx, root, updates) })
}

func invitePath(t *testing.T, slot mobilesession.InviteSlot) string {
	t.Helper()
	key, err := mobileauth.EncodeNodeKey(mobileE2EEmail)
	if err != nil {
		t.Fatal(err)
	}
	return mobilesession.InvitePath(key, slot)
}

func (f *mobileE2EFixture) usedBy(slot mobilesession.InviteSlot) string {
	node, _ := f.db.Value(invitePath(f.t, slot)).(map[string]any)
	by, _ := node["used_by"].(string)
	return by
}

// present sends one invitation to one of the two routes that take it.
func (f *mobileE2EFixture) present(route, nonce string, mutate ...func(*mobilesession.Claims)) *httptest.ResponseRecorder {
	assertion := f.assertionFor(mobileE2ESignKID, mobileE2EEndpoint, nonce, mutate...)
	if route == mobilesession.RouteInvite {
		return f.post(route, mobilesession.InviteLookupRequest{Assertion: assertion, Endpoint: mobileE2EEndpoint, Nonce: nonce})
	}
	return f.post(route, mobilesession.PairRequest{
		Assertion: assertion, Endpoint: mobileE2EEndpoint, Nonce: nonce, DevicePublicKey: e2eDeviceKey(f.t),
	})
}

// wantCode holds an answer to one code, "" being success.
func wantCode(t *testing.T, w *httptest.ResponseRecorder, want mobilesession.Code) {
	t.Helper()
	if want == "" {
		if w.Code != http.StatusOK {
			t.Fatalf("answered %d, want 200: %s", w.Code, w.Body)
		}
		return
	}
	if got := e2eErrorCode(t, w); w.Code != mobileRefusalStatus || got != want {
		t.Fatalf("answered %d %q, want %d %q", w.Code, got, mobileRefusalStatus, want)
	}
}

// grant makes the roster, and not the implicit admins, what admits the fixture's
// address. An empty role is a roster that no longer names it.
func (f *mobileE2EFixture) grant(role string) {
	user := "user:" + mobileE2EEmail
	if role == "" {
		user, role = "user:somebody-else@e2e.test", "admin"
	}
	f.db.Set(access.PathNode, map[string]any{"grants": []any{map[string]any{"user": user, "role": role, "scope": "project"}}})
}

func newRosterE2E(t *testing.T, role string) *mobileE2EFixture {
	f := newMobileE2E(t)
	f.implicit = nil
	f.grant(role)
	f.server = f.buildServer()
	return f
}

func anotherAccount(c *mobilesession.Claims) { c.Email, c.Subject = "other@e2e.test", "e2e-subject-2" }
func unverified(c *mobilesession.Claims)     { c.EmailVerified = false }

// TestMobileInviteEveryStateForEveryAccount is R4's order, R6 and R7 on both
// routes: what each account is told of an invitation in each state, that a
// refusal changes nothing on record, and that it leaves one audit line and the
// nonce in none of what it wrote.
func TestMobileInviteEveryStateForEveryAccount(t *testing.T) {
	const (
		usable       = mobilesession.Code("")
		notAMember   = mobilesession.CodeNotAMember
		wrongAccount = mobilesession.CodeInviteWrongAccount
	)
	hour := time.Hour
	for name, c := range map[string]struct {
		slot         mobilesession.InviteSlot
		life         time.Duration
		used, strict bool
		absent       bool
		right, wrong mobilesession.Code
	}{
		"usable link":                {slot: adminSlot, life: hour, right: usable, wrong: wrongAccount},
		"usable link, strict":        {slot: adminSlot, life: hour, strict: true, right: usable, wrong: wrongAccount},
		"usable self code":           {slot: selfSlot, life: hour, right: usable, wrong: wrongAccount},
		"self code, strict":          {slot: selfSlot, life: hour, strict: true, right: mobilesession.CodeStrictNeedsAdmin, wrong: wrongAccount},
		"used":                       {slot: adminSlot, life: hour, used: true, right: mobilesession.CodeInviteUsed, wrong: wrongAccount},
		"used, then expired":         {slot: adminSlot, life: -hour, used: true, right: mobilesession.CodeInviteUsed, wrong: wrongAccount},
		"expired":                    {slot: adminSlot, life: -hour, right: mobilesession.CodeInviteExpired, wrong: wrongAccount},
		"expired self code, strict":  {slot: selfSlot, life: -hour, strict: true, right: mobilesession.CodeInviteExpired, wrong: wrongAccount},
		"cancelled or never written": {slot: adminSlot, life: hour, absent: true, right: mobilesession.CodeInviteVoid, wrong: mobilesession.CodeInviteVoid},
	} {
		for _, route := range []string{mobilesession.RouteInvite, mobilesession.RoutePair} {
			purpose := map[string]string{mobilesession.RouteInvite: PurposeMobileInvite, mobilesession.RoutePair: PurposeMobilePair}[route]
			t.Run(name+" "+route, func(t *testing.T) {
				f := newMobileE2E(t)
				f.publishPolicy(c.strict)
				nonce := f.publishInviteIn(c.slot, f.now().Add(c.life))
				path := invitePath(t, c.slot)
				if c.used {
					f.db.Set(path+"/used_by", "an-earlier-attempt")
				}
				if c.absent {
					f.db.Set(path, nil)
				}
				before := f.db.Value(path)
				for _, who := range []struct {
					name   string
					mutate []func(*mobilesession.Claims)
					want   mobilesession.Code
				}{
					{"the invited address, unverified", []func(*mobilesession.Claims){unverified}, notAMember},
					{"another address, unverified", []func(*mobilesession.Claims){anotherAccount, unverified}, notAMember},
					{"another account", []func(*mobilesession.Claims){anotherAccount}, c.wrong},
					{"the invited account", nil, c.right},
				} {
					f.audit.Reset()
					w := f.present(route, nonce, who.mutate...)
					if t.Run(who.name, func(t *testing.T) { wantCode(t, w, who.want) }); t.Failed() {
						return
					}
					lines := auditLines(t, f.audit)
					status := ReasonNotAdmitted
					if who.want == "" {
						status = StatusOK
					}
					if len(lines) != 1 || lines[0]["purpose"] != purpose || lines[0]["status"] != status {
						t.Errorf("%s left the audit lines %v, want one %s %s", who.name, lines, purpose, status)
					}
					for what, text := range map[string]string{"answer": w.Body.String(), "audit line": f.audit.String(), "log": f.logs.String()} {
						if strings.Contains(text, nonce) {
							t.Errorf("%s: the %s carries the nonce", who.name, what)
						}
					}
					paired := route == mobilesession.RoutePair && who.want == ""
					if !paired && !reflect.DeepEqual(f.db.Value(path), before) {
						t.Errorf("%s changed the invitation to %v", who.name, f.db.Value(path))
					}
					if got := f.deviceCount(); (got == 1) != paired {
						t.Errorf("%s left %d devices", who.name, got)
					}
				}
			})
		}
	}
}

// TestMobileInviteExpiresAtItsOwnMoment is both sides of the two lifetimes (R2).
func TestMobileInviteExpiresAtItsOwnMoment(t *testing.T) {
	for _, life := range []time.Duration{mobilesession.InviteLinkLifetime, mobilesession.InviteLifetime} {
		for _, route := range []string{mobilesession.RouteInvite, mobilesession.RoutePair} {
			f := newMobileE2E(t)
			issued := time.Now().UTC().Truncate(time.Second)
			nonce := f.publishInviteIn(adminSlot, issued.Add(life))
			f.server.now = func() time.Time { return issued.Add(life) }
			wantCode(t, f.present(route, nonce), mobilesession.CodeInviteExpired)
			f.server.now = func() time.Time { return issued.Add(life - time.Second) }
			wantCode(t, f.present(route, nonce), "")
		}
	}
}

// TestMobileInviteLookupThenPair: the lookup answers the project, the role and
// the expiry and leaves the invitation usable, and its assertion does not pair.
func TestMobileInviteLookupThenPair(t *testing.T) {
	f := newMobileE2E(t)
	expires := f.now().Add(mobilesession.InviteLinkLifetime).UTC().Truncate(time.Second)
	nonce := f.publishInviteIn(adminSlot, expires)
	assertion := f.assertionFor(mobileE2ESignKID, mobileE2EEndpoint, nonce)
	w := f.post(mobilesession.RouteInvite, mobilesession.InviteLookupRequest{Assertion: assertion, Endpoint: mobileE2EEndpoint, Nonce: nonce})
	wantCode(t, w, "")
	var got mobilesession.InviteLookupResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if want := (mobilesession.InviteLookupResponse{ProjectID: mobileE2EProjectID, Role: access.RoleAdmin, ExpiresAt: expires}); got != want {
		t.Fatalf("the lookup answered %+v, want %+v", got, want)
	}
	wantCode(t, f.post(mobilesession.RoutePair, mobilesession.PairRequest{
		Assertion: assertion, Endpoint: mobileE2EEndpoint, Nonce: nonce, DevicePublicKey: e2eDeviceKey(t),
	}), mobilesession.CodeNotAMember)
	wantCode(t, f.present(mobilesession.RoutePair, nonce), "")
	wantCode(t, f.present(mobilesession.RouteInvite, nonce), mobilesession.CodeInviteUsed)
}

// TestMobileInviteLookupIsRefusedWithoutAConsumerKey: a project that could not
// finish a pairing offers none.
func TestMobileInviteLookupIsRefusedWithoutAConsumerKey(t *testing.T) {
	f := newMobileE2E(t)
	f.db.Set(mobileConsumerKeyPath, nil)
	nonce := f.publishInvite()
	for _, route := range []string{mobilesession.RouteInvite, mobilesession.RoutePair} {
		wantCode(t, f.present(route, nonce), mobilesession.CodeNotAMember)
	}
	if f.usedBy(adminSlot) != "" {
		t.Fatal("a pairing that could not finish used the invitation")
	}
}

// TestMobilePairTwoPhonesAtOnce: both phones read the invitation unused and both
// try to mark it; one gets a session and the other invite_used (R5).
func TestMobilePairTwoPhonesAtOnce(t *testing.T) {
	f := newMobileE2E(t)
	nonce := f.publishInvite()
	var ready sync.WaitGroup
	ready.Add(2)
	f.hook.before = func(path string, _ any) error {
		if path == invitePath(t, adminSlot) {
			ready.Done()
			ready.Wait()
		}
		return nil
	}
	answers := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		req := mobilesession.PairRequest{
			Assertion: f.assertionFor(mobileE2ESignKID, mobileE2EEndpoint, nonce), Endpoint: mobileE2EEndpoint,
			Nonce: nonce, DevicePublicKey: e2eDeviceKey(t),
		}
		go func() { answers <- f.post(mobilesession.RoutePair, req) }()
	}
	won, lost := <-answers, <-answers
	if won.Code != http.StatusOK {
		won, lost = lost, won
	}
	wantCode(t, won, "")
	wantCode(t, lost, mobilesession.CodeInviteUsed)
	if n := f.deviceCount(); n != 1 {
		t.Fatalf("%d devices, want one", n)
	}
	if devices, _ := f.db.Value(rules.PathDevices).(map[string]any); devices[f.usedBy(adminSlot)] == nil {
		t.Fatalf("the invitation is marked %q, which is not the device it paired", f.usedBy(adminSlot))
	}
}

// TestMobilePairPutsTheInvitationBack: a failure after the mark leaves no device
// and a usable invitation, with every field somebody else wrote on it.
func TestMobilePairPutsTheInvitationBack(t *testing.T) {
	f := newMobileE2E(t)
	nonce := f.publishInvite()
	path := invitePath(t, adminSlot)
	f.db.Set(path+"/a_later_field", true)
	before := f.db.Value(path)
	fail := true
	f.hook.before = func(p string, v any) error {
		if node, ok := v.(map[string]any); ok && p == rules.PathDevices && fail {
			for _, device := range node {
				if device != nil {
					fail = false
					if f.usedBy(adminSlot) == "" {
						t.Error("the device was being written before the invitation was marked")
					}
					return errors.New("the write never left")
				}
			}
		}
		return nil
	}
	wantCode(t, f.present(mobilesession.RoutePair, nonce), mobilesession.CodeNotAMember)
	if got := f.db.Value(path); !reflect.DeepEqual(got, before) {
		t.Fatalf("the invitation is %v, want %v again", got, before)
	}
	if n := f.deviceCount(); n != 0 {
		t.Fatalf("a failed pairing left %d devices", n)
	}
	wantCode(t, f.present(mobilesession.RoutePair, nonce), "")
	if node, _ := f.db.Value(path).(map[string]any); node["a_later_field"] != true {
		t.Fatalf("the mark dropped a field it does not know: %v", node)
	}
}

// TestMobilePairPutsTheInvitationBackAfterThePhoneHungUp: the undo does not run
// on the request the phone abandoned.
func TestMobilePairPutsTheInvitationBackAfterThePhoneHungUp(t *testing.T) {
	f := newMobileE2E(t)
	nonce := f.publishInvite()
	ctx, hangUp := context.WithCancel(context.Background())
	defer hangUp()
	f.hook.after = func(path string, _ any) error {
		if path == rules.PathDevices {
			hangUp()
		}
		return nil
	}
	body, err := json.Marshal(mobilesession.PairRequest{
		Assertion: f.assertionFor(mobileE2ESignKID, mobileE2EEndpoint, nonce), Endpoint: mobileE2EEndpoint,
		Nonce: nonce, DevicePublicKey: e2eDeviceKey(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	f.server.ServeHTTP(w, httptest.NewRequest(http.MethodPost, mobilesession.RoutePair, bytes.NewReader(body)).WithContext(ctx))
	if w.Code == http.StatusOK || f.usedBy(adminSlot) != "" || f.deviceCount() != 0 {
		t.Fatalf("answered %d, marked %q, %d devices; want a refusal that left nothing", w.Code, f.usedBy(adminSlot), f.deviceCount())
	}
}

// TestMobilePairPutsBackOnlyItsOwnMark: an invitation cancelled, replaced or
// marked by another attempt while a pairing was failing is left as it is (R5).
func TestMobilePairPutsBackOnlyItsOwnMark(t *testing.T) {
	replacement := map[string]any{
		"v": mobilesession.InviteVersion, "email": mobileE2EEmail,
		"nonce_hash": mobilesession.InviteNonceHash("another-nonce"), "expires_at": "2100-01-01T00:00:00Z",
	}
	for name, change := range map[string]func(f *mobileE2EFixture, path string){
		"cancelled":        func(f *mobileE2EFixture, path string) { f.db.Set(path, nil) },
		"replaced":         func(f *mobileE2EFixture, path string) { f.db.Set(path, replacement) },
		"another's mark":   func(f *mobileE2EFixture, path string) { f.db.Set(path+"/used_by", "another-attempt") },
		"already put back": func(f *mobileE2EFixture, path string) { f.db.Set(path+"/used_by", nil) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newMobileE2E(t)
			nonce := f.publishInvite()
			path := invitePath(t, adminSlot)
			var after any
			f.hook.after = func(p string, _ any) error {
				if p == rules.PathDevices && after == nil {
					change(f, path)
					after = []any{f.db.Value(path)}
					return errors.New("the answer was lost")
				}
				return nil
			}
			wantCode(t, f.present(mobilesession.RoutePair, nonce), mobilesession.CodeNotAMember)
			if got := []any{f.db.Value(path)}; !reflect.DeepEqual(got, after) {
				t.Fatalf("the undo turned %v into %v", after, got)
			}
			if f.deviceCount() != 0 {
				t.Fatal("the device of a failed pairing is still there")
			}
		})
	}
}

// TestMobilePairAmbiguousMark: a mark whose answer was lost is settled by reading
// the node, whether it landed or not, and one that never lands uses nothing up.
func TestMobilePairAmbiguousMark(t *testing.T) {
	lost := errors.New("the connection was reset")
	once := func(path string) func(string, any) error {
		done := false
		return func(p string, _ any) error {
			if p != path || done {
				return nil
			}
			done = true
			return lost
		}
	}
	t.Run("it landed", func(t *testing.T) {
		f := newMobileE2E(t)
		nonce := f.publishInvite()
		f.hook.after = once(invitePath(t, adminSlot))
		wantCode(t, f.present(mobilesession.RoutePair, nonce), "")
		if f.usedBy(adminSlot) == "" || f.deviceCount() != 1 {
			t.Fatal("the pairing did not keep its own mark")
		}
	})
	t.Run("it did not land", func(t *testing.T) {
		f := newMobileE2E(t)
		nonce := f.publishInvite()
		f.hook.before = once(invitePath(t, adminSlot))
		wantCode(t, f.present(mobilesession.RoutePair, nonce), "")
		if f.usedBy(adminSlot) == "" {
			t.Fatal("a phone paired and the invitation is still unused")
		}
	})
	t.Run("it never lands", func(t *testing.T) {
		f := newMobileE2E(t)
		nonce := f.publishInvite()
		f.hook.before = func(p string, _ any) error {
			if p == invitePath(t, adminSlot) {
				return lost
			}
			return nil
		}
		wantCode(t, f.present(mobilesession.RoutePair, nonce), mobilesession.CodeNotAMember)
		if f.usedBy(adminSlot) != "" || f.deviceCount() != 0 {
			t.Fatal("a pairing that could not mark the invitation left something behind")
		}
	})
	t.Run("the last try landed and nobody heard", func(t *testing.T) {
		f := newMobileE2E(t)
		nonce := f.publishInvite()
		tries := 0
		f.hook.before = func(p string, _ any) error {
			if p != invitePath(t, adminSlot) {
				return nil
			}
			if tries++; tries < creds.DefaultAttempts {
				return lost
			}
			return nil
		}
		f.hook.after = func(p string, _ any) error {
			if p == invitePath(t, adminSlot) && tries == creds.DefaultAttempts {
				return lost
			}
			return nil
		}
		wantCode(t, f.present(mobilesession.RoutePair, nonce), mobilesession.CodeNotAMember)
		if tries <= creds.DefaultAttempts || f.usedBy(adminSlot) != "" {
			t.Fatalf("after %d writes the invitation is marked %q, want it put back", tries, f.usedBy(adminSlot))
		}
	})
}

// TestMobilePairJudgesAgainAtTheMark: what changed between the checks and the
// mark decides, so a cancelled or replaced invitation pairs nobody.
func TestMobilePairJudgesAgainAtTheMark(t *testing.T) {
	for want, change := range map[mobilesession.Code]func(f *mobileE2EFixture, path string){
		mobilesession.CodeInviteVoid:    func(f *mobileE2EFixture, _ string) { f.publishInvite() },
		mobilesession.CodeInviteUsed:    func(f *mobileE2EFixture, path string) { f.db.Set(path+"/used_by", "another-attempt") },
		mobilesession.CodeInviteExpired: func(f *mobileE2EFixture, path string) { f.db.Set(path+"/expires_at", "2001-01-01T00:00:00Z") },
	} {
		f := newMobileE2E(t)
		nonce := f.publishInvite()
		path := invitePath(t, adminSlot)
		f.hook.before = func(p string, _ any) error {
			if p == path && f.usedBy(adminSlot) == "" {
				change(f, path)
			}
			return nil
		}
		wantCode(t, f.present(mobilesession.RoutePair, nonce), want)
		if f.deviceCount() != 0 {
			t.Fatalf("%s: a phone paired", want)
		}
	}
}

// TestMobilePairTakesTheRostersRoleNow: the invitation carries no role, so a role
// changed after it was issued, or after it was looked up, is the one that counts.
func TestMobilePairTakesTheRostersRoleNow(t *testing.T) {
	f := newRosterE2E(t, "operator")
	nonce := f.publishInvite()
	f.grant("admin")
	var looked mobilesession.InviteLookupResponse
	w := f.present(mobilesession.RouteInvite, nonce)
	wantCode(t, w, "")
	if err := json.Unmarshal(w.Body.Bytes(), &looked); err != nil || looked.Role != access.RoleAdmin {
		t.Fatalf("the lookup answered role %q (%v), want admin", looked.Role, err)
	}
	f.grant("viewer")
	var session mobilesession.SessionResponse
	w = f.present(mobilesession.RoutePair, nonce)
	wantCode(t, w, "")
	if err := json.Unmarshal(w.Body.Bytes(), &session); err != nil || session.Role != access.RoleViewer {
		t.Fatalf("the pairing answered role %q (%v), want viewer", session.Role, err)
	}
}

// TestMobilePairAfterThePersonWasRemoved: no grant pairs nothing, on either
// route, and does not use the invitation up.
func TestMobilePairAfterThePersonWasRemoved(t *testing.T) {
	f := newRosterE2E(t, "operator")
	nonce := f.publishInvite()
	f.grant("")
	for _, route := range []string{mobilesession.RouteInvite, mobilesession.RoutePair} {
		wantCode(t, f.present(route, nonce), mobilesession.CodeNotAMember)
	}
	if f.usedBy(adminSlot) != "" || f.deviceCount() != 0 {
		t.Fatal("a person off the roster used an invitation or paired a phone")
	}
}

// TestMobilePairWhileThePersonIsBeingRemoved: a removal that lands after the
// first roster read leaves no phone, no refresh family and no invitation (R9).
func TestMobilePairWhileThePersonIsBeingRemoved(t *testing.T) {
	f := newRosterE2E(t, "operator")
	nonce := f.publishInvite()
	removed := false
	f.hook.before = func(path string, _ any) error {
		if path == rules.PathDevices && !removed {
			removed = true
			f.grant("")
			f.db.Set(invitePath(t, adminSlot), nil)
		}
		return nil
	}
	wantCode(t, f.present(mobilesession.RoutePair, nonce), mobilesession.CodeNotAMember)
	if !removed {
		t.Fatal("the removal never ran")
	}
	for _, path := range []string{rules.PathDevices, mobilesession.RefreshRoot, mobilesession.InviteRoot, mobileMemberRoot} {
		if v := f.db.Value(path); v != nil {
			t.Errorf("%s survived the removal: %v", path, v)
		}
	}
}

// TestMobilePairWhileTheRoleChanges: a role changed after the first roster read is
// the one written, minted and answered.
func TestMobilePairWhileTheRoleChanges(t *testing.T) {
	f := newRosterE2E(t, "admin")
	nonce := f.publishInvite()
	f.hook.before = func(path string, _ any) error {
		if path == rules.PathDevices {
			f.grant("viewer")
		}
		return nil
	}
	session := decodeAnswer[mobilesession.SessionResponse](t, f.present(mobilesession.RoutePair, nonce))
	nodes, _ := json.Marshal(f.db.Value(rules.PathDevices))
	if session.Role != access.RoleViewer || !strings.Contains(string(nodes), `"role":"viewer"`) {
		t.Fatalf("answered role %q over the nodes %s, want viewer in both", session.Role, nodes)
	}
}

// TestMobilePairWhileStrictModeIsTurnedOn: a person's own code pairs nothing once
// the project is strict, and an admin's invitation still does.
func TestMobilePairWhileStrictModeIsTurnedOn(t *testing.T) {
	for slot, want := range map[mobilesession.InviteSlot]mobilesession.Code{
		selfSlot: mobilesession.CodeStrictNeedsAdmin, adminSlot: "",
	} {
		f := newMobileE2E(t)
		nonce := f.publishInviteIn(slot, f.now().Add(time.Minute))
		f.hook.before = func(path string, _ any) error {
			if path == invitePath(t, slot) && f.usedBy(slot) == "" {
				f.publishPolicy(true)
			}
			return nil
		}
		wantCode(t, f.present(mobilesession.RoutePair, nonce), want)
		if want != "" && (f.deviceCount() != 0 || f.db.Value(mobilesession.RefreshRoot) != nil) {
			t.Fatal("the refused pairing left a phone")
		}
	}
}

// TestMobilePairLeavesNoFamilyWhenItsAnswerIsLost: a family whose write landed and
// whose answer was lost goes with the pairing that failed over it.
func TestMobilePairLeavesNoFamilyWhenItsAnswerIsLost(t *testing.T) {
	f := newMobileE2E(t)
	nonce := f.publishInvite()
	f.hook.after = func(path string, v any) error {
		if strings.HasPrefix(path, mobilesession.RefreshRoot+"/") && v != nil {
			return errors.New("the answer was lost")
		}
		return nil
	}
	wantCode(t, f.present(mobilesession.RoutePair, nonce), mobilesession.CodeNotAMember)
	for _, path := range []string{rules.PathDevices, mobilesession.RefreshRoot} {
		if v := f.db.Value(path); v != nil {
			t.Errorf("%s survived: %v", path, v)
		}
	}
	if f.db.Value(mobileMemberRoot) == nil {
		t.Error("a person still on the roster lost their member record, which their other phones restore by")
	}
}

// TestMobileBodyIsBounded: the two routes anyone can call read no more than a
// call of theirs can be.
func TestMobileBodyIsBounded(t *testing.T) {
	f := newMobileE2E(t)
	for _, route := range []string{mobilesession.RoutePair, mobilesession.RouteInvite} {
		body := &countedReader{Reader: strings.NewReader(`{"assertion":"` + strings.Repeat("a", 1<<20) + `"}`)}
		w := httptest.NewRecorder()
		f.server.ServeHTTP(w, httptest.NewRequest(http.MethodPost, route, body))
		wantCode(t, w, mobilesession.CodeNotAMember)
		if body.n > 2*maxMobileRestoreBytes {
			t.Errorf("%s read %d bytes", route, body.n)
		}
	}
}

type countedReader struct {
	io.Reader
	n int
}

func (r *countedReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.n += n
	return n, err
}

// tryRestore is one whole restore, whatever it answers.
func (f *mobileE2EFixture) tryRestore() *httptest.ResponseRecorder {
	challenge := f.challenge()
	return f.post(mobilesession.RouteRestore, mobilesession.RestoreRequest{
		Assertion: f.assertionFor(mobileE2ESignKID, mobileE2EEndpoint, challenge), Challenge: challenge, DevicePublicKey: e2eDeviceKey(f.t),
	})
}

// TestMobilePairOpensRestoreAgain: after an admin's disconnect no phone of the
// person restores until one pairs, and a disconnect made while it pairs stands.
func TestMobilePairOpensRestoreAgain(t *testing.T) {
	path, err := mobilesession.RestoreClosedPath(strings.ToUpper(mobileE2EEmail))
	if err != nil {
		t.Fatal(err)
	}
	for _, again := range []bool{false, true} {
		f := newMobileE2E(t)
		kept, _, priv := f.pair()
		disconnect := func(at int64) { f.db.Set(path, mobilesession.RestoreClosed{At: time.Unix(at, 0)}) }
		disconnect(1)
		wantCode(t, f.tryRestore(), mobilesession.CodeRestoreNeedsCode)
		wantCode(t, f.post(mobilesession.RouteRefresh, mobilesession.RefreshRequest{
			RefreshToken: kept.RefreshToken, Signature: signature(priv, mobilesession.PurposeRefresh, kept.RefreshToken),
		}), "")

		if again {
			f.hook.before = func(p string, _ any) error {
				if p == rules.PathDevices {
					disconnect(2)
				}
				return nil
			}
		}
		f.pair()
		want := mobilesession.Code("")
		if again {
			want = mobilesession.CodeRestoreNeedsCode
		}
		wantCode(t, f.tryRestore(), want)
	}
}

// TestMobileRestoreWhileTheRosterChanges: a removal that lands while a phone is being
// restored leaves no phone and no family, and a role changed then is the one written.
func TestMobileRestoreWhileTheRosterChanges(t *testing.T) {
	for role, want := range map[string]mobilesession.Code{"": mobilesession.CodeNotAMember, "viewer": ""} {
		f := newRosterE2E(t, "operator")
		session, _, priv := f.pair()
		wantCode(t, f.post(mobilesession.RouteRevokeSelf, mobilesession.RevokeSelfRequest{
			RefreshToken: session.RefreshToken, Signature: signature(priv, mobilesession.PurposeRevokeSelf, session.RefreshToken),
		}), "")
		f.hook.before = func(path string, v any) error {
			if strings.HasPrefix(path, mobilesession.RefreshRoot+"/") && v != nil {
				f.grant(role)
			}
			return nil
		}
		f.audit.Reset()
		w := f.tryRestore()
		wantCode(t, w, want)
		if lines := auditLines(t, f.audit); len(lines) != 1 {
			t.Errorf("%d audit lines, want one: %v", len(lines), lines)
		}
		nodes, _ := json.Marshal(f.db.Value(rules.PathDevices))
		if want != "" {
			if f.deviceCount() != 0 || f.db.Value(mobilesession.RefreshRoot) != nil {
				t.Errorf("a person removed mid-restore kept a phone: %s", nodes)
			}
			continue
		}
		if got := decodeAnswer[mobilesession.SessionResponse](t, w); got.Role != access.RoleViewer || !strings.Contains(string(nodes), `"role":"viewer"`) {
			t.Errorf("answered role %q over the nodes %s, want viewer in both", got.Role, nodes)
		}
	}
}

// TestMobileSignOutLeavesRestoreOpen: a person who signs their own phone out may
// restore it.
func TestMobileSignOutLeavesRestoreOpen(t *testing.T) {
	f := newMobileE2E(t)
	session, _, priv := f.pair()
	wantCode(t, f.post(mobilesession.RouteRevokeSelf, mobilesession.RevokeSelfRequest{
		RefreshToken: session.RefreshToken, Signature: signature(priv, mobilesession.PurposeRevokeSelf, session.RefreshToken),
	}), "")
	wantCode(t, f.tryRestore(), "")
}

// TestMobileOwnerUnderTwoSpellings: an owner the machine lists and a grant spells
// otherwise is one person, an admin, under the grant's spelling.
func TestMobileOwnerUnderTwoSpellings(t *testing.T) {
	f := newMobileE2E(t)
	f.rosterSpells("Owner@e2e.test")
	session, _, _ := f.pair()
	nodes, _ := json.Marshal(f.db.Value(rules.PathDevices))
	if session.Role != access.RoleAdmin || !strings.Contains(string(nodes), "Owner@e2e.test") {
		t.Fatalf("paired as %q over %s", session.Role, nodes)
	}
}

// TestMobilePairRetiresThePriorDevice: the phone a pairing names goes, session and
// all, and only for a token this project's Firebase issued to a phone of the same
// person.
func TestMobilePairRetiresThePriorDevice(t *testing.T) {
	const gone = "m~AAAAAAAAAAAAAAAAAAAAAA"
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		claims  func(map[string]any)
		set     func(f *mobileE2EFixture, uid string)
		key     *rsa.PrivateKey
		slot    mobilesession.InviteSlot
		status  string
		retired bool
	}{
		"signed with another key": {key: otherKey, status: ReasonNotAdmitted},
		"strict mode turned on while it pairs": {slot: selfSlot, set: func(f *mobileE2EFixture, _ string) {
			f.hook.before = func(path string, _ any) error {
				if strings.HasPrefix(path, mobilesession.RefreshRoot+"/") {
					f.publishPolicy(true)
				}
				return nil
			}
		}, status: ReasonNotAdmitted},
		"its own phone":           {status: StatusOK, retired: true},
		"a phone already gone":    {claims: func(c map[string]any) { c["sub"], c["user_id"] = gone, gone }, status: StatusOK},
		"another project's token": {claims: claim("aud", "another-firebase"), status: ReasonNotAdmitted},
		"another issuer":          {claims: claim("iss", "https://issuer.e2e.test"), status: ReasonNotAdmitted},
		"an expired token":        {claims: claim("exp", time.Now().Add(-time.Minute).Unix()), status: ReasonNotAdmitted},
		"a token from the future": {claims: claim("iat", time.Now().Add(time.Hour).Unix()), status: ReasonNotAdmitted},
		"a run's token":           {claims: func(c map[string]any) { c["sub"], c["user_id"] = "r~x~y", "r~x~y" }, status: ReasonNotAdmitted},
		"two uids":                {claims: claim("user_id", gone), status: ReasonNotAdmitted},
		"another person's phone":  {set: func(f *mobileE2EFixture, uid string) { f.db.Set(rules.PathDevices+"/"+uid+"/email", "other@e2e.test") }, status: ReasonNotAdmitted},
		"Google's keys are away": {set: func(f *mobileE2EFixture, _ string) {
			f.googleKeys = errKeys{errors.New("no route")}
			f.server = f.buildServer()
		}, status: ErrorStateUnavailable},
		"a key Google does not own": {set: func(f *mobileE2EFixture, _ string) { f.googleKeys = staticKeys{}; f.server = f.buildServer() }, status: ReasonNotAdmitted},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMobileE2E(t)
			f.pair()
			var uid string
			for k := range f.db.Value(rules.PathDevices).(map[string]any) {
				uid = k
			}
			claims := map[string]any{
				"iss": firebaseIssuer(mobileE2EFirebase), "aud": mobileE2EFirebase, "sub": uid, "user_id": uid,
				"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
			}
			if c.claims != nil {
				c.claims(claims)
			}
			if c.set != nil {
				c.set(f, uid)
			}
			nonce := f.publishInviteIn(cmp.Or(c.slot, adminSlot), f.now().Add(time.Minute))
			f.audit.Reset()
			w := f.post(mobilesession.RoutePair, mobilesession.PairRequest{
				Assertion: f.assertionFor(mobileE2ESignKID, mobileE2EEndpoint, nonce), Endpoint: mobileE2EEndpoint, Nonce: nonce,
				DevicePublicKey: e2eDeviceKey(t), PriorDeviceIDToken: signJWT(t, cmp.Or(c.key, testKey()), testJobKid, claims),
			})
			if lines := auditLines(t, f.audit); len(lines) != 1 || auditField(lines[0], "status") != c.status {
				t.Fatalf("the audit lines are %v, want one %s: %s", lines, c.status, w.Body)
			}
			if (w.Code == http.StatusOK) != (c.status == StatusOK) {
				t.Errorf("answered %d", w.Code)
			}
			node, family := f.db.Value(rules.PathDevices+"/"+uid), f.db.Value(mobilesession.RefreshFamilyPath(uid))
			if (node == nil) != c.retired || (family == nil) != c.retired {
				t.Errorf("the prior phone's node is %v and family %v, want retired %v", node, family, c.retired)
			}
		})
	}
}

// TestMobileInviteOldAndUnreadableNodes: a node of the earlier version is no
// invitation wherever it sits, a node nobody asked for refuses nobody, and the
// one asked for is the service's own failure when it cannot be read.
func TestMobileInviteOldAndUnreadableNodes(t *testing.T) {
	f := newMobileE2E(t)
	old := e2eRandom(t, 16)
	key := strings.TrimSuffix(invitePath(t, adminSlot), "/"+string(adminSlot))
	v1 := map[string]any{
		"v": 1, "email": mobileE2EEmail, "role": "admin", "nonce": old, "accepted_providers": []string{"password"},
		"expires_at": f.now().Add(time.Hour).UTC().Format(time.RFC3339), "at": f.now().UTC().Format(time.RFC3339),
	}
	f.db.Set(key, v1)
	f.db.Set(invitePath(t, selfSlot), v1)
	f.db.Set(mobilesession.InviteRoot+"/not-an-object", "text")
	f.db.Set(mobilesession.InviteRoot+"/unreadable/admin", map[string]any{"v": "two", "nonce_hash": 7})
	for _, route := range []string{mobilesession.RouteInvite, mobilesession.RoutePair} {
		wantCode(t, f.present(route, old), mobilesession.CodeInviteVoid)
	}

	nonce := f.publishInvite()
	wantCode(t, f.present(mobilesession.RouteInvite, nonce), "")
	for name, broken := range map[string]map[string]any{
		"an expiry that is no time":      {"expires_at": "soon"},
		"an address that is not the key": {"email": "other@e2e.test"},
	} {
		nonce := f.publishInvite()
		for field, v := range broken {
			f.db.Set(invitePath(t, adminSlot)+"/"+field, v)
		}
		f.audit.Reset()
		if code := e2eErrorCode(t, f.present(mobilesession.RoutePair, nonce)); code != mobilesession.CodeNotAMember {
			t.Errorf("%s answered %q", name, code)
		}
		if lines := auditLines(t, f.audit); len(lines) != 1 || lines[0]["status"] != ErrorStateUnavailable {
			t.Errorf("%s left the audit lines %v, want one %s", name, lines, ErrorStateUnavailable)
		}
	}
}
