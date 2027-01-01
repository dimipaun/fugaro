//go:build firebase

package rules

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/mobilesession"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

const (
	svcAdmin   = "config/admin/"
	svcSession = "m~AAAAAAAAAAAAAAAAAAAAAA"
	svcOther   = "m~BBBBBBBBBBBBBBBBBBBBBB"
	svcAddress = "dimi@example%2Ecom"
	svcPerson  = "dimi@example.com"
	svcTime    = "2026-12-31T00:00:00Z"
)

func (h *harness) bearer(claims map[string]any) *rtdb.Client {
	tok := unsignedToken(claims)
	return h.client(rtdb.Auth{IDToken: func() string { return tok }})
}

func (h *harness) publicService() *rtdb.Client {
	return h.bearer(map[string]any{"uid": PublicServiceUID, PublicServiceClaim: projectID})
}

func svcComputer(role string) map[string]any {
	return map[string]any{"email": svcPerson, "sub": "1234", "role": role, "public_key": "a-key", "at": svcTime}
}

func svcMember(sub string) map[string]any {
	return map[string]any{"v": 1, "email": svcPerson, "provider": "google.com", "sub": sub, "at": svcTime}
}

func svcInvite(extra map[string]any) map[string]any {
	n := map[string]any{"v": 2, "email": svcPerson, "nonce_hash": aMac, "expires_at": svcTime}
	for k, v := range extra {
		n[k] = v
	}
	return n
}

// The roster, the policy and the budget are refused to the service's own identity
// and to any token the key it signs with can forge: the signer signs whatever uid
// and claims it is asked for.
func TestNoForgedTokenWritesTheRosterThePolicyOrTheBudget(t *testing.T) {
	h := newHarness(t)
	h.seed(leased(2 * usd))
	h.pairDevice(mbAlice)
	everyClaim := func(uid string) *rtdb.Client {
		return h.bearer(map[string]any{"uid": uid, "email": svcPerson, "email_verified": true, "admin": true, "role": "admin", "mr": "admin",
			"fp": projectID, "fs": "aurora", "fr": "r1", "fx": time.Now().Add(time.Hour).UnixMilli(), "rb": svcPerson,
			"mu": svcSession, "mc": svcSession, "pu": svcSession, "rj": projectID, PublicServiceClaim: projectID})
	}
	sessionNodes := map[string]any{
		"computers/" + svcSession:         svcComputer("admin"),
		"devices/" + svcSession:           map[string]any{"email": svcPerson, "role": "admin"},
		"members/" + svcAddress:           svcMember("1"),
		"computer_members/" + svcAddress:  svcMember("1"),
		"invites/" + svcAddress + "/self": svcInvite(nil),
		"mobile/keyset-seq":               9,
		"mobile/claims/jti/" + aMac:       map[string]any{"expires": svcTime},
	}
	for _, c := range []struct {
		who     string
		client  *rtdb.Client
		service bool
	}{
		{"the service", h.publicService(), true},
		{"the service with every claim", everyClaim(PublicServiceUID), true},
		{"an admin's address with every claim", everyClaim(svcPerson), false},
		{"an admin's computer with every claim", everyClaim(svcSession), false},
		{"a run", h.run("aurora", "r1"), false},
		{"a phone", h.phone(mbAlice), false},
		{"the mailbox consumer", h.consumer(mbAlice), false},
		{"a pairing session", h.pairing("p~AAAAAAAAAAAAAAAAAAAAAA"), false},
		{"the reports job", h.reportsJob(projectID), false},
	} {
		for path, v := range map[string]any{
			svcAdmin + "access":               map[string]any{"grants": []any{map[string]any{"user": "user:" + svcPerson, "role": "admin", "scope": "project"}}},
			svcAdmin + "access/grants/0/role": "admin",
			svcAdmin + "access_migrated":      true,
			svcAdmin + "policy":               map[string]any{"version": 1},
			svcAdmin + "mailbox_key":          map[string]any{"v": 1, "public_key": "another"},
			mobilesession.EnabledPath:         false,
			svcAdmin + "mobile/deployment":    map[string]any{"endpoint": "https://elsewhere.example"},
			svcAdmin + "anything":             1,
			projectpolicy.PathShared():        map[string]any{"version": 1},
			"config/policy/repos/aurora":      map[string]any{"version": 1},
			projectpolicy.PathRulesMarker():   1,
			budget.PathCapsGlobal:             map[string]any{"daily_usd": 1},
			"config/caps/repos/aurora":        map[string]any{"daily_usd": 1},
			budget.PathKillGlobal:             true,
			budget.PathHoldGlobal:             map[string]any{"on": true},
			"config/budget/mode":              "off",
			"config/prices/a-model":           map[string]any{"in": 0},
			"fugaro/project":                  "another",
			"creds/anything":                  1,
		} {
			h.mustDeny(c.client, c.who+" writing /"+path, map[string]any{path: v})
		}
		if c.service {
			continue
		}
		for path, v := range sessionNodes {
			h.mustDeny(c.client, c.who+" writing "+path, map[string]any{svcAdmin + path: v})
		}
		h.mustReadDenied(c.client, svcAdmin+"access")
		h.mustReadDenied(c.client, svcAdmin+"invites")
	}
	for name, claims := range map[string]map[string]any{
		"the uid alone":             {"uid": PublicServiceUID},
		"the claim alone":           {"uid": "s~other", PublicServiceClaim: projectID},
		"another project's service": {"uid": PublicServiceUID, PublicServiceClaim: "another"},
		"its Firebase project's ID": {"uid": PublicServiceUID, PublicServiceClaim: project},
	} {
		c := h.bearer(claims)
		h.mustDeny(c, name, map[string]any{svcAdmin + "mobile/keyset-seq": 9})
		h.mustReadDenied(c, svcAdmin+"access")
	}
}

