package credsvc

// The review class (C3.9a): the third kind of caller this service admits, the
// repository table that pairs it with a run, and the claim rule that makes a
// run identity a review one (docs/c39-review-identity/spec.md §2, §3).
//
// Two classes were enough while every job of an installation was either a
// per-repository job (its service account is derived from the repository's
// slug and the workflow, so the account names the repository its runs are of)
// or a shared project job — one job for several repositories, whose account
// names no repository at all, admitted for the repositories the profile it
// serves is bound to (pairShared, C3.9's coding half). The
// review-only variant (docs/cloud-senior-review/ CSR7) is a third: one job per
// (profile, account) of the published policy, whose account names no
// repository at all — so the comparison every other caller's call is bound by
// (ja.Slug == id.Slug) cannot be made, and the pairing is the account's
// admission to the repository the run identity names (spec §3.2).
//
// This file is SECURITY-SENSITIVE and is reviewed as such. It holds the class
// the rest of the package branches on, the table the pairing resolves a slug
// through, and the one admission check the pairing makes — which is the
// cascade's own (admittedAccounts), not a second spelling of it.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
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
	// ClassRepository is a workflow job of one repository
	// (gcp.ServiceAccountID over the repository's slug and the workflow). It
	// is admitted to everything this service does: the model path, the mint
	// with the run's own permission set, and the operator's stop flag.
	ClassRepository JobClass = "repository"
	// ClassShared is a *coding* shared project job (gcp.ProjectServiceAccountID
	// over the published policy's profiles): admitted to the model path, to
	// the Bitbucket proxy route and to the mint for the identity's own
	// repository, when that repository is one its profile is bound to (G21)
	// and, on the proxy route, one the published block lists and proxies
	// (B5.3), and refused everywhere else. It is the same shape the review
	// half already pairs with, and for the reason F40 gives: a shared account
	// names no single repository the way a per-repository job's does, so the
	// binding is the identity's own repository plus the gates that admit it,
	// the row's list and the project's own answer for the profile
	// (pairShared). It is bound to the account Verify answered with, exactly
	// as the review class is: the identity's profile comes from the verifier's
	// own row and never from anything the caller sent.
	ClassShared JobClass = "shared"
	// ClassReview is the review-only variant of a project job, per
	// (profile, account): admitted to the mint, the sign and the model path
	// for its own account only, and refused everywhere else (spec §2.1).
	//
	// Its account names the ONE credential a call of the class is offered
	// (reviewCandidates), and that is what serves the call today: the class
	// reads the account to CHOOSE a credential, and the class's offering is
	// decided in cascade.go's arm and nowhere else. Reconciliation F47 is that
	// this class reach a model the way a run does — the model path's answer for
	// the run identity's repository, walked from the project's routing table —
	// and that walk is CS1's, whose own arm in cascade.go replaces the one
	// below; until it lands, a review job reaches a model no differently from
	// today.
	ClassReview JobClass = "review"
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

// ReviewVariantSuffix marks the review-only variant of a project job on the
// (profile, provider, account) axis: the same axis, the same job-name and
// service-account shapes (gcp.ProjectJobName, gcp.ProjectServiceAccountID),
// with this on the account segment.
//
// The two functions below are here because the service and the deployer must
// spell the variant's names the same way: the accounts this service admits are
// the accounts internal/infra/projectjobs.go creates (CSR7), and a second
// spelling would be a service that admits an account nobody deployed or, worse,
// refuses the one that exists.
//
// The suffix itself is config.ReviewVariantSuffix's, which the account-name
// rule needs (config refuses an account whose own name ends in it, because it
// would derive the same job name and service account as another account's
// variant): one value, named once, and this is the service's name for it.
const ReviewVariantSuffix = config.ReviewVariantSuffix

// ReviewJobName is the review-only variant's Cloud Run job name for one
// (profile, provider, account) of the published policy's profiles. It is
// gcp.ProjectJobName's own derivation over the variant's axis, so the variant
// is one job per (profile, account) exactly as the coding job is, and its name
// cannot collide with the coding job's.
func ReviewJobName(profile, provider, account string) string {
	return gcp.ProjectJobName(profile, provider, account+ReviewVariantSuffix)
}

// ReviewServiceAccountID is the review-only variant's service account ID, the
// name ReviewJobName's job runs as.
func ReviewServiceAccountID(profile, provider, account string) string {
	return gcp.ProjectServiceAccountID(profile, provider, account+ReviewVariantSuffix)
}

