package credsvc

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/api/googleapi"
	secretmanager "google.golang.org/api/secretmanager/v1"
	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// This file is the bundle loader: the ONE place the service reads a
// credential (Q6, ruled 2026-10-19; docs/credentials-service's
// implementation plan, Task C1.11).
//
// Every model credential the service can issue lives in one Secret Manager
// secret, as one YAML document whose top-level keys are credential names and
// whose values are the credentials. The service reads it as its own service
// account, at `latest`, with a short cache, so a rotation (C1.25) is picked
// up quickly and a call pays one read for the whole credential set rather
// than one per credential. The installation's whole reach in Secret Manager
// is the one secretAccessor grant on this container (Global Constraint 12),
// which is why there is exactly one reader and exactly one document.
//
// The loader is strict and it fails closed, and the two are the same
// property:
//
//   - The shape is closed. The keys are exactly the credentials the platform
//     defines — the model credentials (config.AnthropicSecret and the
//     claude-oauth-token family), the GitHub App's private key
//     (config.GitHubAppKeySecret, C2.1), the upstream Bitbucket credential
//     (config.BitbucketSecret, D506) and the family of NAMED ones beside it
//     (config.BitbucketTokenKey, D2350), the Bitbucket read consumer
//     (BitbucketReadConsumerSecret, F21), the project's provider key
//     (config.ProviderKeySecret, AK6b) and the review-signing family
//     (config.ReviewSigningKeySecret, D1069) — and a key outside that set is
//     refused rather than ignored: a typo'd key that parsed would be a
//     credential nobody meant to store, read as nothing and never noticed.
//     The published shape is schemas/creds-bundle.schema.json, and
//     TestBundleSchemaMatchesTheLoader holds the two together.
//   - A document over MaxBundleBytes is refused before it is parsed. The
//     bound is a constant and not a policy field: an oversize document is a
//     mistake or an attack, and neither is something an operator should be
//     able to configure the service into accepting.
//   - A missing secret, an empty document and an unparseable body are
//     failures, never an empty set. An empty set would be a service that
//     issues nothing while looking healthy, and the one answer that must
//     never happen is a silent fallback to a credential the job already
//     holds (D143).
//   - No value ever leaves this file. Every refusal names what is wrong — the
//     problem and, for a bad key or value, the key — and never a value; the
//     Bundle itself renders as its names (String, GoString and LogValue), so
//     a log line or a debug print cannot carry a token. That is F32's rule
//     (scrubToken/redactWriter) extended to the loader's own errors.
//
// The cache holds the last document that PARSED. A failed read or a refused
// document is never cached and never serves the previous one: a bundle that
// was replaced by one this loader refuses must stop issuance, not keep
// issuing from the copy it read a minute ago.
//
// The model credentials are named as the cascade names them: tier A's name is
// the Claude ACCOUNT's (config.DefaultClaudeAccount for the bare token, the
// suffix for a named one), because that is the name the policy's `accounts`
// block, the admission lists, the marks under creds/marks and the audit line
// all speak; tier B's is config.AnthropicSecret. The document's keys are the
// Secret Manager-side spelling of the same credentials
// (config.ClaudeAccountSecret), which is what a workflow's `secrets:` would
// have named and what `fugaro creds set` writes.
//
// Five kinds of entry are not model credentials and no CODING caller's cascade
// ever sees any of them (C2.1, D145, D506, D1069, F21, AK6b): the App key,
// which the mint signs a JWT with; the upstream Bitbucket credential, which the
// git proxy forwards with; the Bitbucket read consumer, which the read mint
// exchanges for a short-lived token; the per-account review-signing keys, which
// the sign route computes a MAC with and the verify route recomputes it with;
// and the project's provider key, which a call to a third-party provider is
// forwarded with. Credentials — the whole of what a coding caller is offered —
// answers the model credentials alone, so a provider key never appears in a
// candidate list a selection could refuse over (a tier-C entry would refuse the
// whole call, checkCandidates). The provider key is the one of the five that is
// a credential a call is spent on, and the one the review half offers: a review
// run paired with the account axis's value for it is offered it at tier C, and
// the selection refuses that offer by name until Check 50 runs
// (docs/api-key-review, D150).

const (
	// MaxBundleBytes bounds the bundle document before it is parsed. 64 KiB
	// is some twenty times the largest document the credential set can be
	// (MaxBundleCredentials values of at most MaxBundleValueBytes, which is
	// already more than a GitHub App private key), so an operator's document
	// is never near it and anything that is is a mistake or an attack.
	MaxBundleBytes = 64 << 10

	// MaxBundleCredentials bounds how many credentials the document may
	// hold. It is the wire contract's own bound (maxTriedEntries, C1.10),
	// which the runner reads as the most credentials a refusal may name: a
	// service that could legitimately consider more credentials than the
	// contract can report would be a service whose honest answer that
	// contract refuses, so the bundle cannot hold more either.
	MaxBundleCredentials = maxTriedEntries

	// MaxBundleValueBytes bounds one credential's value. A GitHub App
	// private key is the largest credential the service holds at under
	// 2 KiB; 8 KiB leaves room for a PEM with a wide key and refuses a
	// document that pasted something else in.
	MaxBundleValueBytes = 8 << 10

	// ReviewSigningKeyBytes is the length of a review-signing key: the 32
	// bytes D1071 has the CLI generate at the owner's terminal, written into
	// the bundle as lower-case hex. The bound is checked where the key is read
	// (ReviewSigningKey), so a document holding a shorter or a longer value is
	// a service that refuses to sign rather than one that signs under what it
	// found.
	ReviewSigningKeyBytes = 32

	// BundleCacheTTL is how long a parsed document is served before the
	// container is read again. It is short and bounded on purpose: C1.25's
	// rotation must be picked up quickly (a revoked token keeps being
	// issued for at most this long), and a bound rather than a knob so no
	// configuration can hold a credential for longer.
	BundleCacheTTL = 30 * time.Second
)

// The bundle's refusals. Each is a sentinel so a caller can answer the wire
// contract without reading a message, and each message names the problem
// and never a value.
var (
	// ErrBundleAbsent is a bundle container or version that is not there.
	ErrBundleAbsent = errors.New("credsvc: the credentials bundle is absent")
	// ErrBundleUnreadable is a bundle the service could not read at all:
	// no permission, no network, or a payload that is not the bytes it
	// claims to be. It is not "absent": the container may be there and the
	// deployment wrong, and an operator reads the difference.
	ErrBundleUnreadable = errors.New("credsvc: the credentials bundle could not be read")
	// ErrBundleTooLarge is a document over MaxBundleBytes.
	ErrBundleTooLarge = errors.New("credsvc: the credentials bundle is larger than the service accepts")
	// ErrBundleEmpty is a document with no credential in it.
	ErrBundleEmpty = errors.New("credsvc: the credentials bundle holds no credential")
	// ErrBundleTooMany is a document over MaxBundleCredentials.
	ErrBundleTooMany = errors.New("credsvc: the credentials bundle holds more credentials than the wire contract can report")
	// ErrBundleUnparseable is a body that is not a YAML map of names to
	// string values.
	ErrBundleUnparseable = errors.New("credsvc: the credentials bundle is not a YAML map of credential names to values")
	// ErrReviewSigningKeyAbsent is a document that holds no review-signing key
	// for the account asked for — the current entry or, for a rotation that has
	// not run yet, the previous one. The read that answers it fails closed: a
	// missing key is a refusal, never a signature under anything else (D143,
	// docs/c39-review-identity/spec.md §6.4).
	ErrReviewSigningKeyAbsent = errors.New("credsvc: the credentials bundle holds no review-signing key for that account")
	// ErrReviewSigningKeyUnusable is a review-signing entry whose value is not
	// the key it claims to be: not hex, or not ReviewSigningKeyBytes long. It
	// is its own refusal rather than a signature computed from whatever the
	// document held, for the absent entry's reason.
	ErrReviewSigningKeyUnusable = errors.New("credsvc: the credentials bundle holds a review-signing key that is not a usable key")
	// ErrBundleUnknownKey is a key that is not a credential name.
	ErrBundleUnknownKey = errors.New("credsvc: the credentials bundle holds a key that is not a credential name")
	// ErrBundleUnknownField is a field inside a structured entry that the
	// entry's kind does not define — a misspelt "workspace" in the read
	// consumer's value, say. It is its own class rather than
	// ErrBundleUnknownKey, because the two are different things an operator
	// fixes: the document's KEY is a credential name the loader knows (and a
	// refusal that named it "not a credential name" would be false), while the
	// FIELD is not one, and neither names the other's problem.
	ErrBundleUnknownField = errors.New("credsvc: the credentials bundle holds a field that is not part of the credential")
	// ErrBundleBadValue is a value that is not a usable credential.
	ErrBundleBadValue = errors.New("credsvc: the credentials bundle holds a value that is not a credential")
)

// BundleError is a refusal that names the key it is about. The key is
// bounded and made printable (safetext) before it is carried: a hand-edited
// document's key is a person's text, and an error an operator reads must not
// be the place a control character or a bidi override reaches a terminal.
// It carries a key and never a value.
type BundleError struct {
	Kind error
	Key  string
}

func (e *BundleError) Error() string {
	if e.Key == "" {
		return e.Kind.Error()
	}
	return e.Kind.Error() + ": " + safetext.Clip(safetext.OneLine(e.Key), 80)
}

func (e *BundleError) Unwrap() error { return e.Kind }

func bundleErr(kind error, key string) error { return &BundleError{Kind: kind, Key: key} }

// bundleRefusals are this file's own refusals, the ones BundleRefusal maps a
// failure to: the loader's and, for the review-signing key, ReviewSigningKey's.
// Every one of them is written by this file.
var bundleRefusals = []error{
	ErrReviewSigningKeyAbsent,
	ErrReviewSigningKeyUnusable,
	ErrBundleAbsent,
	ErrBundleUnreadable,
	ErrBundleTooLarge,
	ErrBundleEmpty,
	ErrBundleTooMany,
	ErrBundleUnparseable,
	ErrBundleUnknownKey,
	ErrBundleUnknownField,
	ErrBundleBadValue,
}

