// identityrepo.go answers one question: what a run's repository is.
//
// The repository is the canonical "<provider>/<owner>/<name>" the published
// policy is keyed by (projectpolicy.Canonical). The launcher names it, the
// ticket route validates it and the issuer signs it into the run identity as
// the frp claim (token.ClaimRepo, D3740), and every route resolves it here:
// from the claim where the identity carries one, and from the scope's table
// where it does not (the phase-1 fallback of R1). One resolution, so the
// pairing a route was admitted by and the run's own claim cannot disagree
// about one run.
//
// The table is a lookup for an installation and a FENCE for a workspace: a
// workspace member's table holds only the repositories the workspace owner
// declared for the calling job account, so a claim that disagrees with it is
// refused rather than allowed to widen it (R7). This file changes no route;
// it is the one place every reader that must move to the claim moves to
// (docs/credentials-identity-repo/repo-claim.md lists them).
package credsvc

import (
	"errors"
	"strings"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// ErrRepoUnresolved is the refusal of a run whose repository neither its claim
// nor the scope's table answers: no route serves it, and the caller answers
// its own refusal rather than guessing a name from the slug's text.
var ErrRepoUnresolved = errors.New("credsvc: the run's repository is unresolved")

// ErrRepoFence is the refusal of a claim that disagrees with a scope whose
// table is the owner's own fence: a workspace member's claim may not name a
// repository the workspace owner did not declare for the calling job account.
var ErrRepoFence = errors.New("credsvc: the claimed repository is not one the scope's table holds")

// ValidateRepoClaim holds a canonical repository claim to the rules the issuer
// signs it under (D3740): the form is a provider-qualified canonical name, with
// no wildcard, and it must hash to the run's slug. The slug is the identity's
// own (fs), so a claim whose name hashes to another slug is a run naming a
// repository that is not its own and is refused.
//
// The form is projectpolicy.Canonical's, which spells the provider and the
// repository exactly as the allow-list and task.Slug do (P5), and it is checked
// by re-deriving the canonical name rather than by a regex here: a name that is
// not already canonical (an upper-case segment, a trailing ".git") comes back
// different and is refused, and a "*" anywhere is refused with it, because
// Canonical's repository shape admits none. The value is never repeated in an
// error: it is caller text.
func ValidateRepoClaim(slug, name string) error {
	if name == "" {
		return errors.New("the repository claim names no repository")
	}
	provider, repo, ok := strings.Cut(name, "/")
	if !ok {
		return errors.New("the repository claim is not a canonical provider/owner/name")
	}
	canonical, err := projectpolicy.Canonical(provider, repo)
	if err != nil || canonical != name {
		return errors.New("the repository claim is not a canonical provider/owner/name")
	}
	got, err := task.Slug(provider, repo)
	if err != nil || got != slug {
		return errors.New("the repository claim does not hash to the run's repository slug")
	}
	return nil
}

// ResolveRepo answers the canonical repository a run's route acts on: the claim
// where the identity carries one, the scope's table where it is absent, and a
// refusal where neither answers.
//
// The claim is preferred because it is what phase 2 serves from (R1): a
// repository covered only by an allow_repos glob has no table row, and the
// signed name is the only place it is written. The table is the phase-1
// fallback, for an identity minted before the claim existed.
//
// fence says whether the table is the OWNER's fence rather than a lookup — a
// workspace member's table, which holds only the repositories the workspace
// owner declared for the calling job account. Where it is, the table is a bound
// and not a fallback: a claim that disagrees with it, and a slug it does not
// hold, are refused rather than served, so a claim can never widen what the
// owner declared (R7).
func ResolveRepo(claimed, slug string, table map[string]string, fence bool) (string, error) {
	tabled, hasTable := table[slug]
	if claimed == "" {
		if hasTable && tabled != "" {
			return tabled, nil
		}
		return "", ErrRepoUnresolved
	}
	if fence && (!hasTable || tabled != claimed) {
		return "", ErrRepoFence
	}
	return claimed, nil
}
