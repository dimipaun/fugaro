package credsvc

// What this file is: T2 of docs/no-repo-credential-tie (R1, R4, D3807). The
// admission the service makes at call time is the account's own record read
// against the repository the call is about, and the project's own allow-list;
// the per-repository node — config/policy/repos/$slug, which a release behind
// still writes — is read by no reader on this path and changes no answer.
//
// Every test here is one half of the two properties that replace it: an
// account serves a repository its own list covers and no other (which is the
// security property the tie existed for, and is now the account's own word),
// and a run whose repository no account serves halts with the repository and
// the fix in the sentence rather than with a list of accounts.

import (
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// reachAccount is one entry of the shared node's accounts block: the account
// offered to the repositories named, under the field the test is about —
// `allow_data_to`, the account's own word (D3800), or `allow_repos`, the mirror
// this release publishes for the release behind (D3801, R6).
func reachAccount(name, field string, allow ...string) string {
	quoted := make([]string, 0, len(allow))
	for _, r := range allow {
		quoted = append(quoted, `"`+r+`"`)
	}
	return `"` + name + `": {"` + field + `": [` + strings.Join(quoted, ", ") + `]}`
}

// reachBundle is the installation's bundle with the two accounts and no paid
// key: a repository whose runs are the cascade under `oauth-only` has nothing
// for the ladder to fall to, which is the shape the owner's halt of
// 2026-11-14 happened under (cascade_nocandidates_test.go).
func reachBundle(t *testing.T) []byte {
	return []byte(config.ClaudeOAuthToken + ": " + fakeCred(t, "default") + "\n" +
		config.ClaudeOAuthTokenPrefix + testAccount + ": " + fakeCred(t, testAccount) + "\n")
}

// TestCascadeAdmitsByAccountReach is R1's rule from the cascade's side: the
// account whose own record covers the repository is a candidate and the one
// whose record does not is not, whichever of the two spellings the record is
// written in.
//
// The counter is turned to the second candidate on purpose, and it is the whole
// of what makes this a test of the admission rather than of the offer's order:
// both accounts are tier A, neither carries a mark, so the tie-break's first
// turn (creds' leastRecentlyExhausted) would reach the second — the one this
// repository is NOT offered — so an admission that admitted every account would
// serve it. The call is answered the first account because the second is not in
// the list at all, which is what the assertion below reads.
func TestCascadeAdmitsByAccountReach(t *testing.T) {
	for _, tc := range []struct {
		name  string
		field string
	}{
		{"the account's own allow_data_to", "allow_data_to"},
		{"the mirror a release behind published", "allow_repos"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSvcWith(t, func(s *svc, _ *Config) {
				s.policy.shared = decodeTestPolicy(t, testPolicyDocAccounts("auto",
					reachAccount("default", tc.field, testRepo)+", "+
						reachAccount(testAccount, tc.field, testOtherRepo)))
				s.policy.admissions = map[string]*projectpolicy.RepoPolicy{}
			})
			s.turnTheCounter(1)

			resp, body := s.call(t, callBody("reach"))
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("the call answered %d, want 200: %s", resp.StatusCode, body)
			}
			if got := resp.Header.Get(HeaderCredential); got != "default" {
				t.Fatalf("%s = %q, want default: %s is admitted to %s and not to %s",
					HeaderCredential, got, testAccount, testOtherRepoPath, testRepoPath)
			}
			auth := s.up.Seen()[0].Header.Get("Authorization")
			if !strings.Contains(auth, fakeCred(t, "default")) {
				t.Error("the call did not carry the admitted account's token")
			}
			if strings.Contains(auth, fakeCred(t, testAccount)) {
				t.Fatal("the call carried the account whose own record does not cover this repository")
			}
		})
	}
}

