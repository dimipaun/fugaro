package gitproxy

//fugaro:labels core

import "testing"

const ctxBase = "https://bitbucket.org/acme/other.git/"

func ctxIdentity() Identity {
	id := runIdentity()
	id.ContextRepos = []string{otherRepo}
	return id
}

func wantRefused(t *testing.T, got Verdict, reason string) {
	t.Helper()
	if got.Allow || got.Reason != reason {
		t.Fatalf("verdict = %+v, want a refusal %q", got, reason)
	}
}

func TestRulesContextFetchAllowed(t *testing.T) {
	for _, req := range []Request{
		classify(t, "GET", ctxBase+"info/refs?service=git-upload-pack"),
		classify(t, "POST", ctxBase+"git-upload-pack"),
		classify(t, "GET", ctxBase+"info/lfs/objects/9c1f4c3c2b1a0f9e8d7c6b5a4938271605f4e3d2c1b0a9988776655443322110"),
	} {
		if got := Decide(req, ctxIdentity(), jobRepo, admittedBlock()); !got.Allow || got.Reason != string(KindFetch) {
			t.Errorf("%+v = %+v, want a fetch allow", req, got)
		}
	}
	batch := classify(t, "POST", ctxBase+"info/lfs/objects/batch")
	batch.LFSOperation = LFSOperationDownload
	if got := Decide(batch, ctxIdentity(), jobRepo, admittedBlock()); !got.Allow {
		t.Errorf("an LFS download batch = %+v, want an allow", got)
	}
}

func TestRulesContextLFSUploadRefused(t *testing.T) {
	batch := classify(t, "POST", ctxBase+"info/lfs/objects/batch")
	for _, op := range []string{"upload", ""} {
		batch.LFSOperation = op
		wantRefused(t, Decide(batch, ctxIdentity(), jobRepo, admittedBlock()), ReasonCallNotAllowed)
	}
}

func TestRulesContextPushRefused(t *testing.T) {
	// The run's own repository would allow this ref; the context one never does.
	push := classify(t, "POST", ctxBase+"git-receive-pack")
	push.UpdatesRead, push.Updates = true, []RefUpdate{{Old: oidA, New: oidB, Ref: "refs/heads/" + runBranch, HashLen: 40}}
	wantRefused(t, Decide(push, ctxIdentity(), jobRepo, admittedBlock()), ReasonContextReadOnly)
	adv := classify(t, "GET", ctxBase+"info/refs?service=git-receive-pack")
	wantRefused(t, Decide(adv, ctxIdentity(), jobRepo, admittedBlock()), ReasonContextReadOnly)
}

func TestRulesContextRESTRefused(t *testing.T) {
	rest := classify(t, "GET", "https://api.bitbucket.org/2.0/repositories/acme/other/pullrequests/1")
	wantRefused(t, Decide(rest, ctxIdentity(), jobRepo, admittedBlock()), ReasonCallNotAllowed)
}

func TestRulesContextNotListedRefused(t *testing.T) {
	for _, name := range []string{"third", "other-x", "oth"} {
		req := classify(t, "GET", "https://bitbucket.org/acme/"+name+".git/info/refs?service=git-upload-pack")
		wantRefused(t, Decide(req, ctxIdentity(), jobRepo, admittedBlock()), ReasonOtherRepository)
	}
}

func TestRulesContextNotAdmitted(t *testing.T) {
	block := admittedBlock()
	block.AllowRepos = []string{jobRepo}
	req := classify(t, "GET", ctxBase+"info/refs?service=git-upload-pack")
	wantRefused(t, Decide(req, ctxIdentity(), jobRepo, block), ReasonNotAdmitted)
}

func TestRulesContextPersonRefused(t *testing.T) {
	id := ctxIdentity()
	id.Person = true
	req := classify(t, "GET", ctxBase+"info/refs?service=git-upload-pack")
	wantRefused(t, Decide(req, id, jobRepo, admittedBlock()), ReasonOtherRepository)
}

// TestRulesOwnRepoUnchanged: listing the run's own repository in ContextRepos
// leaves its verdicts as they are, a push included.
func TestRulesOwnRepoUnchanged(t *testing.T) {
	plain, listed := runIdentity(), runIdentity()
	listed.ContextRepos = []string{jobRepo, otherRepo}
	push := classify(t, "POST", "https://bitbucket.org/acme/sandbox.git/git-receive-pack")
	push.UpdatesRead, push.Updates = true, []RefUpdate{{Old: oidA, New: oidB, Ref: "refs/heads/" + runBranch, HashLen: 40}}
	adv := classify(t, "GET", "https://bitbucket.org/acme/sandbox.git/info/refs?service=git-receive-pack")
	fetch := classify(t, "GET", "https://bitbucket.org/acme/sandbox.git/info/refs?service=git-upload-pack")
	for _, req := range []Request{push, adv, fetch} {
		a, b := Decide(req, plain, jobRepo, admittedBlock()), Decide(req, listed, jobRepo, admittedBlock())
		if a != b || !a.Allow {
			t.Errorf("%s: plain %+v, listed %+v, want equal allows", req.Kind, a, b)
		}
	}
}
