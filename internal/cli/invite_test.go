package cli

//fugaro:labels invite

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/computersession"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/mobilesession"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const inviteNew = "person-3@example.com"

// inviteRig is the pairing fixture with everything an invitation needs, run by
// its admin.
func inviteRig(t *testing.T) *pairFixture {
	t.Helper()
	f := newPairFixture(t, pairMe, pairInviteEndpoint)
	f.pairSeedConsumerKey(t)
	userRevokeMobileAs(t)
	return f
}

func inviteRun(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	noAgentSession(t)
	noTerminal(t)
	cmd := newInviteCmd()
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	return out.String(), errOut.String(), err
}

func inviteMust(t *testing.T, args ...string) string {
	t.Helper()
	out, errOut, err := inviteRun(t, args...)
	if err != nil {
		t.Fatalf("invite %v: %v\n%s%s", args, err, out, errOut)
	}
	return out
}

// inviteLinkIn reads the one link out of a command's output.
func inviteLinkIn(t *testing.T, out string) mobilesession.InviteLink {
	t.Helper()
	_, doc, ok := strings.Cut(out, mobilesession.InviteLinkBase+"#")
	if !ok || strings.Contains(doc, mobilesession.InviteLinkBase) {
		t.Fatalf("the output does not carry exactly one link:\n%s", out)
	}
	doc = strings.FieldsFunc(doc, func(r rune) bool { return strings.ContainsRune("\n\"'", r) })[0]
	raw, err := base64.RawURLEncoding.DecodeString(doc)
	if err != nil {
		t.Fatal(err)
	}
	var link mobilesession.InviteLink
	if err := json.Unmarshal(raw, &link); err != nil {
		t.Fatal(err)
	}
	return link
}

// inviteSlot is the admin's slot of one address as the database holds it.
func (f *pairFixture) inviteSlot(t *testing.T, email string) map[string]any {
	t.Helper()
	node, _ := f.db.Value(mobilesession.InvitePath(pairAddressKey(t, email), mobilesession.InviteSlotAdmin)).(map[string]any)
	return node
}

func inviteHas(t *testing.T, f *pairFixture, line string) bool {
	t.Helper()
	return containsLine(userNodeLines(t, f.db), line)
}

func TestInviteAddsThePersonAndPrintsTheLinkOnce(t *testing.T) {
	f := inviteRig(t)
	out := inviteMust(t, "Person-3@Example.com", "--role", "operator")

	link := inviteLinkIn(t, out)
	if link.Email != inviteNew || link.Endpoint != pairInviteEndpointURL || link.ProjectID != "aurora" || link.ConsumerKeyFingerprint == "" {
		t.Errorf("the link carries %+v", link)
	}
	if !inviteHas(t, f, "user:"+inviteNew+" (operator) at project") {
		t.Errorf("the roster holds %v", userNodeLines(t, f.db))
	}
	slot := f.inviteSlot(t, inviteNew)
	if slot["nonce_hash"] != mobilesession.InviteNonceHash(link.Nonce) || slot["added"] != true || slot["issued_by"] != pairMe {
		t.Errorf("the slot holds %v", slot)
	}
	if want := pairT0.Add(7 * 24 * time.Hour).Format(time.RFC3339); slot["expires_at"] != want {
		t.Errorf("the link expires at %v, want %s", slot["expires_at"], want)
	}
	whole, err := json.Marshal(f.db.Value(""))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(whole), link.Nonce) {
		t.Error("the database holds the nonce")
	}

	ls := inviteMust(t, "ls")
	for _, want := range []string{inviteNew, "operator", "2026-11-05T12:00:00Z", pairMe} {
		if !strings.Contains(ls, want) {
			t.Errorf("ls does not show %q:\n%s", want, ls)
		}
	}
	for _, out := range []string{ls, inviteMust(t, "ls", "--json")} {
		for _, secret := range []string{link.Nonce, mobilesession.InviteNonceHash(link.Nonce), mobilesession.InviteLinkBase} {
			if strings.Contains(out, secret) {
				t.Errorf("ls shows %q:\n%s", secret, out)
			}
		}
	}
}