// TestCascadeIgnoresAChild is the red step of T2, and the whole of what the
// per-repository node stops deciding.
//
// A node whose accounts block covers the repository and which carries NO child
// at all serves the call: nothing per repository has been written, and the
// account's own record is the admission. This call was refused
// no_candidate_credentials while the child was read — an installation that
// never wrote one, or whose children a later release deleted, served nobody —
// and the first case below is that failure.
//
// The child is then written twice, naming the other account and naming nobody,
// and neither changes the answer: the record is read by no reader on this path,
// and a document a separately deployed binary wrote is ignored and never
// refused (CLAUDE.md).
func TestCascadeIgnoresAChild(t *testing.T) {
	reach := reachAccount("default", "allow_data_to", testRepo) + ", " +
		reachAccount(testAccount, "allow_data_to", testRepo)

	for _, tc := range []struct {
		name  string
		child string
		// wrote is whether the fixture writes a child at all.
		wrote bool
	}{
		{name: "no child at all"},
		{name: "a child naming the other account", child: testChildDoc(testAccount), wrote: true},
		{name: "a child naming nobody", child: `{}`, wrote: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSvcWith(t, func(s *svc, _ *Config) {
				s.src.docs = [][]byte{reachBundle(t)}
				s.policy.shared = decodeTestPolicy(t, testPolicyDocAccounts("auto", reach))
				s.policy.admissions = map[string]*projectpolicy.RepoPolicy{}
				if tc.wrote {
					s.policy.admissions[s.slug] = decodeTestChild(t, tc.child)
				}
			})

			resp, body := s.call(t, callBody("child"))
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("the call answered %d, want 200: %s", resp.StatusCode, body)
			}
			if got := resp.Header.Get(HeaderCredential); got != "default" && got != testAccount {
				t.Fatalf("%s = %q, want one of the two accounts the node offers this repository",
					HeaderCredential, got)
			}
			if n := s.up.Count(); n != 1 {
				t.Fatalf("the upstream saw %d requests, want 1", n)
			}
			if got := s.policy.readAdmissions(); len(got) != 0 {
				t.Errorf("the service read the repository's own node %v: the admission is the account's own record and the project's list", got)
			}
		})
	}
}

// TestCascadeRefusesOutsideAllowRepos is the leg R2 keeps: a repository the
// project's own allow-list does not admit is served nothing, however wide the
// accounts' own lists are, and `project repos rm` therefore still stops a
// removed repository at once without touching an account.
//
// The sentence names the repository and the command that fixes THIS cause and
// no other: `fugaro accounts allow` would change nothing here, because the
// account would be admitted to a repository the project still excludes.
func TestCascadeRefusesOutsideAllowRepos(t *testing.T) {
	s := newSvcWith(t, func(s *svc, _ *Config) {
		s.src.docs = [][]byte{reachBundle(t)}
		s.policy.shared = decodeTestPolicy(t, testPolicyDocAllowRepos(
			`["`+testOtherRepo+`"]`,
			reachAccount("default", "allow_data_to", testRepo)+", "+
				reachAccount(testAccount, "allow_data_to", testRepo)))
		s.policy.admissions[s.slug] = decodeTestChild(t, testChildDoc("default", testAccount))
	})

	resp, body := s.call(t, callBody("outside-allow-repos"))
	if resp.StatusCode != StatusUnavailable {
		t.Fatalf("the refusal answered %d, want %d: %s", resp.StatusCode, StatusUnavailable, body)
	}
	e := refusal(t, resp.StatusCode, body)
	if e.Error != ErrorNoCandidateCredentials {
		t.Errorf("the refusal is %q, want %q: the state was read, and what it says is that this repository is not served",
			e.Error, ErrorNoCandidateCredentials)
	}
	if !strings.Contains(e.Message, testRepoPath) {
		t.Errorf("the refusal does not name the repository %s: %q", testRepoPath, e.Message)
	}
	if !strings.Contains(e.Message, "fugaro project repos add") {
		t.Errorf("the refusal does not name the command that fixes it: %q", e.Message)
	}
	if got := resp.Header.Get(HeaderCredential); got != "" {
		t.Errorf("a refused call carries the credential header %q", got)
	}
	if n := s.up.Count(); n != 0 {
		t.Errorf("the upstream saw %d calls, want none", n)
	}
}

// TestCascadeServesAPersonalSlipOutsideEveryAccount is R7 read against the
// refusal above, and the reason the refusal is the LAST thing the call path
// does: a slip naming a person's own token is served that token even where no
// account of the published node reaches the repository and the bundle holds no
// key to fall to. The admission is about the SHARED entries and the token is
// not one of them (D2974, D3144), so the class the shared list would earn must
// not be answered over the candidate the slip earns.
func TestCascadeServesAPersonalSlipOutsideEveryAccount(t *testing.T) {
	personalSwitch(t, true, nil)
	s := newPersonalSvc(t, false, nil)
	own := personalName(t)
	// oauth-only and no paid key: the shared list is the only thing this call
	// could have been served by, so an empty one is exactly the case the
	// refusal exists for and the case that must not reach it here.
	s.dyn.doc = []byte(config.ClaudeOAuthToken + ": " + fakeCred(t, "default") + "\n" +
		config.ClaudeOAuthTokenPrefix + testAccount + ": " + fakeCred(t, testAccount) + "\n")
	s.dyn.values[own] = fakeCred(t, "own")
	s.policy.shared = decodeTestPolicy(t, testPolicyDocAccounts("oauth-only",
		reachAccount("default", "allow_data_to", testOtherRepo)+", "+
			reachAccount(testAccount, "allow_data_to", testOtherRepo)))

	sl := s.claimedSlip(t, 3600, own)
	resp, body := s.slipCall(t, sl, "personal-outside-every-account")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the call is answered %d, want 200: %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get(HeaderCredential); got != own {
		t.Errorf("%s = %q, want the slip's own token %q", HeaderCredential, got, own)
	}
	if got, want := s.servedBy(t, 0), s.dyn.values[own]; got != want {
		t.Error("the upstream was handed a value that is not the person's own container")
	}
}

