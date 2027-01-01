package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// verifyDaemonReview is the signed review the daemon may act on: the one made
// by run, for this repository slug, pull request, head, base and the digest of
// the task the daemon wrote (task.Digest). Every expected value is the daemon's
// own, never the artifact's or the run record's. An error matching
// runner.ErrReviewVerifyUnavailable may pass on a later try.
func verifyDaemonReview(ctx context.Context, lc *localcfg.Config, id orchestratorIdentity, bucket *blob.Bucket, run, slug string, pr int, head, base, taskDigest string) (runner.ReviewArtifact, error) {
	var none runner.ReviewArtifact
	for _, want := range []struct {
		name    string
		missing bool
	}{
		{"run", run == ""}, {"repository", slug == ""}, {"pull request", pr <= 0}, {"head", head == ""}, {"base", base == ""},
		{"task digest", !token.ValidTaskDigest(taskDigest)},
	} {
		if want.missing {
			return none, fmt.Errorf("the review cannot be checked: the daemon's record names no %s", want.name)
		}
	}
	idToken := orchestratorIdentityToken(id)
	if idToken == nil {
		return none, errors.New("the review cannot be checked: this installation gives the daemon no identity at a credentials service")
	}
	store := runstore.Open(bucket, slug, run)
	read := func(name string) ([]byte, error) {
		data, err := store.ReadFile(ctx, runstore.ArtifactPrefix+name)
		// An object that is not there, or that no reader takes, stays so: only a
		// read that failed may pass on a later try.
		if err == nil || errors.Is(err, runstore.ErrNotFound) || errors.Is(err, runstore.ErrCorrupt) || errors.Is(err, runstore.ErrTooLarge) {
			return data, err
		}
		return nil, fmt.Errorf("%w: %w", runner.ErrReviewVerifyUnavailable, err)
	}
	data, err := read(runner.ReviewArtifactName)
	if errors.Is(err, runstore.ErrNotFound) {
		return none, fmt.Errorf("run %s left no review artifact: %w", run, err)
	}
	if err != nil {
		return none, fmt.Errorf("the review of run %s cannot be read: %w", run, err)
	}
	// An absent signature is VerifyReviewArtifact's to refuse.
	sig, err := read(runner.ReviewSignName)
	if err != nil && !errors.Is(err, runstore.ErrNotFound) {
		return none, fmt.Errorf("the review signature of run %s cannot be read: %w", run, err)
	}
	taskSig, err := read(runner.ReviewTaskSignName)
	if errors.Is(err, runstore.ErrNotFound) {
		return none, errors.New("it does not say which task it ran: its job image is probably older than Fugaro, run `fugaro update`")
	}
	if err != nil {
		return none, fmt.Errorf("the task signature of run %s cannot be read: %w", run, err)
	}
	// The sign route signs under this account whatever the task names, and the
	// task is the run's own to rewrite.
	account, err := reviewKeyAccount(ctx, lc)
	if err != nil {
		return none, fmt.Errorf("%w: the account reviews are signed under cannot be read: %w", runner.ErrReviewVerifyUnavailable, err)
	}
	verifier := runner.ServiceVerifier{URL: id.url, IDToken: idToken, Account: account, Run: run, Repository: slug}
	art, err := runner.VerifyReviewArtifact(ctx, data, string(sig),
		runner.ReviewExpectation{ReviewRun: run, Repository: slug, PR: pr, HeadSHA: head},
		verifier)
	if err != nil {
		return none, err
	}
	verifier.TaskDigest = taskDigest
	sum := sha256.Sum256(data)
	err = verifier.Verify(ctx, hex.EncodeToString(sum[:]), strings.TrimSpace(string(taskSig)))
	if errors.Is(err, runner.ErrReviewCallRefused) {
		// It took the call above, which names no task.
		return none, fmt.Errorf("the credentials service is older than Fugaro and cannot check its task, run `fugaro update`: %w", err)
	}
	if err != nil {
		return none, fmt.Errorf("run %s is not shown to have run the task the daemon wrote: %w", run, err)
	}
	// The signature does not say which base the daemon expects, so a pull
	// request moved to another base after its review is caught here.
	if art.Base != base {
		return none, fmt.Errorf("%w: %w: it was made against base %q, and the pull request's is %q", runner.ErrReviewArtifact, runner.ErrReviewMoved, art.Base, base)
	}
	return art, nil
}
