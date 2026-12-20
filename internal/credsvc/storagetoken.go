package credsvc

// The storage token route (RS3, D3601, F18, F20): the token a RUN opens its own
// repository's slice of the runs bucket with.
//
// # Why the route exists
//
// A run's job holds the runs bucket through its own service account today
// (D3601 makes that go away): every process the job runs — the entry's own
// Dockerfile's, the agent's, a verify command's — opens the run's records, its
// locks, its tokens and the derived cache as the job's account, so a run's
// repository-controlled code holds a grant on every other repository's objects
// in the same bucket, and on the task briefs and run records of the whole
// installation. The fix is that the JOB holds no grant at all and the run asks
// for one, cut down to its own repository, over its verified identity — which
// only the runner holds (RS5), and only until the code it runs can reach it.
//
// # What is answered
//
// A Credential Access Boundary token (a "downscoped" token), minted through the
// security token service from the credentials account's OWN token: the account
// keeps the object access the installation's Terraform gives it on the bucket
// (credentials.tf, D3613), and what leaves this service is a token that reaches
// four prefixes of ONE repository — `runs/<slug>/`, `locks/<slug>/`,
// `tokens/<slug>/` and `cache2/<slug>/` — and nothing else in the bucket: not
// another repository's, not a sibling repository whose slug starts the same
// way, and not the bucket's root. Its one other reach is a read, by name, of
// the published skill store (storageSkillsRule, D4545).
//
// The mechanism and the exact boundary are RS0's spike, measured against live
// GCS (scripts/spike-run-scope.sh, docs/job-model/spike-rs0.md), and this file
// is that spike in Go: one rule for the one bucket, `inRole:` over
// `roles/storage.objectAdmin` as the upper bound, and a condition naming each of
// the four prefixes twice — once as an object name and once as a LIST prefix,
// because a list carries no object name and GCS matches
// `storage.googleapis.com/objectListPrefix` instead. A rule without the second
// clause mints a token that READS but cannot LIST, which is exactly what the
// runner's own reads need.
//
// The trailing slash after the repository is the whole of the sibling defence
// (`runs/acme/` does not match `runs/acme-extra/`), and it is pinned by the
// test rather than left to the reader.
//
// # What it reads, and what it does not
//
// The repository is the run identity's own, resolved by the pairing above this
// route and never named by the call: the request has no body at all, so a
// caller has no field in which to ask for another repository's objects. The
// route reads no policy, no bundle and no cascade — a storage token is not a
// model credential, and no tier, admission or budget has anything to say about
// it — and it consults no record: the prefixes are derived from the slug.
//
// # The one credential-shaped value on this path
//
// The account's own token is read here and never leaves: it is the subject of
// the exchange, and the answer carries only what the security token service
// issued. Nothing in this file logs it, no refusal repeats it, and the failure
// of the exchange is a refusal whose cause is the minter's error CLASS and
// never its text (refuseCallCause) — a minter's sentence can quote the STS
// response body, and one such body carries no secret of ours only by Google's
// own restraint. The answer itself is written no-store (writeReadAnswer).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"golang.org/x/oauth2/google/downscope"

	"github.com/dimipaun/fugaro/internal/identitywire"
)

// The four roots of the runs bucket a run reaches — OS3's records, IS's
// image-derived cache under its new name and the run-scope plan's locks and
// tokens — are NOT spelled here: identitywire.StoragePrefixes derives them from
// the run's repository (C-RS, F20), the boundary below is built from that
// derivation and the runner holds the answer it received to the same one (RS4).
// A second list here would be a boundary that reached one root while the answer
// named another, which is the drift `cache2` and `run-cache/` were.
//
// The fourth root is `cache2` and not `cache` on purpose (D3601, the plan's own
// spike): every job deployed before this release holds a bucket-wide grant on
// `cache/`, and a run's cache would be readable by any other run's job that way,
// so a new root old jobs hold no grant on is what makes the cache genuinely
// per-run from this release on.

// storageScope is the OAuth scope the account's own token is read with. Cloud
// Storage is the API the boundary names, and it is the only API reachable with
// it.
const storageScope = "https://www.googleapis.com/auth/devstorage.full_control"

// ErrStorageTokenUnavailable is the storage route's own failure: the service
// could not mint the token — no bucket is configured, the account's own token
// could not be read, or the security token service refused the exchange. It is
// never the caller's fault, so every one of them is StatusUnavailable with
// ErrorStateUnavailable and a run halts on it rather than carrying on with no
// way to read its own records (the front door's own rule for a service fault).
var ErrStorageTokenUnavailable = errors.New("credsvc: the storage token could not be minted")

// The sentences this file answers with. They name the act that failed and never
// a value: every one of them is a constant, so no error text, no bucket name
// and no token can reach them.
const (
	storageNoBucket     = "this installation names no runs bucket, so the service has no storage to downscope over"
	storageRootFailed   = "the credentials account's own token could not be read"
	storageMintFailed   = "the security token service refused the storage token exchange"
	storageAnswerFailed = "the storage token's answer could not be built"
	storageUnaudited    = "the storage token's audit line was not written"
	storageNoCallerSlug = "the run identity names no repository to cut the storage token down to"
)