// BundleRefusal is what a bundle failure may tell a caller that is not the
// operator: the CLASS of the problem and nothing else.
//
// The loader's own error carries the key it is about (BundleError), because the
// person who hand-edited the document is the person who fixes it. The service
// is not that person: it relays its refusal to a RUN, and the key is up to 80
// bytes of a document an operator edited, which can be a value pasted where a
// name belongs — so a run is told the class ("the bundle holds a key that is
// not a credential name") and never the text. C1.25's own commands, which are
// the operator's, read BundleError directly and do show the key.
//
// The source's failures are covered by the same rule: a Secret Manager error's
// text names the container and the request, which is not a run's business
// either, so anything that is not one of this file's refusals is answered as
// the class it is — unreadable. A refusal is a class and never another
// package's sentence.
func BundleRefusal(err error) string {
	for _, kind := range bundleRefusals {
		if errors.Is(err, kind) {
			return kind.Error()
		}
	}
	return ErrBundleUnreadable.Error()
}

// BitbucketReadConsumerSecret is the document key of the Bitbucket read
// consumer (F21, D361): the read-scoped OAuth consumer the service exchanges
// for a short-lived token, owned by the installing person and written by the
// owner alone (`fugaro creds set bitbucket-read-consumer`). It is the entry's
// key and its name at once — the name the read mint's audit line speaks and
// the name the release notes tell an operator to type. The run consumer's key
// and its allow-list are parked with S3, so this package has no second
// consumer's name to share.
const BitbucketReadConsumerSecret = "bitbucket-read-consumer"

// Kind is what a bundle entry is for. The bundle holds eight kinds of thing:
// the model credentials the cascade selects, each with a tier, the GitHub
// App's private key, which the mint signs with, the upstream Bitbucket
// credential the git proxy forwards with (D506), the per-account
// review-signing keys the verdict routes compute a MAC with (D1069), the
// Bitbucket read consumer the read mint exchanges for a token (F21), the
// project's provider key, which a call to a third-party provider is forwarded
// with (AK6b, F15), one repository's own named credentials (R2, D3008), and
// the project's own provider credential for one provider (D3670, D3671) — the
// first is what a coding caller's cascade is offered, and the last seven are
// candidates for nothing (C2.1, B1.2): each is reached by a path that names it
// — the mint, the git proxy, a verdict route, the read mint, the provider
// forward — and the last two are read by name, a repository's own through C1's
// accessor and the project's through the resolver (ResolveProviderKey).
type Kind string

const (
	// KindModel is a model credential: the cascade offers it, creds.Select
	// picks one, and the service attaches its value to an Anthropic call.
	KindModel Kind = "model"
	// KindGitHubApp is the GitHub App's private key: the document key
	// config.GitHubAppKeySecret. The mint parses it and signs the App's JWT
	// with it (github.go) and nothing else in this service reads it. It has no
	// tier, and it must never reach the cascade: a candidate the cascade could
	// select would be an App private key attached to an Anthropic call as the
	// caller's credential.
	KindGitHubApp Kind = "github-app"
	// KindGit is an upstream git credential: the document key
	// config.BitbucketSecret, the Bitbucket token the proxy forwards a
	// proxied repository's git and REST requests with (D506), or one key of
	// the family of named tokens beside it (config.BitbucketTokenKey, D2350)
	// — at most one of them per name, and the legacy key is the one
	// BitbucketToken answers. It has no tier
	// and it must never reach the cascade, for the App key's reason: the
	// cascade would offer the caller's own git token to a model call.
	KindGit Kind = "git"
	// KindBitbucketReadConsumer is the Bitbucket read consumer: the document
	// key BitbucketReadConsumerSecret, the read-scoped OAuth consumer the read
	// mint exchanges for a short-lived token (F21, D361). It has no tier and it
	// must never reach the cascade, for the App key's reason: a candidate the
	// cascade could select would be the consumer's own key and secret attached
	// to a model call as the caller's credential. It is the one kind whose
	// value is not a single string — it is a mapping of key, secret and
	// workspace (readConsumer) — and BitbucketReadConsumer is its only reader.
	KindBitbucketReadConsumer Kind = "bitbucket-read-consumer"
	// KindReviewSigning is an account's review-signing key: the document key
	// config.ReviewSigningKeySecret(account), and the rotation window's
	// config.ReviewSigningKeyPreviousSecret(account) beside it (D1069). The
	// service signs a review run's verdict with it and verifies against those
	// two entries and nothing older (docs/c39-review-identity/spec.md §6). It
	// has no tier and it must never reach the cascade, for the App key's
	// reason: a candidate the cascade could select would be a signing key
	// attached to a model call as the caller's credential. ReviewSigningKey is
	// the only reader, and it is not a value this kind hands out: it answers
	// the key's bytes or a refusal.
	KindReviewSigning Kind = "review-signing"
	// KindProvider is the project's provider key: the document key
	// config.ProviderKeySecret, the third-party provider's credential that a
	// call routed to that provider is forwarded with (AK6b, F15). It is the one
	// non-model kind that has a TIER — creds.TierC, the reserved third-party
	// route — because unlike the four above it is a credential a call is
	// actually spent on, and the tier is what the cascade's own vocabulary
	// spells it as: a name that reaches a selection as a tier is refused by
	// checkCandidates (which names Check 50) rather than read as one more
	// credential.
	//
	// Its value is the second kind that is a mapping rather than a string (the
	// read consumer's is the first): the key and the two routing facts a
	// provider call needs — where it goes and how the key is sent
	// (providerValue). Neither fact is a credential: the base URL is a URL and
	// the auth shape is one of two words (D1418). Because the facts live here
	// and not in a run's task or a policy, no run is ever told the endpoint its
	// call goes to.
	//
	// It is not in byName, for AppKey's reason: an account may legally be named
	// "provider-key" (claude-oauth-token-provider-key is a legal named account,
	// and no account name is reserved for this credential), so ProviderKey
	// selects it by KIND. It is in NEITHER Credentials (a coding caller's
	// candidate list: a tier-C entry in it would refuse the whole call) nor a
	// probe.
	KindProvider Kind = "provider"
	// KindRepoCredential is one repository's own named credentials (R2, D3008):
	// the family of document keys RepoCredentialKey builds out of the
	// repository's slug and the credential's name — a provider's key for that
	// repository, or the repository's own Anthropic key
	// (config.AnthropicKeyAccount). It exists BESIDE the project-wide entries
	// rather than in place of them: a key several repositories share is entered
	// once per repository (D3008), while the project's provider key
	// (KindProvider) and the project's paid key (KindModel) stay where they are
	// for the repositories that share them.
	//
	// Its value is the third kind that is a mapping rather than a string (the
	// read consumer's is the first and the provider key's is the second): the
	// entry's key and the two routing facts providerFacts names, plus the copy's
	// source marker (D3014) — the container and the version the copy read the
	// value out of, which is what tells a later copy whether the entry is one it
	// wrote (KS12).
	//
	// Its TIER is read off the credential half and never written beside it: a
	// provider's key is spent on a route this release does not serve, so its
	// tier is the reserved creds.TierC, and the repository's own Anthropic key
	// is that repository's paid key and carries the creds.TierB of one. That is
	// the one fact of this kind that is not the entry's own text, and it is the
	// one a caller sees: the two credentials are the same three routing facts.
	//
	// It is NOT in byName, for AppKey's reason read one step further: two
	// repositories' entries for one provider name resolve to the same
	// credential's name, so a map keyed by the name could hold one of them and
	// the two would be indistinguishable — the wrong repository's key served is
	// exactly what R2's name carrying its repository exists to prevent. The
	// index is keyed by the DOCUMENT KEY instead (repoCredentials), which is the
	// one spelling of a pair the repository and the credential define, and the
	// accessor derives that key from the run's verified slug and the credential
	// a call names (ReadProviderKey).
	//
	// It is in NEITHER Credentials — a coding caller's candidate list, whose
	// entries are what a selection speaks about, and where a tier-C entry would
	// refuse that caller's whole call (checkCandidates names Check 50) — nor a
	// probe. What a coding caller is served of this family it is served through
	// the accessor, by name, and never as a candidate (KS3).
	KindRepoCredential Kind = "repo-credential"
	// KindProviderProject is the project's provider credential for ONE provider
	// (D3670, D3671): the document key ProjectProviderKey builds from the
	// provider's name, `provider-key--<provider>`, which serves any repository
	// of the project the published policy admits. It exists BESIDE the single
	// project key (KindProvider, config.ProviderKeySecret) rather than in place
	// of it and beside one repository's own named entry (KindRepoCredential),
	// which is the override a repository whose key differs keeps (D3672).
	//
	// It is a kind of its own and not KindProvider, because the loader refuses
	// a second document key of KindProvider's kind as a duplicate while this
	// family holds one entry per provider — a kind of its own is what lets the
	// bundle hold several, indexed by the provider the key names. Its value is
	// the same mapping a provider key's entry is (providerValue): the
	// credential and the two routing facts a call to that provider needs, with
	// no copy marker, because the project's entry is written for the project
	// and not copied out of a repository's container.
	//
	// Its TIER is the reserved third-party one (creds.TierC), exactly as the
	// single project key and a repository's own provider key carry it. It is
	// not in byName, for KindProvider's reason read one step further: an
	// account may legally be named after any of these keys, and the index is
	// keyed by the PROVIDER instead (projectProviders), which is the one
	// spelling the family's read-back defines. It is in NEITHER Credentials nor
	// a probe: what a caller is served of this family it is served through the
	// resolver (ResolveProviderKey), by name, and never as a candidate.
	KindProviderProject Kind = "provider-project"
)

// readConsumer is the value of the read consumer's entry (F21, D361): the
// OAuth consumer the read mint exchanges for a short-lived token, and the
// workspace that token belongs to. The secret is held here AND as the entry's
// value, which is where every other credential of the document lives: both
// halves of the consumer's material are credential strings, and Bundle.Secrets
// — what creds.go's writeForms and probe.go's BundleLoader.Scrub (every audit
// line of the service goes through it) walk — answers them together, so a
// consumer whose secret lived only here, or whose key lived nowhere they look,
// would be the one credential they walk past. The workspace is a name and not a
// credential: the read mint refuses a repository of another one by name (G11),
// and no line this service writes carries a value.
type readConsumer struct {
	key       secret
	value     secret
	workspace string
}

