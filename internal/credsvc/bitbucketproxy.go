package credsvc

// The Bitbucket proxy route (B1.5, D496, D494): the one route of this service
// that serves a run's GIT traffic and its BITBUCKET REST traffic, so that a
// proxied repository's job holds no Bitbucket token at all (G1, the flip B1.13
// part two makes real).
//
// It is the service's half of a pair whose other half is the runner's loopback
// forwarder (B1.6, D495): the agent's own git runs against 127.0.0.1, the
// forwarder attaches a fresh job ID token and the run identity, and this route
// is what decides whether the request may reach Bitbucket and forwards it with
// the token it chooses for that one request out of the installation's store.
//
// Eight things are the whole of its design.
//
//   - It shares the admission every other run route has and adds nothing to it.
//     RequestFromHTTP reads the two identity headers, Authenticator.Verify
//     proves them, and the repository the call is served for is fixed before the
//     rules see it: for a run, the repository its own claim set names (C-RS's
//     `repo`, RS2b), resolved through this deployment's table — and the pairing
//     (server.go) where the identity carries no claims, which is every job of
//     the release behind. A build's is the pairing its grant recorded. Either
//     way it is a fact the CALLER cannot name, which is what makes "the run's
//     own repository" one (G3, review finding N1). The operator's stop switches
//     are read next, so a stopped service proxies nothing (G8): the kill
//     switches stop this exactly as they stop a model call.
//   - What is per CALLER comes from the scope (C1, WS16) and not from this
//     route's configuration: the policy the rules decide against, the token
//     store a request is served with, the coverage of the repository it is
//     served for, the reactions taken through that store, and — for a build's
//     pairing — the table the call's slug is resolved through. One deployment's
//     code therefore serves an installation's run against the project's
//     policy, the installation's store and the installation's own table, and a
//     workspace's run against the member's policy, the workspace's store and
//     the workspace owner's coverage (D2978, D2979, R5).
//   - The call itself is named by internal/gitproxy (B1.4) and by nothing here:
//     Classify reads the path and the method, Decide answers for the run and
//     the published block. This file owns no rule about what a run may fetch,
//     push or write — a second spelling of those rules is how they drift, and
//     the rules are the security-sensitive half of this work. What it hands
//     the rules are the two facts a call cannot be decided without: the class
//     of the job that called and the purpose the run's claim set states
//     (proxyIdentity), which are what make the installation's review-only job
//     and every review run write nothing here exactly as they write nothing
//     through the token set they are minted elsewhere (D1065, RS2b).
//   - The upstream URL is REBUILT from what the classification decided on
//     (G13): the host, the workspace and the repository from the canonical
//     repository the run's claims or its pairing answered, the action from the
//     call's name, and the query from the classified query. Not one byte of the
//     caller's path or query string is copied upstream, so a spelling the rules
//     read one way and bitbucket.org reads another cannot move a ref nobody
//     checked.
//   - The caller's credentials are dropped and the token this request is
//     served with is attached (G5): the Authorization header the caller
//     presented is its job's Google ID token and never leaves this process, and
//     the token that goes upstream is the one the selection chose out of the
//     store — `x-token-auth:<token>` Basic for git (bitbucket.GitUsername) and
//     `Bearer <token>` for the REST API. Which token that is, is decided per
//     request (T8, D2355): the narrowest one of the installation's that covers
//     the pairing's repository, chosen only after the rules admitted the call.
//   - A pull-request write is checked against facts THIS SERVICE read
//     (G12): it fetches the pull request with the token the request was served
//     with, and CheckPRWrite decides on what the API answered and on the body
//     the caller is about to send — never on what the caller said the pull
//     request was.
//   - Both directions are streamed and no pack is ever held: the push's update
//     request is read in front of the pack (B1.3, G2) and forwarded byte for
//     byte after the rules allowed it, and the rest of the body and the whole
//     of the answer are copied through. Nothing here buffers a pack, which is
//     what the 33 MiB push (Check 190) and the h2c listener (B1.0) exist for.
//   - Every request that reaches this route writes exactly one audit line
//     (G7, C1.13): its purpose is git or bitbucket-api, its credential is the
//     DOCUMENT KEY of the token the request was served with (R9) — the legacy
//     bitbucket-token for an installation that stored no named one — and its
//     status is StatusOK for a forwarded call nothing had to be done about, the
//     reason of the mark a reaction left (broken, exhausted) for one the
//     upstream's own answer earned, and the refusal's own type otherwise. A line
//     carries names — the run, the repository, the job, the account, the
//     credential, the purpose — and never a ref, a header, a body or a token:
//     the refusal's CLASS is what the service's own log line carries, and the
//     caller's text is in neither.
//   - What bitbucket.org ANSWERS is reacted to, and the answer itself is passed
//     through unchanged with its status (T9, R4, R14): a 401 is confirmed with a
//     read of a repository the token covers before the token is marked broken, a
//     429 marks it held until the reset the answer named, a 403 or 404 drops the
//     cached project match for the repository and marks nothing, and everything
//     else — a 404 included, which is an ordinary answer — is nothing. The
//     reaction is recorded on the request's own single audit line, and the
//     selection that follows it serves the next request with the narrowest token
//     that is not held.
//
// An owner-listed API root is not served here (O4, and the plan's own default):
// the two upstream hosts are the adapter's own constants
// (bitbucket.DefaultOAuthRoot, bitbucket.DefaultBaseURL) and no environment
// value, no policy field and no request can move them. The API-root pin
// (BW-T2.8) is what protects the NON-proxied repositories, whose runner still
// holds the token; a proxied run's adapter never reads FUGARO_BITBUCKET_API_URL
// at all (B1.7).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/bbtokens"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitproxy"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// gitUpstreamTimeout bounds one proxied git call, headers and body. It is
// twice the model path's (forward.go's upstreamTimeout) because a push is not a
// model call: Cloud Run's own request timeout on this service is 3600 s, so
// this is the front end's bound and not a shorter one of this service's — a
// large push that the front end would have cut is not cut here first, which
// would make the two disagree about a request the runner cannot retry.
const gitUpstreamTimeout = 60 * time.Minute

// maxUpdateRequestBytes bounds the update-request section of a push that this
// route reads before the pack (B1.3). It is not a bound on the push: everything
// past the section's flush packet is streamed and never held. A run pushes one
// ref (refs/heads/<fb>), so a section of a kilobyte is a real one and this is
// three orders of magnitude above it.
const maxUpdateRequestBytes = 1 << 20

// maxPRWriteBodyBytes bounds a pull-request write's body. The bodies the
// adapter sends are short JSON documents (a title, a description, a comment,
// a list of reviewers); a body larger than this is not one of them, and it is
// read before it is checked, because the rules decide on the body's own
// content (gitproxy's CheckPRWrite).
const maxPRWriteBodyBytes = 1 << 20

// maxPRFactsBytes bounds the answer of the pull-request read this route makes
// for itself. A pull request is a JSON document of a few kilobytes; this is
// the bound that keeps an answer that is not one from being held whole.
const maxPRFactsBytes = 1 << 20

// maxLFSBatchBodyBytes bounds a git-lfs batch call's body, which this route
// reads before the call is decided (ReadLFSBatch): a download's batch and an
// upload's are the same POST, and the operation in the body is what tells them
// apart (R4). A batch is the object list of one transfer, a few kilobytes of
// JSON, so this is orders of magnitude above one - and a body that needs more
// is not one of them.
const maxLFSBatchBodyBytes = 1 << 20

// refusalEncodedBody is this route's own refusal class for a git request whose
// body is not identity-encoded. It is not one of gitproxy's classes because it
// is not a rule about what a run may do: it is the transport's own, decided
// before the parser is handed the body (B1.3's contract says the caller decides
// it, because nothing there decompresses and a gzip stream is not a pkt-line
// stream). It joins the same vocabulary in the service's own log line (G7).
const refusalEncodedBody = "body_encoded"

// refusalNotDeclared is this route's own refusal class for a call whose
// repository the deployment declares no coverage of (R19, D2978): it is not one
// of gitproxy's classes either, and for a reason of the same kind — the rules
// decide what a RUN may do with a repository it can reach, while this is the
// deployment saying which repositories it holds a credential for at all. Under
// a workspace it is the workspace owner's own declaration that answers it,
// which is why the sentence names that owner's `fugaro update` (WS16).
//
// It is deliberately not the token store's token_not_covered, which is the
// other half of the same story and a different fix: that one is a store that
// holds no token covering a repository the deployment DOES declare, and this one
// is a repository nothing declared. A class the operator's grep cannot tell
// from the other would send them to the wrong one of the two.
const refusalNotDeclared = "not_declared"

// proxyUnaudited is what a run is told when a call this route would have
// forwarded could not be recorded: a refusal it halts on (D143, the model
// path's answerUnaudited).
const proxyUnaudited = "the Bitbucket call is refused because this service could not record it"

// gitproxyAct names the two facts a line of this route carries about the call
// rather than about what the service did with it (routeAct's pair, read off the
// classification instead of off the path): the purpose the call asked for —
// git's own traffic or the Bitbucket API's — and the credential a line for it
// names.
//
// The credential answered here is the one a line carries BEFORE any token is
// chosen: the route's own name for the installation's Bitbucket credential,
// which is config.BitbucketSecret — the legacy key, and the document key of
// every token an installation that stored no named one has. It is not a value
// read out of the bundle, so a line is the same whether the bundle has been
// read or not, and an operator greps one word for every refusal this route
// takes above the selection (routeAct's rule for the mint's App key).
//
// It SEEDS the route's own credential variable rather than fixing what every
// line says: once a token is chosen that variable holds the chosen token's
// document key, and the refusal and act lines written from there on name it
// (T8, R9) — which is what tells an operator which of several tokens a request
// was served with, or failed to be served with.
func gitproxyAct(kind gitproxy.Kind) (purpose, credential string) {
	if kind == gitproxy.KindREST {
		return PurposeBitbucketAPI, config.BitbucketSecret
	}
	return PurposeGit, config.BitbucketSecret
}

// buildGitproxyAct is gitproxyAct for a BUILD's call (B1, rule 9): the same two
// kinds and the same credential — the installation's own Bitbucket token, which
// is what this route forwards with for a build exactly as it does for a run —
// under the build's own two purposes, so an operator reads a build's calls
// apart from a run's without a second field. Which of the two a call asked for
// is the classification's answer and nothing else, here as there.
func buildGitproxyAct(kind gitproxy.Kind) (purpose, credential string) {
	if kind == gitproxy.KindREST {
		return PurposeBuildBitbucket, config.BitbucketSecret
	}
	return PurposeBuildGit, config.BitbucketSecret
}

// buildCall reports whether an identity is a BUILD's rather than a run's
// (Identity.BuildID): the two halves of this route differ in what admits them —
// a run's identity headers against a build's ID token and its pairing — and in
// what their lines name, and every place that asks asks this one question.
func buildCall(id Identity) bool { return id.BuildID != "" }

// The classes the build half's OWN refusals carry, in the vocabulary this route
// already uses for what the classification did not say: each is what the
// service's own log line carries (logProxyRefusal), because a git client reports
// the status of an answer and not its body — and the caller's answer is the
// wire's own type either way.
const (
	// refusalBuildRunIdentity is a call that presented a run identity: this half
	// takes none, exactly as the build route takes none.
	refusalBuildRunIdentity = "run_identity"
	// refusalBuildID is a call that named no build id of the shape one has: the
	// id is the second half of the key a pairing is stored under, and a key is a
	// path (buildIDRE).
	refusalBuildID = "build_id"
	// refusalBuildPairing is a pairing that is not there, has ended, or could not
	// be read: the build has nothing this route may serve, and the cause names
	// which of the three it was.
	refusalBuildPairing = "build_pairing"
	// refusalBuildStopped is a call of this half taken while the operator's stop
	// switches are on, or while they could not be read — which is one refusal to
	// the caller and two incidents to the operator, exactly as it is on the run's
	// half (the two are told apart by the cause on the service's own line). It is
	// a class of its own and not one of the pairing's three: a stopped service
	// serves nothing at all, whatever a build's pairing says, so an operator who
	// greps this class is reading the operator's own act and not a build's.
	refusalBuildStopped = "stopped"
)

