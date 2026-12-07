// Package credsvc is the credentials service: the one process that holds an
// installation's model credentials and hands them to a run's own gateway
// (docs/credentials-service/implementation-plan.md, spec.md and
// reconciliation.md). It is deployed separately from every job (D146, D147),
// a job reaches it with its own service account's Google ID token, and the
// run it acts for is proved by the run's budget identity (D134).
//
// This file is the service's front door: nothing else in the package may act
// on a call before Authenticator.Verify has admitted it. It is
// SECURITY-SENSITIVE and is reviewed as such; three properties are the whole
// of it, and a test pins each:
//
//   - the caller is an installation job service account, not merely an
//     identity that Cloud Run IAM let in: its ID token's signature is checked
//     against Google's own certificates, and its email claim against the
//     installation's job service accounts (the owner's answer of 2026-10-19),
//     which the *shared* project jobs' own table answers too (C3.9's coding
//     half): one of those is a job of several repositories, so its account is
//     admitted for the repositories the profile it serves is bound to and for
//     no other. That last check is decided from the verified email and never
//     from the caller's own X-Fugaro-Run-Job header: one service account is
//     dedicated to one Cloud Run job, so the email is what says which job
//     called, while the header is text the caller chose. The same email
//     answers the account's class — per-repository, shared or review
//     (review.go) — which is what the rest of the call branches on;
//   - the run identity is a Firebase ID token this installation's project
//     issued, signed by a key Google publishes, for uid r~<slug>~<run>, with
//     its fx claim still ahead of us (D134);
//   - the run has not ended, which is read from the write-once
//     outcomes/$day/$slug/$run and never from agents/<slug>/<run> — the rules
//     give the run's own token .write on the registry entry, so a hostile
//     agent can rewrite or recreate it and it proves nothing (review finding
//     W2).
//
// No value a caller presents is ever echoed: an error names what is wrong
// with the identity, never the token, and never the caller's own text. That
// includes the key id inside a token, which is caller text like any other and
// is 8 KiB of attacker-chosen bytes if the caller wants it to be — so a
// refusal says the key id is not one Google publishes and does not repeat it
// (a test pins that).
package credsvc

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/task"
)

// The refusals. Each is a sentinel so a caller can answer the wire contract's
// error type without reading a message: an unverified run identity, an
// unverified caller, and state the service cannot read (which is a refusal
// too — D143's "unreachable waits, then halts, and never falls back").
var (
	// ErrUnverified is a run identity this service does not admit.
	ErrUnverified = errors.New("credsvc: the run identity is not verified")
	// ErrUnverifiedJob is a caller this service does not admit.
	ErrUnverifiedJob = errors.New("credsvc: the job identity is not verified")
	// ErrUnavailable is the service being unable to read the state the check
	// needs. It is not an admission and not a refusal of the caller.
	ErrUnavailable = errors.New("credsvc: the state the identity must be checked against is unavailable")
	// ErrUnknownKeyID is a token whose key id Google does not publish. It is
	// a refusal of the token, not a failure of the service: the key set was
	// read and does not hold it.
	ErrUnknownKeyID = errors.New("credsvc: no published key for the token's key id")
)

// RunEnded is the refusal of a run whose write-once outcome is written: the
// run has ended, so its identity is not honoured any more. It is an
// ErrUnverified — errors.Is reads it as one, and its sentence is the one
// checkLive wrote before this type existed, so a caller that only knows
// ErrUnverified reads exactly what it read before — and it carries the two
// things the refusal itself does not need but its *handler* does.
//
// It exists because a run's end is the one moment the run's nodes under
// `creds/` can be removed, and this is the only place the pair is read from a
// verified identity rather than from the caller's own text (review finding
// N4: C1.9 writes `creds/current/<slug>/<run>` and `creds/leases/<slug>/<run>`
// and nothing ever removes them, so the subtree grows with every run the
// project has ever had). Slug and Run here are the verified `fs` and `fr`
// claims — the same strings the path builders are given — and neither is a
// credential: a slug, a run id and a credential name are what the service
// records, and a value is what it never records.
//
// The message does not name them: a refusal is the caller's text to display,
// and the pair is for the handler's own bookkeeping.
type RunEnded struct {
	Slug string
	Run  string
}

// Error is the sentence checkLive's refusal carried before this type existed,
// word for word, because a test and a run's halt message both read it.
func (e *RunEnded) Error() string {
	return fmt.Sprintf("%s: the run has ended: its outcome is written", ErrUnverified)
}

// Unwrap is what makes this an ErrUnverified: every caller that refuses an
// unverified run refuses an ended one the same way, and only a caller that
// looks for the type (the handler, for N4) tells them apart.
func (e *RunEnded) Unwrap() error { return ErrUnverified }

const (
	// maxTokenBytes bounds a presented token before it is parsed.
	maxTokenBytes = 8 << 10
	// maxKeysBytes bounds Google's published key set.
	maxKeysBytes = 1 << 20
	// clockSkew is how far ahead of our clock a token's iat may be.
	clockSkew = 2 * time.Minute
	// maxRunDays bounds the liveness scan. A run's identity lives until its
	// fx, which token.validate holds to at most 30 days from the mint, so a
	// run that is live now cannot have been launched more than 30 days ago
	// (plus a day of day-number rounding, and the scan's own extra day above
	// today, so at most 34 reads). A run id claiming an older launch
	// is refused rather than scanned: the scan is one database read per day,
	// and an identity that could ask for thousands of them is not one this
	// service admits.
	maxRunDays = 32
	// keyCacheDefault and the bounds around Google's Cache-Control.
	keyCacheDefault = time.Hour
	keyCacheMin     = time.Minute
	keyCacheMax     = 24 * time.Hour
)

// Request is what a call to the service presents: the run's budget identity,
// the Google ID token Cloud Run IAM admitted, and the job the run is in (the
// wire contract's headers; wire.go).
type Request struct {
	// RunIDToken is HeaderRunIdentity: the run's Firebase ID token.
	RunIDToken string
	// JobIDToken is the Authorization header's bearer token: the job service
	// account's Google ID token.
	JobIDToken string
	// Job is HeaderRunJob: the Cloud Run job the run reports it is in. It is
	// the caller's claim, held to the job-name rule (ValidJobName — the shape
	// every Cloud Run job of this installation has, which is narrower than the
	// header rule because the value is recorded and displayed; review finding
	// m3) and recorded, and nothing is decided from it (which job called is
	// JobAccount's, in Identity).
	Job string
}

// Identity is a verified run: who is spending, on what, and until when.
type Identity struct {
	// Slug is the repository's slug (the fs claim).
	Slug string
	// Repo is the canonical "<provider>/<owner>/<name>" the launcher signed
	// into this identity as the frp claim (D3740), re-validated here
	// (ValidateRepoClaim) and empty on an identity that carries none — every
	// launcher of the release behind, whose repository is resolved from the
	// scope's table instead (ResolveRepo, R1).
	Repo string
	// Run is the run id (the fr claim).
	Run string
	// Project is the Fugaro project (the fp claim), which must be this
	// installation's.
	Project string
	// FX is when the identity stops being honoured (the fx claim). Until an
	// outcome is written it is the only bound on a replayed token (W2).
	FX time.Time
	// Launcher is the identity that minted the run (the rb claim).
	Launcher string
	// Branch is the branch this identity may push (the fb claim): its own
	// branch on a first run, the branch it continues on a follow-up. Empty on
	// an identity minted without the claim — an older launcher's, or a review
	// or artifact run, which pushes nothing (G6).
	Branch string
	// PRs are the pull requests this identity may write (the fpr claim): the
	// one a follow-up continues, or the one to four a review run reviews.
	// Empty when it writes none.
	PRs []int
	// ContextRepos are the repositories this run READS and never writes (the
	// fcr claim, C5a): the context repositories the launch recorded, which this
	// service is the reader of because it cannot read the task and the task
	// file is writable by the job (D613/F17). They are the boundary the context
	// mint is held to — a request naming any other repository is refused — and
	// they are held to their own rule here (contextRepoClaims) rather than
	// trusted, because this service reads a signature and not the launcher's
	// intent. Empty on an identity minted without the claim, which is every
	// launcher before C5a and every run that named no context repository.
	ContextRepos []string
	// Job is the Cloud Run job the run reported — the caller's claim, which is
	// why JobAccount, the verified service account, is the one of the two that
	// identifies the job — and JobAccount is the account that called: the
	// audit line's "who" (C1.13). JobClass is which kind of job that account
	// belongs to (review.go), decided from the verified email in verifyJob:
	// the class the rest of the call branches on, and the one field of this
	// struct that is not a fact about the run.
	Job        string
	JobAccount string
	JobClass   JobClass
	// Profile is the published job profile the calling job belongs to, and it
	// is a fact about the shared class alone (C3.9's coding half, G21): a
	// shared project job is deployed per (profile, provider, account), so the
	// call it makes is bound to the repositories that profile serves and may
	// be served by the accounts the profile names — the profile is the join
	// between the two, and it is what verifyJob answers beside the class. It
	// is empty for every other class: a per-repository job's account names a
	// repository and no profile, and a review job's row carries the value of
	// the account axis its call is served by instead.
	Profile string
	// Workflow, Purpose and ProfileJob are the run-scope claim set the
	// launcher's ticket minted into this identity (C-RS, RS7: the fw, fpu and
	// fpj claims). They are the ONLY place the service can read what a run is
	// for — a profile job carries no workflow and no repository in a table, and
	// a job name is hashed and names nothing back — so the run-scope source
	// answers out of these and out of nothing the calling account holds
	// (runScope.go).
	//
	// All three are optional and are read as they stand: a launcher of the
	// release behind mints none of them, and an identity that names none is
	// served by the account's own row (callScope's release-behind path). A
	// claim that is PRESENT and of a shape this contract does not have is
	// refused rather than read as none, the rule fcr and fpr keep: the two
	// answers differ, and the one a launcher meant is not this service's to
	// guess.
	Workflow string
	// Purpose is whether the run codes or reviews (fpu).
	Purpose string
	// ProfileJob is the profile job the launcher landed the run on (fpj),
	// `fugaro-p-<profile>-<entry>` — the launcher's word, which the pairing
	// holds to the policy's own mapping (D3612).
	ProfileJob string
	// BuildID and BuildRepositories are what a BUILD's proxy call carries
	// instead of the run identity above (B1, rule 9): the build id the call
	// named and the repositories the pairing recorded for that id. A build is
	// not a run of this installation and is a job of no repository, so Run,
	// Job, Branch and PRs are empty on such an Identity — and Slug is not a
	// claim either: the proxy's own admission fills it with the canonical
	// repository THIS call is served for, out of BuildRepositories, before the
	// rules see the request.
	//
	// BuildID is not a boundary and is never treated as one: a project has one
	// build identity (B5), so every build of it holds the same ID token and can
	// name another build's id. What bounds the call is BuildRepositories —
	// which the service wrote from the entry's own published map — and the
	// read-only class a build is served as (proxyIdentity).
	BuildID           string
	BuildRepositories []string
}

// KeySource returns the RSA public key a token's kid names. A kid that is not
// in the set is ErrUnknownKeyID; a set that could not be read is ErrUnavailable.
type KeySource interface {
	Key(ctx context.Context, kid string) (*rsa.PublicKey, error)
}

// OutcomeReader answers whether a run's write-once outcome exists on a day.
// It reads outcomes/$day/$slug/$run and nothing else: that node is written
// once and no run token can rewrite or delete it (the rules' RUN && DAYOK &&
// !data.exists()), which is what makes it evidence a run has ended.
type OutcomeReader interface {
	OutcomeExists(ctx context.Context, day int64, slug, run string) (bool, error)
}

// Getter is the one database call the outcome reader needs; *rtdb.Client is
// one.
type Getter interface {
	Get(ctx context.Context, path string, out any) (found bool, err error)
}

// RTDBOutcomes reads the outcomes from the installation's database, as the
// service's own account. It is a read of one node per day of a run's life,
// and it is the only read this package makes of the installation's state.
type RTDBOutcomes struct {
	DB Getter
}

// OutcomeExists is the OutcomeReader over budget.PathOutcome: the day is the
// UTC epoch day the rules' TODAY computes, and the path escapes slug and run
// exactly as the writer did.
func (o RTDBOutcomes) OutcomeExists(ctx context.Context, day int64, slug, run string) (bool, error) {
	if !token.ValidSegment(slug) || !token.ValidSegment(run) {
		// budget.PathOutcome panics on an empty segment; a reader is not the
		// place to find that out.
		return false, errors.New("credsvc: the run's slug or run id is not a usable database path segment")
	}
	var raw json.RawMessage
	found, err := o.DB.Get(ctx, budget.PathOutcome(day, slug, run), &raw)
	if err != nil {
		return false, fmt.Errorf("reading %s: %w", budget.PathOutcome(day, slug, run), err)
	}
	return found, nil
}

// GcloudAudience is the audience a plain `gcloud auth print-identity-token`
// mints into a USER account's ID token: gcloud's own OAuth client id, and not
// this service's URL. The classes that are PEOPLE admit it — the person class
// (VerifyReadCaller and VerifyPersonCaller, the owner's ruling of 2026-11-04)
// and the launcher class (VerifyLauncher, D1938) — and no class that is not
// one of the people does: `gcloud auth print-identity-token --audiences=…` is
// refused outright for a user account ("Invalid account type for --audiences.
// Requires valid service account"), so a person cannot mint a token for this
// service's URL at all, and without this neither people class could admit
// anybody.
//
// The tradeoff, stated where the check lives: a token with this audience is not
// scoped to this service. It is a bearer token for gcloud's own client id, it
// is valid for about an hour, and Cloud Run's own front door already accepts it
// for an invoker — a Cloud Run service the person holds run.invoker on admits
// it whatever audience its own code expects. So the audience check on this
// class buys nothing beyond what the email list and email_verified buy: it is
// this service's check of WHO called, and the replay window is the token's own
// hour, exactly as it is for a job's token. What it is NOT is a widening of any
// other class: job, review, verifier and coordinator callers still have to
// present a token minted for this service's own URL, and a token for this
// audience is refused on every route but the two read mints and the launcher
// class's two, the grant route and the intake (DS1.3, DS2.1).
const GcloudAudience = "32555940559.apps.googleusercontent.com"

