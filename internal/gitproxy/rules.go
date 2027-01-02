package gitproxy

// The proxy's rules (B1.4, D496): which request a run may make, and which ref
// and which pull request it may touch. Three functions are the whole of it -
// Classify names the request, Decide answers for it and CheckPRWrite answers
// for a pull-request write's body - and every answer is either an allow or a
// refusal with a name from one closed vocabulary, so the service's audit line
// carries a class and never a byte of what the caller sent (G7).
//
// The attacker is the run's own agent: it holds the run identity and can mint
// the job's ID token, so it can send any request this proxy serves (the plan's
// "attacker's view"). Every rule below is therefore written as if the request
// were hand-built, and the connection between what a request SAYS and what the
// proxy FORWARDS is rebuilt from the parts this file decided on, never copied
// from the caller's text (G13): a path spelling the rules read one way and git
// reads another is a path that would move a ref nobody checked.
//
// The repository is the pivot of all of it. A request names one, the job
// account's own repository is another, and the two must be equal after the
// same canonicalisation the policy uses (projectpolicy.Canonical, G3); the
// published bitbucket_token block then decides whether this installation
// proxies that repository at all (proxy: true, G9).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// Kind is what a request is: a git fetch, a git push, or one of the REST
// calls bitbucket.Provider makes.
type Kind string

const (
	// KindFetch is a git fetch: the upload-pack ref advertisement
	// (GET .../info/refs?service=git-upload-pack) and the request that
	// follows it (POST .../git-upload-pack). Both are reads of the
	// repository the run already has.
	//
	// It also covers git-lfs's two reads - the batch request a client opens
	// with and the download of an object it names (LFS, R4): an LFS read is
	// an answer to "what does this repository hold", exactly as fetching a
	// ref is, so what decides one is the rule that decides a fetch and no
	// rule of its own.
	KindFetch Kind = "fetch"
	// KindAdvertisement is the receive-pack ref advertisement
	// (GET .../info/refs?service=git-receive-pack), which git sends before
	// every push. It is a read - it moves no ref - so it is named apart from
	// the push and allowed like one of those: a push whose update request
	// nobody read is refused (G2), and this request has no update request at
	// all. Folding it into KindPush would refuse the opening request of every
	// push, and folding it into KindFetch would audit a run about to push as
	// one that fetched.
	KindAdvertisement Kind = "advertisement"
	// KindPush is a git push: the POST .../git-receive-pack whose body is the
	// update request the rules decide on.
	KindPush Kind = "push"
	KindREST Kind = "rest"
)

// LFSKind names one of the two git-lfs calls this proxy carries: the batch
// request a client opens with and the download of one object it named. Both
// are reads of the run's own repository and both are KindFetch (U2, R4), so
// this names WHICH read a request is rather than how it is decided - the route
// that forwards one rebuilds git-lfs's path out of it (G13), and nothing else
// reads it.
//
// git-lfs's other calls are not named here at all, deliberately: the object
// upload is a PUT to the same object path, an upload's batch is the same POST
// as a download's with another operation in the body (LFSOperation), and the
// lock calls live under .../info/lfs/locks/. None of them is a call this proxy
// carries, and a call the file does not name - or a batch whose body names an
// operation it does not carry - is one it refuses (Classify, Decide). An
// upload's batch is carried where a push to its ref would be (D4551); the
// object PUTs it answers with go to bitbucket's hrefs and never pass here.
type LFSKind string

const (
	// LFSBatch is POST .../<workspace>/<repo>.git/info/lfs/objects/batch: the
	// request a git-lfs client opens with, which names the objects it wants,
	// and whose answer carries the href each one is downloaded from. The path
	// is the same for a download and for an upload, so the call is only
	// decided once the body's operation has been read (LFSOperation).
	LFSBatch LFSKind = "lfs_batch"
	// LFSObject is GET .../<workspace>/<repo>.git/info/lfs/objects/<oid>: one
	// object's bytes, which the batch call named by its id.
	LFSObject LFSKind = "lfs_object"
)

// LFSOperationDownload is a git-lfs batch call asking for the objects it is
// about to download. An upload batch is the same POST with "upload" in that
// field - decided on the operation the body named and never assumed from the
// path.
const LFSOperationDownload = "download"

// LFSOperationUpload is a git-lfs batch call asking to upload objects. It
// passes exactly where a push to the batch's ref would (D4551): the ref
// bounds who uploads, while LFS storage itself is repository-wide.
const LFSOperationUpload = "upload"

// Call names one of the REST calls the Bitbucket adapter makes (G4). The list
// is the adapter's own traffic and nothing else: internal/gitprov/bitbucket
// is where each of these is sent from, and a call added there without a name
// here is a call the proxy refuses.
type Call string

const (
	CallUser        Call = "user"         // GET /user: the token's own user
	CallRepoRead    Call = "repo_read"    // GET /repositories/{workspace}/{repo}
	CallCommitRead  Call = "commit_read"  // GET .../commit/{rev}
	CallPRList      Call = "pr_list"      // GET .../pullrequests?q=
	CallPRRead      Call = "pr_read"      // GET .../pullrequests/{id}
	CallPRCreate    Call = "pr_create"    // POST .../pullrequests
	CallPRUpdate    Call = "pr_update"    // PUT .../pullrequests/{id}
	CallPRComment   Call = "pr_comment"   // POST .../pullrequests/{id}/comments
	CallCommentList Call = "comment_list" // GET .../pullrequests/{id}/comments

	// CallDefaultReviewers decides who steers a follow-up, so Decide serves it
	// to a run that may write and to nobody else.
	CallDefaultReviewers Call = "default_reviewers" // GET .../effective-default-reviewers

	// The three reads below are a person's alone (Identity.Person): Decide
	// refuses them for every run and build, so a run's admission is what it was.
	CallSrcRead    Call = "src_read"    // GET .../src/{rev}/{path}
	CallBranchList Call = "branch_list" // GET .../refs/branches?q=
	CallRefList    Call = "ref_list"    // GET .../refs

	// The four reads below are the orchestrator's alone (Identity.Orchestrator):
	// what a landing read needs beside the pull request and its branches.
	CallDiffstat       Call = "diffstat"        // GET .../diffstat/{head}..{base}
	CallFileConflicts  Call = "file_conflicts"  // GET .../file-conflicts/{head}..{base}
	CallCommitStatuses Call = "commit_statuses" // GET .../commit/{rev}/statuses
	CallCommitList     Call = "commit_list"     // GET .../commits/{rev}
)

func (c Call) orchestratorOnly() bool {
	return c == CallDiffstat || c == CallFileConflicts || c == CallCommitStatuses || c == CallCommitList
}

// branchByNameRE is the one branch filter a landing read sends: one quoted name.
var branchByNameRE = regexp.MustCompile(`^name="([^"\\]|\\.)+"$`)

// OrchestratorMay reports whether the orchestrator may make req: one pull
// request, what landing it needs, and the fugaro.yaml of one commit.
func OrchestratorMay(req Request) bool {
	switch req.Call {
	case CallPRRead:
		return true
	case CallBranchList:
		return len(req.Query) == 1 && branchByNameRE.MatchString(req.Query.Get("q"))
	case CallSrcRead:
		return req.Path == "fugaro.yaml" && !req.Listing && len(req.Query) == 0 && fullHashes(req.Rev)
	}
	return req.Call.orchestratorOnly() && fullHashes(req.Rev)
}

