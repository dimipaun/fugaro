package gitproxy

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const (
	// runBranch is the fb claim of the identity these tests decide for, and
	// jobRepo is the calling job account's repository (JobAccount.Repo): the
	// canonical, provider-qualified form the policy and the launcher use.
	runBranch = "fugaro/run-a"
	jobRepo   = "bitbucket/acme/sandbox"
	// otherRepo is another repository of the same installation, and forkRepo
	// is another workspace's repository with a branch of the same name as
	// this run's - the fork G12 refuses.
	otherRepo = "bitbucket/acme/other"
	forkRepo  = "someone-else/sandbox"
)

// admittedBlock is the published block of an installation that proxies this
// repository: the repository on the allow-list, and proxy on (G3).
func admittedBlock() *projectpolicy.BitbucketToken {
	return &projectpolicy.BitbucketToken{AllowRepos: []string{"bitbucket/acme/*"}, Proxy: true}
}

// runIdentity is the identity of a first run: a branch and no pull requests.
func runIdentity() Identity { return Identity{Run: "run-a", Branch: runBranch} }

// classify is Classify as the service calls it, on a whole URL: the escaped
// path and the parsed query, which is what the wire hands over.
func classify(t *testing.T, method, rawURL string) Request {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parsing %q: %v", rawURL, err)
	}
	req, err := Classify(method, u.EscapedPath(), u.Query())
	if err != nil {
		t.Fatalf("Classify(%s %s) = %v", method, rawURL, err)
	}
	return req
}

// refusedClass is the refusal Classify took, as its class.
func refusedClass(t *testing.T, method, rawURL string) string {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parsing %q: %v", rawURL, err)
	}
	_, err = Classify(method, u.EscapedPath(), u.Query())
	var refusal *Refusal
	if !errors.As(err, &refusal) {
		t.Fatalf("Classify(%s %s) = %v, want a refusal naming its class", method, rawURL, err)
	}
	return refusal.Reason
}

// TestRulesPushOnlyRunBranch is this task's red step: before the rules
// existed, a Decide that allowed everything let a push to refs/heads/main
// through. The run's own branch is the one ref a push may move, and a
// force-push to it is allowed: the run owns the branch, and telling a
// force-push from a fast-forward needs the object graph the proxy never reads
// (F11).
func TestRulesPushOnlyRunBranch(t *testing.T) {
	own := Request{
		Kind:        KindPush,
		Repo:        jobRepo,
		UpdatesRead: true,
		Updates:     []RefUpdate{{Old: oidA, New: oidB, Ref: "refs/heads/" + runBranch, HashLen: 40}},
	}
	if got := Decide(own, runIdentity(), jobRepo, admittedBlock()); !got.Allow {
		t.Fatalf("the run's own branch was refused: %q", got.Reason)
	}

	force := own
	force.Updates = []RefUpdate{{Old: oidB, New: oidA, Ref: "refs/heads/" + runBranch, HashLen: 40}}
	if got := Decide(force, runIdentity(), jobRepo, admittedBlock()); !got.Allow {
		t.Fatalf("a force-push to the run's own branch was refused: %q", got.Reason)
	}

	// A push that moves nothing is git's probe before a large chunked push,
	// and the rules pass it as the no-op it is (G13). A push whose update
	// request nobody read looks the same from here and must not be.
	probe := own
	probe.Updates = nil
	if got := Decide(probe, runIdentity(), jobRepo, admittedBlock()); !got.Allow {
		t.Fatalf("git's flush-only probe was refused: %q", got.Reason)
	}
	unread := probe
	unread.UpdatesRead = false
	if got := Decide(unread, runIdentity(), jobRepo, admittedBlock()); got.Allow || got.Reason != ReasonPushUnread {
		t.Fatalf("a push whose update request was never read = %+v, want %q", got, ReasonPushUnread)
	}

	for _, tc := range []struct {
		name string
		ref  string
		want string
	}{
		{"the base branch", "refs/heads/main", ReasonOtherRef},
		{"another run's branch", "refs/heads/fugaro/run-b", ReasonOtherRef},
		{"a ref that is not a branch", "refs/notes/commits", ReasonOtherRef},
		{"a branch whose name merely starts like fb", "refs/heads/" + runBranch + "-x", ReasonOtherRef},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := own
			req.Updates = []RefUpdate{{Old: oidA, New: oidB, Ref: tc.ref, HashLen: 40}}
			got := Decide(req, runIdentity(), jobRepo, admittedBlock())
			if got.Allow || got.Reason != tc.want {
				t.Fatalf("a push to %s = %+v, want %q", tc.ref, got, tc.want)
			}
		})
	}
}

// TestRulesPushThroughClassify drives a real push the way git does - the
// receive-pack advertisement, then the POST whose body is the update request -
// through Classify and Decide, rather than hand-building a Request. The
// advertisement carries no update request at all, so it is a read and not a
// push (G2); every push case elsewhere in this file starts at Decide.
func TestRulesPushThroughClassify(t *testing.T) {
	const pushURL = "https://bitbucket.org/acme/sandbox.git/git-receive-pack"

	advertisement := classify(t, "GET", "https://bitbucket.org/acme/sandbox.git/info/refs?service=git-receive-pack")
	if advertisement.Kind != KindAdvertisement {
		t.Fatalf("the receive-pack advertisement classified as %q, want %q", advertisement.Kind, KindAdvertisement)
	}
	if got := Decide(advertisement, runIdentity(), jobRepo, admittedBlock()); !got.Allow {
		t.Fatalf("the receive-pack advertisement = %+v, want an allow: git sends it before every push", got)
	}
	if got := Decide(advertisement, Identity{Run: "run-r", PRs: []int{9}}, jobRepo, admittedBlock()); !got.Allow {
		t.Errorf("the advertisement from a review run = %+v, want an allow", got)
	}

	unread := classify(t, "POST", pushURL)
	if got := Decide(unread, runIdentity(), jobRepo, admittedBlock()); got.Allow || got.Reason != ReasonPushUnread {
		t.Fatalf("a push whose update request was not read = %+v, want %q", got, ReasonPushUnread)
	}

	for _, tc := range []struct {
		name  string
		body  string
		allow bool
		want  string
	}{
		{
			name: "the run's own branch", body: pkt(oidA+" "+oidB+" refs/heads/"+runBranch) + "0000",
			allow: true, want: string(KindPush),
		},
		{
			name: "a force-push to the run's own branch", body: pkt(oidB+" "+oidA+" refs/heads/"+runBranch) + "0000",
			allow: true, want: string(KindPush),
		},
		{
			// The red step's own request, on the wire this time.
			name: "the base branch", body: pkt(oidA+" "+oidB+" refs/heads/main") + "0000",
			want: ReasonOtherRef,
		},
		{
			// git's probe before a large chunked push: a flush packet and
			// nothing else, which is a body somebody read.
			name: "git's flush-only probe", body: "0000",
			allow: true, want: string(KindPush),
		},
		{
			name: "a delete", body: pkt(oidA+" "+zeroOID+" refs/heads/"+runBranch) + "0000",
			want: ReasonRefDelete,
		},
		{
			name: "a tag", body: pkt(oidA+" "+oidB+" refs/tags/v1.0.0") + "0000",
			want: ReasonTagRef,
		},
		{
			// A body the parser refuses is a body nobody read, and the push
			// is refused for that rather than forwarded unread.
			name: "an update request with no flush", body: pkt(oidA + " " + oidB + " refs/heads/" + runBranch),
			want: ReasonPushUnread,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := classify(t, "POST", pushURL)
			updates, _, err := ReadUpdateRequest(strings.NewReader(tc.body), 1<<20)
			req.UpdatesRead, req.Updates = err == nil, updates
			got := Decide(req, runIdentity(), jobRepo, admittedBlock())
			if got.Allow != tc.allow || got.Reason != tc.want {
				t.Fatalf("Decide = %+v, want allow=%v reason %q", got, tc.allow, tc.want)
			}
		})
	}
}

