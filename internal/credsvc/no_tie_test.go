package credsvc

// What this file is: I1 of docs/no-repo-credential-tie, end to end over the
// state an installation is left in by the release that comes BEFORE this one.
// That state is the shape the plan removes and the one a run in flight is still
// reading: the shared node's accounts carry the allow_repos MIRROR and no
// allow_data_to (D3801), and every repository's own node — the child a release
// behind wrote under config/policy/repos/$slug — is still on disk.
//
// The two tests are the two answers the acceptance names, read off that state
// instead of off the node this release publishes: a call for a repository the
// account's own list covers is served (the run keeps its account), and a call
// for one no account covers halts no_candidate_credentials with the repository
// and the fix in the sentence and no account beside them (D3807, F14).
//
// The child is the point of the file. Every other test of this path builds a
// node this release wrote; these two stand on the node the release behind left,
// with its children present, which is what makes them I1's half of T2 rather
// than a second spelling of it.

import (
	"net/http"
	"strings"
	"testing"
)

// noTieSvc is an installation the release behind left: the two-account bundle,
// the shared node whose accounts carry the MIRROR alone, and the repository's
// own child naming both accounts. The child is written because a previous
// release wrote one, and every assertion below reads readAdmissions() to say no
// reader on this path made it.
func noTieSvc(t *testing.T, accounts string) *svc {
	t.Helper()
	return newSvcWith(t, func(s *svc, _ *Config) {
		s.src.docs = [][]byte{reachBundle(t)}
		s.policy.shared = decodeTestPolicy(t, testPolicyDocAccounts("auto", accounts))
		s.policy.admissions[s.slug] = decodeTestChild(t, testChildDoc("default", testAccount))
	})
}

// TestNoTieServesTheRunItsAccountKeeps is the acceptance's first answer over the
// previous release's node: the account's own reach covers the run's repository,
// so the call is served, by that account, with the child of the previous release
// deciding nothing.
func TestNoTieServesTheRunItsAccountKeeps(t *testing.T) {
	s := noTieSvc(t,
		reachAccount("default", "allow_repos", testRepo)+", "+
			reachAccount(testAccount, "allow_repos", testOtherRepo))

	resp, body := s.call(t, callBody("mirror-only"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a call for a repository the account's own record covers answered %d, want 200: %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get(HeaderCredential); got != "default" {
		t.Fatalf("%s = %q, want default: the mirror is the account's own reach (Reach), and it covers this repository — the account this run was launched against",
			HeaderCredential, got)
	}
	auth := s.up.Seen()[0].Header.Get("Authorization")
	if !strings.Contains(auth, fakeCred(t, "default")) {
		t.Error("the call did not carry the admitted account's token")
	}
	if strings.Contains(auth, fakeCred(t, testAccount)) {
		t.Fatal("the call carried the account whose own record does not cover this repository")
	}
	if got := s.policy.readAdmissions(); len(got) != 0 {
		t.Errorf("the service read the repository's own node %v: the admission is the account's own record, and the child of the previous release changes no answer", got)
	}
}

// TestNoTieHaltsOutsideEveryAccountsReach is the acceptance's second answer: a
// call for a repository no account of the node covers halts with the class the
// run's halt is diagnosed from, the repository and the one command that widens a
// reach — and never a list of accounts beside the repository, which is the
// pairing the owner refused (F14).
func TestNoTieHaltsOutsideEveryAccountsReach(t *testing.T) {
	// Both accounts cover the OTHER repository. The run's own is covered by
	// neither, so the project's own allow_repos admits it and no account does —
	// which is the state the acceptance's halt is about.
	s := noTieSvc(t,
		reachAccount("default", "allow_repos", testOtherRepo)+", "+
			reachAccount(testAccount, "allow_repos", testOtherRepo))

	resp, body := s.call(t, callBody("outside-every-account"))
	if resp.StatusCode != StatusUnavailable {
		t.Fatalf("the refusal answered %d, want %d: %s", resp.StatusCode, StatusUnavailable, body)
	}
	e := refusal(t, resp.StatusCode, body)
	if e.Error != ErrorNoCandidateCredentials {
		t.Fatalf("the refusal is %q, want %q: the state was read, and what it says is that no account of the node reaches this repository",
			e.Error, ErrorNoCandidateCredentials)
	}
	if !strings.Contains(e.Message, testRepoPath) {
		t.Errorf("the refusal does not name the repository %s: %q", testRepoPath, e.Message)
	}
	if !strings.Contains(e.Message, "fugaro accounts allow") {
		t.Errorf("the refusal does not name the command that fixes it: %q", e.Message)
	}
	for _, name := range []string{"default", testAccount} {
		if strings.Contains(e.Message, name) {
			t.Errorf("the refusal lists the account %q: the sentence names the repository and the fix, never an account beside a repository: %q", name, e.Message)
		}
	}
	if got := resp.Header.Get(HeaderCredential); got != "" {
		t.Errorf("a refused call carries the credential header %q", got)
	}
	if n := s.up.Count(); n != 0 {
		t.Errorf("the upstream saw %d calls, want none", n)
	}
	for _, v := range []string{fakeCred(t, "default"), fakeCred(t, testAccount)} {
		if strings.Contains(string(body), v) || strings.Contains(s.audit.String(), v) {
			t.Fatal("a credential's value reached the refusal body or the audit line")
		}
	}
	if got := s.policy.readAdmissions(); len(got) != 0 {
		t.Errorf("the halt read the repository's own node %v: the child of the previous release decides nothing, and the halt is the account's own record's answer", got)
	}
}
