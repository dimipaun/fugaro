package credsvc

// The caller classes and the claim rule that makes a run identity a review
// one (docs/c39-review-identity/spec.md §3.3). A review run is placed by its
// run identity's claims, not by a class of its own.
//
// This file is SECURITY-SENSITIVE and is reviewed as such.

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// JobClass is the kind of job a verified caller's service account belongs to:
// the account's class, decided from the verified email claim and never from
// the caller's own X-Fugaro-Run-Job header (spec §2.1). One service account
// is dedicated to one Cloud Run job, so the account is the job.
//
// It is internal to this package. It is not a field of the wire contract and
// not a field of the audit line: the act a line records is the route the
// caller asked for, which already says what the caller was doing, and no
// caller is told a class it can act on.
type JobClass string

const (
	// ClassMemberJob is a workspace member's job service account (Workspace's
	// member verifier): no route of an installation's own admits it, and a
	// workspace's routes read the member the account resolved to and not the
	// class.
	ClassMemberJob JobClass = "member"
	// ClassProfileJob is the ONE service account every profile job of an
	// installation runs as (spec item 5, C-RS's ProfileJobAccount, J2a): the
	// class F4's and F25's whole point, because the account proves only that
	// a profile job called and says nothing about which one (D3612). What the
	// call may reach is therefore the run IDENTITY's claim set and nothing the
	// account holds — its repository, its forge, its workflow, its purpose and
	// the profile job the launcher named — so a call of this class is served
	// only where its identity carries the claim set, and refused where it
	// carries none (callScope).
	//
	// The class exists only where the account does: a deployment that names no
	// project has no such account and no caller belongs to it (AuthConfig's
	// own derivation).
	ClassProfileJob JobClass = "profile"
)

// ReviewOf holds a verified run identity to the review claim rule (spec §3.3):
// it pushes nothing and it reviews at least one pull request.
//
//   - fb absent or empty. A review run pushes nothing, and an artifact run
//     satisfies this too — which is why the second half exists. A coding run
//     does not, and a coding run launched into the review job is REFUSED here
//     rather than downgraded to a review: the identity it carries is a
//     different act, and answering it as a review would hand the read-only set
//     to a run that meant to push.
//   - fpr present and non-empty. This is what tells a review identity from an
//     artifact identity, which pushes nothing and writes no pull request
//     either. branchClaims admits an fpr that is present and empty (it reads
//     the claim's shape, not its meaning), so the emptiness is caught here.
//
// The refusal is an ErrUnverified, which is what makes it the wire's own
// unverified_run_identity and the status the two-identity check already
// answers with: no runner needs a new switch arm. It names the claim that
// failed and never its value — an fb and an fpr are the caller's own claim
// set, and the package's no-echo rule holds for them as it does for the kid.
func ReviewOf(id Identity) error {
	if id.Branch != "" {
		return fmt.Errorf("%w: the run identity carries a branch, so it is a run that pushes and not a review", ErrUnverified)
	}
	if len(id.PRs) == 0 {
		return fmt.Errorf("%w: the run identity names no pull request, so it is not a review of one", ErrUnverified)
	}
	return nil
}

// ReadOnlyRunOf holds a verified run identity to the part of the claim rule
// every read-only run shares: it pushes nothing. A run that reviews no pull
// request (a diagnosis or an artifact, launched into the review job) is served
// the reads the class serves, which are the read-only set and never the write
// set, so the pull request is not asked here; the route that signs a verdict
// asks it (ReviewOf). A branch is refused as ReviewOf refuses it, so a coding
// run is never served as a read-only one.
func ReadOnlyRunOf(id Identity) error {
	if id.Branch != "" {
		return fmt.Errorf("%w: the run identity carries a branch, so it is a run that pushes and not a review", ErrUnverified)
	}
	return nil
}