// fullHashes reports whether rev, one commit or a pair, abbreviates none: a
// branch can be named like a short hash.
func fullHashes(rev string) bool {
	for h := range strings.SplitSeq(rev, "..") {
		if len(h) != 40 || !validHash(h) {
			return false
		}
	}
	return true
}

func (c Call) personOnly() bool {
	return c == CallSrcRead || c == CallBranchList || c == CallRefList
}

// writes reports whether a REST call writes anything at Bitbucket: the three
// calls a write's rule exists for (CheckPRWrite). Every other call this file
// names is a read, and the two sets are the whole of the classification: a
// call added here without a decision about which one it is belongs to neither.
func (c Call) writes() bool {
	switch c {
	case CallPRCreate, CallPRUpdate, CallPRComment:
		return true
	}
	return false
}

// The refusal classes. They are the reasons a Verdict carries when it refuses,
// and Classify's errors carry them too, so one vocabulary covers the whole
// file and the service audits a refusal it took at any of the three steps the
// same way (G7). None of them is ever built from caller text.
const (
	// ReasonPathMalformed is a path whose meaning depends on who decodes it:
	// an encoded separator, a dot segment, an escape that is not one.
	ReasonPathMalformed = "path_malformed"
	// ReasonCallNotAllowed is a well-formed path that is not a call the run
	// makes - /workspaces, a pipeline, a merge, a settings route.
	ReasonCallNotAllowed = "call_not_allowed"
	// ReasonNotAdmitted is a repository the published block does not list.
	ReasonNotAdmitted = "not_admitted"
	// ReasonProxyOff is an installation whose block has proxy off: this job
	// holds the token itself and the service serves none of its git (G9).
	ReasonProxyOff = "proxy_off"
	// ReasonOtherRepository is a request for a repository other than the
	// calling job account's (G3).
	ReasonOtherRepository = "other_repository"
	// ReasonPushUnread is a push whose update request nobody read: the refs
	// are what the rules decide on, and a push whose refs were not read is a
	// push nobody checked (G2).
	ReasonPushUnread = "push_unread"
	// ReasonNoRunBranch is a push or a pull-request write from an identity
	// with no fb: a review or artifact run pushes nothing (G6).
	ReasonNoRunBranch = "no_run_branch"
	// ReasonRefDelete is an update whose new id is the zero id (a deletion).
	ReasonRefDelete = "ref_delete"
	// ReasonTagRef is an update to refs/tags/.
	ReasonTagRef = "tag_ref"
	// ReasonOtherRef is an update to any ref that is not refs/heads/<fb>. It
	// is G7's own name for the class an audit line records.
	ReasonOtherRef = "other_ref"
	// ReasonOtherPullRequest is a pull-request write that is neither the
	// run's own (source repository and fb) nor, for a comment, one fpr names
	// (G12).
	ReasonOtherPullRequest = "other_pull_request"
	// ReasonSourceMismatch is a create naming a source that is not fb in the
	// run's own repository.
	ReasonSourceMismatch = "source_mismatch"
	// ReasonDestinationChange is a write whose body would move a pull
	// request's destination (G12).
	ReasonDestinationChange = "destination_change"
	// ReasonBodyMalformed is a write whose body is not the JSON object the
	// adapter sends, or one that names a key twice.
	ReasonBodyMalformed = "body_malformed"
	// ReasonReadOnly is a write from a read-only identity (Identity.ReadOnly):
	// the installation's review-only job, which is served a read-only
	// credential everywhere else and whose fpr names the pull requests it
	// REVIEWS. It is named apart from ReasonNoRunBranch because the two are
	// different facts — a review-mode run of a per-repository job carries no
	// branch either and does write the comments its fpr names — and an
	// operator reading the line has to be able to tell a job that may not
	// write from a run that has nothing to write to.
	ReasonReadOnly = "read_only"
	// ReasonContextReadOnly is a push, or the receive-pack advertisement, to a
	// context repository: a run only reads those.
	ReasonContextReadOnly = "context_read_only"
)

// Refusal is Classify's answer for a request it will not name. Reason is one
// of the classes above, and the message is that class: a path that reached
// here is caller text, and the odd ones - an encoded separator, a dot
// segment - are odd because someone chose them.
type Refusal struct{ Reason string }

func (r *Refusal) Error() string { return "the request is not one a run may make: " + r.Reason }

// Request is one request, classified. What it carries is what the rules
// decided on: the caller forwards the request it described, and no part of
// the upstream URL is ever taken from the raw path (G13).
type Request struct {
	// Kind is what the request is. A git request carries Repo and Query; a
	// REST call carries Repo too, except for the one call that names no
	// repository (CallUser).
	Kind Kind
	// Repo is the repository the request names, canonical and
	// provider-qualified ("bitbucket/acme/sandbox"): the spelling
	// projectpolicy.Canonical and JobAccount.Repo use.
	Repo string
	// Call names the REST call (KindREST only).
	Call Call
	// PR is the pull request the call names, 0 for the calls that name none.
	PR int
	// Rev is the revision a commit read names (CallCommitRead; a landing read's
	// commit or head..base pair, and a source read's revision, too), empty for
	// every other call. It is carried because the route that forwards the call
	// rebuilds the upstream path out of what this file decided on and never out
	// of the caller's path (G13), and the revision is the one segment of the
	// commit route that is not a name this file can derive: the adapter's own
	// resolveFullHash asks for it (bitbucket.resolveFullHash) and the
	// classification has already held it to a hex hash (validHash) before it is
	// put here.
	Rev string
	// Path is the file or directory a source read names (CallSrcRead only),
	// slash-joined from segments Classify already held to be plain names.
	Path string
	// Listing is set when a source read's path ended in "/", which the upstream
	// URL keeps: bitbucket answers a listing only with it.
	Listing bool
	// LFS names the git-lfs call this request is (LFSBatch or LFSObject), and
	// is empty for every other request. A fetch of a ref and a fetch of an
	// object are both KindFetch, and the route that forwards one has to know
	// which of git-lfs's two paths to rebuild - from a name of this closed set
	// and never from a segment of the caller's path (G13).
	LFS LFSKind
	// LFSOperation is the operation a git-lfs batch call's body named
	// (LFSBatch only), read before the rules see the request (ReadLFSBatch)
	// and empty for every other request. It is a field of its own rather than
	// part of LFS because it is not in the path: one POST is a download's
	// batch and an upload's, and only this says which. A batch naming neither
	// - or no operation at all, which leaves this empty - is refused by Decide.
	LFSOperation string
	// LFSRef is the ref an upload batch's body named (ref.name, LFSBatchRef),
	// empty when it named none. An upload is decided as a push to it.
	LFSRef string
	// OID is the object a git-lfs object call names (LFSObject only), held to
	// the shape an object id has (validHash) before it is put here. It is the
	// one segment of git-lfs's route that is a value rather than a name this
	// file can derive, exactly as Rev is for the commit route, and it is here
	// for the same reason: the upstream URL is rebuilt from what this file
	// decided on.
	OID string
	// Query is exactly the query the call may carry: the parameters
	// bitbucket.Provider's own code sends to it, and nothing else the caller
	// may have appended. The upstream URL is rebuilt from these.
	Query url.Values
	// Updates are the refs a push would move, as ReadUpdateRequest returned
	// them (B1.3). Everything else in this package decides on those refs, so
	// a push is never decided on the body it will forward.
	Updates []RefUpdate
	// UpdatesRead reports that the caller read the push's update request in
	// full, up to its flush, before asking. It is a separate field because a
	// push that would move no ref (git's flush-only probe) and a push whose
	// body nobody read have the same empty Updates, and only one of the two
	// may be forwarded.
	UpdatesRead bool
}