// ReviewJobAccount is one review job: the service account it runs as, and the
// credential a call it makes is served by.
//
// The two are different names of the same thing. Email is what the caller is
// verified as — the account Cloud Run minted its ID token for, derived from
// the (profile, provider, account) triple. Account is what the *published
// admissions* speak: the name the shared node's accounts block is keyed by,
// which is the name the pairing looks the caller up under and the name of the
// ONE credential a review call is offered — a tier-A account's name, or one of
// the account axis's two values that name no account at all: the sentinel
// config.AnthropicKeyAccount, which names the project's own Anthropic API key
// and the bundle's tier-B entry, and config.ProviderKeyAccount, which names the
// project's provider key (docs/api-key-review, D1417 and AK6a). A caller cannot
// write either.
//
// The row's second half is the credential and not an admission only, which is
// where F47's shape is not yet reached: what would serve a call of the class is
// the model path's answer for the run identity's repository, and that walk is
// CS1's (ClassReview).
type ReviewJobAccount struct {
	// Email is the review job's service account, in the spelling the
	// deployment configured (AuthConfig.ReviewJobAccounts folds it for
	// matching and keeps this spelling for the identity and the audit line).
	Email string
	// Account is the account-axis value as the policy's accounts block spells
	// it. It is never empty: the axis spells the default account as the empty
	// string (config.ProjectJobAccounts) and the admissions spell it
	// config.DefaultClaudeAccount. It is a Claude account's name, or one of the
	// axis's two non-account values (config.AnthropicKeyAccount for the
	// project's own key, config.ProviderKeyAccount for the project's provider
	// key), neither of which is an account.
	Account string
}

// ReviewJobAccountsFor computes the service accounts of the installation's
// review-only jobs: one per (profile, provider, account) the published policy
// publishes, derived exactly as CSR7 deploys them
// (ReviewServiceAccountID over config.ProjectJobAccounts' axis, the one
// function the deployer, the launcher and the runner share for a profile's job
// set).
//
// It mirrors SharedJobAccountsFor deliberately, down to its fail-closed shape:
// the set is computed from the *published policy* rather than listed, so an
// installation that publishes no profile for an account derives no review job
// for it, and an account the service admits is an account the deployer created.
// TestReviewAccountsAreTheNamesProjectJobsDeploys builds one installation both
// ways and requires the two answers to agree, and TestSharedAndReviewSetsAreDisjoint
// requires the two classes not to overlap — an account in both would be refused
// everywhere (verifyJob) and the review job could never mint. What the
// deployment holds and this derivation cannot is the implicit default job of an
// installation with no profiles at all (the paragraph after the axis's
// non-account values): the two sides agree over the profile-derived variants, and
// that one row is the deliberate difference.
//
// The account name is the one the admissions speak, and the axis spells the
// default account as the empty string: that mapping is
// config.ProjectJobTokenAccount's, spelled here because the review job holds
// no token of its own to join (the variant mounts nothing under O1 — its model
// calls come here).
//
// The axis's two non-account values (config.AnthropicKeyAccount,
// config.ProviderKeyAccount) ride this loop like every other axis value: a
// profile that names one has a review-only variant the installation deploys for
// it, so the value is a review job whose ONE offered credential is the bundle
// entry the pairing looks up under that value rather than an account's token —
// which is exactly what this class is (D1417, and AK6a for the second value).
//
// It is the POLICY side of the deployed set and not the set the service starts
// with: AuthConfig.ReviewJobAccounts is the deployment's OWN table, the rows the
// installation's tfvars write into the service's environment
// (internal/infra's ProjectReviewJobs rendered as FUGARO_REVIEW_JOB_ACCOUNTS,
// internal/cli's credentialsServiceReviewJobAccounts), because this service
// builds its configuration from its environment and reads no policy (D143).
// The two agree over every profile-derived variant, and they differ by ONE row
// on purpose: an installation that has opted into the service and declares no
// profile at all deploys the single implicit default review job (internal/infra's
// implicitReviewVariant, the owner's requirement of 2026-11-13), whose triple no
// published profile states — so the deployment admits a caller of that job and
// this derivation, which reads profiles, cannot name it. What the row buys the
// caller is one gate further in, and that gate is the whole of what the row is
// worth: the pairing still requires the account to be admitted to the run
// identity's repository by the policy's own admissions (pairReview), which the
// runner places that job against and piece 2 of C1 carried
// (TestPairReviewAdmitsTheDefaultAccountWithNoProfiles, and the runner's
// implicitReviewCandidates for the placement). A profile-less project admits the
// default account through the accounts block its own publish derives from the
// repository's claude_accounts, so no row of this table ever admits a caller on
// its own.
func ReviewJobAccountsFor(p *projectpolicy.Policy, gcpProject string) []ReviewJobAccount {
	if p == nil {
		return nil
	}
	var out []ReviewJobAccount
	for _, name := range p.ProfileNames() {
		pr, err := p.ProfileFor(name)
		if err != nil {
			// A profile the policy itself cannot read is not a review job.
			// Decode refuses one, so this is unreachable through a published
			// node, and a reader that cannot be given a bad profile must not
			// invent an account name from it.
			continue
		}
		for _, account := range config.ProjectJobAccounts(pr.JobProfile) {
			out = append(out, ReviewJobAccountFor(name, pr.Provider, account, gcpProject))
		}
	}
	slices.SortFunc(out, func(a, b ReviewJobAccount) int { return cmp.Compare(a.Email, b.Email) })
	return slices.Compact(out)
}