// Entry is one credential the bundle holds, as the cascade names it.
type Entry struct {
	// Kind is what the entry is for: KindModel for a credential the cascade
	// may select, KindGitHubApp for the App key, KindGit for the upstream
	// git credential, KindReviewSigning for an account's review-signing key,
	// KindBitbucketReadConsumer for the Bitbucket read consumer, KindProvider
	// for the project's provider key.
	// Credentials answers the model ones alone.
	Kind Kind
	// Name is the credential's name: the Claude account's for tier A
	// (config.DefaultClaudeAccount for the bare token), and
	// config.AnthropicSecret for tier B. It is what the marks, the policy's
	// accounts block and the wire contract's headers all speak. The App key's
	// name is config.GitHubAppKeySecret, which is what the audit line and the
	// mint's own refusal name it by; the upstream Bitbucket token's is
	// config.BitbucketSecret, which is the name the proxy's audit line speaks
	// (R2: names only) and never its value; the read consumer's is
	// BitbucketReadConsumerSecret, the name the read mint's audit line speaks;
	// a review-signing entry's is its own document key
	// (config.ReviewSigningKeySecret, or the rotation's
	// config.ReviewSigningKeyPreviousSecret), which is the name the sign and
	// verify lines speak — an account is one half of it rather than the whole,
	// because one account has two entries. The provider key's is
	// config.ProviderKeySecret: the credential's own logical name, which the
	// account axis spells as its own value (config.ProviderKeyAccount) and which
	// the answer's credential header carries when it is the one that served a
	// call. A named entry's is its own DOCUMENT KEY (RepoCredentialKey), which
	// carries the repository and the credential both: the credential's bare name
	// is a name another repository's entry of the family carries too, and one
	// name meaning two entries is what the audit line cannot survive (R5, the
	// rule the named Bitbucket tokens and the review-signing entries keep).
	Name string
	// Tier is the cost class (creds.TierA, creds.TierB, creds.TierC). It is
	// empty for an entry that is not a credential a call is spent on: the App
	// key, the upstream Bitbucket credential, a review-signing key and the read
	// consumer are spent nowhere, so none of them has a tier to settle a call
	// against. Two non-model kinds have one: the project's provider key
	// (creds.TierC, a call routed to a provider is settled against it) and a
	// named entry, whose tier is read off its credential half — TierC for a
	// provider's key, TierB for the repository's own Anthropic key.
	Tier creds.Tier
	// Key is the document's own key for this credential
	// (config.ClaudeAccountSecret for a named account). It is not a value.
	Key string
	// baseURL and auth are the two routing facts of the kinds a provider call
	// is served from (KindProvider and KindRepoCredential): where a call with
	// the credential goes and how it is sent (providerValue). They are empty on
	// every other kind's entry, and they are facts and not credentials — a URL
	// and one of two words (D1418) — which is why they are held as plain
	// strings: nothing redacts them, and a scrub that did would be redacting the
	// ends of ordinary prose. They are read by the one path that forwards to a
	// provider (forward.go) and by nothing else.
	baseURL string
	auth    string
	// source is the copy's marker on a named entry (KindRepoCredential, D3014):
	// the container and the version the value was copied out of, or the zero
	// ProviderKeySource for an entry the copy did not write — a hand-written
	// one, or one written by `fugaro creds set` at the owner's terminal. It is
	// empty on every other kind's entry, and it is two names rather than a
	// credential, which is why it is not held as `secret`. The copy reads it to
	// decide whether an entry is one it may overwrite (KS12) and the accessor
	// hands it to the caller in ProviderKeyEntry.Source.
	source ProviderKeySource
	// value is the credential. It is unexported, there is no accessor that
	// renders it, and its type prints as a redaction through every verb —
	// so an Entry logged, printed or panicked on carries a name and a
	// redaction rather than a token (TestBundleValueNeverInErrorOrLog).
	value secret
}

// secret is a credential's value held so that nothing renders it. It is the
// belt to Entry's braces: an Entry prints itself (String, GoString,
// LogValue), and if a later change ever exported a value-carrying field, the
// type it would be exported as prints as a redaction rather than a token.
type secret struct{ value string }

func (s secret) String() string       { return "[redacted]" }
func (s secret) GoString() string     { return "credsvc.secret([redacted])" }
func (s secret) LogValue() slog.Value { return slog.StringValue("[redacted]") }

// Value is the credential's value, for the caller that is about to attach it
// to a call. Nothing else in the package hands a value out, and nothing
// renders it.
func (e Entry) Value() string { return e.value.value }

// String renders the entry as the credential's name and tier, which is what
// a log line or an error may carry (F27: only the name travels). The
// redaction has to be on the type a CALLER holds and not on the field: fmt
// prints an unexported field structurally, without consulting a method on
// the field's own type, so a Stringer on `secret` is not reached through
// `%v` of an Entry.
func (e Entry) String() string {
	if e.Kind != KindModel {
		// An entry with no tier: it renders as what it is rather than as an
		// empty tier, because this is the line an operator and a log read.
		return e.Name + " (" + string(e.Kind) + ")"
	}
	return e.Name + " (" + string(e.Tier) + ")"
}

// GoString is String for `%#v`.
func (e Entry) GoString() string { return "credsvc.Entry(" + e.Name + ")" }

// LogValue is String for slog.
func (e Entry) LogValue() slog.Value { return slog.StringValue(e.String()) }

// Bundle is one parsed bundle document: the service's whole credential set.
//
// It holds values and it renders without them: String, GoString and LogValue
// all answer the names alone, so `%v`, `%+v`, `%#v`, `slog` and an error
// built from the bundle carry no credential. A test pins all four
// (TestBundleValueNeverInErrorOrLog).
type Bundle struct {
	entries []Entry
	// byName indexes the MODEL credentials by the name the cascade speaks
	// (the Claude account's, config.AnthropicSecret). The App key is not in
	// it, and it cannot be: an account may legally be named
	// config.GitHubAppKeySecret (claude-oauth-token-github-app-key is a legal
	// named account), so the App key's resolved name is a name a model
	// credential may also have, and one map keyed by name could not hold both
	// without one of them being unreachable. The App key is found by its kind
	// instead (AppKey), which is a stronger reading than a name: there is
	// exactly one document key that is the App key.
	byName map[string]int
	// appKey is the index of the App key entry, or -1 when the document holds
	// none. It is at most one entry: CredentialKey answers KindGitHubApp for
	// exactly one document key, and a second occurrence of that key is a
	// duplicate the loader refuses.
	appKey int
	// gitToken is the index of the upstream Bitbucket credential's entry, or
	// -1 when the document holds none, under the same rule as appKey: one
	// document key, one entry, a duplicate refused. It is the LEGACY entry
	// alone, config.BitbucketSecret's key: the named tokens of the family
	// beside it (D2350) are bitbucketTokens, because each of them is a
	// credential of its own rather than a second spelling of this one.
	gitToken int
	// bitbucketTokens indexes the family of named Bitbucket tokens (D2350) by
	// their DOCUMENT KEY (config.BitbucketTokenKey), which is the name they are
	// spoken of by (R5). A key, not a suffix: the suffix is a name the model
	// account family may also spell, and this map is the family's own index.
	bitbucketTokens map[string]int
	// readConsumer is the read consumer's entry, or nil when the document
	// holds none, under the same rule as appKey: one document key, one entry,
	// a duplicate refused. It holds the consumer's three fields, and the
	// entry's value holds the secret as well, so the paths that scrub an
	// Entry's value cover it.
	readConsumer *readConsumer
	// providerKey is the index of the provider key's entry, or -1 when the
	// document holds none, under the same rule as appKey: one document key, one
	// entry, a duplicate refused. It is NOT in byName, for appKey's reason: an
	// account may legally be named "provider-key", so the provider entry is
	// found by its kind alone (ProviderKey).
	providerKey int
	// reviewSigning indexes the review-signing entries by their DOCUMENT KEY
	// (config.ReviewSigningKeySecret / ReviewSigningKeyPreviousSecret), which
	// is the name the sign and verify lines speak. A key, not a name: the two
	// entries of one account differ only by the rotation suffix, and a map
	// keyed by the account could hold one of them.
	reviewSigning map[string]int
	// repoCredentials indexes the named entries (KindRepoCredential) by their
	// DOCUMENT KEY (RepoCredentialKey), which is what the accessor builds from
	// the run's verified slug and the credential's name (ReadProviderKey) — a
	// key, not a name: the credential's bare name is a name the entries of two
	// repositories carry the same, so a map keyed by it could hold one of them
	// (KindRepoCredential).
	repoCredentials map[string]int
	// projectProviders indexes the project's provider entries
	// (KindProviderProject) by the PROVIDER their key names
	// (ProjectProviderByKey) — a provider, not a document key, because the
	// provider is the one spelling the family's read-back defines and the
	// resolver asks by it (ResolveProviderKey). One entry per provider, and a
	// second document key of the family for one provider is a duplicate the
	// loader refuses.
	projectProviders map[string]int
}

// Len is how many credentials the document holds.
func (b *Bundle) Len() int { return len(b.entries) }

// Entries are the credentials the bundle holds, in the document's order.
func (b *Bundle) Entries() []Entry { return slices.Clone(b.entries) }

// Credentials are the bundle's model credentials as the cascade speaks them:
// names and tiers, never values. It is what the service offers creds.Select
// after the policy's admissions have narrowed it, and it is the ONLY accessor a
// coding caller's candidate list is built from (candidates), so the App key —
// which is in the document and in Entries and is not a model credential —
// cannot become a candidate. The provider key is the same exclusion for a
// sharper reason: it is the one other kind that HAS a tier, and a tier-C entry
// in a coding caller's list would refuse every call that caller makes
// (checkCandidates names Check 50) rather than be skipped quietly. A review
// caller's list is the review half's own (reviewOfferings), which is where the
// provider key is offered.
//
// A named entry (KindRepoCredential) is excluded for the provider key's reason
// read one step harder: it is not a model credential, it carries a tier, and
// what a coding caller is served of this family it is served by name through
// C1's accessor (ReadProviderKey) and never from this list — which is what
// KS1's acceptance means by offering a coding caller the entries of its own
// repository. The list is built from the bundle alone while an entry of this
// family is one repository's, so offering them here could not tell two
// repositories' entries apiece without a slug this accessor does not take, and
// a tier-C entry in it would refuse the whole call it appeared in
// (checkCandidates names Check 50) rather than be skipped quietly.
func (b *Bundle) Credentials() []creds.Credential {
	out := make([]creds.Credential, 0, len(b.entries))
	for _, e := range b.entries {
		if e.Kind != KindModel {
			continue
		}
		out = append(out, creds.Credential{Name: e.Name, Tier: e.Tier})
	}
	return out
}