// Identity is what the rules know about the run that is asking: B1.5 fills it
// from a verified identity's claims (fb and fpr), from the class of the job
// the verified account belongs to, and never from the request.
//
// There is no "review run" claim field, because a review or artifact run is
// exactly the identity without a branch: the launcher mints no fb for one
// (G6), and fb's absence is the whole of the difference between the claims.
// The class is a different fact and is not one a claim could carry: the
// launcher mints the same claims (fpr, no fb) for the installation's
// review-only job and for a review-mode run of a per-repository job
// (`fugaro run --recipe review-only`), and only the first of the two is
// read-only — the review-only job is served a read-only credential on every
// other route (github.ReviewTokenPermissions, D1065), so a write of it here
// would be reach that set exists to not have, while the second keeps its own
// token and the comments its fpr names (reviewmode.go's reviewMayComment).
type Identity struct {
	// Run is the run id (fr). It names the run in an audit line.
	Run string
	// Branch is the branch this identity may push (fb: refs/heads/<Branch>),
	// empty on a review or artifact run.
	Branch string
	// PRs are the pull requests this identity may comment on (fpr): the one
	// a follow-up continues, or the ones a review run reviews.
	PRs []int
	// ReadOnly reports that this identity may write nothing at all: the
	// caller is the installation's review-only job (credsvc's review class,
	// C3.9a), whose fpr names the pull requests it reviews. Decide refuses
	// every write of such an identity and lets every read of it through, so
	// the claim of it that would otherwise allow a comment is never read.
	ReadOnly bool
	// Person reports that the caller is a person or the coordinator reading
	// through the proxy (credsvc's person proxy). It is the only identity the
	// person-only calls are decided for, and it is always read-only, and REST-only unless Clone.
	Person bool
	// Orchestrator marks a Person that is the orchestrator daemon, the only
	// identity the landing reads are decided for.
	Orchestrator bool
	// Clone lets a Person fetch over git (#7129); only an operator's call sets it.
	Clone bool
	// ContextRepos are the run's context repositories in the provider-qualified
	// canonical form (the fcr claim, no ref): Decide serves a fetch of a listed
	// repository and refuses everything else (B1).
	ContextRepos []string
}

// PRFacts are what the service read for itself about the pull request a write
// names: the facts come from the API and never from the request (G12). For a
// create there is no pull request to read yet and the fields are zero - the
// source a create names is checked in its body, against the run's own branch
// and repository.
type PRFacts struct {
	// Call is the write being made: CallPRCreate, CallPRUpdate or
	// CallPRComment.
	Call Call
	// Number is the pull request the write names, 0 for a create.
	Number int
	// SourceRepo is the pull request's source repository as the API reports
	// it ("workspace/slug", a fork's workspace when it is one).
	SourceRepo string
	// SourceBranch is the source branch the API reports. On a fork with a
	// branch of the same name it equals the run's branch, which is why the
	// repository is checked and not only the branch.
	SourceBranch string
	// Destination is the destination branch the pull request has now. A
	// write may not move it.
	Destination string
}

// Verdict is an answer: allowed, or refused with the class it was refused by.
// Reason is one of the classes above for a refusal, and the git kind or the
// REST call's name for an allow, so a line of audit says what the run did
// without repeating anything the caller wrote (G7).
type Verdict struct {
	Allow  bool
	Reason string
}

// Classify names one request. path is the request's ESCAPED path
// (net/url's URL.EscapedPath) without its query string, because this is where
// an encoded separator has to be refused and a decoded path has already lost
// the difference. query is the request's parsed query.
//
// The two forms are the ones the Bitbucket adapter and git put on the wire:
// git on bitbucket.org ("/{workspace}/{repo}.git/info/refs?service=…",
// "/{workspace}/{repo}.git/git-upload-pack", "…/git-receive-pack"), and the
// REST API under its /2.0 root ("/repositories/{workspace}/{repo}/…", which
// the adapter's BaseURL is). A leading "/2.0" is accepted on the REST form
// and means nothing: every part of the upstream URL is rebuilt from what this
// function returns.
//
// A workspace and a repository are one path segment each, because that is
// what the Bitbucket adapter can address at all: gitprov.SplitRepo refuses a
// repository that is not "owner/name", so a nested path names no repository
// any job account could carry and is refused here rather than guessed at.
//
// It refuses anything it cannot name - another repository's path, a REST
// route the adapter never calls (/workspaces, pipelines, a merge, an approve),
// a git path spelled in a way whose segments depend on who decodes them - and
// every refusal is a *Refusal naming its class.
func Classify(method, path string, query url.Values) (Request, error) {
	if !strings.HasSuffix(path, "/") {
		return classifyPath(method, path, query)
	}
	// A source listing is the one route the adapter spells with a trailing "/"
	// (bitbucket srcListingURL). One is stripped and anything but a GET src read
	// is refused, so "//" and every other route keep their refusal. The
	// path's own refusal is kept so a bad query says so.
	req, err := classifyPath(method, strings.TrimSuffix(path, "/"), query)
	if err != nil {
		return Request{}, err
	}
	if req.Call != CallSrcRead {
		return Request{}, &Refusal{Reason: ReasonPathMalformed}
	}
	req.Listing = true
	return req, nil
}

func classifyPath(method, path string, query url.Values) (Request, error) {
	segs, err := pathSegments(path)
	if err != nil {
		return Request{}, err
	}
	if segs[0] == apiRootSegment && len(segs) > 1 && (segs[1] == "repositories" || segs[1] == "user") {
		// The API root the adapter's BaseURL is (https://api.bitbucket.org/2.0):
		// a REST request that reached the proxy through the adapter's own
		// client carries it. It is the only segment dropped anywhere, and it
		// is dropped rather than kept so the two spellings of the same call
		// classify alike - the upstream URL is rebuilt from the parts either
		// way and never from this path.
		//
		// It is dropped only in front of the two route heads the API has
		// below it, because a workspace may be named "2.0": positional
		// stripping would read a git fetch of bitbucket/2.0/sandbox as a REST
		// path and refuse a repository the policy can admit.
		segs = segs[1:]
	}
	switch {
	case segs[0] == "repositories":
		// A workspace may be named "repositories", which is also the REST
		// route head. The two readings cannot both apply to one path: git's
		// action endpoints are POSTs on three segments while the REST call
		// spelled at those segments is the repository read, which is a GET,
		// and git's info/refs GET needs two segments no REST route takes for
		// the same repository. So the git shape is asked first and the REST
		// routes only when it does not match, and neither reading can hide a
		// request from the other. git-lfs's route is a third reading of the
		// same two repository segments and is asked with the first: its
		// "info/lfs/objects" tail is no REST route either.
		if gitShape(method, segs) || lfsShape(segs) {
			return classifyGit(method, segs, query)
		}
		return classifyREST(method, segs[1:], query)
	case len(segs) == 1 && segs[0] == "user":
		return classifyUser(method, query)
	}
	return classifyGit(method, segs, query)
}

