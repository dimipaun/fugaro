package cli

import "strings"

// Who a doctor finding is for, by who can act on its fix (D5300).
const (
	doctorAudienceEveryone = "everyone"
	doctorAudienceRuns     = "runs"
	doctorAudienceAdmin    = "admin"
)

// doctorAudiences is the reconciliation's audience table. An entry ending in *
// is a prefix; anything else is exact.
var doctorAudiences = map[string]string{
	doctorAudienceEveryone: `installation env-* xdg-temp-dir project-default release secrets cli-version
		cli-below-required policy-newer-than-binary plugin-* repo-plugin-pin repo-budget-mode fugaro-yaml
		repo-yaml-version image-map-both-members vision-coder security-list-unused gcp-project-line
		shared-config issues-pending claude-accounts-stored creds-broken creds-unknown-state
		orchestrator-unit orchestrator-daemon pause-overdue
		secret-rotation-age
		timeout-*`,
	doctorAudienceRuns: `billing-* image-config-* image-env-* image-catalog* catalog-* shared-image-missing-*
		repo-bound-jobs job-token-grant* launch-route* credentials-service-deployed creds-rules bitbucket-*
		account-in-bundle claude-through-a-provider review-signing-missing workflow-secret-mount*
		routing-bundle-source batch-run-account-actas github-app* budget-mode budget-stops policy-rules-skew
		policy-older-than-binary policy-mode-off policy-published policy-vs-jobs allow-list-*
		orchestrator-breaker pause-* project-secret-stored project-secret-optional secret-scope*
		dynamic-secret-name
		bundle-bitbucket-token
		batch-block batch-apis batch-opt-in batch-link-grant batch-budget-seal
		batch-job-definition batch-image-family batch-network batch-subnetwork batch-job-image
		batch-launcher-iam batch-run-accounts batch-run-account-roles
		workspace-service workspace-node workspace-pool workspace-route workspace-firebase
		routing-table project-secret-scope-stale`,
	doctorAudienceAdmin: `terraform iam-policy runs-bucket-iam* token-signers* secret-readers-unexpected
		credentials-service-deployers security-list project-secret-extra-accessors shared-config-differs provider-* secrets-intake
		batch-* workspace-* orchestrator-identity* docker orchestrator-state-size default-service-accounts
		managed-audit run-index-incomplete orphan-project-accounts pools-legacy-open review-signing-orphan
		base-image cosign build-budget shared-image-cap shared-image-unread spend-drift policy-unknown-keys
		project-layer* layer-* local-layer-file locations routing-* reviews-due* mobile-sync mobile-access`,
}

// doctorAudienceOf is the audience of a check ID. An unlisted ID is everyone's,
// so its command is never hidden.
func doctorAudienceOf(id string) string {
	if a, ok := doctorAudienceLookup(id); ok {
		return a
	}
	return doctorAudienceEveryone
}

// doctorAudienceLookup: an exact entry beats a prefix, and the longest prefix wins.
func doctorAudienceLookup(id string) (string, bool) {
	audience, best := "", -1
	for a, entries := range doctorAudiences {
		for _, e := range strings.Fields(entries) {
			p, isPrefix := strings.CutSuffix(e, "*")
			switch {
			case !isPrefix && e == id:
				return a, true
			case isPrefix && len(p) > best && strings.HasPrefix(id, p):
				audience, best = a, len(p)
			}
		}
	}
	return audience, best >= 0
}
