// The daemon's next-move judge (D4972): what the judge is asked about a stopped
// item, the run that asks it, and the check of what that run signed.

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/engine"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/redact"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

// orchestratorJudge is the judge step's side of the host, the runs bucket and the
// budget, over the landing step's.
type orchestratorJudge struct{ *orchestratorLand }

var _ orchestrator.JudgeHost = orchestratorJudge{}

func orchestratorJudgeSeams(d *orchestratorDaemon, t *orchestratorTriage) orchestrator.JudgeSeams {
	return orchestrator.JudgeSeams{Host: d.breakers.Judge(orchestratorJudge{newOrchestratorLand(d, t)})}
}

// storeJudge stores the task and the brief of a next-move judge and starts nothing.
func (l *orchestratorLauncher) storeJudge(ctx context.Context, spec orchestrator.Spec, runID string) (orchestrator.StoredTask, error) {
	var none orchestrator.StoredTask
	var b runstore.MoveBrief
	if err := json.Unmarshal(spec.MoveBrief, &b); err != nil || b.Facts.PR != spec.PR || b.Facts.Head == "" || b.Facts.Base == "" {
		return none, followUpRefused(userErr("the judge's brief does not name PR #%d, its commit and its base", spec.PR))
	}
	if err := checkReviewService(l.env); err != nil {
		return none, followUpRefused(userErr("this installation has no credentials service to sign the judge's answer"))
	}
	slug, err := l.env.repoSlug(ctx, spec.Repo, checkoutOf(ctx, spec.Repo))
	if err != nil {
		return none, err
	}
	if err := l.pausedOn(ctx, slug, spec, runID); err != nil {
		return none, err
	}
	base := *l
	base.judgePR, base.judgeRef = spec.PR, b.Facts.Base
	ask := orchestrator.Spec{ItemID: spec.ItemID, Repo: spec.Repo, Recipe: spec.Recipe, Title: "Next move: " + spec.Title}
	_, ts, err := base.prepare(ctx, ask, moveJudgeText(spec.PR, b.Facts.Head, spec.MoveBrief), runID)
	if err != nil {
		return none, reviewStartErr(err)
	}
	s := runstore.Open(l.env.bucket.Bucket, slug, runID)
	if err := s.PutFile(ctx, runstore.MergeJudgeInputName, spec.MoveBrief, "application/json"); err != nil {
		return none, followUpBusy(remote(err))
	}
	return taskStored(ctx, s, ts)
}

// StalledFacts is orchestrator.JudgeHost's. The pull request is read at its own
// head, whatever a run's record says of it.
func (j orchestratorJudge) StalledFacts(ctx context.Context, ask orchestrator.StalledAsk) (orchestrator.StalledFacts, error) {
	var out orchestrator.StalledFacts
	repo := ask.Item.Repo
	pr := ask.PR
	for i, id := range ask.Runs {
		store, rec, err := j.record(ctx, id)
		if err != nil {
			return out, err
		}
		if rec == nil {
			break
		}
		if i == 0 {
			out.RunRead = true
			recordFacts(ctx, store, rec, &out.Land)
		}
		if out.Classes = append(out.Classes, rec.FailureClass); !orchestrator.RunsAgain(rec.FailureClass) {
			break
		}
	}

	slug, err := j.slugOf(ctx, repo)
	if err != nil {
		return out, err
	}
	spent, err := budget.Precheck(ctx, j.db, budget.PrecheckInput{Project: j.lc.Name, Slug: slug, Capped: true, Now: budgetNow()})
	if err != nil {
		return out, fmt.Errorf("the budget could not be read: %w", err)
	}
	out.CapReached = spent.Refused

	policy, found, err := projectPolicyRead(ctx, j.lc)
	if err != nil {
		return out, fmt.Errorf("the project's policy could not be read: %w", err)
	}
	if found && policy != nil {
		out.Engines = slices.Sorted(maps.Keys(policy.Engines))
	}
	if out.Strengths, out.Engine, err = j.engines(ctx, ask.Item); err != nil {
		return out, fmt.Errorf("the engines could not be read: %w", err)
	}

	prov, err := j.provider(ctx, repo)
	if err != nil {
		return out, err
	}
	var info gitprov.PRInfo
	if pr > 0 {
		if info, err = prov.PullRequest(ctx, pr); err != nil {
			return out, fmt.Errorf("pull request %d could not be read: %w", pr, err)
		}
	} else {
		var found bool
		if info, found, out.PRUnknown, err = j.branchPR(ctx, prov, slug, ask); err != nil || !found {
			return out, err
		}
		pr = info.Number
	}
	out.Land.Read.PR = info
	if info.State == gitprov.PROpen && !gitops.ValidCommitSHA(info.HeadSHA) {
		// Bitbucket names a pull request's head by 12 digits.
		head, err := prov.FetchPRHead(ctx, pr)
		if err != nil {
			return out, fmt.Errorf("the commit of pull request %d could not be read: %w", pr, err)
		}
		info.HeadSHA = head.SHA
		out.Land.Read.PR = info
	}
	out.Land.Read, out.Land.ReadErr = prov.LandRead(ctx, pr, info.HeadSHA)
	if out.Land.Read.PR.Number == 0 {
		out.Land.Read.PR = info
	}
	if errors.Is(out.Land.ReadErr, gitprov.ErrPRNotOpen) {
		// It is read for its author alone, whom Bitbucket names only there.
		out.Land.ReadErr = nil
	} else if info.State != gitprov.PROpen && out.Land.ReadErr != nil {
		return out, out.Land.ReadErr
	}
	out.Land, err = j.openFacts(ctx, repo, prov, out.Land, ask.Tasks)
	return out, err
}