// gitShape reports whether the segments are one of git's two request shapes,
// before the repository is looked at: a four-segment .../info/refs GET, or a
// three-segment .../git-upload-pack or .../git-receive-pack POST. The method is
// part of the shape, because it is what keeps the two readings of a path that
// begins with "repositories" apart.
func gitShape(method string, segs []string) bool {
	switch {
	case len(segs) == 4 && segs[2] == "info" && segs[3] == "refs":
		return method == http.MethodGet
	case len(segs) == 3 && (segs[2] == "git-upload-pack" || segs[2] == "git-receive-pack"):
		return method == http.MethodPost
	}
	return false
}

// apiRootSegment is Bitbucket's API version segment, the first segment of every
// REST path the adapter sends.
const apiRootSegment = "2.0"

// classifyUser reads GET /user, the one call the adapter makes that names no
// repository: it asks the API which user the token belongs to, so that
// Fugaro's own comments can be told from other people's.
func classifyUser(method string, query url.Values) (Request, error) {
	if method != http.MethodGet || len(query) != 0 {
		return Request{}, &Refusal{Reason: ReasonCallNotAllowed}
	}
	return Request{Kind: KindREST, Call: CallUser}, nil
}

// pathSegments splits a path into the segments the classification is written
// against, refusing every spelling whose meaning depends on the reader. The
// refusals are the point of it: "%2F" in a path segment is a separator to one
// server and a name to the next, "." and ".." are two names to the proxy and
// one step elsewhere, and a percent-escape is a way to write a byte the rules
// never saw.
func pathSegments(path string) ([]string, error) {
	if path == "" || !strings.HasPrefix(path, "/") {
		return nil, &Refusal{Reason: ReasonPathMalformed}
	}
	if hasEncodedSeparator(path) {
		// Refused before decoding rather than decoded into a separator: a
		// request whose repository changes with the decoder is not one the
		// rules may decide on.
		return nil, &Refusal{Reason: ReasonPathMalformed}
	}
	decoded, err := url.PathUnescape(path)
	if err != nil {
		return nil, &Refusal{Reason: ReasonPathMalformed}
	}
	if strings.ContainsRune(decoded, '\\') {
		// A backslash is a separator to some servers and a plain character
		// to others; Bitbucket's paths have none, so a path carrying one is
		// refused rather than read as a name.
		return nil, &Refusal{Reason: ReasonPathMalformed}
	}
	for i := 0; i < len(decoded); i++ {
		if decoded[i] < 0x20 || decoded[i] == 0x7f {
			return nil, &Refusal{Reason: ReasonPathMalformed}
		}
	}
	segs := strings.Split(strings.TrimPrefix(decoded, "/"), "/")
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return nil, &Refusal{Reason: ReasonPathMalformed}
		}
	}
	return segs, nil
}

// hasEncodedSeparator reports whether path spells a separator in percent
// notation. Only the two separators are looked for: every other escape is
// decoded and held to the same rules as the character it stands for, which is
// what makes "repo%2Ename" the repository "repo.name" and "..%2E" no
// repository at all.
func hasEncodedSeparator(path string) bool {
	for i := 0; i+3 <= len(path); i++ {
		if path[i] != '%' {
			continue
		}
		hi, lo := lowerHex(path[i+1]), lowerHex(path[i+2])
		if (hi == '2' && lo == 'f') || (hi == '5' && lo == 'c') {
			return true
		}
	}
	return false
}

func lowerHex(c byte) byte {
	if 'A' <= c && c <= 'F' {
		return c + 'a' - 'A'
	}
	return c
}

// classifyGit reads the two git services on bitbucket.org, and git-lfs's route
// beside them. The action is what tells a push from a fetch and nothing else
// does: both services take a POST and both begin with an info/refs GET.
func classifyGit(method string, segs []string, query url.Values) (Request, error) {
	if lfsShape(segs) {
		return classifyLFS(method, segs, query)
	}
	if !gitShape(method, segs) {
		return Request{}, &Refusal{Reason: ReasonCallNotAllowed}
	}
	if len(segs) == 3 {
		if len(query) != 0 {
			return Request{}, &Refusal{Reason: ReasonCallNotAllowed}
		}
		kind := KindFetch
		if segs[2] == "git-receive-pack" {
			kind = KindPush
		}
		return finishGit(kind, segs[0], segs[1], nil)
	}
	// The service parameter is the whole of git's query here, and it is read
	// strictly: a second parameter cannot reach the upstream URL because only
	// this one is carried.
	service, err := only(query, "service")
	if err != nil || len(service["service"]) != 1 {
		return Request{}, &Refusal{Reason: ReasonCallNotAllowed}
	}
	var kind Kind
	switch service.Get("service") {
	case "git-upload-pack":
		kind = KindFetch
	case "git-receive-pack":
		kind = KindAdvertisement
	default:
		return Request{}, &Refusal{Reason: ReasonCallNotAllowed}
	}
	return finishGit(kind, segs[0], segs[1], service)
}

// finishGit canonicalises the repository of a git request and returns it with
// the query the caller may forward. A repository that is not "owner/name" -
// the only shape a Bitbucket job account can name - is refused here.
func finishGit(kind Kind, workspace, repo string, query url.Values) (Request, error) {
	canonical, err := canonicalRepo(workspace, repo)
	if err != nil {
		return Request{}, &Refusal{Reason: ReasonCallNotAllowed}
	}
	return Request{Kind: kind, Repo: canonical, Query: query}, nil
}

// lfsShape reports whether the segments are git-lfs's object route: a
// repository and then "info/lfs/objects/<what>". It is a shape of its own and
// not a case of gitShape, because what follows it is decided by the method:
// git's route has no "objects" segment at all and this one has no "info/refs"
// and no action segment, so the two cannot both match one path.
func lfsShape(segs []string) bool {
	return len(segs) == 6 && segs[2] == "info" && segs[3] == "lfs" && segs[4] == "objects"
}

