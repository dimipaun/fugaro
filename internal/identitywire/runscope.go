package identitywire

// The run-scope contract (C-RS): what a run's identity says the run is, the one
// service account a profile job's runs claim from, and the shape of the storage
// answer those runs open their bucket with. docs/job-model/contract-run-scope.md
// is the prose half, and it is what a side building against this file reads.
//
// # Why it exists
//
// A job stops holding what a run may reach. A job becomes (profile, catalog
// entry) and carries no forge, no Claude account and no repository (spec item 2),
// so every access a run has is decided by the identity it claims and by nothing
// the job mounts (spec item 4, D3601). Four things then have to be spelled the
// same way on both sides of that decision, and each of them used to be a
// property of the job:
//
//   - the CLAIM SET the launcher names and the service reads (F4, F16, F26): the
//     repository, the forge, the workflow, the context the run may read, the
//     Claude account, whether the run codes or reviews, and the profile job the
//     launcher landed it on — which is the launcher's word and not the service's
//     (D3612, RS1);
//   - the ADDRESS of the one service account every profile job's runs claim
//     from (spec item 5, J2a). One account for every job, so the account proves
//     "a Fugaro job called" and never which one (F25): what it is admitted FOR
//     comes wholly from the claim set;
//   - the STORAGE ANSWER (F18, F20, D3601, RS3): the token a run's own bucket
//     access is cut down to, and the prefixes it reaches;
//   - the GIT rule the claim set decides: a git token is minted for the claim
//     set's repository on the claim set's forge, with the write set for a coding
//     run and the read-only set for a review (F5, F6, RS2a).
//
// # What this file is not
//
// It is not the identity routes' wire. A run's claims travel in the token C1
// signs (internal/budget/token's own claims, the Record's own type) and in the
// ticket identitywire already declares — the run-scope claim set below is the
// SERVICE's reading of that identity, so it carries no JSON tags of its own and
// the names it travels under stay those two bodies': the ticket's fields and the
// identity's claims. The one body this contract declares is the storage answer,
// which no other file spells.
//
// It is also not the git route's bodies. Those exist (internal/credsvc's
// MintRequest and MintResponse) and they do not change: what changes under this
// contract is only where their inputs come from — the repository and the forge
// from the claim set rather than from the calling job account, and the
// permission set from Purpose rather than from the class of that account. A body
// that named a repository would still be refused by the strict decoder, which is
// what makes "a run identity for one repository cannot mint for another" a
// property of the route.

import (
	"errors"
	"fmt"
	"time"

	"github.com/dimipaun/fugaro/internal/budget/token"
)

// Purpose is what a run is for (spec item 7): it codes, or it reviews. It is a
// claim of the run's own and not a property of the job it runs on — a review is
// a run, launched on an ordinary profile job, whose identity says `review` and
// which the service answers read-only where a coding run is answered with the
// write set (F6).
type Purpose string

const (
	// PurposeCode is a coding run: it clones its repository, works on its
	// branch and opens a pull request, so its git token is the write set
	// (github.RunTokenPermissions) and it is served the workflow secrets its
	// workflow declares.
	PurposeCode Purpose = token.PurposeCode
	// PurposeReview is a review run: it reads the pull requests it was asked
	// about and writes nothing, so its git token is the read-only set
	// (github.ReviewTokenPermissions) and it is refused the write set the very
	// repository it reviews would need.
	PurposeReview Purpose = token.PurposeReview
)

// Valid reports whether this is a purpose of the contract. A run codes or
// reviews; there is no third purpose, and a claim set naming one is served
// nothing rather than served by a reader's guess at which set it meant.
func (p Purpose) Valid() bool { return p == PurposeCode || p == PurposeReview }

// ReadOnly reports whether a run of this purpose may write nothing: the rule
// the git token's permission set is chosen by (RS2a's mintPermissions, which
// chooses between the two sets and no others).
func (p Purpose) ReadOnly() bool { return p == PurposeReview }

