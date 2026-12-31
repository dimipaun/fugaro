// The ladder's production readings (L7): what the daemon knows about one
// stalled item from its runs, its host and the published policy, the comment a
// move posts and the log's keyed reads.
package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/engine"
	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/task"
)

// orchestratorLadderReader is the ladder's reading, comment, engine and log
// seams over the triage's bucket, database, identity and cached providers.
type orchestratorLadderReader struct{ *orchestratorTriage }

var (
	_ orchestrator.LadderReader    = orchestratorLadderReader{}
	_ orchestrator.LadderCommenter = orchestratorLadderReader{}
	_ orchestrator.LadderEngines   = orchestratorLadderReader{}
	_ orchestrator.BeyondLog       = orchestratorLadderReader{}
)

// ladderPR is where an item's pull request is: the repository its run was for,
// that run's storage slug and the number, 0 for a run on no pull request. A
// missing record is runstore.ErrNotFound.
func (r orchestratorLadderReader) ladderPR(ctx context.Context, item orchestrator.WorkItem) (repo, slug string, pr int, err error) {
	store, slug, err := r.storeOf(ctx, item.RunID)
	if err != nil {
		return "", "", 0, err
	}
	rec, err := store.ReadRecord(ctx)
	if err != nil {
		return "", "", 0, err
	}
	repo, err = r.repoFor(ctx, store, slug, orchestrator.TriageTarget{RunID: item.RunID, Item: item})
	if err != nil {
		return "", "", 0, err
	}
	if rec.PR != nil && rec.PR.Number > 0 {
		return repo, slug, rec.PR.Number, nil
	}
	// A follow-up that died before recording one still names it in its task.
	spec, err := store.ReadTask(ctx)
	if err != nil {
		return "", "", 0, err
	}
	return repo, slug, spec.PR, nil
}

// LadderFacts reads one item (orchestrator.LadderReader).
func (r orchestratorLadderReader) LadderFacts(ctx context.Context, item orchestrator.WorkItem) (orchestrator.LadderReading, error) {
	var unread orchestrator.LadderReading
	repo, slug, pr, err := r.ladderPR(ctx, item)
	switch {
	case errors.Is(err, runstore.ErrNotFound):
		return unread, nil
	case err != nil:
		return unread, err
	case pr == 0:
		return orchestrator.LadderReading{Read: true}, nil
	}
	prov, err := r.provider(ctx, repo)
	if err != nil {
		return unread, err
	}
	info, err := prov.PullRequest(ctx, pr)
	if err != nil {
		return unread, err
	}
	state, err := orchestrator.ReadState(ctx, r.db, r.id, orchestrator.RoleOrchestrator)
	if err != nil {
		return unread, err
	}
	spend, err := itemSpend(ctx, r.bucket, state, item)
	if err != nil {
		return unread, err
	}
	now, ok := r.db.ServerNow()
	if !ok {
		return unread, orchestrator.ErrNoServerTime
	}
	rows, err := loadRows(ctx, r.env, lsFilter{slugs: []string{slug}, since: now.Add(-followUpLookback), pr: pr, warn: r.warn, noCache: true}, now)
	if err != nil {
		return unread, err
	}
	if !spend.read || spend.started.IsZero() || len(rows) == 0 ||
		slices.ContainsFunc(rows, func(x runview.Row) bool { return x.Status == runview.StatusError }) {
		return unread, nil
	}
	elapsed := now.Sub(spend.started)
	if r.clearSince != nil {
		// Or a rung held past the ceiling would be skipped, and a person asked.
		elapsed = min(elapsed, now.Sub(r.clearSince(repo)))
	}
	ladders, _, err := r.entry(ctx, orchestrator.EntryID(item.ID, "ladder-r2"))
	if err != nil {
		return unread, err
	}
	out := orchestrator.LadderReading{
		Read:    true,
		PROpen:  info.State == gitprov.PROpen,
		HeadSHA: info.HeadSHA,
		Elapsed: max(0, elapsed),
		CostUSD: spend.cost,
	}
	// A review going is left out of the rows, and shows only in their state.
	if s := rows[0].PRState; s == prStateLive || s == prStatePaused {
		out.Running = rows[0].RunID // no RunningSince: this one may have ended
		if i := slices.IndexFunc(rows, func(x runview.Row) bool {
			return prGoing(x.Status) || x.Status == string(runstore.StatusPaused)
		}); i >= 0 {
			out.Running = rows[i].RunID
			if at := rows[i].StartedAt; at != nil {
				out.RunningSince = *at
			} else if out.RunningSince, err = runstore.RunTime(out.Running); err != nil {
				return unread, err
			}
		}
	}
	newest, reviewed := false, false
	for _, row := range rows {
		id := row.RunID
		var rec *runstore.Record
		if out.Mode == "" || !reviewed {
			rec, err = runstore.Open(r.bucket, slug, id).ReadRecord(ctx)
			if err != nil && !errors.Is(err, runstore.ErrNotFound) {
				return unread, err
			}
			if rec != nil && !reviewed && len(rec.Reviews) > 0 {
				reviewed = true
				out.LastReviewBlocking = rec.Outcome != runstore.OutcomeReady && rec.Reviews[len(rec.Reviews)-1].Verdict != "ship"
			}
		}
		if (newest && out.Mode != "") || row.Status == runview.StatusUnlaunched {
			continue
		}
		spec, err := readTask(ctx, r.env, slug, id)
		if err != nil && !errors.Is(err, runstore.ErrNotFound) {
			return unread, err
		}
		if spec != nil && (spec.Mode == recipe.ModeReview || spec.Mode == recipe.ModeEvaluate) {
			continue
		}
		// A review or judge run resolves its own level, never the work's.
		if out.Mode == "" && rec != nil {
			out.Mode = rec.Rigor.LevelOf()
		}
		if newest {
			continue
		}
		// A run a budget or a person stopped leaves the pull request to a person.
		stopped := row.Status == string(runstore.StatusHalted) || row.Status == string(runstore.StatusCancelled)
		if row.Recipe == orchestrator.RecipeRebase && !stopped {
			continue
		}
		newest = true
		out.Stalled = out.PROpen && !stopped && (row.Outcome != string(runstore.OutcomeReady) || id == ladders.RunID)
	}
	if out.Mode == "" {
		return unread, nil
	}
	out.Churn = escalation.Churn(out.Mode, ladderRounds(spend.records))
	return out, nil
}