// storageBoundaryRule is the ONE rule of the boundary this service asks the
// security token service for: the four prefixes of one repository, over the
// installation's runs bucket, with `roles/storage.objectAdmin` as the upper
// bound and the spike's condition as the narrowing.
//
// It is a function rather than a constant because it is built from two facts —
// the bucket the installation named and the repository the pairing resolved —
// and a test reads it to pin the boundary the service would really request.
// Every part of it is spelled exactly as scripts/spike-run-scope.sh spells it:
// a second spelling of this string is a boundary that has drifted from the one
// GCS was measured to enforce (Check 981).
//
// The condition is eight clauses joined by ` || `, two per prefix: the object
// name for a read or a write, and the list prefix for a LIST, which carries no
// object name. The bucket's name in the object clause is unescaped and the
// prefixes carry the repository's slug as the caller's own rows spell it, and
// the trailing slash is what refuses a sibling repository.
func storageBoundaryRule(bucket, slug string) downscopeRule {
	var cond string
	for _, prefix := range identitywire.StoragePrefixes(slug) {
		if cond != "" {
			cond += " || "
		}
		cond += fmt.Sprintf("resource.name.startsWith('projects/_/buckets/%s/objects/%s') || "+
			"api.getAttribute('storage.googleapis.com/objectListPrefix', '').startsWith('%s')",
			bucket, prefix, prefix)
	}
	return downscopeRule{
		AvailableResource:    "//storage.googleapis.com/projects/_/buckets/" + bucket,
		AvailablePermissions: []string{"inRole:roles/storage.objectAdmin"},
		Condition:            &downscopeCondition{Expression: cond},
	}
}

// storageSkillsRule is the boundary's second rule: objects under the published
// skill store, read by name (D4545). objectViewer is the upper bound, so no
// write; and it names no objectListPrefix clause, so no list, since the runner
// fetches each object by its pinned key.
func storageSkillsRule(bucket string) downscopeRule {
	return downscopeRule{
		AvailableResource:    "//storage.googleapis.com/projects/_/buckets/" + bucket,
		AvailablePermissions: []string{"inRole:roles/storage.objectViewer"},
		Condition: &downscopeCondition{Expression: fmt.Sprintf(
			"resource.name.startsWith('projects/_/buckets/%s/objects/%s')", bucket, identitywire.SkillsReadPrefix)},
	}
}

// downscopeRule and downscopeCondition are the boundary as THIS package builds
// it, and they are the oauth2 downscope package's own two types spelled again
// rather than imported: what they are named is what the security token service
// reads, and the JSON tags below are the wire's own member names.
//
// They are aliases and not conversions — the minter takes downscope's
// AccessBoundaryRule — so a change to the upstream shape fails to compile here
// rather than silently dropping a clause of the condition, which is the
// failure this route exists to not have.
type (
	downscopeRule      = downscope.AccessBoundaryRule
	downscopeCondition = downscope.AvailabilityCondition
)

// storageRoot answers the token source this service mints from: the credentials
// account's own token, from the metadata server of the deployment the service
// runs in.
//
// It is a function because a caller may wire its own (Config.StorageRoot, the
// seam a hermetic test needs), and it is asked on EVERY call rather than held:
// the metadata server rotates the token under a long-lived process, and a
// source captured once at startup would mint from an expired subject before the
// run's first refresh.
//
// The scope is the narrowest that reaches Cloud Storage at all: the exchange
// narrows the TOKEN, and a subject scope wider than the boundary names would be
// a capability the STS never looks at and an operator would have to reason
// about anyway.
func (s *Server) storageRoot(ctx context.Context) (oauth2.TokenSource, error) {
	if s.cfg.StorageRoot != nil {
		return s.cfg.StorageRoot(ctx)
	}
	return google.DefaultTokenSource(ctx, storageScope)
}