// TestRulesPushDeleteRefused: a deletion moves a ref to the zero id, which is
// not a push of the run's work but the removal of whatever is there. The
// parser reports the zero id and leaves the decision here (B1.3), and the
// decision is no - the run's own branch included.
func TestRulesPushDeleteRefused(t *testing.T) {
	for _, ref := range []string{"refs/heads/" + runBranch, "refs/heads/main", "refs/tags/v1"} {
		req := Request{
			Kind:        KindPush,
			Repo:        jobRepo,
			UpdatesRead: true,
			Updates:     []RefUpdate{{Old: oidA, New: zeroOID, Ref: ref, HashLen: 40}},
		}
		if got := Decide(req, runIdentity(), jobRepo, admittedBlock()); got.Allow || got.Reason != ReasonRefDelete {
			t.Errorf("deleting %s = %+v, want %q", ref, got, ReasonRefDelete)
		}
	}
	// The zero id at the width a sha256 repository writes it, which a check
	// looking for forty of them would read as an ordinary update id.
	sha256 := Request{
		Kind:        KindPush,
		Repo:        jobRepo,
		UpdatesRead: true,
		Updates: []RefUpdate{{
			Old: strings.Repeat("a", 64), New: strings.Repeat("0", 64),
			Ref: "refs/heads/" + runBranch, HashLen: 64,
		}},
	}
	if got := Decide(sha256, runIdentity(), jobRepo, admittedBlock()); got.Allow || got.Reason != ReasonRefDelete {
		t.Errorf("a sha256 delete = %+v, want %q", got, ReasonRefDelete)
	}
}

// TestRulesTagRefused: a tag is not a branch, and a run publishes no tag
// through the proxy.
func TestRulesTagRefused(t *testing.T) {
	req := Request{
		Kind:        KindPush,
		Repo:        jobRepo,
		UpdatesRead: true,
		Updates:     []RefUpdate{{Old: oidA, New: oidB, Ref: "refs/tags/v1.0.0", HashLen: 40}},
	}
	if got := Decide(req, runIdentity(), jobRepo, admittedBlock()); got.Allow || got.Reason != ReasonTagRef {
		t.Fatalf("a tag push = %+v, want %q", got, ReasonTagRef)
	}
	// One update of several is enough: a push that moves fb and a tag is
	// refused whole, before any pack byte is forwarded (G2).
	both := req
	both.Updates = append([]RefUpdate{{Old: oidA, New: oidB, Ref: "refs/heads/" + runBranch, HashLen: 40}}, req.Updates...)
	if got := Decide(both, runIdentity(), jobRepo, admittedBlock()); got.Allow || got.Reason != ReasonTagRef {
		t.Fatalf("a push of fb and a tag = %+v, want %q", got, ReasonTagRef)
	}
}

// TestRulesFetchOtherRepositoryRefused: a fetch is a read of one repository,
// and the run's job account names it (G3). A fetch of anything else - another
// repository of the same installation, another workspace's, another provider
// kind's spelling - is refused however well-formed it is.
func TestRulesFetchOtherRepositoryRefused(t *testing.T) {
	own := classify(t, "GET", "https://bitbucket.org/acme/sandbox.git/info/refs?service=git-upload-pack")
	if got := Decide(own, runIdentity(), jobRepo, admittedBlock()); !got.Allow || got.Reason != string(KindFetch) {
		t.Fatalf("a fetch of the run's repository = %+v, want an allow named %q", got, KindFetch)
	}
	if own.Repo != jobRepo {
		t.Fatalf("the classified repository is %q, want %q", own.Repo, jobRepo)
	}

	for _, rawURL := range []string{
		"https://bitbucket.org/acme/other.git/info/refs?service=git-upload-pack",
		"https://bitbucket.org/someone-else/sandbox.git/info/refs?service=git-upload-pack",
		"https://bitbucket.org/Acme/Sandbox.git/info/refs?service=git-upload-pack", // the case fold must agree, not merely the letters
	} {
		req := classify(t, "GET", rawURL)
		if rawURL == "https://bitbucket.org/Acme/Sandbox.git/info/refs?service=git-upload-pack" {
			// Case is canonicalised, so this one IS the run's repository.
			if got := Decide(req, runIdentity(), jobRepo, admittedBlock()); !got.Allow {
				t.Errorf("a fetch spelled in another case = %+v, want an allow", got)
			}
			continue
		}
		if got := Decide(req, runIdentity(), jobRepo, admittedBlock()); got.Allow || got.Reason != ReasonOtherRepository {
			t.Errorf("a fetch of %s = %+v, want %q", rawURL, got, ReasonOtherRepository)
		}
	}

	// The same rule on the push side: the POST of a receive-pack for another
	// repository is refused before its update request is even looked at.
	push := classify(t, "POST", "https://bitbucket.org/acme/other.git/git-receive-pack")
	push.UpdatesRead, push.Updates = true, []RefUpdate{{Old: oidA, New: oidB, Ref: "refs/heads/" + runBranch, HashLen: 40}}
	if got := Decide(push, runIdentity(), jobRepo, admittedBlock()); got.Allow || got.Reason != ReasonOtherRepository {
		t.Errorf("a push to another repository = %+v, want %q", got, ReasonOtherRepository)
	}

	// And on the REST side, where the repository is the first two segments.
	rest := classify(t, "GET", "https://api.bitbucket.org/2.0/repositories/acme/other/pullrequests/1")
	if got := Decide(rest, runIdentity(), jobRepo, admittedBlock()); got.Allow || got.Reason != ReasonOtherRepository {
		t.Errorf("a REST read of another repository = %+v, want %q", got, ReasonOtherRepository)
	}

}

// TestClassifyLFSBatchAsFetch: git-lfs's two reads are fetches of a
// repository, and this is the red step that says so (U2, R4). Nothing
// classified them at all before: the batch call and an object download are
// neither of git's two services nor a REST route, so every LFS read a proxied
// run made was refused as a call no run makes - which is a clone that fails on
// the first LFS file it touches, and that is the point of the task rather than
// a detail of it.
//
// Both calls are reads of the run's own repository, so both are KindFetch and
// the rule that decides them is Decide's. An LFS object of ANOTHER repository
// is a nested read - a submodule's or a sibling's - and is refused by that
// same rule, which is what makes the classification worth anything: the
// repository decides, and the path only says which of git-lfs's two calls it
// is.
func TestClassifyLFSBatchAsFetch(t *testing.T) {
	const oid = "9c1f4c3c2b1a0f9e8d7c6b5a4938271605f4e3d2c1b0a9988776655443322110"
	batch := classify(t, "POST", "https://bitbucket.org/acme/sandbox.git/info/lfs/objects/batch")
	if batch.Kind != KindFetch || batch.Repo != jobRepo {
		t.Fatalf("an LFS batch of the run's repository = %+v, want a %q of %q", batch, KindFetch, jobRepo)
	}
	if batch.LFS != LFSBatch || batch.OID != "" {
		t.Errorf("the batch classified as %+v, want %q naming no object", batch, LFSBatch)
	}
	// The path says a batch and nothing more: a download's and an upload's are
	// the same POST, so the operation is read out of the body before the rules
	// see the request (ReadLFSBatch) and the service sets it here. This is the
	// batch a client opens a FETCH with, so it names the download.
	batch.LFSOperation = LFSOperationDownload
	if got := Decide(batch, runIdentity(), jobRepo, admittedBlock()); !got.Allow || got.Reason != string(KindFetch) {
		t.Errorf("an LFS batch of the run's repository = %+v, want an allow named %q", got, KindFetch)
	}

	object := classify(t, "GET", "https://bitbucket.org/acme/sandbox.git/info/lfs/objects/"+oid)
	if object.Kind != KindFetch || object.Repo != jobRepo {
		t.Fatalf("an LFS object of the run's repository = %+v, want a %q of %q", object, KindFetch, jobRepo)
	}
	if object.LFS != LFSObject || object.OID != oid {
		t.Errorf("the object classified as %+v, want %q carrying the id it named", object, LFSObject)
	}
	if got := Decide(object, runIdentity(), jobRepo, admittedBlock()); !got.Allow {
		t.Errorf("an LFS object of the run's repository = %+v, want an allow", got)
	}

	// The same Decide applies, and it is the repository that decides: an LFS
	// read of a repository this run is not paired to is refused exactly as a
	// fetch of a ref there is, on both of git-lfs's paths.
	for _, tc := range []struct{ name, method, rawURL string }{
		{"an LFS object of another repository", "GET", "https://bitbucket.org/acme/other.git/info/lfs/objects/" + oid},
		{"an LFS batch of another repository", "POST", "https://bitbucket.org/acme/other.git/info/lfs/objects/batch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := classify(t, tc.method, tc.rawURL)
			if got := Decide(req, runIdentity(), jobRepo, admittedBlock()); got.Allow || got.Reason != ReasonOtherRepository {
				t.Fatalf("%s = %+v, want %q", tc.rawURL, got, ReasonOtherRepository)
			}
		})
	}
}