// ADCAudience is the audience a person's Application Default Credentials mint
// into an ID token: gcloud's own ADC OAuth client id, which is what the
// refresh-token exchange at Google's token endpoint answers (internal/cli's
// person mint), and not this service's URL. It is an identifier and not a
// secret — it is in every ADC login URL — and the classes that are PEOPLE
// admit it exactly as they admit GcloudAudience: the person class
// (VerifyReadCaller and VerifyPersonCaller) and the launcher class
// (VerifyLauncher), on the same routes and no others.
//
// Why it is admitted, and it is a person's own requirement: a gcloud LOGIN and
// a person's ADC expire separately, so a machine whose Workspace session has
// been re-authenticated has fresh ADC and an expired gcloud login.
// `gcloud auth print-identity-token` reads the gcloud login and not the ADC, so
// a person minting with it has to log in again every day; minting from the ADC
// refresh token is what makes `gcloud auth application-default login` alone
// enough to launch.
//
// The tradeoff, stated where the check lives, and it is GcloudAudience's: a
// token with this audience is not scoped to this service. It is a bearer token
// for gcloud's ADC client id, it is valid for about an hour, and Cloud Run's
// own front door already accepts it for an invoker — a Cloud Run service the
// person holds run.invoker on admits it whatever audience its own code
// expects. So the audience check on these classes buys nothing beyond what the
// email list and email_verified buy: it is this service's check of WHO called,
// and the replay window is the token's own hour, exactly as it is for a job's
// token. What it is NOT is a widening of any other class: job, review, verifier
// and coordinator callers still have to present a token minted for this
// service's own URL, and a token for this audience is refused on every route
// but the two read mints and the launcher class's two, the grant route and the
// intake.
const ADCAudience = "764086051850-6qr4p6gpi6hn506pt8ejuq83di341hur.apps.googleusercontent.com"

// AuthConfig is the service's identity configuration. Everything a check
// depends on is required: a service that cannot check one of these does not
// start, because the alternative is a service that admits what it cannot
// check. SharedJobAccounts and ReviewJobAccounts are the two sets that may be
// empty, and an empty one is a statement — this installation has no shared
// project job, or no review job.
type AuthConfig struct {
	// Project is the Fugaro project (fp), e.g. "fugaro".
	Project string
	// FirebaseProject is the Firebase project whose ID tokens are accepted:
	// the aud and the iss of a run's identity. It is not the Fugaro project:
	// the launcher puts the Fugaro project in fp (internal/cli's launch) and
	// Firebase issues the token for its own project id.
	FirebaseProject string
	// Audience is the audience every caller's Google ID token must carry —
	// the service's own URL, which is what Cloud Run IAM checked it against.
	// The two classes that are people — the person class and the launcher
	// class — also admit GcloudAudience and ADCAudience, the two audiences a
	// person's own mint carries; which classes check what is
	// readCallerClass's and checkCallerAudience's, and those constants' doc
	// comments state why those classes can afford it.
	Audience string
	// JobAccounts are the installation's per-repository job service accounts,
	// by email: the identities that may call the service at all (the owner's
	// answer of 2026-10-19). One service account is dedicated to one Cloud Run
	// job (internal/backend/gcp's ServiceAccountID), so a verified email here
	// is also what says which job a call comes from.
	//
	// Each must be a printable ASCII email address, and a claim is matched
	// against them by ASCII lower case (foldEmail): an address that is not
	// ASCII, or two entries that are the same address in different cases, is a
	// configuration error rather than a gate. The spelling configured here is
	// what Identity.JobAccount carries and what the audit line writes, so the
	// "who" an operator reads is the "who" they configured.
	JobAccounts []string
	// Keys is Google's published key set for Firebase ID tokens: the run
	// identities this service admits.
	Keys KeySource
	// JobKeys is Google's published key set for Google ID tokens: the callers
	// this service admits (GoogleOAuthCertsURL). It is a second source
	// because the two token kinds are signed by different Google keys, and
	// because checking the caller's signature here means the service does not
	// depend on its ingress having enforced IAM for the *identity* check to
	// mean anything — only for the request to have arrived at all.
	JobKeys KeySource
	// Outcomes reads the write-once outcomes.
	Outcomes OutcomeReader
	// SharedJobAccounts are the installation's shared project jobs
	// (internal/backend/gcp's ProjectServiceAccountID over the published
	// policy's profiles), each bound to the profile it serves (C3.9's coding
	// half, D2078, G21). A caller whose verified email is one of them is of
	// the shared class: admitted on the model path for the identity's
	// repository when it is one of the row's, served on the Bitbucket proxy
	// route for that repository when the published block lists it and proxies
	// it (B5.3), admitted to the GitHub mint under the run's own permission
	// set, and refused everywhere else.
	//
	// It is asked about the *verified* email claim, never about the
	// X-Fugaro-Run-Job header: the header is the caller's own text, and a gate
	// a caller can satisfy — or escape — by writing a header is not a gate.
	// One account is dedicated to one Cloud Run job, so the email is the
	// signal a caller cannot forge. An installation with no shared project
	// jobs has an empty set, which is the fail-closed state every installation
	// is in until its deployment renders the rows; a caller whose account is
	// in both this set and JobAccounts is refused, because the two classes do
	// not have the same routes.
	SharedJobAccounts []SharedJobAccount
	// ReviewJobAccounts are the installation's review-only jobs
	// (ReviewJobAccountsFor over the published policy's profiles). A caller
	// whose verified email is one of them is of the review class (review.go):
	// admitted on the model path for its own account only, where the pairing
	// resolves which account that is (server.go), and refused everywhere the
	// class has no route.
	//
	// Like SharedJobAccounts it may be empty, and an empty one is a statement
	// rather than a missing gate: an installation that publishes no profile
	// for a review job has none. It is decided from the verified email for the
	// same reason, and a caller whose account is in both this set and
	// JobAccounts is refused rather than admitted, because the two classes do
	// not have the same routes.
	ReviewJobAccounts []ReviewJobAccount
	// VerifierAccounts are the identities that may ask the verify route
	// whether a verdict's signature is this service's (C3.9f, D1068): the
	// coordinator's own account, and the owner's for a manual check. A verifier
	// is NOT a job of this installation and holds no run identity, so it is a
	// class of its own: an entry is a bare `email` claim and never an IAM
	// member spelling, and it is matched against the caller's Google ID token
	// by the same fold every other account is matched by.
	//
	// It is empty by default, and an empty list is a statement rather than a
	// missing gate: an installation with no coordinator has no verifier, and
	// the route answers every call with the class's own refusal. That is why
	// the deployment reads it as an OPTIONAL value — a service that refused to
	// start without it would be one an installation that never set it could not
	// run at all (D1068).
	VerifierAccounts []string
	// PersonAccounts are the people an installation admits as the person
	// caller class (BB4, B1/B2): the identities that may ask the Bitbucket
	// read mint for a token. They are the installation's operators
	// (internal/infra/firebase.go) — the people list that already mints run
	// tokens and reads the database — and not its launchers, because the token
	// the mint returns reaches the installing person's whole workspace, which a
	// launcher may have no Bitbucket access to.
	//
	// A person is NOT a job of this installation and holds no run identity, so
	// this is the same shape VerifierAccounts has: an entry is a bare `email`
	// claim and never an IAM member spelling, matched against the caller's
	// Google ID token by the same fold. An email with a member prefix on it
	// could never be matched, so it is a configuration error here rather than a
	// class that silently admits nobody.
	//
	// It is empty by default, and an empty list is a statement rather than a
	// missing gate: an installation that admits nobody to the read route has
	// none, and the route answers every call with the class's own refusal.
	//
	// A person is a class of its own and this list may not overlap another
	// one: NewAuthenticator refuses a person that is also a job, a shared job,
	// a review job, a verifier or the coordinator, and a person whose address
	// is a *.gserviceaccount.com one. A service account is not a human
	// operator, and an address two lists admit would be a caller whose class
	// depends on which route it reached.
	//
	// The people who LAUNCH runs are not this list: they are the launcher class
	// (LauncherAccounts, D1938), which is a class of another route, and an
	// operator who launches is on both. See LauncherAccounts for why the
	// launcher class is new rather than a widening of this one.
	PersonAccounts []string
	// LauncherAccounts are the identities admitted as the launcher class
	// (D1938, F25): the people who may ask this service for a slip (the grant
	// route) and reach the intake, and nothing else. They are the
	// installation's roster as `update` derives it — the members the roles and
	// scopes tree grants a role — so an installation whose operators launch
	// runs holds those addresses here AND in PersonAccounts, which is the
	// ordinary configuration and not the overlap the person list's own rule
	// refuses: these two lists are the classes of DIFFERENT routes, and the
	// overlap rule is about one route admitting a caller through two of its
	// lists (G4).
	//
	// The class exists beside the person class rather than widening it, and
	// that is the whole of D1938: the person list admits the read mints, which
	// return a token reaching the installing person's whole Bitbucket or GitHub
	// workspace — a power the installation's operators hold and its other
	// members do not. A launcher needs none of it: they ask for a slip, which
	// is a record about one run, and the intake, which writes one member's own
	// secrets. So PersonAccounts stays the operators' and this list is the
	// launchers', and an address on one is not admitted by the other.
	//
	// An entry is the same shape every other list's is — one bare `email`
	// claim as a Google ID token spells it, matched by the same ASCII fold —
	// and it is read the same way: a value that is not printable ASCII is a
	// configuration error rather than a class that admits nobody. The one rule
	// this list carries that the verifier list does not is the person list's:
	// a launcher may not be a *.gserviceaccount.com address. The class is
	// people — a service account is a job of this installation or of another,
	// and nothing it does is a member asking for a slip — so an installation
	// that named one would have an entry that can never be a caller (it is
	// refused at the admission) and a deployment that disagrees with itself.
	//
	// It is empty by default, and an empty list is a statement rather than a
	// missing gate: an installation whose roster names no launcher admits
	// nobody to the grant route or the intake, and every caller of the class is
	// refused (the owner's answer of 2026-11-09 to D1938, on F31's fail-closed
	// reading).
	LauncherAccounts []string
	// LauncherServiceAccounts are the roster's service accounts (LM3, D3123):
	// the class the ticket route admits beside the person class and the
	// orchestrator's, and the one class a person's list cannot hold. They are
	// the `serviceAccount:` members of the roster, which a pipeline launches
	// with today (F4) and which D3123 answers with a class of their own rather
	// than a widening of the launcher list: that list is people, and it refuses
	// this shape by name (G13).
	//
	// An entry is one bare address of the service-account shape, matched by the
	// same ASCII fold as every other list here, and an address that is NOT a
	// service account's is a configuration error — the launcher list's rule
	// read from the other side, and what keeps the two lists disjoint by
	// construction rather than by a rule that has to be checked.
	//
	// The class's entry point is VerifyServiceAccountLauncher and not
	// VerifyLauncher, and that is the whole of what tells the two classes
	// apart: a caller's class is the list and the entry point it was admitted
	// by, never a flag read off the token. What the class is judged for is
	// LM23's (D3137: a roster service account is admitted unscoped), and what
	// it is admitted against is this service's own URL alone, because its token
	// is obtained on purpose rather than minted by a person's own credentials.
	//
	// It is empty by default, and an empty list is a statement rather than a
	// missing gate, like the launcher list's: an installation whose roster
	// names no service account has a class nobody is in.
	LauncherServiceAccounts []string
	// OrchestratorAccounts are the identities admitted as the orchestrator
	// daemon class (E16, D2049): the accounts that may ask this service for a
	// gated merge token, and nothing else. They are service accounts — the
	// daemon's own identity and never a person's — and the class exists because
	// the merge credential had no route at all: a run holds no App key (C2.2),
	// and the one credential a local daemon could otherwise reach is the
	// operator's own, which is exactly the credential a coding-agent session on
	// the same machine holds (F28).
	//
	// What the class is, precisely, is one list read by one entry point
	// (VerifyOrchestrator) against a token minted for THIS SERVICE'S OWN URL
	// alone. The audience is half the rule and not a detail: a plain `gcloud
	// auth print-identity-token` cannot mint for a custom audience, so the token
	// a person's ambient credentials produce is refused here whatever list it
	// would have been matched against, and the daemon's token is one the
	// operator has to obtain on purpose, by impersonating the account this list
	// names.
	//
	// What the class is NOT is a barrier against a coding-agent session on the
	// daemon's own machine. The daemon runs as the operator (D1241), so an
	// operator who may impersonate the daemon's account may do so from any
	// process of theirs, a coding-agent session included, exactly as the
	// verifier class's account may be impersonated. What bounds that session is
	// the mint itself: one pull request's head, a base whose rules must bind the
	// App, a per-repository rate and a line per act (mergemint.go). A credential
	// the machine cannot reach at all is the owner's ruling to make (D2049's
	// alternatives) and not this class's to claim.
	//
	// An entry is the same shape every other list's is — one bare `email` claim
	// as a Google ID token spells it, matched by the same ASCII fold — and it is
	// held to the one rule that keeps the classes apart: it may not be a person,
	// a launcher, a job, a shared job or a review job, because the daemon is an
	// automation of its own and an address that is already a run's would admit
	// that run's own ID token to the merge mint, which is the credential C2.2
	// and F28 exist to keep out of it.
	//
	// It is empty by default, and an empty list is a statement rather than a
	// missing gate: an installation that runs no orchestrator daemon admits
	// nobody, and the merge mint answers every call with the class's own
	// refusal — which is what an installation configured by the release before
	// this one has, and the state the route starts in.
	OrchestratorAccounts []string
	// CoordinatorAccount is the installation's coordinator service account: the
	// SECOND class the Bitbucket read mint admits (BB5, B5), because the sweep
	// is not a run of this installation and holds no run identity either.
	//
	// It is one bare `email` claim — the coordinator Cloud Run job's own service
	// account, which the installation module gives the read mint's invoker role
	// and this variable — and it is matched against the caller's Google ID token
	// by the same fold every other account is. It is empty by default, and an
	// empty one is a statement rather than a missing gate: an installation that
	// runs no coordinator admits nobody through this class, and the read mint
	// answers every such call with the class's own refusal (F24/G8).
	//
	// It may NOT also be one of PersonAccounts: the two are the read mint's two
	// classes, so an address in both would be a caller the route admits twice
	// and a class decided by which list the lookup happened to read. It MAY be
	// one of VerifierAccounts, and on an installation that has both that is the
	// ordinary configuration (C3.9f): the two are classes of DIFFERENT routes —
	// the verify route is not the read mint — and one address being admitted by
	// both is not the overlap the class rule is about.
	//
	// The name is recorded in the audit line exactly as the person class's is,
	// and it is an address like any other: never a credential.
	CoordinatorAccount string
	// BuildAccounts are the installation's build identities (B1, B5): the
	// service accounts a project's catalog builds run as, one per Fugaro
	// project, and the caller class of the build route and of nothing else.
	//
	// It is the same shape as VerifierAccounts and PersonAccounts — bare
	// addresses, matched by the same fold, duplicates harmless — and it is the
	// one list held against EVERY other one: a build is neither a run of this
	// installation nor an operator of it, every other list here is one of those
	// two, and an address on two of them would be a caller whose class is
	// decided by which route read it (see NewAuthenticator).
	//
	// An empty list is an installation that runs no catalog build of its own: a
	// class no caller belongs to, which is the state of every project whose
	// build identity is not rendered yet.
	//
	// Where the list comes from (B5, D2301). Not from a stored document: the
	// installation module creates ONE build identity per project —
	// `fugaro-build-identity`, deploy/terraform/gcp/modules/installation/
	// build_identity.tf — and renders its address into the service's
	// FUGARO_BUILD_ACCOUNTS, which internal/cli's credentials serve reads. The
	// account ID is a literal on both sides for the reason the verifier's is:
	// any reader of the deployment can name the address before the apply, so
	// the identity that may knock and the identity that is served are one value
	// read twice rather than two derivations that agree by luck.
	BuildAccounts []string
	// RepoBuildAccounts are one REPOSITORY's builds (B4.3, R5, D2076, D2077):
	// the service accounts a repository's image build and daily check run as,
	// one per repository, and the caller class of the build-credentials route
	// and of nothing else.
	//
	// It is NOT BuildAccounts. That list is the installation's own catalog-build
	// identity, one per Fugaro project, which bakes shared images and names no
	// repository; this one is a repository's own build, which names exactly one
	// repository and is served exactly that repository's credentials (G20). The
	// two are different accounts of different derivations
	// (gcp.BuildIdentityAccountID and gcp.BuildServiceAccountID) and the two
	// classes are told apart by which route read the token, so a service that
	// merged them would serve a project's build one repository's credentials.
	//
	// A row carries the binding the class is: the repository's slug (the key
	// the workflow-secrets record is written under and the name every audit line
	// of this service is keyed by), the canonical repository name the published
	// policy speaks, and the provider the repository is held at. All three are
	// derived from the deployment (RepoBuildAccountsFor) and none is a field of
	// a call: a build that could name its own repository or its own provider
	// would be a build that could ask for another repository's credentials,
	// which is the whole of what G20 refuses.
	//
	// It is held against EVERY other list in NewAuthenticator, like
	// BuildAccounts and for the same reason: one address in two classes is a
	// caller whose class is decided by which route read the token.
	RepoBuildAccounts []RepoBuildAccount
	// Now is the clock, for tests; nil means time.Now.
	Now func() time.Time
}