func TestInviteAnExistingPersonKeepsTheirRole(t *testing.T) {
	f := inviteRig(t)
	if out := inviteMust(t, pairLauncher); !strings.Contains(out, "invited "+pairLauncher+" as operator") {
		t.Errorf("the output does not state the roster's role:\n%s", out)
	}
	if f.inviteSlot(t, pairLauncher)["added"] != nil {
		t.Error("the invitation claims it added a person who was there")
	}
	inviteMust(t, pairLauncher, "--role", "admin")
	if !inviteHas(t, f, "user:"+pairLauncher+" (admin) at project") {
		t.Errorf("the roster holds %v, want the role that was named", userNodeLines(t, f.db))
	}
	if f.inviteSlot(t, pairLauncher)["added"] != nil {
		t.Error("a role change reads as adding the person")
	}
}

// An address is one person whatever its case.
func TestInviteFoldsTheAddress(t *testing.T) {
	f := inviteRig(t)
	f.pairSeedGrants(t, pairGrant(t, pairMe, accesslib.RoleAdmin, "project"), pairGrant(t, "Alice@example.com", accesslib.RoleViewer, "project"))
	inviteMust(t, "alice@example.com")
	inviteMust(t, "ALICE@example.com", "--role", "operator")
	got := userNodeLines(t, f.db)
	if len(got) != 2 || !containsLine(got, "user:Alice@example.com (operator) at project") {
		t.Errorf("the roster holds %v, want Alice once with the new role", got)
	}
	// Her nodes are keyed by the roster's spelling, which is the one the service
	// uses, and a removal finds them whatever case it is asked in.
	if slot := f.inviteSlot(t, "Alice@example.com"); slot["email"] != "Alice@example.com" {
		t.Errorf("the slot under the roster's spelling holds %v", slot)
	}
	if out, _, err := userRevokeMobileRun(t, "user:alicE@example.com", "operator", "project"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, root := range []string{mobilesession.InviteRoot, pairMemberRoot} {
		if v := f.db.Value(root + "/" + pairAddressKey(t, "Alice@example.com")); v != nil {
			t.Errorf("%s still holds %v", root, v)
		}
	}
}

// The service admits neither spelling of an address the roster holds twice, so
// neither is invited.
func TestInviteRefusesAPersonOnTheRosterTwice(t *testing.T) {
	f := inviteRig(t)
	f.pairSeedGrants(t, pairGrant(t, pairMe, accesslib.RoleAdmin, "project"),
		pairGrant(t, "Alice@example.com", accesslib.RoleViewer, "project"), pairGrant(t, "alice@example.com", accesslib.RoleViewer, "project"))
	if _, _, err := inviteRun(t, "alice@example.com"); !errors.Is(err, accesslib.ErrAmbiguousMember) {
		t.Errorf("err = %v", err)
	}
	if code := pairRefusedCode(t, f, "--email", "alice@example.com"); code != pairRefusedInviteMember {
		t.Errorf("code = %q", code)
	}
	if f.db.Value(mobilesession.InviteRoot) != nil {
		t.Error("a refused invitation was written")
	}
}

func TestInviteAgainReplacesTheLink(t *testing.T) {
	f := inviteRig(t)
	self := mobilesession.InvitePath(pairAddressKey(t, inviteNew), mobilesession.InviteSlotSelf)
	first := inviteLinkIn(t, inviteMust(t, inviteNew, "--role", "viewer"))
	f.db.Set(self, map[string]any{"v": 2, "nonce_hash": "their-own"})

	out := inviteMust(t, inviteNew)
	second := inviteLinkIn(t, out)
	if !strings.Contains(out, inviteReplacedText) {
		t.Errorf("the output does not say the old link is dead:\n%s", out)
	}
	slot := f.inviteSlot(t, inviteNew)
	if first.Nonce == second.Nonce || slot["nonce_hash"] != mobilesession.InviteNonceHash(second.Nonce) {
		t.Error("the slot does not hold the new link")
	}
	if slot["added"] != true {
		t.Error("the replacement lost the record that inviting added the person")
	}
	if v, _ := f.db.Value(self).(map[string]any); v["nonce_hash"] != "their-own" {
		t.Error("the person's own code was touched")
	}
	// The 10-minute code shares the slot, and keeps the record too.
	if _, _, err := pairRun(t, "--email", inviteNew); err != nil {
		t.Fatal(err)
	}
	if f.inviteSlot(t, inviteNew)["added"] != true {
		t.Error("the code lost the record that inviting added the person")
	}
}

func TestInviteJSONCarriesTheLinkInOneField(t *testing.T) {
	inviteRig(t)
	out, errOut, err := inviteRun(t, inviteNew, "--role", "viewer", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc inviteDocument
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("stdout is not one document: %v\n%s", err, out)
	}
	if doc.Email != inviteNew || doc.Role != "viewer" || !doc.Added || doc.Replaced {
		t.Errorf("the document is %+v", doc)
	}
	link := inviteLinkIn(t, out)
	if strings.Contains(errOut, link.Nonce) || strings.Contains(errOut, mobilesession.InviteLinkBase) {
		t.Errorf("stderr carries the link:\n%s", errOut)
	}
}

// phonesOff is a service an update deployed on a project whose phones are off.
func (f *pairFixture) phonesOff() {
	f.db.Set(mobilesession.EnabledPath, false)
	f.db.Set(mobileDeploymentPath, map[string]any{"serving": true, "config": "project: aurora", "services": []any{credentialsServiceURL}})
}

// With phones off the link still signs in a computer. A service that knows no
// computers, and a code for a phone, are refused.
func TestInviteWithPhonesOff(t *testing.T) {
	f := inviteRig(t)
	f.phonesOff()
	out := inviteMust(t, inviteNew, "--role", "viewer")
	inviteLinkIn(t, out)
	if !strings.Contains(out, "it signs in one computer (phone access is off) as "+inviteNew) {
		t.Errorf("the output does not say what the link does:\n%s", out)
	}
	if code := pairRefusedCode(t, f, "--email", inviteNew); code != pairRefusedInviteMobileOff {
		t.Errorf("a phone's code: %q", code)
	}
	f.db.Set(mobileDeploymentPath, map[string]any{"serving": true})
	if _, _, err := inviteRun(t, inviteNew); err == nil || !strings.Contains(err.Error(), "is not running yet") {
		t.Errorf("a service with no computers: %v", err)
	}
}

// The link is the next step, so an invitation does not name the instructions, which
// would void it.
func TestInviteNamesNoOtherNextStep(t *testing.T) {
	signInOnboardRig(t)
	if out := inviteMust(t, inviteNew, "--role", "operator"); !strings.Contains(out, "is now an operator of aurora.\ninvited ") {
		t.Errorf("the output is:\n%s", out)
	}
}

// A link one of the two used still admits the other: it is listed and can be voided,
// which keeps the person, and a new link replaces it and forgets that it added them.
func TestInviteHalfUsed(t *testing.T) {
	for _, by := range []string{"used_by", "computer_used_by"} {
		t.Run(by, func(t *testing.T) {
			f := inviteRig(t)
			slot := mobilesession.InvitePath(pairAddressKey(t, inviteNew), mobilesession.InviteSlotAdmin)
			inviteMust(t, inviteNew, "--role", "viewer")
			f.db.Set(slot+"/"+by, "m~1")
			if out := inviteMust(t, "ls"); !strings.Contains(out, inviteNew) {
				t.Errorf("ls hides a link that still admits somebody:\n%s", out)
			}
			if out := inviteMust(t, inviteNew); !strings.Contains(out, inviteReplacedText) || f.inviteSlot(t, inviteNew)["added"] != nil {
				t.Errorf("a new link does not replace it:\n%s", out)
			}
			f.db.Set(slot+"/"+by, "m~1")
			f.db.Set(slot+"/added", true)
			if out := inviteMust(t, "cancel", inviteNew); !strings.Contains(out, "may have joined already") || !inviteHas(t, f, "user:"+inviteNew+" (viewer) at project") {
				t.Errorf("the person was removed:\n%s", out)
			}
			if f.db.Value(slot) != nil {
				t.Error("what is left of the link still works")
			}
		})
	}
}

// Whatever shows that a computer of theirs once joined keeps the person on the project
// when their link is cancelled.
func TestInviteCancelKeepsAPersonWhoseComputerJoined(t *testing.T) {
	member, err := computersession.MemberPath(inviteNew)
	if err != nil {
		t.Fatal(err)
	}
	closed, err := computersession.ClosedPath(inviteNew)
	if err != nil {
		t.Fatal(err)
	}
	for path, node := range map[string]any{
		member:                                 map[string]any{"sub": "1"},
		closed:                                 map[string]any{"at": "2026-12-31T00:00:00Z"},
		computersession.ComputersRoot + "/c~1": map[string]any{"email": strings.ToUpper(inviteNew)},
	} {
		f := inviteRig(t)
		inviteMust(t, inviteNew, "--role", "viewer")
		f.db.Set(path, node)
		if out := inviteMust(t, "cancel", inviteNew); !strings.Contains(out, "may have joined already") || !inviteHas(t, f, "user:"+inviteNew+" (viewer) at project") {
			t.Errorf("%s: the person was removed:\n%s", path, out)
		}
	}
}

// A refused invitation writes nothing at all: no grant, no record, no slot.
func TestInviteRefusalsWriteNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(*testing.T, *pairFixture)
		args  []string
		want  string
	}{
		"mobile off":         {func(_ *testing.T, f *pairFixture) { f.pairSeedMobile(false) }, []string{inviteNew, "--role", "viewer"}, "the mobile service of aurora is not running yet"},
		"no reply key":       {func(_ *testing.T, f *pairFixture) { f.db.Set(pairConsumerKeyPath, nil) }, []string{inviteNew, "--role", "viewer"}, "the mobile service of aurora is not running yet"},
		"on, no update yet":  {func(_ *testing.T, f *pairFixture) { f.db.Set(mobileDeploymentPath, map[string]any{"serving": false}) }, []string{inviteNew, "--role", "viewer"}, "the mobile service of aurora is not running yet"},
		"no policy":          {func(_ *testing.T, f *pairFixture) { f.db.Set(projectpolicy.PathShared(), nil) }, []string{inviteNew, "--role", "viewer"}, "run `fugaro project policy publish`"},
		"new with no role":   {nil, []string{inviteNew}, "add --role"},
		"unknown role":       {nil, []string{inviteNew, "--role", "owner"}, "must be one of"},
		"not an address":     {nil, []string{"nobody", "--role", "viewer"}, "nothing was written"},
		"caller is no admin": {func(t *testing.T, _ *pairFixture) { userPairAs(t, "user:"+pairLauncher) }, []string{inviteNew, "--role", "viewer"}, "only an admin"},
	} {
		t.Run(name, func(t *testing.T) {
			f := inviteRig(t)
			if tc.setup != nil {
				tc.setup(t, f)
			}
			before := userNodeLines(t, f.db)
			out, _, err := inviteRun(t, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if len(userNodeLines(t, f.db)) != len(before) || f.db.Value(mobilesession.InviteRoot) != nil || f.db.Value(pairMemberRoot) != nil {
				t.Error("a refused invitation wrote something")
			}
			if strings.Contains(out, mobilesession.InviteLinkBase) {
				t.Errorf("a refused invitation printed a link:\n%s", out)
			}
		})
	}
}