// Secrets is every string of the bundle that must never be rendered: the value
// of every entry, and the read consumer's OAuth client key, which is credential
// material the entry's value does not carry (the entry's value is the
// consumer's secret, readConsumerValue). It is what the paths that redact walk
// — creds.go's writeForms and probe.go's Scrub, which every audit line of the
// service goes through — and it is one list rather than one per credential
// kind, because a path that walked the values alone would be the one path that
// left a consumer's key readable.
//
// It is for those paths and for nothing else: a caller that wants a credential
// to attach to a call asks for the kind it means (BitbucketReadConsumer,
// BitbucketToken, AppKey, ReviewSigningKey), which is also what keeps a
// credential's own reader to one place (Q6).
//
// The workspace is deliberately absent. It is a name and not a credential —
// the read mint refuses a repository of another workspace BY NAME (G11) — and
// redacting a name would redact the words of ordinary prose.
//
// Every element is non-empty, and that is a rule rather than a tidy-up: an
// empty form would make a scrub redact BETWEEN EVERY RUNE of the line it was
// given (strings.ReplaceAll with an empty old). The two ways a credential of
// this bundle can be empty are both refusals at parse time — the value branch
// refuses an empty entry, and readConsumerValue refuses an entry whose key or
// secret is empty, so a parsed Bundle cannot hold one — and this filter is kept
// as well because the cost of being wrong is the whole line, not a missed
// redaction. TestBundleSecretsCoverBothHalvesOfTheConsumer holds it.
func (b *Bundle) Secrets() []string {
	if b == nil {
		return nil
	}
	out := make([]string, 0, len(b.entries)+1)
	for _, e := range b.entries {
		if v := e.Value(); v != "" {
			out = append(out, v)
		}
	}
	if rc := b.readConsumer; rc != nil && rc.key.value != "" {
		out = append(out, rc.key.value)
	}
	return out
}

// Names are the credentials' names, in the document's order.
func (b *Bundle) Names() []string {
	out := make([]string, 0, len(b.entries))
	for _, e := range b.entries {
		out = append(out, e.Name)
	}
	return out
}

// Lookup answers the MODEL credential of that name — the name the cascade,
// the policy's accounts block, the marks and the wire contract speak. found
// =false is a name the document does not hold, which is a refusal and never an
// empty credential.
//
// The App key is deliberately not reachable through it (AppKey is), because
// its name is a name a model credential may also have: a caller of Lookup that
// asked for "github-app-key" would be asking for an account, and a caller that
// wants the key says so by asking for the kind.
func (b *Bundle) Lookup(name string) (Entry, bool) {
	i, ok := b.byName[name]
	if !ok {
		return Entry{}, false
	}
	return b.entries[i], true
}

// RepoCredential answers one member of C1's family (KindRepoCredential) by its
// DOCUMENT KEY — the one spelling of a (repository, credential) pair
// (RepoCredentialKey) and the one the bundle's own index is keyed by.
//
// It is a selection by KIND, like AppKey and ProviderKey and for the same
// reason: the family's entries are not in byName, so a caller that holds a
// member's document key — a candidate built from it, an entry the copy wrote and
// this service is to serve — has no other way to reach the value. It answers
// nothing for a name the document does not hold, and it derives nothing: the
// caller hands over the key and gets that entry or none, so it can reach no
// repository's credential but the one it named (R2, HG1). A caller whose name
// could be a CALL's must derive it from the verified repository first, as the
// provider route does (providerServedEntry).
func (b *Bundle) RepoCredential(key string) (Entry, bool) {
	i, ok := b.repoCredentials[key]
	if !ok {
		return Entry{}, false
	}
	return b.entries[i], true
}

// AppKey answers the bundle's GitHub App private key (C2.1), which is the
// entry whose document key is config.GitHubAppKeySecret. found=false is a
// document that holds no App key, which the mint refuses on (ErrMintNoAppKey)
// and never falls back from (D143).
//
// It selects by KIND rather than by name, and that is the whole reason it is
// not a Lookup: an account named "github-app-key" resolves to that same name,
// so a name lookup could not tell the key from the token, and the token
// offered to a PEM parser is the mistake this accessor exists to make
// unrepresentable.
func (b *Bundle) AppKey() (Entry, bool) {
	if b == nil || b.appKey < 0 {
		return Entry{}, false
	}
	return b.entries[b.appKey], true
}

// BitbucketToken answers the bundle's upstream Bitbucket credential (D506),
// which is the entry whose document key is config.BitbucketSecret and whose
// kind is KindGit. found=false is a document that holds none, which the git
// route refuses on and never falls back from (D143: a silent fallback would
// be the token the job already holds).
//
// It selects by KIND rather than by name, for AppKey's reason: the name this
// credential goes by is a name the rest of the platform speaks — and it is
// spoken where the kind is NOT in hand, in the proxy's audit line (R2: names
// only) and in the document listing an operator reads — so the one thing that
// must be certain is that the entry answered here is the git credential and
// not a model account. The loader refuses a model account resolving to that
// name for the same reason (CredentialKey), so the two cannot disagree.
//
// The entry it answers carries the name the audit line needs and the value
// the forward uses, and neither the name nor the value is ever logged or put
// in an error: Entry renders as a name and a redaction (TestBundleValueNeverInErrorOrLog).
func (b *Bundle) BitbucketToken() (Entry, bool) {
	if b == nil || b.gitToken < 0 {
		return Entry{}, false
	}
	return b.entries[b.gitToken], true
}

// BitbucketTokens answers the bundle's family of NAMED Bitbucket tokens
// (D2350): every entry whose document key is config.BitbucketTokenKey(name),
// each under the name it is spoken of by — its document key, never the bare
// suffix (R5) — and in a stable order: the keys sorted. The order is the
// accessor's own rather than the document's, because a document is rewritten on
// every `creds set` and an answer that moved with it would move the order a
// selection walks a request through.
//
// The legacy config.BitbucketSecret entry is deliberately NOT among them. R3
// reads it as an implicit record of its own — untyped, covered by the
// operator's allow_data_to list as written, ranked after every typed record —
// and BitbucketToken answers it alone, so an accessor that answered it here too
// would count one credential twice.
func (b *Bundle) BitbucketTokens() []Entry {
	if b == nil {
		return nil
	}
	keys := make([]string, 0, len(b.bitbucketTokens))
	for k := range b.bitbucketTokens {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]Entry, 0, len(keys))
	for _, k := range keys {
		out = append(out, b.entries[b.bitbucketTokens[k]])
	}
	return out
}

// ProviderKey answers the bundle's provider key (AK6b, F15): the entry whose
// document key is config.ProviderKeySecret, the credential a call routed to a
// third-party provider is forwarded with, beside the two routing facts its
// value carries (baseURL, auth). found=false is a document that holds none,
// which the forward refuses on and never falls back from (D143: a fallback
// would be a credential the installation did not store).
//
// It selects by KIND rather than by name, for AppKey's reason, and here the
// name is one an account may legally have: claude-oauth-token-provider-key
// resolves to "provider-key", which is this entry's name too, so a lookup by
// name could not tell the provider's key from that account's token. Exactly one
// entry answers it — the loader refuses a second document key of the kind as a
// duplicate — and the value it carries is the credential: unlike the two
// routing facts beside it, that value is never logged, put in an error or
// rendered (TestBundleValueNeverInErrorOrLog).
func (b *Bundle) ProviderKey() (Entry, bool) {
	if b == nil || b.providerKey < 0 {
		return Entry{}, false
	}
	return b.entries[b.providerKey], true
}

// repoCredential answers the named entry one repository's credential is held
// under (KindRepoCredential): the entry whose document key RepoCredentialKey
// builds from slug and credential. found=false is a name the document holds no
// entry for, and it is the answer for a half that could not be part of such a
// key at all — the same answer, because a caller cannot do anything different
// with the two (C1's accessor has two answers and not three, and the caller
// that gets false answers ErrorProviderNotServed).
//
// It is read by C1's accessor (readProviderKey) and by nothing else: the
// document key is derived from the run's VERIFIED repository and the
// credential's name, so no caller can reach another repository's entry by
// naming it (R2, HG1's reach rule).
func (b *Bundle) repoCredential(slug, credential string) (Entry, bool) {
	if b == nil {
		return Entry{}, false
	}
	key, err := RepoCredentialKey(slug, credential)
	if err != nil {
		return Entry{}, false
	}
	i, ok := b.repoCredentials[key]
	if !ok {
		return Entry{}, false
	}
	return b.entries[i], true
}

// projectProvider answers the project's provider entry one provider is held
// under (KindProviderProject, D3670, D3671): the entry whose document key
// ProjectProviderKey builds from the provider's name. found=false is a provider
// the document holds no project entry for, and it is the answer for a name the
// naming rule refuses too — the same answer, because the resolver's caller can
// do nothing different with the two (ResolveProviderKey's "neither entry").
//
// It is read by the resolver (resolveProviderKey) and by nothing else. The
// provider is a name of the call's own header, held to ValidProviderName before
// it arrives, so this read cannot reach an entry the family's rule would not
// build.
func (b *Bundle) projectProvider(provider string) (Entry, bool) {
	if b == nil {
		return Entry{}, false
	}
	i, ok := b.projectProviders[provider]
	if !ok {
		return Entry{}, false
	}
	return b.entries[i], true
}

// readProviderKey is C1's accessor read against a parsed bundle: the entry one
// repository's named credential is held under (R2, D3008), which the service's
// provider route and the offering KS3 builds both go through. It is the reader
// provider_wire_bundle.go puts in the accessor's place, and it is a plain
// function so that the reader is testable on its own (bundle_provider_test.go)
// as well as through the accessor every caller of the service reads.
//
// The two halves are the ARGUMENTS and never the entry's own name: the name is
// the document key, which carries both, and reading the halves back out of it
// would be this function's caller being told what it just said. Both are facts
// the service already has — the repository's slug is the verified identity's
// and the credential's name is the one a call named, held to ValidProviderName
// before it arrives — so the answer is one repository's entry or none, and
// never another repository's.
//
// What it hands out is the entry's value AND its three facts (the base URL, the
// auth shape and the copy's marker), which is ProviderKeyEntry's whole content.
// The value is held as `secret`, so a caller that logs what it was served logs
// where the key came from and never the key.
func readProviderKey(b *Bundle, slug, credential string) (ProviderKeyEntry, bool) {
	e, ok := b.repoCredential(slug, credential)
	if !ok {
		return ProviderKeyEntry{}, false
	}
	return ProviderKeyEntry{
		Slug:       slug,
		Credential: credential,
		BaseURL:    e.baseURL,
		Auth:       e.auth,
		Source:     e.source,
		value:      e.value,
	}, true
}

