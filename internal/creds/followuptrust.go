package creds

// The follow-up trust route's wire (docs/followup-trust/contract.md): a run asks
// which commenters hold a role on its own repository. These are the service's
// decode and encode targets too.

const (
	// FollowUpTrustPath is the run route.
	FollowUpTrustPath = "/v1/followup/trust"
	// MaxFollowUpTrustIDs is the most account IDs one request may hold.
	MaxFollowUpTrustIDs = 100
)

// FollowUpTrustRequest holds account IDs on the host of the run's repository,
// which the run identity names.
type FollowUpTrustRequest struct {
	IDs []string `json:"ids"`
}

// FollowUpTrustAnswer holds the asked IDs that count, and those linked to
// exactly one person whatever their role. It names no role, address or person.
type FollowUpTrustAnswer struct {
	Trusted []string `json:"trusted"`
	Linked  []string `json:"linked"`
}