// pairingCovers reports whether a build's pairing reaches the repository a
// classified call names, and answers the CALLER's own key for it when it does.
//
// The two spellings are the two the repository already has everywhere else: the
// record holds the names the grant answered and the published image map keys a
// repository by (task.CanonicalRepo, "acme/app"), while the classification names
// one canonically and provider-qualified (projectpolicy.Canonical,
// gitproxy.Request.Repo). The comparison is made with the one function that
// relates the two rather than with a second spelling of it here, and the slug is
// derived from the name the way buildEntryRepos derived it when it wrote the
// pairing (task.Slug).
//
// table and fence are the scope's own answer for this call (Scope.Repos, C1),
// and they are what a WORKSPACE's build is held to: its table holds the
// repositories of the CALLING job account and not the workspace's whole
// coverage, so a pairing that names a repository of another account has no slug
// there and the call is refused rather than keyed by a repository the caller is
// not bound to (D2992, WS16). An installation has no table (T8, R1) and its
// fence is the pairing record alone — the repositories the grant answered, which
// the policy admitted when it wrote it.
//
// Anything the comparison cannot make is false and not an error: a record this
// release cannot read is one no call is served for (fail closed), and the caller
// is answered the rules' own class either way.
func pairingCovers(repos []string, repo string, table map[string]string, fence bool) (string, bool) {
	if repo == "" {
		return "", false
	}
	for _, name := range repos {
		canonical, err := projectpolicy.Canonical(gitprov.KindBitbucket, name)
		if err != nil || canonical != repo {
			continue
		}
		if !fence {
			slug, err := task.Slug(gitprov.KindBitbucket, name)
			if err != nil {
				return "", false
			}
			return slug, true
		}
		for slug, held := range table {
			if held == repo {
				return slug, true
			}
		}
		return "", false
	}
	return "", false
}

// proxyIdentity is what the rules are told about the run asking: B1.4's own
// Identity, filled from the verified identity's claims and from the class of
// the job it called from, and from nothing the request carries.
//
// Whether the caller may write at all has two sources and they are not two
// answers: the class of the job, which is what a claim cannot carry (the
// review-only job and a review-mode run of a per-repository job are minted the
// same claims - fpr, no fb - and only the first of the two is read-only), and
// the purpose a run's own claim set states, which is what a profile job cannot
// carry (every profile job's runs claim from one account, so the class of the
// caller says nothing about the run; C-RS, purpose decides whether the run may
// write at all). Reading both here, once, is what keeps the two decisions the
// rules make on them - may this call be made, and may this write's body be
// sent - from disagreeing about which caller they are answering.
//
// claims is the zero scope for a caller whose identity carries none - a build,
// and a run of the release behind - and it then answers nothing here, exactly
// as it answers nothing about the repository (bitbucketProxy).
func proxyIdentity(id Identity, claims identitywire.RunScope) gitproxy.Identity {
	return gitproxy.Identity{
		Run:    id.Run,
		Branch: id.Branch,
		PRs:    id.PRs,
		// The review class is F16's read-only job: it is served a read-only
		// credential on every other route (mintPermissions, D1065), so a
		// write of it here would be reach that set exists to not have. A
		// build is read-only for the same reason and one more of its own
		// (rule 1): its credential is read-only wherever the provider can say
		// so, and here the provider cannot — the token is the
		// installation's, and what keeps a build from writing with it is
		// this line. A build has no branch and no pull request either, so its
		// push is refused on the ref as well; the read-only answer is the one
		// that says why without reading a pack. A review run's is the claims'
		// own answer, for the reason the repository is theirs: it runs on an
		// ordinary profile job, which the class cannot speak for.
		ReadOnly:     buildCall(id) || claims.Purpose.ReadOnly(),
		ContextRepos: contextReadRepos(id, claims),
	}
}

// contextReadRepos is the one place the fcr claim's bare owner/name becomes the
// provider-qualified form the rules compare a request against; any other form
// would match nothing and fail closed without a word. It is empty for every
// caller but a Bitbucket run that may write: a build, a read-only identity (the
// review job, a review-purpose run) and a GitHub claim are served no context
// read, and the rules see an empty list for them (B0, "Callers").
func contextReadRepos(id Identity, claims identitywire.RunScope) []string {
	if buildCall(id) || claims.Purpose.ReadOnly() || claims.Forge != identitywire.ForgeBitbucket {
		return nil
	}
	var out []string
	for _, entry := range claims.ContextRepos {
		if canonical, err := projectpolicy.Canonical(gitprov.KindBitbucket, entry); err == nil {
			out = append(out, canonical)
		}
	}
	return out
}

// chooseBitbucketToken chooses the token one admitted call is served with, and
// answers the value to forward with (T8, D2355).
//
// It is asked only AFTER Decide admitted the call, and with the snapshot the
// decision was made from: the rules decide whether the run may reach the
// repository at all, and the selection only decides which of the deployment's
// tokens serves a call they allowed — so no choice made here can
// widen what a run reaches (D2354). A request the rules refuse never reaches
// this, and the refusal it gets is the rules' own class rather than one of the
// token store's.
//
// The store is the scope's own answer (ForgeReader.Bitbucket, WS16) and NOT a
// field of this route's: an installation's scope answers its configured store,
// or the legacy selector explicitly where it wired none, and a workspace's
// answers the store the workspace's own bundle is served from. A nil store is
// therefore a refusal in BOTH modes and not the legacy entry: the fallback this
// function used to make is what C1 takes away, because a workspace whose store
// answered nil would otherwise be served a token out of the workspace bundle
// that nothing chose (D143, D2355).
func (s *Server) chooseBitbucketToken(ctx context.Context, sel bbtokens.Selector, snap bbtokens.Snapshot, canonical string, write bool) (bbtokens.Name, string, error) {
	if sel == nil {
		return "", "", &bbtokens.Refusal{Class: bbtokens.ClassNoToken}
	}
	choice, err := sel.Select(ctx, snap, canonical, write)
	if err != nil {
		return "", "", err
	}
	// A name the snapshot holds no value for is a name this service cannot
	// forward with. The contract's own rule is that a token has to be in both
	// documents to serve anything (R14), so a store that answered a name the
	// bundle does not hold is refused rather than served — a call with no
	// credential to attach is never made (D143).
	value, ok := snapshotValue(snap, choice.Name)
	if !ok {
		return "", "", &bbtokens.Refusal{Class: bbtokens.ClassNoToken}
	}
	return choice.Name, value, nil
}

// legacySelector is the token store of a service that has none wired: the
// bundle's legacy bitbucket-token entry and nothing else (R3). It is what makes
// the release behind's behaviour this route's default — an installation that
// stored only that key is served exactly as it was, with no step and no record
// — and it answers the contract's no_bitbucket_token class when the bundle
// holds no Bitbucket token at all, which is the one case in which a proxied run
// must be refused rather than served (D143).
//
// It is the INSTALLATION's scope that answers it, explicitly, where the
// configuration wired no store (installationForge.Bitbucket, WS1): the route
// reads nil as a refusal in both modes and makes no fallback of its own, so a
// workspace's nil is never this (C1's own account of the two modes' answers).
//
// It ranks nothing and reads nothing. The legacy record's coverage IS the
// node's bitbucket_token.allow_repos list (R3), and Decide has already held the
// call to it, so a choice made here cannot widen what a run reaches.
type legacySelector struct{}

func (legacySelector) Select(_ context.Context, snap bbtokens.Snapshot, _ string, _ bool) (bbtokens.Choice, error) {
	if _, ok := snapshotValue(snap, bbtokens.LegacyName); !ok {
		return bbtokens.Choice{}, &bbtokens.Refusal{Class: bbtokens.ClassNoToken}
	}
	return bbtokens.Choice{Name: bbtokens.LegacyName}, nil
}

// snapshotValue is the value a snapshot holds for one token: the one path a
// value is read on. A snapshot holding no bundle and a bundle holding no such
// entry answer the same way, so no caller has to tell the two apart.
func snapshotValue(snap bbtokens.Snapshot, name bbtokens.Name) (string, bool) {
	if snap.Bundle == nil {
		return "", false
	}
	return snap.Bundle.Value(name)
}

// proxyWrite reports whether a classified call changes something upstream,
// which is the flag the selection is asked with (T8, D2355): a git push, an
// LFS upload batch, and the three REST writes CheckPRWrite exists for. It is
// gitproxy's own set (its Call.writes, which is unexported) read off the
// classification this route has already made; the advertisement, a fetch, an
// LFS download and the REST reads are reads.
func proxyWrite(req gitproxy.Request) bool {
	if req.Kind == gitproxy.KindPush || (req.LFS == gitproxy.LFSBatch && req.LFSOperation == gitproxy.LFSOperationUpload) {
		return true
	}
	switch req.Call {
	case gitproxy.CallPRCreate, gitproxy.CallPRUpdate, gitproxy.CallPRComment:
		return true
	}
	return false
}

// bundleTokens is the bundle's Bitbucket tokens as one request's snapshot holds
// them (C1's BundleTokens): the legacy entry under its own document key — the
// implicit untyped record R3 reads it as — and the named family beside it.
//
// The legacy key comes first and the family follows in its accessor's own
// order (the keys sorted), so two reads of one document answer the same list
// and a selection cannot move between them. A bundle that holds neither answers
// an empty one rather than nil, so every reader of a snapshot reads the same
// shape.
type bundleTokens struct {
	names  []bbtokens.Name
	values map[bbtokens.Name]string
}

// bundleTokensOf reads one loaded bundle into the snapshot's own shape.
func bundleTokensOf(b *Bundle) bundleTokens {
	bt := bundleTokens{values: map[bbtokens.Name]string{}}
	if entry, ok := b.BitbucketToken(); ok {
		bt.add(bbtokens.Name(entry.Name), entry.Value())
	}
	for _, entry := range b.BitbucketTokens() {
		bt.add(bbtokens.Name(entry.Name), entry.Value())
	}
	return bt
}

func (b *bundleTokens) add(name bbtokens.Name, value string) {
	if _, dup := b.values[name]; dup {
		return
	}
	b.names = append(b.names, name)
	b.values[name] = value
}

// Names are the document keys the bundle holds, in a stable order.
func (b bundleTokens) Names() []bbtokens.Name { return append([]bbtokens.Name(nil), b.names...) }

// Value is the token named, and false when the bundle holds none.
func (b bundleTokens) Value(name bbtokens.Name) (string, bool) {
	value, ok := b.values[name]
	return value, ok
}

// String renders the snapshot's tokens as their document keys, which is what
// makes a rendering of a Snapshot safe.
//
// The redaction has to be here and not on the map's value type: fmt prints a
// map's values structurally through the same rule it prints an unexported
// field by, so a Stringer on the value type would not be reached through `%v`
// of this struct. A Snapshot is handed to every Selector implementation and
// the values it carries are the installation's Bitbucket tokens, so the type
// that holds them is the type that must not render them — the contract's own
// rule that a value is behind a method and "nothing renders it"
// (bbtokens.BundleTokens), which Entry and Bundle keep on this side too.
func (b bundleTokens) String() string {
	names := make([]string, 0, len(b.names))
	for _, n := range b.names {
		names = append(names, string(n))
	}
	return "credsvc.bundleTokens(" + strings.Join(names, ", ") + ")"
}

// GoString is String for `%#v`, which would otherwise print the struct —
// values included.
func (b bundleTokens) GoString() string { return b.String() }

// LogValue is String for slog, so a line that logs a snapshot carries names.
func (b bundleTokens) LogValue() slog.Value { return slog.StringValue(b.String()) }