func TestInviteRefusesInAgentSession(t *testing.T) {
	f := inviteRig(t)
	for _, args := range [][]string{{inviteNew, "--role", "viewer"}, {"cancel", inviteNew}} {
		cmd := newInviteCmd()
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetIn(strings.NewReader(""))
		cmd.SetArgs(args)
		noAgentSession(t)
		t.Setenv("CLAUDECODE", "1")
		err := cmd.ExecuteContext(context.Background())
		if err == nil || !strings.Contains(err.Error(), selfCommand()+" invite "+strings.Join(args, " ")) {
			t.Errorf("invite %v in an agent session: %v", args, err)
		}
	}
	if f.db.Value(mobilesession.InviteRoot) != nil {
		t.Error("an agent session wrote an invitation")
	}
}

// The grant lands and the slot does not: the error says so, names both ways on,
// and carries nothing of the link.
func TestInviteSaysWhatAPartialFailureLeft(t *testing.T) {
	f := inviteRig(t)
	f.db.Deny(mobilesession.InviteRoot)
	out, _, err := inviteRun(t, inviteNew, "--role", "viewer")
	if err == nil {
		t.Fatal("the denied write passed")
	}
	for _, want := range []string{"is on the project as viewer but has no invitation", "invite " + inviteNew, "user revoke user:" + inviteNew + " --role viewer --scope project"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %q: %v", want, err)
		}
	}
	if strings.Contains(out+err.Error(), mobilesession.InviteLinkBase) || strings.Contains(err.Error(), "nonce") {
		t.Errorf("a link that was not written was shown:\n%s%v", out, err)
	}
}