// What the service writes is held by the data too, not by its claim alone.
func TestPublicServiceWritesOnlyWhatASessionNeeds(t *testing.T) {
	h := newHarness(t)
	svc := h.publicService()
	h.set(mobilesession.EnabledPath, true)
	at := func(path string, v any) map[string]any { return map[string]any{svcAdmin + path: v} }

	for _, p := range []string{"access", "invites", "mailbox_key", "mobile/enabled", "mobile/deployment"} {
		h.mustRead(svc, svcAdmin+p)
	}
	h.mustRead(svc, projectpolicy.PathShared())
	for _, p := range []string{"", "config", "config/admin", svcAdmin + "computers", svcAdmin + "computer_refresh", "runs", "agents", "creds", "mailbox/" + mbAlice} {
		h.mustReadDenied(svc, p)
	}

	computer, device := "computers/"+svcSession, "devices/"+svcSession
	h.mustAllow(svc, "a computer", at(computer, svcComputer("operator")))
	h.mustAllow(svc, "its role", at(computer, svcComputer("viewer")))
	h.mustDeny(svc, "a role there is not", at(computer, svcComputer("owner")))
	h.mustDeny(svc, "a uid of another kind", at("computers/r~aurora~r1", svcComputer("operator")))
	h.mustDeny(svc, "a whole family", at("computers", nil))
	phone := map[string]any{"email": svcPerson, "role": "operator", "public_key": "a-key", "at": svcTime}
	h.mustAllow(svc, "a phone", at(device, phone))
	h.set(mobilesession.EnabledPath, false)
	h.mustDeny(svc, "a phone while phone access is off", at("devices/"+svcOther, phone))
	h.mustAllow(svc, "a phone's removal while it is off", at(device, nil))
	h.set(mobilesession.EnabledPath, true)

	h.mustAllow(svc, "a member's first identity", at("computer_members/"+svcAddress, svcMember("1")))
	h.mustDeny(svc, "another identity in its place", at("computer_members/"+svcAddress, svcMember("2")))

	for _, family := range []string{"mobile/refresh/", "computer_refresh/"} {
		h.mustAllow(svc, family, at(family+svcSession, map[string]any{"live": aMac, "expires": svcTime, "spent": map[string]any{aMac: 1767139200}}))
		h.mustDeny(svc, family+" with a field of no meaning", at(family+svcSession+"/note", "x"))
		h.mustAllow(svc, family+" removed", at(family+svcSession, nil))
	}

	admin, self := "invites/"+svcAddress+"/admin", "invites/"+svcAddress+"/self"
	h.mustDeny(svc, "an admin's invitation made up", at(admin, svcInvite(nil)))
	h.set(svcAdmin+strings.ReplaceAll(admin, "%", "%25"), svcInvite(map[string]any{"issued_by": "boss@example.com", "added": true, "later": "kept"}))
	h.mustDeny(svc, "an admin's invitation removed", at(admin, nil))
	for field, v := range map[string]any{"v": 3, "email": "eve@example.com", "nonce_hash": strings.Repeat("a", 64), "expires_at": "2099-01-01T00:00:00Z",
		"issued_by": "eve@example.com", "added": false, "later": "changed", "new": "field"} {
		h.mustDeny(svc, "an invitation's "+field, at(admin+"/"+field, v))
	}
	for _, field := range []string{"v", "email", "nonce_hash", "expires_at", "issued_by", "added"} {
		h.mustDeny(svc, "an invitation without its "+field, at(admin+"/"+field, nil))
	}
	h.mustAllow(svc, "the computer's mark", at(admin+"/computer_used_by", svcSession))
	h.mustDeny(svc, "another computer over the mark", at(admin+"/computer_used_by", svcOther))
	h.mustDeny(svc, "a mark taken back from a computer that signed in", at(admin+"/computer_used_by", nil))
	h.mustAllow(svc, "the computer undone", at(computer, nil))
	h.mustAllow(svc, "the mark taken back after it", at(admin+"/computer_used_by", nil))
	h.mustAllow(svc, "a code a member asked for", at(self, svcInvite(nil)))
	h.mustDeny(svc, "a code that says an admin added the person", at(self, svcInvite(map[string]any{"added": true})))
	h.mustDeny(svc, "a code that names an issuer", at(self, svcInvite(map[string]any{"issued_by": "boss@example.com"})))

	for _, p := range []string{"mobile/restore_closed/", "computer_closed/"} {
		h.mustDeny(svc, "a person closed", at(p+svcAddress, true))
		h.set(svcAdmin+p+url.PathEscape(svcAddress), true)
		h.mustDeny(svc, "a mark changed", at(p+svcAddress, false))
		h.mustAllow(svc, "a mark cleared", at(p+svcAddress, nil))
	}

	h.mustAllow(svc, "the key set's sequence", at("mobile/keyset-seq", 4))
	h.mustDeny(svc, "an older sequence", at("mobile/keyset-seq", 3))
	h.mustDeny(svc, "no sequence", at("mobile/keyset-seq", nil))
	claim := map[string]any{"expires": svcTime}
	h.mustAllow(svc, "a single-use value", at("mobile/claims/jti/"+aMac, claim))
	h.mustDeny(svc, "a spent value forgotten", at("mobile/claims/jti/"+aMac, nil))
	h.mustDeny(svc, "another namespace", at("mobile/claims/other/"+aMac, claim))
}

// Every call the public service's own tests make is allowed by the rules.
func TestPublicServiceWorksUnderItsOwnRules(t *testing.T) {
	if emuSkip != "" {
		t.Skip("no Realtime Database emulator: " + emuSkip)
	}
	for pkg, run := range map[string]string{
		"../../credsvc": "^Test(Mobile|Computer)",
		"../../cli":     "^TestCredentialsMobileStartsUnderTheDeployedRules$",
	} {
		cmd := exec.CommandContext(context.Background(), "go", "test", pkg, "-v", "-count=1", "-run", run)
		cmd.Env = append(os.Environ(), "RULES_EMULATOR_URL="+emuURL)
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS: ") {
			t.Errorf("the rules refuse a call of the public service: %v\n%s", err, out)
		}
	}
}
