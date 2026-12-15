package credsvc

// The per-repository account admission restored without the profile bug
// (2026-11-29): a shared caller whose profile lists no account was admitted to
// nothing (admittedAccounts intersected the repository's admitted accounts with
// the profile's list, and a profile that lists none was read as "nothing"
// rather than "does not narrow").

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
)

// TestSharedCallerIsServedWhereItsProfileListsNoAccount is the outage's shared
// half: a profile that lists no account does not narrow the admission, so a
// shared caller is served the account its repository's node admits instead of
// having every account deleted from under it.
func TestSharedCallerIsServedWhereItsProfileListsNoAccount(t *testing.T) {
	s := newSharedCodingSvc(t, func(s *svc, _ *Config) {
		s.policy.shared = decodeTestPolicy(t, testPolicyDocOneProfile(sharedCodingProfile))
		admitOnly(t, s, testRepo, testAccount)
	})
	resp, body := s.callTokens(t, callBody("shared-profile-no-accounts"), s.sharedRunToken(), s.sharedJobToken(), s.job)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the shared caller was answered %d, want the upstream's 200: %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get(HeaderCredential); got != testAccount {
		t.Errorf("%s = %q, want the account the repository's node admits, %q: a profile that lists none narrows nothing", HeaderCredential, got, testAccount)
	}
	if got := resp.Header.Get(HeaderTier); got != TierA {
		t.Errorf("%s = %q, want %q", HeaderTier, got, TierA)
	}
}

// TestSharedProfileThatListsAnAccountDoesNotNarrow: a profile is CPU and memory
// and nothing else (docs/job-model/spec.md, model 1), so a claude_accounts list
// a profile still carries narrows nothing. The account the repository's own node
// admits is served whatever the profile names, and the list is read and ignored
// rather than refused — a document a separately deployed binary wrote is read,
// not rejected.
//
// This is the incident of 2026-12-06, one class over: a pool listed two accounts
// whose own allow_repos both covered the repository, the profile named one of
// them, and the other was dropped as not_admitted, so a pool of two was served
// as a pool of one and nothing said so.
func TestSharedProfileThatListsAnAccountDoesNotNarrow(t *testing.T) {
	s := newSharedCodingSvc(t, func(s *svc, _ *Config) {
		s.policy.shared = decodeTestPolicy(t, testPolicyDocOneProfile(sharedCodingProfile, config.DefaultClaudeAccount))
		admitOnly(t, s, testRepo, testAccount)
	})
	b, err := s.server.cfg.Bundles.Load(context.Background())
	if err != nil {
		t.Fatalf("loading the fixture's bundle: %v", err)
	}
	id := Identity{Slug: s.slug, Run: s.run, Project: testProject, JobAccount: testSharedSA, JobClass: ClassProfileJob}
	out, _, _, skipped, err := s.server.candidatesFor(context.Background(), id, testRepo, s.policy.shared, b, nil)
	if err != nil {
		t.Fatalf("candidatesFor: %v", err)
	}
	if !slices.ContainsFunc(out, func(c creds.Credential) bool { return c.Name == testAccount }) {
		t.Errorf("the admitted account %q is missing from %v: the profile's claude_accounts narrows nothing", testAccount, out)
	}
	if got, ok := reportedNotAdmitted(t, skipped)[testAccount]; ok {
		t.Errorf("the account was reported as %+v, want it admitted: the profile's list is read and ignored", got)
	}
}