func TestInviteLsShowsOnlyOpenInvitations(t *testing.T) {
	f := inviteRig(t)
	open := map[string]any{"v": 2, "email": pairLauncher, "nonce_hash": "h", "expires_at": pairT0.Add(time.Hour).Format(time.RFC3339)}
	with := func(email, field string, v any) {
		node := map[string]any{}
		for k, was := range open {
			node[k] = was
		}
		node["email"], node[field] = email, v
		f.db.Set(mobilesession.InvitePath(pairAddressKey(t, email), mobilesession.InviteSlotAdmin), node)
	}
	with(pairLauncher, "v", 2)
	spent := mobilesession.InvitePath(pairAddressKey(t, "used@example.com"), mobilesession.InviteSlotAdmin)
	with("used@example.com", "used_by", "m~A")
	f.db.Set(spent+"/computer_used_by", "c~A")
	with("expired@example.com", "expires_at", pairT0.Add(-time.Second).Format(time.RFC3339))
	with("newer@example.com", "v", 3)
	f.db.Set(mobilesession.InviteRoot+"/"+pairAddressKey(t, "older@example.com"), map[string]any{"v": 1, "email": "older@example.com"})

	var doc inviteListDocument
	if err := json.Unmarshal([]byte(inviteMust(t, "ls", "--json")), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Invitations) != 1 || doc.Invitations[0].Email != pairLauncher || doc.Invitations[0].Role != "operator" {
		t.Errorf("ls lists %+v, want the open one alone", doc.Invitations)
	}
	f.db.Set(mobilesession.InviteRoot, nil)
	if out := inviteMust(t, "ls"); !strings.Contains(out, "no open invitation") {
		t.Errorf("an empty list prints:\n%s", out)
	}
}