// bitbucketProxy answers one call of the run's Bitbucket traffic. It is reached
// from ServeHTTP's branch, below the two identities, the pairing and the stop
// switches, and it does there what every other route does: it names the call,
// decides it, reads the credential it forwards with, makes the call, records
// the act, and hands the answer over.
//
// The order below is why each step is where it is:
//
//   - the classification, first, and it is the only reading of the path this
//     service makes (Classify). A path it cannot name is refused here, before
//     the policy or the bundle is read, and a line for it carries the purpose
//     and the credential this route's own pair gives — the class is the
//     classification's and never a byte of what the caller sent.
//   - the push's update request, before the decision and before the policy, for
//     a push only: the rules decide on the refs (G2) and the section has to be
//     read in full before anything is decided about it. It is bounded
//     (maxUpdateRequestBytes), and what was read is kept to be forwarded
//     unchanged after the rules allowed it.
//   - a git-lfs batch's body, in the same place and for the same reason: the
//     operation in it is what tells a download's batch from an upload's, and
//     the rules decide the call on it (ReadLFSBatch, R4). It is bounded
//     (maxLFSBatchBodyBytes) and forwarded unchanged once allowed, so the
//     operation bitbucket.org acts on is the one the rules read.
//   - the project's published block, and then the decision. Both the repository
//     the call names and whether this installation proxies it at all are the
//     block's answer (G3, G9), so nothing is decided before it is read.
//   - the pull-request facts, for a write only: the service reads the pull
//     request with the token this request is served with and decides on what
//     the API answered (G12). A write whose facts cannot be read is refused
//     rather than allowed.
//   - the bundle and the one snapshot of it and the policy the request is
//     decided and served from, and then the token this request is served with,
//     failing closed (D143, T8): a proxied run has no token of its own, so a
//     selection that answers none is a refusal and never a call forwarded
//     without one.
//   - the upstream call, rebuilt from the classified parts (G13).
//   - the audit line, written before the answer is handed over: an act this
//     service will not record is not made (C1.13, D143), and what "not made"
//     means here is that the answer reaches nobody — the upstream's bytes are
//     dropped rather than relayed.
//
// buildProxy serves one Bitbucket call of a project's BUILD identity (B1, rule
// 9): the data plane of the pairing the build route's grant recorded, and the
// second of the two routes of this service a build reaches (ServeHTTP's branch
// ahead of the shared parse is what sends a call here).
//
// It is this route's admission with the shared parse taken out of it, and what
// stands where the run identity stands is the pairing:
//
//   - the caller proves itself with the build identity's own ID token
//     (VerifyBuildCaller, the contract's own answer to "what does a build's git
//     present": the grant is not a secret, and the token reaches the generated
//     clone step alone). It is the same class list the build route admits, so
//     what a build's git holds buys nothing on any other route of this service;
//   - the build id the call names (HeaderBuild) is held to the shape a build id
//     has, because it is the second half of the key the pairing is stored under
//     and a key is a path (B1's own buildIDRE, the one the grant route checks
//     its request against);
//   - the pairing is read for that identity and that id, and a pairing that is
//     absent, ended or unreadable refuses the call: a build with no live pairing
//     reaches no forge, which is what a grant that could not be recorded leaves
//     it with, and what a build that outlived its credential gets;
//   - and the repositories the pairing holds are the fence around everything
//     that follows (pairingCovers, inside bitbucketProxy, and gitproxy.Decide
//     after it): the repository the call names must be one of them, and the
//     class the call is served as is read-only.
//
// The run identity headers are refused BY NAME, as the build route refuses them:
// a build holds no run identity, so a call presenting one is a call of a shape
// this route does not have. The order is the build route's own — the headers
// before the call's own fields — and the refusals before the pairing is read are
// the ones a verified caller is answered without the service having read
// anything of its own.
func (s *Server) buildProxy(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	tok, err := bearerFromHTTP(r)
	if err != nil {
		// No line: the call is refused before its caller was verified, which is
		// the one refusal of this route with nothing to name.
		s.refuse(w, StatusUnverified, ErrorUnverifiedJobIdentity, err.Error())
		return
	}
	caller, err := s.cfg.Auth.VerifyBuildCaller(ctx, tok)
	if err != nil {
		// The class's own refusal, answered the way the build route answers it:
		// a typed refusal and no line, because nothing is verified yet.
		s.refuseVerifier(w, err)
		return
	}
	id := Identity{JobAccount: caller, BuildID: r.Header.Get(HeaderBuild)}
	if r.Header.Get(HeaderRunIdentity) != "" {
		s.refuseBuildProxy(ctx, w, id, refusalBuildRunIdentity, StatusUnverified, ErrorUnverifiedRunIdentity,
			"this route takes no run identity: it serves the git of a project's build, which holds none, and a caller presenting a run is a call of a shape it does not have", nil)
		return
	}
	if r.Header.Get(HeaderRunJob) != "" {
		s.refuseBuildProxy(ctx, w, id, refusalBuildRunIdentity, StatusUnverified, ErrorUnverifiedRunIdentity,
			"this route takes no run identity: it serves the git of a project's build, which holds none, and a caller naming a job is a call of a shape it does not have", nil)
		return
	}
	if !buildIDRE.MatchString(id.BuildID) {
		s.refuseBuildProxy(ctx, w, id, refusalBuildID, StatusRequestRefused, ErrorRequestRefused,
			requestRefused+"the call names no build id of the shape a build has, and the repositories a build may reach are recorded under the build id that asked for them", nil)
		return
	}
	// The operator's stop switches, read here as every other route of this
	// service reads them and at the build route's own point: after the call's
	// shape is settled and before anything this service holds is read (there the
	// policy, here the pairing). A build's git is traffic this service forwards
	// with the installation's own Bitbucket token, so a stopped service forwards
	// none of it — not even for a build holding a live pairing, which is the
	// state a switch turned on after a grant leaves it in.
	//
	// The scope is the global one, which is the build route's: a build names no
	// repository of its own, and the repository this call is about is the
	// pairing's answer, read after this.
	on, which, err := s.cfg.Kills.Stop(ctx, "")
	if err != nil {
		// An unreadable switch is not an off switch (budget's own rule), so the
		// call is refused rather than served. The cause reaches the service's own
		// log line and nothing else.
		s.refuseBuildProxy(ctx, w, id, refusalBuildStopped, StatusUnavailable, ErrorStateUnavailable,
			"the operator's stop switches could not be read", err)
		return
	}
	if on {
		s.refuseBuildProxy(ctx, w, id, refusalBuildStopped, StatusUnavailable, ErrorStateUnavailable,
			"the credentials service is stopped by the "+which+" kill switch", nil)
		return
	}
	if s.cfg.BuildPairs == nil {
		s.refuseBuildProxy(ctx, w, id, refusalBuildPairing, StatusUnavailable, ErrorStateUnavailable,
			"this installation's credentials service cannot read the pairing a build's grant records", nil)
		return
	}
	pair, found, err := s.cfg.BuildPairs.BuildPair(ctx, caller, id.BuildID)
	if err != nil {
		// The cause reaches the service's own log line and nothing else: an
		// unreadable record is not the caller's refusal, and nothing is served
		// out of a pairing this service could not read.
		s.refuseBuildProxy(ctx, w, id, refusalBuildPairing, StatusUnavailable, ErrorStateUnavailable,
			"the build's pairing could not be read, so this service does not know what this build's git may reach", err)
		return
	}
	if !found {
		s.refuseBuildProxy(ctx, w, id, refusalBuildPairing, StatusRequestRefused, ErrorRequestRefused,
			requestRefused+"no pairing is recorded for this build: a build's git reaches what the credential it asked for recorded, and this build is paired by none", nil)
		return
	}
	if !pair.Live(s.now()) {
		s.refuseBuildProxy(ctx, w, id, refusalBuildPairing, StatusRequestRefused, ErrorRequestRefused,
			requestRefused+"the build's pairing has ended: a build's credential is short-lived, and a build that needs it longer asks for another", nil)
		return
	}
	// The pairing is what the call is served against, and the story of where the
	// repository comes from ends here: the binding inside bitbucketProxy holds
	// the request to these repositories and to no other.
	id.BuildRepositories = pair.Repositories
	s.bitbucketProxy(ctx, w, r, id, "")
}

// refuseBuildProxy answers one refusal the build half takes before the call was
// classified, and records it in the form this route uses for every refusal: the
// class on the service's own log line (logProxyRefusal) and the build route's
// own audited line (refuseBuild), because a verified caller's refusal that wrote
// no line would be a call this service answered without saying so.
//
// The purpose is the one a build's unclassifiable call carries
// (PurposeBuildProxy) and the credential is empty: no kind was named, so no
// credential's name can be either — the two travel together on a line, and a
// credential is not something a call gets to name for itself.
func (s *Server) refuseBuildProxy(ctx context.Context, w http.ResponseWriter, id Identity, class string, status int, typ, message string, cause error) {
	s.logProxyRefusal(id, PurposeBuildProxy, class, cause)
	s.refuseBuild(ctx, w, id.JobAccount, PurposeBuildProxy, "", status, typ, message)
}

