// What rung 3's gate judges, read at one head (L10): the run behind it, the
// host's changed files, the signed review and the judge's signed verdict, and
// the rules of the branch it would merge into. What cannot be read is an error
// or a refusal, never an empty answer.
package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/orchestrator/sensitivity"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// orchestratorLadderMerge is rung 3's reading (orchestrator.BeyondReader).
type orchestratorLadderMerge struct{ orchestratorLadderReader }

var _ orchestrator.BeyondReader = orchestratorLadderMerge{}

// ladderReview is the review-only run at one head. Run is "" until it has
// ended; Findings and Brief are read only where Scored.
type ladderReview struct {
	Run      string
	Scored   bool
	Findings orchestrator.Findings
	Brief    []runner.MergeJudgeFinding
}

// ladderRules is what the base branch says about merging.
type ladderRules struct {
	config.MergeRules
	Ask  []sensitivity.Pattern
	Base string // "" where nothing may merge
}

// MergeAt reads one item at one head (orchestrator.BeyondReader).
func (r orchestratorLadderMerge) MergeAt(ctx context.Context, item orchestrator.WorkItem, head string) (orchestrator.MergeReading, error) {
	var unread orchestrator.MergeReading
	repo, slug, pr, err := r.ladderPR(ctx, item)
	switch {
	case errors.Is(err, runstore.ErrNotFound):
		return unread, nil
	case err != nil:
		return unread, err
	case pr == 0:
		return orchestrator.MergeReading{Read: true}, nil
	}
	prov, err := r.provider(ctx, repo)
	if err != nil {
		return unread, err
	}
	info, err := prov.PullRequest(ctx, pr)
	if err != nil {
		return unread, err
	}
	if ours, err := r.openedByItem(ctx, item, repo, info); err != nil || !ours {
		return unread, err
	}
	out := orchestrator.MergeReading{Read: true, Number: pr}
	rebased := false
	if out.Record, rebased, err = r.pusher(ctx, slug, pr, head); err != nil {
		return unread, err
	}
	if rebased {
		// A rebase records no findings, and the signed review decides (D5457).
		out.Findings.Read = orchestrator.FindingsReadable
	} else if out.Record != nil {
		id := out.Record.RunID
		out.Findings = triageFindingsRead(ctx, runstore.Open(r.bucket, slug, id), id)
		for i, f := range out.Findings.List {
			switch f.Severity { // any other word is the gate's to refuse
			case "blocker":
				out.Findings.List[i].Severity = orchestrator.SeverityCritical
			case "nit":
				out.Findings.List[i].Severity = orchestrator.SeverityLow
			}
		}
	}
	review, err := r.reviewAt(ctx, item, pr, head)
	if err != nil {
		return unread, err
	}
	out.ReviewRun, out.Scored, out.ReviewFindings = review.Run, review.Scored, review.Findings
	judge, err := r.judgeAt(ctx, item, pr, head)
	if err != nil {
		return unread, err
	}
	out.JudgeRun, out.JudgeScored = judge.run, judge.ended
	if judge.signed != nil {
		out.Verdict = judge.signed.Verdict
	}
	if info.State != gitprov.PROpen {
		return out, nil // nothing is left to merge, only a landing to finish
	}
	if err := gitprov.CheckExpectedHead(info.HeadSHA, head); err != nil {
		return unread, err
	}

	rules, err := r.rulesOf(ctx, repo)
	if err != nil {
		return unread, err
	}
	out.Rules, out.AskPaths, out.Base = rules.Rules, rules.Ask, rules.Base
	out.Method, out.RunTestsChosen = rules.Method, rules.RunTests
	out.RunTests = runner.VerifiedAt(out.Record, head)
	var changes gitprov.PRChanges
	if reader, ok := prov.(gitprov.PRChangesReader); ok {
		if changes, err = reader.PRChanges(ctx, pr, head); err != nil {
			return unread, err
		}
		out.Paths = changedPaths(changes)
		out.PatchTruncated = changes.PatchTruncated
	}
	if rebased {
		out.Record.ChangedFiles = out.Paths
	}
	if judge.signed != nil {
		brief, err := mergeBrief(rules.Rules, pr, head, changes, review.Brief)
		if err != nil {
			return unread, err
		}
		sum := sha256.Sum256(brief)
		out.BriefChanged = judge.signed.BriefDigest != hex.EncodeToString(sum[:])
	}
	return out, nil
}