// BitbucketReadConsumer answers the bundle's Bitbucket read consumer (F21,
// D361), which is the entry whose document key is BitbucketReadConsumerSecret:
// the OAuth consumer's key, its secret and the workspace the token it mints
// belongs to. found=false is a document that holds none, which the read mint
// refuses on and never falls back from (D143: a fallback would be a consumer
// the installation did not choose, minting for a workspace it did not name).
//
// It selects by KIND rather than by name, for AppKey's reason: the consumer's
// name is a name the rest of the platform speaks — the read mint's audit line
// and the document listing an operator reads — so the one thing that must be
// certain is that the entry answered here is the consumer and not a model
// account that happens to be named the same.
//
// The three fields answer together because they are one credential: a key
// without its secret mints nothing, and a token minted for the wrong workspace
// is a token for a repository the caller did not ask for (G11). Nothing renders
// them: the two secrets are held as `secret`, which prints as a redaction
// through every verb, and the workspace is a name
// (TestBundleValueNeverInErrorOrLog).
func (b *Bundle) BitbucketReadConsumer() (key, secret, workspace string, found bool) {
	if b == nil || b.readConsumer == nil {
		return "", "", "", false
	}
	return b.readConsumer.key.value, b.readConsumer.value.value, b.readConsumer.workspace, true
}

// ReviewSigningKey answers account's review-signing key: the bundle entry name
// that holds it — the name the sign and verify lines carry as their credential
// — and the key's bytes, which is what the route computes its MAC with
// (D1069). previous asks for the rotation window's second entry
// (config.ReviewSigningKeyPreviousSecret), which the verify route accepts
// beside the current one and the sign route never signs with.
//
// It answers the name and the bytes rather than the Entry, and that is the
// point of the accessor: an Entry carries the document's raw value, and a
// caller that reached for it would be computing a MAC over whatever text the
// document held, which is exactly the value this read exists to refuse. So the
// two ways a read can fail are typed refusals and never a zero key:
// ErrReviewSigningKeyAbsent for an entry the document does not hold (the
// operator has not run the service's documented `creds set` step yet, or the
// rotation that would carry the previous entry has not happened), and
// ErrReviewSigningKeyUnusable for an entry whose value is not a 32-byte key in
// hex. Both fail closed, as §6.4 of the review design requires: a service that
// cannot read its key refuses to sign rather than signing under something
// else.
func (b *Bundle) ReviewSigningKey(account string, previous bool) (name string, key []byte, err error) {
	name = config.ReviewSigningKeySecret(account)
	if previous {
		name = config.ReviewSigningKeyPreviousSecret(account)
	}
	if b == nil {
		return "", nil, ErrReviewSigningKeyAbsent
	}
	i, ok := b.reviewSigning[name]
	if !ok {
		return "", nil, ErrReviewSigningKeyAbsent
	}
	key, err = reviewSigningKeyBytes(b.entries[i].value.value)
	if err != nil {
		return "", nil, ErrReviewSigningKeyUnusable
	}
	return name, key, nil
}

// reviewSigningKeyBytes decodes a review-signing entry's value. The value
// never leaves this function and no error names it: a value that is not a key
// is refused as a class, the way every other refusal in this file is.
func reviewSigningKeyBytes(value string) ([]byte, error) {
	raw, err := hex.DecodeString(value)
	if err != nil || len(raw) != ReviewSigningKeyBytes {
		return nil, ErrReviewSigningKeyUnusable
	}
	return raw, nil
}

// String renders the bundle as its names and tiers. It is what makes
// `log.Printf("%v", bundle)` safe.
func (b *Bundle) String() string {
	if b == nil {
		return "credsvc.Bundle(nil)"
	}
	return "credsvc.Bundle(" + strings.Join(b.Names(), ", ") + ")"
}

// GoString is String for `%#v`, which would otherwise print the struct —
// values included.
func (b *Bundle) GoString() string { return b.String() }

// LogValue is String for slog, so a line that logs the bundle carries names.
func (b *Bundle) LogValue() slog.Value { return slog.StringValue(b.String()) }

// CredentialKey maps a bundle key to the credential it holds, answering what
// the entry is for, the credential's name and its tier. It is the ONE place
// the document's spelling (a secret's logical name) is turned into the
// service's, so the loader, C1.25's writer and the published schema cannot
// drift into disagreeing about which key is which credential.
//
// The keys are the platform's credentials and nothing else: the project's
// Anthropic API key (config.AnthropicSecret, tier B), the Claude OAuth tokens
// (config.ClaudeOAuthToken for the default account and the
// claude-oauth-token-<name> namespace, tier A), the GitHub App's private key
// (config.GitHubAppKeySecret, C2.1), the upstream Bitbucket credential
// (config.BitbucketSecret, D506), the Bitbucket read consumer
// (BitbucketReadConsumerSecret, F21), the project's provider key
// (config.ProviderKeySecret, AK6b), the per-account review-signing keys
// (config.ReviewSigningKeySecret's family, D1069), one repository's own
// named credentials (RepoCredentialPrefix's family, R2, D3008) and the
// project's own provider entry for one provider (ProjectProviderPrefix's
// family, D3670, D3671) — the last seven are the keys that are not model
// credentials: their kinds are KindGitHubApp, KindGit,
// KindBitbucketReadConsumer, KindProvider, KindReviewSigning, KindRepoCredential
// and KindProviderProject, because the mint signs a JWT with one, the proxy
// forwards another, the read mint exchanges the third for a token, a provider's
// endpoint is reached with the fourth, the sign route computes a MAC with the
// fifth, the sixth is the credential of the repository a verified run belongs to
// and the seventh is the project's own entry for a provider, offered where the
// repository holds none, rather than any of them being offered to a coding
// caller's cascade. Four of the seven have no tier — none of them is spent on an
// Anthropic call — and the three that do are the ones a provider call is spent
// with: the project's provider key is creds.TierC (a route this release does not
// serve), a named entry's tier is read off its credential half — TierC for a
// provider's key, TierB for the repository's own Anthropic key — and a project
// provider entry is creds.TierC as well.
func CredentialKey(key string) (name string, kind Kind, tier creds.Tier, ok bool) {
	switch {
	case key == config.GitHubAppKeySecret:
		return config.GitHubAppKeySecret, KindGitHubApp, "", true
	case key == config.BitbucketSecret:
		return config.BitbucketSecret, KindGit, "", true
	case strings.HasPrefix(key, config.BitbucketTokenPrefix):
		// The family of NAMED Bitbucket tokens (D2350, R13): the legacy key,
		// the doubled dash and a name the account rule admits. The doubled
		// dash is what keeps the family out of the account namespace
		// (ClaudeAccountNameRE refuses one), so neither has to reserve a name
		// in the other. Its name is the DOCUMENT KEY and not the suffix, which
		// is what R5 requires: the suffix could be read as a model account's
		// name, and one name meaning two credentials is what the audit line
		// cannot survive.
		if _, ok := config.BitbucketTokenAccount(key); !ok {
			return "", "", "", false
		}
		return key, KindGit, "", true
	case key == BitbucketReadConsumerSecret:
		return BitbucketReadConsumerSecret, KindBitbucketReadConsumer, "", true
	case key == config.ProviderKeySecret:
		// The provider key's name is the credential's own logical name, which is
		// the value the account axis spells for it (config.ProviderKeyAccount)
		// and the name an answer's credential header carries. Its tier is the
		// reserved third-party one: a caller that offers it to the cascade is
		// refused by name (checkCandidates, Check 50) rather than served.
		//
		// It is not reserved as an ACCOUNT name, and it cannot be: the account
		// axis's spelling for this credential is config.ProviderKeyAccount, which
		// carries a doubled dash that ClaudeAccountNameRE refuses, so no account
		// is ever named after this entry. An account whose name is the bare
		// "provider-key" (claude-oauth-token-provider-key) is an ordinary
		// account, and the bundle holds the two without either hiding the other
		// (ProviderKey, byName).
		return config.ProviderKeySecret, KindProvider, creds.TierC, true
	case strings.HasPrefix(key, RepoCredentialPrefix):
		// One repository's own named credential (KindRepoCredential, R2, D3008):
		// the family C1 declares, read back with RepoCredentialByKey so that the
		// loader and the naming rule cannot drift into disagreeing about which
		// key is which entry. Both halves are held to the shapes that rule builds
		// from, so a document holding a member whose slug is not a slug this tree
		// derives, or whose credential is neither a provider's name nor the
		// project key's own spelling, is refused whole rather than loaded under a
		// name no run can ask for.
		//
		// The length a reader applies is the NAME's and not the slug's, and the
		// published schema carries the same number (MaxRepoCredentialBytes, its
		// branch for this family): RepoCredentialByKey checks the slug's SHAPE
		// while task.ValidSlug puts no bound on its length, so a slug over
		// maxSlugBytes passes the rule — and JSON Schema could not state a bound
		// on a middle field whose own length varies with the credential's, which
		// is why neither reader states one. What both refuse is a name longer
		// than the family's longest — which a hand-written key over the bound is,
		// and which no writer of this family can build.
		_, credential, ok := RepoCredentialByKey(key)
		if !ok || len(key) > MaxRepoCredentialBytes {
			return "", "", "", false
		}
		// The name is the DOCUMENT KEY and not the credential, for the named
		// families' reason (R5): the credential's own name is a name another
		// repository's entry of this family carries too, and one name meaning two
		// entries is what the audit line cannot survive.
		if credential == config.AnthropicKeyAccount {
			// The repository's own Anthropic key (D3008): that repository's paid
			// key, at the tier of a paid key, exactly as the project's own is
			// (config.AnthropicSecret). D3015 keeps an ACCOUNT's OAuth token out
			// of this family — a token is shared by design and stays entered once
			// under the account's name, which is the account family's arm below.
			return key, KindRepoCredential, creds.TierB, true
		}
		// A provider's key for that repository: spent on a route this release
		// does not serve, so the reserved third-party tier the project's provider
		// key carries too (KindProvider).
		return key, KindRepoCredential, creds.TierC, true
	case strings.HasPrefix(key, ProjectProviderPrefix):
		// The project's provider credential for one provider (KindProviderProject,
		// D3670, D3671): the family ProjectProviderKey builds from the provider's
		// name, read back with ProjectProviderByKey so the loader and the naming
		// rule cannot drift into disagreeing about which key is which entry. A
		// name the read-back refuses — a provider ValidProviderName does not admit,
		// or the reserved provider "project", whose key is config.ProviderKeyAccount
		// — is refused whole, which is the answer for a document holding a name no
		// writer of this family can build.
		//
		// The name is the DOCUMENT KEY, for the named family's reason (R5): the
		// provider's bare name is a name a document key carries rather than the key
		// itself, and the key is what an audit line and an answer's credential
		// header speak. Its tier is the reserved third-party one (creds.TierC).
		if _, ok := ProjectProviderByKey(key); !ok {
			return "", "", "", false
		}
		return key, KindProviderProject, creds.TierC, true
	case key == config.AnthropicSecret:
		return config.AnthropicSecret, KindModel, creds.TierB, true
	case config.KeyCredentialSecret(key):
		// A service-served key credential's own entry (D1670, MC22, MC23):
		// `fugaro accounts add <name> --type anthropic` declares the credential
		// and stores its key under config.CredentialSecret(name), and this is
		// the half of the run that serves that type — so the entry the
		// credentials service reads is here, offered to a craft's calls at the
		// tier of a paid API key exactly as the project's own Anthropic key is.
		//
		// The NAME this document answers is the credential's and not the
		// entry's: a craft's access and a pool's member spell `name`, the way
		// they spell an account's, and the entry's spelling is the container the
		// CLI stores the value in. That is also what makes the duplicate rule
		// work: an account and a key credential of one name resolve to one name
		// here, and a document holding both is refused rather than read under a
		// name that would mean two credentials (the model family's rule below).
		//
		// A name the account rule does not admit is refused, the reason the
		// claude-oauth-token family gives: no policy could name it and no writer
		// would rotate it, so a document holding one is refused rather than
		// loaded under a name the rest of the service cannot speak.
		//
		// A model provider's key reaches this document through the
		// per-repository family above and not through a container of its own:
		// no command writes credential-<name>-key for a provider type since
		// KS11 (D1634 reversed by D2975), so a document that still carries one
		// is a leftover of an earlier release. This rule answers the key
		// credential the service SERVES — `<name> --type anthropic` — whose
		// container is the credential's own (config.CredentialSecret) and whose
		// write is `fugaro creds set`.
		if name, ok := config.CredentialBySecret(key); ok {
			return name, KindModel, creds.TierB, true
		}
		return "", "", "", false
	case key == config.ClaudeOAuthToken:
		return config.DefaultClaudeAccount, KindModel, creds.TierA, true
	case strings.HasPrefix(key, config.ClaudeOAuthTokenPrefix):
		// The review-signing family is read first, and it is why its separator
		// is a doubled dash: ClaudeAccountNameRE refuses a doubled dash, so no
		// account's own key (ClaudeAccountSecret) can spell one — the two
		// families cannot collide, and no account name has to be reserved for
		// this one the way config.BitbucketSecret's has to be. Its name is the
		// DOCUMENT KEY, which is what the sign and verify lines speak (the App
		// key's and the git token's name is their own document key too).
		if _, _, ok := config.ReviewSigningKeyAccount(key); ok {
			return key, KindReviewSigning, "", true
		}
		account := strings.TrimPrefix(key, config.ClaudeOAuthTokenPrefix)
		// The one name the account family may not take, because it is the
		// name of another credential of this same document: an account
		// spelled claude-oauth-token-bitbucket-token resolves to
		// config.BitbucketSecret, which is the git entry's document key and
		// the name the proxy's audit line, the policy's block and the job's
		// own mount speak for the upstream token. It would shadow that
		// credential by name — one name, two credentials, and the audit line
		// no longer says which.
		//
		// The config side refuses this one name too, and it is the only account
		// name it reserves: config.ValidateClaudeAccounts and
		// config.ValidClaudeAccountRef (config.reservedClaudeAccountName) share
		// this refusal, the published schema pins the same single spelling
		// (creds-bundle.schema.json's `not`, which this resolution and
		// TestBundleSchemaMatchesTheLoader hold together), and an account named
		// after any other credential stays a legal account name here — the App
		// key's and the paid key's own names among them (Bundle.byName). What
		// this keeps is the bundle's own guard, defence in depth rather than
		// the only refusal: the bundle is the one document where the two names
		// collide, `fugaro creds set` is not the only hand that can write it,
		// and a document that already holds such a key — written before the
		// config rule, or by hand — is refused whole rather than read under a
		// name that means two things.
		if account == config.BitbucketSecret {
			return "", "", "", false
		}
		// The whole namespace is reserved for named accounts
		// (config.ClaudeOAuthSecret), but a *credential* of the bundle is
		// one an account can actually be named: a suffix outside the
		// account-name rule is a key no policy can admit and no
		// `fugaro creds set` writes, so it is refused rather than loaded
		// under a name the rest of the service cannot speak.
		//
		// The rule is the rule config spells in two halves, and BOTH are
		// needed: ClaudeAccountNameRE alone admits a name up to 61
		// characters, because each of its {0,30} repetitions may consume one
		// character or, via the dash alternative, two — a dash-heavy
		// "a-a-…-a" (30 repetitions of "-a") matches it and is 61 bytes —
		// while ValidateClaudeAccounts refuses anything over
		// MaxClaudeAccountNameLen (31). A key the config path can never
		// produce is a credential that would load here and then be
		// unreachable: no policy could name it, no account could be
		// admitted to it, and no writer would ever rotate it.
		if len(account) <= config.MaxClaudeAccountNameLen && config.ClaudeAccountNameRE.MatchString(account) {
			return account, KindModel, creds.TierA, true
		}
		return "", "", "", false
	}
	return "", "", "", false
}