// Forge is the git provider a run's repository lives on, as its own repository's
// configuration names it: the same two spellings config.Providers admits
// ("github" and "bitbucket"). It is a claim of the run's because the credential
// that serves the run is chosen by the forge the repository is on (F5), and a
// job carries none.
type Forge string

const (
	// ForgeGitHub is a repository on GitHub, served by the installation's App
	// key through the mint (internal/credsvc/github.go).
	ForgeGitHub Forge = "github"
	// ForgeBitbucket is a repository on Bitbucket, served by the installation's
	// Bitbucket credential and, where the repository proxies, by the proxy
	// route (RS2b).
	ForgeBitbucket Forge = "bitbucket"
)

// Valid reports whether this is a forge a repository's own configuration may
// name. It is a spelling check and not a proof: whether the installation holds a
// credential that reaches this forge, and whether the repository is one it
// serves, are read from the service's own tables and never from the claim.
func (f Forge) Valid() bool { return f == ForgeGitHub || f == ForgeBitbucket }

// RunScope is the claim set of one run, as the credentials service reads it off
// the run's verified identity. It is the whole boundary: everything a run may
// reach — its git token, its model access, its workflow secrets, its repository
// prefix in the runs bucket — is answered against this and against nothing the
// job it runs on holds.
//
// # Every reader refuses the zero scope
//
// The zero RunScope is the claim set no run has, and Validate refuses it. That
// is the fail-closed direction every reader of this contract leans on: a scope
// the service could not read (an identity whose claims are absent because the
// launcher predates them, a ticket that named none) is served NOTHING — no git
// token, no storage token, no workflow secret — rather than served the run's own
// repository by default. "No identity, no token" is RS2a's acceptance and it is
// this type's zero value.
type RunScope struct {
	// Repo is the run's repository: its slug, the key its own run record is
	// written under (task.Slug's form — the ticket's `slug`, the identity's `fs`
	// claim). It is the slug and not the canonical "<forge>/<owner>/<name>" the
	// policy is keyed by: the canonical name is the service's to resolve through
	// its own table (Scope.Repos) and never a caller's to name (D1066).
	Repo string
	// Forge is the provider that repository lives on.
	Forge Forge
	// Workflow is the workflow the run implements (the ticket's new `workflow`
	// field, RS7): it decides which of the repository's declared workflow
	// secrets the run may fetch (F16, RS6), which the job account used to carry
	// and a profile job cannot.
	Workflow string
	// ContextRepos are the repositories whose context the run may READ and never
	// write, in the canonical "owner/name" the task and the identity's `fcr`
	// claim hold them in (F17). Each is served a read-only git token at its own
	// route, read against this list — the list is the reach and a request can
	// only narrow it.
	ContextRepos []string
	// ClaudeAccount is the Claude OAuth account this run's model access goes out
	// on (the claim model-credentials-routing routes by), or empty on a run that
	// goes out on none — an api-key or Vertex repository names no account, and
	// the claim is then absent rather than wrong.
	ClaudeAccount string
	// Purpose is whether the run codes or reviews.
	Purpose Purpose
	// Job is the name of the profile job the launcher ran this run on:
	// `fugaro-p-<profile>-<entry>`, as C-JOBNAME derives it, and empty on a run
	// whose launcher named none (a per-repository or per-account job of the
	// release behind, whose placement is that job's own).
	//
	// It is the LAUNCHER's word and not the service's observation (D3612): one
	// service account serves every profile job, so the service cannot see which
	// job a call came from. What the name is for is RS1's check — the job an ask
	// names must be the (profile, entry) the published policy maps this
	// repository and workflow to — which stops an honest launcher's mistake and
	// is stated in SECURITY.md rather than dressed up as a fence.
	//
	// On the wire it travels as `profile_job`: the ticket's `job` is already the
	// full resource name of a Cloud Batch job (JobName, C1 of
	// docs/batch-run-identity), and a field never changes meaning.
	Job string
}

