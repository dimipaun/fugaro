package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// orchestratorLand is the landing step's side of the host, the runs bucket and
// the published policy, through the triage's own providers.
type orchestratorLand struct {
	*orchestratorTriage
	lc *localcfg.Config
	// slugOf places a repository, whose own kill switch and hold stop a landing.
	slugOf func(ctx context.Context, repo string) (string, error)
	// bots are the accounts already asked for, by repository.
	bots map[string]string
}

var _ orchestrator.LandHost = (*orchestratorLand)(nil)

func orchestratorLandSeams(d *orchestratorDaemon, t *orchestratorTriage) orchestrator.LandSeams {
	return orchestrator.LandSeams{Host: d.breakers.Land(newOrchestratorLand(d, t)), Policy: d.landing}
}

func newOrchestratorLand(d *orchestratorDaemon, t *orchestratorTriage) *orchestratorLand {
	return &orchestratorLand{orchestratorTriage: t, lc: d.lc, slugOf: d.repoSlug, bots: map[string]string{}}
}

func (l *orchestratorLand) LandStanding(ctx context.Context, repo string) (projectpolicy.LandingPolicy, string, error) {
	slug, err := l.slugOf(ctx, repo)
	if err != nil {
		return "", "", err
	}
	kills, err := budget.ReadKills(ctx, l.db, slug)
	if err != nil {
		return "", "", fmt.Errorf("the kill switches could not be read: %w", err)
	}
	if on, which := kills.On(); on {
		return "", "the " + which + " kill switch", nil
	}
	holds, err := budget.ReadHolds(ctx, l.db, slug)
	if err != nil {
		return "", "", fmt.Errorf("the holds could not be read: %w", err)
	}
	if h, scope := holds.InForce(budgetNow()); h != nil {
		return "", "a hold on the " + scope, nil
	}
	published, _, err := projectPolicyRead(ctx, l.lc)
	switch {
	case err != nil:
		return "", "", fmt.Errorf("the project's policy could not be read: %w", err)
	case !published.OrchestratorOn():
		return "", "the orchestrator's own switch", nil
	}
	return published.Landing(), "", nil
}

func (l *orchestratorLand) LandFacts(ctx context.Context, repo, runID string, tasks ...orchestrator.TaskPin) (orchestrator.LandFacts, error) {
	var f orchestrator.LandFacts
	store, _, err := l.storeOf(ctx, runID)
	if errors.Is(err, runstore.ErrNotFound) {
		return f, nil
	} else if err != nil {
		return f, err
	}
	rec, err := store.ReadRecord(ctx)
	if errors.Is(err, runstore.ErrNotFound) {
		return f, nil
	} else if err != nil {
		return f, err
	}
	recordFacts(ctx, store, rec, &f)
	if rec.PR == nil || rec.PR.Number <= 0 {
		return f, nil
	}
	prov, err := l.provider(ctx, repo)
	if err != nil {
		return f, err
	}
	f.Read, f.ReadErr = prov.LandRead(ctx, rec.PR.Number, rec.PushedHead)
	return l.openFacts(ctx, repo, prov, f, tasks)
}

// recordFacts adds what the run itself says of its work.
func recordFacts(ctx context.Context, store *runstore.Store, rec *runstore.Record, f *orchestrator.LandFacts) {
	f.Outcome, f.PushedHead, f.TestsPassed = rec.Outcome, rec.PushedHead, runner.VerifiedAt(rec, rec.PushedHead)
	if rec.FinishedAt != nil {
		f.PushedAt = *rec.FinishedAt
	}
	// The run can write its record, so the record only raises the rigor.
	if rec.Rigor.LevelOf() == rigor.Critical {
		f.Rigor = rigor.Critical
	}
	if rec.Outcome != runstore.OutcomeReady {
		found := triageFindingsRead(ctx, store, rec.RunID)
		runnerSeverities(found.List)
		f.NoOpenMajor = found.NoMajor()
		// A round with no verdict leaves the findings empty, as a clean one does. A
		// first-line round is the coder's own model: the senior review never came.
		if n := len(rec.Reviews); n > 0 && rec.PushedHead != "" {
			last := rec.Reviews[n-1]
			f.HeadReviewed = last.Head == rec.PushedHead && last.Tier != runstore.TierFirst && (last.Verdict == runstore.VerdictShip || last.Verdict == "changes")
		}
	}
}