// BundleSecretID is the Secret Manager ID of the bundle container for
// fugaroProject: the name the module that creates it uses and the name this
// loader reads (gcp.CredsBundleSecretID, which internal/infra's
// CredentialsBundleName is the logical half of).
func BundleSecretID(fugaroProject string) string { return gcp.CredsBundleSecretID(fugaroProject) }

// ParseBundle parses and validates a bundle document. It is exported so a
// test, C1.25's writer and the schema's own test can hold a document to the
// loader's rules without a Secret Manager read; the service reaches it
// through BundleLoader.
func ParseBundle(raw []byte) (*Bundle, error) {
	switch {
	case len(raw) == 0:
		return nil, bundleErr(ErrBundleEmpty, "")
	case len(raw) > MaxBundleBytes:
		// Before the parse: an oversize document is not read at all.
		return nil, bundleErr(ErrBundleTooLarge, "")
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		// The parse error is NOT wrapped: a YAML error quotes the document
		// it failed on, and that document is credentials.
		return nil, bundleErr(ErrBundleUnparseable, "")
	}
	root := &doc
	if doc.Kind == yaml.DocumentNode {
		if len(doc.Content) == 0 {
			return nil, bundleErr(ErrBundleEmpty, "")
		}
		if len(doc.Content) != 1 {
			return nil, bundleErr(ErrBundleUnparseable, "")
		}
		root = doc.Content[0]
	}
	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
		// "null", "~" and an empty document are all "no credential here",
		// which is a failure and not an empty set.
		return nil, bundleErr(ErrBundleEmpty, "")
	}
	if root.Kind != yaml.MappingNode {
		return nil, bundleErr(ErrBundleUnparseable, "")
	}
	if len(root.Content) == 0 {
		return nil, bundleErr(ErrBundleEmpty, "")
	}
	if n := len(root.Content) / 2; n > MaxBundleCredentials {
		return nil, bundleErr(ErrBundleTooMany, "")
	}
	b := &Bundle{entries: make([]Entry, 0, len(root.Content)/2), byName: make(map[string]int, len(root.Content)/2), appKey: -1, gitToken: -1, bitbucketTokens: make(map[string]int, 1), providerKey: -1, reviewSigning: make(map[string]int, 1), repoCredentials: make(map[string]int, 1), projectProviders: make(map[string]int, 1)}
	for i := 0; i+1 < len(root.Content); i += 2 {
		k, v := root.Content[i], root.Content[i+1]
		if k.Kind != yaml.ScalarNode || k.Tag != "!!str" {
			return nil, bundleErr(ErrBundleUnknownKey, k.Value)
		}
		name, kind, tier, ok := CredentialKey(k.Value)
		if !ok {
			return nil, bundleErr(ErrBundleUnknownKey, k.Value)
		}
		// yaml.v3 refuses a duplicate mapping key when it decodes into a Go
		// map, but this is a Node walk: two keys that are different strings
		// and one credential would otherwise be one entry silently replacing
		// another, which is a document no writer produces and no reader may
		// guess at.
		//
		// What "one credential" means is read off the KIND, because the two
		// kinds do not share a namespace. The App key is one document key
		// (CredentialKey answers KindGitHubApp for exactly one spelling), so a
		// second github-app-key is the duplicate. A model credential is one
		// NAME, which two spellings may carry (claude-oauth-token and
		// claude-oauth-token-alice are different names, but
		// claude-oauth-token-github-app-key resolves to "github-app-key"), so
		// the model family is keyed on the resolved name.
		//
		// The two families do NOT collide even though a name can be the same
		// string: "github-app-key" is the App key's document key and may also
		// be an account's resolved name, and a document holding both is a
		// legal document (the published schema admits both keys) with two
		// different credentials in it. Keying them into one map would refuse
		// it with ErrBundleUnknownKey — a false diagnosis of a valid
		// document, and the loader disagreeing with the schema it publishes.
		if kind == KindGitHubApp {
			if b.appKey >= 0 {
				return nil, bundleErr(ErrBundleUnknownKey, k.Value)
			}
		} else if kind == KindGit {
			// The legacy key and each name of the family are credentials of
			// their own, so what is a duplicate is read off the key: the
			// legacy key twice is one credential written twice, and each
			// family name twice is one token written twice. Two spellings of
			// one family name cannot exist — the name IS the key's suffix —
			// which is the difference from the model family, whose names two
			// spellings can carry.
			if k.Value == config.BitbucketSecret {
				if b.gitToken >= 0 {
					return nil, bundleErr(ErrBundleUnknownKey, k.Value)
				}
			} else if _, dup := b.bitbucketTokens[k.Value]; dup {
				return nil, bundleErr(ErrBundleUnknownKey, k.Value)
			}
		} else if kind == KindBitbucketReadConsumer {
			if b.readConsumer != nil {
				return nil, bundleErr(ErrBundleUnknownKey, k.Value)
			}
		} else if kind == KindProvider {
			if b.providerKey >= 0 {
				return nil, bundleErr(ErrBundleUnknownKey, k.Value)
			}
		} else if kind == KindReviewSigning {
			if _, dup := b.reviewSigning[k.Value]; dup {
				return nil, bundleErr(ErrBundleUnknownKey, k.Value)
			}
		} else if kind == KindRepoCredential {
			// A named entry is one DOCUMENT KEY, and the key IS the pair: the
			// family's read-back splits it at the first separator, so two
			// spellings of one (slug, credential) pair cannot exist and the key
			// alone is what a duplicate is read off. What is NOT a duplicate is
			// the same provider name for two repositories: those are two keys,
			// two entries and two credentials (D3008), which is the whole point
			// of the repository half.
			if _, dup := b.repoCredentials[k.Value]; dup {
				return nil, bundleErr(ErrBundleUnknownKey, k.Value)
			}
		} else if kind == KindProviderProject {
			// One entry per provider, and the provider is the one spelling the
			// family's read-back defines: the document key is built from it
			// (ProjectProviderKey), so two keys of one provider cannot exist and
			// the provider alone is what a duplicate is read off.
			provider, ok := ProjectProviderByKey(k.Value)
			if !ok {
				return nil, bundleErr(ErrBundleUnknownKey, k.Value)
			}
			if _, dup := b.projectProviders[provider]; dup {
				return nil, bundleErr(ErrBundleUnknownKey, k.Value)
			}
		} else if _, dup := b.byName[name]; dup {
			return nil, bundleErr(ErrBundleUnknownKey, k.Value)
		}
		// The read consumer is the one kind whose value is not the credential
		// itself: its entry is a mapping of key, secret and workspace, and
		// readConsumerValue reads it. The entry's value is the secret, which is
		// the field of the three that is a credential.
		value := v.Value
		baseURL, auth := "", ""
		source := ProviderKeySource{}
		if kind == KindBitbucketReadConsumer {
			rc, err := readConsumerValue(k.Value, v)
			if err != nil {
				return nil, err
			}
			b.readConsumer = rc
			value = rc.value.value
		} else if kind == KindProvider || kind == KindProviderProject {
			// The provider key's entry is a mapping too, of the credential and
			// the two routing facts a provider call needs (providerValue). Only
			// the credential half is the entry's value, so it is what every path
			// that scrubs an Entry covers; the base URL and the auth shape are
			// facts and are carried beside it. The project's per-provider entry
			// (KindProviderProject) carries the same three and no copy marker: it
			// is written for the project and copied out of no repository's
			// container — a document that spells a marker into it is refused as an
			// unknown field, which is what withSource=false makes providerValue do.
			pv, err := providerValue(k.Value, v)
			if err != nil {
				return nil, err
			}
			value, baseURL, auth = pv.key.value, pv.baseURL, pv.auth
		} else if kind == KindRepoCredential {
			// A named entry's value is a mapping of the same three fields, plus
			// the copy's source marker (D3014). repoCredentialValue reads it, and
			// it holds the base URL and the auth shape to the same rules
			// providerValue does — the two kinds are one provider call's facts
			// and the config check is the platform's, so a named entry whose
			// address a provider call's own rules would refuse is a bundle this
			// loader refuses too.
			rv, err := repoCredentialValue(k.Value, v)
			if err != nil {
				return nil, err
			}
			value, baseURL, auth, source = rv.key.value, rv.baseURL, rv.auth, rv.source
		} else {
			if v.Kind != yaml.ScalarNode || v.Tag != "!!str" {
				// A number, a bool, a list or a nested map: the published schema
				// says a value is a string, and a credential that is not one is
				// not a credential.
				return nil, bundleErr(ErrBundleBadValue, k.Value)
			}
			if v.Value == "" || len(v.Value) > MaxBundleValueBytes {
				return nil, bundleErr(ErrBundleBadValue, k.Value)
			}
		}
		switch kind {
		case KindGitHubApp:
			b.appKey = len(b.entries)
		case KindGit:
			if k.Value == config.BitbucketSecret {
				b.gitToken = len(b.entries)
			} else {
				b.bitbucketTokens[k.Value] = len(b.entries)
			}
		case KindReviewSigning:
			b.reviewSigning[k.Value] = len(b.entries)
		case KindBitbucketReadConsumer:
			// b.readConsumer is set above, and it is the entry this append is
			// about: it is not in byName, because a coding caller's candidate
			// list must never hold it (Credentials).
		case KindProvider:
			// It is not in byName either, and it is not a candidate of a coding
			// caller: Credentials answers the model kinds alone, because a
			// tier-C entry in that list would refuse the whole call
			// (checkCandidates) rather than be skipped. The review half reaches
			// the entry by its kind (reviewOfferings).
			b.providerKey = len(b.entries)
		case KindRepoCredential:
			// The family's own index, keyed by the document key, for the reason
			// KindRepoCredential gives: the credential's bare name is a name two
			// repositories' entries carry, so byName could hold one of them.
			b.repoCredentials[k.Value] = len(b.entries)
		case KindProviderProject:
			// The family's own index, keyed by the PROVIDER and not the document
			// key: the resolver asks by the provider (ResolveProviderKey), and
			// ProjectProviderByKey is the one spelling that turns a key into it.
			// It is not in byName, for KindProvider's reason: an account may
			// legally be named after any of these keys.
			provider, _ := ProjectProviderByKey(k.Value)
			b.projectProviders[provider] = len(b.entries)
		default:
			b.byName[name] = len(b.entries)
		}
		b.entries = append(b.entries, Entry{Kind: kind, Name: name, Tier: tier, Key: k.Value, baseURL: baseURL, auth: auth, source: source, value: secret{value: value}})
	}
	if len(b.entries) == 0 {
		return nil, bundleErr(ErrBundleEmpty, "")
	}
	return b, nil
}

