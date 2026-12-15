// Package buildtoken is the contract between a catalog build and the
// credentials service's build route: what a build asks for when it needs the
// credential that clones the repositories it bakes, and what it is answered
// with.
//
// A catalog build bakes a checkout into an image, and since one build bakes
// several repositories (D2301) the credential it holds is a single point that
// reaches all of them (F19, docs/shared-jobs-default/reconciliation.md). The
// fence is therefore the build's own and it is not in this package: the clone
// runs in a build step whose Dockerfile Fugaro generates entirely and which
// alone holds the credential, the entry's own build carries no secret mount and
// no identity, and what reaches the entry is the checkout as a named build
// context. No RUN of the entry's build reaches the project's build identity
// either: the docker build runs without --network=cloudbuild, so BuildKit's
// default network has no metadata server, and the path that remains, a RUN
// --network=host, is closed by a builder that denies the network.host
// entitlement -- which the design requires and no live check has proved yet
// (docs/design/v1.md §7.2; live check 11b). The entry's Dockerfile is built
// where that identity is not obtainable as the second lock (rule 4 of
// docs/shared-jobs-default/contract-build-token.md). Nothing here enforces any
// of that, and nothing here decides who may call: this package is the shape the
// two sides are written against, and the rules they both rely on are stated in
// that document.
//
// The service side is the build route (B1); the build side is the bake plan
// (B2), the generated clone step (B8) and the client I2 wired to the route
// (internal/cli/gitcred_build.go). The stub C2 shipped while the two halves were
// built side by side is gone: a shipped path that still held one would bake an
// image with no credential at all.
package buildtoken

import (
	"context"
	"time"
)

// Request is what a build asks for: the entry it is building, the build itself,
// the provider its credential is minted at, the repositories that credential
// must cover, and how long the build needs it. The service is the one that
// narrows: a field here widens nothing, and every repository named here is one
// the entry's own map has to put on the entry already (B1).
type Request struct {
	// Entry is the catalog entry this build runs for. The service reads the
	// repositories a build may be given from the published image map for this
	// entry, so the repositories below are answered against the entry's and a
	// repository the map does not put on it is refused by name.
	Entry string `json:"entry"`
	// BuildID is the build this request is made for: the id the build runs under
	// (BUILD_ID in a Cloud Build step), in the shape a build id already has
	// (internal/backend/gcp/build.go's buildIDRE, which exists because it goes
	// into a path). The service keys the Bitbucket pairing on it, so it checks
	// that shape rather than taking it as an opaque string.
	//
	// It is the caller's own word and nothing more: a project has one build
	// identity (B5), so every build of the project can name any id. What it buys
	// is bookkeeping, not authorization — keyed on the identity and this, two
	// concurrent builds do not share or overwrite one pairing, and each pairing
	// ends with the build that asked for it. It cannot separate them, because the
	// proxy authenticates the identity's ID token, which is the same for all of a
	// project's builds; and it is not what bounds a build's reach, which is the
	// entry the request names (F19, rules 2 and 8;
	// docs/shared-jobs-default/contract-build-token.md, "What this contract
	// cannot promise").
	BuildID string `json:"build_id"`
	// Provider is the git provider the credential is minted at
	// (gitprov.KindGitHub or gitprov.KindBitbucket), and it decides the answer's
	// shape (R6): a GitHub build is answered a token, a Bitbucket build a proxy
	// grant. The repositories are this provider's — one answer covers them all,
	// and a repository on another provider is not something this contract has an
	// answer for.
	//
	// The entry's map is the authority here and not this field: a canonical name
	// is owner/name and carries no host (task.CanonicalRepo), so the same name on
	// the other provider is another repository, and the service refuses a request
	// whose provider is not the entry's own rather than minting at the caller's
	// choice of host.
	Provider string `json:"provider"`
	// Repositories are the repositories the credential must cover, by canonical
	// name (task.CanonicalRepo) — the key space of the published image map the
	// service reads the entry's repositories from. The credential covers exactly
	// these: a bake that needs a repository outside them fails, naming it, rather
	// than widening the credential (B2).
	Repositories []string `json:"repositories"`
	// TTLSeconds is how long the build needs the credential to live, in seconds
	// (the unit the service's own wire uses, credsvc/slip.go's
	// max_runtime_seconds). It is the build's need and never a bound the build
	// sets: the service caps it to what the provider allows and to what the
	// build's own timeout holds.
	TTLSeconds int `json:"ttl_seconds"`
}