// Validate holds a scope to the claims a run must have to be served anything:
// a repository, a forge, a workflow and a purpose. Each refusal names the field
// and never the value it read — the scope is read off a caller's identity, and
// an error that repeated a value is one that could reach a log line (the rule
// audit.go exists for).
//
// What it deliberately does NOT check is anything only the service's own tables
// can answer: whether this installation serves that repository, whether the
// repository is on that forge, whether that profile job is the mapping's, and
// whether the workflow exists. Those are RS1's and the repository table's, read
// where the tables are; this is the shape check that stands in front of them, so
// that a caller with no identity reaches no table at all.
func (s RunScope) Validate() error {
	switch {
	case s.Repo == "":
		return errors.New("the run scope names no repository, and a run is served nothing without one")
	case !s.Forge.Valid():
		return errors.New("the run scope names no forge this contract has (github or bitbucket), and a git credential is chosen by the forge the repository is on")
	case s.Workflow == "":
		return errors.New("the run scope names no workflow, and the workflow decides which declared secrets the run may fetch")
	case !s.Purpose.Valid():
		return errors.New("the run scope names no purpose this contract has (code or review), and the purpose decides the git token's permission set")
	case s.Job == "":
		return errors.New("the run scope names no job-shape job, which is the job the launcher landed the run on")
	}
	for i, repo := range s.ContextRepos {
		if repo == "" {
			return fmt.Errorf("the context repository in position %d is empty, and a context repository is a repository the run may read", i+1)
		}
	}
	return nil
}

// ProfileJobAccountID is the ID of the one service account every profile job's
// runs claim from (spec item 5, J2a). One account for every job and not one per
// job: it holds no secret grant and no bucket grant, so a run reaching it learns
// nothing about its installation (F2), and removing it or adding one costs no
// Terraform change when a profile or a catalog entry is added.
//
// It is spelled here rather than in internal/infra because both sides need it
// and neither may hold the other: the installation's root CREATES the account at
// this address (J2a) and the credentials service ADMITS a claim from it by
// comparing the caller's verified address with ProfileJobAccount (RS1). Two
// spellings would be a service that admits an account nobody deployed, or
// refuses the one that exists.
const ProfileJobAccountID = "fugaro-profile-job"

// ProfileJobAccount is that account's address in one installation:
// <id>@<project>.iam.gserviceaccount.com, the project being the installation's
// own (the identity's GCP project, which is not the Fugaro project name).
//
// An empty project is a panic and not an address, as an empty segment is at
// PathRecord: "@.iam.gserviceaccount.com" names no account, and the address is
// what a claim is admitted by — so an installation that could answer none is a
// wiring fault and not a value to compare against.
func ProfileJobAccount(project string) string {
	if project == "" {
		panic("identitywire: empty project in the job-shape job account's address")
	}
	return ProfileJobAccountID + "@" + project + ".iam.gserviceaccount.com"
}

// BatchJobAccountID is the ID of the one service account a Cloud Batch run's VM
// runs as (docs/design/cloud-batch-launch.md). It is not ProfileJobAccountID, so
// that account needs none of the project roles a Batch VM does, and nobody who
// reaches a Batch VM can claim a Cloud Run run's ticket.
const BatchJobAccountID = "fugaro-batch-job"

// BatchJobAccount is that account's address in one installation, by
// ProfileJobAccount's rule.
func BatchJobAccount(project string) string {
	if project == "" {
		panic("identitywire: empty project in the Batch job account's address")
	}
	return BatchJobAccountID + "@" + project + ".iam.gserviceaccount.com"
}