func (s *Server) bitbucketProxy(ctx context.Context, w http.ResponseWriter, r *http.Request, id Identity, canonical string) {
	// The three things this route reads that are per CALLER come from the scope
	// (C1, WS16) and never from the configuration: the policy the rules decide
	// against, the token store the request is served from, and the coverage a
	// repository has to be in. The table the pairing used is the scope's too
	// (ServeHTTP's own read, and pairingCovers below for a build). So one
	// deployment's code serves an installation's run, whose scope answers the
	// project's policy, the installation's store and the installation's own
	// table, and a workspace's run, whose scope answers the MEMBER's policy, the
	// workspace's store and the workspace owner's coverage (D2978, D2979, R5).
	sc := scopeOfCall(ctx, s)
	req, err := classifyProxy(r)
	if err != nil {
		reason := gitproxy.ReasonCallNotAllowed
		var refusal *gitproxy.Refusal
		if errors.As(err, &refusal) {
			reason = refusal.Reason
		}
		// The line names neither a purpose nor a credential, and that is
		// routeAct's own rule for this route written out: which of the two
		// purposes the call asked for — git or the Bitbucket API — is the
		// classification's answer, and a call that never classified is one the
		// service cannot say the kind of. Naming one of the two would record a
		// fact this service does not have (an unclassifiable REST path logged
		// as a git call is exactly that), and the credential's name cannot
		// travel without it: the audit's own rule holds the two together, and
		// the credential of this route is the bundle's token — which is the
		// same token whichever way the call would have gone, so nothing an
		// operator needs is lost. What the line does carry is the CLASS, which
		// is the one thing known about a path that could not be named.
		//
		// The operator's own line is written here as it is for every other
		// refusal of this route, and for these refusals it is the only line
		// there is: merge and /2.0/workspaces are refused by the classification
		// itself, so no later step of the route ever sees them and no other
		// line names their class. It carries no cause, because the class IS
		// the cause's whole content here (the refusal's error is the rule's
		// name and nothing else).
		//
		// The empty purpose is the RUN half's answer, and a build's is
		// different for a reason of its own: a run's line has the run and the
		// job to name, while a build's has a verified CALLER and no job at all
		// — and a line naming one without the other is admitted only for a
		// purpose that carries no job (callerWithoutJobPurpose), which the
		// empty purpose does not. So a build's unclassifiable call is recorded
		// under the purpose that says what it was rather than under a kind the
		// classification never answered (PurposeBuildProxy).
		linePurpose := ""
		if buildCall(id) {
			linePurpose = PurposeBuildProxy
		}
		s.logProxyRefusal(id, linePurpose, reason, nil)
		s.refuseCall(ctx, w, id, linePurpose, "", "", StatusRequestRefused, ErrorRequestRefused, requestRefused+reason)
		return
	}
	purpose, credential := gitproxyAct(req.Kind)
	// The run's own claim set, read once and used twice: for the repository the
	// call is served for, and for what the rules are told about the caller
	// (proxyIdentity). A second read of the source could answer differently.
	var claimed identitywire.RunScope
	if buildCall(id) {
		purpose, credential = buildGitproxyAct(req.Kind)
		// A build's own binding (B1, rule 9), in the one place the run's is
		// made and standing where the job account's repository stands for a
		// per-repository caller: the repository this call names must be one the
		// pairing recorded for this build id. A call that names none — a REST
		// call outside a repository, GET /user included — is refused here for
		// the same reason and not admitted as a run's is: a run's identity may
		// ask who the token is, and a build's pairing is a fence around
		// repositories, so a call about none of them is about something this
		// build was never paired for. The class is the rules' own
		// (gitproxy.ReasonOtherRepository), which is what Decide answers the
		// same request with for a run.
		slug, paired := pairingCovers(id.BuildRepositories, req.Repo, sc.Repos(), reposAreAFence(sc))
		if !paired {
			s.refuseProxy(ctx, w, id, purpose, credential, gitproxy.ReasonOtherRepository)
			return
		}
		// The repository a build's line names is the INSTALLATION's key for the
		// repository this call was served for, which is the one spelling an
		// audit line carries (checked) and the one every other line of this
		// log is grepped by. A build's identity has no slug claim and no run
		// for one to come from, so the admission fills it here.
		id.Slug = slug
		// The repository the call is served for is then the pairing's own
		// answer for it, and Decide still holds the request to it and to the
		// published block below (G3, G9): a build widens nothing here.
		canonical = req.Repo
	} else {
		// A RUN's call is scoped by the run's own claim set (RS2b, D3601, F5):
		// the repository C-RS's `repo` claim names, read through the run-scope
		// source every side of that contract is written against and resolved
		// through this deployment's own table, and never the calling job
		// account's pairing. The pairing is what a job of the release behind
		// has — its launcher minted no claims — so a caller whose identity
		// carries none keeps it, which is the same repository this makes of a
		// claim set and is why nothing about today's jobs changes.
		//
		// The source is C-RS's stub until I-RS wires the real one, and what the
		// stub answers is the zero scope: nothing is served by these claims
		// while they do not travel, and no reading of a half-written one
		// switches this route half way. A claim set THIS deployment cannot
		// resolve is refused and never fallen back to the pairing: the run's
		// identity names a repository no route of this deployment serves, and
		// the class is the rules' own for a repository the run does not reach.
		claims := runScopeSource.RunScope(id)
		if claims.Validate() == nil {
			claimed = claims
			canonicalRepo, ok := claimedRepository(sc, claims)
			if !ok {
				s.refuseProxy(ctx, w, id, purpose, credential, gitproxy.ReasonOtherRepository)
				return
			}
			canonical = canonicalRepo
			// The repository this route's own lines name is the run's own, and
			// the claims have just answered it: a line written under the
			// pairing's name while the call was served for the claims'
			// repository would report a repository this service never touched
			// (C1.13).
			id.Slug = claims.Repo
		}
	}
	// A request naming one of the run's context repositories is served for it,
	// not for the run's own: admission, coverage, the token and every audit
	// line below name it (B0). Decide still gets the run's own repository, and
	// the list it reads is the one proxyIdentity filled.
	pid := proxyIdentity(id, claimed)
	served := canonical
	if req.Repo != "" && req.Repo != canonical && slices.Contains(pid.ContextRepos, req.Repo) {
		slug, err := task.Slug(gitprov.KindBitbucket, strings.TrimPrefix(req.Repo, gitprov.KindBitbucket+"/"))
		if err != nil {
			s.refuseProxy(ctx, w, id, purpose, credential, gitproxy.ReasonOtherRepository)
			return
		}
		served = req.Repo
		id.Slug = slug
	}

	// A push's update request, read in front of the pack and bounded (B1.3):
	// everything the rules decide on is in it, and what was read is forwarded
	// byte for byte if the rules allow the push. git's flush-only probe (the
	// request an http.postBuffer push opens with) is an empty list and is
	// forwarded as the no-op it is.
	var pushHead []byte
	if req.Kind == gitproxy.KindPush {
		// Every value of the header and not its first (Header.Get): the header
		// is a list, a caller may send it more than once, and forwardHeaders
		// copies all of them — so a push that spelled "identity" and then
		// "gzip" would pass a Get, be read here as pkt-lines, and reach
		// bitbucket.org compressed. The header itself is left alone: a fetch
		// legitimately arrives encoded and is forwarded unparsed.
		if !identityEncoded(r.Header.Values("Content-Encoding")) {
			s.refuseProxy(ctx, w, id, purpose, credential, refusalEncodedBody)
			return
		}
		updates, consumed, err := gitproxy.ReadUpdateRequest(r.Body, maxUpdateRequestBytes)
		if err != nil {
			// One class for every way the section can be unreadable: the cause
			// is the operator's (the service's own log line carries it) and the
			// caller's answer is the class, which is never a byte of what it
			// sent.
			s.refuseProxyReason(ctx, w, id, purpose, credential, gitproxy.ReasonPushUnread, err)
			return
		}
		req.Updates = updates
		req.UpdatesRead = true
		pushHead = consumed
	}

	// A git-lfs batch call's operation, read in front of the decision and
	// before any credential is chosen: git-lfs's path does not say whether this
	// POST is a download's batch or an upload's, and the rules decide the call
	// on the operation its body named (R4, ReadLFSBatch). The body read is what
	// is forwarded once the rules have allowed it, so nothing of it is rewritten
	// on the way out.
	lfsBody, ok := s.readProxyBatch(ctx, w, r, id, purpose, credential, &req)
	if !ok {
		return
	}

	shared, found, err := sc.Policy().Shared(ctx)
	if err != nil || !found {
		s.refuseUnavailable(ctx, w, id, purpose, credential, "the project's policy could not be read")
		return
	}
	// The project's own admission of this repository, re-checked per call on the
	// SAME snapshot the rules below are decided from (R3, D3740, D3741): a
	// repository removed from the shared policy's allow_repos stops being served
	// on the next call, for a run and for a build's pairing alike. Until now this
	// route checked neither: the table (a run's pairing, a build's own binding)
	// and the published node's own bitbucket_token.allow_repos were the whole
	// gate, and the member's own policy was read for its token and never for its
	// admission (F9). The two fences a workspace call passes below are read here
	// and not instead of this one; an error above is the policy read's, and a
	// fault here would be the same read, so nothing unreadable reaches this
	// point.
	admitted, err := s.admits(ctx, shared, shared.AllowRepos, canonical)
	if admitted {
		admitted, err = s.admits(ctx, shared, shared.AllowRepos, served)
	}
	if err != nil {
		s.refuseUnavailable(ctx, w, id, purpose, credential, unreadProject)
		return
	}
	if !admitted {
		s.refuseProxyRepository(ctx, w, id, purpose, credential, gitproxy.ReasonNotAdmitted, req.Repo, canonical)
		return
	}
	// The two fences a call under a workspace has to pass beside the rules, and
	// the one place either is read: the workspace owner's coverage of this
	// repository and, below, the member's own admission of it (R5, D1298,
	// D2978). The coverage is asked BESIDE the member's policy and never instead
	// of it — the two are different fences and a call has to pass both — so a
	// repository the member's administrator admitted and the workspace owner did
	// not declare is refused here with the class that names the fix (R19), and
	// one the owner declared and the member did not admit is refused by the
	// rules below.
	//
	// For an installation it decides nothing and is not a second rule: the
	// canonical repository it asks about came out of the same table the
	// installation's forge reader answers the coverage from (ServeHTTP's
	// pairing, and the build's own binding above), so the answer is true for
	// every call that reaches this point — which is what "an installation's
	// behaviour is unchanged" means here. An error is a refusal and never a
	// repository nothing covers: a coverage this deployment could not read is
	// one it cannot serve a call out of (C1's ForgeReader).
	covered, err := sc.Forge().Covers(ctx, served)
	if err != nil {
		s.refuseUnavailable(ctx, w, id, purpose, credential, "the coverage of this deployment's forge credential could not be read")
		return
	}
	if !covered {
		s.refuseProxyCoverage(ctx, w, id, purpose, credential)
		return
	}
	// The binding, and the one place it is made (G3, G21). canonical is the
	// repository this call is served for, and Decide holds the request to it:
	// the classified repository must be that one and no other. It is the job
	// account's own repository for a per-repository caller, and the pairing's
	// answer — the run identity's repository, resolved through the
	// installation's table and admitted by the calling job's profile — for a
	// review caller and for a shared project job's caller, whose account names
	// no repository of its own. Decide's two other gates are the published
	// block's and are read here rather than in the pairing because they are
	// the same question for both classes: the repository must be one the
	// node's allow_repos covers, and the node must proxy at all (G9). A shared
	// caller is why the comparison belongs to Decide and not to the job
	// account: what this route forwards reaches the whole workspace, so the
	// repository a call is served for is fixed before the rules see it and is
	// never widened by anything the request names.
	verdict, err := gitproxy.DecideIn(ctx, serviceProjects{s, shared}, shared.BitbucketProjectPins, req, pid, canonical, shared.BitbucketToken)
	if err != nil {
		s.refuseUnavailable(ctx, w, id, purpose, credential, unreadProject)
		return
	}
	if !verdict.Allow {
		s.refuseProxyRepository(ctx, w, id, purpose, credential, verdict.Reason, req.Repo, canonical)
		return
	}

	// The body a write is checked on and then forwarded. A git push's is the
	// section already read plus whatever follows it — the pack, streamed and
	// never held. A git-lfs batch's is the whole document the operation was
	// read out of, which is short and already in hand. A REST GET has none, and
	// the REST writes' bodies are short JSON documents, read whole because the
	// rules read them (CheckPRWrite).
	var (
		body          io.Reader
		contentLength = int64(-1)
		prBody        []byte
	)
	switch {
	case req.Kind == gitproxy.KindPush:
		body = io.MultiReader(bytes.NewReader(pushHead), r.Body)
		contentLength = r.ContentLength
	case req.LFS == gitproxy.LFSBatch:
		// The body was read to decide the call (ReadLFSBatch) and is forwarded
		// as the very bytes it was read as: the operation is the only part of
		// it this route looked at, and no byte of it is rewritten.
		body = bytes.NewReader(lfsBody)
		contentLength = int64(len(lfsBody))
	case req.Call == gitproxy.CallPRCreate, req.Call == gitproxy.CallPRUpdate, req.Call == gitproxy.CallPRComment:
		raw, err := readBoundedBody(r.Body, maxPRWriteBodyBytes)
		if err != nil {
			s.refuseProxy(ctx, w, id, purpose, credential, gitproxy.ReasonBodyMalformed)
			return
		}
		body = bytes.NewReader(raw)
		contentLength = int64(len(raw))
		prBody = raw
	default:
		// Every other call that arrived with a body carries it unread, and the
		// one that matters is a fetch's second call: the POST whose body is the
		// run's wants and whose answer is the pack. Refs are read in front of a
		// PUSH alone (G2), so these bytes are git's own negotiation and this
		// route neither parses nor re-encodes them — dropping them would fetch
		// nothing back and would fail every proxied run. r.ContentLength is the
		// standard signal of "this request carried a body" (0 means none, and
		// -1 means the length was not known).
		if r.ContentLength != 0 {
			body = r.Body
			contentLength = r.ContentLength
		}
	}

	// The bundle, read before the decision can be acted on: the token this
	// route forwards with is the only credential it has, and a proxied run
	// holds none of its own. A bundle that cannot be read is a refusal and
	// never a call forwarded without one.
	b, err := s.cfg.Bundles.Load(ctx)
	if err != nil {
		s.refuseUnavailable(ctx, w, id, purpose, credential, BundleRefusal(err))
		return
	}

	// The one snapshot this request is decided and served from (C1's
	// Snapshot): the policy Decide just read, and the bundle. One read of each
	// is the whole of it, so the token chosen below cannot be chosen under a
	// policy other than the one that admitted the call and a policy published
	// between two reads of this request is never half-applied.
	snap := bbtokens.Snapshot{Policy: shared, Bundle: bundleTokensOf(b)}
	name, token, err := s.chooseBitbucketToken(ctx, sc.Forge().Bitbucket(), snap, served, proxyWrite(req))
	if err != nil {
		var refusal *bbtokens.Refusal
		if errors.As(err, &refusal) {
			// The contract's class is the refusal (C1): it names the repository
			// it is about and never a token, and the caller is told the class
			// alone — the refusal's own sentence, which names the repository, is
			// what the operator's line carries as the cause.
			//
			// A hold is the one class that is answered with a status of its own:
			// a token held with no usable alternative leaves a caller that may
			// make the call again once one comes back, and R14 answers it HTTP
			// 429 with Retry-After rather than with the 400 every other refusal
			// of this route is.
			if refusal.Class == bbtokens.ClassThrottled {
				s.refuseThrottled(ctx, w, id, purpose, credential, snap, refusal)
				return
			}
			s.refuseProxyReason(ctx, w, id, purpose, credential, string(refusal.Class), refusal)
			return
		}
		// A store that could not answer is not the caller's refusal: nothing
		// was chosen, so nothing may be forwarded.
		s.refuseUnavailable(ctx, w, id, purpose, credential, "the Bitbucket token could not be chosen")
		return
	}
	credential = string(name)

	// A pull-request write is decided on facts this service read for itself
	// (G12). The read is made here rather than in the rules because it needs
	// the token, and it is made with the same rebuilt URL and the same client
	// the write itself will use — and with the token THIS request was served
	// with, so the facts a write is judged on are read with the credential that
	// will make it.
	if req.Kind == gitproxy.KindREST {
		switch req.Call {
		case gitproxy.CallPRCreate, gitproxy.CallPRUpdate, gitproxy.CallPRComment:
			pr, err := s.prFacts(ctx, req, token)
			if err != nil {
				// The pull request could not be read: a write whose facts are
				// unknown is refused rather than checked against nothing.
				s.refuseUnavailable(ctx, w, id, purpose, credential, "the pull request a write names could not be read")
				return
			}
			if verdict := gitproxy.CheckPRWrite(pr, prBody, proxyIdentity(id, claimed), canonical); !verdict.Allow {
				s.refuseProxy(ctx, w, id, purpose, credential, verdict.Reason)
				return
			}
		}
	}
	s.forwardBitbucket(ctx, w, r, req, id, purpose, snap, name, token, served, body, contentLength)
}