// storageToken is the route's handler: the run's identity has been verified and
// the pairing has fixed the repository, and everything this route does is mint
// the boundary token for it and answer it.
//
// It reads no body: the request carries none, and a call that sends one is
// simply ignored rather than decoded — the repository is never the call's, so
// there is no field to read and nothing a caller could say would change the
// answer. That is the property the route is built on, and it is a property of
// the endpoint rather than a check on a field.
//
// The repository the boundary is built for is the identity's own SLUG and not
// the canonical name the pairing answered: the bucket's keys are the slug's
// (`runs/<slug>/`, runstore's and lock's own layout), and the canonical name is
// the published policy's spelling of the same repository. The pairing holds the
// two to each other — the table it resolved through is keyed by the slug — so
// this route reads one of them and never derives either.
func (s *Server) storageToken(ctx context.Context, w http.ResponseWriter, id Identity) {
	bucket := s.cfg.RunsBucket
	if bucket == "" {
		// An installation whose container carries no bucket name: the module
		// always renders it, so this is a deployment that is wrong — and it is
		// answered as a service fault, never as an empty reach, because a token
		// minted over "" would be a boundary naming no resource at all.
		s.refuseCall(ctx, w, id, PurposeStorageToken, "", "", StatusUnavailable, ErrorStateUnavailable, storageNoBucket)
		return
	}
	// The run's claim set, read first, because the repository the boundary is
	// cut down to is the CLAIM SET's and not the calling job's (C-RS, F18): on a
	// profile job there is no job row to read one from at all, and on a job of
	// the release behind the claim set read off the identity is the same slug
	// the identity carries — so the answer is one derivation on both sides.
	//
	// A call whose claim set is absent, or names no repository, is refused here
	// and reaches no mint: a boundary over "" would be one over every
	// repository's prefixes at once, which is the widening this whole contract
	// exists to remove.
	scope, ok := s.callScope(ctx, w, id, StorageTokenPath)
	if !ok {
		return
	}
	if scope.Repo == "" {
		s.refuseCall(ctx, w, id, PurposeStorageToken, bucket, "", StatusUnavailable, ErrorStateUnavailable, storageNoCallerSlug)
		return
	}
	// The answer is the run-scope source's, and it is the source's for one
	// reason: the boundary is drawn from the same claim set the git token, the
	// workflow secrets and the model access are answered for (I-RS). A route
	// that minted its own token from the identity's slug would be a second
	// answer to one question, and the two would drift the day the claim set
	// carries something the slug does not.
	ans, err := runScopeSource.StorageToken(ctx, scope)
	if err != nil {
		// One refusal for the three ways the mint fails, and the cause
		// classifies which: no bucket, the account's token could not be read, or
		// the security token service refused. The caller's sentence is this
		// file's own and the minter's text reaches no caller and no audit line
		// (refuseCallCause keeps it as an error CLASS on the operator's line).
		s.refuseCallCause(ctx, w, id, PurposeStorageToken, bucket, "", StatusUnavailable, ErrorStateUnavailable, storageMintFailed, err)
		return
	}
	if ans.Token == "" {
		// The source answered no token, or a token of no value: that is this
		// service's own fault and not a caller's, and it is a refusal rather
		// than an answer whose token is the empty string, which a client would
		// present as a bearer credential of no value.
		s.refuseCallCause(ctx, w, id, PurposeStorageToken, bucket, "", StatusUnavailable, ErrorStateUnavailable, storageMintFailed, ErrStorageTokenUnavailable)
		return
	}
	body, err := json.Marshal(ans)
	if err != nil {
		s.log.Error("credsvc: the storage token's answer could not be built", "error", err)
		s.refuseCall(ctx, w, id, PurposeStorageToken, bucket, "", StatusUnavailable, ErrorStateUnavailable, storageAnswerFailed)
		return
	}
	// The audit line BEFORE the token leaves, for answerWorkflowSecret's
	// reason: an act this service cannot record is not made.
	//
	// The credential the line names is the BUCKET — the one name this service
	// has for what it cut the account's token down to, and the name an operator
	// greps to see a run that opened the bucket at an instant. It carries no
	// tier: a storage token is spent on no model call (credentialWithoutTier).
	if err := s.auditCall(ctx, id, PurposeStorageToken, bucket, "", StatusOK); err != nil {
		s.log.Error("credsvc: the storage token's audit line was not written", "error", err)
		s.refuseCall(ctx, w, id, PurposeStorageToken, bucket, "", StatusUnavailable, ErrorStateUnavailable, storageUnaudited)
		return
	}
	writeReadAnswer(w, body)
}

// mintStorageToken mints the boundary token: the account's own token as the
// subject of a token exchange whose rules are storageBoundaryRule and
// storageSkillsRule.
//
// The lifetime is the security token service's own answer and nothing this
// service chose: what the answer carries back is the boundary token's expiry,
// and a run refreshes before it (RS4). This service sets no lifetime of its own
// — a shorter one would be a policy of this file's that the installation never
// published, and a longer one could not outlive the subject anyway.
func (s *Server) mintStorageToken(ctx context.Context, bucket, slug string) (*oauth2.Token, error) {
	root, err := s.storageRoot(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrStorageTokenUnavailable, storageRootFailed, err)
	}
	if root == nil {
		return nil, fmt.Errorf("%w: %s", ErrStorageTokenUnavailable, storageRootFailed)
	}
	ts, err := downscope.NewTokenSource(ctx, downscope.DownscopingConfig{
		RootSource: root,
		Rules:      []downscope.AccessBoundaryRule{storageBoundaryRule(bucket, slug), storageSkillsRule(bucket)},
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStorageTokenUnavailable, err)
	}
	tok, err := ts.Token()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStorageTokenUnavailable, err)
	}
	return tok, nil
}