// TestClassifyLFSWritesRefused: git-lfs's writes are not calls this proxy
// carries, and the refusal is the classification's own - the path is
// well-formed and is simply not a request a run makes (R4: "an LFS write is
// refused").
//
// The upload is the one that matters: it is a PUT to the very path the
// download GETs, so what tells them apart is the method and nothing in the
// path, and a classifier that read the path alone would forward an upload as a
// read. The batch call is the same lesson twice - a POST to .../objects/batch
// is a read and a PUT to it is not - and the locks are a route the tree's own
// code never asks for, refused rather than carried on the chance that one day
// it will.
func TestClassifyLFSWritesRefused(t *testing.T) {
	const oid = "9c1f4c3c2b1a0f9e8d7c6b5a4938271605f4e3d2c1b0a9988776655443322110"
	for _, tc := range []struct{ name, method, rawURL string }{
		{"an object upload", "PUT", "https://bitbucket.org/acme/sandbox.git/info/lfs/objects/" + oid},
		{"an upload to the batch path", "PUT", "https://bitbucket.org/acme/sandbox.git/info/lfs/objects/batch"},
		{"a lock", "POST", "https://bitbucket.org/acme/sandbox.git/info/lfs/locks/verify"},
		{"a batch spelled as a GET", "GET", "https://bitbucket.org/acme/sandbox.git/info/lfs/objects/batch"},
		{"a batch carrying a query", "POST", "https://bitbucket.org/acme/sandbox.git/info/lfs/objects/batch?transfers=basic"},
		{"an object id that is not a hash", "GET", "https://bitbucket.org/acme/sandbox.git/info/lfs/objects/" + strings.Repeat("x", 64)},
		{"an object id in another case", "GET", "https://bitbucket.org/acme/sandbox.git/info/lfs/objects/" + strings.ToUpper(oid)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := refusedClass(t, tc.method, tc.rawURL); got != ReasonCallNotAllowed {
				t.Fatalf("Classify(%s %s) was refused as %q, want %q", tc.method, tc.rawURL, got, ReasonCallNotAllowed)
			}
		})
	}
}

// TestDecideRefusesABatchThatIsNotADownload: the batch call is the one fetch
// whose body says which call it is, and only its operation may be the
// download (R4).
//
// A download's batch and an upload's are the same POST to the same path, so a
// classifier that read the path alone would carry an upload - and an upload is
// a write: what comes back from bitbucket.org for one is the set of upload
// actions, which is the run being handed a way to put objects in the
// repository whose refs alone it may move. The refusal is the class every
// call this route does not carry earns (call_not_allowed), it is the same for
// a writing identity and for a read-only one, and a body that named no
// operation at all is refused with it: a batch whose operation this file did
// not read is a batch it did not decide about.
func TestDecideRefusesABatchThatIsNotADownload(t *testing.T) {
	for _, tc := range []struct{ name, operation string }{
		{"an upload naming no ref", "upload"},
		{"an operation this file does not know", "verify"},
		{"no operation at all", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := classify(t, "POST", "https://bitbucket.org/acme/sandbox.git/info/lfs/objects/batch")
			req.LFSOperation = tc.operation
			got := Decide(req, runIdentity(), jobRepo, admittedBlock())
			if got.Allow || got.Reason != ReasonCallNotAllowed {
				t.Fatalf("a batch whose operation is %q = %+v, want %q", tc.operation, got, ReasonCallNotAllowed)
			}
			// The repository is still what is named first: an upload batch of
			// another repository is that repository's refusal, and the
			// operation decides only a call about the run's own.
			req.Repo = otherRepo
			if got := Decide(req, runIdentity(), otherRepo, admittedBlock()); got.Allow || got.Reason != ReasonCallNotAllowed {
				t.Errorf("an upload batch of another repository = %+v, want %q", got, ReasonCallNotAllowed)
			}
		})
	}
}