// TestCascadeNoCandidateNamesNoAccount is D3807's halt: the node carries
// accounts and every one of them serves somebody else, so no account may serve
// this repository at all. The sentence names the repository and the one command
// that fixes it, and it lists no account — the accounts that do NOT serve the
// repository are the list the operator already has from `fugaro accounts ls`,
// and printing them next to the repository is the pairing the owner refused
// (F14).
//
// What the sentence must NOT become is the bundle's own: "the state was read"
// and the repository's name are what tell an operator the answer is in the
// policy and the command that changes it, rather than in the database the
// state_unavailable class sends them to.
func TestCascadeNoCandidateNamesNoAccount(t *testing.T) {
	s := newSvcWith(t, func(s *svc, _ *Config) {
		s.src.docs = [][]byte{reachBundle(t)}
		s.policy.shared = decodeTestPolicy(t, testPolicyDocAccounts("auto",
			reachAccount("default", "allow_data_to", testOtherRepo)+", "+
				reachAccount(testAccount, "allow_data_to", testOtherRepo)))
		s.policy.admissions[s.slug] = decodeTestChild(t, testChildDoc("default", testAccount))
	})

	resp, body := s.call(t, callBody("no-account-serves"))
	if resp.StatusCode != StatusUnavailable {
		t.Fatalf("the refusal answered %d, want %d: %s", resp.StatusCode, StatusUnavailable, body)
	}
	e := refusal(t, resp.StatusCode, body)
	if e.Error != ErrorNoCandidateCredentials {
		t.Fatalf("the refusal is %q, want %q", e.Error, ErrorNoCandidateCredentials)
	}
	if !strings.Contains(e.Message, testRepoPath) {
		t.Errorf("the refusal does not name the repository %s: %q", testRepoPath, e.Message)
	}
	if !strings.Contains(e.Message, "fugaro accounts allow") {
		t.Errorf("the refusal does not name the command that fixes it: %q", e.Message)
	}
	for _, name := range []string{"default", testAccount} {
		if strings.Contains(e.Message, name) {
			t.Errorf("the refusal lists the account %q: %q", name, e.Message)
		}
	}
	// The run's halt is diagnosed from the reasons beside the sentence and not
	// from the sentence: an empty tried list reads, at the gateway, as a bundle
	// that holds no model credential at all — the mis-diagnosis this class
	// exists to end.
	if len(e.Tried) != 2 {
		t.Fatalf("the refusal's tried list is %+v, want the two accounts the admission dropped", e.Tried)
	}
	for _, tr := range e.Tried {
		if tr.Tier != TierA || tr.Reason != ReasonNotAdmitted {
			t.Errorf("tried %+v is not a tier-A credential the admission dropped", tr)
		}
	}
	// The security property this refusal is the other side of: nothing of the
	// call reaches the upstream, and no credential's value reaches a line.
	if got := resp.Header.Get(HeaderCredential); got != "" {
		t.Errorf("a refused call carries the credential header %q", got)
	}
	if n := s.up.Count(); n != 0 {
		t.Errorf("the upstream saw %d calls, want none", n)
	}
	for _, v := range []string{fakeCred(t, "default"), fakeCred(t, testAccount)} {
		if strings.Contains(s.audit.String(), v) || strings.Contains(s.logs.String(), v) || strings.Contains(string(body), v) {
			t.Fatal("a credential's value reached the audit line, the log or the refusal body")
		}
	}
	// One audited act per refusal (C1.13), with the refusal's own class as its
	// status — the class the operator greps for.
	lines := parseAuditLines(t, s.audit.String())
	if len(lines) != 1 {
		t.Fatalf("the refusal wrote %d audit lines, want exactly one: %s", len(lines), s.audit.String())
	}
	checkAuditShape(t, lines[0])
	if got := lines[0]["status"]; got != ErrorNoCandidateCredentials {
		t.Errorf("the audit line's status is %v, want %q", got, ErrorNoCandidateCredentials)
	}
}
