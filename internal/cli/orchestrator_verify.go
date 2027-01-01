package cli

import (
	"context"
	"errors"
	"fmt"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// verifyDaemonReview is the signed review the daemon may act on: the one made
// by run, for this repository slug, pull request, head and base. Every expected
// value is the daemon's own, never the artifact's or the run record's. An error
// matching runner.ErrReviewVerifyUnavailable may pass on a later try.
func verifyDaemonReview(ctx context.Context, lc *localcfg.Config, id orchestratorIdentity, bucket *blob.Bucket, run, slug string, pr int, head, base string) (runner.ReviewArtifact, error) {
	var none runner.ReviewArtifact
	for _, want := range []struct {
		name    string
		missing bool
	}{
		{"run", run == ""}, {"repository", slug == ""}, {"pull request", pr <= 0}, {"head", head == ""}, {"base", base == ""},
	} {
		if want.missing {
			return none, fmt.Errorf("the review cannot be checked: the daemon's record names no %s", want.name)
		}
	}
	token := orchestratorIdentityToken(id)
	if token == nil {
		return none, errors.New("the review cannot be checked: this installation gives the daemon no identity at a credentials service")
	}
	store := runstore.Open(bucket, slug, run)
	data, err := store.ReadFile(ctx, runstore.ArtifactPrefix+runner.ReviewArtifactName)
	if errors.Is(err, runstore.ErrNotFound) {
		return none, fmt.Errorf("run %s left no review artifact: %w", run, err)
	}
	if err != nil {
		return none, fmt.Errorf("the review of run %s cannot be read: %w", run, err)
	}
	// An absent signature is VerifyReviewArtifact's to refuse.
	sig, err := store.ReadFile(ctx, runstore.ArtifactPrefix+runner.ReviewSignName)
	if err != nil && !errors.Is(err, runstore.ErrNotFound) {
		return none, fmt.Errorf("the review signature of run %s cannot be read: %w", run, err)
	}
	account, err := signedRunAccount(ctx, lc, store, slug, run)
	if err != nil {
		return none, err
	}
	art, err := runner.VerifyReviewArtifact(ctx, data, string(sig),
		runner.ReviewExpectation{ReviewRun: run, Repository: slug, PR: pr, HeadSHA: head},
		runner.ServiceVerifier{URL: id.url, IDToken: token, Account: account, Run: run, Repository: slug})
	if err != nil {
		return none, err
	}
	// The signature does not say which base the daemon expects, so a pull
	// request moved to another base after its review is caught here.
	if art.Base != base {
		return none, fmt.Errorf("%w: it was made against base %q, and the pull request's is %q", runner.ErrReviewArtifact, art.Base, base)
	}
	return art, nil
}