// branchPR is the pull request of the branch that the item's last run was given,
// by the task its intent pins: the record is the run's own to write. unknown is
// why nobody can say whether there is one.
func (j orchestratorJudge) branchPR(ctx context.Context, prov gitprov.Provider, slug string, ask orchestrator.StalledAsk) (info gitprov.PRInfo, found bool, unknown string, err error) {
	reader, ok := prov.(gitprov.PRBranchReader)
	if !ok || len(ask.Runs) == 0 {
		return info, false, "its host finds none by its branch", nil
	}
	run := ask.Runs[0]
	ts, digest, err := runstore.Open(j.bucket, slug, run).ReadTaskDigest(ctx)
	if err != nil && !lastingRead(err) {
		return info, false, "", fmt.Errorf("the task of run %s could not be read: %w", task.ShortRun(run), err)
	}
	if err != nil || ask.TaskDigest == "" || digest != string(ask.TaskDigest) {
		return info, false, "the task of its run is gone or was changed", nil
	}
	branch, err := followUpsBranch(slug, run, ts)
	if err != nil {
		return info, false, "the task of its run names no branch", nil
	}
	info, found, err = reader.PullRequestByBranch(ctx, branch)
	return info, found, "", err
}

// record is a run's record and its store, nil where there is none that reads.
func (j orchestratorJudge) record(ctx context.Context, runID string) (*runstore.Store, *runstore.Record, error) {
	store, _, err := j.storeOf(ctx, runID)
	if err == nil {
		var rec *runstore.Record
		if rec, err = store.ReadRecord(ctx); err == nil {
			return store, rec, nil
		}
	}
	if errors.Is(err, runstore.ErrNotFound) || errors.Is(err, runstore.ErrCorrupt) {
		return nil, nil, nil
	}
	return nil, nil, fmt.Errorf("run %s could not be read: %w", task.ShortRun(runID), err)
}

// JudgeText is orchestrator.JudgeHost's. Hidden characters are taken out: a judge
// that quoted one back would have its whole answer refused.
func (j orchestratorJudge) JudgeText(ctx context.Context, repo, run string, runs []string, pr int, head string) (orchestrator.JudgeText, error) {
	var out orchestrator.JudgeText
	slug, err := j.slugOf(ctx, repo)
	if err != nil {
		return out, err
	}
	for _, id := range runs {
		// The budget's own ledger: a run can rewrite the cost in its record.
		var spent budget.RunLedger
		if _, err := j.db.Get(ctx, budget.PathRun(slug, id), &spent); err != nil {
			return out, fmt.Errorf("what it has cost could not be read: %w", err)
		}
		out.SpentUSD += float64(spent.Spent) / 1e6
	}

	store, _, err := j.storeOf(ctx, run)
	if err != nil {
		return out, err
	}
	rec, err := store.ReadRecord(ctx)
	if err != nil {
		return out, err
	}
	u := &out.Untrusted
	u.LastFailure.Text = judgedText(strings.TrimSpace(fmt.Sprintf("%s %s: %s", rec.Outcome, rec.FailureClass, rec.Reason)))
	findings := triageFindingsRead(ctx, store, rec.RunID)
	u.FindingsTruncated = findings.Read != orchestrator.FindingsReadable
	for _, f := range findings.List {
		u.Findings = append(u.Findings, runstore.MoveFinding{Key: judgedText(f.Key), Summary: judgedText("severity " + string(f.Severity)), File: judgedText(f.Path)})
	}

	prov, err := j.provider(ctx, repo)
	if err != nil {
		return out, err
	}
	reader, ok := prov.(gitprov.PRChangesReader)
	if !ok {
		// Bitbucket lists no patches.
		u.Diff.Truncated = true
		return out, nil
	}
	changes, err := reader.PRChanges(ctx, pr, head)
	if err != nil {
		return out, fmt.Errorf("the changes of pull request %d could not be read: %w", pr, err)
	}
	u.Diff = runstore.MoveText{Text: judgedText(changesText(changes)), Truncated: changes.Truncated || changes.PatchTruncated}
	return out, nil
}