// ReviewJobAccountFor derives ONE review job's row from the triple that names
// it — the same derivation ReviewJobAccountsFor makes for every profile the
// published policy holds, over the triple a *deployment* configured
// (internal/cli's credentialsServiceConfig reads the installation module's
// FUGARO_REVIEW_JOB_ACCOUNTS document, whose rows are exactly these three
// fields, because the service reads no policy at its start-up).
//
// It is one function and not two spells of the same names on purpose: the
// account a service admits has to be the account the deployer created
// (docs/c39-review-identity/spec.md §2.2's one derivation), and the two callers
// above are the deployment's document and the published policy — a second
// spelling of ReviewServiceAccountID or of the email shape would be a service
// that admits an account nobody deployed, or, worse, refuses the one that
// exists.
//
// The account segment is config.ReviewVariantAccount's mapping of the axis's
// value — the axis spells the default account as the empty string
// (config.ProjectJobAccounts) and the variant, and the admissions, spell it
// config.DefaultClaudeAccount — and it is that function rather than a second
// `if` here because it is the mapping the deployer builds the variant's name
// with and the one the pairing looks a review caller up under. The variant
// mounts no token of its own to join (O1), which is why this is not
// config.ProjectJobTokenAccount's.
func ReviewJobAccountFor(profile, provider, account, gcpProject string) ReviewJobAccount {
	name := config.ReviewVariantAccount(account)
	return ReviewJobAccount{
		Email:   serviceAccountEmail(ReviewServiceAccountID(profile, provider, name), gcpProject),
		Account: name,
	}
}

// RepositoryTableFor builds the installation's repository table: the slug a
// run identity carries (task.Slug) to the canonical repository name the
// published policy speaks (projectpolicy.Canonical), over the same input
// JobAccountsFor takes.
//
// Its rows are that function's read the other way round, and deliberately: the
// slug a review caller's run token carries is resolved by the table the
// per-repository callers are bound by, so a service cannot bind an account one
// way and resolve a slug another. The keys are the two derivations the run
// identity and the mint already use, and nothing here guesses: a slug the
// table does not hold is a refusal at the pairing (D1066), never a canonical
// name invented from the slug's own text.
//
// A row's WORKFLOW is not read: a row that names none is the job model's own
// repository row (J5c), which binds no caller and still names its repository,
// and the two rows of one repository resolve alike either way.
//
// The table holds the installation's own jobs and nothing else. A repository
// the project's policy admits but no job serves has no row, and a review call
// about it is refused — which is the same statement the per-repository class
// makes by having no account to call as.
func RepositoryTableFor(provider string, repos []RepoJob) (map[string]string, error) {
	out := make(map[string]string, len(repos))
	for _, j := range repos {
		slug, err := task.Slug(provider, j.Repo)
		if err != nil {
			return nil, fmt.Errorf("credsvc: repository table for %q: %w", j.Repo, err)
		}
		canonical, err := projectpolicy.Canonical(provider, j.Repo)
		if err != nil {
			return nil, fmt.Errorf("credsvc: repository table for %q: %w", j.Repo, err)
		}
		out[slug] = canonical
	}
	return out, nil
}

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
	case ClassRepository, ClassShared, ClassProfileJob:
		return github.RunTokenPermissions(), nil
	}
	return nil, fmt.Errorf("%w: the calling account is not one this service mints an installation token for", ErrUnverified)
}

