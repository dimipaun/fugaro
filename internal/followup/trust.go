// Package followup decides which pull request comments a follow-up run
// acts on, bounds and redacts them, and builds the follow-up's prompts and
// its comments.json. Every function here but NewNonce, which reads
// crypto/rand, is pure: no I/O, no logging.
package followup

import (
	"regexp"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
)

// The two providers' trusted-account ID forms. The grammar's home is
// config.validateFollowup; these mirror it because a project-wide list is
// written once, without a provider in hand, and the runner keeps the entries
// its repository's provider matches (R2). The forms never overlap, so an entry
// belongs to at most one provider.
var (
	githubTrustedID    = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)
	bitbucketTrustedID = regexp.MustCompile(`^[0-9]{1,10}:[0-9a-f-]{36}$|^[0-9a-f]{24}$`)
)

// ForProvider keeps the entries of a project-wide trusted list that are the
// run's own provider's form, dropping the other provider's. The list is one
// flat list for the whole project, so a repository trusts only the people its
// provider can match (R2); an entry that is no account ID at all was already
// refused where the node was decoded (A0). An unknown provider trusts nobody.
func ForProvider(ids []string, provider string) []string {
	var re *regexp.Regexp
	switch provider {
	case "github":
		re = githubTrustedID
	case "bitbucket":
		re = bitbucketTrustedID
	default:
		return nil
	}
	var out []string
	for _, id := range ids {
		if re.MatchString(id) {
			out = append(out, id)
		}
	}
	return out
}

// Why an author counts, as comments.json and the run record write it. The
// host's own reasons come from Trust.Host.
const (
	ReasonListed     = "listed"
	ReasonFugaroRole = "fugaro_role"
)

// ReasonText is a reason as a person reads it.
func ReasonText(reason string) string {
	if reason == ReasonFugaroRole {
		return "Fugaro role"
	}
	return strings.ReplaceAll(reason, "_", " ")
}

// Trust is who may steer a follow-up, by account ID: an author listed in the
// base branch's followup.trusted or holding a Fugaro role, who is also a
// collaborator (GitHub's author_association; always true on Bitbucket), or one
// the host itself vouches for. Never the pull request's author, which on a
// pull request Fugaro opened is Fugaro's own identity.
type Trust struct {
	IDs   map[string]bool
	Roles map[string]bool
	// Host maps an account to the host's reason. It needs no association:
	// GitHub's can miss a private member.
	Host       map[string]string
	PRAuthorID string // Fugaro's own identity on a PR it opened: always dropped as self
}

// NewTrust is the trust rule for pull request pr under the base branch's
// followup settings f. A nil or empty trusted list trusts nobody.
func NewTrust(f config.Followup, pr gitprov.PRInfo) Trust {
	ids := make(map[string]bool, len(f.Trusted))
	for _, id := range f.Trusted {
		if id != "" {
			ids[id] = true
		}
	}
	return Trust{IDs: ids, PRAuthorID: pr.AuthorID}
}

// Allows reports whether c's author may steer the follow-up.
func (t Trust) Allows(c gitprov.Comment) bool { return t.Reason(c) != "" }

// Reason is why c's author may steer the follow-up, "" when they may not.
// When the pull request's author is unknown, nobody may: Fugaro's own
// identity can't then be told apart from a trusted ID.
func (t Trust) Reason(c gitprov.Comment) string {
	switch {
	case t.PRAuthorID == "" || c.AuthorID == "" || t.isSelf(c):
		return ""
	case t.IDs[c.AuthorID] && c.Collaborator:
		return ReasonListed
	case t.Roles[c.AuthorID] && c.Collaborator:
		return ReasonFugaroRole
	}
	return t.Host[c.AuthorID]
}

// isSelf reports whether c was posted by Fugaro's identity: the adapter
// says so, or the author is the pull request's author. The second holds
// even when the identity lookup failed, so the repository token's
// identity, which every first run's agent holds, can never steer a
// follow-up.
func (t Trust) isSelf(c gitprov.Comment) bool {
	return c.Self || (t.PRAuthorID != "" && c.AuthorID == t.PRAuthorID)
}