// ladderRounds are the triage rounds of the item's runs, oldest first.
//
// shortcut: a run record keeps a finding's key and neither its file nor its
// score, so churn can answer "same" and never "new_minor"; read the signed
// review.json when that answer is wanted.
func ladderRounds(records []*runstore.Record) []escalation.Round {
	var rounds []escalation.Round
	for _, rec := range records {
		if rec.Triage == nil {
			continue
		}
		for _, tr := range rec.Triage.Rounds {
			var round escalation.Round
			for _, e := range tr.Entries {
				round = append(round, escalation.Finding{Key: e.Key})
			}
			rounds = append(rounds, round)
		}
	}
	return rounds
}

// LadderEngines answers the published catalog's strengths and the engine the
// published policy gives the item's repository.
func (r orchestratorLadderReader) LadderEngines(ctx context.Context, item orchestrator.WorkItem) (map[string]int, string, error) {
	p, found, err := projectPolicyRead(ctx, r.env.lc)
	if err != nil || !found || p == nil {
		return nil, "", err
	}
	strengths := map[string]int{}
	for name, e := range p.Engines {
		if e.Strength != nil {
			strengths[name] = *e.Strength
		}
	}
	cfg := engine.Config{Catalog: p.Engines}
	if p.Engine != nil {
		cfg.Project, cfg.ProjectRepos, cfg.ProjectAreas = p.Engine.Default, p.Engine.Repos, p.Engine.Areas
	}
	res, _ := engine.Resolve(cfg, engine.Request{Repo: item.Repo})
	return strengths, res.Name, nil
}

// LadderComment posts a move through the credentials service, which writes its
// own words: only the marker's rung and run are read from body.
func (r orchestratorLadderReader) LadderComment(ctx context.Context, item orchestrator.WorkItem, body string) error {
	ladderRun, rung, ok := gitprov.TransitionOf(body)
	if !ok {
		return fmt.Errorf("%w: the comment names no run and rung", creds.ErrLadderComment)
	}
	repo, _, pr, err := r.ladderPR(ctx, item)
	if err != nil {
		return err
	}
	prov, err := r.provider(ctx, repo)
	if err != nil {
		return err
	}
	info, err := prov.PullRequest(ctx, pr)
	if err != nil {
		return err
	}
	// The service corroborates the run that opened the pull request, which a
	// retried item no longer names.
	opener, ok := task.BranchRunID(info.SourceBranch)
	if !ok {
		return fmt.Errorf("%w: the pull request's branch names no run", creds.ErrLadderComment)
	}
	local, _ := r.env.localRepo(repo)
	client := &creds.ServiceLadderComment{URL: r.identity.url, AppID: local.GitHubAppID, IDToken: orchestratorIdentityToken(r.identity)}
	return client.Comment(ctx, repo, pr, opener, rung, ladderRun)
}

// entry is the log line under id, and whether there is one.
func (r orchestratorLadderReader) entry(ctx context.Context, id string) (orchestrator.Entry, bool, error) {
	var e orchestrator.Entry
	path, err := orchestrator.PathAudit(r.id)
	if err != nil {
		return e, false, err
	}
	found, err := r.db.Get(ctx, path+"/"+id, &e)
	return e, found, err
}

// Logged reports whether a line is already written (orchestrator.BeyondLog).
func (r orchestratorLadderReader) Logged(ctx context.Context, id string) (bool, error) {
	_, found, err := r.entry(ctx, id)
	return found, err
}

// LoggedRun is the run a line names (orchestrator.LadderLog).
func (r orchestratorLadderReader) LoggedRun(ctx context.Context, id string) (string, error) {
	e, _, err := r.entry(ctx, id)
	return e.RunID, err
}

// LoggedAt is when a line was written (orchestrator.BeyondLog).
func (r orchestratorLadderReader) LoggedAt(ctx context.Context, id string) (time.Time, bool, error) {
	e, found, err := r.entry(ctx, id)
	return e.At, found, err
}