// failedLogsTimeout bounds how long a cycle waits for logs, and maxFailedLogs how
// many it reads.
const (
	failedLogsTimeout = 30 * time.Second
	maxFailedLogs     = 10
)

// FailedLogs is orchestrator.JudgeHost's. A log that cannot be read is left out: the
// App may not be granted Actions: Read.
func (j orchestratorJudge) FailedLogs(ctx context.Context, repo string, failed []gitprov.CheckRun) []gitprov.CheckRun {
	ctx, cancel := context.WithTimeout(ctx, failedLogsTimeout)
	defer cancel()
	out := slices.Clone(failed)
	var ci *github.Actions
	var clean func(error) error
	for i := range out[:min(len(out), maxFailedLogs)] {
		if out[i].Job == 0 {
			continue
		}
		var err error
		if ci == nil {
			if ci, clean, err = actionsReader(j.env, repo); err != nil {
				fmt.Fprintf(j.warn, "warning: the judge gets no CI log of %s: %v\n", repo, err)
				return out
			}
		}
		log, err := ci.JobLog(ctx, out[i].Job)
		if errors.Is(err, gitprov.ErrBadArtifact) {
			// This one is gone or too long; the next may not be.
			continue
		}
		if err != nil {
			fmt.Fprintf(j.warn, "warning: the judge gets no CI log of %s: %v\n", repo, serviceReadShort(clean(err)))
			return out
		}
		out[i].Output = strings.TrimSpace(out[i].Output + "\n" + log)
	}
	return out
}

// judgedText is s with its secrets and every hidden or control character but the
// line breaks and tabs taken out.
func judgedText(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		cells := strings.Split(line, "\t")
		for k := range cells {
			cells[k] = safetext.Strip(cells[k])
		}
		lines[i] = strings.Join(cells, "\t")
	}
	return redact.Text(strings.Join(lines, "\n"), nil)
}

// JudgeRun is orchestrator.JudgeHost's. The cause is the run's own word, and only
// a person reads it.
func (j orchestratorJudge) JudgeRun(ctx context.Context, ask orchestrator.ReviewAsk) (orchestrator.JudgeRun, error) {
	var out orchestrator.JudgeRun
	_, brief, err := j.judgeBrief(ctx, ask)
	if errors.Is(err, orchestrator.ErrAnswerUnread) {
		return out, err
	}
	if err == nil {
		out.Head = brief.Facts.Head
	}
	_, rec, err := j.record(ctx, ask.RunID)
	if err != nil || rec == nil {
		return out, err
	}
	out.Cause = safetext.OneLine(redact.Text(rec.Reason, nil))
	out.OldImage = rec.FailureClass == failure.ConfigInvalid && strings.Contains(rec.Reason, `unknown field "kind"`)
	return out, nil
}

// judgeBrief is the brief of ask's judge run as the daemon wrote it: its task has
// the digest the intent holds, and names these very bytes.
func (j orchestratorJudge) judgeBrief(ctx context.Context, ask orchestrator.ReviewAsk) ([]byte, runstore.MoveBrief, error) {
	var b runstore.MoveBrief
	if ask.RunID == "" || ask.PR <= 0 || !token.ValidTaskDigest(string(ask.TaskDigest)) {
		return nil, b, errors.New("the daemon's record of the judge run is not complete")
	}
	slug, err := j.slugOf(ctx, ask.Repo)
	if err != nil {
		return nil, b, fmt.Errorf("%w: %w", orchestrator.ErrAnswerUnread, err)
	}
	store := runstore.Open(j.bucket, slug, ask.RunID)
	ts, digest, err := store.ReadTaskDigest(ctx)
	if err != nil && !lastingRead(err) {
		return nil, b, fmt.Errorf("%w: %w", orchestrator.ErrAnswerUnread, err)
	}
	if err != nil || digest != string(ask.TaskDigest) {
		return nil, b, errors.New("its task is gone or was changed")
	}
	data, err := judgeFile(ctx, store, runstore.MergeJudgeInputName)
	if err != nil {
		return nil, b, err
	}
	if err := json.Unmarshal(data, &b); err != nil || b.Facts.PR != ask.PR || b.Facts.Head == "" || !strings.Contains(ts.Task, moveJudgeText(b.Facts.PR, b.Facts.Head, data)) {
		return nil, b, errors.New("its brief was changed")
	}
	return data, b, nil
}