// Authenticator verifies the identities a call to the service presents.
type Authenticator struct {
	cfg AuthConfig
	// jobAccounts maps a presented email, folded to ASCII lower case, to the
	// configured spelling of that account: the fold is how a claim is matched
	// and the spelling is what the identity carries.
	jobAccounts map[string]string
	// sharedAccounts maps a presented email, folded the same way, to the
	// shared job's row: the class is read from this map, and so is the profile
	// the identity then carries.
	sharedAccounts map[string]SharedJobAccount
	// reviewAccounts maps a presented email, folded the same way, to the
	// review job's row: the class is read from this map and the account name
	// the pairing uses comes from the same row.
	reviewAccounts map[string]ReviewJobAccount
	// profileJobAccount is the one address every profile job of this
	// installation runs as, in the spelling this configuration's own rows are
	// spelled in, or "" where those rows agree on no project (C-RS's
	// ProfileJobAccount, derived exactly as the ticket route derives the
	// account it admits an ask's account by). A verified email that is it is
	// of the profile-job class, and the class's whole reach is the run
	// identity's claim set.
	profileJobAccount string
	// verifierAccounts maps a presented email, folded the same way, to the
	// configured spelling of that verifier: the list the verify route's caller
	// class is (C3.9f). It is read by VerifyVerifier and by nothing else — the
	// route is answered ahead of the shared parse, so no branch of Verify
	// consults it.
	verifierAccounts map[string]string
	// personAccounts maps a presented email, folded the same way, to the
	// configured spelling of that person: one of the read mint's two caller
	// classes (BB4). Like verifierAccounts it is read by one entry point and
	// by nothing else — the read route is answered ahead of the shared parse,
	// so no branch of Verify consults it.
	personAccounts map[string]string
	// launcherAccounts maps a presented email, folded the same way, to the
	// configured spelling of that launcher (D1938). It is the fifth list of the
	// same shape and it is read by VerifyLauncher and by nothing else: the
	// class's routes — the grant route and the intake — are answered by that
	// entry point, so no branch of Verify and no read mint consults it, which
	// is what keeps a launcher off the run routes and off the read mints.
	launcherAccounts map[string]string
	// launcherServiceAccounts maps a presented email, folded the same way, to
	// the configured spelling of that roster service account (LM3, D3123). It
	// is the class's list and it is read by VerifyServiceAccountLauncher and by
	// nothing else: the ticket route is answered ahead of the shared parse, so
	// no branch of Verify consults it, which is what keeps a roster service
	// account off the run routes — and, because the launcher list refuses this
	// shape and this list refuses the other, no address is in both.
	launcherServiceAccounts map[string]string
	// orchestratorAccounts maps a presented email, folded the same way, to the
	// configured spelling of that account: the merge mint's one caller class
	// (E16, D2049). Like verifierAccounts and personAccounts it is read by one
	// entry point and by nothing else — the merge route is answered ahead of the
	// shared parse, so no branch of Verify consults it.
	orchestratorAccounts map[string]string
	// coordinatorAccount is the read mint's OTHER class, folded (BB5): the
	// installation's coordinator service account, or "" when it has none. It is
	// the folded key alone because the spelling the identity carries is
	// cfg.CoordinatorAccount, and there is exactly one entry.
	coordinatorAccount string
	// buildAccounts maps a presented email, folded the same way, to the
	// configured spelling of that build identity (B1): the class the build route
	// is answered by, read by VerifyBuildCaller and by nothing else. Like the
	// verifier, person, launcher and orchestrator lists it is read by one entry
	// point — the build route is answered ahead of the shared parse — so no
	// branch of Verify consults it, which is what keeps a build off the run
	// routes.
	buildAccounts map[string]string
	// repoBuildAccounts maps a presented email, folded the same way, to the
	// repository's build row (B4.3): the class the build-credentials route is
	// answered by, read by VerifyRepoBuild and by nothing else. Like every other
	// list here it is read by one entry point — that route is answered ahead of
	// the shared parse — so no branch of Verify consults it, which is what keeps
	// a repository's build off the run routes.
	repoBuildAccounts map[string]RepoBuildAccount
	now               func() time.Time
}