// StorageCacheRoot is the root of the runtime cache a profile job's runs read
// and write (F20). It is a root of its own and not `cache/` for one release's
// reason: release N's job accounts keep their grant on `cache/`, so a cache an
// old job can write is a cache a new run would trust — and the two are one
// bucket, so the separation is the prefix and nothing else.
//
// Its name is `cache2/` and not the `run-cache/` this file first spelled,
// because the root is not this contract's to choose: RS3's spike measured the
// boundary against live GCS with `cache2/` (D3601, scripts/spike-run-scope.sh),
// the installation's grant on the runs bucket is conditioned to it
// (credentials.tf, internal/infra/tf.CredentialsRunsCondition) and the storage
// route builds its boundary from this derivation. One spelling or a service
// whose boundary reaches one root while the runner holds its answer to another.
const StorageCacheRoot = "cache2/"

// SkillsReadPrefix is the project's published skill store (fugaro/skills/,
// docs/cloud-skills-plugins R1). A run's storage token READS objects under it
// by name and never writes or lists it: a run that could write the store could
// change every repository's skills. It is not one of StoragePrefixes, which are
// the run's own read-write roots.
const SkillsReadPrefix = "fugaro/skills/"

// StoragePrefixes answers the object prefixes one repository's run is cut down
// to: its own `runs/`, `locks/` and `tokens/`, and its own path under the
// runtime cache root. It is the derivation both sides use — the service builds
// the downscoped boundary from it (RS3) and the runner can hold the answer it
// received to it (RS4) — so a boundary that reached a sibling repository is a
// difference in one list and not a difference between two spellings.
//
// An empty repository is a panic, for ProfileJobAccount's reason: "runs//" is
// every repository's prefix and not one repository's — the widening this whole
// contract exists to remove — and a repository is never empty on a scope
// Validate has passed.
func StoragePrefixes(repo string) []string {
	if repo == "" {
		panic("identitywire: empty repository in the storage prefixes")
	}
	return []string{
		"runs/" + repo + "/",
		"locks/" + repo + "/",
		"tokens/" + repo + "/",
		StorageCacheRoot + repo + "/",
	}
}

// StorageTokenRequest is the body of a run's ask for its storage token, and it
// has no field: the repository, the boundary and the lifetime are the run's
// IDENTITY's, read from the verified token the ask carries (D3601, F18), so
// there is nothing for a caller to name. It is sent as `{}`, and a body naming
// anything — a repository, a prefix, a token — is refused by the strict decoder
// (DecodeStrict) rather than served under a value the caller chose.
//
// It is this contract's one body because the answer below is the one thing the
// contract declares that no other file spells: the git route's bodies exist
// (internal/credsvc's MintRequest and MintResponse) and the run-scope claim set
// travels in the ticket and in the identity.
type StorageTokenRequest struct{}

// StorageTokenAnswer is a run's storage token and the boundary it is cut down to
// (F18, D3601): a Google OAuth token whose Credential Access Boundary names
// exactly the prefixes below, so that GCS — and not this service — is what keeps
// a run to its own repository. The run reads `task.json`, its records and its
// cache with it, and the job's own credentials open none of them.
//
// The prefixes are answered rather than left to the caller to derive, because
// the boundary is the service's decision: a runner that built its own list would
// be a second spelling of the boundary, and the one that matters is the one the
// token was actually cut down to. Its expiration is the provider's — a
// downscoped token's life is short — so the runner refreshes this answer rather
// than treating it as its run's own expiry (RS4).
type StorageTokenAnswer struct {
	// Token is the downscoped access token. It is a credential's value and the
	// reason the route exists: no log line, no error and no audit line carries
	// it, and the answer that does is no-store.
	Token string `json:"token"`
	// ExpiresAt is when the token stops working.
	ExpiresAt time.Time `json:"expires_at"`
	// Prefixes are the object prefixes the token reaches: one repository's own,
	// as StoragePrefixes derives them. Nothing outside them is readable or
	// writable with this token, and no token of this contract reaches two
	// repositories.
	Prefixes []string `json:"prefixes"`
}

// The path is not declared here. It is the service's own route and not a route
// of the identity half (internal/credsvc declares where it is served, as it does
// for every route it mounts), and the runner reaches it through that constant
// (credsvc.StorageTokenPath, RS3) rather than through a second spelling in this
// package.