// readProxyBatch reads a git-lfs batch call's operation and ref into req and
// returns the bytes it read, which are what is forwarded. For any other call it
// reads nothing. When it answers false the call has been refused.
func (s *Server) readProxyBatch(ctx context.Context, w http.ResponseWriter, r *http.Request, id Identity, purpose, credential string, req *gitproxy.Request) ([]byte, bool) {
	if req.LFS != gitproxy.LFSBatch {
		return nil, true
	}
	// The operation is read out of the body, so it must be the bytes
	// bitbucket.org reads: an encoded body is refused as a push's is.
	if !identityEncoded(r.Header.Values("Content-Encoding")) {
		s.refuseProxy(ctx, w, id, purpose, credential, refusalEncodedBody)
		return nil, false
	}
	operation, consumed, err := gitproxy.ReadLFSBatch(r.Body, maxLFSBatchBodyBytes)
	if err != nil {
		// One class for every way the body can be unreadable: the cause is in
		// the service's own log line and the caller learns no byte of it.
		s.refuseProxyReason(ctx, w, id, purpose, credential, gitproxy.ReasonCallNotAllowed, err)
		return nil, false
	}
	req.LFSOperation = operation
	req.LFSRef = gitproxy.LFSBatchRef(consumed)
	return consumed, true
}

// classifyProxy reads one call of the proxy route: the path is the caller's
// escaped path with the route's own prefix removed, and the query is the query
// the caller sent. Both go to internal/gitproxy's Classify, which is the only
// reading of a path this service makes (B1.4).
//
// A path that does not begin with the prefix is refused rather than classified:
// this route is reached only for a prefix path (ServeHTTP's gate), and a
// function that guessed at a path it was not given would be a second gate.
func classifyProxy(r *http.Request) (gitproxy.Request, error) {
	rest, ok := strings.CutPrefix(r.URL.EscapedPath(), BitbucketProxyPrefix)
	if !ok {
		return gitproxy.Request{}, &gitproxy.Refusal{Reason: gitproxy.ReasonPathMalformed}
	}
	return gitproxy.Classify(r.Method, "/"+rest, r.URL.Query())
}

// identityEncoded reports whether every encoding a request named is identity:
// the body may be read as pkt-lines only when nothing compressed it, and
// Content-Encoding is a comma-separated list that may arrive as one value or as
// several. A header that names nothing (no value, or an empty one) names no
// encoding and so leaves the body as it is.
func identityEncoded(values []string) bool {
	for _, value := range values {
		for _, enc := range strings.Split(value, ",") {
			if enc = strings.TrimSpace(enc); enc != "" && !strings.EqualFold(enc, "identity") {
				return false
			}
		}
	}
	return true
}

// readBoundedBody reads a body this route holds whole (a pull-request write),
// refusing one over the bound rather than clipping it: a body the rules did not
// see in full is a body no rule may decide on.
func readBoundedBody(r io.Reader, max int) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, int64(max)+1))
	if err != nil {
		return nil, errors.New("credsvc: the call's body could not be read")
	}
	if len(body) > max {
		return nil, fmt.Errorf("credsvc: the call's body is larger than the %d bytes this route accepts", max)
	}
	return body, nil
}

