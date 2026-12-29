package credsvc

// The invitation's rules (pairing-rules.md, R1 to R9, R11 and R12) through the
// mounted routes, over mobile_e2e_test.go's installation: the real verifier,
// stores and policy on a fake database.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
		mobilesession.CodeInviteVoid:    func(f *mobileE2EFixture, path string) { f.db.Set(path, nil) },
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
	for _, path := range []string{rules.PathDevices, mobilesession.RefreshRoot, mobilesession.InviteRoot} {
		if v := f.db.Value(path); v != nil {
			t.Errorf("%s survived the removal: %v", path, v)
		}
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