// classifyLFS reads git-lfs's two reads: the batch call a client opens with
// (POST .../objects/batch) and the download of one object that call named
// (GET .../objects/<oid>). Both are reads of the run's own repository's objects,
// so both are KindFetch and the rule that decides them is Decide's - this
// function names the request and adds no rule of its own (R4, U2).
//
// What it does not name is as deliberate as what it does. git-lfs's writes are
// refused: the object upload is a PUT to the very path the download GETs, the
// locks are POSTs under .../info/lfs/locks/, and an upload's batch is this
// same POST with another operation in its body. The first two are refused here
// - a method or a path this file does not name - and the third is refused by
// the rule that decides the call (Decide), because the path cannot tell the two
// batches apart and the body is what does (ReadLFSBatch, LFSOperation). A run
// pushes its branch through git-receive-pack, where the rules decide the refs
// on the update request git sends in front of the pack, and an object upload
// has no update request to decide on at all - so accepting one would be
// forwarding a write nothing checked. A lock call is refused for a second
// reason: git-lfs is never asked for one by anything this tree runs, so a call
// to it is a call nobody decided on carrying.
//
// The method is part of the shape rather than something read afterwards: the
// same path spelled with another method is a request this file has not decided
// about, and that is the one answer it never gives.
func classifyLFS(method string, segs []string, query url.Values) (Request, error) {
	if len(query) != 0 {
		// git-lfs sends no query on either call, and the one parameter a
		// caller could append is one this file would have to decide about.
		return Request{}, &Refusal{Reason: ReasonCallNotAllowed}
	}
	what := segs[5]
	switch {
	case method == http.MethodPost && what == "batch":
		return finishLFS(LFSBatch, segs[0], segs[1], "")
	case method == http.MethodGet && what != "batch" && validHash(what):
		return finishLFS(LFSObject, segs[0], segs[1], what)
	}
	return Request{}, &Refusal{Reason: ReasonCallNotAllowed}
}

// finishLFS canonicalises the repository a git-lfs request names and returns
// the call with it, exactly as finishGit does for a ref: a repository that is
// not "owner/name" is refused here and never repaired into one.
func finishLFS(kind LFSKind, workspace, repo, oid string) (Request, error) {
	canonical, err := canonicalRepo(workspace, repo)
	if err != nil {
		return Request{}, &Refusal{Reason: ReasonCallNotAllowed}
	}
	return Request{Kind: KindFetch, Repo: canonical, LFS: kind, OID: oid}, nil
}

// classifyREST reads the REST paths the Bitbucket adapter calls, given the
// path's segments after "/repositories". Each shape is the adapter's own
// (internal/gitprov/bitbucket): the repository, a commit, the pull-request
// list with its q= query, one pull request, its comments, the default
// reviewers, and the three writes of a run's own pull request. Everything else
// - /workspaces, the pipelines and settings routes, merge, approve, decline -
// is refused, and so is a route spelled with the wrong method.
func classifyREST(method string, segs []string, query url.Values) (Request, error) {
	if len(segs) < 2 {
		return Request{}, &Refusal{Reason: ReasonCallNotAllowed}
	}
	repo, err := canonicalRepo(segs[0], segs[1])
	if err != nil {
		return Request{}, &Refusal{Reason: ReasonCallNotAllowed}
	}
	tail := segs[2:]
	switch {
	case len(tail) == 0 && method == http.MethodGet:
		return restCall(CallRepoRead, repo, 0, query)
	case len(tail) == 2 && tail[0] == "commit" && method == http.MethodGet && validHash(tail[1]):
		req, err := restCall(CallCommitRead, repo, 0, query)
		if err != nil {
			return Request{}, err
		}
		// The revision is a part of the call the route has to rebuild upstream,
		// so it is carried beside the call's name (Rev).
		req.Rev = tail[1]
		return req, nil
	case len(tail) == 3 && tail[0] == "commit" && tail[2] == "statuses" && method == http.MethodGet && validHash(tail[1]):
		return revCall(CallCommitStatuses, repo, tail[1], query)
	case len(tail) == 2 && tail[0] == "commits" && method == http.MethodGet && validHash(tail[1]):
		return revCall(CallCommitList, repo, tail[1], query)
	case len(tail) == 2 && tail[0] == "diffstat" && method == http.MethodGet && validHashPair(tail[1]):
		return revCall(CallDiffstat, repo, tail[1], query)
	case len(tail) == 2 && tail[0] == "file-conflicts" && method == http.MethodGet && validHashPair(tail[1]):
		return revCall(CallFileConflicts, repo, tail[1], query)
	case len(tail) >= 1 && tail[0] == "pullrequests":
		return classifyPullRequest(method, repo, tail[1:], query)
	case len(tail) == 1 && tail[0] == "effective-default-reviewers" && method == http.MethodGet:
		return restCall(CallDefaultReviewers, repo, 0, query)
	case len(tail) >= 2 && tail[0] == "src" && method == http.MethodGet:
		req, err := restCall(CallSrcRead, repo, 0, query)
		if err != nil {
			return Request{}, err
		}
		req.Rev = tail[1]
		req.Path = strings.Join(tail[2:], "/")
		return req, nil
	case len(tail) == 2 && tail[0] == "refs" && tail[1] == "branches" && method == http.MethodGet:
		return restCall(CallBranchList, repo, 0, query)
	case len(tail) == 1 && tail[0] == "refs" && method == http.MethodGet:
		return restCall(CallRefList, repo, 0, query)
	}
	return Request{}, &Refusal{Reason: ReasonCallNotAllowed}
}

// classifyPullRequest reads the pull-request routes, given the segments after
// "pullrequests".
func classifyPullRequest(method string, repo string, rest []string, query url.Values) (Request, error) {
	switch {
	case len(rest) == 0:
		if method == http.MethodGet {
			return restCall(CallPRList, repo, 0, query)
		}
		if method == http.MethodPost {
			return restCall(CallPRCreate, repo, 0, query)
		}
	case len(rest) == 1:
		number, ok := pullRequestNumber(rest[0])
		if !ok {
			break
		}
		if method == http.MethodGet {
			return restCall(CallPRRead, repo, number, query)
		}
		if method == http.MethodPut {
			return restCall(CallPRUpdate, repo, number, query)
		}
	case len(rest) == 2 && rest[1] == "comments":
		number, ok := pullRequestNumber(rest[0])
		if !ok {
			break
		}
		if method == http.MethodGet {
			return restCall(CallCommentList, repo, number, query)
		}
		if method == http.MethodPost {
			return restCall(CallPRComment, repo, number, query)
		}
	}
	return Request{}, &Refusal{Reason: ReasonCallNotAllowed}
}

// restCall builds a REST request, holding its query to the parameters that
// call may carry. What it returns is a fresh set built from the allowed names,
// so no parameter the caller invented - and no second value under an allowed
// name - can reach the upstream URL (G13).
func restCall(call Call, repo string, number int, query url.Values) (Request, error) {
	allowed, err := only(query, allowedParams(call)...)
	if err != nil {
		return Request{}, err
	}
	return Request{Kind: KindREST, Repo: repo, Call: call, PR: number, Query: allowed}, nil
}

func revCall(call Call, repo, rev string, query url.Values) (Request, error) {
	req, err := restCall(call, repo, 0, query)
	if err != nil {
		return Request{}, err
	}
	req.Rev = rev
	return req, nil
}

// allowedParams are the query parameters one call may carry: exactly the ones
// the adapter's own code sends it. The pull-request list carries its BBQL
// filter, the comment list and the default reviewers carry the pagination
// Bitbucket's own next links use, and no other call carries anything.
func allowedParams(call Call) []string {
	switch call {
	case CallPRList:
		return []string{"q"}
	case CallCommentList, CallDefaultReviewers:
		return []string{"pagelen", "page"}
	case CallSrcRead:
		return []string{"pagelen", "page", "max_depth"}
	case CallBranchList, CallRefList:
		return []string{"q", "pagelen", "page"}
	case CallDiffstat:
		return []string{"topic", "pagelen", "page"}
	case CallFileConflicts, CallCommitStatuses:
		return []string{"pagelen", "page"}
	case CallCommitList:
		return []string{"pagelen"}
	}
	return nil
}