// prFactsAnswer is the part of Bitbucket's pull-request document this route
// reads: the source repository and branch a write is bound to, and the
// destination branch no write may move (G12, gitproxy.PRFacts).
//
// A field the API does not send is empty, and an empty source repository or
// branch matches nothing in CheckPRWrite: the pull request is then no run's, so
// the write is refused rather than allowed on a fact nobody read.
type prFactsAnswer struct {
	Source struct {
		Branch     struct{ Name string } `json:"branch"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
	} `json:"source"`
	Destination struct {
		Branch struct{ Name string } `json:"branch"`
	} `json:"destination"`
}

// prFacts is what the rules are told about the pull request a write names.
//
// A create names a pull request that does not exist yet, so there is nothing
// to read and the facts are PRFacts' zero value beside the call's own name:
// the source a create names is checked in its own body (checkPRCreate), and a
// read of "pull requests/0" would be a read of a pull request the run is not
// making — an answer the API gives as a 404, which this route would turn into a
// refusal of every create.
func (s *Server) prFacts(ctx context.Context, req gitproxy.Request, token string) (gitproxy.PRFacts, error) {
	if req.Call == gitproxy.CallPRCreate {
		return gitproxy.PRFacts{Call: req.Call}, nil
	}
	facts, err := s.readPRFacts(ctx, req, token)
	if err != nil {
		return gitproxy.PRFacts{}, err
	}
	facts.Call = req.Call
	return facts, nil
}

// readPRFacts reads the pull request a write names, with the bundle's token,
// and returns the facts the rules decide on. The URL is rebuilt from the
// classified parts (G13) — the same repository and number the write itself
// names — and the answer is read bounded and decoded loosely: it is
// bitbucket.org's own document, whose unknown fields are its business, and the
// four fields this route reads are the four the rules ask about.
//
// A status other than 200 is a read that did not happen: a pull request this
// service cannot see is one it cannot decide a write on.
func (s *Server) readPRFacts(ctx context.Context, req gitproxy.Request, token string) (gitproxy.PRFacts, error) {
	target, err := upstreamURL(gitproxy.Request{Kind: gitproxy.KindREST, Repo: req.Repo, Call: gitproxy.CallPRRead, PR: req.PR})
	if err != nil {
		return gitproxy.PRFacts{}, err
	}
	up, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return gitproxy.PRFacts{}, errors.New("credsvc: the pull-request read could not be built")
	}
	up.Header.Set("Authorization", "Bearer "+token)
	up.Header.Set("Accept", "application/json")
	resp, err := s.bitbucketClient().Do(up)
	if err != nil {
		return gitproxy.PRFacts{}, errors.New("credsvc: bitbucket.org could not be reached")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return gitproxy.PRFacts{}, fmt.Errorf("credsvc: bitbucket.org answered %d for the pull request", resp.StatusCode)
	}
	raw, err := readBoundedBody(resp.Body, maxPRFactsBytes)
	if err != nil {
		return gitproxy.PRFacts{}, err
	}
	var ans prFactsAnswer
	if err := json.Unmarshal(raw, &ans); err != nil {
		return gitproxy.PRFacts{}, errors.New("credsvc: bitbucket.org's pull-request answer is not JSON")
	}
	return gitproxy.PRFacts{
		Number:       req.PR,
		SourceRepo:   ans.Source.Repository.FullName,
		SourceBranch: ans.Source.Branch.Name,
		Destination:  ans.Destination.Branch.Name,
	}, nil
}

// forwardBitbucket makes the upstream call, records the act and streams the
// answer back. It is the last step of the route, and the only one that talks to
// bitbucket.org.
//
// The order is the point of it:
//
//   - the upstream request is built from the classified parts (upstreamURL) and
//     carries the token this request was served with and nothing of the
//     caller's own credentials: the Authorization header is set here and the
//     caller's is dropped (dropRequestHeaders), so the job's Google ID token
//     and this contract's headers never leave the process. Every line this
//     function writes — the act's and each refusal's — names that same token's
//     document key (R9), since it is the credential the call carried when it
//     was made or failed.
//   - the upstream is called before the line is written, because a call that
//     never reached bitbucket.org is a REFUSAL and not an act: it is answered
//     as state_unavailable and its line says so.
//   - the line is written before the answer is handed over (D143). A line that
//     cannot be written drops the answer: the upstream's bytes are closed and
//     never relayed, and the caller gets the refusal instead.
//   - the answer is streamed, never held. Its headers are copied through
//     copyAnswerHeaders' rule — the hop-by-hop ones and Set-Cookie dropped, and
//     the token redacted out of whatever is left, so an upstream that echoed it
//     back cannot have it echoed on.
func (s *Server) forwardBitbucket(ctx context.Context, w http.ResponseWriter, r *http.Request, req gitproxy.Request, id Identity, purpose string, snap bbtokens.Snapshot, name bbtokens.Name, token, canonical string, body io.Reader, contentLength int64) {
	// The credential every line of this function names: the DOCUMENT KEY of the
	// token the request was served with (R9) and never its value.
	credential := string(name)
	target, err := upstreamURL(req)
	if err != nil {
		s.refuseUnavailable(ctx, w, id, purpose, credential, "the Bitbucket call could not be addressed")
		return
	}
	up, err := http.NewRequestWithContext(ctx, r.Method, target, body)
	if err != nil {
		s.refuseUnavailable(ctx, w, id, purpose, credential, "the Bitbucket call could not be built")
		return
	}
	up.Header = forwardHeaders(r.Header)
	if req.Kind == gitproxy.KindREST {
		up.Header.Set("Authorization", "Bearer "+token)
	} else {
		up.SetBasicAuth(bitbucket.GitUsername, token)
	}
	if body != nil {
		// A body with no length the caller named (a chunked push) keeps the
		// unknown length it has: the transport streams it chunked rather than
		// holding it to find out. A call with no body at all (every GET, and
		// the two POSTs of git's advertisement and push that are decided before
		// a byte is read) keeps the zero ContentLength NewRequest gave it — a
		// negative length on a bodyless request is a length with no body, which
		// the transport refuses rather than sends.
		up.ContentLength = contentLength
	}
	resp, err := s.bitbucketClient().Do(up)
	if err != nil {
		s.refuseUnavailable(ctx, w, id, purpose, credential, "bitbucket.org could not be reached")
		return
	}
	defer resp.Body.Close()
	stripRedirect(resp)
	// The reaction this answer earns is taken BEFORE the line and applied after
	// it: the line is what records it (R14), and a mark a line could not record
	// is not written (D143, the model probe's own order — probe.go).
	react := s.reactToBitbucket(ctx, resp, req, snap, name, canonical, token)
	if err := s.auditCall(ctx, id, purpose, credential, "", react.status); err != nil {
		// The act this line records is the forwarding of the call, and an act
		// this service cannot record is not made (D143): the answer is dropped
		// rather than relayed.
		//
		// The refusal that follows is refused through refuseCall like every
		// other refusal on this route, so the refusal itself is audited too
		// (the model path's rule, cascade.go): the act that could not be
		// recorded is the call, and a failure to write one line is no reason to
		// leave the line the operator DOES need — the call that got no answer —
		// unwritten.
		s.log.Error("credsvc: a proxied Bitbucket call could not be audited", "error", err)
		s.refuseCall(ctx, w, id, purpose, credential, "", StatusUnavailable, ErrorStateUnavailable, proxyUnaudited)
		return
	}
	s.applyBitbucketReaction(ctx, react, id, purpose, name, canonical)
	copyAnswerHeaders(w.Header(), resp.Header, token)
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
	s.countBitbucketRequest(ctx, name)
}

// reactions is what this route takes the reactions of a proxied call through:
// the two side handles the contract defines beside the selection (C1) — the
// status store a token's mark is read and written in, and the resolver whose
// cached project match can be dropped (R2, R4). Neither is on Selector, and
// deliberately: a selection answers which token serves one call, and a route
// that reacted through the selection it made would be asking the store a
// question it does not answer.
type reactions interface {
	bbtokens.ProjectResolver
	bbtokens.StatusStore
}

// reactionStore answers the store this route's reactions are taken through, and
// false for a service that has none.
//
// The store is the scope's own token store (ForgeReader.Bitbucket, WS16) — the
// same value the selection was made through — and asking it for the two side
// handles is the seam this route takes its reactions through without a Config
// field of its own: a field would be a second place a deployment wires a store
// into, and the two could then disagree about which tokens exist, which is the
// one thing a reaction must not do. It is read from the scope rather than from
// the configuration because a workspace's reactions are the workspace's store's:
// a member's run must mark, hold and evict in the store its own requests are
// served from and in no other (C1, R2, R4).
//
// false is the state of a service whose store answers neither handle: the
// legacy single-token installation, whose scope answers legacySelector (which
// is a Selector and nothing else), or a deployment that wired none. Such a
// service reacts to nothing — what it answers is what it answered before this
// seam existed, passed through with its status, and each request still writes
// its own one line.
func (s *Server) reactionStore(ctx context.Context) (reactions, bool) {
	r, ok := scopeOfCall(ctx, s).Forge().Bitbucket().(reactions)
	return r, ok
}

// bitbucketReaction is what one upstream answer earns: the status the request's
// own audit line carries, and the one thing to do about the answer.
//
// It is a value rather than an immediate write because the LINE comes first
// (D143): what is decided from an answer and what is done about it are separated
// by the request's single audit line, and nothing else.
type bitbucketReaction struct {
	// status is what the request's audit line records, in the vocabulary that
	// file's ValidStatus holds: StatusOK for an answer nothing had to be done
	// about, ReasonBroken for a token a read of a repository it covers confirmed
	// dead, and ReasonExhausted for a token Bitbucket held (D2356). The pair is
	// probeStatus's own (probe.go), and for the same reason: a line whose
	// credential was not the one that served the call says what the reaction
	// left, and both are reasons the credential did not serve it.
	status string
	// mark is the status to write for the token this request was served with,
	// and nil when nothing is marked. The facts beside the state — the identity
	// the add-time check proved (R12), the count of the window (D2356) — are
	// carried over from the status the store holds (heldStatus), so a reaction
	// cannot drop what a listing shows.
	mark *bbtokens.Status
	// evict is whether the resolver's cached project match for the pairing's
	// repository is dropped: Bitbucket answered 403 or 404 for a call the
	// admission allowed, so whatever the cache held about this repository is not
	// true (R2, R4).
	evict bool
	// class is the class this route's own log line carries for the answer, and
	// "" when there is none: a 403 answering a WRITE whose write scope was never
	// verified (D2353).
	class string
}

// reactToBitbucket decides what this route does about the answer it has just
// taken from bitbucket.org, and answers the status the request's own line
// carries for it (T9, R4, R14).
//
// The answer itself is not touched: it and its status are passed through
// unchanged, whatever they are — a 404 is an ordinary answer — and nothing here
// refuses, rewrites or delays one. What is decided is the REACTION:
//
//   - 401: the token is confirmed dead with a read of a repository it covers
//     (confirmBitbucket401), and only a confirmed refusal marks it broken. An
//     unconfirmed 401 marks nothing: it is the CALLER's call that was refused,
//     and a working token taken out of service costs every run it serves until
//     an operator clears it (D139's own rule for Anthropic's 403).
//   - 429: the token is held until the reset the answer named, and — when it
//     named none — backed off for the policy's own initial wait, DATED HERE.
//     This is the one mark D2356 writes from the upstream's own answer, and the
//     hold is what the next request's selection skips the token on.
//   - 403 and 404: the resolver's cached match for this repository is dropped
//     (R2, R4) and nothing is marked. The two say the same thing about the
//     cache — wherever it placed this repository, or whatever it said about the
//     token reaching it, is not true — and the next call looks it up again. A
//     403 answering a WRITE is Bitbucket refusing a scope the token never proved
//     (D2353), and that class goes on this route's own log line: the audit
//     line's status is the wire's own closed vocabulary and carries no class of
//     the token store's, and the run's answer is still bitbucket.org's own (git
//     reports a status and not a body), so the operator's line is where it is
//     read.
//   - anything else, a 2xx included: nothing.
//
// Every reaction is recorded on the request's SINGLE audit line and never as a
// second one or a changed status (R14): the caller of this function is the
// route's forward, which writes one line and takes what is answered here as its
// status.
func (s *Server) reactToBitbucket(ctx context.Context, resp *http.Response, req gitproxy.Request, snap bbtokens.Snapshot, name bbtokens.Name, canonical, token string) bitbucketReaction {
	if _, ok := s.reactionStore(ctx); !ok {
		return bitbucketReaction{status: StatusOK}
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		if !marksItsToken(name) {
			return bitbucketReaction{status: StatusOK}
		}
		if !s.confirmBitbucket401(ctx, canonical, token) {
			return bitbucketReaction{status: StatusOK}
		}
		return bitbucketReaction{status: ReasonBroken, mark: heldStatus(bbtokens.StateBroken, time.Time{})}
	case http.StatusTooManyRequests:
		if !marksItsToken(name) {
			return bitbucketReaction{status: StatusOK}
		}
		// A reset the answer named is a time, and one it did not is this side's
		// own wait (the contract's StateBackedOff). BOTH are dated here, and a
		// hold is never written with no end: the zero Until is the contract's
		// "no end" and is a broken token's alone (bbtokens.Status.Until), so a
		// backed-off mark left dateless would never lapse (select.go's lapsed)
		// — one transient 429 would take the token out of service until an
		// operator cleared it, and the next request with no usable token would
		// be answered with no Retry-After at all, since nothing states a wait
		// (throttledHold). No sentence of the contract puts the dating on the
		// StatusStore either, and the sibling path dates the same answer where
		// it reads it (probeBitbucketToken computes the mark and the store
		// persists it, probe.go).
		//
		// The wait is the policy's own initial backoff, which is the wait the
		// model path gives the identical answer for a Bitbucket token: T6's
		// probe reacts to a 429 through creds.TokenThrottled, whose no-reset
		// branch is Exhaust's backoff and starts at this same setting (D153).
		// The contract's Status carries no backoff of its own, so a repeat 429
		// restarts that wait rather than doubling it: the doubling is the model
		// store's mark (creds.Mark.Backoff) and has nowhere to live in this one.
		now := s.now()
		reset := usageLimitReset(resp.Header, now)
		state := bbtokens.StateExhausted
		if reset.IsZero() {
			reset, state = now.Add(settingsOf(snap.Policy).BackoffInitial), bbtokens.StateBackedOff
		}
		return bitbucketReaction{status: ReasonExhausted, mark: heldStatus(state, reset)}
	case http.StatusForbidden, http.StatusNotFound:
		react := bitbucketReaction{status: StatusOK, evict: true}
		if resp.StatusCode == http.StatusForbidden && proxyWrite(req) {
			react.class = string(bbtokens.ClassWriteScopeMissing)
		}
		return react
	}
	return bitbucketReaction{status: StatusOK}
}

// confirmBitbucket401 asks Bitbucket whether the token that has just answered
// 401 is dead, with a read of a repository it covers, and answers whether the
// refusal is confirmed (R4, R14, O7).
//
// The read is a repository the token covers and NEVER `GET /2.0/user`: /user is
// the call every run's own selfUser makes, and the answer a repository token
// gets for it is a 403 "not accessible by this authentication mechanism" — so a
// token's death read off that call would be read off an ordinary authentication
// answer, and an ordinary 401 on the run's own user call would take a working
// token out of service. bitbucketProbeURL builds the target, and it is the fence
// that keeps this a read of THIS repository: the canonical is split into two
// halves and both have to be literal path segments, so no half of a pairing can
// carry a wildcard, a dot segment or a slash into the path this confirmation
// builds — the /user path included.
//
// classifyProbe is the probe's own classification, verbatim (T6): a 401 is the
// token dead, and everything else — a 200 (the token works, so it was the
// caller's call that was refused), a 403 for a repository the record claimed, a
// 5xx, a connection that never reached Bitbucket — is unproven and confirms
// nothing. Nothing is the fail-closed direction HERE, and it is the opposite of
// the direction the forward path takes: a token marked broken is out of service
// until an operator clears it (C1.21), and an inconclusive read that took a
// working token out of service would stop every run that token serves, while a
// dead token left in is refused by Bitbucket on every call it is spent on —
// which is exactly the state this route was in before it had a store at all.
//
// The call is made with the service's own client, over the probe's detached and
// bounded budget (probeCallContext), and for the probe's reason: the fact is
// about a credential and not about the run that happened to ask, so a caller
// that hangs up must not discard it. The token reaches the header of this one
// call and nowhere else — it is never logged, never audited and never returned,
// and this request's line names the token's document key alone (R9).
func (s *Server) confirmBitbucket401(ctx context.Context, canonical, token string) bool {
	target, ok := bitbucketProbeURL(canonical)
	if !ok {
		return false
	}
	callCtx, callDone := probeCallContext(ctx)
	defer callDone()
	req, err := http.NewRequestWithContext(callCtx, http.MethodGet, target, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.cfg.Client.Do(req)
	if err != nil || resp == nil {
		return false
	}
	defer resp.Body.Close()
	outcome, _ := classifyProbe(resp, nil, s.now())
	return outcome == probeRefused
}

// marksItsToken reports whether a reaction to bitbucket.org's answer may mark
// the token a call was served with: false for the legacy untyped record alone
// (R3), and nothing here reads the upstream to confirm it either.
//
// A mark is cleared by `creds set` with a token that passes the check, or by
// `creds rm` with the token; `accounts clear` touches the model credentials'
// marks alone.
//
// The legacy record is the one an installation may not be asked to route
// around, because R3 promises that an installation holding only it keeps
// working with NO STEP — the same promise T8's acceptance keeps ("with only the
// legacy bitbucket-token ... the behaviour is today's exactly"), and today that
// record is not marked and not refused for a status: it had no store at all.
// It is also the record nothing takes out of the way: it is IMPLICIT (R3), so
// its allow_repos list alone makes it a candidate for every repository the node
// admits, whatever is published over it. So a legacy token bitbucket.org
// refuses is left answering every call with bitbucket.org's own 401 — which is
// what the release behind did with it — rather than taken out of service for
// good by the first one.
//
// The count is not a mark and is still written (D2356), and the eviction a 403
// or a 404 earns is still taken: it is the project lookup's cache, not a
// token's state, and a stale match is a wrong answer with or without a mark.
func marksItsToken(name bbtokens.Name) bool { return name != bbtokens.LegacyName }

// heldStatus is the status one reaction writes: the state and the hold it
// decided, and nothing else.
//
// This route writes a MARK, and the fields beside it — the identity and the
// verification time the add-time check proved (R12) and the count of the window
// (D2356) — belong to the writers that own them, which is what the write keeps
// them for (tokenStatuses.Write). So a mark built here states nothing about
// them, and its empty Identity is "not this route's to say" rather than "this
// token has none": a token whose identity the store holds keeps it, and one
// whose node another writer left unreadable does not lose it here.
func heldStatus(state bbtokens.State, until time.Time) *bbtokens.Status {
	return &bbtokens.Status{State: state, Until: until}
}

// applyBitbucketReaction does what one reaction decided: the mark, the dropped
// cache entry, this route's own line for a write Bitbucket refused, and the
// count of the request just served (D2356).
//
// It runs after the request's audit line, which is D143's order for the reason
// the model probe keeps it: a mark a line could not record is a mark not
// written. It runs before the answer is relayed, so the state the next request
// is served from is the state this one left. A store that fails here is logged
// and nothing else: bitbucket.org's answer is already taken and is on its way to
// the run, and a bookkeeping write is not a reason to refuse a call the upstream
// served.
//
// The write runs on probeRecordContext, the bounded and detached context the
// contract reserves for a mark (probe.go) rather than the caller's, and the
// order above is what makes it matter: the line has already recorded the mark as
// taken (R14), so a caller hanging up between the two must not leave the token
// in service — it is dead, it keeps answering 401, and the audit trail would say
// broken while the store, and every listing read off it, said available. The
// eviction beside it takes no context at all.
func (s *Server) applyBitbucketReaction(ctx context.Context, react bitbucketReaction, id Identity, purpose string, name bbtokens.Name, canonical string) {
	st, ok := s.reactionStore(ctx)
	if !ok {
		return
	}
	if react.mark != nil {
		writeCtx, writeDone := probeRecordContext(ctx)
		err := st.Write(writeCtx, name, *react.mark)
		writeDone()
		if err != nil {
			s.log.Warn("credsvc: a Bitbucket token's status could not be recorded", "token", name, "error", err)
		}
	}
	if react.evict {
		st.Evict(canonical)
	}
	if react.class != "" {
		// The operator's own line is the only place this class is written down:
		// the alarm is about a credential and not about the request, and the
		// caller is passed bitbucket.org's own answer and never this sentence
		// (an answer to git is a status and not a body). It is written here
		// rather than through logProxyRefusal because this call was NOT refused
		// by this route — bitbucket.org refused the write, and the run is told
		// so by that answer itself.
		s.log.Warn("credsvc: a proxied Bitbucket write was refused for its scope",
			"purpose", purpose, "run", id.Run, "repository", id.Slug, "class", react.class)
	}
}

// countBitbucketRequest counts one served request against the token's window
// through the contract's own CountRequest (D2356).
//
// It is called after the answer is the caller's, and that is the whole of the
// rule: the count is advisory, nothing selects or refuses on it, and a write
// that fails or is slow is logged and dropped rather than delaying or failing a
// call bitbucket.org already served. The write is still detached and bounded
// (bitbucketCountBudget, T6's own budget for it), so an unreachable database
// cannot hold this goroutine.
func (s *Server) countBitbucketRequest(ctx context.Context, name bbtokens.Name) {
	st, ok := s.reactionStore(ctx)
	if !ok {
		return
	}
	countCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bitbucketCountBudget)
	defer cancel()
	if err := st.CountRequest(countCtx, name); err != nil {
		s.log.Warn("credsvc: a Bitbucket token's request count could not be recorded", "token", name, "error", err)
	}
}

// refuseThrottled answers a request no covering token can serve because every
// one of them is held (R14): HTTP 429 and Retry-After, which is the one refusal
// of this route that tells the caller to come back rather than that something is
// wrong with what it sent. The body carries the same instant as reset_at.
//
// The wait is the store's own answer about the tokens this installation holds:
// the EARLIEST end among the holds that have one, which is the reading the model
// path's exhausted answer makes of the same fact (C1.11's ResetAt is the
// earliest reset of the credentials tried, and the run waits for the first one
// that comes back). The bundle is the whole of what this route could serve the
// request with and the covers are the selection's, so a hold belonging to a
// token that does not cover this repository can only make the wait shorter — and
// a caller served too early asks again, which is what a request that is not
// served costs. The mark itself is unaffected: the selector skips a held token
// by its own status, and the header decides nothing.
//
// A store that states no hold at all — nothing is marked, or the marks cannot be
// read — is answered WITHOUT the header: a Retry-After is this service's word
// about when bitbucket.org will serve the token again, and a number nothing
// supports would be a promise made on the upstream's behalf.
func (s *Server) refuseThrottled(ctx context.Context, w http.ResponseWriter, id Identity, purpose, credential string, snap bbtokens.Snapshot, refusal *bbtokens.Refusal) {
	body := WireError{Error: ErrorExhaustedUntil, Message: refusal.Error()}
	if hold, ok := s.throttledHold(ctx, snap); ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(hold.Seconds()))))
		body.ResetAt = s.now().Add(hold).UnixMilli()
	}
	// refuseCall's record, with a body that carries the reset.
	if err := s.auditCall(ctx, id, purpose, credential, "", ErrorExhaustedUntil); err != nil {
		s.log.Error("credsvc: a refused call could not be audited", "error", err)
	}
	s.logRefusal(ctx, id, ErrorExhaustedUntil, http.StatusTooManyRequests, body.Message, nil, nil)
	WriteWireError(w, http.StatusTooManyRequests, body)
}

// throttledHold is how long the tokens this installation holds are held for:
// the earliest end, from now, among the bundle's tokens whose status is a hold
// of Bitbucket's own — StateExhausted, or StateBackedOff — and whose end is in
// the future.
//
// A bundle entry with no status, a status the store cannot answer, a hold that
// has already lapsed and a token that is simply available all contribute
// nothing: only a hold that is still on says anything about when the next
// request may be served.
func (s *Server) throttledHold(ctx context.Context, snap bbtokens.Snapshot) (time.Duration, bool) {
	st, ok := s.reactionStore(ctx)
	if !ok || snap.Bundle == nil {
		return 0, false
	}
	now := s.now()
	var (
		hold  time.Duration
		found bool
	)
	for _, n := range snap.Bundle.Names() {
		tok, err := st.Read(ctx, n)
		if err != nil || !tok.Until.After(now) {
			continue
		}
		switch tok.State {
		case bbtokens.StateExhausted, bbtokens.StateBackedOff:
		default:
			continue
		}
		if d := tok.Until.Sub(now); !found || d < hold {
			hold, found = d, true
		}
	}
	return hold, found
}

// bitbucketClient is the client the proxy route makes its upstream calls with:
// the service's own hardened client (never a redirect, no cookie jar) under the
// git route's own timeout, which is twice the model path's (gitUpstreamTimeout).
//
// The timeout is a field of a COPY of the configured client, so the model path
// keeps the bound it has and a 33 MiB push is not cut at 30 minutes. The
// redirect rule and the nil jar are the configured client's already — NewServer
// puts every client through upstreamClient — so this derives from it rather
// than building a second client that would have to keep those rules itself.
func (s *Server) bitbucketClient() *http.Client {
	c := *s.cfg.Client
	c.Timeout = gitUpstreamTimeout
	return &c
}

// stripRedirect removes a redirect's destination from an upstream answer.
//
// This service follows no redirect (upstreamClient's rule, and what keeps the
// bundle's token from being presented to whatever host an answer named), but
// the ANSWER is relayed — a run has to see bitbucket.org's status — and a
// relayed Location is a redirection the CALLER would follow: the runner's git
// follows one on its initial request, and the hop it would make is a hop to a
// host no rule named, carrying the credential the runner DOES hold (the job's
// ID token, which the loopback forwarder attaches). So the destination is
// dropped and the status is kept: a run told 302 with nowhere to go fails
// loudly, which is what this route wants from a redirect it refuses to make.
func stripRedirect(resp *http.Response) {
	if resp.StatusCode < 300 || resp.StatusCode >= 400 {
		return
	}
	resp.Header.Del("Location")
	resp.Header.Del("Content-Location")
}

// dropRequestHeaders are the headers of a caller's request that never go
// upstream, whatever the call is.
//
// Authorization is the caller's own Google ID token — the one Cloud Run IAM
// admitted, which the service sets its own credential over — and the
// X-Fugaro- headers are this contract's own (the run identity and the job the
// run reports), which bitbucket.org has no use for. The rest are the hop-by-hop
// headers of RFC 9110, which describe this hop and not the next one, plus the
// Host (the upstream URL is rebuilt, G13) and Content-Length (recomputed from
// the body this route forwards, which is not always the body the caller sent —
// a push's section is replayed in front of the pack).
var dropRequestHeaders = map[string]bool{
	"Authorization": true,
	"Host":          true, "Content-Length": true,
	"Connection": true, "Keep-Alive": true, "Proxy-Connection": true, "Proxy-Authenticate": true,
	"Te": true, "Trailer": true, "Transfer-Encoding": true, "Upgrade": true,
}

// forwardHeaders is the header set the upstream call is made with: the
// caller's, less the ones above and this contract's own by prefix — a header
// this contract gains later is dropped by the prefix rule too, as readCall
// drops it for the model path. What is left is what git and the REST adapter
// actually send (Content-Type, Accept, User-Agent, Git-Protocol,
// Accept-Encoding), and every one of them is a header the protocol needs rather
// than one the caller can use to reach anything: it names no host and carries
// no credential.
func forwardHeaders(in http.Header) http.Header {
	out := http.Header{}
	for k, vs := range in {
		ck := http.CanonicalHeaderKey(k)
		if dropRequestHeaders[ck] || strings.HasPrefix(ck, "X-Fugaro-") {
			continue
		}
		out[ck] = append([]string(nil), vs...)
	}
	return out
}

// upstreamURL is where one classified call goes, rebuilt from the classified
// parts and from nothing else (G13). It is the second half of Classify's
// contract: what the rules decided on is exactly what is forwarded, so a path
// spelling that would move a ref nobody checked has nowhere to hide.
//
// The two hosts are the adapter's own constants (bitbucket.DefaultOAuthRoot for
// git, bitbucket.DefaultBaseURL for the REST API) and no field of a policy, no
// environment value and no part of the request can move them: an owner-listed
// API root is not served here (O4, the plan's own default for it), and the pin
// that does exist (BW-T2.8) protects the non-proxied repositories' runner.
//
// The workspace and the repository come from the canonical repository the
// pairing produced ("bitbucket/<workspace>/<repo>"), the action from the call's
// own name, and the query from the classified query — which Classify built as a
// fresh set out of the parameters the call may carry, so nothing a caller
// appended rides along.
func upstreamURL(req gitproxy.Request) (string, error) {
	if req.Kind == gitproxy.KindREST && req.Call == gitproxy.CallUser {
		// GET /user is the one call that names no repository: it asks the API
		// which user the token belongs to.
		return bitbucket.DefaultBaseURL + "/user", nil
	}
	workspace, repo, err := splitCanonicalRepo(req.Repo)
	if err != nil {
		return "", err
	}
	if req.Kind != gitproxy.KindREST {
		base := bitbucket.DefaultOAuthRoot + "/" + escapeSeg(workspace) + "/" + escapeSeg(repo) + ".git"
		if req.LFS != "" {
			// git-lfs's route, rebuilt the same way and from the same two
			// facts: the action from the name the classification gave the
			// call and the object id from the one segment it held to a hash.
			// Nothing of the caller's path is copied (G13) — the batch path
			// is this file's own constant, never the tail of what was asked
			// for.
			switch req.LFS {
			case gitproxy.LFSBatch:
				return base + "/info/lfs/objects/batch", nil
			case gitproxy.LFSObject:
				return base + "/info/lfs/objects/" + escapeSeg(req.OID), nil
			}
			return "", errors.New("credsvc: the git-lfs call is not one this route forwards")
		}
		switch req.Kind {
		case gitproxy.KindFetch:
			if len(req.Query) > 0 {
				return base + "/info/refs?" + req.Query.Encode(), nil
			}
			return base + "/git-upload-pack", nil
		case gitproxy.KindAdvertisement:
			return base + "/info/refs?" + req.Query.Encode(), nil
		case gitproxy.KindPush:
			return base + "/git-receive-pack", nil
		}
		return "", errors.New("credsvc: the git call is not one this route forwards")
	}
	base := bitbucket.DefaultBaseURL + "/repositories/" + escapeSeg(workspace) + "/" + escapeSeg(repo)
	switch req.Call {
	case gitproxy.CallRepoRead:
		return base, nil
	case gitproxy.CallCommitRead:
		return base + "/commit/" + escapeSeg(req.Rev), nil
	case gitproxy.CallCommitStatuses:
		return queryURL(base+"/commit/"+escapeSeg(req.Rev)+"/statuses", req.Query), nil
	case gitproxy.CallCommitList:
		return queryURL(base+"/commits/"+escapeSeg(req.Rev), req.Query), nil
	case gitproxy.CallDiffstat:
		return queryURL(base+"/diffstat/"+escapeSeg(req.Rev), req.Query), nil
	case gitproxy.CallFileConflicts:
		return queryURL(base+"/file-conflicts/"+escapeSeg(req.Rev), req.Query), nil
	case gitproxy.CallPRList:
		return queryURL(base+"/pullrequests", req.Query), nil
	case gitproxy.CallPRRead:
		return base + "/pullrequests/" + itoa(req.PR), nil
	case gitproxy.CallPRCreate:
		return base + "/pullrequests", nil
	case gitproxy.CallPRUpdate:
		return base + "/pullrequests/" + itoa(req.PR), nil
	case gitproxy.CallPRComment:
		return base + "/pullrequests/" + itoa(req.PR) + "/comments", nil
	case gitproxy.CallCommentList:
		return queryURL(base+"/pullrequests/"+itoa(req.PR)+"/comments", req.Query), nil
	case gitproxy.CallDefaultReviewers:
		return queryURL(base+"/effective-default-reviewers", req.Query), nil
	case gitproxy.CallSrcRead:
		path := base + "/src/" + escapeSeg(req.Rev)
		if req.Path != "" {
			segs := strings.Split(req.Path, "/")
			for i, seg := range segs {
				segs[i] = escapeSeg(seg)
			}
			path += "/" + strings.Join(segs, "/")
		}
		if req.Listing {
			path += "/"
		}
		return queryURL(path, req.Query), nil
	case gitproxy.CallBranchList:
		return queryURL(base+"/refs/branches", req.Query), nil
	case gitproxy.CallRefList:
		return queryURL(base+"/refs", req.Query), nil
	}
	return "", errors.New("credsvc: the REST call is not one this route forwards")
}

// queryURL adds a classified query to a rebuilt path. An empty query adds
// nothing at all: a trailing "?" is a path bitbucket.org may read differently
// from the one this service meant.
func queryURL(base string, q url.Values) string {
	if len(q) == 0 {
		return base
	}
	return base + "?" + q.Encode()
}

// splitCanonicalRepo reads the canonical repository a call names
// ("bitbucket/<workspace>/<repo>") back into its two segments. The empty
// repository — the one /user carries — is refused, because every call that
// reaches here names one, and a call that names none is a call this route
// cannot address.
func splitCanonicalRepo(canonical string) (workspace, repo string, err error) {
	provider, rest, ok := strings.Cut(canonical, "/")
	if !ok || provider != "bitbucket" {
		return "", "", errors.New("credsvc: the call names no Bitbucket repository")
	}
	workspace, repo, ok = strings.Cut(rest, "/")
	if !ok || workspace == "" || repo == "" || strings.Contains(repo, "/") {
		return "", "", errors.New("credsvc: the call names no Bitbucket repository")
	}
	return workspace, repo, nil
}

// escapeSeg is one path segment of a rebuilt upstream URL. The segments come
// from a canonical repository, which cannot hold a separator or a control
// character, so this is a belt on the braces rather than a repair: a value that
// changed under a future canonicalisation is encoded rather than carried.
func escapeSeg(s string) string { return url.PathEscape(s) }

// itoa is a pull request's number, which the classification already held to a
// positive integer.
func itoa(n int) string { return fmt.Sprintf("%d", n) }

// refuseProxy answers a request this route refused for what it asked for, and
// records it: one typed refusal to the run and one line to the operator (G7).
//
// The refusal is the wire's own request_refused — the request itself is what
// was refused, and nothing was read — and its sentence carries the class from
// the proxy's own vocabulary and no byte of what the caller sent. The class is
// also what the service's own log line carries, because it is the operator who
// needs to tell a ref from a repository in a refusal, and the audit line's
// fields are names of the act rather than of the request (AuditEvent has no
// free-text field, deliberately). Every refusal of this route writes that line,
// and the class on it is the only place the class survives: the audit line
// carries the refusal's wire type (request_refused) for all of them, and a
// caller that was refused a git push never sees the class at all — git reports
// the status of the answer and not its body, so the operator reading Cloud
// Logging (and Check 191, which reads it as the owner's instrument) has this
// line and no other.
func (s *Server) refuseProxy(ctx context.Context, w http.ResponseWriter, id Identity, purpose, credential, class string) {
	s.refuseProxyReason(ctx, w, id, purpose, credential, class, nil)
}

// refuseProxyReason is refuseProxy with the cause of a refusal kept for the
// operator's own line. The cause is a Go error written by this repository or
// wrapped from internal/gitproxy's parsers, so it names a rule and never a
// value — and it is deliberately NOT put in the caller's refusal, whose
// sentence is the class alone. The line is written whether or not there is a
// cause: what the operator needs from it is the class, and a refusal decided by
// the rules (a ref, a repository, a pull request) has no cause to carry.
//
// credential is what the refusal's audit line names, and the caller passes the
// route's own variable rather than a constant: a refusal taken before a token
// was chosen names config.BitbucketSecret, and one taken after the choice names
// the chosen token's document key (R9), because that token was already
// presented to bitbucket.org for this request's pull-request facts read.
func (s *Server) refuseProxyReason(ctx context.Context, w http.ResponseWriter, id Identity, purpose, credential, class string, cause error) {
	s.logProxyRefusal(id, purpose, class, cause)
	s.refuseCall(ctx, w, id, purpose, credential, "", StatusRequestRefused, ErrorRequestRefused, requestRefused+class)
}

// refuseProxyRepository answers a call the rules refused for the repository it
// names, and it is refuseProxyReason with exactly one class saying more.
//
// That class is other_repository, and the sentence that names a repository is
// for a NESTED fetch: a submodule or a git-lfs object of a repository other
// than the one the run is paired to is refused here, and the useful fact about
// such a refusal is WHICH repository the checkout asked for - an operator
// reads it to know which .gitmodules entry or submodule URL to fix (R4, the
// spec's "a submodule in a repo the job's token doesn't cover should fail with
// a clear message naming the repo", and S2's contract, "the sentence refusing
// a call names the repository the call asked for"). It is request text and it
// is deliberately the one place in this route where a refusal carries any: the
// verdict is unchanged by it - what a call may reach was decided before this
// sentence was built - and the name is the classification's own,
// canonicalised, provider-qualified form ("bitbucket/acme/sibling") and never
// a byte of the caller's spelling.
//
// The operator's own lines still carry the class alone and never the
// repository asked for: a line names the act, and a byte the caller sent is not
// what it is for (S2's own rule for this route, and the reason the sentence is
// not simply handed to refuseCall). The refusal is still recorded exactly as
// every other refusal of the service is — one audit line, the class's own line
// and the refusal log's — and only the sentence the CALLER reads is the one
// that names a repository, which is why the logged message is built separately
// from the answered one here rather than in refuseCall.
//
// Every other class is answered exactly as refuseProxyReason answers it, and
// the requested repository is ignored: not_admitted and proxy_off are refusals
// of the RUN's own repository, which the caller already knows.
func (s *Server) refuseProxyRepository(ctx context.Context, w http.ResponseWriter, id Identity, purpose, credential, class, requested, paired string) {
	s.logProxyRefusal(id, purpose, class, nil)
	if class != gitproxy.ReasonOtherRepository || requested == "" {
		s.refuseCall(ctx, w, id, purpose, credential, "", StatusRequestRefused, ErrorRequestRefused, requestRefused+class)
		return
	}
	if err := s.auditCall(ctx, id, purpose, credential, "", ErrorRequestRefused); err != nil {
		s.log.Error("credsvc: a refused call could not be audited", "error", err)
	}
	s.logRefusal(ctx, id, ErrorRequestRefused, StatusRequestRefused, requestRefused+class, nil, nil)
	s.refuse(w, StatusRequestRefused, ErrorRequestRefused,
		requestRefused+class+": the call names "+requested+", and this run reaches "+paired+" alone")
}

// refuseProxyCoverage answers a call for a repository this deployment holds no
// credential for: the workspace owner did not declare it for the forge entry
// that serves the calling job account, so the workspace's own store has nothing
// to serve the call with and no rule about the REQUEST could change that (R19,
// C1's ForgeReader).
//
// The sentence is the fix and not the fact: what the run's owner can do about
// it is ask the workspace owner to declare the repository, and the command that
// publishes a credential's coverage is that owner's `fugaro update` — the same
// shape R16 gives a missing invoke grant. The repository itself is not named in
// it: the run halts on this and knows which repository it was working in, and a
// sentence that echoed the call's own spelling would be caller text, which no
// refusal of this route carries but the nested fetch's (refuseProxyRepository).
//
// The class still travels on the operator's own line, which names the run and
// the repository the call was served for, and the refusal is recorded exactly
// as every other refusal of the route is (one audit line, and this one).
func (s *Server) refuseProxyCoverage(ctx context.Context, w http.ResponseWriter, id Identity, purpose, credential string) {
	s.logProxyRefusal(id, purpose, refusalNotDeclared, nil)
	s.refuseCall(ctx, w, id, purpose, credential, "", StatusRequestRefused, ErrorRequestRefused,
		requestRefused+refusalNotDeclared+": this deployment declares no credential covering the repository this call is served for, and the workspace owner's fugaro update is what declares a credential's coverage")
}

// logProxyRefusal writes this route's own line for a refusal: the class, which
// is the one thing that tells a refusal of a ref from a refusal of a repository
// or of a call this route does not name at all, and the run and repository it
// was made under. It is written by every refusal of the route — the
// classification's own refusals included, which is why it is a helper and not
// part of refuseProxyReason — and never carries a byte of what the caller sent.
func (s *Server) logProxyRefusal(id Identity, purpose, class string, cause error) {
	attrs := []any{"purpose", purpose, "run", id.Run, "repository", id.Slug, "class", class}
	if cause != nil {
		attrs = append(attrs, "error", cause.Error())
	}
	s.log.Warn("credsvc: a Bitbucket call was refused", attrs...)
}

// refuseUnavailable answers a request this route could not serve for a reason
// that is not the caller's: the policy, the bundle, the credential or
// bitbucket.org itself. It is a typed refusal the run halts on and never a
// fallback (D143), and it is recorded like every other refusal on this route.
//
// credential is what the refusal's audit line names, read off the route's own
// variable for refuseProxyReason's reason: a refusal of the upstream call
// itself is taken after a token was chosen and names that token (R9), because
// it is the credential the call carried when it failed.
func (s *Server) refuseUnavailable(ctx context.Context, w http.ResponseWriter, id Identity, purpose, credential, message string) {
	s.refuseCall(ctx, w, id, purpose, credential, "", StatusUnavailable, ErrorStateUnavailable, message)
}