// NewAuthenticator validates the configuration and returns the verifier.
func NewAuthenticator(cfg AuthConfig) (*Authenticator, error) {
	// The profile-job class's one account is derived before the guard, because
	// the guard counts it: a converged job-model installation holds the
	// repository rows alone, whose three job classes are empty, and serves its
	// runs as the one profile job (J5c) — a service that counted only the three
	// older classes would refuse to start on the installation that needs it.
	profileJobProject := accountProject(configuredJobAccountEmails(cfg))
	switch {
	case cfg.Project == "":
		return nil, errors.New("credsvc: no Fugaro project: the fp claim could not be checked")
	case cfg.FirebaseProject == "":
		return nil, errors.New("credsvc: no Firebase project: the run identity's aud and iss could not be checked")
	case cfg.Audience == "":
		return nil, errors.New("credsvc: no audience: the caller's Google ID token could not be checked")
	case len(cfg.JobAccounts) == 0 && len(cfg.SharedJobAccounts) == 0 && len(cfg.ReviewJobAccounts) == 0 && profileJobProject == "":
		// All four classes and not the per-repository one alone: a deployment
		// whose per-repository jobs the job model's switch retired (J5c) has
		// an empty table of its own and serves its runs as shared and review
		// jobs — and one whose shared and review tables the switch then
		// emptied serves them as the profile class — while a service with no
		// class at all admits no run and is one an operator would read as
		// healthy (D143).
		return nil, errors.New("credsvc: no job service account of any class: the service would admit no run at all")
	case cfg.Keys == nil:
		return nil, errors.New("credsvc: no key source: the run identity's signature could not be checked")
	case cfg.JobKeys == nil:
		return nil, errors.New("credsvc: no job key source: the caller's signature could not be checked")
	case cfg.Outcomes == nil:
		return nil, errors.New("credsvc: no outcome reader: the run's liveness could not be checked")
	}
	// The accounts are held to the rule the presented email is held to (a
	// printable ASCII address), and the map carries the configured spelling
	// beside the folded key: the spelling is what the identity's JobAccount and
	// the audit line carry, and the fold is what a presented claim is matched
	// by. An account that is not ASCII could never be matched — verifyJob
	// refuses a non-ASCII claim rather than folding it — so it is a
	// configuration error here rather than a gate that silently admits nobody.
	accounts := make(map[string]string, len(cfg.JobAccounts))
	for _, email := range cfg.JobAccounts {
		folded, ok := foldEmail(email)
		if !ok {
			return nil, errors.New("credsvc: a job service account is not a printable ASCII email address")
		}
		if prev, dup := accounts[folded]; dup {
			if prev != email {
				return nil, errors.New("credsvc: two job service accounts are the same address in different cases")
			}
			continue
		}
		accounts[folded] = email
	}
	// An empty SharedJobAccounts is not a missing gate: an installation with
	// no shared project job has none, and the class is then one no caller
	// belongs to — the state of every installation whose deployment does not
	// name these rows yet. A row is held to the two things its own class needs
	// and to nothing else: the address is the one a presented claim is matched
	// by (the same rule every list here is held to), and the profile is the
	// join the pairing and the cascade both read, so a row that named none
	// would be a shared caller bound to no profile at all. Its Repos are NOT
	// required to be non-empty: a profile that admits no repository is a
	// profile whose callers are refused, which is the fail-closed answer and
	// not a deployment that cannot start.
	shared := make(map[string]SharedJobAccount, len(cfg.SharedJobAccounts))
	for _, sa := range cfg.SharedJobAccounts {
		folded, ok := foldEmail(sa.Email)
		if !ok {
			return nil, errors.New("credsvc: a shared job service account is not a printable ASCII email address")
		}
		if sa.Profile == "" {
			return nil, errors.New("credsvc: a shared job account names no profile, so the repositories it serves and the accounts its calls may be served by could not be read")
		}
		if prev, dup := shared[folded]; dup {
			if prev.Profile != sa.Profile {
				return nil, errors.New("credsvc: the same shared job account is bound to two profiles")
			}
			continue
		}
		shared[folded] = sa
	}
	// The review set is read the same way, and it is held to one rule more:
	// the value of the account axis a review call is served by is never empty,
	// because an empty one is a credential no bundle holds and a pairing that
	// could only refuse.
	review := make(map[string]ReviewJobAccount, len(cfg.ReviewJobAccounts))
	for _, ra := range cfg.ReviewJobAccounts {
		folded, ok := foldEmail(ra.Email)
		if !ok {
			return nil, errors.New("credsvc: a review job service account is not a printable ASCII email address")
		}
		if ra.Account == "" {
			return nil, errors.New("credsvc: a review job account names no value on the account axis, so no call of it could be served")
		}
		if prev, dup := review[folded]; dup {
			if prev.Account != ra.Account {
				return nil, errors.New("credsvc: the same review job service account is bound to two values of the account axis")
			}
			continue
		}
		review[folded] = ra
	}
	// The verifier list is the fourth set and the only one that is not a job
	// set: its entries are bare addresses, matched by the same fold, and a
	// duplicate is the same address twice and not an error — nothing is bound
	// to a verifier the way a job account is bound to a repository, so two
	// spellings of one address admit the same caller either way.
	verifiers := make(map[string]string, len(cfg.VerifierAccounts))
	for _, email := range cfg.VerifierAccounts {
		folded, ok := foldEmail(email)
		if !ok {
			return nil, errors.New("credsvc: a verifier account is not a printable ASCII email address")
		}
		verifiers[folded] = email
	}
	// The coordinator class is one address and not a list (BB5): the read
	// mint's second admission is the installation's own coordinator account, and
	// an installation has one. It is held to the same printable-ASCII rule, and
	// an empty one is not validated at all — an installation that runs no
	// coordinator has named none, and the class admits nobody (F24).
	//
	// It is deliberately NOT held to the rule that keeps people off the service
	// account shape: the coordinator IS a service account, which is the whole
	// point of the class. Nor is it refused for also being a verifier: that list
	// is the verify route's class and this one is the read mint's, and an
	// installation whose coordinator verifies is the ordinary configuration.
	var coordinator string
	if cfg.CoordinatorAccount != "" {
		folded, ok := foldEmail(cfg.CoordinatorAccount)
		if !ok {
			return nil, errors.New("credsvc: the coordinator account is not a printable ASCII email address")
		}
		coordinator = folded
	}
	// The person list is read the same way and for the same reason: its
	// entries are bare addresses, and a duplicate admits the same caller
	// either way. It is the one list held to two rules more than the verifier
	// list is, and both are fail-closed here rather than at the route:
	//
	//   - a person may not be an account another class admits. Neither the
	//     read mint nor any other route would then have one answer for that
	//     caller: the class a call is served by would be decided by which list
	//     its route happens to read, and an installation that configured a job
	//     or a verifier as a person would be one whose classes are not the
	//     sets its deployment names. The overlap is therefore a deployment
	//     that disagrees with itself, which is a configuration error and not a
	//     caller that is admitted twice (G4).
	//   - a person may not be a service account address. The people are the
	//     installation's operators — the humans who already mint run tokens
	//     and read the database — and *.gserviceaccount.com is the shape every
	//     one of this installation's jobs, its verifier and its coordinator
	//     has. Admitting one as a person would hand the workspace-wide token
	//     the read mint issues to an automation, which is exactly the caller
	//     the class is not for.
	people := make(map[string]string, len(cfg.PersonAccounts))
	for _, email := range cfg.PersonAccounts {
		folded, ok := foldEmail(email)
		if !ok {
			return nil, errors.New("credsvc: a person account is not a printable ASCII email address")
		}
		if _, isJob := accounts[folded]; isJob {
			return nil, errors.New("credsvc: a person account is also one of the job service accounts, so one caller would be two classes")
		}
		if _, isShared := shared[folded]; isShared {
			return nil, errors.New("credsvc: a person account is also a shared job service account, so one caller would be two classes")
		}
		if _, isReview := review[folded]; isReview {
			return nil, errors.New("credsvc: a person account is also a review job service account, so one caller would be two classes")
		}
		if _, isVerifier := verifiers[folded]; isVerifier {
			return nil, errors.New("credsvc: a person account is also one of the verifiers, so one caller would be two classes")
		}
		if coordinator != "" && folded == coordinator {
			// The two are the SAME route's classes (BB5), which is what makes
			// this overlap different from the verifier one above: the read mint
			// would then admit that caller through whichever of the two lists its
			// admission happened to read, and the class would be an accident of
			// the lookup rather than the deployment's statement.
			return nil, errors.New("credsvc: a person account is also the coordinator's account, so one caller would be two classes on the read mint")
		}
		if strings.HasSuffix(folded, ".gserviceaccount.com") {
			return nil, errors.New("credsvc: a person account is a service account address, and the person class is the installation's operators")
		}
		people[folded] = email
	}
	// The launcher list is read last and by the person list's rules, which are
	// the two this class shares: an entry is one bare address, matched by the
	// same fold, and a duplicate is harmless (two spellings of one address
	// admit the same caller through the same class).
	//
	// The one rule it does NOT share with the verifier list is the person
	// list's service-account rule, and it is here rather than at the admission
	// because of the direction it fails in: a class that looked a
	// service-account-shaped token up would refuse it anyway (no service
	// account's address can be a launcher), so the check buys nothing at the
	// route — while at the START it turns a deployment that named an automation
	// as a launcher into a refusal the operator reads, instead of an entry that
	// silently admits nobody. The class is people: a service account is a job
	// of this installation or of another, and no job asks for a slip.
	//
	// It deliberately does NOT hold the launcher list to the person list's
	// overlap rule: an installation's operators launch runs, so the two lists
	// hold the same addresses on the ordinary installation, and the two are
	// classes of different routes (the read mints and the grant route), which is
	// not the overlap G4 refuses.
	launchers, err := foldLauncherAccounts(cfg.LauncherAccounts)
	if err != nil {
		return nil, err
	}
	// The roster's service accounts are the class beside the launcher's (LM3,
	// D3123), read right after it because the two are the roster's two halves.
	// The shape rule is the launcher list's turned around
	// (foldLauncherServiceAccounts), so the two lists are disjoint by
	// construction and an address on one can never be admitted by the other's
	// entry point. What is left to refuse is an address that is a RUN's
	// identity: a caller whose class would depend on which route it reached,
	// and — at the ticket route this class serves — an account that must be
	// refused there (R4), because a run's own job account asking for a ticket
	// is the one ask the claim route exists to answer instead. An address that
	// is also a verifier's or the coordinator's is deliberately none of these
	// refusals, for the reason the orchestrator list gives: those are classes
	// of OTHER routes, and one address admitted by two routes is not the
	// overlap the class rule is about (G4).
	serviceAccounts, err := foldLauncherServiceAccounts(cfg.LauncherServiceAccounts)
	if err != nil {
		return nil, err
	}
	for folded := range serviceAccounts {
		if _, isJob := accounts[folded]; isJob {
			return nil, errors.New("credsvc: a roster service account is also one of the installation's job service accounts, so one caller would be two classes")
		}
		if _, isShared := shared[folded]; isShared {
			return nil, errors.New("credsvc: a roster service account is also a shared project job's service account, so one caller would be two classes")
		}
		if _, isReview := review[folded]; isReview {
			return nil, errors.New("credsvc: a roster service account is also one of the review job accounts, so one caller would be two classes")
		}
	}
	// The orchestrator list is read last and by the verifier list's rules: its
	// entries are bare addresses, matched by the same fold, and a duplicate
	// admits the same caller either way. It is deliberately NOT held to the
	// person list's service-account rule — the daemon IS a service account,
	// which is the whole point of the class, and the verifier list's own
	// account has the same shape.
	//
	// The one rule it carries that the verifier list does not is the overlap
	// rule, and it is one-directional on purpose: an account named here may not
	// be one of the installation's people, its launchers, or any of the accounts
	// that carry a run's identity — a job's, a shared job's or a review job's —
	// because the merge mint's caller is an automation of its own and an address
	// that is already a run's would admit that run's own ID token to a route
	// whose whole point is that no run holds it (C2.2, F28). It may be a
	// verifier or the coordinator: those are classes of OTHER routes, and one
	// address admitted by two routes is not the overlap the class rule is about
	// (G4).
	//
	// The person list makes the same three refusals a few lines above, for the
	// same reason and with the same consequence: an overlap written into a
	// deployment is read here, where the operator can see the refusal, rather
	// than at the route, where the run's token would simply be admitted by a
	// class it should never have been in.
	orchestrators := make(map[string]string, len(cfg.OrchestratorAccounts))
	for _, email := range cfg.OrchestratorAccounts {
		folded, ok := foldEmail(email)
		if !ok {
			return nil, errors.New("credsvc: an orchestrator account is not a printable ASCII email address")
		}
		if _, isPerson := people[folded]; isPerson {
			return nil, errors.New("credsvc: an orchestrator account is also one of the installation's people, and the daemon class is an automation")
		}
		if _, isLauncher := launchers[folded]; isLauncher {
			return nil, errors.New("credsvc: an orchestrator account is also one of the launchers, and the daemon class is an automation")
		}
		if _, isRosterServiceAccount := serviceAccounts[folded]; isRosterServiceAccount {
			return nil, errors.New("credsvc: an orchestrator account is also one of the roster's service accounts, so one caller would be two classes")
		}
		if _, isJob := accounts[folded]; isJob {
			return nil, errors.New("credsvc: an orchestrator account is also one of the installation's job service accounts, and the daemon class is not a run")
		}
		if _, isShared := shared[folded]; isShared {
			return nil, errors.New("credsvc: an orchestrator account is also a shared project job's service account, so one caller would be two classes")
		}
		if _, isReview := review[folded]; isReview {
			return nil, errors.New("credsvc: an orchestrator account is also one of the review job accounts, and the daemon class is not a review")
		}
		orchestrators[folded] = email
	}
	// The build list is read LAST, and it is the one list held against every
	// list above it (B1, B5, G4). The order is what makes that one pass: the
	// build identity is the only caller this service serves a credential to
	// that is neither a run of this installation nor an operator of it — a job,
	// a shared job, a review job, a verifier, the coordinator and the daemon
	// are one of the two — so an address on this list AND on any other is a
	// caller whose class would be decided by which route read the token, and,
	// worse here than anywhere else, a job or a person holding a build's reach
	// over a project's entries. The refusals below are therefore one per list
	// and are read at the START, where the operator sees a deployment that
	// disagrees with itself rather than at a route.
	//
	// An empty BuildAccounts is not a missing gate: an installation that runs
	// no catalog build names none, and the class is then one no caller belongs
	// to. Nothing else here requires the list, for the reason the shared list
	// is not required.
	builds := make(map[string]string, len(cfg.BuildAccounts))
	for _, email := range cfg.BuildAccounts {
		folded, ok := foldEmail(email)
		if !ok {
			return nil, errors.New("credsvc: a build service account is not a printable ASCII email address")
		}
		if _, isJob := accounts[folded]; isJob {
			return nil, errors.New("credsvc: a build service account is also one of the installation's job service accounts, so one caller would be two classes")
		}
		if _, isShared := shared[folded]; isShared {
			return nil, errors.New("credsvc: a build service account is also a shared project job's service account, so one caller would be two classes")
		}
		if _, isReview := review[folded]; isReview {
			return nil, errors.New("credsvc: a build service account is also one of the review job accounts, so one caller would be two classes")
		}
		if _, isVerifier := verifiers[folded]; isVerifier {
			return nil, errors.New("credsvc: a build service account is also one of the installation's verifiers, so one caller would be two classes")
		}
		if _, isPerson := people[folded]; isPerson {
			return nil, errors.New("credsvc: a build service account is also one of the installation's people, and the build class is an automation")
		}
		if _, isLauncher := launchers[folded]; isLauncher {
			return nil, errors.New("credsvc: a build service account is also one of the installation's launchers, and the build class is an automation")
		}
		if _, isOrchestrator := orchestrators[folded]; isOrchestrator {
			return nil, errors.New("credsvc: a build service account is also the installation's orchestrator daemon, so one caller would be two classes")
		}
		if _, isRosterServiceAccount := serviceAccounts[folded]; isRosterServiceAccount {
			return nil, errors.New("credsvc: a build service account is also one of the roster's service accounts, so one caller would be two classes")
		}
		if coordinator != "" && folded == coordinator {
			return nil, errors.New("credsvc: a build service account is also the installation's coordinator, so one caller would be two classes")
		}
		builds[folded] = email
	}
	// A repository's build class (B4.3), read LAST so that every list above is
	// already in hand and held against it: the rows are read the same way the
	// project build identity's are, and each row is held to the two facts its
	// own class needs and to nothing else — the address a presented claim is
	// matched by (the rule every list here is held to), and the repository the
	// binding is, because a row with no repository would be a build this
	// service could not name a repository for and would therefore have to
	// refuse every call of. A provider is required too: the provider is the
	// deployment's answer and never a call's, so a row that named none would be
	// a build whose git credential this service could not choose.
	//
	// An empty list is not a missing gate: an installation that runs no
	// repository's build names none, and the class is then one no caller
	// belongs to.
	repoBuilds := make(map[string]RepoBuildAccount, len(cfg.RepoBuildAccounts))
	for _, row := range cfg.RepoBuildAccounts {
		folded, ok := foldEmail(row.Email)
		if !ok {
			return nil, errors.New("credsvc: a repository's build service account is not a printable ASCII email address")
		}
		if row.Slug == "" || row.Repo == "" {
			return nil, errors.New("credsvc: a repository's build account names no repository, so the credentials it would be served could not be read")
		}
		if row.Provider != gitprov.KindGitHub && row.Provider != gitprov.KindBitbucket {
			// The provider decides which credential the route issues from and
			// which host the answer names, and it is the deployment's answer:
			// one this service does not know is a build whose git credential it
			// cannot choose, which is a refusal here rather than a route that
			// serves a build half of what it asked for.
			return nil, errors.New("credsvc: a repository's build account names a provider this service does not mint at")
		}
		if _, isJob := accounts[folded]; isJob {
			return nil, errors.New("credsvc: a repository's build service account is also one of the installation's job service accounts, so one caller would be two classes")
		}
		if _, isShared := shared[folded]; isShared {
			return nil, errors.New("credsvc: a repository's build service account is also a shared project job's service account, so one caller would be two classes")
		}
		if _, isReview := review[folded]; isReview {
			return nil, errors.New("credsvc: a repository's build service account is also one of the review job accounts, so one caller would be two classes")
		}
		if _, isVerifier := verifiers[folded]; isVerifier {
			return nil, errors.New("credsvc: a repository's build service account is also one of the installation's verifiers, so one caller would be two classes")
		}
		if _, isPerson := people[folded]; isPerson {
			return nil, errors.New("credsvc: a repository's build service account is also one of the installation's people, and a build class is an automation")
		}
		if _, isLauncher := launchers[folded]; isLauncher {
			return nil, errors.New("credsvc: a repository's build service account is also one of the installation's launchers, and a build class is an automation")
		}
		if _, isOrchestrator := orchestrators[folded]; isOrchestrator {
			return nil, errors.New("credsvc: a repository's build service account is also the installation's orchestrator daemon, so one caller would be two classes")
		}
		if _, isRosterServiceAccount := serviceAccounts[folded]; isRosterServiceAccount {
			return nil, errors.New("credsvc: a repository's build service account is also one of the roster's service accounts, so one caller would be two classes")
		}
		if coordinator != "" && folded == coordinator {
			return nil, errors.New("credsvc: a repository's build service account is also the installation's coordinator, so one caller would be two classes")
		}
		if _, isBuild := builds[folded]; isBuild {
			return nil, errors.New("credsvc: a repository's build service account is also the installation's catalog-build identity, so one caller would be two classes")
		}
		if prev, dup := repoBuilds[folded]; dup {
			if prev.Slug != row.Slug {
				return nil, errors.New("credsvc: one build service account is bound to two repositories")
			}
			continue
		}
		repoBuilds[folded] = row
	}
	// The profile-job class's one account (spec item 5, C-RS): derived from the
	// project the installation's own account rows are spelled in, exactly as
	// the ticket route derives the account it admits an ask by (R4, F12), so a
	// deployment cannot admit an account nobody deployed or refuse the one that
	// exists. The project is the one read above the guard, over every row class
	// this configuration holds — including the repositories' own build rows,
	// which are the rows a converged installation keeps and the only ones that
	// then spell its project. Rows that agree on no project leave it "", and no
	// caller is then of the class.
	profileJobAccount := ""
	if profileJobProject != "" {
		profileJobAccount = ProfileJobAccount(profileJobProject)
	}
	if profileJobAccount != "" {
		// One caller, one class: the classes do not have the same routes — the
		// profile-job class is served by the run's claim set alone, and a
		// per-repository or review account of the same address would be a
		// deployment that cannot say which it meant (verifyJob's own rule for
		// the three tables).
		folded, ok := foldEmail(profileJobAccount)
		if !ok {
			return nil, errors.New("credsvc: the profile-job account's address is not a printable ASCII email address")
		}
		if _, dup := accounts[folded]; dup {
			return nil, errors.New("credsvc: the profile-job account is also one of the installation's job service accounts, so one caller would be two classes")
		}
		if _, dup := shared[folded]; dup {
			return nil, errors.New("credsvc: the profile-job account is also a shared project job's service account, so one caller would be two classes")
		}
		if _, dup := review[folded]; dup {
			return nil, errors.New("credsvc: the profile-job account is also one of the review job accounts, so one caller would be two classes")
		}
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Authenticator{
		cfg:                     cfg,
		jobAccounts:             accounts,
		sharedAccounts:          shared,
		reviewAccounts:          review,
		profileJobAccount:       profileJobAccount,
		verifierAccounts:        verifiers,
		personAccounts:          people,
		launcherAccounts:        launchers,
		launcherServiceAccounts: serviceAccounts,
		orchestratorAccounts:    orchestrators,
		coordinatorAccount:      coordinator,
		buildAccounts:           builds,
		repoBuildAccounts:       repoBuilds,
		now:                     now,
	}, nil
}

// Verify admits a call, or refuses it with ErrUnverifiedJob (the caller is not
// one of the installation's job service accounts), ErrUnverified (the run
// identity is not this installation's, is past its fx, names a run that has
// ended, or — for a review caller — is not a review identity) or
// ErrUnavailable (the service could not read the outcome). It never returns a
// partially verified identity.
func (a *Authenticator) Verify(ctx context.Context, req Request) (Identity, error) {
	now := a.now()
	account, profile, class, err := a.verifyJob(ctx, req.JobIDToken, now)
	if err != nil {
		return Identity{}, err
	}
	// The run's job is checked before the run identity: a run the service
	// cannot place is one it may not admit.
	//
	// X-Fugaro-Run-Job is the caller's *claim* about which Cloud Run job the
	// run is in — the platform sets it, but a launcher may override any
	// environment variable (internal/runner's jobName) — so it is kept for the
	// run's record and held to the job-name rule (ValidJobName), and it decides
	// nothing. Which job actually called, and which class that job is of, is
	// decided in verifyJob, from the verified account (C3.9).
	//
	// The rule is the job-name rule and not the general header rule (review
	// finding m3): every job name this installation can have is
	// internal/backend/gcp's sanitized [a-z0-9-] at most 49 bytes, while the
	// header rule would accept a quote, a backslash, a '$' or a ';' — values no
	// job of this installation can be named, carried into the run's record and
	// its audit line. The run's placement is a fact about the platform, so a
	// value that could not be one is refused rather than recorded.
	if !ValidJobName(req.Job) {
		return Identity{}, fmt.Errorf("%w: the call names no Cloud Run job name, so the run cannot be placed", ErrUnverified)
	}
	id, err := a.verifyRun(ctx, req.RunIDToken, now)
	if err != nil {
		return Identity{}, err
	}
	id.Job, id.JobAccount, id.JobClass, id.Profile = req.Job, account, class, profile
	// The review claim rule (spec §3.3) is NOT asked here. It is the pairing's
	// first step (pairReview), and that is where it is answered — because a
	// refusal from this function returns Identity{} and is answered by
	// refuseIdentity, which writes no audit line, while the area rule holds a
	// refusal to exactly one line once both identities are verified. Both are
	// by the time the pairing runs.
	return id, nil
}

// verifyJob checks the caller's Google ID token and returns the account that
// called and the class of job it is.
//
// Two checks, and the plan asks for both ("checked by Cloud Run IAM **and** by
// this code"):
//
//   - the signature, against Google's own published certificates. Cloud Run
//     IAM also checks it — a request whose bearer token is not a Google ID
//     token for an identity holding run.invoker on the service never reaches
//     this container (C1.18 deploys it with ingress requiring IAM) — but the
//     service does not rely on that: an installation deployed with
//     --allow-unauthenticated, or a request that arrived from inside the
//     network, would otherwise be admitted on a claim set alone.
//   - *which* identity called, which is what IAM cannot say: its bit says an
//     authorised identity did. The email claim must be one of the
//     installation's job service accounts (the owner's answer of 2026-10-19),
//     verified, for this service's own audience, unexpired, and issued by
//     Google. An account that belongs to a *shared* project job is answered
//     here too, before that membership check, because the account is the only
//     part of "which job is this run in" that the caller cannot write (C3.9).
//
// The class is answered beside the account, because the class is the same fact
// read further: the email says which job called, and which kind of job that is
// decides which pairing the call is bound by (server.go) and which credential
// it may be served (cascade.go). The shared class is answered with the profile
// its job serves beside the account, because that profile is what its pairing
// and its admission are read through and neither can be derived from the
// account's name.
func (a *Authenticator) verifyJob(ctx context.Context, tok string, now time.Time) (string, string, JobClass, error) {
	claims, folded, err := a.callerClaims(ctx, tok)
	if err != nil {
		return "", "", "", err
	}
	// A job's ID token is minted for this service's own URL and for nothing
	// else — both classes that reach here, the per-repository job's and the
	// review job's, mint with --audiences and hold the audience the owner's
	// answer of 2026-10-19 names. The people classes' second audience
	// (GcloudAudience) is NOT admitted here, and that is the whole of the
	// class restriction: a job presenting a token gcloud minted for a user
	// would be a caller of another class's shape reaching the model path.
	if err := checkCallerAudience(claims, a.cfg.Audience); err != nil {
		return "", "", "", err
	}
	// The shared class (C3.9's coding half) is read first, and it is decided
	// from this verified email and never from the caller's own
	// X-Fugaro-Run-Job header. One service account is dedicated to one Cloud
	// Run job (internal/backend/gcp's ServiceAccountID and
	// ProjectServiceAccountID), so the account is the job; the header is text
	// the caller writes, and a launcher may override any environment variable,
	// so a gate read off it would be one a caller could satisfy by writing a
	// header.
	//
	// It is read before the per-repository table for the reason the review
	// class is, and an account a deployment's input puts in two of the three is
	// refused rather than admitted: the classes do not have the same routes —
	// the shared one mints under the run's own write set, the review one under
	// the read-only set and for one account alone, and the per-repository one
	// is bound to the one repository its account names — so a deployment that
	// named one address twice is one this service cannot answer, and the
	// refusal is the safe answer.
	if sa, shared := a.sharedAccounts[folded]; shared {
		if _, alsoJob := a.jobAccounts[folded]; alsoJob {
			return "", "", "", fmt.Errorf("%w: the caller's account is both a shared project job's and a per-repository job's, and the two classes do not have the same routes", ErrUnverifiedJob)
		}
		if _, alsoReview := a.reviewAccounts[folded]; alsoReview {
			return "", "", "", fmt.Errorf("%w: the caller's account is both a shared project job's and a review job's, and the two classes do not have the same routes", ErrUnverifiedJob)
		}
		if err := checkCallerToken(claims, now); err != nil {
			return "", "", "", err
		}
		return sa.Email, sa.Profile, ClassShared, nil
	}
	// The review class is read before the per-repository table, and an account
	// a deployment's input puts in both is refused rather than admitted: the
	// two classes do not have the same routes — a review caller is offered one
	// account's model credential and nothing else — and the wider class is the
	// one the lookup below would answer with, so the narrower one has to be
	// asked first.
	if ra, review := a.reviewAccounts[folded]; review {
		if _, alsoJob := a.jobAccounts[folded]; alsoJob {
			return "", "", "", fmt.Errorf("%w: the caller's account is both a review job's and a per-repository job's, and the two classes do not have the same routes", ErrUnverifiedJob)
		}
		if err := checkCallerToken(claims, now); err != nil {
			return "", "", "", err
		}
		return ra.Email, "", ClassReview, nil
	}
	// The profile-job class is read last of the three, and the order is the
	// narrowness of the routes the two others do not share: its ONE account is
	// served by the run's claim set and nothing the account holds (F25), so a
	// call of the class is admitted here and then bound by that claim set — the
	// arms above are read first because an account a deployment put in two of
	// the classes is refused rather than admitted as one of them.
	if a.profileJobAccount != "" && folded == foldedAddress(a.profileJobAccount) {
		if err := checkCallerToken(claims, now); err != nil {
			return "", "", "", err
		}
		return a.profileJobAccount, "", ClassProfileJob, nil
	}
	account, ok := a.jobAccounts[folded]
	if !ok {
		return "", "", "", fmt.Errorf("%w: the caller is not one of the installation's job service accounts", ErrUnverifiedJob)
	}
	if err := checkCallerToken(claims, now); err != nil {
		return "", "", "", err
	}
	// The account this returns is the configured spelling, not the claim's:
	// the two are the same address in whatever case the token carries, and the
	// one this service writes to its audit line (C1.13) is the one an operator
	// configured and can search for (review nit).
	return account, "", ClassRepository, nil
}

// callerClaims verifies the caller's Google ID token as far as its identity and
// returns the claim set and the email folded to ASCII lower case. It is the
// WHOLE of what every class of caller shares: the signature against Google's own
// certificates, Google as the issuer, and an email claim that is one an account
// of this installation could be spelled with. Which set that folded address is
// then looked up in — the job accounts, the review jobs, the shared jobs, the
// verifier list or the people — is the caller's class's own answer, and it is
// the only place the classes differ.
//
// The audience is the one check that is NOT here, and it is out for the reason
// the classes are: the people classes' tokens may carry gcloud's own client id
// where every other class's must carry this service's URL (GcloudAudience), so
// the audience is a fact about the class and is checked by each entry point
// with checkCallerAudience once the class is known.
//
// It is written once so that the verifier branch (VerifyVerifier) and the read
// mints are the same token check as a job token and not a second spelling of it
// (D1068): the audience and the list the folded address is matched against are
// the class's own answers on either side of this call, so a rule added here
// reaches every class at once.
//
// The email is folded to lower case *as ASCII* before it is matched, and an
// address that is not printable ASCII is refused rather than folded
// (review nit). strings.ToLower is Unicode-aware, so it folds characters that
// merely look like the ones a service account's address is made of — U+212A
// KELVIN SIGN lowercases to 'k', U+0130 to 'i' — and a claim whose spelling the
// issuer let the caller choose would then be matched against an account it is
// not. Every Google service account address is ASCII, so nothing a real caller
// presents is lost by the rule.
func (a *Authenticator) callerClaims(ctx context.Context, tok string) (map[string]any, string, error) {
	// The body is callerClaimsFrom's, because the intake verifies the launcher
	// class over Google's ID-token keys alone and must run this check rather
	// than a second spelling of it (launchers.go).
	return callerClaimsFrom(ctx, a.cfg.JobKeys, tok)
}

// VerifyVerifier admits the caller of the verify route, or refuses it with
// ErrUnverifiedJob (the caller is not one of the installation's verifiers) or
// ErrUnavailable (the key set could not be read). It answers the configured
// spelling of the address that matched, which is what the audit line carries, or
// the empty string with an error — never a partially verified caller.
//
// The check is verifyJob's token check MINUS one gate and against one other
// list (D1068, spec §5.4), and the two differences are stated rather than
// implied:
//
//   - the folded address is matched against AuthConfig.VerifierAccounts rather
//     than against the installation's job accounts, because a verifier is not
//     one of them;
//   - the shared-job gate does not apply, because a verifier is not a job of
//     this installation's job set AT ALL — not a per-repository one and not a
//     shared project one. An address that is both a shared job's account and a
//     verifier is therefore admitted here, and that is the class's own answer
//     and not an oversight: the gate refuses a run that would be launched as an
//     account the phase-3 rules do not yet cover, and a verifier launches
//     nothing.
//
// Which set a caller is looked up in is what makes it a class, so this is a
// branch beside verifyJob and not a second verifier: the signature, the issuer,
// the fold and the token's own window are shared code, and the audience is this
// class's own line (checkCallerAudience) exactly as it is every other class's.
// This is also why it takes the caller's token directly rather than a Request:
// the verify path is answered ahead of RequestFromHTTP (server.go), so a
// Request is the one thing its caller cannot build.
func (a *Authenticator) VerifyVerifier(ctx context.Context, tok string) (string, error) {
	now := a.now()
	claims, folded, err := a.callerClaims(ctx, tok)
	if err != nil {
		return "", err
	}
	// The verifier is not one of the people classes, and it is not admitted on
	// their audience: it mints for this service's URL like every class but the
	// two that are people (GcloudAudience).
	if err := checkCallerAudience(claims, a.cfg.Audience); err != nil {
		return "", err
	}
	account, ok := a.verifierAccounts[folded]
	if !ok {
		// The reason names the class and never the address: it is the caller's
		// own claim set, and the package doc's no-echo rule is that no refusal
		// repeats what a caller presented.
		return "", fmt.Errorf("%w: the caller is not one of this installation's verifiers, so it may not ask about a verdict", ErrUnverifiedJob)
	}
	if err := checkCallerToken(claims, now); err != nil {
		return "", err
	}
	return account, nil
}

// VerifyReadCaller admits the caller of the Bitbucket read mint, or refuses it
// with ErrUnverifiedJob (the caller is neither one of the installation's people
// nor its coordinator) or ErrUnavailable (the key set could not be read). It
// answers the configured spelling of the address that matched, which is what
// the audit line carries, or the empty string with an error — never a partially
// verified caller.
//
// The route has TWO classes and this one function is both, because they are
// one admission read twice (BB5, B5). The person class is BB4's: the
// installation's operators, who run `fugaro coordinator status` on their own
// machine. The coordinator class is the coordinator Cloud Run job's service
// account, which runs the sweep — also not a run of this installation, also
// holding no run identity. Both ask the same question of the same route (may
// this caller have a read-scoped token for a repository of this installation's
// workspace), and both are answered by the same mint, so a second entry point
// would be a second place for the token check to be spelled.
//
// What makes them two classes is still the list the folded address is looked up
// in, and the order is the whole of the rule: the people first, then the
// coordinator, and nothing else. Neither lookup may widen — the class is the
// deployment's statement and not the shape of an address — which is why the
// coordinator's OWN planned resident service (coordinator P7) is refused like
// any other stranger even though it has exactly this account's shape.
//
// It is VerifyVerifier's mechanism and not a third spelling of the token check:
// the signature, the issuer, the email fold and the token's own window are the
// same shared code (callerClaims, checkCallerToken).
//
// The two classes part company on the AUDIENCE, and it is the one thing about
// this route that is not shared with any other: a person's token may carry
// gcloud's own client id, which is all a plain `gcloud auth
// print-identity-token` can mint for a user account (GcloudAudience, with the
// replay tradeoff stated there), while the coordinator job — like every class
// whose caller is not a person — still presents a token for this service's own
// URL. Which audiences each class may carry is readCallerClass's answer.
//
// It takes the caller's token directly for VerifyVerifier's reason: the read
// route is answered ahead of RequestFromHTTP (server.go), because neither class
// holds a run identity and the shared parse refuses a call that has none.
func (a *Authenticator) VerifyReadCaller(ctx context.Context, tok string) (string, error) {
	now := a.now()
	claims, folded, err := a.callerClaims(ctx, tok)
	if err != nil {
		return "", err
	}
	// The class is read before the audience, because the audience is the one
	// thing the route's two classes do NOT share: a person may present the
	// token a plain `gcloud auth print-identity-token` mints (GcloudAudience),
	// while the coordinator job mints for this service's own URL and may carry
	// nothing else (readCallerClass). A caller on
	// neither list is refused by its class and never learns which audiences
	// this service would have taken.
	account, auds, ok := a.readCallerClass(folded)
	if !ok {
		// The reason names both classes and never the address, for the reason
		// VerifyVerifier's does.
		return "", fmt.Errorf("%w: the caller is neither one of this installation's people nor its coordinator, so it may not mint a Bitbucket read token", ErrUnverifiedJob)
	}
	if err := checkCallerAudience(claims, auds...); err != nil {
		return "", err
	}
	if err := checkCallerToken(claims, now); err != nil {
		return "", err
	}
	return account, nil
}

// readCallerClass answers which of the read mint's two classes a verified email
// belongs to, the configured spelling of that account — the "who" the audit
// line writes, for the reason verifyJob returns the configured one — and the
// audiences the class's ID token may carry.
//
// The two sets are the route's whole class rule and they are deliberately
// different sizes: the person admits GcloudAudience and ADCAudience beside
// this service's URL, and the coordinator admits this service's URL alone. That asymmetry is the
// owner's ruling of 2026-11-04, and it is here rather than at the two call
// sites so that no entry point can admit a class with another class's
// audiences.
func (a *Authenticator) readCallerClass(folded string) (account string, auds []string, ok bool) {
	if account, ok := a.personAccounts[folded]; ok {
		return account, []string{a.cfg.Audience, GcloudAudience, ADCAudience}, true
	}
	if a.coordinatorAccount != "" && folded == a.coordinatorAccount {
		return a.cfg.CoordinatorAccount, []string{a.cfg.Audience}, true
	}
	return "", nil, false
}

// VerifyPersonCaller admits the caller of the GitHub read mint (githubread.go),
// or refuses it with ErrUnverifiedJob (the caller is not one of the
// installation's people) or ErrUnavailable (the key set could not be read). It
// answers the configured spelling of the address that matched, which is what the
// audit line carries, or the empty string with an error — never a partially
// verified caller.
//
// It is VerifyReadCaller's mechanism with ONE list and not a third spelling of
// the token check: the signature, the issuer, the email fold and the token's
// own window are the same shared code (callerClaims, checkCallerToken). What it
// leaves out is the coordinator, and that is the whole of the difference — the
// audience is not a difference at all: this route's one class is the person,
// and the person is the one class OF THIS ROUTE that admits the two audiences a
// person's own mint carries beside this service's URL (GcloudAudience and
// ADCAudience admit them to the launcher class too, which is another route's
// caller: D1938).
//
// The coordinator class is NOT admitted here on purpose. It is admitted on the
// Bitbucket read mint because it holds no Bitbucket credential of its own: BB4's
// whole answer is that the service's read consumer is the only Bitbucket
// credential in the installation, so the job that reads Bitbucket must ask for a
// token. A GitHub read is the other way round — the coordinator job is handed
// the App's ID and key by the deployment (coordinatorAppCredential) and mints its
// own read-only token with them — so admitting it here would be a second way for
// it to reach the same credential, widening this route for a caller that has no
// use for it. The person is the one caller this route exists for: their machine
// holds no App key, and this is where they get a token instead.
//
// It takes the caller's token directly for VerifyReadCaller's reason: the route
// is answered ahead of RequestFromHTTP (server.go), because a person holds no run
// identity and the shared parse refuses a call that has none.
func (a *Authenticator) VerifyPersonCaller(ctx context.Context, tok string) (string, error) {
	now := a.now()
	claims, folded, err := a.callerClaims(ctx, tok)
	if err != nil {
		return "", err
	}
	account, ok := a.personAccounts[folded]
	if !ok {
		// The reason names the class and never the address, for the reason
		// VerifyVerifier's does.
		return "", fmt.Errorf("%w: the caller is not one of this installation's people, so it may not mint a GitHub read token", ErrUnverifiedJob)
	}
	if err := checkCallerAudience(claims, a.cfg.Audience, GcloudAudience, ADCAudience); err != nil {
		return "", err
	}
	if err := checkCallerToken(claims, now); err != nil {
		return "", err
	}
	return account, nil
}

// VerifyOrchestrator admits the caller of the merge mint (mergemint.go, E16,
// D2049), or refuses it with ErrUnverifiedJob (the caller is not one of the
// installation's orchestrator accounts) or ErrUnavailable (the key set could
// not be read). It answers the configured spelling of the address that matched,
// which is what the audit line carries, or the empty string with an error —
// never a partially verified caller.
//
// It is VerifyVerifier's mechanism against one more list and not a fourth
// spelling of the token check: the signature, the issuer, the email fold and
// the token's own window are the same shared code (callerClaims,
// checkCallerToken).
//
// The audience is the whole of the class restriction and it is the reason this
// entry point exists rather than a widening of the person class: this route's
// caller mints for this service's own URL and may carry NOTHING else. A plain
// `gcloud auth print-identity-token` mints for gcloud's own client id
// (GcloudAudience) and cannot mint for a custom audience at all, so the token
// an operator's ambient credentials produce — and therefore the token a
// coding-agent session on the daemon's own machine produces — is refused here
// before any list is consulted. What that session CAN do is impersonate the
// account this list names, which is the residual OrchestratorAccounts states.
//
// It takes the caller's token directly for VerifyVerifier's reason: the merge
// route is answered ahead of RequestFromHTTP (server.go), because the daemon
// holds no run identity and the shared parse refuses a call that has none.
func (a *Authenticator) VerifyOrchestrator(ctx context.Context, tok string) (string, error) {
	now := a.now()
	claims, folded, err := a.callerClaims(ctx, tok)
	if err != nil {
		return "", err
	}
	if err := checkCallerAudience(claims, a.cfg.Audience); err != nil {
		return "", err
	}
	account, ok := a.orchestratorAccounts[folded]
	if !ok {
		// The reason names the class and never the address, for the reason
		// VerifyVerifier's does.
		return "", fmt.Errorf("%w: the caller is not this installation's orchestrator daemon, so it may not mint a merge token", ErrUnverifiedJob)
	}
	if err := checkCallerToken(claims, now); err != nil {
		return "", err
	}
	return account, nil
}

// OrchestratorInstalled reports whether this installation runs a resident
// orchestrator at all (D3186): an installation whose roster of orchestrator
// accounts is empty has nobody to resume a paused run, so a project served by
// one suspends nothing and its exhausted runs halt where they always did.
//
// It is the roster alone and never the project's own switch, which is the other
// half and is read from the published policy (OrchestratorOn): a switch a
// person turned off is a project's decision, and an installation that names no
// orchestrator has no decision to make.
func (a *Authenticator) OrchestratorInstalled() bool { return len(a.orchestratorAccounts) > 0 }

// VerifyBuildCaller admits the caller of the build route (buildtoken.go), or
// refuses it with ErrUnverifiedJob (the caller is not one of the installation's
// build service accounts) or ErrUnavailable (the key set could not be read). It
// answers the configured spelling of the address that matched, which is what
// the audit line carries, or the empty string with an error — never a partially
// verified caller.
//
// It is VerifyVerifier's mechanism against one more list and not a sixth
// spelling of the token check: the signature, the issuer, the email fold and
// the token's own window are the same shared code (callerClaims,
// checkCallerToken), and the audience is this class's own line
// (checkCallerAudience) exactly as it is every other class's — this service's
// own URL and nothing else, like every class whose caller is not a person.
//
// The class is the whole of the difference and it is B5's: a build identity is
// the account a project's catalog builds run as (B5's terraform), which holds
// no run identity and is not a job of this installation, so there is nothing
// here to pair and no repository this caller owns.
//
// It takes the caller's token directly for VerifyVerifier's reason: the build
// route is answered ahead of RequestFromHTTP (server.go), because a build holds
// no run identity and the shared parse refuses a call that has none.
func (a *Authenticator) VerifyBuildCaller(ctx context.Context, tok string) (string, error) {
	now := a.now()
	claims, folded, err := a.callerClaims(ctx, tok)
	if err != nil {
		return "", err
	}
	if err := checkCallerAudience(claims, a.cfg.Audience); err != nil {
		return "", err
	}
	account, ok := a.buildAccounts[folded]
	if !ok {
		// The reason names the class and never the address, for the reason
		// VerifyVerifier's does.
		return "", fmt.Errorf("%w: the caller is not one of this installation's build service accounts, so it may not mint a build's credential", ErrUnverifiedJob)
	}
	if err := checkCallerToken(claims, now); err != nil {
		return "", err
	}
	return account, nil
}

// VerifyRepoBuild admits the caller of the build-credentials route (build.go),
// or refuses it with ErrUnverifiedJob (the caller is not one of this
// installation's repositories' build accounts) or ErrUnavailable (the key set
// could not be read). It answers the row the address matched — the repository,
// its slug and its provider — or the zero row with an error, never a partially
// verified caller.
//
// It is VerifyBuildCaller's mechanism against one more list and not a seventh
// spelling of the token check: the signature, the issuer, the email fold and the
// token's own window are the same shared code (callerClaims, checkCallerToken),
// and the audience is this class's own line (checkCallerAudience) exactly as it
// is every other class's — this service's own URL and nothing else, like every
// class whose caller is not a person.
//
// The class is the whole of the difference from VerifyBuildCaller, and it is
// B4.3's: a repository's build is the account its image build and daily check
// run as (gcp.BuildServiceAccountID), which holds no run identity and is a job
// of no repository — so there is nothing to pair and nothing the call decides.
// The repository the caller is served IS the row, and no field of the call can
// reach it (G20): a build of one repository is answered that repository's
// credentials and never a name it typed.
//
// It takes the caller's token directly for VerifyBuildCaller's reason: the route
// is answered ahead of RequestFromHTTP, because a build holds no run identity
// and the shared parse refuses a call that has none.
func (a *Authenticator) VerifyRepoBuild(ctx context.Context, tok string) (RepoBuildAccount, error) {
	now := a.now()
	claims, folded, err := a.callerClaims(ctx, tok)
	if err != nil {
		return RepoBuildAccount{}, err
	}
	if err := checkCallerAudience(claims, a.cfg.Audience); err != nil {
		return RepoBuildAccount{}, err
	}
	row, ok := a.repoBuildAccounts[folded]
	if !ok {
		// The reason names the class and never the address, for the reason
		// VerifyVerifier's does.
		return RepoBuildAccount{}, fmt.Errorf("%w: the caller is not one of this installation's repositories' build service accounts, so it may not mint a build's credentials", ErrUnverifiedJob)
	}
	if err := checkCallerToken(claims, now); err != nil {
		return RepoBuildAccount{}, err
	}
	return row, nil
}

// LauncherCaller is a verified launcher (D1938): a member of the installation
// who may ask this service for a slip and reach the intake, answered as the
// two facts about them the two routes key on.
//
// It is not the run's Identity and not a class of the model path: a launcher
// holds no run identity and is admitted on no route of the model path: the run
// route, the read mints and the verify route are all looked up in other lists,
// and that is why the two places that consume it, the grant route (DS1.3) and
// the intake (DS2.1, another process's route entirely), take the token
// directly, the shape VerifyVerifier and the read mints already take.
//
// Every field is a claim Google signed for an address this installation
// configured; nothing in it is a credential, and no credential value can be
// in it.
type LauncherCaller struct {
	// Account is the verified address, in the spelling the deployment
	// configured: the "who" an audit line writes, for the reason
	// Identity.JobAccount is that same spelling.
	Account string
	// Sub is the Google account id — the token's `sub` claim, digits only, at
	// most maxLauncherSubDigits of them — and it is the launcher's IDENTITY
	// for both routes that consume it: the slip records it as the run's owner
	// (DS1.1's Owner(sub)) and the intake derives the secret prefix
	// fugaro_u_<id>_<name> from it (R1, R3, DS2.1). It is the token's and
	// never a value read off this deployment's lists: the roster is keyed by
	// email, so a configured id would be a second spelling of who the caller
	// is, and the one Google signed is the only one a caller cannot write.
	Sub string
}

// maxLauncherSubDigits is gateway.MaxCredentialOwnerDigits: the width of a Google account id, which
// the run's proxy and this service both hold a value to — one definition, in the package both ends of
// the wire can see (this service imports the gateway, and the gateway cannot import this service,
// F26). The number's own reasoning, and why the bound is a shape check rather than a fence, is that
// constant's doc: it is not respelled here, because a bound spelled twice is a bound that can drift
// with nothing red.
const maxLauncherSubDigits = gateway.MaxCredentialOwnerDigits

// VerifyLauncher admits the caller of the grant route and of the intake, or
// refuses it with ErrUnverifiedJob (the caller is not one of the
// installation's launchers, its email is not verified, its token is for
// another audience, or its `sub` is not a Google account id) or ErrUnavailable
// (the key set could not be read). It answers the account and the account id
// the token names, or the zero value with an error — never a partially
// verified caller.
//
// It is the fifth caller class and the SECOND of the two that are people
// (D1938, F25). What makes it a class is the list the folded address is looked
// up in, exactly as it is for every other one: this service's PersonAccounts
// are the installation's operators and its read mints, and an installation's
// other members launch runs and hold nothing else. Widening the person class
// was the alternative D1938 refused, and the reason is in that class's own doc
// comment: the read mint returns a token reaching the installing person's
// whole workspace, which is not what a launcher asked for.
//
// The mechanism is the person class's, and it is deliberately not a third
// spelling of the token check: the signature, the issuer, the email fold and
// the token's own window are the shared code (callerClaims, checkCallerToken),
// and the audience is this class's own line. Which audiences those are is the
// same answer the person class gives — this service's URL and gcloud's own
// client id (GcloudAudience) and the client id its ADC mints for (ADCAudience)
// — and for the same reason: a launcher's token is minted on their own machine,
// and a user account cannot mint for another audience at all (`gcloud auth
// print-identity-token --audiences` is refused for one). Neither audience is
// scoped to this service and either is
// replayable at it for about an hour (F26, D1939, D1944, which accept it and
// leave the SECURITY.md text that says so to DS4.3): what bounds the replay is
// the class's own admission, the
// roster it is held to, and the fact that the grant it buys is a slip bound to
// a run the caller then has to launch.
//
// What it adds to the person class's check is the account id. A person's
// caller is answered by its address and nothing else, because the read mints
// key on an address; a launcher's routes key on the Google account id, so the
// `sub` claim is read here, held to the shape the intake can build a name from
// (digits only, at most maxLauncherSubDigits — R1's grammar) and refused
// rather than carried when it is not: an id this class cannot answer with is
// one no secret prefix could be written under, and a class that answered an
// empty or a partly-read id would be one whose writes land somewhere else.
//
// It takes the caller's token directly for VerifyReadCaller's reason: both
// routes it serves are answered ahead of RequestFromHTTP (the grant route
// because a launcher holds no run identity, and the intake because it is
// another process's route entirely), so a Request is the one thing its caller
// cannot build.
func (a *Authenticator) VerifyLauncher(ctx context.Context, tok string) (LauncherCaller, error) {
	// The body is verifyLauncherCaller's, because the intake verifies this
	// class too and over a construction that holds only what the class reads
	// (launchers.go): one body, so a rule added to it reaches both.
	return verifyLauncherCaller(ctx, a.cfg.JobKeys, a.launcherAccounts, a.cfg.Audience, a.now(), tok)
}

// VerifyServiceAccountLauncher admits a caller of the roster's service-account
// class, or refuses it with ErrUnverifiedJob (the caller is not one of the
// installation's roster service accounts, its email is not verified, its token
// is for another audience, or its `sub` is not a Google account id) or
// ErrUnavailable (the key set could not be read). It answers the account and
// the account id the token names, or the zero value with an error — never a
// partially verified caller.
//
// It is the caller class of the ticket route's second arm (LM3, D3123): the
// `serviceAccount:` members of the roster, which launch runs today through the
// CLI's own gate (F4) and which D3123 answers with a class of their own at the
// issuer rather than a widening of the launcher list. The list is
// LauncherServiceAccounts and this entry point is the whole of what makes the
// class: the launcher list refuses this shape and this one refuses the
// other's, so no address can be admitted as both, and a caller's class is the
// entry point that admitted it rather than a flag read off its token.
//
// The mechanism is the launcher class's, and it is deliberately not a third
// spelling of the token check: the signature, the issuer, the email fold and
// the token's own window are the shared code (callerClaimsFrom,
// checkCallerToken), and the audience is this class's own line — this
// service's URL ALONE, because a service account's token is obtained on
// purpose with the audience asked for, and the one a person's ambient
// credentials mint (GcloudAudience) is refused here as it is at every class
// whose caller is not a person.
//
// It takes the caller's token directly for VerifyLauncher's reason: the ticket
// route is answered ahead of RequestFromHTTP — a ticket is asked for before the
// run exists — so a Request is the one thing its caller cannot build.
func (a *Authenticator) VerifyServiceAccountLauncher(ctx context.Context, tok string) (LauncherCaller, error) {
	// The body is verifyServiceAccountCaller's, because the intake's
	// construction holds this class too (launchers.go) and the two must agree
	// about it: one body, so a rule added to it reaches both.
	return verifyServiceAccountCaller(ctx, a.cfg.JobKeys, a.launcherServiceAccounts, a.cfg.Audience, a.now(), tok)
}

// launcherSub reads the token's `sub` claim and holds it to the shape the
// intake's name grammar can use: the digits of a Google account id, and no
// more than maxLauncherSubDigits of them. That check is
// gateway.ValidCredentialOwner's — one definition of the rule for both ends of
// the wire — so a widening here would widen what a credential's owner header
// may name as well.
//
// The claim must be a JSON STRING of digits. A `sub` that is a number is
// refused rather than stringified — the issuer writes it as a string, and a
// value this code converted would be a second spelling of an account id in a
// place where a secret's name is chosen — and so is one with a sign, a space,
// a decimal point or any non-ASCII digit: `\d` in a Go byte loop is '0' to
// '9', which is exactly the grammar R1 gives the `<id>` of
// fugaro_u_<id>_<name>.
func launcherSub(claims map[string]any) (string, bool) {
	sub := claimString(claims, "sub")
	if !gateway.ValidCredentialOwner(sub) {
		return "", false
	}
	return sub, true
}

// checkCallerAudience holds the caller's ID token to the audiences its OWN
// class may carry, and it is a per-class check rather than a shared one: the
// person class admits the two audiences a person's own mint carries beside this
// service's URL (GcloudAudience, the owner's ruling of 2026-11-04, and
// ADCAudience), and so does the launcher class (D1944) — every other class,
// job, review, verifier and coordinator, admits this service's URL alone.
//
// A caller that presents anything else is refused, and the refusal names no
// audience: which audiences this service would have taken is not a fact a
// stranger's token gets to learn, and the package doc's no-echo rule holds for
// a claim as it does for a key id.
func checkCallerAudience(claims map[string]any, auds ...string) error {
	aud := claimString(claims, "aud")
	for _, want := range auds {
		if aud == want {
			return nil
		}
	}
	return fmt.Errorf("%w: the caller's ID token is for another audience", ErrUnverifiedJob)
}

// checkCallerToken is the rest of the caller's ID token's checks, and they are
// the same four for every class of caller: the address it names is verified,
// the token has not expired, and it is neither issued in the future nor
// carried before it is valid.
//
// The last two are the run identity's own window checks (verifyRun): Google's
// ID tokens carry an iat, and a nbf is checked when it is there, because a
// token this service cannot yet honour is not one it admits (review nit).
func checkCallerToken(claims map[string]any, now time.Time) error {
	if verified, ok := claims["email_verified"].(bool); !ok || !verified {
		return fmt.Errorf("%w: the caller's email is not verified", ErrUnverifiedJob)
	}
	if exp, ok := claimInt(claims, "exp"); !ok || !now.Before(time.Unix(exp, 0)) {
		return fmt.Errorf("%w: the caller's ID token has expired", ErrUnverifiedJob)
	}
	if iat, ok := claimInt(claims, "iat"); ok && time.Unix(iat, 0).After(now.Add(clockSkew)) {
		return fmt.Errorf("%w: the caller's ID token is issued in the future", ErrUnverifiedJob)
	}
	if nbf, ok := claimInt(claims, "nbf"); ok && time.Unix(nbf, 0).After(now.Add(clockSkew)) {
		return fmt.Errorf("%w: the caller's ID token is not valid yet", ErrUnverifiedJob)
	}
	return nil
}

// foldEmail folds an email address to lower case as ASCII, reporting false for
// anything that is not printable ASCII (no space, 0x21 to 0x7e) within the
// header bound. The ASCII-only rule is printableHeaderValue's, and it is why
// this is not strings.ToLower alone: that folds by Unicode rules, and a Unicode
// fold turns characters that merely look like a letter of an address into that
// letter.
func foldEmail(email string) (string, bool) {
	if !printableHeaderValue(email, maxHeaderTokenBytes) {
		return "", false
	}
	return strings.ToLower(email), true
}

// firebaseIssuer is the issuer a Firebase project mints its ID tokens under,
// and the value every run identity's `iss` is held to (verifyRun). It is
// derived from the project id because there is nothing else it could be: the
// signature is verified against Google's published Firebase signing keys, which
// are one global set for every project (GoogleKeysURL), so what tells one
// project's tokens from another's is the pair aud/iss.
//
// It has a name because two deployments on either side of the wire have to
// derive it the same way: a member's launcher pins the issuer its own config
// holds (internal/localcfg's WorkspaceIssuer), and the workspace's service
// checks the run identity against its own spelling of the same derivation. A
// test holds the two to each other, so a change to one is a failing test rather
// than a service that refuses every honest call.
func firebaseIssuer(firebaseProject string) string {
	return "https://securetoken.google.com/" + firebaseProject
}

// verifyRun checks the run's budget identity and its liveness.
func (a *Authenticator) verifyRun(ctx context.Context, tok string, now time.Time) (Identity, error) {
	head, claims, err := decodeJWT(tok)
	if err != nil {
		return Identity{}, fmt.Errorf("%w: the run identity is not a JWT", ErrUnverified)
	}
	if alg := claimString(head, "alg"); alg != "RS256" {
		return Identity{}, fmt.Errorf("%w: the run identity is not signed with RS256", ErrUnverified)
	}
	key, err := a.cfg.Keys.Key(ctx, claimString(head, "kid"))
	if err != nil {
		if errors.Is(err, ErrUnknownKeyID) {
			// A kid Google does not publish is a refusal of the token, not a
			// service failure. The key source's own message is what says so,
			// and it names no kid: the kid is the caller's text, and the
			// package doc's no-echo rule is that no refusal repeats it.
			return Identity{}, fmt.Errorf("%w: %w", ErrUnverified, err)
		}
		return Identity{}, err
	}
	if err := verifySignature(tok, key); err != nil {
		return Identity{}, fmt.Errorf("%w: the run identity's signature does not verify", ErrUnverified)
	}
	if aud := claimString(claims, "aud"); aud != a.cfg.FirebaseProject {
		return Identity{}, fmt.Errorf("%w: the run identity was issued for another Firebase project", ErrUnverified)
	}
	if iss := claimString(claims, "iss"); iss != firebaseIssuer(a.cfg.FirebaseProject) {
		return Identity{}, fmt.Errorf("%w: the run identity was not issued by this project's Firebase", ErrUnverified)
	}
	if exp, ok := claimInt(claims, "exp"); !ok || !now.Before(time.Unix(exp, 0)) {
		return Identity{}, fmt.Errorf("%w: the run identity's ID token has expired", ErrUnverified)
	}
	if iat, ok := claimInt(claims, "iat"); ok && time.Unix(iat, 0).After(now.Add(clockSkew)) {
		return Identity{}, fmt.Errorf("%w: the run identity's ID token is issued in the future", ErrUnverified)
	}

	// The uid names the run, and the claims must agree with it: a token for
	// one run may never be read as another's.
	//
	// Both of the claims that carry the uid are required, and they must be the
	// same value: sub is the uid the rules honour (auth.uid) and user_id is
	// the copy Firebase writes beside it. Reading whichever one is present
	// would admit a token that names the run in one claim and nothing (or
	// something else) in the other, so a missing claim is a refusal rather
	// than a fallback.
	sub, uid := claimString(claims, "sub"), claimString(claims, "user_id")
	if sub == "" || uid == "" {
		return Identity{}, fmt.Errorf("%w: the run identity carries no uid (sub and user_id are both required)", ErrUnverified)
	}
	if sub != uid {
		return Identity{}, fmt.Errorf("%w: the run identity names two different uids", ErrUnverified)
	}
	slug, run, ok := splitRunUID(sub)
	if !ok {
		return Identity{}, fmt.Errorf("%w: the run identity's uid is not r~<slug>~<run>", ErrUnverified)
	}
	if claimString(claims, "fs") != slug || claimString(claims, "fr") != run {
		return Identity{}, fmt.Errorf("%w: the run identity's claims name another run than its uid", ErrUnverified)
	}
	if fp := claimString(claims, "fp"); fp != a.cfg.Project {
		return Identity{}, fmt.Errorf("%w: the run identity names another Fugaro project", ErrUnverified)
	}
	fxMS, ok := claimInt(claims, "fx")
	if !ok {
		return Identity{}, fmt.Errorf("%w: the run identity carries no fx", ErrUnverified)
	}
	fx := time.UnixMilli(fxMS).UTC()
	if !fx.After(now) {
		return Identity{}, fmt.Errorf("%w: the run identity's fx has passed", ErrUnverified)
	}
	branch, prs, err := branchClaims(claims, run)
	if err != nil {
		return Identity{}, err
	}
	contexts, err := contextRepoClaims(claims)
	if err != nil {
		return Identity{}, err
	}
	repo, err := repoClaim(claims, slug)
	if err != nil {
		return Identity{}, err
	}
	workflow, purpose, profileJob, err := runScopeClaims(claims)
	if err != nil {
		return Identity{}, err
	}
	if err := a.checkLive(ctx, slug, run, now); err != nil {
		return Identity{}, err
	}
	return Identity{
		Slug:         slug,
		Repo:         repo,
		Run:          run,
		Project:      a.cfg.Project,
		FX:           fx,
		Launcher:     claimString(claims, "rb"),
		Branch:       branch,
		PRs:          prs,
		ContextRepos: contexts,
		Workflow:     workflow,
		Purpose:      purpose,
		ProfileJob:   profileJob,
	}, nil
}

// runScopeClaims reads the run-scope claim set off a verified run identity: the
// workflow the run implements (fw), whether it codes or reviews (fpu), and the
// profile job the launcher landed it on (fpj), all of them RS7's, which the
// launcher's ticket mints.
//
// Every one of the three is optional and is read as it stands, because a
// launcher of the release behind mints none of them: an identity that carries
// none is served by the account's own row (callScope's release-behind path), and
// a claim read as empty here never widens what that path already served. What is
// NOT optional is the shape of a claim that IS present: fpu must be one of the
// contract's two purposes and fpj a string, and either failing is a refusal of
// the identity rather than a claim read as none — the rule contextRepoClaims
// keeps for fcr, and for its reason: the two answers differ, and the one a
// launcher meant is not this service's to guess. The workflow's name is held to
// nothing here: whether a workflow exists is the repository's own record and not
// something a signature could prove (RunScope.Validate's own limit).
//
// No value is repeated in a refusal. A purpose and a job name are read off a
// caller's claim set, and the package's no-echo rule holds for them as it does
// for the kid.
func runScopeClaims(claims map[string]any) (workflow, purpose, profileJob string, err error) {
	if raw, present := claims[token.ClaimWorkflow]; present {
		wf, ok := raw.(string)
		if !ok {
			return "", "", "", fmt.Errorf("%w: the run identity's fw is not a workflow name", ErrUnverified)
		}
		workflow = wf
	}
	if raw, present := claims[token.ClaimPurpose]; present {
		p, ok := raw.(string)
		if !ok || !identitywire.Purpose(p).Valid() {
			// A purpose this contract does not have — or one that is not a
			// string at all — is refused: the purpose is what the git token's
			// permission set is chosen by, and a reader's guess at which set it
			// meant is exactly the widening C-RS exists to remove.
			return "", "", "", fmt.Errorf("%w: the run identity's fpu is not a purpose this contract has (code or review)", ErrUnverified)
		}
		purpose = p
	}
	if raw, present := claims[token.ClaimProfileJob]; present {
		job, ok := raw.(string)
		if !ok {
			return "", "", "", fmt.Errorf("%w: the run identity's fpj is not a job name", ErrUnverified)
		}
		profileJob = job
	}
	return workflow, purpose, profileJob, nil
}

// contextRepoClaims reads the context-repository claim (fcr, C5a) of a verified
// run identity, and holds it to its rules.
//
// fcr is the list of repositories a run READS and never writes, and it is the
// whole boundary of the context mint (C5b, D613): the service cannot read the
// task, and the call it answers names the repositories the CALLER wants rather
// than the ones it may have — so the list it may be served is this claim, which
// the launcher minted and signed, and nothing else. That is why a claim this
// code cannot read is refused rather than read as none, the rule branchClaims
// keeps for fpr: a claim present but not an array of repository names is not a
// list this service may treat as empty, because the two answers differ — an
// empty list refuses every context repository a run has, which is at least
// fail-closed, while a list read wrongly could serve a repository the launch
// never named.
//
// Every entry is held to the canonical form the launcher writes it in
// (task.CanonicalRepo, applied by fugaro run before the claim is minted):
// owner/name, lower-cased, with no "." or ".." element. The rule is applied
// here as well and not trusted, because a signature says who wrote a claim and
// never what it may hold: an entry in another spelling would compare unequal to
// every repository the call names, so a run whose identity held one would be
// served nothing at all — a refusal an operator could not read, in place of the
// one this produces.
//
// An identity minted without the claim is admitted with an empty list and no
// error: every launcher before C5a minted one, and the context mint refuses such
// a run's calls by finding the claim empty — the same way the proxy refuses a
// push by finding fb empty (B1.4).
func contextRepoClaims(claims map[string]any) ([]string, error) {
	if _, present := claims[token.ClaimContextRepos]; !present {
		return nil, nil
	}
	repos, ok := token.ClaimStrings(claims, token.ClaimContextRepos)
	if !ok || len(repos) > token.MaxContextRepos {
		return nil, fmt.Errorf("%w: the run identity's fcr is not an array of at most %d context repositories", ErrUnverified, token.MaxContextRepos)
	}
	for _, repo := range repos {
		canonical, err := task.CanonicalRepo(repo)
		if err != nil || canonical != repo {
			// Nothing of the entry is repeated: it is caller text of unbounded
			// length, and the rule it broke is the whole of what an operator
			// needs to read (the same rule the branch claim's refusal keeps).
			return nil, fmt.Errorf("%w: the run identity's fcr names a repository that is not a canonical owner/name", ErrUnverified)
		}
	}
	return repos, nil
}

// repoClaim reads the run identity's repository claim (frp, D3740): the
// canonical "<provider>/<owner>/<name>" the launcher signed, re-validated here
// rather than trusted, because this service reads a signature and not the
// launcher's intent. The name must be canonical and must hash to the run's own
// slug (ValidateRepoClaim), so a claim naming another run's repository is the
// refusal the shape check's own.
//
// An identity minted without the claim answers empty and no error: every
// launcher of the release behind minted none, and its repository is resolved
// from the scope's table instead (ResolveRepo, R1). What is NOT optional is a
// claim that IS present: an frp that is not a string, or not a canonical name
// hashing to this slug, is refused rather than read as none, the rule
// contextRepoClaims and runScopeClaims keep — the two answers differ, and the
// one a launcher meant is not this service's to guess.
//
// No value is repeated in a refusal: the name is caller text, and the rules it
// broke are the whole of what an operator needs to read.
func repoClaim(claims map[string]any, slug string) (string, error) {
	raw, present := claims[token.ClaimRepo]
	if !present {
		return "", nil
	}
	name, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("%w: the run identity's frp is not a repository name", ErrUnverified)
	}
	if err := ValidateRepoClaim(slug, name); err != nil {
		return "", fmt.Errorf("%w: the run identity's frp is not this run's own repository", ErrUnverified)
	}
	return name, nil
}