// maxQueryValueBytes bounds one carried query value. A BBQL filter is a
// branch name and a repository in a sentence of a few hundred bytes
// (bitbucket.find), so this is not a limit on real traffic: it is the bound
// that keeps a caller from making the proxy carry a megabyte of its own text
// upstream under a name the rules allowed.
const maxQueryValueBytes = 1024

// only returns the parameters of query that are in allowed, and refuses a
// query that carries anything else - an unknown name, a repeated one, a value
// that is not the shape the call sends. It is the one place a request's query
// is read, and what it returns is always a new set.
func only(query url.Values, allowed ...string) (url.Values, error) {
	if len(query) == 0 {
		return nil, nil
	}
	out := url.Values{}
	for _, name := range allowed {
		values, ok := query[name]
		if !ok {
			continue
		}
		if len(values) != 1 {
			return nil, &Refusal{Reason: ReasonCallNotAllowed}
		}
		value := values[0]
		if err := validParam(name, value); err != nil {
			return nil, err
		}
		out[name] = []string{value}
	}
	if len(out) != len(query) {
		return nil, &Refusal{Reason: ReasonCallNotAllowed}
	}
	return out, nil
}

// validParam holds one carried value to the shape its call sends: a count is
// digits, a page is a count or Bitbucket's opaque cursor (at most 64 of
// [A-Za-z0-9_-], nothing a path, query or escape could use), a BBQL filter is
// bounded text with no control character.
func validParam(name, value string) error {
	switch name {
	case "page":
		if value == "" || len(value) > 64 || strings.ContainsFunc(value, notCursorByte) {
			return &Refusal{Reason: ReasonCallNotAllowed}
		}
	case "topic":
		if value != "true" {
			return &Refusal{Reason: ReasonCallNotAllowed}
		}
	case "pagelen", "max_depth":
		if value == "" || len(value) > 9 || strings.Trim(value, "0123456789") != "" {
			return &Refusal{Reason: ReasonCallNotAllowed}
		}
	default:
		if len(value) > maxQueryValueBytes || strings.ContainsFunc(value, isControl) {
			return &Refusal{Reason: ReasonCallNotAllowed}
		}
	}
	return nil
}

func notCursorByte(r rune) bool {
	return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' && r != '-'
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f }