// reviewAccount is the review row of the calling account: the table NewServer
// built, looked up by the FOLDED account.
//
// The two sides are spelled by two lists. The table is keyed by the folded
// email (NewServer), and the account Verify answers with is the VERIFIER's own
// spelling — so the lookup folds on the way in, exactly as the verifier folds a
// presented claim, and a deployment that spelled the two lists in different
// cases pairs its caller rather than refusing it for a reason no operator could
// read. Folding either side alone leaves the other direction missing.
//
// An email that cannot be folded is a miss and not an error: verifyJob could
// not have answered a class for one (it folds the claim the same way), so the
// refusal it produces is fail-closed and unreachable through ServeHTTP.
func (s *Server) reviewAccount(email string) (ReviewJobAccount, bool) {
	folded, ok := foldEmail(email)
	if !ok {
		return ReviewJobAccount{}, false
	}
	ra, ok := s.review[folded]
	return ra, ok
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

// sharedAccount is the shared class's row of the calling account, looked up by
// the FOLDED account for the reason reviewAccount gives: the table is keyed by
// the folded email and the account Verify answers with is the verifier's own
// spelling, so folding on the way in is what pairs a deployment whose two lists
// disagree on case.
func (s *Server) sharedAccount(email string) (SharedJobAccount, bool) {
	folded, ok := foldEmail(email)
	if !ok {
		return SharedJobAccount{}, false
	}
	sa, ok := s.shared[folded]
	return sa, ok
}

// pairReview is the review class's pairing (spec §3.2 steps 1-3), and the
// answer is the canonical repository every check after it is made against: the
// repository is the run identity's own slug, the slug is resolved through the
// installation's table, and the caller's account must be admitted to that
// repository by the model path's own admission check.
//
// The admission it resolves is the account's and so is the credential the call
// is then offered (cascade.go's arm, reviewCandidates): this pairing is what
// decides which account a review call may be served by, and the account is the
// name of that credential. F47's shape — the account read for the admission
// alone, and the credential the model path's answer for the run identity's
// repository — arrives with CS1's walk (ClassReview).
//
// The admission is admittedAccounts and not a read of the repository's child
// node: the child names the accounts an administrator admitted, and the
// intersection also requires the shared node to define the account and to
// offer it to this repository. Reading the child alone is the narrower
// spelling that keeps admitting a repository the owner withdrew with `fugaro
// project repos rm` — that command takes the repository out of the project's
// allow-list and does not touch its child — so the pairing takes the whole
// intersection and no second implementation of O4 exists.
//
// An absent child is an empty admission and never an error (a repository
// admitted to nothing is admitted to nothing); an unreadable child or node is
// a refusal, because fail closed is a refusal and not a silent nothing.
func (s *Server) pairReview(ctx context.Context, id Identity) (string, error) {
	// Step 4 comes first: the claim rule is a fact about the run identity
	// alone, so it is asked before anything is read — before the table, before
	// the admissions and, because the pairing runs in ServeHTTP before the stop
	// flag and before the bundle, before both of those too. Its refusal is an
	// ErrUnverified through refusePairing and so a refusal this service records
	// once: asking it inside Verify, which returns an empty Identity on the way
	// out, was a refusal with no line at all.
	if err := ReadOnlyRunOf(id); err != nil {
		return "", err
	}
	ra, ok := s.reviewAccount(id.JobAccount)
	if !ok {
		// The verifier answered a class this service's own table does not
		// hold: the two lists are configured together, so this is a
		// deployment that disagrees with itself, and the safe answer is the
		// refusal rather than an account name guessed from the email.
		return "", fmt.Errorf("%w: the calling account is not one of this service's review job accounts", ErrUnverified)
	}
	canonical, ok := s.cfg.Repos[id.Slug]
	if !ok || canonical == "" {
		return "", fmt.Errorf("%w: the run identity's repository is not one this installation's jobs serve", ErrUnverified)
	}
	admitted, err := s.admittedAccounts(ctx, id, canonical)
	if err != nil {
		return "", fmt.Errorf("%w: the repository's admissions could not be read", ErrUnavailable)
	}
	// The account the caller is judged by is the one name it resolves to
	// (reviewAccountName): a review row of the axis's default spelling is served
	// as the account the policy's default_claude_account names, so the entry that
	// admits it — and the one that refuses it — is that account's own. A policy
	// that cannot be read here is a refusal and not a fallback to the spelling:
	// the fallback would be exactly the second account's list.
	shared, found, err := scopeOfCall(ctx, s).Policy().Shared(ctx)
	if err != nil || !found {
		return "", fmt.Errorf("%w: the repository's admissions could not be read", ErrUnavailable)
	}
	if !admitted[reviewAccountName(shared, ra.Account)] {
		return "", fmt.Errorf("%w: the calling account is not admitted to the run identity's repository", ErrUnverified)
	}
	return canonical, nil
}

// pairProfileJob is the profile-job class's pairing: the one check the class's
// account permits, which is that the run identity's repository is one this
// installation's table holds.
//
// It is pairReview's first step and nothing more, and the missing steps are the
// class's whole design rather than an omission: a profile job's account names
// no repository and no profile (spec item 5, D3612 — one account for every job),
// so there is nothing of the account's to hold the identity to. What may be
// reached is the identity's claim set, and that is checked where the claim set
// is read (callScope): a call of this class carries no claim set and is served
// nothing, which is the fail-closed answer for the class whose account proves
// only that a profile job called.
func (s *Server) pairProfileJob(id Identity) (string, error) {
	canonical, ok := installationRepos(s)[id.Slug]
	if !ok || canonical == "" {
		return "", fmt.Errorf("%w: the run identity's repository is not one this installation's jobs serve", ErrUnverified)
	}
	return canonical, nil
}

// pairShared is the shared class's pairing, and the answer is the canonical
// repository every check after it is made against (G21, F40): the repository is
// the run identity's own slug, the slug is resolved through the installation's
// table, and it must be one the calling job's profile admits.
//
// Two gates, and BOTH are needed. The row's own list is the deployment's
// statement of what this job was deployed for, and it is the published
// profile's allow_repos (SharedJobAccountFor). That list is not the verdict on
// its own — projectpolicy.ProfileAllowRepos says so in its own words: a
// profile's list may be wider than the project's spell for spell, and reading
// it alone "would admit every repository the project denies while the profile's
// own list is the wider of the two". The verdict is projectpolicy.Admits, the
// provider and the project's allow_repos and the profile's list together, and
// it is read live from the node the service already serves calls from: a
// repository the project never enrolled is refused here, where every route —
// the model path, tier B and the mint alike — is held to it, and not only where
// a tier-A credential would have been chosen.
//
// An unreadable node, and a profile the node does not define, are refusals and
// never a fallback to the row alone (D143): the row is the deployment's, and
// the project's own answer is the one that says a repository may be served.
//
// A repository neither list admits is refused: an empty list is a deny-all
// (projectpolicy.AdmitRepo), so a profile that names no repository serves no
// shared caller at all — fail-closed, and the same answer an unbound account
// gets.
func (s *Server) pairShared(ctx context.Context, id Identity) (string, error) {
	sa, ok := s.sharedAccount(id.JobAccount)
	if !ok {
		// The verifier answered a class this service's own table does not
		// hold: the two lists are configured together, so this is a deployment
		// that disagrees with itself, and the safe answer is the refusal
		// rather than a profile guessed from the email.
		return "", fmt.Errorf("%w: the calling account is not one of this service's shared project job accounts", ErrUnverified)
	}
	canonical, ok := s.cfg.Repos[id.Slug]
	if !ok || canonical == "" {
		return "", fmt.Errorf("%w: the run identity's repository is not one this installation's jobs serve", ErrUnverified)
	}
	if !projectpolicy.AdmitRepo(sa.Repos, canonical) {
		return "", fmt.Errorf("%w: the run identity's repository is not one the calling job's profile is bound to", ErrUnverified)
	}
	p, found, err := s.cfg.Policy.Shared(ctx)
	if err != nil || !found {
		return "", fmt.Errorf("%w: the project's policy could not be read, so the repository's admission could not be checked", ErrUnavailable)
	}
	admits, err := p.Admits(sa.Profile, canonical)
	if err != nil {
		// The row names a profile the published node does not define: the
		// deployment and the project's document disagree, and a repository is
		// never admitted by a profile nobody defines.
		return "", fmt.Errorf("%w: the calling job's profile is not one the project's policy defines", ErrUnavailable)
	}
	if !admits {
		// Which gate closed is not this sentence's business, and deliberately
		// not: the project's enrollment, the profile's own list and the
		// profile's provider are one verdict (projectpolicy.Admits), and a
		// caller that is not of that profile is told the same thing whichever
		// of the three answered no — an operator has AdmissionRefusal's own
		// sentence for the reason, where the fix is.
		return "", fmt.Errorf("%w: the run identity's repository is not one the project admits on the calling job's profile", ErrUnverified)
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