// openedByItem reports whether the pull request was opened by a run of the item. Its
// number comes from a record the job writes, so the host's branch must name a
// run the daemon's own node holds, in the repository itself and not a fork.
func (r orchestratorLadderMerge) openedByItem(ctx context.Context, item orchestrator.WorkItem, repo string, info gitprov.PRInfo) (bool, error) {
	opener, ok := task.BranchRunID(info.SourceBranch)
	if !ok || !strings.EqualFold(info.SourceRepo, repo) {
		return false, nil
	}
	state, err := orchestrator.ReadState(ctx, r.db, r.id, orchestrator.RoleOrchestrator)
	if err != nil {
		return false, err
	}
	return slices.Contains(itemRunIDs(state, item), opener), nil
}

// pusher is the newest run on the pull request that pushed head, nil for none,
// and whether it was a rebase.
func (r orchestratorLadderMerge) pusher(ctx context.Context, slug string, pr int, head string) (*runstore.Record, bool, error) {
	now, ok := r.db.ServerNow()
	if !ok {
		return nil, false, orchestrator.ErrNoServerTime
	}
	rows, err := loadRows(ctx, r.env, lsFilter{slugs: []string{slug}, since: now.Add(-followUpLookback), pr: pr, warn: r.warn, noCache: true}, now)
	if err != nil {
		return nil, false, err
	}
	for _, row := range rows {
		rec, err := runstore.Open(r.bucket, slug, row.RunID).ReadRecord(ctx)
		if errors.Is(err, runstore.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, false, err
		}
		if gitprov.SameCommit(rec.PushedHead, head) {
			rec.RunID = row.RunID
			return rec, row.Recipe == orchestrator.RecipeRebase, nil
		}
	}
	return nil, false, nil
}