// readConsumerValue reads the read consumer's entry value, which is one of the
// two values of the document that are not a string (the provider key's is the
// other): a mapping of exactly the three fields readConsumer names, each a
// non-empty string within the per-credential bound. The document's own key is
// passed in so every refusal can name it.
//
// Every refusal names the ENTRY's key and never a field's name or content. The
// field names are three words an operator types and nothing is lost by not
// echoing one back, while the value side of the mapping is where a person
// pastes a consumer secret: an error that quoted what it found there would be
// the leak this file exists to prevent, and one that said which field it was
// would be a message shaped by text the document's author chose.
func readConsumerValue(entryKey string, v *yaml.Node) (*readConsumer, error) {
	if v.Kind != yaml.MappingNode {
		return nil, bundleErr(ErrBundleBadValue, entryKey)
	}
	rc := &readConsumer{}
	var seenKey, seenValue, seenWorkspace bool
	for i := 0; i+1 < len(v.Content); i += 2 {
		f, fv := v.Content[i], v.Content[i+1]
		// The field's NAME is read before its value, so a field the entry does
		// not define is refused as that rather than as whatever its value
		// happened to be: "repositories: [...]" is an unknown field, not a bad
		// value, and the operator is owed the right one of the two.
		if f.Kind != yaml.ScalarNode || f.Tag != "!!str" {
			return nil, bundleErr(ErrBundleUnknownField, entryKey)
		}
		switch f.Value {
		case "key", "secret", "workspace":
		default:
			return nil, bundleErr(ErrBundleUnknownField, entryKey)
		}
		if fv.Kind != yaml.ScalarNode || fv.Tag != "!!str" || fv.Value == "" || len(fv.Value) > MaxBundleValueBytes {
			// A number, a bool, a list, an empty string or a value over the
			// bound: the published schema says each field is a string, and a
			// field that is not one is not part of a credential.
			return nil, bundleErr(ErrBundleBadValue, entryKey)
		}
		switch f.Value {
		case "key":
			if seenKey {
				return nil, bundleErr(ErrBundleBadValue, entryKey)
			}
			seenKey = true
			rc.key = secret{value: fv.Value}
		case "secret":
			if seenValue {
				return nil, bundleErr(ErrBundleBadValue, entryKey)
			}
			seenValue = true
			rc.value = secret{value: fv.Value}
		case "workspace":
			if seenWorkspace {
				return nil, bundleErr(ErrBundleBadValue, entryKey)
			}
			seenWorkspace = true
			rc.workspace = fv.Value
		}
	}
	if !seenKey || !seenValue || !seenWorkspace {
		// A missing field is the value's problem and not a field's: there is no
		// field to name, and the entry is what an operator goes and fixes.
		return nil, bundleErr(ErrBundleBadValue, entryKey)
	}
	return rc, nil
}

// Where a provider entry's calls go and how the key is sent: the two auth
// shapes the platform defines, which are the gateway's own closed set
// (route.go's attachCredential, config.ValidateModelProviders). A shape outside
// them is refused by providerValue rather than defaulted — a default is a guess
// about how a credential is sent, and the guess that is wrong either sends the
// key in a header no provider reads or sends it in the one the platform's own
// contract treats as trust.
//
// Neither word is a credential. They are spelled here rather than in
// internal/gateway because that package exports no constant for them (the
// gateway compares against its own literals) and because the bundle is the
// document that defines which spellings a provider entry may name.
const (
	providerAuthBearer  = "bearer"
	providerAuthXAPIKey = "x-api-key"
)

// providerFacts is the value of the two kinds a call to a provider is spent
// with — the project's provider key (KindProvider, AK6b, F15, D1418) and one
// repository's named entry (KindRepoCredential, R2): the credential and the two
// routing facts a call to that provider needs — where it goes and how the key is
// sent. Only key is a credential; baseURL is a URL a person typed into the
// document and auth is one of two words of the platform's. They are held
// together because a provider call needs all three: a key with no destination is
// a call this service would have to invent a host for, and one with no auth
// shape is a key it would have to guess a header for.
//
// source is the named family's alone (D3014): the container and the version the
// copy read the value out of. It is the zero ProviderKeySource for the project's
// own key, which no copy writes — the project's key is the entry the copy READS,
// and a named entry the one it writes — and a reader of a named entry that finds
// no marker knows the entry is one the copy did not write (KS12).
type providerFacts struct {
	key     secret
	baseURL string
	auth    string
	source  ProviderKeySource
}

// providerValue reads a provider key's entry value: a mapping of exactly the
// three fields above, each a non-empty string within the per-credential bound,
// with the base URL held to the platform's own provider-URL rule
// (config.CheckProviderBaseURL: https, or http on a loopback host, a path
// prefix allowed, no credentials, query, fragment or dot segment) and the auth
// shape held to the closed set of two. The document's own key is passed in so
// every refusal can name it.
//
// Every refusal names the ENTRY's key and never a field's name or content, and
// the base URL is why that rule needs saying here: config.CheckProviderBaseURL's
// own message quotes the URL it refused, and a URL is text a person typed into a
// document that is otherwise all credentials — so its answer is deliberately not
// wrapped, and the loader answers in its own words instead. Nothing is defaulted
// and nothing is dropped: an entry missing either fact is refused whole.
func providerValue(entryKey string, v *yaml.Node) (*providerFacts, error) {
	return providerFactsFrom(entryKey, v, false)
}