// Cancelling undoes only what inviting did.
func TestInviteCancel(t *testing.T) {
	member := pairMemberRoot + "/" + pairAddressKey(t, inviteNew)
	self := mobilesession.InvitePath(pairAddressKey(t, inviteNew), mobilesession.InviteSlotSelf)
	grant := "user:" + inviteNew + " (viewer) at project"
	for name, tc := range map[string]struct {
		after func(*testing.T, *pairFixture)
		stays bool
	}{
		"added and never paired": {nil, false},
		"added, then replaced":   {func(t *testing.T, _ *pairFixture) { inviteMust(t, inviteNew) }, false},
		"invited, with a code of their own": {func(_ *testing.T, f *pairFixture) {
			f.db.Set(member, map[string]any{"v": 1, "email": inviteNew})
			f.db.Set(self, map[string]any{"v": 2})
		}, false},
		// Their phone was disconnected and their code replaced: the sign-in on the
		// record is all that is left of it.
		"paired with a code of their own since replaced": {func(_ *testing.T, f *pairFixture) {
			f.db.Set(self, map[string]any{"v": 2})
			f.db.Set(member, map[string]any{"v": 1, "email": inviteNew, "provider": "google.com", "sub": "subject-for-tests"})
		}, true},
		"a paired phone": {func(_ *testing.T, f *pairFixture) {
			f.pairSeedDeviceFor(pairDevC, "phone-c", strings.ToUpper(inviteNew), "viewer")
		}, true},
		"a used code of their own": {func(_ *testing.T, f *pairFixture) {
			f.db.Set(self, map[string]any{"v": 2, "used_by": "m~A"})
		}, true},
		"an unreadable code of their own": {func(_ *testing.T, f *pairFixture) {
			f.db.Set(self, map[string]any{"v": 3})
		}, true},
		"a device with no readable address": {func(_ *testing.T, f *pairFixture) {
			f.db.Set(rules.PathDevices+"/"+pairDevC, map[string]any{"name": "phone-c"})
		}, true},
		// The phone was revoked since, so the used mark was the only proof.
		"paired with a link since replaced": {func(t *testing.T, f *pairFixture) {
			f.db.Set(mobilesession.InvitePath(pairAddressKey(t, inviteNew), mobilesession.InviteSlotAdmin)+"/used_by", "m~A")
			inviteMust(t, inviteNew)
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := inviteRig(t)
			inviteMust(t, inviteNew, "--role", "viewer")
			if tc.after != nil {
				tc.after(t, f)
			}
			out := inviteMust(t, "cancel", strings.ToUpper(inviteNew))
			if !strings.Contains(out, "the invitation of "+inviteNew+" no longer works") {
				t.Errorf("the output does not say the link is void:\n%s", out)
			}
			if f.inviteSlot(t, inviteNew) != nil {
				t.Error("the slot survived the cancel")
			}
			if got := inviteHas(t, f, grant); got != tc.stays {
				t.Errorf("on the roster = %v, want %v:\n%s", got, tc.stays, out)
			}
			if gone := f.db.Value(member) == nil; gone == tc.stays {
				t.Errorf("the member record gone = %v, want %v", gone, !tc.stays)
			}
		})
	}
}