// branchClaims reads the branch and pull-request claims (fb and fpr, G6) of a
// verified run identity, and holds them to their rules.
//
// fb is the branch the run may push, and it is checked here rather than
// trusted: it must be the form task.Spec validation already requires of every
// branch a run may continue (fugaro/<run id>), and it must be this run's own
// branch or one an earlier run created — a follow-up continues the branch the
// run that created it pushed, and its own fr is the follow-up, so a branch
// naming a LATER run is not one it can have inherited. An fb that is not a
// Fugaro branch is refused without repeating it: like the token's kid, it is
// caller text of unbounded length, while a branch that did match the form is
// bounded by it and may be named in the refusal.
//
// fpr is at most MaxPRs pull requests, each positive. A claim that is present
// but not an array of positive numbers is refused rather than read as none: a
// value this service cannot read is not a value it may treat as empty. fb is
// read the same way, so a claim that is present but is not a string — a
// number, an object, null — is refused too rather than read as "no branch"
// (an empty string is not a branch either, and is admitted like an absent
// claim: it binds nothing, and B1.4 refuses the push).
//
// An identity minted without either claim — every launcher before this one —
// is admitted with both empty; the proxy refuses its pushes later (B1.4).
func branchClaims(claims map[string]any, run string) (string, []int, error) {
	var prs []int
	if _, present := claims[token.ClaimPRs]; present {
		var ok bool
		if prs, ok = token.ClaimInts(claims, token.ClaimPRs); !ok || len(prs) > token.MaxPRs {
			return "", nil, fmt.Errorf("%w: the run identity's fpr is not an array of at most %d pull requests", ErrUnverified, token.MaxPRs)
		}
		for _, n := range prs {
			if n <= 0 {
				return "", nil, fmt.Errorf("%w: the run identity's fpr names a pull request that is not positive", ErrUnverified)
			}
		}
	}
	branch := ""
	if raw, present := claims[token.ClaimBranch]; present {
		s, ok := raw.(string)
		if !ok {
			return "", nil, fmt.Errorf("%w: the run identity's fb is not a branch", ErrUnverified)
		}
		branch = s
	}
	if branch == "" {
		return "", prs, nil
	}
	if !task.BranchRE.MatchString(branch) {
		return "", nil, fmt.Errorf("%w: the run identity's fb is not a Fugaro branch (fugaro/<run id>)", ErrUnverified)
	}
	if branchRun, _ := task.BranchRunID(branch); branchRun > run {
		return "", nil, fmt.Errorf("%w: the run identity's branch %s names a later run than its own, so the run cannot have inherited it", ErrUnverified, branch)
	}
	return branch, prs, nil
}