// openFacts adds who opens Fugaro's pull requests, and what the gates ask of an open one.
func (l *orchestratorLand) openFacts(ctx context.Context, repo string, prov gitprov.Provider, f orchestrator.LandFacts, tasks []orchestrator.TaskPin) (_ orchestrator.LandFacts, err error) {
	if f.Read.PR.Number == 0 {
		return f, nil
	}
	if f.Authors, err = l.authors(ctx, repo, prov); err != nil {
		return f, fmt.Errorf("the account Fugaro opens pull requests as could not be read: %w", err)
	}
	if f.ReadErr != nil || f.Read.PR.State != gitprov.PROpen {
		return f, nil
	}
	cfg, layer, read, err := l.security(ctx, repo, f.Read.BaseSHA)
	if err != nil {
		return f, err
	}
	f.Layer, f.SecurityRead = layer, read
	if !read {
		return f, nil
	}
	f.RepoSecurity = cfg.Security
	asked, known, err := l.askedRigor(ctx, tasks)
	if err != nil || !known {
		return f, err
	}
	f.Rigor = rigor.Strictest(f.Rigor, asked, landRigor(cfg.RigorConfig(), repo, f.Read.Paths))
	return f, nil
}

// landRigor is the strictest level of a change to paths. An area's lower level
// replaces the one around it, so the level a run starts at counts too, and each
// path by itself. A run resolves its own without the repository's name, which
// skips what the project says of that repository, so both readings count.
func landRigor(cfg rigor.Config, repo string, paths []string) rigor.Rigor {
	level := rigor.Strictest(rigor.Resolve(cfg, rigor.Request{}).Level, rigor.Resolve(cfg, rigor.Request{Paths: paths}).Level)
	for _, p := range paths {
		level = rigor.Strictest(level, rigor.Resolve(cfg, rigor.Request{Repo: repo, Paths: []string{p}}).Level)
	}
	return level
}

// askedRigor is the strictest level that tasks ask for. known is false where one of
// them is gone or is not the one the daemon gave; an error is a read to try again.
func (l *orchestratorLand) askedRigor(ctx context.Context, tasks []orchestrator.TaskPin) (level rigor.Rigor, known bool, err error) {
	for _, pin := range tasks {
		if pin.RunID == "" || pin.Digest == "" {
			return "", false, nil
		}
		store, _, err := l.storeOf(ctx, pin.RunID)
		var ts *task.Spec
		var digest string
		if err == nil {
			ts, digest, err = store.ReadTaskDigest(ctx)
		}
		switch {
		case err != nil && !lastingRead(err):
			return "", false, fmt.Errorf("the task of run %s could not be read: %w", task.ShortRun(pin.RunID), err)
		case err != nil || digest != string(pin.Digest):
			return "", false, nil
		}
		level = rigor.Strictest(level, ts.Rigor)
	}
	return level, len(tasks) > 0, nil
}

// authors are the host accounts Fugaro opens repo's pull requests as.
func (l *orchestratorLand) authors(ctx context.Context, repo string, prov gitprov.Provider) ([]string, error) {
	if l.env.repoProvider(repo, nil) == gitprov.KindBitbucket {
		p, _, err := projectPolicyRead(ctx, l.lc)
		if err != nil || p == nil {
			return nil, err
		}
		var entries []projectpolicy.BitbucketTokenNode
		if p.BitbucketTokens != nil {
			entries = p.BitbucketTokens.Entries
		}
		own, _ := projectpolicy.BitbucketOwnIdentities(entries, p.BitbucketToken)
		return own, nil
	}
	if id := l.bots[repo]; id != "" {
		return []string{id}, nil
	}
	reader, ok := prov.(gitprov.BotAccountReader)
	if !ok {
		return nil, nil
	}
	bot, err := reader.BotAccount(ctx)
	if err != nil {
		return nil, err
	}
	l.bots[repo] = bot.ID
	return []string{bot.ID}, nil
}

// security is repo's fugaro.yaml at base over the project's published layer, which
// answers alone where there is no file, and that layer. read is false where one of
// them cannot be known; an error is a read to try again.
func (l *orchestratorLand) security(ctx context.Context, repo, base string) (own *config.Config, layer *config.ProjectRepos, read bool, err error) {
	found, err := freshLayer(ctx, l.lc)
	if err != nil {
		return nil, nil, false, err
	}
	data, err := readRepoConfigAtRef(ctx, l.env, repo, base)
	switch {
	case errors.Is(err, github.ErrFileNotFound), errors.Is(err, bitbucket.ErrFileNotFound):
		return &config.Config{Layer: found.Layer}, found.Layer, true, nil
	case err != nil:
		return nil, nil, false, fmt.Errorf("fugaro.yaml of %s: %w", repo, serviceReadShort(err))
	}
	if !isAnchoredFile(data) {
		found = foundLayer{}
	}
	rf, err := resolveFugaroYAML(ctx, data, l.lc, layerOptions{Found: &found})
	if err != nil {
		return nil, nil, false, err
	}
	if rf.Cfg == nil {
		return nil, found.Layer, false, nil
	}
	return rf.Cfg, found.Layer, true, nil
}

