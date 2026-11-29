package credsvc

// The per-repository account admission restored without the profile and
// review-pairing bugs (2026-11-29).
//
// The 2026-11-28 outage took a project's whole Claude access down, and the
// owner ordered every admission check off to restore service. What the checks
// were wrong about is proved here, one cause per test:
//
//   - a shared caller whose profile lists no account was admitted to nothing
//     (admittedAccounts intersected the repository's admitted accounts with the
//     profile's list, and a profile that lists none was read as "nothing"
//     rather than "does not narrow");
//   - a review caller paired with the provider key whose Claude stage ran on a
//     Claude model was offered only the provider key (reviewCandidates), which
//     creds.Select refuses for a Claude model, so the job's Claude stages were
//     refused whole.
//
// A call is offered what its OWN MODEL can use: a Claude call the repository's
// admitted Claude credentials, a call for a model a provider runs the provider
// key the pairing named. The admission itself is unchanged — the published
// accounts block, the repository's own node, both intersected — and nothing
// here narrows on the profile axis in a way that can empty the set on its own.

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/routing"
)

// providerReviewSvcAdmittingClaude is providerReviewSvc with the fixture's
// Claude account admitted to the repository beside the provider key: the
// deployment a job whose first review runs a third-party model, and whose
// later Claude stages run on an account, is in. The bundle holds both, and the
// repository's own node names both, so nothing but the model decides which of
// the two a call is offered.
func providerReviewSvcAdmittingClaude(t *testing.T) *svc {
	t.Helper()
	return newReviewSvcSpelled(t, testReviewSA, testReviewSA, func(s *svc, cfg *Config) {
		s.src.docs = [][]byte{providerBundleDoc(t, testProviderBase, providerAuthBearer)}
		cfg.ReviewAccounts = []ReviewJobAccount{{Email: testReviewSA, Account: config.ProviderKeyAccount}}
		s.policy.shared = decodeTestPolicy(t, testPolicyDocAccounts("auto",
			`"default": {"allow_repos": ["`+testRepo+`"]},
				"`+testAccount+`": {"allow_repos": ["`+testRepo+`"]},
				"`+config.ProviderKeyAccount+`": {"allow_repos": ["`+testRepo+`"]}`))
		s.policy.admissions[s.slug] = decodeTestChild(t, testChildDoc(config.ProviderKeyAccount, testAccount))
	})
}

// nonClaudeBody is a Messages request body naming a model a provider runs: the
// model the review job's own first stage asks for.
func nonClaudeBody(marker string) string {
	return `{"model":"` + openRouterModel + `","max_tokens":16,"messages":[{"role":"user","content":"` + marker + `"}]}`
}

// reviewCandidatesFor is what the service builds for one review call of the
// fixture's repository, by the body it carries.
func reviewCandidatesFor(t *testing.T, s *svc, body []byte) ([]creds.Credential, []Tried) {
	t.Helper()
	b, err := s.server.cfg.Bundles.Load(context.Background())
	if err != nil {
		t.Fatalf("loading the fixture's bundle: %v", err)
	}
	id := Identity{Slug: s.slug, Run: s.run, Project: testProject, JobAccount: testReviewSA, JobClass: ClassReview}
	out, _, _, skipped, err := s.server.candidatesFor(context.Background(), id, testRepo, s.policy.shared, b, body)
	if err != nil {
		t.Fatalf("candidatesFor: %v", err)
	}
	return out, skipped
}

// TestReviewClaudeCallIsServedAnAdmittedAccountWhenPairedWithTheProviderKey is
// the outage's review half, end to end: a job paired with the provider key
// makes a Claude call, and it is served the repository's admitted Claude
// account rather than refused for offering it only the provider key.
func TestReviewClaudeCallIsServedAnAdmittedAccountWhenPairedWithTheProviderKey(t *testing.T) {
	s := providerReviewSvcAdmittingClaude(t)
	resp, body := s.callTokens(t, callBody("review-claude-stage"), s.reviewRunToken(), s.reviewJobToken(), s.job)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the Claude call was answered %d, want the upstream's 200: %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get(HeaderCredential); got != testAccount {
		t.Errorf("%s = %q, want the admitted Claude account %q", HeaderCredential, got, testAccount)
	}
	if got := resp.Header.Get(HeaderTier); got != TierA {
		t.Errorf("%s = %q, want %q: the account's OAuth token is a tier-A entry", HeaderTier, got, TierA)
	}
	if n := s.up.Count(); n != 1 {
		t.Fatalf("the upstream saw %d requests, want 1", n)
	}
	if auth := s.up.Seen()[0].Header.Get("Authorization"); !strings.Contains(auth, fakeCred(t, testAccount)) {
		t.Error("the call did not carry the admitted account's token")
	}
}