// checkLive refuses a run whose write-once outcome exists on any day from the
// day below its launch day to the day after this service's today: the window
// is the database's, whose clock may sit either side of this one, so every day
// an outcome can be written under is read whatever the skew (the two ends are
// argued at the loop). It is not agents/<slug>/<run>: the rules let the run's
// own token write there, so it is not evidence (W2).
func (a *Authenticator) checkLive(ctx context.Context, slug, run string, now time.Time) error {
	launch, ok := runDay(run)
	if !ok {
		return fmt.Errorf("%w: the run id names no launch time, so its outcome cannot be looked for", ErrUnverified)
	}
	today := budget.Day(now)
	if launch >= today {
		// The launch day is not the oldest day the outcome can be on: the day an
		// outcome is written under is the *database's* (the rules' DAYOK allows
		// today or yesterday, and todayExpr is the rules server's now), and that
		// clock is not ours. Behind the minter's, it puts the outcome of a run
		// whose id says today on the day we call yesterday; ahead of it, it puts
		// the outcome of a launch day ahead of ours there too. So the scan starts
		// a day before today whatever the launch day is — a launch day ahead of
		// today being this service's clock behind the minter's rather than
		// evidence that the run has not started, it is not scanned in the future
		// either. Widening the window can only find an outcome that is there: the
		// outcome is written once and never removed, so an extra day read can
		// never admit a live run.
		launch = today - 1
	}
	if today-launch > maxRunDays {
		return fmt.Errorf("%w: the run id names a launch older than any identity's fx can reach", ErrUnverified)
	}
	// The scan ends one day ABOVE today, not at it: the day an outcome is
	// written under is the database's (the rules' todayExpr is the rules
	// server's now), and the database's clock can be ahead of this service's
	// just as it can be behind, so a run that ended moments before the
	// database's midnight writes its outcome under a day this clock still calls
	// tomorrow. A scan that stopped at today would admit that run (review nit).
	// Reading the extra day can only find an outcome that is there — it is
	// written once and never removed — so it can never admit a live run, the
	// same argument that widens the window at the launch end above.
	//
	// The scan ends one day BELOW the launch day for the same reason read the
	// other way: the launch day is the run id's, but the day the outcome
	// carries is the database's, and DAYOK admits the database's today or its
	// YESTERDAY — so a run launched today, whose outcome is written as the
	// database's yesterday (the slot DAYOK keeps for a run that spans the
	// database's midnight, and the day a clock behind this one puts a
	// launch-day end on), lands on the day below its own launch day. The end
	// itself is within a day of the launch (fx, and maxRunDays here), so the
	// day below the launch day is the lowest day an outcome of this run can
	// carry and the scan stops there. A scan that stopped at the launch day
	// would admit that ended run, and the write-once revocation W2 rests on
	// cannot have that hole. Reading the extra day can only find an outcome
	// that is there, the argument above.
	for day := today + 1; day >= launch-1; day-- {
		exists, err := a.cfg.Outcomes.OutcomeExists(ctx, day, slug, run)
		if err != nil {
			return fmt.Errorf("%w: the run's outcome could not be read", ErrUnavailable)
		}
		if exists {
			return &RunEnded{Slug: slug, Run: run}
		}
	}
	return nil
}