// freshLayer is the project's published layer as it is now, never a cached copy.
func freshLayer(ctx context.Context, lc *localcfg.Config) (foundLayer, error) {
	anchor, err := anchorOfProject(lc)
	if err != nil {
		return foundLayer{}, err
	}
	now := time.Now()
	layer, err := findLayer(ctx, getenvOS, anchor, lc, layerOptions{}, now)
	if err == nil && (layer.Unknown || layer.Layer != nil && !layer.CheckedAt.Equal(now)) {
		err = fmt.Errorf("the repo settings could not be read fresh: %s", layer.Note)
	}
	return layer, err
}

func (l *orchestratorLand) Merge(ctx context.Context, m orchestrator.LandMerge) (gitprov.MergeOutcome, error) {
	if l.env.repoProvider(m.Repo, nil) == gitprov.KindBitbucket {
		service, call := l.bitbucket(m)
		out, err := service.Merge(ctx, call)
		return out, landMergeError(err)
	}
	prov, err := l.provider(ctx, m.Repo)
	if err != nil {
		return "", err
	}
	if err := prov.Merge(ctx, m.Number, m.HeadSHA); err != nil {
		return "", landMergeError(err)
	}
	return gitprov.MergeDone, nil
}

func (l *orchestratorLand) bitbucket(m orchestrator.LandMerge) (*creds.ServiceBitbucketMerge, creds.BitbucketMergeRequest) {
	return &creds.ServiceBitbucketMerge{URL: l.identity.url, IDToken: orchestratorIdentityToken(l.identity)},
		creds.BitbucketMergeRequest{Repository: m.Repo, Number: m.Number, HeadSHA: m.HeadSHA, Base: m.Base, Branch: m.Branch}
}

// landMergeError marks the credentials service's refusals that stay until a
// person acts. Its answer carries a code and no sentence, so the words are here.
func landMergeError(err error) error {
	var a *httpjson.ServiceAnswer
	if !errors.As(err, &a) {
		return err
	}
	says := map[string]string{
		creds.MergeReasonNotGranted:     "the GitHub App lacks a permission, probably Administration: Read-only: run `fugaro doctor`",
		creds.MergeReasonMayBypass:      "the GitHub App may bypass the base branch's rules: take it off their bypass lists",
		creds.MergeReasonBypassUnknown:  "GitHub does not say if its App may bypass the base's rules: merge it by hand",
		creds.MergeReasonRulesForbidden: "GitHub hides the base's rules, as for a free plan's private repository: merge it by hand",
		"no-app-key":                    "the service has no GitHub App key: run `fugaro creds set github-app-key < KEY-FILE`",
		"bad-app-key":                   "the stored GitHub App key is bad: run `fugaro creds set github-app-key < KEY-FILE`",
		bitbucket.MergeNotPermitted:     "the Bitbucket token may not merge: give it write access to pull requests",
		bitbucket.MergeHostRefused:      "Bitbucket refused: look at the merge checks on the pull request",
		bitbucket.MergeDraftRefused:     "Bitbucket would not change the draft: change it by hand",
		bitbucket.MergeQueued:           "the base branch has a merge queue: merge it there",
		bitbucket.MergeOtherAuthor:      "no account known as Fugaro's own opened it: merge it by hand",
		bitbucket.MergeDraft:            "it is a draft: mark it ready",
	}[a.Reason]
	if says == "" {
		return err
	}
	return fmt.Errorf("%w: %s", gitprov.ErrMergeRefused, says)
}

// runnerSeverities puts the two words only the runner writes in the gates' own.
// Any other word is the gate's to refuse.
func runnerSeverities(list []orchestrator.Finding) {
	for i, f := range list {
		switch f.Severity {
		case "blocker":
			list[i].Severity = orchestrator.SeverityCritical
		case "nit":
			list[i].Severity = orchestrator.SeverityLow
		}
	}
}