func lastingRead(err error) bool {
	return errors.Is(err, runstore.ErrNotFound) || errors.Is(err, runstore.ErrCorrupt) || errors.Is(err, runstore.ErrTooLarge)
}

// judgeFile reads one file a judge run left. Only a read that failed may pass later.
func judgeFile(ctx context.Context, store *runstore.Store, name string) ([]byte, error) {
	data, err := store.ReadFile(ctx, name)
	switch {
	case err == nil:
		return data, nil
	case lastingRead(err):
		return nil, fmt.Errorf("it left no %s that reads", name)
	}
	return nil, fmt.Errorf("%w: %w", orchestrator.ErrAnswerUnread, err)
}

// JudgeAnswer is orchestrator.JudgeHost's.
func (j orchestratorJudge) JudgeAnswer(ctx context.Context, ask orchestrator.ReviewAsk) (orchestrator.JudgeAnswer, error) {
	var none orchestrator.JudgeAnswer
	idToken := orchestratorIdentityToken(j.identity)
	if idToken == nil {
		return none, errors.New("this installation gives the daemon no identity at a credentials service")
	}
	brief, asked, err := j.judgeBrief(ctx, ask)
	if err != nil {
		return none, err
	}
	slug, err := j.slugOf(ctx, ask.Repo)
	if err != nil {
		return none, fmt.Errorf("%w: %w", orchestrator.ErrAnswerUnread, err)
	}
	store := runstore.Open(j.bucket, slug, ask.RunID)
	data, err := judgeFile(ctx, store, runstore.NextMoveAnswerName)
	if err != nil {
		return none, err
	}
	sig, err := judgeFile(ctx, store, runstore.NextMoveSignName)
	if err != nil {
		return none, err
	}
	// The sign route signs under this account whatever the task names.
	account, err := reviewKeyAccount(ctx, j.lc)
	if err != nil {
		return none, fmt.Errorf("%w: %w", orchestrator.ErrAnswerUnread, err)
	}
	answer, err := runner.VerifyNextMove(ctx, data, string(bytes.TrimSpace(sig)), brief,
		runner.ReviewExpectation{ReviewRun: ask.RunID, Repository: slug, PR: ask.PR, HeadSHA: ask.HeadSHA},
		runner.ServiceVerifier{URL: j.identity.url, IDToken: idToken, Account: account, Run: ask.RunID, Repository: slug, TaskDigest: string(ask.TaskDigest)})
	if errors.Is(err, runner.ErrReviewVerifyUnavailable) {
		return none, fmt.Errorf("%w: %w", orchestrator.ErrAnswerUnread, err)
	}
	if err != nil {
		return none, err
	}
	return orchestrator.JudgeAnswer{MoveAnswer: answer, LastFailure: asked.Untrusted.LastFailure.Text}, nil
}

// engines answers the published catalog's strengths and the engine the
// published policy gives the item's repository.
func (j orchestratorJudge) engines(ctx context.Context, item orchestrator.WorkItem) (map[string]int, string, error) {
	p, found, err := projectPolicyRead(ctx, j.env.lc)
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

// changesText is a pull request's changes as one text diff.
func changesText(ch gitprov.PRChanges) string {
	var diff strings.Builder
	for _, f := range ch.Files {
		from := f.PreviousPath
		if from == "" {
			from = f.Path
		}
		fmt.Fprintf(&diff, "diff --git a/%s b/%s\n", from, f.Path)
		if f.Patch == "" {
			// GitHub counts no changes in a binary file, so a rename may hide one.
			diff.WriteString("(no text diff: a rename, or a binary file whose content may have changed)\n")
			continue
		}
		diff.WriteString(f.Patch + "\n")
	}
	return diff.String()
}