// runDay is the UTC day a run id was minted. The rule the id is held to is
// internal/task's (ValidRunID, the shape the launcher's NewRunID mints and the
// shape internal/runstore reads), so a string that is not a run id is refused
// whole rather than half-read: fifteen bytes that happen to parse as a
// timestamp are not a run id. The day is then parsed from the id's head here
// rather than through internal/runstore's RunTime, which would pull a blob
// store into the service's binary for those fifteen bytes.
func runDay(run string) (int64, bool) {
	if !task.ValidRunID(run) {
		return 0, false
	}
	t, err := time.Parse("20060102-150405", run[:15])
	if err != nil {
		return 0, false
	}
	return budget.Day(t), true
}

// splitRunUID splits r~<slug>~<run>. Both parts must be the segments the
// launcher's own minter accepts (token.ValidSegment: no '~', no '/', no
// control, no space), because they become a database path
// (budget.PathOutcome) and an audit line, and the rule for what may be in
// them is one rule, held in one place.
func splitRunUID(uid string) (slug, run string, ok bool) {
	rest, found := strings.CutPrefix(uid, "r~")
	if !found {
		return "", "", false
	}
	slug, run, found = strings.Cut(rest, "~")
	if !found || !token.ValidSegment(slug) || !token.ValidSegment(run) {
		return "", "", false
	}
	return slug, run, true
}

