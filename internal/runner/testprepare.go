package runner

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/testreg"
)

const (
	// testPrepareTimeout bounds everything below, which the run's start waits for.
	testPrepareTimeout = 5 * time.Minute
	// ciReadTimeout is the CI host's share of it: the rest is for counting what
	// was read.
	ciReadTimeout = 3 * time.Minute
	// maxFullCIErr bounds the reason a run's record keeps, in runes.
	maxFullCIErr = 500
)

// ciRuns opens the reader of the repository's full CI, a var so a test can
// stand one in.
var ciRuns = (*run).githubCIRuns

// keepsTestHistory is whether this run reads and writes the repository's test
// history. A challenger arm repeats its pair's run, and the other modes verify
// no change of their own.
func (r *run) keepsTestHistory() bool {
	return r.d.Bucket != nil && r.verifySettings != nil && r.verifySettings.TestHistory &&
		!r.shadow && !r.review && !r.evaluate && !r.artifact
}

func (r *run) testStore() testreg.BucketStore {
	return testreg.BucketStore{Bucket: r.d.Bucket, Slug: r.d.Store.Slug()}
}

// prepareTests folds what earlier runs left into the registry and counts the
// full CI runs nobody has (D5002, D5009). It runs before the agent, whose git
// could move what a commit range answers. A failure warns and no more.
func (r *run) prepareTests(ctx context.Context) {
	if !r.keepsTestHistory() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, testPrepareTimeout)
	defer cancel()
	warn := func(msg string, err error) {
		r.d.Log.Warn(msg, "err", safetext.OneLine(r.redact(err.Error())))
	}
	defer func() {
		if p := recover(); p != nil {
			warn("preparing the test history failed", fmt.Errorf("%v", p))
		}
	}()
	// First, so that a miss is judged with every earlier run's selection.
	if _, err := r.testStore().Fold(ctx, func(reg *testreg.Registry) { testreg.Prune(reg, r.d.WorkDir) }); err != nil {
		warn("the test registry was not fully updated", err)
	}
	// The log is gone with the container; the record keeps the reason, clipped:
	// an ingest names every file it skipped.
	ciWarn := func(msg string, err error) {
		warn(msg, err)
		r.tests.fullCIErr = safetext.Clip(msg+": "+safetext.OneLine(r.redact(err.Error())), maxFullCIErr)
	}
	if r.wf.TestSelection == nil || r.wf.TestSelection.FullCI.Workflow == "" {
		return
	}
	ci, err := ciRuns(r)
	if err != nil {
		ciWarn("full CI was not read", err)
		return
	}
	base := r.cfg.Git.BaseBranch
	// A full run may be of a commit newer than the checkout, and its range as old
	// as the last one counted.
	if err := r.repo.FetchHistory(ctx, base); err != nil {
		ciWarn("fetching the base branch for full CI failed", err)
		return
	}
	misses, err := testreg.Ingest{
		Store: r.testStore(), CI: ci, Dir: r.d.WorkDir, Repo: r.spec.Repo,
		Workflow: r.wf.TestSelection.FullCI.Workflow, Branch: base, ReadTimeout: ciReadTimeout,
	}.Run(ctx)
	r.tests.misses = misses
	if err != nil {
		ciWarn("full CI was not fully read", err)
		return
	}
	r.d.Log.Info("full CI read into the test registry", "misses", len(misses))
}

// githubCIRuns reads GitHub Actions with the run's Actions token, and answers
// what a commit range holds from the clone.
func (r *run) githubCIRuns() (testreg.CIRuns, error) {
	if r.actionsToken == nil {
		return nil, errors.New("only a GitHub repository served by the credentials service has its full CI read")
	}
	owner, name, ok := gitprov.SplitRepo(r.spec.Repo)
	if !ok {
		return nil, errors.New("the repository is not owner/name")
	}
	return github.NewActions(github.ActionsOptions{
		Owner: owner, Repo: name, Token: registeredToken{r.actionsToken, r.addSecret},
		BaseURL:   envLookup(r.d.Env, providers.EnvGitHubAPIURL),
		MergedPRs: r.repo.MergedPRs, ChangedFiles: r.repo.ChangedPathsBetween,
	})
}

// registeredToken registers every token its source hands out for redaction.
type registeredToken struct {
	src gitprov.TokenSource
	add func(string)
}

func (t registeredToken) Token(ctx context.Context, minValid time.Duration) (string, time.Time, error) {
	tok, exp, err := t.src.Token(ctx, minValid)
	t.add(tok)
	return tok, exp, err
}