// rungRun is the run rung 3 launched at head for kind, "" for none, and whether
// it has ended. The id is the daemon's own line, never a listing's.
func (r orchestratorLadderMerge) rungRun(ctx context.Context, item orchestrator.WorkItem, kind orchestrator.MergeKind, head string) (id, slug string, ended bool, err error) {
	line, _, err := r.entry(ctx, orchestrator.MergeEntryID(item.ID, kind, head))
	if err != nil || line.RunID == "" {
		return "", "", false, err
	}
	_, slug, err = r.storeOf(ctx, item.RunID)
	if err != nil {
		return "", "", false, err
	}
	rec, err := runstore.Open(r.bucket, slug, line.RunID).ReadRecord(ctx)
	if errors.Is(err, runstore.ErrNotFound) {
		return line.RunID, slug, false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	return line.RunID, slug, rec.Status.Terminal(), nil
}

// signed reads what a run signed: the object, its signature and the verifier.
// ok is false where either object is absent.
func (r orchestratorLadderMerge) signed(ctx context.Context, slug, id, name, sigName string) (data []byte, sig string, v runner.SignatureVerifier, ok bool, err error) {
	store := runstore.Open(r.bucket, slug, id)
	data, err = store.ReadFile(ctx, name)
	if err == nil {
		var raw []byte
		raw, err = store.ReadFile(ctx, sigName)
		sig = string(raw)
	}
	if errors.Is(err, runstore.ErrNotFound) {
		return nil, "", nil, false, nil
	}
	if err != nil {
		return nil, "", nil, false, err
	}
	// Its own env: a daemon outlives the one policy read an env keeps.
	v, err = signedRunVerifier(ctx, &cloudEnv{lc: r.env.lc}, store, slug, id)
	return data, sig, v, err == nil, err
}

// reviewAt reads the review-only run at head. Only a signature the service
// verifies at that head scores it; a verify call it could not answer is an error.
func (r orchestratorLadderMerge) reviewAt(ctx context.Context, item orchestrator.WorkItem, pr int, head string) (ladderReview, error) {
	id, slug, ended, err := r.rungRun(ctx, item, orchestrator.MergeLaunchReview, head)
	if err != nil || !ended {
		return ladderReview{}, err
	}
	out := ladderReview{Run: id}
	data, sig, v, ok, err := r.signed(ctx, slug, id, runstore.ArtifactPrefix+runner.ReviewArtifactName, runstore.ArtifactPrefix+runner.ReviewSignName)
	if err != nil {
		return ladderReview{}, err
	}
	if !ok {
		return out, nil
	}
	art, err := runner.VerifyReviewArtifact(ctx, data, sig, runner.ReviewExpectation{ReviewRun: id, Repository: slug, PR: pr, HeadSHA: head}, v)
	switch {
	case errors.Is(err, runner.ErrReviewVerifyUnavailable):
		return ladderReview{}, err
	case err != nil:
		return out, nil
	}
	out.Scored = true
	out.Findings.Read = orchestrator.FindingsReadable
	if art.Verdict == "reject" {
		out.Findings.List = append(out.Findings.List, orchestrator.Finding{Severity: orchestrator.SeverityCritical})
	}
	for _, is := range art.Issues {
		key := runner.FindingKey(is.File, is.Summary)
		if is.Severity == "minor" {
			out.Findings.List = append(out.Findings.List, orchestrator.Finding{Severity: orchestrator.SeverityLow, Path: is.File, Key: key})
		} else {
			out.Findings.List = append(out.Findings.List, orchestrator.Finding{Severity: orchestrator.SeverityCritical, Path: is.File, Key: key})
		}
		out.Brief = append(out.Brief, runner.MergeJudgeFinding{Key: key, Summary: is.Summary, File: is.File, Fix: is.Fix})
	}
	return out, nil
}

// ladderJudge is the judge's run at one head; signed is nil without a verdict
// the service verified.
type ladderJudge struct {
	run    string
	ended  bool
	signed *runner.SignedMergeJudge
}

// judgeAt reads the judge's run at head. A run that ended without a verdict the service verifies has the zero
// verdict (MergeAt), which is a veto.
func (r orchestratorLadderMerge) judgeAt(ctx context.Context, item orchestrator.WorkItem, pr int, head string) (ladderJudge, error) {
	id, slug, ended, err := r.rungRun(ctx, item, orchestrator.MergeLaunchJudge, head)
	out := ladderJudge{run: id, ended: ended}
	if err != nil || !ended {
		return out, err
	}
	data, sig, v, ok, err := r.signed(ctx, slug, id, runstore.MergeJudgeVerdictName, runstore.MergeJudgeSignName)
	if err != nil || !ok {
		return out, err
	}
	got, err := runner.VerifyMergeJudge(ctx, data, sig, runner.ReviewExpectation{ReviewRun: id, Repository: slug, PR: pr, HeadSHA: head}, v)
	switch {
	case errors.Is(err, runner.ErrReviewVerifyUnavailable):
		return out, err
	case err != nil:
		return out, nil
	}
	out.signed = &got
	return out, nil
}

// freshLocal is the local config file as it stands now: what a daemon read at
// its start may since have been taken back.
func (r orchestratorLadderMerge) freshLocal() (*localcfg.Config, error) {
	path := r.env.lc.Path()
	if path == "" {
		return nil, errors.New("the local config cannot be re-read: this daemon was started without a file")
	}
	lc, err := localcfg.Load(path)
	if err != nil {
		return nil, err
	}
	if lc.Name != r.env.lc.Name || lc.GCPProject != r.env.lc.GCPProject {
		return nil, fmt.Errorf("%s now names another project: restart the orchestrator", path)
	}
	return lc, nil
}

// enabled is the switch as the file has it now.
func (r orchestratorLadderMerge) enabled() (bool, error) {
	lc, err := r.freshLocal()
	return err == nil && lc.EscalationEnabled(), err
}

// rulesOf reads the merge rules and the paths that need a person from the
// repository's fugaro.yaml at its base branch, never from the pull request.
func (r orchestratorLadderMerge) rulesOf(ctx context.Context, repo string) (ladderRules, error) {
	var none ladderRules
	// A daemon runs for weeks, and a rule its owner has since removed or
	// tightened must not merge (D5463).
	lc, err := r.freshLocal()
	if err != nil {
		return none, err
	}
	env := &cloudEnv{lc: lc}
	base, err := env.layersBaseBranchErr(ctx, repo)
	if err != nil {
		return none, fmt.Errorf("the base branch of %s: %w", repo, err)
	}
	anchor, err := anchorOfProject(env.lc)
	if err != nil {
		return none, err
	}
	now := time.Now()
	layer, err := findLayer(ctx, getenvOS, anchor, env.lc, layerOptions{}, now)
	if err != nil {
		return none, err
	}
	if layer.Unknown || layer.Layer != nil && !layer.CheckedAt.Equal(now) {
		return none, fmt.Errorf("the repo settings could not be read fresh: %s", layer.Note)
	}
	out := ladderRules{Base: base, Ask: sensitivity.MergeFloor()}
	if l := layer.Layer; l != nil && l.Security != nil {
		out.Ask = append(out.Ask, l.Security.Patterns...)
	}
	var cfg *config.Config
	data, err := readRepoConfigAtRef(ctx, env, repo, base)
	switch {
	case errors.Is(err, github.ErrFileNotFound), errors.Is(err, bitbucket.ErrFileNotFound):
	case err != nil:
		return none, fmt.Errorf("fugaro.yaml of %s at %s: %w", repo, base, serviceReadShort(err))
	default:
		found := &layer
		if !isAnchoredFile(data) {
			found = &foundLayer{} // no layer applies to it, as in a run
		}
		rf, err := resolveFugaroYAML(ctx, data, env.lc, layerOptions{Found: found})
		if err != nil {
			return none, err
		}
		if rf.Cfg == nil {
			return none, fmt.Errorf("fugaro.yaml of %s at %s: %s", repo, base, layerProblemsText(rf.Problems))
		}
		cfg = rf.Cfg
		if cfg.Security != nil {
			out.Ask = append(out.Ask, cfg.Security.Patterns...)
		}
		// The file sends runs to a branch whose own rules this did not read.
		if config.SetsGitBaseBranch(data) && cfg.Git.BaseBranch != base {
			out.Base = ""
		}
	}
	out.MergeRules = config.MergeRulesOf(cfg, env.lc.EscalationMergeRules())
	out.Rules = slices.DeleteFunc(out.Rules, func(s string) bool { return strings.TrimSpace(s) == "" })
	return out, nil
}

// changedPaths is every path the host lists, both sides of a rename.
func changedPaths(ch gitprov.PRChanges) *runstore.ChangedFiles {
	var paths []string
	for _, f := range ch.Files {
		paths = append(paths, f.Path)
		if f.PreviousPath != "" {
			paths = append(paths, f.PreviousPath)
		}
	}
	out := runstore.NewChangedFiles(paths)
	out.Truncated = out.Truncated || ch.Truncated
	return out
}

// mergeBriefVersion is the brief the runner's judge reads.
const mergeBriefVersion = 2

// mergeBrief is the judge's brief, byte for byte: the launch stores it and the
// reading compares its digest with the one the judge signed.
func mergeBrief(rules []string, pr int, head string, ch gitprov.PRChanges, findings []runner.MergeJudgeFinding) ([]byte, error) {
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
	if findings == nil {
		findings = []runner.MergeJudgeFinding{}
	}
	return json.Marshal(runner.MergeJudgeInput{
		Version: mergeBriefVersion, PR: pr, Head: head, Rules: rules,
		Diff: diff.String(), DiffTruncated: ch.Truncated || ch.PatchTruncated, Findings: findings,
	})
}