func TestInviteCancelKeepsAPersonItDidNotAdd(t *testing.T) {
	f := inviteRig(t)
	inviteMust(t, pairLauncher)
	inviteMust(t, "cancel", pairLauncher)
	if !inviteHas(t, f, "user:"+pairLauncher+" (operator) at project") {
		t.Error("cancelling removed a person who was there before the invitation")
	}
}

func TestInviteCancelRefusesWhatIsNotThere(t *testing.T) {
	f := inviteRig(t)
	if _, _, err := inviteRun(t, "cancel", inviteNew); err == nil || !strings.Contains(err.Error(), "has no invitation") {
		t.Errorf("cancelling nothing: %v", err)
	}
	inviteMust(t, inviteNew, "--role", "viewer")
	f.db.Set(mobilesession.InvitePath(pairAddressKey(t, inviteNew), mobilesession.InviteSlotAdmin)+"/used_by", "m~A")
	f.db.Set(mobilesession.InvitePath(pairAddressKey(t, inviteNew), mobilesession.InviteSlotAdmin)+"/computer_used_by", "c~A")
	if _, _, err := inviteRun(t, "cancel", inviteNew); err == nil || !strings.Contains(err.Error(), "already used it") {
		t.Errorf("cancelling a used invitation: %v", err)
	}
	if !inviteHas(t, f, "user:"+inviteNew+" (viewer) at project") || f.inviteSlot(t, inviteNew) == nil {
		t.Error("a refused cancel changed something")
	}
}

