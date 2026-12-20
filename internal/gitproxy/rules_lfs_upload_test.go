package gitproxy

//fugaro:labels core

import (
	"errors"
	"strings"
	"testing"
)

const lfsBatchURL = "https://bitbucket.org/acme/sandbox.git/info/lfs/objects/batch"

func uploadBatch(t *testing.T, ref string) Request {
	t.Helper()
	req := classify(t, "POST", lfsBatchURL)
	req.LFSOperation, req.LFSRef = LFSOperationUpload, ref
	return req
}

func TestLFSUploadFollowsPushRule(t *testing.T) {
	got := Decide(uploadBatch(t, "refs/heads/"+runBranch), runIdentity(), jobRepo, admittedBlock())
	if !got.Allow || got.Reason != string(KindPush) {
		t.Fatalf("an upload to the run's branch = %+v, want the push's allow", got)
	}
}

func TestLFSUploadRefusedWithoutPush(t *testing.T) {
	ro := runIdentity()
	ro.ReadOnly = true
	wantRefused(t, Decide(uploadBatch(t, "refs/heads/"+runBranch), ro, jobRepo, admittedBlock()), ReasonCallNotAllowed)
	// A batch op that is neither download nor upload stays refused for a writer.
	req := uploadBatch(t, "refs/heads/"+runBranch)
	req.LFSOperation = "verify"
	wantRefused(t, Decide(req, runIdentity(), jobRepo, admittedBlock()), ReasonCallNotAllowed)
}

func TestLFSUploadNoRefRefused(t *testing.T) {
	wantRefused(t, Decide(uploadBatch(t, ""), runIdentity(), jobRepo, admittedBlock()), ReasonCallNotAllowed)
}

func TestLFSUploadOtherBranchRefused(t *testing.T) {
	wantRefused(t, Decide(uploadBatch(t, "refs/heads/main"), runIdentity(), jobRepo, admittedBlock()), ReasonOtherRef)
	wantRefused(t, Decide(uploadBatch(t, "refs/tags/v1"), runIdentity(), jobRepo, admittedBlock()), ReasonTagRef)
	// Another repository is still that repository's refusal.
	req := uploadBatch(t, "refs/heads/"+runBranch)
	req.Repo = otherRepo
	wantRefused(t, Decide(req, runIdentity(), jobRepo, admittedBlock()), ReasonOtherRepository)
}

func TestLFSUploadContextReviewPersonRefused(t *testing.T) {
	ctx := classify(t, "POST", ctxBase+"info/lfs/objects/batch")
	ctx.LFSOperation, ctx.LFSRef = LFSOperationUpload, "refs/heads/"+runBranch
	wantRefused(t, Decide(ctx, ctxIdentity(), jobRepo, admittedBlock()), ReasonCallNotAllowed)

	review := Identity{Run: "run-r", PRs: []int{7}}
	wantRefused(t, Decide(uploadBatch(t, "refs/heads/"+runBranch), review, jobRepo, admittedBlock()), ReasonCallNotAllowed)

	person := Identity{Person: true, Branch: runBranch}
	wantRefused(t, Decide(uploadBatch(t, "refs/heads/"+runBranch), person, jobRepo, admittedBlock()), ReasonCallNotAllowed)
}

func TestLFSBatchRef(t *testing.T) {
	body := `{"operation":"upload","ref":{"name":"refs/heads/x"},"objects":[]}`
	op, consumed, err := ReadLFSBatch(strings.NewReader(body), 1<<16)
	if err != nil || op != LFSOperationUpload {
		t.Fatalf("ReadLFSBatch = %q, %v", op, err)
	}
	if got := LFSBatchRef(consumed); got != "refs/heads/x" {
		t.Fatalf("LFSBatchRef = %q", got)
	}
	if got := LFSBatchRef([]byte(`{"operation":"upload"}`)); got != "" {
		t.Fatalf("no ref = %q", got)
	}
	// A ref spelled in another case is a key the other side may read apart.
	for _, b := range []string{
		`{"operation":"upload","Ref":{"name":"refs/heads/x"}}`,
		`{"operation":"upload","ref":{"NAME":"refs/heads/x"}}`,
		`{"operation":"upload","ref":{"name":"refs/heads/x"},"ref":{"name":"refs/heads/y"}}`,
	} {
		if _, _, err := ReadLFSBatch(strings.NewReader(b), 1<<16); !errors.Is(err, ErrLFSBatchMalformed) {
			t.Errorf("%s: err = %v, want malformed", b, err)
		}
	}
}
