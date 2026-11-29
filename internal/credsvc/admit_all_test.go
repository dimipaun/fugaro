package credsvc

import (
	"net/http"
	"testing"
)

func init() { admitAllAccounts = false }

// The outage: a review-class caller paired with the provider key (the job whose
// first review is a DeepSeek call) makes a Claude call at triage. It is served
// by a Claude account, not refused for offering it only the provider key.
func TestReviewCallerPairedWithTheProviderKeyIsServedAClaudeCallWhenAdmitAllIsOn(t *testing.T) {
	defer func() { admitAllAccounts = false }()
	admitAllAccounts = true
	s := providerReviewSvc(t)
	resp, body := s.callTokens(t, callBody("triage-claude"), s.reviewRunToken(), s.reviewJobToken(), s.job)
	t.Logf("status %d credential=%q tier=%q %.200s", resp.StatusCode, resp.Header.Get(HeaderCredential), resp.Header.Get(HeaderTier), body)
	if resp.StatusCode != http.StatusOK || resp.Header.Get(HeaderTier) != TierA {
		t.Fatalf("the Claude call was answered %d with tier %q, want 200 served by a tier-A account: %s", resp.StatusCode, resp.Header.Get(HeaderTier), body)
	}
}