// The link is void and the removal is not done: the error says both.
func TestInviteCancelSaysWhatAPartialFailureLeft(t *testing.T) {
	f := inviteRig(t)
	inviteMust(t, inviteNew, "--role", "viewer")
	f.db.Deny(accesslib.PathNode)
	_, _, err := inviteRun(t, "cancel", inviteNew)
	if err == nil || !strings.Contains(err.Error(), "the invitation is void") || !strings.Contains(err.Error(), "user revoke user:"+inviteNew+" --role viewer --scope project") || strings.Contains(err.Error(), "offboard") {
		t.Errorf("err = %v", err)
	}
	if f.inviteSlot(t, inviteNew) != nil {
		t.Error("the link still works")
	}

	// The role went and their phones did not: the error names one way to finish.
	f = inviteRig(t)
	inviteMust(t, inviteNew, "--role", "viewer")
	f.db.Deny(pairMemberRoot)
	_, _, err = inviteRun(t, "cancel", inviteNew)
	if err == nil || !strings.HasSuffix(err.Error(), userMobileRevokeAgain) || strings.Contains(err.Error(), "removes them") {
		t.Errorf("err = %v", err)
	}
}

// inviteAccounts is what the service lists for the pairing fixture's repository.
func inviteAccounts(t *testing.T) *[]string {
	t.Helper()
	stubSelfCommand(t)
	return standAccounts(t, map[string]creds.PersonCheckAnswer{pickApp: {Accounts: pickPeople}})
}

func TestInviteLinks(t *testing.T) {
	f := inviteRig(t)
	inviteAccounts(t)
	out := inviteMust(t, inviteNew, "--role", "operator", "--github", "Bob")
	inviteLinkIn(t, out)
	if want := "\nuser:" + inviteNew + ": github 1002 (bob, Sam Lee)\nLinked.\n"; !strings.HasSuffix(out, want) {
		t.Errorf("printed:\n%swant at its end:\n%s", out, want)
	}
	wantLinked(t, f.db, accesslib.Account{User: "user:" + inviteNew, GitHub: "1002"})

	t.Run("as JSON", func(t *testing.T) {
		f := inviteRig(t)
		inviteAccounts(t)
		out, errOut, err := inviteRun(t, inviteNew, "--role", "viewer", "--github", "1001", "--json")
		if err != nil {
			t.Fatal(err)
		}
		var doc inviteDocument
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("stdout is not one document: %v\n%s", err, out)
		}
		want := []accesslib.Account{{User: "user:" + inviteNew, GitHub: "1001"}}
		if !slices.Equal(doc.GitAccounts, want) || doc.Link == "" || !strings.Contains(errOut, "github 1001\nLinked. It counts once") {
			t.Errorf("the document is %s\nstderr:\n%s", out, errOut)
		}
		wantLinked(t, f.db, want...)
	})

	// Two accounts fit, one is another person's, and the map cannot be read:
	// each is refused before the first write.
	for name, tc := range map[string]struct {
		args []string
		rows any
		want string
	}{
		"an ambiguous name":   {args: []string{"--github", "sam lee"}, want: "2 github accounts are called sam lee"},
		"another person's":    {args: []string{"--github", "bob"}, rows: []accesslib.Account{{User: "user:" + pairLauncher, GitHub: "1002"}}, want: "1002 is already linked to user:" + pairLauncher},
		"an unreadable map":   {args: []string{"--github", "1001"}, rows: []any{map[string]any{"user": "nobody"}}, want: accesslib.PathAccounts},
		"an empty account":    {args: []string{"--github", ""}, want: "--github is empty"},
		"--ask, no terminal":  {args: []string{"--ask"}, want: "--ask needs a person at a terminal"},
		"--ask beside --json": {args: []string{"--ask", "--json"}, want: "--ask needs a person at a terminal"},
	} {
		t.Run(name, func(t *testing.T) {
			f := inviteRig(t)
			inviteAccounts(t)
			if tc.rows != nil {
				f.db.Set(accesslib.PathAccounts, map[string]any{"accounts": tc.rows})
			}
			before := len(userNodeLines(t, f.db))
			out, _, err := inviteRun(t, append([]string{inviteNew, "--role", "viewer"}, tc.args...)...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if len(userNodeLines(t, f.db)) != before || f.db.Value(mobilesession.InviteRoot) != nil || out != "" {
				t.Errorf("a refused invitation wrote or printed something:\n%s", out)
			}
		})
	}

	t.Run("picked at a terminal", func(t *testing.T) {
		f := inviteRig(t)
		inviteAccounts(t)
		noAgentSession(t)
		terminal(t, true)
		cmd := newInviteCmd()
		cmd.SetIn(strings.NewReader("1\n"))
		out, errOut, err := userCommandOn(t, cmd, inviteNew, "--role", "viewer", "--ask")
		if err != nil {
			t.Fatalf("%v\n%s%s", err, out, errOut)
		}
		inviteLinkIn(t, out)
		wantLinked(t, f.db, accesslib.Account{User: "user:" + inviteNew, GitHub: "1001"})
	})
}