// TestReviewClaudeCallIsServedWhenTheTableIsPublishedToo is the same call on
// the chain path: a project that publishes a routing table answers a review
// call by the path, because the class is never served by a chain (chainFor) —
// and the call is still served the repository's admitted Claude account and
// never the table's source.
func TestReviewClaudeCallIsServedWhenTheTableIsPublishedToo(t *testing.T) {
	installTable(t, routing.Table{{Match: testModel, Chain: []routing.Source{chainKey()}}})
	s := providerReviewSvcAdmittingClaude(t)
	resp, body := s.callTokens(t, callBody("review-claude-stage-table"), s.reviewRunToken(), s.reviewJobToken(), s.job)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the Claude call was answered %d, want the upstream's 200: %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get(HeaderCredential); got != testAccount {
		t.Errorf("%s = %q, want the admitted Claude account %q: a review call is never served by the chain", HeaderCredential, got, testAccount)
	}
}

// TestReviewCallerPairedWithTheProviderKeyIsOfferedWhatItsModelCanUse is the
// offering rule read directly, both directions of the one pairing: a Claude
// call is offered the admitted Claude account and never the provider key, a
// call for a model a provider runs is offered the provider key and never the
// account.
func TestReviewCallerPairedWithTheProviderKeyIsOfferedWhatItsModelCanUse(t *testing.T) {
	s := providerReviewSvcAdmittingClaude(t)

	claude, skipped := reviewCandidatesFor(t, s, []byte(callBody("offered-claude")))
	if len(claude) != 1 || claude[0].Name != testAccount || claude[0].Tier != creds.TierA {
		t.Errorf("a Claude call was offered %v, want the admitted Claude account %q at tier A", claude, testAccount)
	}
	if got, ok := reportedNotAdmitted(t, skipped)[config.ProviderKeySecret]; !ok || got.Tier != wireTier(creds.TierC) {
		t.Errorf("the provider key was reported to a Claude call as %+v (present %v), want it not admitted at tier C: creds.Select serves no Claude model a tier-C key", got, ok)
	}

	provider, skipped := reviewCandidatesFor(t, s, []byte(nonClaudeBody("offered-provider")))
	if len(provider) != 1 || provider[0].Name != config.ProviderKeySecret || provider[0].Tier != creds.TierC {
		t.Errorf("a call for a provider's model was offered %v, want exactly the provider key at tier C", provider)
	}
	if got, ok := reportedNotAdmitted(t, skipped)[testAccount]; !ok || got.Tier != wireTier(creds.TierA) {
		t.Errorf("the Claude account was reported to a provider's call as %+v (present %v), want it not admitted at tier A: neither Anthropic tier runs a provider's model", got, ok)
	}
}

// TestReviewClaudeCallIsRefusedWhereTheNodeAdmitsNoClaudeAccount: the admission
// still decides. providerReviewSvc's repository admits the provider key alone,
// so a Claude call of that job has no admitted Claude credential and is
// refused — the restored admission is the published one and not a blanket
// serving of every account.
func TestReviewClaudeCallIsRefusedWhereTheNodeAdmitsNoClaudeAccount(t *testing.T) {
	s := providerReviewSvc(t)
	out, skipped := reviewCandidatesFor(t, s, []byte(callBody("refused-no-claude-admitted")))
	if len(out) != 0 {
		t.Fatalf("a Claude call was offered %v, and the repository's node admits no Claude account", out)
	}
	if got, ok := reportedNotAdmitted(t, skipped)[testAccount]; !ok || got.Tier != wireTier(creds.TierA) {
		t.Errorf("the Claude account was reported as %+v (present %v), want it not admitted at tier A", got, ok)
	}

	resp, body := s.callTokens(t, callBody("refused-no-claude-admitted"), s.reviewRunToken(), s.reviewJobToken(), s.job)
	if resp.StatusCode != StatusUnavailable {
		t.Fatalf("the answer is %d, want %d: %s", resp.StatusCode, StatusUnavailable, body)
	}
	if got := refusal(t, resp.StatusCode, body); got.Error != ErrorNoCandidateCredentials {
		t.Errorf("the refusal is %q, want %q: the state was read and the list was empty", got.Error, ErrorNoCandidateCredentials)
	}
	if n := s.up.Count(); n != 0 {
		t.Fatalf("the upstream saw %d requests, want none", n)
	}
}