// validHash holds a value this file carries out of the caller's path as a
// name-less hash to the shape one has: lower-case hex, in the widths git's
// hashes have (7, git's shortest abbreviation, through 64, a SHA-256). The two
// values taken that way are the commit route's revision - the adapter resolves
// an abbreviated pull-request head hash to its full one
// (bitbucket.resolveFullHash) and asks for nothing else - and git-lfs's object
// id, which a client writes exactly as the server's batch answer gave it. A
// value that is not a hash would be a name this proxy decided on without
// knowing what it names. Upper case is not accepted, and never needs to be:
// both callers write what they read, and Bitbucket answers lower case.
func validHash(v string) bool {
	if len(v) < 7 || len(v) > 64 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// validHashPair is two hashes joined by "..".
func validHashPair(v string) bool {
	head, base, ok := strings.Cut(v, "..")
	return ok && validHash(head) && validHash(base)
}

// pullRequestNumber reads a pull request's id off the path. An id is a
// positive number and nothing else: strconv would take "+1" and "-1", and a
// pull request the caller reaches by a spelling the API may not read the same
// way is a pull request the rules did not check.
func pullRequestNumber(s string) (int, bool) {
	if s == "" || len(s) > 9 || strings.Trim(s, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// canonicalRepo is the repository a request names, in the one spelling the
// policy, the job account and the launcher all use
// (projectpolicy.Canonical: "bitbucket/acme/sandbox", lower-cased, without a
// trailing ".git"). A workspace and a repository that do not make one are
// refused; they are never repaired into one.
func canonicalRepo(workspace, repo string) (string, error) {
	return projectpolicy.Canonical("bitbucket", workspace+"/"+repo)
}

// Decide answers for a classified request. repo is the calling job account's
// repository (JobAccount.Repo, canonical: G3's binding is that the request
// names it and no other), and block is the published bitbucket_token node, or
// nil when the project has published none.
//
// The order is the rules' own: the installation must proxy this repository
// before anything else is considered, then the request must be about the
// repository the job account is, and only then the action. A fetch and a ref
// advertisement - the receive-pack one included, since it moves no ref - are
// allowed there. A push is decided on the refs the caller read with
// ReadUpdateRequest, ref by ref, before any pack byte is forwarded (G2). A
// write from a read-only identity is refused before either, and the reads it
// makes are allowed exactly as any other caller's: reading is what that
// identity is for.
func Decide(req Request, id Identity, repo string, block *projectpolicy.BitbucketToken) Verdict {
	v, _ := DecideIn(context.Background(), nil, nil, req, id, repo, block) // no resolver, no error
	return v
}

// DecideIn is Decide with project patterns decided by r. A resolver's error
// refuses and is returned, so the caller can say the lookup failed.
func DecideIn(ctx context.Context, r projectpolicy.ProjectResolver, pins map[string]string, req Request, id Identity, repo string, block *projectpolicy.BitbucketToken) (Verdict, error) {
	refused := Verdict{Reason: ReasonNotAdmitted}
	if block == nil {
		return refused, nil
	}
	if ok, err := projectpolicy.AdmitRepoIn(ctx, r, block.AllowRepos, pins, repo); err != nil || !ok {
		return refused, err
	}
	if !block.Proxy {
		return Verdict{Reason: ReasonProxyOff}, nil
	}
	context := false
	if id.Person || req.Kind != KindREST || req.Call != CallUser {
		// GET /user is the one call that names no repository: it asks the
		// API who the token is, and every other call is about a repository
		// that must be this job account's. A person is bound to one
		// repository like everything else and may not ask who the token is.
		if req.Repo == "" || req.Repo != repo {
			// The own-repository comparison is asked first, so a context list
			// naming the run's own repository changes nothing for it.
			if id.Person || req.Repo == "" || !slices.Contains(id.ContextRepos, req.Repo) {
				return Verdict{Reason: ReasonOtherRepository}, nil
			}
			context = true
			if ok, err := projectpolicy.AdmitRepoIn(ctx, r, block.AllowRepos, pins, req.Repo); err != nil || !ok {
				return refused, err
			}
		}
	}
	// A git-lfs batch call is the one fetch whose body says which call it is: a
	// download's batch and an upload's are the same POST to the same path. An
	// upload is decided as a push to the ref it names, before a token is chosen
	// and so before bitbucket.org can answer with upload actions.
	if req.LFS == LFSBatch && req.LFSOperation != LFSOperationDownload {
		return decideLFSUpload(req, id, context), nil
	}
	if context {
		// A context repository is read-only whatever the token could do: the
		// LFS check above and this switch still run, and nothing allows early.
		switch req.Kind {
		case KindFetch:
			return Verdict{Allow: true, Reason: string(KindFetch)}, nil
		case KindAdvertisement, KindPush:
			return Verdict{Reason: ReasonContextReadOnly}, nil
		}
		return Verdict{Reason: ReasonCallNotAllowed}, nil
	}
	switch req.Kind {
	case KindFetch, KindAdvertisement:
		if id.Person && !(id.Clone && req.Kind == KindFetch) {
			return Verdict{Reason: ReasonCallNotAllowed}, nil
		}
		// Both are reads of the run's own repository, and the push that may
		// follow the advertisement is decided at its POST (G2). A review run
		// is allowed both: it may fetch, and the advertisement returns what a
		// fetch of the same repository returns.
		return Verdict{Allow: true, Reason: string(req.Kind)}, nil
	case KindPush:
		if id.ReadOnly {
			return Verdict{Reason: ReasonReadOnly}, nil
		}
		return decidePush(req, id), nil
	case KindREST:
		if req.Call.personOnly() && !id.Person || req.Call.orchestratorOnly() && !id.Orchestrator {
			return Verdict{Reason: ReasonCallNotAllowed}, nil
		}
		if req.Call == CallDefaultReviewers && (id.Person || id.ReadOnly || id.Branch == "") {
			return Verdict{Reason: ReasonCallNotAllowed}, nil
		}
		if id.ReadOnly && req.Call.writes() {
			// The review-only job is served a read-only credential on every
			// other route, and its fpr names the pull requests it REVIEWS -
			// so the comment rule is the write its claims would otherwise
			// allow, and the class is the only fact that tells this identity
			// from a review-mode run of a per-repository job, which keeps its
			// token and the comments its fpr names. Every write is refused
			// here for that one reason: which writes a caller may make is one
			// question, asked in one place.
			return Verdict{Reason: ReasonReadOnly}, nil
		}
		return Verdict{Allow: true, Reason: string(req.Call)}, nil
	}
	return Verdict{Reason: ReasonCallNotAllowed}, nil
}

// decideLFSUpload answers for a batch that is not a download. An upload
// passes exactly where a push to the ref its body names would: a context
// repository, a person, a read-only identity, a body naming no ref and any
// other operation are refused as calls this route does not carry.
func decideLFSUpload(req Request, id Identity, context bool) Verdict {
	if req.LFSOperation != LFSOperationUpload || context || id.Person || id.ReadOnly || id.Branch == "" || req.LFSRef == "" {
		return Verdict{Reason: ReasonCallNotAllowed}
	}
	// The new id only has to be non-zero: an upload moves no ref, so it is
	// never the deletion decidePush refuses.
	return decidePush(Request{UpdatesRead: true, Updates: []RefUpdate{{Ref: req.LFSRef, New: "1"}}}, id)
}

// decidePush answers for a push: its refs are the whole of the decision, and
// the run may move one ref, refs/heads/<fb>, and only with an id that is not
// the zero id. A force-push to that ref is allowed - the run owns its branch
// (G2) - and git's flush-only probe, which moves nothing, is passed as the
// no-op it is.
func decidePush(req Request, id Identity) Verdict {
	if !req.UpdatesRead {
		return Verdict{Reason: ReasonPushUnread}
	}
	if id.Branch == "" {
		return Verdict{Reason: ReasonNoRunBranch}
	}
	want := "refs/heads/" + id.Branch
	for _, u := range req.Updates {
		switch {
		case strings.Trim(u.New, "0") == "":
			return Verdict{Reason: ReasonRefDelete}
		case strings.HasPrefix(u.Ref, "refs/tags/"):
			return Verdict{Reason: ReasonTagRef}
		case u.Ref != want:
			return Verdict{Reason: ReasonOtherRef}
		}
	}
	return Verdict{Allow: true, Reason: string(KindPush)}
}

// CheckPRWrite answers for a pull-request write: a create, an update (which
// is also how a pull request is made ready and given reviewers), or a comment.
// pr is what the service read for itself with the bundle's token, and body is
// the body the caller is about to send.
//
// A write is allowed when the pull request is the run's own - its source
// repository is the run's and its source branch is fb - or, for a comment
// only, when its number is one fpr names (G12: a review run comments on the
// pull requests it reviews, which live in other repositories). A create names
// fb and the run's repository as its source, since there is no pull request
// to read yet. No write may move a pull request's destination, and the calls
// that would merge, approve or decline one are not calls this proxy names at
// all (Classify).
func CheckPRWrite(pr PRFacts, body []byte, id Identity, repo string) Verdict {
	switch pr.Call {
	case CallPRCreate:
		return checkPRCreate(body, id, repo)
	case CallPRUpdate, CallPRComment:
	default:
		return Verdict{Reason: ReasonCallNotAllowed}
	}
	keys, ok := readWriteBody(body)
	if !ok {
		return Verdict{Reason: ReasonBodyMalformed}
	}
	destination := keys.destination()
	if (destination.branch != "" && destination.branch != pr.Destination) ||
		(destination.repo != "" && !sameRepo(destination.repo, repo)) {
		return Verdict{Reason: ReasonDestinationChange}
	}
	if id.Branch != "" && pr.SourceBranch == id.Branch && sameRepo(pr.SourceRepo, repo) {
		return Verdict{Allow: true, Reason: string(pr.Call)}
	}
	if pr.Call == CallPRComment && slices.Contains(id.PRs, pr.Number) {
		return Verdict{Allow: true, Reason: string(pr.Call)}
	}
	return Verdict{Reason: ReasonOtherPullRequest}
}

// checkPRCreate answers for a create, whose source the body names: the branch
// must be fb - a create with no fb is a review or artifact run's, and such a
// run opens no pull request - and a source repository, when the body names
// one, must be the run's own. A create that names a fork as its source would
// open the run's work from a repository the run never pushed to.
func checkPRCreate(body []byte, id Identity, repo string) Verdict {
	keys, ok := readWriteBody(body)
	if !ok {
		return Verdict{Reason: ReasonBodyMalformed}
	}
	if id.Branch == "" {
		return Verdict{Reason: ReasonNoRunBranch}
	}
	source := keys.source()
	if source.branch != id.Branch || (source.repo != "" && !sameRepo(source.repo, repo)) {
		return Verdict{Reason: ReasonSourceMismatch}
	}
	return Verdict{Allow: true, Reason: string(CallPRCreate)}
}

// sameRepo reports whether a repository the API reports ("workspace/slug",
// whatever case it was written in) is the canonical one the job account
// carries. Anything that is not "workspace/slug" is not it: the comparison is
// the canonicalisation, so a value the policy could not have named matches
// nothing.
func sameRepo(reported, canonical string) bool {
	if reported == "" {
		return false
	}
	c, err := projectpolicy.Canonical("bitbucket", reported)
	return err == nil && c == canonical
}

// writeBody is the part of a pull-request write's body the rules read: the
// source a create names, and the destination no write may move.
type writeBody struct {
	Source      *writeEndpoint `json:"source"`
	Destination *writeEndpoint `json:"destination"`
}

type writeEndpoint struct {
	Branch     *struct{ Name string } `json:"branch"`
	Repository *struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}

func (w *writeBody) source() (out struct{ branch, repo string }) {
	if w.Source == nil {
		return out
	}
	return endpointParts(w.Source)
}

// destination is the destination the body names, either half of it empty when
// it names none: the branch a write would move the pull request to, and the
// repository it would move it into. Both are checked, because either one
// moved is the destination moved.
func (w *writeBody) destination() struct{ branch, repo string } {
	if w.Destination == nil {
		return struct{ branch, repo string }{}
	}
	return endpointParts(w.Destination)
}

func endpointParts(e *writeEndpoint) (out struct{ branch, repo string }) {
	if e.Branch != nil {
		out.branch = e.Branch.Name
	}
	if e.Repository != nil {
		out.repo = e.Repository.FullName
	}
	return out
}

// readWriteBody parses a write's body: the JSON object the adapter sends, with
// no key named twice anywhere in it, in one spelling. Two values under one key
// is the one shape where the value the rules check and the value Bitbucket
// acts on can differ - Go's decoder keeps the last, another parser may keep
// the first - so a body that carries one is refused rather than read, and the
// same goes for two keys that differ only in case and for a key the rules read
// spelled in another case (see foldKey and readKeys).
//
// A body that is not an object at all - null, an array, a string, a number -
// is refused too: json.Unmarshal reads every one of them into this struct as
// "nothing was named", which is exactly what a body with no destination to
// move looks like.
func readWriteBody(body []byte) (*writeBody, bool) {
	var w writeBody
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return &w, true
	}
	if trimmed[0] != '{' {
		return nil, false
	}
	if !objectWithoutDuplicateKeys(trimmed) {
		return nil, false
	}
	if err := json.Unmarshal(trimmed, &w); err != nil {
		return nil, false
	}
	return &w, true
}

var (
	// ErrLFSBatchTooLarge is a git-lfs batch body larger than the bound the
	// caller set: the batch a client sends is a small JSON document, and a
	// body that needs more than the bound is not one this proxy carries.
	ErrLFSBatchTooLarge = errors.New("the git-lfs batch body is larger than the allowed size")
	// ErrLFSBatchMalformed is a git-lfs batch body that is not exactly one
	// JSON object naming no key twice, or that carries no operation: what the
	// call IS is the operation, so a body this file cannot read one out of is
	// a call it has not decided about.
	ErrLFSBatchMalformed = errors.New("the git-lfs batch body is not a JSON object with an operation")
)

// ReadLFSBatch reads the operation a git-lfs batch call names out of its body,
// and returns the body as consumed, byte for byte, so the caller forwards it
// unchanged once the rules have allowed the call.
//
// It reads the body because git-lfs's path does not say which call this is: a
// download's batch and an upload's are the same POST to
// .../info/lfs/objects/batch, and the operation in the body is the whole of
// the difference (R4). The operation is returned rather than judged here -
// Decide is where a call is refused - and the body is read the way the pull
// request writes' bodies are: one JSON object, no key named twice, every key
// the rules read spelled exactly as the protocol spells it (readKeys).
//
// max bounds the bytes this takes from r, and a body larger than it is refused
// rather than held. On refusal the returned bytes are nil: a caller that
// forwarded what was read before the refusal would be forwarding a request
// nobody finished checking.
func ReadLFSBatch(r io.Reader, max int) (string, []byte, error) {
	if max <= 0 {
		return "", nil, ErrLFSBatchTooLarge
	}
	body, err := io.ReadAll(io.LimitReader(r, int64(max)+1))
	if err != nil {
		return "", nil, ErrLFSBatchMalformed
	}
	if len(body) > max {
		return "", nil, ErrLFSBatchTooLarge
	}
	operation, ok := lfsBatchOperation(body)
	if !ok {
		return "", nil, ErrLFSBatchMalformed
	}
	return operation, body, nil
}

// lfsBatchOperation reads the operation out of a git-lfs batch body. The body
// must be one JSON object - git-lfs sends one, and a body that is not one has
// no operation to read - and it is read with the same strictness as a pull
// request write's: a duplicate key is refused because the parser on the other
// side may keep the first value where this one keeps the last, which is how an
// upload could be smuggled past a check that read a download.
func lfsBatchOperation(body []byte) (string, bool) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", false
	}
	if !objectWithoutDuplicateKeys(trimmed) {
		return "", false
	}
	var b struct {
		Operation string `json:"operation"`
	}
	if err := json.Unmarshal(trimmed, &b); err != nil {
		return "", false
	}
	return b.Operation, true
}

