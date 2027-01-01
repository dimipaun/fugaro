package gitprov

import "context"

// Why the host's own settings let an author steer a follow-up.
const (
	ReasonWriteAccess     = "write_access"
	ReasonDefaultReviewer = "default_reviewer"
)

// HostTrust is what the host says about the authors of a pull request's comments.
type HostTrust struct {
	// Reasons holds the authors who count, by Comment.AuthorID.
	Reasons map[string]string
	// Refused is why the host would not answer: one line, never its response
	// body. Empty when it answered. Reasons found before it stand.
	Refused string
	// NotAsked is how many authors were past the adapter's cap.
	NotAsked int
}

// TrustReader is implemented by a provider whose host can say who has a say over
// the repository. An error is a passing failure, which may be asked again, and
// never means "nobody"; a definite refusal is HostTrust.Refused.
//
// It is not part of Provider: a host that cannot say counts nobody.
type TrustReader interface {
	HostTrust(ctx context.Context, comments []Comment) (HostTrust, error)
}