// repoCredentialValue reads a named entry's value (KindRepoCredential, R2,
// D3008): the same three fields providerValue reads, as the same routing facts a
// provider call needs, plus the copy's source marker (D3014) — the container and
// the version the value was copied out of, both names of secrets and never a
// value.
//
// The marker is OPTIONAL and half of one is not: an entry the copy wrote carries
// it, and an entry it did not — a hand-written one, or one `fugaro creds set`
// wrote at the owner's terminal — carries none, which ProviderKeySource's zero
// value is the whole of. A container with no version names no value a copy could
// have read, so it is refused rather than carried: a reader that found half a
// marker could not tell an entry the copy wrote from one nobody did, and that is
// the one question the marker exists to answer (KS12).
func repoCredentialValue(entryKey string, v *yaml.Node) (*providerFacts, error) {
	return providerFactsFrom(entryKey, v, true)
}

// providerFactsFrom reads the mapping the two kinds above share. withSource says
// whether this kind is one the copy writes (the named family) and so may carry
// the marker; the project's own key may not, and a document that spells one into
// it is refused as an unknown field rather than read with a fact nothing of that
// kind can have.
//
// Both kinds are held to the SAME two rules for the facts they share — the
// platform's provider-URL check and the closed set of two auth shapes — because
// the rules belong to the call a credential is spent on and not to the kind the
// entry happens to be: a named entry whose address the gateway's routes would
// refuse is a bundle this loader refuses too, so the two cannot drift into
// disagreeing about where a credential may be sent (F45, D1418).
func providerFactsFrom(entryKey string, v *yaml.Node, withSource bool) (*providerFacts, error) {
	if v.Kind != yaml.MappingNode {
		return nil, bundleErr(ErrBundleBadValue, entryKey)
	}
	pf := &providerFacts{}
	var seenKey, seenBaseURL, seenAuth, seenSource bool
	for i := 0; i+1 < len(v.Content); i += 2 {
		f, fv := v.Content[i], v.Content[i+1]
		// readConsumerValue's order: the field's NAME is read before its value,
		// so a field the entry does not define is refused as that rather than as
		// whatever its value happened to be.
		if f.Kind != yaml.ScalarNode || f.Tag != "!!str" {
			return nil, bundleErr(ErrBundleUnknownField, entryKey)
		}
		switch f.Value {
		case "key", "base_url", "auth":
		case "source":
			if !withSource {
				return nil, bundleErr(ErrBundleUnknownField, entryKey)
			}
		default:
			return nil, bundleErr(ErrBundleUnknownField, entryKey)
		}
		if f.Value == "source" {
			// The one field whose value is a mapping rather than a string, so it
			// is read before the string check below rather than by it.
			if seenSource {
				return nil, bundleErr(ErrBundleBadValue, entryKey)
			}
			seenSource = true
			src, err := providerSourceValue(entryKey, fv)
			if err != nil {
				return nil, err
			}
			pf.source = src
			continue
		}
		if fv.Kind != yaml.ScalarNode || fv.Tag != "!!str" || fv.Value == "" || len(fv.Value) > MaxBundleValueBytes {
			return nil, bundleErr(ErrBundleBadValue, entryKey)
		}
		switch f.Value {
		case "key":
			if seenKey {
				return nil, bundleErr(ErrBundleBadValue, entryKey)
			}
			seenKey = true
			pf.key = secret{value: fv.Value}
		case "base_url":
			if seenBaseURL {
				return nil, bundleErr(ErrBundleBadValue, entryKey)
			}
			seenBaseURL = true
			pf.baseURL = fv.Value
		case "auth":
			if seenAuth {
				return nil, bundleErr(ErrBundleBadValue, entryKey)
			}
			seenAuth = true
			pf.auth = fv.Value
		}
	}
	if !seenKey || !seenBaseURL || !seenAuth {
		// A missing field is the value's problem and not a field's, as above.
		return nil, bundleErr(ErrBundleBadValue, entryKey)
	}
	// The destination rule is the platform's and it is read from here, not
	// respelled: an entry whose URL the gateway's own routes would refuse is a
	// bundle this loader refuses too, so the two cannot drift into disagreeing
	// about where a credential may be sent.
	if err := config.CheckProviderBaseURL(pf.baseURL); err != nil {
		return nil, bundleErr(ErrBundleBadValue, entryKey)
	}
	if pf.auth != providerAuthBearer && pf.auth != providerAuthXAPIKey {
		return nil, bundleErr(ErrBundleBadValue, entryKey)
	}
	return pf, nil
}

// providerSourceValue reads a named entry's source marker (D3014): a mapping of
// exactly the two fields ProviderKeySource names — the container and the version
// — each a non-empty string within the per-credential bound. Neither is a
// credential: a container's Secret Manager name and a version's number are names
// of secrets, so an error about one may name the ENTRY and never a field's content,
// as every refusal in this file does.
//
// A marker with a field missing is refused rather than read as half an answer.
// ProviderKeySource.IsZero is what a reader asks, and half a marker answers
// neither "the copy wrote this" nor "it did not" — so the document that could
// not be read that way is refused whole.
func providerSourceValue(entryKey string, v *yaml.Node) (ProviderKeySource, error) {
	if v.Kind != yaml.MappingNode {
		return ProviderKeySource{}, bundleErr(ErrBundleBadValue, entryKey)
	}
	var src ProviderKeySource
	var seenContainer, seenVersion bool
	for i := 0; i+1 < len(v.Content); i += 2 {
		f, fv := v.Content[i], v.Content[i+1]
		if f.Kind != yaml.ScalarNode || f.Tag != "!!str" {
			return ProviderKeySource{}, bundleErr(ErrBundleUnknownField, entryKey)
		}
		switch f.Value {
		case "container", "version":
		default:
			return ProviderKeySource{}, bundleErr(ErrBundleUnknownField, entryKey)
		}
		if fv.Kind != yaml.ScalarNode || fv.Tag != "!!str" || fv.Value == "" || len(fv.Value) > MaxBundleValueBytes {
			return ProviderKeySource{}, bundleErr(ErrBundleBadValue, entryKey)
		}
		switch f.Value {
		case "container":
			if seenContainer {
				return ProviderKeySource{}, bundleErr(ErrBundleBadValue, entryKey)
			}
			seenContainer = true
			src.Container = fv.Value
		case "version":
			if seenVersion {
				return ProviderKeySource{}, bundleErr(ErrBundleBadValue, entryKey)
			}
			seenVersion = true
			src.Version = fv.Value
		}
	}
	if !seenContainer || !seenVersion {
		return ProviderKeySource{}, bundleErr(ErrBundleBadValue, entryKey)
	}
	return src, nil
}

// BundleSource reads the bundle document. It is an interface so a test can
// hand the loader a document without a cloud call (Convention 9), and
// SecretManagerSource is the only implementation the service deploys.
type BundleSource interface {
	// Latest reads the newest version of the bundle container. An
	// implementation refuses rather than answering an empty document when
	// there is nothing to read.
	Latest(ctx context.Context) ([]byte, error)
}

// SecretManagerSource reads the bundle as the service's own service account:
// projects/<project>/secrets/<secret>/versions/latest:access, which is the
// one Secret Manager permission the service holds (Global Constraint 12).
type SecretManagerSource struct {
	// Project is the GCP project the container lives in.
	Project string
	// Secret is the container's ID (BundleSecretID).
	Secret string
	// Service is the Secret Manager client. nil is a source that refuses:
	// a loader built without one must not read an empty document.
	Service *secretmanager.Service
}

// Latest reads the bundle's newest version.
func (s SecretManagerSource) Latest(ctx context.Context) ([]byte, error) {
	if s.Service == nil || s.Project == "" || s.Secret == "" {
		return nil, fmt.Errorf("%w: the service has no Secret Manager client or no container to read", ErrBundleUnreadable)
	}
	name := "projects/" + s.Project + "/secrets/" + s.Secret + "/versions/latest"
	r, err := s.Service.Projects.Secrets.Versions.Access(name).Context(ctx).Do()
	if err != nil {
		var ge *googleapi.Error
		switch {
		case errors.As(err, &ge) && ge.Code == http.StatusNotFound:
			// The container, or its latest version, is not there. Either
			// way there is no document, and that is a refusal.
			return nil, ErrBundleAbsent
		case errors.As(err, &ge) && ge.Code == http.StatusForbidden:
			return nil, fmt.Errorf("%w: the service is not allowed to read its bundle container", ErrBundleUnreadable)
		}
		// The message names the container, which is a name and not a value.
		return nil, fmt.Errorf("%w: %v", ErrBundleUnreadable, err)
	}
	if r.Payload == nil || r.Payload.Data == "" {
		return nil, ErrBundleAbsent
	}
	data, err := base64.StdEncoding.DecodeString(r.Payload.Data)
	if err != nil {
		return nil, fmt.Errorf("%w: the payload is not base64", ErrBundleUnreadable)
	}
	return data, nil
}

// BundleLoader reads the bundle through Source and serves the parsed document
// for TTL. It is safe for concurrent use: several calls select at once, and
// each of them must see one document rather than a half-replaced one.
type BundleLoader struct {
	// Source reads the container. It must not be nil.
	Source BundleSource
	// TTL is how long a parsed document is served. 0 is BundleCacheTTL.
	TTL time.Duration
	// Now is the clock. nil is time.Now.
	Now func() time.Time

	mu     sync.Mutex
	cached *Bundle
	at     time.Time
}

func (l *BundleLoader) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

func (l *BundleLoader) ttl() time.Duration {
	if l.TTL > 0 {
		return l.TTL
	}
	return BundleCacheTTL
}

// Load answers the bundle, reading the container when the cached document
// has expired.
//
// A read or a parse that fails returns the failure and nothing else: the
// previous document is not served (a bundle an operator has replaced must
// stop being issued from the moment it is refused) and the failure is not
// cached (a container that comes back is picked up on the next call).
func (l *BundleLoader) Load(ctx context.Context) (*Bundle, error) {
	l.mu.Lock()
	if l.cached != nil && l.now().Before(l.at.Add(l.ttl())) {
		b := l.cached
		l.mu.Unlock()
		return b, nil
	}
	l.mu.Unlock()
	if l.Source == nil {
		return nil, fmt.Errorf("%w: the service has no bundle source", ErrBundleUnreadable)
	}
	raw, err := l.Source.Latest(ctx)
	if err != nil {
		return nil, err
	}
	b, err := ParseBundle(raw)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	l.cached, l.at = b, l.now()
	l.mu.Unlock()
	return b, nil
}