// LFSBatchRef reads ref.name out of a batch body ReadLFSBatch has already
// accepted, "" when it names none or the body is not that shape.
func LFSBatchRef(body []byte) string {
	var b struct {
		Ref *struct {
			Name string `json:"name"`
		} `json:"ref"`
	}
	if json.Unmarshal(body, &b) != nil || b.Ref == nil {
		return ""
	}
	return b.Ref.Name
}

// objectWithoutDuplicateKeys reports whether body is exactly one JSON value
// that names no object key twice. A decoder's own decoder keeps the last of
// two values silently, which is what this walks around: every object's keys
// are collected as they are read, folded the way a decoder may fold them.
func objectWithoutDuplicateKeys(body []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(body))
	if !scanValue(dec) {
		return false
	}
	_, err := dec.Token()
	return err == io.EOF // nothing after the value
}

// readKeys are the keys the rules read a body by, each in the one spelling the
// sender writes it: the fields of a pull-request write's body, which
// bitbucket.Provider sends (G12), and the operation of a git-lfs batch call
// (R4). A body that spells one of them in any other case is refused:
// json.Unmarshal matches a field name case-insensitively and the API on the
// other side may not, so a "DESTINATION" this file reads as absent is a
// destination the API may move, a "SOURCE" it reads as absent is a source a
// create may open from somewhere else, and an "OPERATION" it reads as a
// download is a batch the git-lfs server may read as one with no operation at
// all.
var readKeys = map[string]bool{
	"source": true, "destination": true, "branch": true,
	"name": true, "repository": true, "full_name": true,
	"operation": true, "ref": true,
}

// foldKey folds an object key the way a decoder's case-insensitive field
// matching may fold it, and reports whether the key is one this file can fold
// at all. Only ASCII is folded, which is every key a write body carries: a key
// with any other rune is refused rather than compared, because encoding/json
// folds a non-ASCII rune by its own orbit rule and a comparison written here
// would not be that rule.
func foldKey(name string) (string, bool) {
	for i := 0; i < len(name); i++ {
		if name[i] >= utf8.RuneSelf {
			return "", false
		}
	}
	return strings.ToLower(name), true
}

// scanValue walks one JSON value, refusing a duplicate key in any object
// inside it.
func scanValue(dec *json.Decoder) bool {
	tok, err := dec.Token()
	if err != nil {
		return false
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return true
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return false
			}
			name, ok := key.(string)
			if !ok {
				return false
			}
			folded, ok := foldKey(name)
			if !ok || seen[folded] {
				return false
			}
			seen[folded] = true
			if readKeys[folded] && name != folded {
				return false
			}
			if !scanValue(dec) {
				return false
			}
		}
		_, err := dec.Token() // the closing '}'
		return err == nil
	case '[':
		for dec.More() {
			if !scanValue(dec) {
				return false
			}
		}
		_, err := dec.Token() // the closing ']'
		return err == nil
	}
	return false
}