// decodeJWT decodes a compact JWT's header and payload WITHOUT verifying it.
// It is a decoder and nothing else: the proof a token needs is the caller's to
// demand, and both callers demand it. verifyRun holds the run identity's RS256
// signature against the keys Google publishes; verifyJob holds the caller's ID
// token to the same RS256 check against JobKeys, on top of the Cloud Run IAM
// admission that got the call here at all. Nothing this returns is trusted on
// its own.
func decodeJWT(tok string) (head, claims map[string]any, err error) {
	if tok == "" || len(tok) > maxTokenBytes {
		return nil, nil, errors.New("credsvc: not a JWT of a usable size")
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, nil, errors.New("credsvc: not a compact JWT")
	}
	if head, err = decodeSegment(parts[0]); err != nil {
		return nil, nil, err
	}
	if claims, err = decodeSegment(parts[1]); err != nil {
		return nil, nil, err
	}
	return head, claims, nil
}

// decodeSegment decodes one JWT segment: base64url, then exactly one JSON
// object. A segment that carries anything after the object is refused rather
// than half-read (review nit): a token whose payload is one claim set and then
// another is not a token whose claims are the ones that were signed, and the
// decoder would otherwise hand back the first and drop the rest without a word.
//
// "Anything after the object" is asked with Token, not with More: More reports
// whether the next non-space byte is not ']' or '}', so a segment ending in a
// closing brace or bracket — the first claim set followed by `}` — reads as
// nothing left. Token returns io.EOF exactly when only whitespace remains.
func decodeSegment(s string) (map[string]any, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
	if err != nil {
		return nil, errors.New("credsvc: a JWT segment is not base64url")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, errors.New("credsvc: a JWT segment is not a JSON object")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("credsvc: a JWT segment carries more than one JSON value")
	}
	return out, nil
}

// verifySignature checks a compact JWT's RS256 signature against key.
func verifySignature(tok string, key *rsa.PublicKey) error {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return errors.New("credsvc: not a compact JWT")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return errors.New("credsvc: the signature is not base64url")
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	return rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig)
}

func claimString(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func claimInt(m map[string]any, k string) (int64, bool) {
	switch v := m[k].(type) {
	case json.Number:
		n, err := v.Int64()
		return n, err == nil
	case float64:
		return int64(v), true
	}
	return 0, false
}

// GoogleKeysURL is where Google publishes the certificates that sign Firebase
// ID tokens (a run's identity).
const GoogleKeysURL = "https://www.googleapis.com/robot/v1/metadata/x509/securetoken@system.gserviceaccount.com"

// GoogleOAuthCertsURL is where Google publishes the certificates that sign its
// own ID tokens (a caller's identity). It is the same document shape as
// GoogleKeysURL, so AuthConfig.JobKeys is a GoogleKeys pointed here.
const GoogleOAuthCertsURL = "https://www.googleapis.com/oauth2/v1/certs"

// GoogleKeys is the KeySource over Google's published certificates, cached
// for as long as Google's own Cache-Control says (clamped to a minute and a
// day). The set is one document, so it is fetched whole and the lock is held
// across the fetch: two calls arriving on a cold instance wait for one fetch
// rather than racing two.
type GoogleKeys struct {
	url     string
	hc      *http.Client
	now     func() time.Time
	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey
	expires time.Time
	fetched bool
	// forced is when this source last read the set outside the cache's life,
	// because a token named a kid the cached set did not hold (Key). It is
	// rate-limited by keyCacheMin.
	forced time.Time
}

// GoogleKeysOption configures GoogleKeys.
type GoogleKeysOption func(*GoogleKeys)

// WithKeysEndpoint points the key source at another URL (tests).
func WithKeysEndpoint(u string) GoogleKeysOption { return func(g *GoogleKeys) { g.url = u } }

// WithKeysHTTPClient sets the HTTP client (tests).
func WithKeysHTTPClient(c *http.Client) GoogleKeysOption { return func(g *GoogleKeys) { g.hc = c } }

// WithKeysClock sets the clock the cache's life is measured with (tests).
func WithKeysClock(now func() time.Time) GoogleKeysOption { return func(g *GoogleKeys) { g.now = now } }

// NewGoogleKeys returns the key source over Google's published set.
func NewGoogleKeys(opts ...GoogleKeysOption) *GoogleKeys {
	g := &GoogleKeys{url: GoogleKeysURL, hc: &http.Client{Timeout: 10 * time.Second}, now: time.Now}
	for _, o := range opts {
		o(g)
	}
	return g
}

// Key returns the public key for kid, reading Google's set when it is not
// cached. A kid the published set does not hold is ErrUnknownKeyID; a set
// that could not be read is ErrUnavailable.
//
// The kid is the caller's own text — it comes out of a token this service was
// handed, and may be any length and any bytes — so no error here names it.
// The refusal says what is wrong with the token, never what the token said:
// an error from this function reaches the refusal body, a halt message and an
// audit line, and none of those is a place for a value a caller chose. An
// operator diagnosing a rotation reads the refusal type, and a kid worth
// keeping belongs in C1.13's audit line, through internal/safetext.
//
// A kid that is not in the cached set is also the one signal that Google has
// rotated its keys, so the set is read once more before the token is refused:
// without that, a rotation would refuse every run identity and every caller
// until the cache's life ran out, which is up to a day. The extra read is
// rate-limited to one per keyCacheMin, so a caller naming random kids cannot
// make this service read Google's endpoint in a loop.
func (g *GoogleKeys) Key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	if kid == "" {
		return nil, fmt.Errorf("%w: the token names no key id", ErrUnknownKeyID)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.fetched || !g.now().Before(g.expires) {
		if err := g.fetch(ctx); err != nil {
			return nil, err
		}
	}
	if key, ok := g.keys[kid]; ok {
		return key, nil
	}
	if g.now().Sub(g.forced) >= keyCacheMin {
		g.forced = g.now()
		if err := g.fetch(ctx); err != nil {
			return nil, err
		}
		if key, ok := g.keys[kid]; ok {
			return key, nil
		}
	}
	return nil, fmt.Errorf("%w: the token names a key id Google does not publish", ErrUnknownKeyID)
}

// fetch reads and parses the published set, and installs it. Nothing is
// installed on error: a failed fetch leaves the previous set (and its expiry)
// alone.
func (g *GoogleKeys) fetch(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.url, nil)
	if err != nil {
		// A URL this code cannot build a request for is the key set being
		// unreadable, which is ErrUnavailable and not an untyped error: every
		// caller of Key switches on that sentinel to tell a service failure
		// from a refusal of the token (review nit).
		return fmt.Errorf("%w: Google's key endpoint is not a usable URL", ErrUnavailable)
	}
	resp, err := g.hc.Do(req)
	if err != nil {
		return fmt.Errorf("%w: reading Google's public keys failed", ErrUnavailable)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxKeysBytes))
	if err != nil {
		return fmt.Errorf("%w: reading Google's public keys failed", ErrUnavailable)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: Google's key endpoint answered %d", ErrUnavailable, resp.StatusCode)
	}
	var published map[string]string
	if err := json.Unmarshal(body, &published); err != nil {
		return fmt.Errorf("%w: Google's key set is not JSON", ErrUnavailable)
	}
	keys := make(map[string]*rsa.PublicKey, len(published))
	for kid, cert := range published {
		key, err := rsaKeyFromCertificate([]byte(cert))
		if err != nil {
			return fmt.Errorf("%w: a published certificate could not be read", ErrUnavailable)
		}
		keys[kid] = key
	}
	if len(keys) == 0 {
		return fmt.Errorf("%w: Google published no keys", ErrUnavailable)
	}
	g.keys, g.fetched = keys, true
	g.expires = g.now().Add(cacheLife(resp.Header.Get("Cache-Control")))
	return nil
}

// cacheLife is how long Google's set may be cached: its own max-age, clamped
// to a minute and a day, an hour when it says nothing.
//
// A directive that says not to store the set at all — no-store, no-cache, or
// a max-age of zero — is not a licence to fall back to the hour: it means the
// shortest life this code allows, which is the floor. So every directive is
// taken at its word, and the clamp decides. A max-age this code cannot read
// is the one thing ignored, because there is nothing to take at its word.
//
// The directives are read in the order the header spells them, so a max-age
// later in the same header must not undo one that says the set may not be
// kept: `no-store, max-age=3600` is still `no-store`, and the decision is
// made once, after the whole header has been read.
func cacheLife(cacheControl string) time.Duration {
	life := keyCacheDefault
	mayKeep := true
	for _, part := range strings.Split(cacheControl, ",") {
		part = strings.TrimSpace(part)
		if part == "no-store" || part == "no-cache" {
			mayKeep = false
			continue
		}
		value, ok := strings.CutPrefix(part, "max-age=")
		if !ok {
			continue
		}
		secs, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			continue
		}
		life = time.Duration(secs) * time.Second
	}
	if !mayKeep {
		life = 0
	}
	return min(max(life, keyCacheMin), keyCacheMax)
}

// rsaKeyFromCertificate reads one PEM certificate of the published set.
func rsaKeyFromCertificate(cert []byte) (*rsa.PublicKey, error) {
	block, _ := pem.Decode(cert)
	if block == nil {
		return nil, errors.New("credsvc: not PEM")
	}
	parsed, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.PublicKey.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("credsvc: the certificate holds no RSA key")
	}
	return key, nil
}