// TestSharedCallerIsServedWhereItsProfileListsNoAccount is the outage's shared
// half: a profile that lists no account does not narrow the admission, so a
// shared caller is served the account its repository's node admits instead of
// having every account deleted from under it.
func TestSharedCallerIsServedWhereItsProfileListsNoAccount(t *testing.T) {
	s := newSharedCodingSvc(t, func(s *svc, _ *Config) {
		s.policy.shared = decodeTestPolicy(t, testPolicyDocOneProfile(sharedCodingProfile))
		s.policy.admissions[s.slug] = decodeTestChild(t, testChildDoc(testAccount))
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

// TestSharedProfileThatListsAnAccountStillNarrows: the other side of the rule.
// A profile that lists an account narrows to it, so a shared caller whose
// repository admits an account the profile does not name loses it — the profile
// axis is a narrowing and not decoration.
func TestSharedProfileThatListsAnAccountStillNarrows(t *testing.T) {
	s := newSharedCodingSvc(t, func(s *svc, _ *Config) {
		s.policy.shared = decodeTestPolicy(t, testPolicyDocOneProfile(sharedCodingProfile, config.DefaultClaudeAccount))
		s.policy.admissions[s.slug] = decodeTestChild(t, testChildDoc(testAccount))
	})
	b, err := s.server.cfg.Bundles.Load(context.Background())
	if err != nil {
		t.Fatalf("loading the fixture's bundle: %v", err)
	}
	id := Identity{Slug: s.slug, Run: s.run, Project: testProject, JobAccount: testSharedSA, JobClass: ClassShared, Profile: sharedCodingProfile}
	out, _, _, skipped, err := s.server.candidatesFor(context.Background(), id, testRepo, s.policy.shared, b, nil)
	if err != nil {
		t.Fatalf("candidatesFor: %v", err)
	}
	if slices.ContainsFunc(out, func(c creds.Credential) bool { return c.Name == testAccount }) {
		t.Errorf("the narrowed list still holds %q: the profile lists the default account alone", testAccount)
	}
	if got, ok := reportedNotAdmitted(t, skipped)[testAccount]; !ok || got.Tier != wireTier(creds.TierA) {
		t.Errorf("the account was reported as %+v (present %v), want it not admitted at tier A: the profile's list does not name it", got, ok)
	}
}

// TestAnAPIKeyRecordedRepositoryIsServedNoAccount keeps the record's own arm
// covered now that the outage's switch is gone: a repository whose recorded
// auth is api-key keeps its paid key and is served no tier-A account, which is
// the narrowing the switch bypassed (and that the remove-agent-auth task takes
// the rest of the way).
func TestAnAPIKeyRecordedRepositoryIsServedNoAccount(t *testing.T) {
	cands := []creds.Credential{
		{Name: "belong", Tier: creds.TierA},
		{Name: "bmb", Tier: creds.TierA},
		{Name: config.AnthropicSecret, Tier: creds.TierB},
	}
	rec := &creds.RepoAuth{Auth: authModeAPIKey}
	out, _, err := narrowToRepoAuth(cands, cands, rec, "acme-repo", authModeAPIKey, "")
	if err != nil {
		t.Fatalf("narrowToRepoAuth: %v", err)
	}
	if got := credentialNames(out); got != config.AnthropicSecret {
		t.Errorf("an api-key record was served %q, want the paid key alone: an api-key repository is served no tier-A account", got)
	}
	if slices.ContainsFunc(out, func(c creds.Credential) bool { return c.Tier == creds.TierA }) {
		t.Errorf("an api-key record was served a tier-A account: %v", out)
	}
}