func TestInviteWithoutAnAccount(t *testing.T) {
	const not = "Not linked to a git account: fugaro user accounts\n"
	f := inviteRig(t)
	asked := inviteAccounts(t)
	if out := inviteMust(t, inviteNew, "--role", "viewer"); !strings.HasSuffix(out, not) {
		t.Errorf("printed:\n%s", out)
	}
	out, errOut, err := inviteRun(t, inviteNew, "--json")
	if err != nil || !strings.Contains(out, `"git_accounts":[]`) || !strings.HasSuffix(errOut, not) {
		t.Errorf("%v\n%s%s", err, out, errOut)
	}
	// Linked before, under another case.
	setLinked(f.db, accesslib.Account{User: "user:Person-3@example.com", GitHub: "1001"})
	if out := inviteMust(t, inviteNew); strings.Contains(out, "Not linked") {
		t.Errorf("printed:\n%s", out)
	}
	if len(*asked) != 0 {
		t.Errorf("the service was asked about %v", *asked)
	}
	// A map that cannot be read stops nobody who names no account.
	f.db.Set(accesslib.PathAccounts, map[string]any{"accounts": []any{map[string]any{"user": "nobody"}}})
	out, _, err = inviteRun(t, inviteNew, "--json")
	if err != nil || strings.Contains(out, "git_accounts") {
		t.Errorf("%v\n%s", err, out)
	}
	inviteLinkIn(t, out)
}

// The link is shown only once, so a failed link to an account does not cost it.
func TestInviteShowsItsLinkWhenLinkingFails(t *testing.T) {
	for _, asJSON := range []bool{false, true} {
		f := inviteRig(t)
		inviteAccounts(t)
		f.db.Deny(accesslib.PathAccounts)
		args := []string{inviteNew, "--role", "viewer", "--github", "bob", "--project", "aurora"}
		if asJSON {
			args = append(args, "--json")
		}
		out, errOut, err := inviteRun(t, args...)
		want := "invited, but not linked to a git account: run fugaro user link user:" + inviteNew + " --github 1002 --project aurora"
		if err == nil || ExitCode(err) != ExitUserError || err.Error() != want {
			t.Errorf("JSON %v: err = %v, want %q", asJSON, err, want)
		}
		if !strings.Contains(errOut, "no link was changed") || strings.Contains(out, "git_accounts") {
			t.Errorf("JSON %v:\n%s%s", asJSON, out, errOut)
		}
		if link := inviteLinkIn(t, out); f.inviteSlot(t, inviteNew)["nonce_hash"] != mobilesession.InviteNonceHash(link.Nonce) {
			t.Error("the link printed is not the one that was written")
		}
		wantLinked(t, f.db)
	}
}

func TestInviteAgentLineRepeatsTheAccount(t *testing.T) {
	inviteRig(t)
	t.Setenv("CLAUDECODE", "1")
	cmd := newInviteCmd()
	_, _, err := userCommandOn(t, cmd, inviteNew, "--role", "viewer", "--github", "Sam Lee", "--repo", "acme/app", "--ask")
	if want := "invite " + inviteNew + " --role viewer --github 'Sam Lee' --repo acme/app --ask. "; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want %q in it", err, want)
	}
}