// TestReadLFSBatchReadsTheOperation: the operation is what the rules decide the
// batch on, so reading it is the rule's own step and it is held to the same
// strictness as a pull-request write's body: exactly one JSON object, no key
// named twice, and the key spelled as git-lfs spells it.
//
// The bytes it read are the body the service forwards, byte for byte, which is
// why they are returned rather than dropped: what bitbucket.org acts on is the
// document this file read the operation out of and not a re-encoding of it.
func TestReadLFSBatchReadsTheOperation(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"a download", `{"operation":"download","transfers":["basic"],"objects":[]}`, "download"},
		{"an upload", `{"operation":"upload","objects":[]}`, "upload"},
		{"no operation", `{"transfers":["basic"],"objects":[]}`, ""},
		{"an operation and nothing else", `{"operation":"download"}`, "download"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			operation, consumed, err := ReadLFSBatch(strings.NewReader(tc.body), 1<<16)
			if err != nil {
				t.Fatalf("ReadLFSBatch(%s) = %v", tc.body, err)
			}
			if operation != tc.want {
				t.Errorf("the operation = %q, want %q", operation, tc.want)
			}
			if string(consumed) != tc.body {
				t.Errorf("the consumed body = %q, want the bytes it read (%q)", consumed, tc.body)
			}
		})
	}

	for _, tc := range []struct{ name, body string }{
		{"an upload named twice", `{"operation":"download","operation":"upload"}`},
		{"an operation another case", `{"Operation":"download"}`},
		{"not an object", `["download"]`},
		{"nothing at all", ``},
		{"an object that never closes", `{"operation":"download"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			operation, consumed, err := ReadLFSBatch(strings.NewReader(tc.body), 1<<16)
			if !errors.Is(err, ErrLFSBatchMalformed) {
				t.Fatalf("ReadLFSBatch(%s) = %v, want %v", tc.body, err, ErrLFSBatchMalformed)
			}
			if operation != "" || consumed != nil {
				t.Errorf("ReadLFSBatch(%s) = %q, %q, want nothing: a body the rules refused is not forwarded", tc.body, operation, consumed)
			}
		})
	}

	// A body over the bound is refused rather than held, and the bound is the
	// caller's: the service's own is maxLFSBatchBodyBytes.
	big := `{"operation":"download","objects":["` + strings.Repeat("a", 4096) + `"]}`
	if _, _, err := ReadLFSBatch(strings.NewReader(big), 64); !errors.Is(err, ErrLFSBatchTooLarge) {
		t.Errorf("a body over the bound = %v, want %v", err, ErrLFSBatchTooLarge)
	}
}

// TestRulesWorkspaceNamedLikeARoute: a workspace may be named for a segment
// the classifier reads as a route head - "2.0", the API root every REST path
// carries, and "repositories", the REST route itself. Both must still reach
// their repository: a positional read of either segment would refuse a
// repository the policy can admit, which is a job that may run and cannot.
func TestRulesWorkspaceNamedLikeARoute(t *testing.T) {
	const rootRepo = "bitbucket/2.0/sandbox"
	dot := classify(t, "GET", "https://bitbucket.org/2.0/sandbox.git/info/refs?service=git-upload-pack")
	if dot.Repo != rootRepo {
		t.Fatalf("a fetch in the workspace 2.0 classified as %q, want %q", dot.Repo, rootRepo)
	}
	block := admittedBlock()
	block.AllowRepos = []string{"bitbucket/2.0/*"}
	if got := Decide(dot, runIdentity(), rootRepo, block); !got.Allow {
		t.Errorf("a fetch of %s = %+v, want an allow", rootRepo, got)
	}

	// "repositories" is the REST route head as well, so the git shape is
	// asked before it: a fetch, the advertisement and the push POST are all
	// git requests to this repository and none of them is a REST path.
	const routeRepo = "bitbucket/repositories/sandbox"
	route := admittedBlock()
	route.AllowRepos = []string{"bitbucket/repositories/*"}
	for _, tc := range []struct {
		name   string
		method string
		url    string
		kind   Kind
	}{
		{"the fetch", "GET", "https://bitbucket.org/repositories/sandbox.git/info/refs?service=git-upload-pack", KindFetch},
		{"the push advertisement", "GET", "https://bitbucket.org/repositories/sandbox.git/info/refs?service=git-receive-pack", KindAdvertisement},
		{"the push", "POST", "https://bitbucket.org/repositories/sandbox.git/git-receive-pack", KindPush},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := classify(t, tc.method, tc.url)
			if req.Kind != tc.kind || req.Repo != routeRepo {
				t.Fatalf("classified %+v, want the kind %q of %s", req, tc.kind, routeRepo)
			}
			if tc.kind == KindPush {
				// A push whose update request nobody read is refused for
				// that and not for its repository: the classification is what
				// is under test here.
				req.UpdatesRead = true
				req.Updates = []RefUpdate{{Old: oidA, New: oidB, Ref: "refs/heads/" + runBranch, HashLen: 40}}
			}
			if got := Decide(req, runIdentity(), routeRepo, route); !got.Allow {
				t.Fatalf("%s = %+v, want an allow", tc.name, got)
			}
		})
	}

	// The readings do not overlap, so a path that is not a git shape is still
	// the REST route it looks like.
	read := classify(t, "GET", "https://api.bitbucket.org/2.0/repositories/acme/sandbox")
	if read.Call != CallRepoRead || read.Repo != jobRepo {
		t.Fatalf("the repository read classified as %+v, want %q in %s", read, CallRepoRead, jobRepo)
	}
}

// TestRulesRESTAllowList walks every REST call bitbucket.Provider makes, one
// case each, and the routes G4 refuses. The adapter is
// internal/gitprov/bitbucket: EnsurePR (the list with its q=, the create, the
// update), Comment, Repository, PullRequest, FetchPRHead (the pull request and
// the commit), UpdatePR, ApplyReady (a second update) and Comments (GET /user
// and the comment list).
func TestRulesRESTAllowList(t *testing.T) {
	const root = "https://api.bitbucket.org/2.0"
	tests := []struct {
		name   string
		method string
		path   string
		url    string
		allow  bool
		call   Call
		pr     int
		// noRepo is the one call that names no repository at all, whose
		// request carries the empty repository rather than a made-up one.
		noRepo     bool
		reason     string
		queryKeeps []string
	}{
		{
			// bitbucket.selfUser: the token's own user, the one call that
			// names no repository at all.
			name: "GET /user", method: "GET", path: "/user",
			allow: true, call: CallUser, noRepo: true, reason: string(CallUser),
		},
		{
			name: "the repository", method: "GET", path: "/repositories/acme/sandbox",
			allow: true, call: CallRepoRead, reason: string(CallRepoRead),
		},
		{
			// The case the recorded exchanges show: the workspace and the
			// slug as the token's owner wrote them.
			name: "the repository in mixed case", method: "GET", path: "/repositories/Acme/Sandbox",
			allow: true, call: CallRepoRead, reason: string(CallRepoRead),
		},
		{
			name: "the commit of a rev", method: "GET", path: "/repositories/acme/sandbox/commit/abcdefabcdef",
			allow: true, call: CallCommitRead, reason: string(CallCommitRead),
		},
		{
			name: "the pull-request list with its q=", method: "GET",
			path:  "/repositories/acme/sandbox/pullrequests?q=source.branch.name%3D%22fugaro%2Frun-a%22",
			allow: true, call: CallPRList, reason: string(CallPRList),
			queryKeeps: []string{"q"},
		},
		{
			name: "one pull request", method: "GET", path: "/repositories/acme/sandbox/pullrequests/16",
			allow: true, call: CallPRRead, pr: 16, reason: string(CallPRRead),
		},
		{
			name: "the create", method: "POST", path: "/repositories/acme/sandbox/pullrequests",
			allow: true, call: CallPRCreate, reason: string(CallPRCreate),
		},
		{
			// The update, which is also how a pull request is made ready
			// and given reviewers (ApplyReady PUTs the same path).
			name: "the update", method: "PUT", path: "/repositories/acme/sandbox/pullrequests/16",
			allow: true, call: CallPRUpdate, pr: 16, reason: string(CallPRUpdate),
		},
		{
			name: "a comment", method: "POST", path: "/repositories/acme/sandbox/pullrequests/16/comments",
			allow: true, call: CallPRComment, pr: 16, reason: string(CallPRComment),
		},
		{
			name: "the comment list", method: "GET", path: "/repositories/acme/sandbox/pullrequests/16/comments?pagelen=100",
			allow: true, call: CallCommentList, pr: 16, reason: string(CallCommentList),
			queryKeeps: []string{"pagelen"},
		},
		{
			// Bitbucket's own next link, which httpjson.PagePath turns back
			// into a path and the adapter follows.
			name: "the comment list, second page", method: "GET",
			path:  "/repositories/acme/sandbox/pullrequests/16/comments?pagelen=100&page=2",
			allow: true, call: CallCommentList, pr: 16, reason: string(CallCommentList),
			queryKeeps: []string{"pagelen", "page"},
		},
		{
			// The same call with the API root spelled out, and the same call
			// without it: the adapter's BaseURL carries /2.0 and the proxy
			// serves the path either way.
			name: "the API root spelled out", method: "GET",
			url:   root + "/repositories/acme/sandbox/pullrequests/16",
			allow: true, call: CallPRRead, pr: 16, reason: string(CallPRRead),
		},
		{
			name: "the API root left off", method: "GET",
			url:   "https://api.bitbucket.org/repositories/acme/sandbox/pullrequests/16",
			allow: true, call: CallPRRead, pr: 16, reason: string(CallPRRead),
		},
		{
			name: "the default reviewers, second page", method: "GET",
			path:  "/repositories/acme/sandbox/effective-default-reviewers?pagelen=100&page=2",
			allow: true, call: CallDefaultReviewers, reason: string(CallDefaultReviewers),
			queryKeeps: []string{"pagelen", "page"},
		},
		{
			name: "the default reviewers with another parameter", method: "GET",
			path:   "/repositories/acme/sandbox/effective-default-reviewers?fields=values",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "the default reviewers, written", method: "PUT",
			path:   "/repositories/acme/sandbox/effective-default-reviewers",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "one default reviewer", method: "GET",
			path:   "/repositories/acme/sandbox/effective-default-reviewers/alice",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "the repository's own default reviewers, which can be written", method: "GET",
			path:   "/repositories/acme/sandbox/default-reviewers",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "the workspaces route", method: "GET", path: "/workspaces",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "one workspace", method: "GET", path: "/workspaces/acme",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "the pipelines route", method: "POST", path: "/repositories/acme/sandbox/pipelines",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "the settings route", method: "GET", path: "/repositories/acme/sandbox/settings",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "the merge", method: "POST", path: "/repositories/acme/sandbox/pullrequests/16/merge",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "the approve", method: "POST", path: "/repositories/acme/sandbox/pullrequests/16/approve",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "the decline", method: "POST", path: "/repositories/acme/sandbox/pullrequests/16/decline",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "the reviewers route of a pull request", method: "GET",
			path:   "/repositories/acme/sandbox/pullrequests/16/reviewers",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "a pull request deleted", method: "DELETE", path: "/repositories/acme/sandbox/pullrequests/16",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "a comment PUT, which is not a call the adapter makes", method: "PUT",
			path:   "/repositories/acme/sandbox/pullrequests/16/comments",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "the pull-request list by POST, which is not the create's method", method: "PUT",
			path:   "/repositories/acme/sandbox/pullrequests",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "a commit route that is not a hash", method: "GET",
			path:   "/repositories/acme/sandbox/commit/main",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "a commit route with a tail", method: "GET",
			path:   "/repositories/acme/sandbox/commit/abcdefabcdef/approve",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "the pull-request number spelled with a sign", method: "GET",
			path:   "/repositories/acme/sandbox/pullrequests/+16",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "a query the call does not send", method: "GET",
			path:   "/repositories/acme/sandbox/pullrequests/16?fields=title",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "a repeated parameter", method: "GET",
			path:   "/repositories/acme/sandbox/pullrequests/16/comments?pagelen=100&pagelen=1",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "a page that is not a number", method: "GET",
			path:   "/repositories/acme/sandbox/pullrequests/16/comments?page=a.b",
			reason: ReasonCallNotAllowed,
		},
		{
			name: "a page cursor over 64 characters", method: "GET",
			path:   "/repositories/acme/sandbox/pullrequests/16/comments?page=" + strings.Repeat("a", 65),
			reason: ReasonCallNotAllowed,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rawURL := tc.url
			if rawURL == "" {
				rawURL = root + tc.path
			}
			u, err := url.Parse(rawURL)
			if err != nil {
				t.Fatalf("parsing %q: %v", rawURL, err)
			}
			req, err := Classify(tc.method, u.EscapedPath(), u.Query())
			if !tc.allow {
				var refusal *Refusal
				if !errors.As(err, &refusal) || refusal.Reason != tc.reason {
					t.Fatalf("Classify(%s %s) = %+v, %v, want the class %q", tc.method, tc.path, req, err, tc.reason)
				}
				return
			}
			if err != nil {
				t.Fatalf("Classify(%s %s) = %v", tc.method, tc.path, err)
			}
			wantRepo := jobRepo
			if tc.noRepo {
				wantRepo = ""
			}
			if req.Kind != KindREST || req.Call != tc.call || req.PR != tc.pr || req.Repo != wantRepo {
				t.Fatalf("classified %+v, want the call %q of #%d in %q", req, tc.call, tc.pr, wantRepo)
			}
			if len(req.Query) != len(tc.queryKeeps) {
				t.Fatalf("carried the query %v, want only %v", req.Query, tc.queryKeeps)
			}
			for _, name := range tc.queryKeeps {
				if _, ok := req.Query[name]; !ok {
					t.Errorf("the query %v does not carry %q", req.Query, name)
				}
			}
			got := Decide(req, runIdentity(), jobRepo, admittedBlock())
			if !got.Allow || got.Reason != tc.reason {
				t.Fatalf("Decide = %+v, want an allow named %q", got, tc.reason)
			}
		})
	}
}

// TestRulesPRWriteBoundToRun is G12: a pull-request write is the run's own
// pull request, or a comment on one fpr names, and nothing else. The facts
// come from the service's own read of the pull request, so the cases below are
// the ones an attacker cannot talk their way out of: another pull request's
// update, comment or ready; a create naming another source; a fork with the
// run's branch name; a body that would move the destination.
func TestRulesPRWriteBoundToRun(t *testing.T) {
	own := PRFacts{Number: 16, SourceRepo: "acme/sandbox", SourceBranch: runBranch, Destination: "main"}
	foreign := PRFacts{Number: 7, SourceRepo: "acme/sandbox", SourceBranch: "someone-elses-work", Destination: "main"}

	tests := []struct {
		name  string
		pr    PRFacts
		body  string
		allow bool
		want  string
	}{
		{
			name: "the run's own pull request", pr: PRFacts{Call: CallPRUpdate, Number: own.Number, SourceRepo: own.SourceRepo, SourceBranch: own.SourceBranch, Destination: own.Destination},
			body: `{"title":"x","draft":false}`, allow: true, want: string(CallPRUpdate),
		},
		{
			name: "the run's own pull request, made ready", pr: PRFacts{Call: CallPRUpdate, Number: own.Number, SourceRepo: own.SourceRepo, SourceBranch: own.SourceBranch, Destination: own.Destination},
			body: `{"title":"x","draft":false,"reviewers":[{"account_id":"person-1"}]}`, allow: true, want: string(CallPRUpdate),
		},
		{
			name: "another pull request's update", pr: PRFacts{Call: CallPRUpdate, Number: foreign.Number, SourceRepo: foreign.SourceRepo, SourceBranch: foreign.SourceBranch, Destination: foreign.Destination},
			body: `{"title":"x"}`, want: ReasonOtherPullRequest,
		},
		{
			name: "another pull request's ready", pr: PRFacts{Call: CallPRUpdate, Number: foreign.Number, SourceRepo: foreign.SourceRepo, SourceBranch: foreign.SourceBranch, Destination: foreign.Destination},
			body: `{"draft":false}`, want: ReasonOtherPullRequest,
		},
		{
			name: "another pull request's comment", pr: PRFacts{Call: CallPRComment, Number: foreign.Number, SourceRepo: foreign.SourceRepo, SourceBranch: foreign.SourceBranch, Destination: foreign.Destination},
			body: `{"content":{"raw":"hello"}}`, want: ReasonOtherPullRequest,
		},
		{
			// A fork can carry a branch of the same name, so the repository
			// is checked and not only the branch.
			name: "a fork's pull request with the run's branch name", pr: PRFacts{Call: CallPRUpdate, Number: 7, SourceRepo: forkRepo, SourceBranch: runBranch, Destination: "main"},
			body: `{"title":"x"}`, want: ReasonOtherPullRequest,
		},
		{
			name: "a pull request whose source repository the API does not report", pr: PRFacts{Call: CallPRUpdate, Number: 7, SourceBranch: runBranch, Destination: "main"},
			body: `{"title":"x"}`, want: ReasonOtherPullRequest,
		},
		{
			name: "an update that moves the destination", pr: PRFacts{Call: CallPRUpdate, Number: own.Number, SourceRepo: own.SourceRepo, SourceBranch: own.SourceBranch, Destination: "main"},
			body: `{"title":"x","destination":{"branch":{"name":"release"}}}`, want: ReasonDestinationChange,
		},
		{
			name: "an update that moves the destination repository", pr: PRFacts{Call: CallPRUpdate, Number: own.Number, SourceRepo: own.SourceRepo, SourceBranch: own.SourceBranch, Destination: "main"},
			body: `{"destination":{"branch":{"name":"main"},"repository":{"full_name":"acme/other"}}}`, want: ReasonDestinationChange,
		},
		{
			// The same destination it already has changes nothing, so it is
			// not a change; the same repository is the run's own.
			name: "an update that re-states the destination", pr: PRFacts{Call: CallPRUpdate, Number: own.Number, SourceRepo: own.SourceRepo, SourceBranch: own.SourceBranch, Destination: "main"},
			body: `{"destination":{"branch":{"name":"main"},"repository":{"full_name":"acme/sandbox"}}}`, allow: true, want: string(CallPRUpdate),
		},
		{
			name: "a create naming fb", pr: PRFacts{Call: CallPRCreate},
			body: `{"title":"x","source":{"branch":{"name":"` + runBranch + `"}},"destination":{"branch":{"name":"main"}}}`, allow: true, want: string(CallPRCreate),
		},
		{
			name: "a create naming another source branch", pr: PRFacts{Call: CallPRCreate},
			body: `{"source":{"branch":{"name":"main"}}}`, want: ReasonSourceMismatch,
		},
		{
			name: "a create naming no source at all", pr: PRFacts{Call: CallPRCreate},
			body: `{"title":"x"}`, want: ReasonSourceMismatch,
		},
		{
			name: "a create naming another source repository", pr: PRFacts{Call: CallPRCreate},
			body: `{"source":{"branch":{"name":"` + runBranch + `"},"repository":{"full_name":"` + forkRepo + `"}}}`, want: ReasonSourceMismatch,
		},
		{
			name: "a body that is not an object", pr: PRFacts{Call: CallPRUpdate, Number: own.Number, SourceRepo: own.SourceRepo, SourceBranch: own.SourceBranch, Destination: "main"},
			body: `"a string"`, want: ReasonBodyMalformed,
		},
		{
			// null decodes into the struct as "nothing named", which reads
			// exactly like a body with no destination to move.
			name: "a null body", pr: PRFacts{Call: CallPRUpdate, Number: own.Number, SourceRepo: own.SourceRepo, SourceBranch: own.SourceBranch, Destination: "main"},
			body: `null`, want: ReasonBodyMalformed,
		},
		{
			name: "an empty array body", pr: PRFacts{Call: CallPRComment, Number: own.Number, SourceRepo: own.SourceRepo, SourceBranch: own.SourceBranch, Destination: "main"},
			body: `[]`, want: ReasonBodyMalformed,
		},
		{
			// The destination moved under a key a decoder may read as the
			// one the rules checked: Go keeps the last of the two, the API
			// may keep the first.
			name: "a destination named in another case", pr: PRFacts{Call: CallPRUpdate, Number: own.Number, SourceRepo: own.SourceRepo, SourceBranch: own.SourceBranch, Destination: "main"},
			body: `{"destination":{"branch":{"name":"release"}},"DESTINATION":{"branch":{"name":"main"}}}`, want: ReasonBodyMalformed,
		},
		{
			// The same, one level down: the rules would read no destination
			// branch at all and the API would read "release".
			name: "a destination branch named in another case", pr: PRFacts{Call: CallPRUpdate, Number: own.Number, SourceRepo: own.SourceRepo, SourceBranch: own.SourceBranch, Destination: "main"},
			body: `{"destination":{"branch":{"NAME":"release"}}}`, want: ReasonBodyMalformed,
		},
		{
			name: "a source repository named in another case", pr: PRFacts{Call: CallPRCreate},
			body: `{"source":{"branch":{"name":"` + runBranch + `"},"repository":{"Full_Name":"` + forkRepo + `"}}}`, want: ReasonBodyMalformed,
		},
		{
			name: "a create whose source is spelled in another case", pr: PRFacts{Call: CallPRCreate},
			body: `{"SOURCE":{"branch":{"name":"` + runBranch + `"}}}`, want: ReasonBodyMalformed,
		},
		{
			// Two values under one key: the rules would read the last and
			// Bitbucket may act on the first.
			name: "a body that names destination twice", pr: PRFacts{Call: CallPRUpdate, Number: own.Number, SourceRepo: own.SourceRepo, SourceBranch: own.SourceBranch, Destination: "main"},
			body: `{"destination":{"branch":{"name":"main"}},"destination":{"branch":{"name":"release"}}}`, want: ReasonBodyMalformed,
		},
		{
			name: "a body that names the source twice", pr: PRFacts{Call: CallPRCreate},
			body: `{"source":{"branch":{"name":"` + runBranch + `"}},"source":{"branch":{"name":"main"}}}`, want: ReasonBodyMalformed,
		},
		{
			name: "a body that is not JSON", pr: PRFacts{Call: CallPRComment, Number: own.Number, SourceRepo: own.SourceRepo, SourceBranch: own.SourceBranch, Destination: "main"},
			body: `{"content":{"raw":"x"}`, want: ReasonBodyMalformed,
		},
		{
			name: "a read is not a write", pr: PRFacts{Call: CallPRRead, Number: own.Number, SourceRepo: own.SourceRepo, SourceBranch: own.SourceBranch},
			want: ReasonCallNotAllowed,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := CheckPRWrite(tc.pr, []byte(tc.body), runIdentity(), jobRepo)
			if got.Allow != tc.allow || got.Reason != tc.want {
				t.Fatalf("CheckPRWrite = %+v, want allow=%v reason %q", got, tc.allow, tc.want)
			}
		})
	}

	// Merge, approve and decline are not writes this proxy names: they are
	// not routes Classify has a call for, so they are refused before any
	// pull request is read.
	for _, path := range []string{
		"/2.0/repositories/acme/sandbox/pullrequests/16/merge",
		"/2.0/repositories/acme/sandbox/pullrequests/16/approve",
		"/2.0/repositories/acme/sandbox/pullrequests/16/decline",
	} {
		if got := refusedClass(t, "POST", "https://api.bitbucket.org"+path); got != ReasonCallNotAllowed {
			t.Errorf("%s was refused as %q, want %q", path, got, ReasonCallNotAllowed)
		}
	}
}

// TestRulesReviewRunCommentsOnlyOnFPR: a review run is the identity with no
// branch (G6). It pushes nothing, opens no pull request and updates none -
// and it may comment on exactly the pull requests fpr names, which live in
// other repositories, so the source repository and branch are not what allows
// those.
func TestRulesReviewRunCommentsOnlyOnFPR(t *testing.T) {
	review := Identity{Run: "run-r", PRs: []int{9, 11}}
	underReview := PRFacts{Call: CallPRComment, Number: 9, SourceRepo: forkRepo, SourceBranch: "their-branch", Destination: "main"}
	if got := CheckPRWrite(underReview, []byte(`{"content":{"raw":"a finding"}}`), review, jobRepo); !got.Allow {
		t.Fatalf("a comment on a pull request under review = %+v, want an allow", got)
	}

	elsewhere := underReview
	elsewhere.Number = 12
	if got := CheckPRWrite(elsewhere, nil, review, jobRepo); got.Allow || got.Reason != ReasonOtherPullRequest {
		t.Errorf("a comment on a pull request fpr does not name = %+v, want %q", got, ReasonOtherPullRequest)
	}
	// fpr covers comments only: an update of a pull request under review is
	// not the review run's to make.
	update := underReview
	update.Call = CallPRUpdate
	if got := CheckPRWrite(update, []byte(`{"draft":false}`), review, jobRepo); got.Allow || got.Reason != ReasonOtherPullRequest {
		t.Errorf("an update of a pull request under review = %+v, want %q", got, ReasonOtherPullRequest)
	}
	if got := CheckPRWrite(PRFacts{Call: CallPRCreate}, []byte(`{"source":{"branch":{"name":"`+runBranch+`"}}}`), review, jobRepo); got.Allow || got.Reason != ReasonNoRunBranch {
		t.Errorf("a create from a review run = %+v, want %q", got, ReasonNoRunBranch)
	}

	push := Request{
		Kind:        KindPush,
		Repo:        jobRepo,
		UpdatesRead: true,
		Updates:     []RefUpdate{{Old: oidA, New: oidB, Ref: "refs/heads/" + runBranch, HashLen: 40}},
	}
	if got := Decide(push, review, jobRepo, admittedBlock()); got.Allow || got.Reason != ReasonNoRunBranch {
		t.Errorf("a push from a review run = %+v, want %q", got, ReasonNoRunBranch)
	}
	// A review run fetches, though: it has to, to read what it reviews.
	fetch := classify(t, "GET", "https://bitbucket.org/acme/sandbox.git/info/refs?service=git-upload-pack")
	if got := Decide(fetch, review, jobRepo, admittedBlock()); !got.Allow {
		t.Errorf("a fetch from a review run = %+v, want an allow", got)
	}
}

// TestRulesReadOnlyIdentityWritesNothing: Identity.ReadOnly is the class a
// run's claims cannot carry - the installation's review-only job, which is
// served a read-only credential on every other route (D1065). Its fpr names
// the pull requests it REVIEWS, so the comment rule alone would hand it a
// write its token set refuses. The class refuses every write instead, and
// leaves every read exactly as any other caller's: reading is what that job
// is for.
func TestRulesReadOnlyIdentityWritesNothing(t *testing.T) {
	review := Identity{Run: "run-r", PRs: []int{9, 11}, ReadOnly: true}

	// The reads a review needs: the fetch, which is where the diff and the
	// files come from, and the REST reads of the pull request it reviews.
	for _, tc := range []struct{ name, method, url string }{
		{"the fetch", "GET", "https://bitbucket.org/acme/sandbox.git/info/refs?service=git-upload-pack"},
		{"the ref advertisement", "GET", "https://bitbucket.org/acme/sandbox.git/info/refs?service=git-receive-pack"},
		{"the repository read", "GET", "https://api.bitbucket.org/2.0/repositories/acme/sandbox"},
		{"the commit read", "GET", "https://api.bitbucket.org/2.0/repositories/acme/sandbox/commit/abcdefabcdef"},
		{"the pull-request list", "GET", "https://api.bitbucket.org/2.0/repositories/acme/sandbox/pullrequests"},
		{"the pull request", "GET", "https://api.bitbucket.org/2.0/repositories/acme/sandbox/pullrequests/9"},
		{"the comment list", "GET", "https://api.bitbucket.org/2.0/repositories/acme/sandbox/pullrequests/9/comments"},
	} {
		req := classify(t, tc.method, tc.url)
		if got := Decide(req, review, jobRepo, admittedBlock()); !got.Allow {
			t.Errorf("%s from a read-only identity = %+v, want an allow", tc.name, got)
		}
	}

	// A push of the run's own branch, which is the one ref a writing run may
	// move: the class refuses it, and the reason is the class and not the ref.
	push := Request{
		Kind:        KindPush,
		Repo:        jobRepo,
		UpdatesRead: true,
		Updates:     []RefUpdate{{Old: oidA, New: oidB, Ref: "refs/heads/" + runBranch, HashLen: 40}},
	}
	if got := Decide(push, review, jobRepo, admittedBlock()); got.Allow || got.Reason != ReasonReadOnly {
		t.Errorf("a push from a read-only identity = %+v, want %q", got, ReasonReadOnly)
	}

	// The three REST writes the adapter makes, each on the pull request fpr
	// names - so no rule above the class is what refuses them.
	for _, tc := range []struct{ name, method, url string }{
		{"the create", "POST", "https://api.bitbucket.org/2.0/repositories/acme/sandbox/pullrequests"},
		{"the update", "PUT", "https://api.bitbucket.org/2.0/repositories/acme/sandbox/pullrequests/9"},
		{"the comment", "POST", "https://api.bitbucket.org/2.0/repositories/acme/sandbox/pullrequests/9/comments"},
	} {
		req := classify(t, tc.method, tc.url)
		if got := Decide(req, review, jobRepo, admittedBlock()); got.Allow || got.Reason != ReasonReadOnly {
			t.Errorf("%s from a read-only identity = %+v, want %q", tc.name, got, ReasonReadOnly)
		}
	}

	// The class is the whole of it: an identity with the same claims that is
	// not read-only keeps the comment its fpr names, which is what a
	// review-mode run of a per-repository job is.
	comment := classify(t, "POST", "https://api.bitbucket.org/2.0/repositories/acme/sandbox/pullrequests/9/comments")
	writing := review
	writing.ReadOnly = false
	if got := Decide(comment, writing, jobRepo, admittedBlock()); !got.Allow {
		t.Errorf("the same comment from an identity that is not read-only = %+v, want an allow", got)
	}
}

// TestRulesNoBranchNoPush: without fb there is no branch a push could move,
// and the refusal is named for that and not for the ref the caller chose - the
// caller's ref is not what was wrong with the request.
func TestRulesNoBranchNoPush(t *testing.T) {
	id := Identity{Run: "run-a"}
	for _, ref := range []string{"refs/heads/" + runBranch, "refs/heads/main", "refs/tags/v1"} {
		req := Request{
			Kind:        KindPush,
			Repo:        jobRepo,
			UpdatesRead: true,
			Updates:     []RefUpdate{{Old: oidA, New: oidB, Ref: ref, HashLen: 40}},
		}
		if got := Decide(req, id, jobRepo, admittedBlock()); got.Allow || got.Reason != ReasonNoRunBranch {
			t.Errorf("a push of %s without fb = %+v, want %q", ref, got, ReasonNoRunBranch)
		}
	}
	// An identity whose token was minted before fb existed reads back empty
	// too, and is refused the same way (B1.1): the proxy never guesses a
	// branch for it.
	probe := Request{Kind: KindPush, Repo: jobRepo, UpdatesRead: true}
	if got := Decide(probe, id, jobRepo, admittedBlock()); got.Allow || got.Reason != ReasonNoRunBranch {
		t.Errorf("git's probe without fb = %+v, want %q", got, ReasonNoRunBranch)
	}
}

// TestRulesNotAdmittedByBlock: the published block is the admission source of
// a proxied job, which holds no token to be scoped by anything else (G3). A
// project that published none, and one whose allow-list does not carry this
// repository, both admit nothing.
func TestRulesNotAdmittedByBlock(t *testing.T) {
	req := classify(t, "GET", "https://bitbucket.org/acme/sandbox.git/info/refs?service=git-upload-pack")
	for _, tc := range []struct {
		name  string
		block *projectpolicy.BitbucketToken
	}{
		{"no published block", nil},
		{"an allow-list that does not carry this repository", &projectpolicy.BitbucketToken{AllowRepos: []string{"bitbucket/other/*"}, Proxy: true}},
		{"an empty allow-list, which admits nothing", &projectpolicy.BitbucketToken{AllowRepos: nil, Proxy: true}},
		{"a wildcard of another provider", &projectpolicy.BitbucketToken{AllowRepos: []string{"github/acme/*"}, Proxy: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Decide(req, runIdentity(), jobRepo, tc.block); got.Allow || got.Reason != ReasonNotAdmitted {
				t.Fatalf("Decide = %+v, want %q", got, ReasonNotAdmitted)
			}
		})
	}
	// The wildcard is the policy's own matcher and never crosses a "/", so a
	// pattern that stops short of the repository does not admit it.
	short := &projectpolicy.BitbucketToken{AllowRepos: []string{"bitbucket/ac*"}, Proxy: true}
	if got := Decide(req, runIdentity(), jobRepo, short); got.Allow || got.Reason != ReasonNotAdmitted {
		t.Fatalf("a pattern that does not match = %+v, want %q", got, ReasonNotAdmitted)
	}
}

// TestRulesProxyFalse: proxy: false is an installation that keeps mounting the
// token on its jobs (G9). Its runs hold the credential themselves and reach
// Bitbucket directly, so nothing is served through here - not even a fetch of
// a repository the block does list.
func TestRulesProxyFalse(t *testing.T) {
	block := &projectpolicy.BitbucketToken{AllowRepos: []string{"bitbucket/acme/*"}}
	req := classify(t, "GET", "https://bitbucket.org/acme/sandbox.git/info/refs?service=git-upload-pack")
	if got := Decide(req, runIdentity(), jobRepo, block); got.Allow || got.Reason != ReasonProxyOff {
		t.Fatalf("Decide with proxy off = %+v, want %q", got, ReasonProxyOff)
	}
	user := classify(t, "GET", "https://api.bitbucket.org/2.0/user")
	if got := Decide(user, runIdentity(), jobRepo, block); got.Allow || got.Reason != ReasonProxyOff {
		t.Fatalf("GET /user with proxy off = %+v, want %q", got, ReasonProxyOff)
	}
}

// TestRulesPathTricks: every spelling whose meaning depends on who decodes it
// is refused before anything is classified, because a path the rules read one
// way and git reads another is a ref nobody checked. The path handed to
// Classify is the escaped one, which is what the wire carries.
func TestRulesPathTricks(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
		query  url.Values
		want   string
	}{
		{"an encoded separator in the repository", "GET", "/repositories/acme/sandbox%2Fother/pullrequests", nil, ReasonPathMalformed},
		{"an encoded separator in the workspace", "GET", "/repositories/ac%2Fme/sandbox", nil, ReasonPathMalformed},
		{"an encoded separator in the upper case", "GET", "/repositories/acme/sandbox%2Fother", nil, ReasonPathMalformed},
		{"an encoded backslash", "GET", "/repositories/acme/sandbox%5cother", nil, ReasonPathMalformed},
		{"an encoded backslash in the upper case", "GET", "/repositories/acme/sandbox%5Cother", nil, ReasonPathMalformed},
		{"a dot segment", "GET", "/repositories/acme/../sandbox", nil, ReasonPathMalformed},
		{"an encoded dot segment", "GET", "/repositories/acme/%2e%2e/sandbox", nil, ReasonPathMalformed},
		{"a single-dot segment", "GET", "/repositories/acme/./sandbox", nil, ReasonPathMalformed},
		{"a trailing empty segment", "GET", "/repositories/acme/sandbox/", nil, ReasonPathMalformed},
		{"a doubled separator", "GET", "/repositories//acme/sandbox", nil, ReasonPathMalformed},
		{"a path with no leading separator", "GET", "repositories/acme/sandbox", nil, ReasonPathMalformed},
		{"a NUL in the repository", "GET", "/repositories/acme/sand%00box", nil, ReasonPathMalformed},
		{"a carriage return", "GET", "/repositories/acme/sandbox%0d%0apullrequests", nil, ReasonPathMalformed},
		{"an escape that is not one", "GET", "/repositories/acme/sand%zzbox", nil, ReasonPathMalformed},
		{"a bare percent", "GET", "/repositories/acme/sand%box", nil, ReasonPathMalformed},
		{"an encoded separator in a git path", "GET", "/acme/sand%2Fbox.git/info/refs", url.Values{"service": {"git-upload-pack"}}, ReasonPathMalformed},
		{"a dot segment in a git path", "POST", "/acme/../sandbox.git/git-receive-pack", nil, ReasonPathMalformed},
		{"a git path with a dot segment before the action", "GET", "/acme/sandbox.git/../info/refs", nil, ReasonPathMalformed},
		// Well-formed, and still not a repository: the segment does not
		// survive canonicalisation, so it names nothing a job account could
		// be.
		{"a repository that is not a name", "GET", "/repositories/acme/sand~box", nil, ReasonCallNotAllowed},
		{"a repository that is only .git", "GET", "/repositories/acme/.git", nil, ReasonCallNotAllowed},
		{"a git path for a nested repository", "GET", "/acme/group/sandbox.git/info/refs", url.Values{"service": {"git-upload-pack"}}, ReasonCallNotAllowed},
		{"a git path for a repository that is not a name", "GET", "/acme/sand~box.git/git-receive-pack", nil, ReasonCallNotAllowed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Classify(tc.method, tc.path, tc.query)
			var refusal *Refusal
			if !errors.As(err, &refusal) {
				t.Fatalf("Classify(%s %s) = %v, want a refusal", tc.method, tc.path, err)
			}
			if refusal.Reason != tc.want {
				t.Fatalf("Classify(%s %s) was refused as %q, want %q", tc.method, tc.path, refusal.Reason, tc.want)
			}
			if strings.Contains(err.Error(), tc.path) {
				t.Errorf("the refusal %q echoes the path it refused", err)
			}
		})
	}

	// An escape that is harmless is decoded rather than refused, and what is
	// classified is the repository the decode names: "sandb%6fx" is
	// "sandbox", and the rules decide on that, not on the caller's spelling.
	req := classify(t, "GET", "https://bitbucket.org/acme/sandb%6fx.git/info/refs?service=git-upload-pack")
	if req.Repo != jobRepo {
		t.Fatalf("an escaped repository classified as %q, want %q", req.Repo, jobRepo)
	}
	if got := Decide(req, runIdentity(), jobRepo, admittedBlock()); !got.Allow {
		t.Fatalf("a fetch of an escaped spelling of the run's repository = %+v, want an allow", got)
	}
}

// TestRulesRefusalsNeverEchoTheRequest: a refusal is a class, and a class
// carries no part of what was refused. The paths below are caller text - an
// attacker's, by definition, since they are the ones refused - and an audit
// line or a log that repeated one would be a place an attacker writes to. The
// last case is the one shape that is not refused while classifying: a
// well-formed path naming a repository that is simply not this run's, which
// only Decide can refuse, and which is refused by class too.
func TestRulesRefusalsNeverEchoTheRequest(t *testing.T) {
	const canary = "canary-canary-canary"
	for _, tc := range []struct {
		method string
		path   string
		query  url.Values
	}{
		{"GET", "/repositories/" + canary + "/sandbox%2F" + canary, nil},
		{"GET", "/repositories/acme/sandbox/" + canary, nil},
		{"POST", "/repositories/acme/sandbox/pullrequests/16/" + canary, nil},
		{"GET", "/repositories/acme/sandbox/pullrequests/16", url.Values{"fields": {canary}}},
		{"GET", "/repositories/acme/sandbox/pullrequests/" + canary, nil},
	} {
		_, err := Classify(tc.method, tc.path, tc.query)
		if err == nil {
			t.Fatalf("Classify(%s %s) was accepted", tc.method, tc.path)
		}
		if strings.Contains(err.Error(), canary) {
			t.Errorf("the refusal %q echoes the caller's bytes", err)
		}
	}

	// The rest is refused one layer up: these paths are well formed - a
	// repository name may be anything a repository name may be, and a git
	// path is a git path - so they classify, and what refuses them is the
	// run's own repository. Those refusals are classes too.
	for _, tc := range []struct {
		method string
		path   string
		query  url.Values
	}{
		{"GET", "/repositories/" + canary + "/sandbox/pullrequests/16", nil},
		{"GET", "/" + canary + "/sandbox.git/info/refs", url.Values{"service": {"git-upload-pack"}}},
		{"POST", "/" + canary + "/sandbox.git/git-receive-pack", nil},
	} {
		req, err := Classify(tc.method, tc.path, tc.query)
		if err != nil {
			t.Fatalf("Classify(%s %s) refused a well-formed path: %v", tc.method, tc.path, err)
		}
		v := Decide(req, runIdentity(), jobRepo, admittedBlock())
		if v.Allow {
			t.Fatalf("Classify(%s %s) was allowed", tc.method, tc.path)
		}
		if strings.Contains(v.Reason, canary) {
			t.Errorf("the refusal %q echoes the caller's bytes", v.Reason)
		}
	}
}

func TestClassifySrcListingTrailingSlash(t *testing.T) {
	for _, tc := range []struct{ url, path string }{
		{"https://x/2.0/repositories/ws/repo/src/abc123/", ""},
		{"https://x/2.0/repositories/ws/repo/src/abc123/docs/backlog/", "docs/backlog"},
	} {
		req := classify(t, http.MethodGet, tc.url)
		if req.Call != CallSrcRead || req.Path != tc.path || req.Rev != "abc123" || !req.Listing {
			t.Errorf("%s = %+v, want a src listing of %q", tc.url, req, tc.path)
		}
	}
	if req := classify(t, http.MethodGet, "https://x/2.0/repositories/ws/repo/src/abc123/a"); req.Listing {
		t.Error("a file read without a trailing slash is not a listing")
	}
}

func TestClassifyRefusesEmptyInnerSegment(t *testing.T) {
	for _, u := range []string{
		"https://x/2.0/repositories/ws/repo/src//",
		"https://x/2.0/repositories/ws/repo/src/abc123//",
		"https://x/2.0/repositories/ws/repo/src/abc123/a//",
		"https://x/2.0/repositories/ws/repo/src/abc123//a",
		"https://x/2.0/repositories/ws/repo/src/",
	} {
		if got := refusedClass(t, http.MethodGet, u); got != ReasonPathMalformed && got != ReasonCallNotAllowed {
			t.Errorf("%s refused as %q", u, got)
		}
	}
}

func TestClassifyRefusesTrailingSlashElsewhere(t *testing.T) {
	r := "https://x/2.0/repositories/ws/repo"
	for _, u := range []string{
		r + "/", r + "/commit/abcdef1/", r + "/pullrequests/", r + "/pullrequests/1/",
		r + "/pullrequests/1/comments/", r + "/refs/", r + "/refs/branches/",
		"https://x/ws/repo/info/refs/?service=git-upload-pack", "https://x/ws/repo/git-upload-pack/",
		"https://x/2.0/user/",
	} {
		refusedClass(t, http.MethodGet, u)
	}
	refusedClass(t, http.MethodPost, "https://x/ws/repo/git-upload-pack/")
	refusedClass(t, http.MethodPost, r+"/src/abc123/")
}

const srcPage = "https://x/2.0/repositories/ws/repo/src/abc123/?max_depth=100&pagelen=100&page="

func TestClassifySrcListingCursorPage(t *testing.T) {
	for _, page := range []string{"67sER", "2", "a-b_C9", strings.Repeat("a", 64)} {
		req := classify(t, http.MethodGet, srcPage+page)
		if req.Call != CallSrcRead || !req.Listing || req.Rev != "abc123" {
			t.Errorf("page=%s = %+v, want a src listing", page, req)
		}
	}
}

func TestValidParamPageCursor(t *testing.T) {
	for _, v := range []string{"67sER", "a-b_C9", "1", strings.Repeat("Z", 64)} {
		if err := validParam("page", v); err != nil {
			t.Errorf("page %q refused: %v", v, err)
		}
	}
	for _, v := range []string{"", strings.Repeat("a", 65), "a.b", "a/b", "a\\b", "a%2Fb", "a%2fb", "a b", "a+b", "a&x=1", "a?b", "a#b", "a=b", "..", "a:b", "a;b", "a\x00b", "a\nb", "\u00e9"} {
		if err := validParam("page", v); err == nil {
			t.Errorf("page %q accepted", v)
		}
	}
	for _, name := range []string{"pagelen", "max_depth"} {
		for _, v := range []string{"67sER", "a-b", "1234567890"} {
			if err := validParam(name, v); err == nil {
				t.Errorf("%s %q accepted, want digits only", name, v)
			}
		}
		if err := validParam(name, "100"); err != nil {
			t.Errorf("%s=100 refused: %v", name, err)
		}
	}
}

func TestClassifyRefusesBadListingCursor(t *testing.T) {
	for _, page := range []string{"a.b", "a%2Fb", "a%252Fb", "..", "a%00b", "a%0d%0a", "a&page=b", "a%26x%3D1", "a%3Fb", "a%23b", "a+b", "a%20b", strings.Repeat("a", 65), ""} {
		if got := refusedClass(t, http.MethodGet, srcPage+page); got != ReasonCallNotAllowed {
			t.Errorf("page=%q refused as %q, want %q", page, got, ReasonCallNotAllowed)
		}
	}
	// the cursor is for the listing parameters of a src read only
	for _, u := range []string{
		"https://x/2.0/repositories/ws/repo/src/abc123/?page=67sER&q=x",
		"https://x/2.0/repositories/ws/repo/refs/branches?page=a.b",
	} {
		refusedClass(t, http.MethodGet, u)
	}
}

func TestClassifyListingKeepsTheRealRefusal(t *testing.T) {
	if got := refusedClass(t, http.MethodGet, "https://x/2.0/repositories/ws/repo/src/abc123/?pagelen=x"); got != ReasonCallNotAllowed {
		t.Errorf("a bad listing query refused as %q, want %q", got, ReasonCallNotAllowed)
	}
	if got := refusedClass(t, http.MethodGet, "https://x/2.0/repositories/ws/repo/src/abc123/?page=67sER&bogus=1"); got != ReasonCallNotAllowed {
		t.Errorf("an unknown listing parameter refused as %q, want %q", got, ReasonCallNotAllowed)
	}
	for _, u := range []string{
		"https://x/2.0/repositories/ws/repo/src//",
		"https://x/2.0/repositories/ws/repo/src/abc123//?page=67sER",
		"https://x/2.0/repositories/ws/repo/pullrequests/1/",
	} {
		if got := refusedClass(t, http.MethodGet, u); got != ReasonPathMalformed {
			t.Errorf("%s refused as %q, want %q", u, got, ReasonPathMalformed)
		}
	}
}

func TestReviewersOfAnotherRepositoryAreRefused(t *testing.T) {
	req := classify(t, "GET", "https://api.bitbucket.org/2.0/repositories/acme/other/effective-default-reviewers?pagelen=100")
	if req.Call != CallDefaultReviewers || req.Repo != otherRepo {
		t.Fatalf("classified %+v, want %q in %s", req, CallDefaultReviewers, otherRepo)
	}
	wantRefused(t, Decide(req, runIdentity(), jobRepo, admittedBlock()), ReasonOtherRepository)
	id := runIdentity()
	id.ContextRepos = []string{otherRepo}
	wantRefused(t, Decide(req, id, jobRepo, admittedBlock()), ReasonCallNotAllowed)
}

func TestOnlyAWritingRunReadsReviewers(t *testing.T) {
	req := classify(t, "GET", "https://api.bitbucket.org/2.0/repositories/acme/sandbox/effective-default-reviewers?pagelen=100")
	if got := Decide(req, runIdentity(), jobRepo, admittedBlock()); !got.Allow {
		t.Errorf("a run with a branch = %+v, want an allow", got)
	}
	for name, id := range map[string]Identity{
		"a person":                      {Person: true, ReadOnly: true},
		"the orchestrator":              {Person: true, ReadOnly: true, Orchestrator: true},
		"an operator's clone":           {Person: true, ReadOnly: true, Clone: true},
		"a build or the review job":     {ReadOnly: true},
		"a read-only run with a branch": {Run: "run-r", Branch: runBranch, ReadOnly: true},
		"a review run with no branch":   {Run: "run-r", PRs: []int{9}},
	} {
		if got := Decide(req, id, jobRepo, admittedBlock()); got.Allow || got.Reason != ReasonCallNotAllowed {
			t.Errorf("%s = %+v, want %q", name, got, ReasonCallNotAllowed)
		}
	}
}