// Token is the answer a GitHub build is given (R6): one installation token,
// read-only, covering the request's repositories and nothing else.
type Token struct {
	// Value is the token itself, and the one field of this contract that is a
	// credential. Nothing logs it and nothing writes it into a layer: the build
	// step that holds it writes it into a credential file for Host alone.
	Value string `json:"token"`
	// User is the https username the token is presented as. It is part of the
	// answer rather than a rule the step knows, so that a credential file is
	// written from the answer alone and no caller derives a provider's spelling
	// for itself.
	User string `json:"user"`
	// Host is the one host the token may be sent to. A clone, a fetch or an LFS
	// request for any other host — a URL in .gitmodules or .lfsconfig included —
	// is refused before this credential is offered, so a repository that names
	// another host cannot be handed it (B8).
	Host string `json:"host"`
	// ExpiresAt is when the token stops being valid. It is the provider's own
	// instant, not a deadline this service chose, and the clone step finishes
	// before it (B8 revokes the token at the step's end where the provider
	// allows, and otherwise lets it expire).
	ExpiresAt time.Time `json:"expires_at"`
}

// ProxyGrant is the answer a Bitbucket build is given (R6): the build holds no
// token either, and its git traffic reaches the credentials service's proxy at
// URL, which has paired this build's identity to Repositories.
//
// The grant is not a secret — what every call presents is the build identity's
// own ID token, which the generated clone step fetches for itself and which
// reaches that step alone, never the entry's build: the entry's Dockerfile is
// built where that identity is not obtainable (rule 4 of
// docs/shared-jobs-default/contract-build-token.md) — but the pairing it
// describes is not nothing: it is what stands between the build's git and the
// repositories it asked for, so it is bounded by the build rather than left standing.
type ProxyGrant struct {
	// URL is the proxy endpoint a baked repository's clone, fetch, push and LFS
	// URLs are rewritten to, as a job's forwarder rewrites its own (insteadOf).
	URL string `json:"url"`
	// Repositories are the repositories the proxy has paired to this build's
	// identity, by canonical name. A request for a repository outside them is
	// refused by the proxy naming the repository, exactly as a run's is (S2).
	Repositories []string `json:"repositories"`
	// ExpiresAt is when the pairing ends at the latest. It is the service's own
	// instant, as Token.ExpiresAt is, and the request's TTLSeconds is the need it
	// is computed from and capped against. A pairing that outlived its build
	// would be a standing grant to the paired repositories for whoever runs as
	// the project's build identity next.
	ExpiresAt time.Time `json:"expires_at"`
}

// Response is what the build route answers a request with: exactly one of the
// two shapes above, never both and never neither (R6). A build answered neither
// has nothing to clone with and fails; the shape it gets is decided by the
// provider of the request, and this contract widens neither.
type Response struct {
	// Token is the GitHub half (see Token).
	Token *Token `json:"token,omitempty"`
	// Proxy is the Bitbucket half (see ProxyGrant).
	Proxy *ProxyGrant `json:"proxy,omitempty"`
}

// Client asks for a build's credential. The only implementation is the one I2
// wired to the service, beside the route it calls
// (internal/cli/gitcred_build.go); the stub that stood in while the two halves
// were built side by side is deleted.
type Client interface {
	// Mint asks the service for the credential a build clones the entry's
	// repositories with.
	//
	// A refusal is the service's and is passed on as it is: a request naming a
	// repository outside the entry's, an identity that is not a build's, and a
	// build identity on any other route of the service than this one and the
	// Bitbucket proxy route are all refused there (B1). A client that retried
	// wider, or fell back to a credential of its own, would be the reach this
	// contract exists to bound.
	Mint(ctx context.Context, req Request) (Response, error)
}