// mintPermissions is the permission set a mint is issued with, and the whole of
// D1065 as F6 amends it: the CLAIM SET's purpose chooses it, and no shape gets a
// third answer.
//
// The purpose is the one the run's own claim set names (identitywire.Purpose),
// and not the class of the account the run claims from: a review is a run
// launched on an ordinary job whose identity says `review` (spec item 7), so a
// review run is served CSR1's read-only set wherever it runs, and a coding run
// is served the run's own set wherever it runs.
//
//   - A coding run gets github.RunTokenPermissions() — the exported spelling of
//     the set internal/gitprov/github's own provider mints with, so the
//     service's tokens and the in-job ones are the same reach. A shared coding
//     caller keeps it untouched (F5, C3.9's coding half, B5.1): what the shared
//     class buys at this endpoint is the pairing, not a narrower set, and the
//     reach of the token stays the one repository the pairing resolved.
//   - A review run gets github.ReviewTokenPermissions, the spelling
//     internal/gitprov/github exports for it and not a second one written here.
//     What such a run's token would otherwise carry is the WRITE set of the very
//     repository the review is about (the push and the pull request it opens),
//     which is the one reach the review-only variant exists to not have (O1).
//
// The claim rule is read as well as at the pairing, and it is the same rule read
// for this function's question: a review purpose on an identity of any other
// shape — one that carries a branch — is a coding run
// whose claim set says review, and it is refused here rather than served either
// set.
//
// The class answers the other direction, and it answers two things: a class this
// service mints no installation token for is refused rather than served the
// run's set by falling through, and a REVIEW-class account whose claim set says
// `code` is refused with it, because a coding run is not launched into the
// review job and the one variant that exists to hold no write reach (O1) is
// never handed the write set by a claim of its own.
//
// The profile-job class mints the run's own set (I-RS, F5): its account carries
// no repository, so the reach is the claim set's — a token scoped to the scope's
// repository on the scope's forge — and the purpose the scope names still
// chooses between the two sets above, so a review of that class is answered
// read-only exactly as an ordinary job's review is.
func mintPermissions(id Identity, scope identitywire.RunScope) (map[string]string, error) {
	if scope.Purpose.ReadOnly() {
		if err := ReadOnlyRunOf(id); err != nil {
			return nil, err
		}
		return github.ReviewTokenPermissions(), nil
	}
	switch id.JobClass {
	case ClassProfileJob, ClassMemberJob:
		return github.RunTokenPermissions(), nil
	}
	return nil, fmt.Errorf("%w: the calling account is not one this service mints an installation token for", ErrUnverified)
}

// reviewAccountName is the account one review row's name stands for in the
// published policy: the account axis spells a profile's no-account job
// config.DefaultClaudeAccount (config.ReviewVariantAccount), and that name is
// the project's default account — the policy's own default_claude_account where
// it names one other than itself, and the unsuffixed account where it names
// none. Every other value is its own name, so a review job of a named account
// resolves to the account the policy's accounts block is already keyed by.
//
// It is the ONE mapping and never a second admission: what the resolved name is
// asked about is the same intersection every other caller is judged by (the
// repository's own node, the account's allow_repos and the project's
// allow-list, admittedAccounts), so the axis spelling reaches exactly the
// account default_claude_account names and no account beside it. The axis's two
// values that name no account at all — the project's own Anthropic key and the
// provider key — are not the default account and are returned as they are.
func reviewAccountName(shared *projectpolicy.Policy, account string) string {
	if shared == nil || account != config.DefaultClaudeAccount {
		return account
	}
	// A policy that names no default, or names the unsuffixed account itself,
	// says what the axis already says: the account is this one.
	if def := shared.DefaultClaudeAccount; def != "" && def != config.DefaultClaudeAccount {
		return def
	}
	return account
}

// reviewSigningAccount is the account a review row's review-signing entry is
// at: the row's own spelling read through the published policy
// (reviewAccountName), which is the name the run is served as (candidatesFor)
// and the name the run's task carries (internal/cli's reviewAccount). A key read
// under the axis's own spelling instead would be an entry no fix round of that
// run ever asks the verify route about, and every launch of one would be refused
// as a signature that is not the account's.
//
// A policy this cannot read answers with the spelling it was given rather than
// refusing: the pairing of the same call has already read that policy and
// refuses the call when it cannot be read, so nothing reaches here on one — and
// the key read that follows fails closed either way, which is what keeps this
// fold able to be missing and never wrong.
func (s *Server) reviewSigningAccount(ctx context.Context, account string) string {
	shared, found, err := scopeOfCall(ctx, s).Policy().Shared(ctx)
	if err != nil || !found {
		return account
	}
	return reviewAccountName(shared, account)
}

// pairProfileJob is the profile-job class's pairing: the one check the class's
// account permits, which is that the run identity carries a repository claim.
//
// It is one check and nothing more, by design: a profile job's account names
// no repository and no profile (spec item 5, D3612 — one account for every job),
// so there is nothing of the account's to hold the identity to. What may be
// reached is the identity's claim set, and that is checked where the claim set
// is read (callScope): a call of this class carries no claim set and is served
// nothing, which is the fail-closed answer for the class whose account proves
// only that a profile job called.
func (s *Server) pairProfileJob(id Identity) (string, error) {
	canonical, err := ResolveRepo(id.Repo, id.Slug, nil, false)
	if err != nil {
		return "", fmt.Errorf("%w: the run identity's repository is not one this installation's jobs serve", ErrUnverified)
	}
	return canonical, nil
}

// refusePairing answers a pairing refusal with the contract's own vocabulary:
// a pairing that could not be made is an unverified run identity (the same
// status and type the per-repository class's binding refusal carries, because
// it is the same question about the same run), and state the service could not
// read is the state being unavailable — a refusal the run halts on, never a
// fallback (D143).
func (s *Server) refusePairing(ctx context.Context, w http.ResponseWriter, id Identity, purpose, credential string, err error) {
	status, typ := StatusUnverified, ErrorUnverifiedRunIdentity
	if errors.Is(err, ErrUnavailable) {
		status, typ = StatusUnavailable, ErrorStateUnavailable
	}
	s.refuseCall(ctx, w, id, purpose, credential, "", status, typ, err.Error())
}
