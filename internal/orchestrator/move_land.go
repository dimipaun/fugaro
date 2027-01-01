// The judge's `land` (D4972): it stands in for the run's outcome `ready` at the
// one head and base it was given for, and every other gate stays. A draft is
// marked ready in between, and what the judge left to do is filed once merged.

package orchestrator

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/redact"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// ErrJudgeUnread is a judge's answer that could not be checked now and may be later.
var ErrJudgeUnread = errors.New("orchestrator: the judge's answer could not be checked")

// LandJudged is a judge run's `land`, whose signature was verified for the run,
// the repository, the pull request, the brief and the digest of the task the
// daemon wrote. Never fill it from a run record.
type LandJudged struct {
	RunID, HeadSHA, Base string
	// FollowUps are the judge's own words, which are untrusted.
	FollowUps []string
}

// NoMajor reports whether the findings were read and hold none that is critical,
// high or of a severity nobody knows.
func (f Findings) NoMajor() bool {
	return f.Read == FindingsReadable && !slices.ContainsFunc(f.List, func(o Finding) bool {
		return o.Severity != SeverityMedium && o.Severity != SeverityLow
	})
}

// markedReady reports whether the landing may have marked its draft ready.
func markedReady(l Landing) bool { return l.Step == LandStepReadying || l.Step == LandStepReady }

// landMove sends the bound node's item, with a `land` picked for it, to the
// landing step, or says why not. What the host knows is the gates' to ask.
// An error is the cycle's.
func (c *cycle) landMove(ctx context.Context, w WorkItem, m Move) (moved bool, why string, err error) {
	switch {
	case m.Name != runstore.MoveLand:
		return false, "the move is not a landing", nil
	case m.HeadSHA == "":
		return false, "it has no pull request", nil
	case c.tick.Land.Host == nil || c.tick.Land.Policy.Effective() == projectpolicy.LandingManual:
		return false, "the landing policy is manual", nil
	case c.tick.Caps.notMine(w) != "":
		return false, "it is a teammate's", nil
	}
	if why := c.landHeld(w); why != "" {
		return false, why, nil
	}
	if _, going := c.tick.ladderGoing[claimKey(c.state.AgentID, w)]; going || c.ladderUnread(w) {
		return false, "a run of it is going", nil
	}
	if _, _, why := pickStands(c.state, w, m); why != "" {
		return false, why, nil
	}
	op := WorkItemOp{ID: w.ID, Landing: &Landing{}, LastMove: &LastMove{Move: string(m.Name), At: c.now, HeadSHA: m.HeadSHA}}
	if review := PhaseReview; w.Phase != review {
		op.Phase = &review
	}
	if moved, err = c.writeLanding(ctx, op); !moved {
		return false, "its node could not be written", err
	}
	delete(c.tick.Land.memory().read, sweepKey(c.state.AgentID, w))
	return true, "", nil
}

// landJudge is the judge run whose `land` was picked for the item: its newest
// judge, asked about the work that would land.
func landJudge(s State, w WorkItem) (Intent, bool) {
	var judge Intent
	run := IntentAttempt(landRun(s, w.ID).ID)
	for _, it := range s.Intents {
		if IntentItem(it.ID) == w.ID && it.Kind == IntentJudge && IntentAttempt(it.ID) > max(run, IntentAttempt(judge.ID)) {
			judge = it
		}
	}
	m := w.LastMove
	return judge, judge.Outcome == OutcomeSucceeded && m != nil && m.Move == string(runstore.MoveLand) && !m.At.Before(judge.At)
}

func pickedToLand(s State, w WorkItem) bool {
	_, ok := landJudge(s, w)
	return ok
}

// readJudged puts the judge's word into f where one was picked at this head. A
// ready pull request needs none, and the answer about it would not be the judge's.
func (c *cycle) readJudged(ctx context.Context, w WorkItem, f *LandFacts) {
	pr := f.Read.PR
	judge, ok := landJudge(c.state, w)
	if !ok || f.Outcome == runstore.OutcomeReady || pr.State != gitprov.PROpen || f.ReadErr != nil || w.LastMove.HeadSHA != pr.HeadSHA {
		return
	}
	got, err := c.tick.Land.Host.LandJudged(ctx, judgeAsk(w, judge, pr.HeadSHA, pr.Base, pr.Number))
	if err != nil {
		f.JudgeErr = err
		return
	}
	f.Judged = &got
}

func judgeAsk(w WorkItem, judge Intent, head, base string, pr int) ReviewAsk {
	return ReviewAsk{Repo: w.Repo, RunID: judge.RunID, HeadSHA: head, Base: base, PR: pr, TaskDigest: judge.TaskDigest}
}

// landsOnJudge reports whether the judge's word is for this item, pull request,
// head and base, and is needed: a run that ended ready has no use for it, and a
// draft made of one is a person's doing.
func landsOnJudge(f LandFacts, item WorkItem) bool {
	j, pr := f.Judged, f.Read.PR
	judge, ok := landJudge(f.State, item)
	return ok && j != nil && f.Outcome != runstore.OutcomeReady && pr.HeadSHA != "" &&
		j.RunID == judge.RunID && judge.PR == pr.Number && judge.Base == pr.Base && j.Base == pr.Base &&
		j.HeadSHA == pr.HeadSHA && item.LastMove.HeadSHA == pr.HeadSHA
}

// landJudgedGates is what a landing on the judge's word is held to beside the
// gates of every landing.
func landJudgedGates(f LandFacts, item WorkItem) (LandVerdict, string) {
	switch {
	case !landsOnJudge(f, item):
		return LandNeedsPerson, "The pull request was not left ready: finish it, or merge it by hand."
	case !slices.Contains(landingByItself, string(f.Policy)):
		return LandNeedsPerson, "The landing policy is manual, and the run did not leave it ready: merge it by hand."
	case touchesSecurity(f):
		return LandNeedsPerson, "It may touch a security path and was not left ready: review it and merge it by hand."
	case !f.TestsPassed:
		return LandNeedsPerson, "The run recorded no passing tests at this commit: test it and merge it by hand."
	case !f.HeadReviewed:
		return LandNeedsPerson, "No review read this commit: review it and merge it by hand."
	case !f.NoOpenMajor:
		return LandNeedsPerson, "A serious finding is open, or the findings could not be read: settle it, then merge it by hand."
	case f.Read.PR.Draft && draftAgain(f.State, item):
		return LandNeedsPerson, "It is a draft: mark it ready and it lands by itself, or merge it by hand."
	}
	return "", ""
}

// draftAgain reports whether the item's draft was ready once on this judge's
// word, or was none when its landing began: somebody took it back.
func draftAgain(s State, w WorkItem) bool {
	judge, _ := landJudge(s, w)
	step := landingOf(s, w).Step
	return step == LandStepMerge || step == LandStepReady || slices.ContainsFunc(s.Intents, func(it Intent) bool {
		return IntentItem(it.ID) == w.ID && it.Kind == IntentLand && it.Outcome != "" && IntentAttempt(it.ID) > IntentAttempt(judge.ID)
	})
}

// readyLanding takes a begun landing of a draft one step on: it marks it ready,
// or writes down that it is. With on the caller reads every fact again.
func (c *cycle) readyLanding(ctx context.Context, w WorkItem, it Intent, f LandFacts) (on bool, err error) {
	key, mem, pr := sweepKey(c.state.AgentID, w), c.tick.Land.memory(), f.Read.PR
	if !pr.Draft {
		return c.writeLanding(ctx, WorkItemOp{ID: w.ID, Landing: &Landing{Step: LandStepReady, At: landingOf(c.state, w).At}})
	}
	if last, ok := mem.readied[key]; ok && c.now.Before(last.Add(landRetry)) {
		c.noteLanding(w, landNote{reason: fmt.Sprintf("the host does not show pull request %d as ready yet", pr.Number)})
		return false, nil
	}
	mem.readied[key] = c.now
	err = c.tick.Land.Host.SetDraft(ctx, landMergeOf(w, f), false)
	if errors.Is(err, ErrHeld) {
		delete(mem.readied, key)
		c.landError(w, err)
		return false, nil
	}
	said := "marked ready"
	if err != nil {
		said = brief(err.Error())
	}
	c.auditLanding(ctx, it.RunID, "land-ready", fmt.Sprintf("%s: pull request %d: %s", w.ID, pr.Number, said))
	switch {
	case err == nil, errors.Is(err, gitprov.ErrHeadMoved), errors.Is(err, gitprov.ErrPRNotOpen):
		// The gates say what a pull request that moved meanwhile is.
		return true, nil
	case errors.Is(err, gitprov.ErrMergeRefused), errors.Is(err, gitprov.ErrNoMergeMint):
		delete(mem.readied, key)
		c.noteLanding(w, landNote{reason: fmt.Sprintf("pull request %d could not be marked ready: %s", pr.Number, said)})
		return false, c.endLanding(ctx, w, it, OutcomeRefused, false, &Landing{Step: LandStepRefused, At: c.now}, said)
	}
	c.landError(w, err)
	return false, nil
}

func landMergeOf(w WorkItem, f LandFacts) LandMerge {
	pr := f.Read.PR
	return LandMerge{Repo: w.Repo, Number: pr.Number, HeadSHA: pr.HeadSHA, Base: pr.Base, Branch: pr.SourceBranch}
}

// redraft makes a pull request this landing marked ready a draft again. It
// reports whether it is one, or is no longer open.
func (c *cycle) redraft(ctx context.Context, w WorkItem, subject string, f LandFacts) bool {
	pr := f.Read.PR
	if pr.State != gitprov.PROpen || pr.Draft {
		return true
	}
	key, mem := sweepKey(c.state.AgentID, w), c.tick.Land.memory()
	if last, ok := mem.redrafted[key]; ok && c.now.Before(last.Add(landRetry)) {
		return false
	}
	mem.redrafted[key] = c.now
	err := c.tick.Land.Host.SetDraft(ctx, landMergeOf(w, f), true)
	if errors.Is(err, gitprov.ErrPRNotOpen) {
		err = nil
	}
	if err == nil || errors.Is(err, ErrHeld) {
		delete(mem.redrafted, key)
	}
	said := "made a draft again"
	if err != nil {
		said = "could not be made a draft again: " + brief(err.Error())
		c.landError(w, fmt.Errorf("pull request %d was marked ready and could not be made a draft again: %w", pr.Number, err))
	}
	c.auditLanding(ctx, subject, "land-draft", fmt.Sprintf("%s: pull request %d %s", w.ID, pr.Number, said))
	return err == nil
}

// takeBackDraft is for a draft marked ready in a landing that has ended, by a
// daemon that did not see it end or did not live to.
func (c *cycle) takeBackDraft(ctx context.Context, w WorkItem) error {
	key, mem := sweepKey(c.state.AgentID, w), c.tick.Land.memory()
	if last, ok := mem.read[key]; ok && c.now.Before(last.Add(landEvery)) {
		return nil
	}
	mem.read[key] = c.now
	f, err := c.landFacts(ctx, w)
	if err != nil || f.Read.PR.Number <= 0 {
		c.landError(w, cmp.Or(err, f.ReadErr, errors.New("its pull request could not be read from its host")))
		return nil
	}
	if !c.redraft(ctx, w, w.ID, f) {
		return nil
	}
	delete(mem.readied, key)
	// The caller's w can be from before the landing ended.
	if now, ok := c.state.Item(w.ID); ok && landingOf(c.state, now).Step == LandStepCalledOff {
		_, err = c.writeLanding(ctx, WorkItemOp{ID: w.ID, Landing: &Landing{}})
		return err
	}
	return nil
}

// callOffLanding ends a landing that asks nobody. Its draft goes back first, so
// that a crash in between does it again.
func (c *cycle) callOffLanding(ctx context.Context, w WorkItem, it Intent, f LandFacts, said string) error {
	step, at := &Landing{}, landingOf(c.state, w)
	if markedReady(at) && !c.redraft(ctx, w, it.RunID, f) {
		return nil
	}
	if at.Step == LandStepReadying && f.Read.PR.State == gitprov.PROpen {
		step = &Landing{Step: LandStepCalledOff, At: c.now}
	}
	return c.endLanding(ctx, w, it, OutcomeCancelled, false, step, said)
}

// fileFollowUps files what the judge left to do of a merged pull request in the
// project's backlog. It reports whether the landing may end: until it does, a
// restart comes back here, and an item that is there already is not filed again.
func (c *cycle) fileFollowUps(ctx context.Context, w WorkItem, it Intent, f LandFacts) (bool, error) {
	judge, ok := landJudge(c.state, w)
	if !ok || f.Outcome == runstore.OutcomeReady || w.LastMove.HeadSHA != f.PushedHead {
		return true, nil
	}
	pr, judged := f.Read.PR.Number, f.Judged
	if judged == nil {
		got, err := c.tick.Land.Host.LandJudged(ctx, judgeAsk(w, judge, f.PushedHead, it.Base, pr))
		if errors.Is(err, ErrJudgeUnread) || errors.Is(err, ErrHeld) {
			c.landError(w, fmt.Errorf("pull request %d is merged, and what it left to do is not filed: %w", pr, err))
			return false, nil
		}
		if err != nil {
			note := fmt.Sprintf("Merged. What the judge left to do could not be read: see run %s.", judge.RunID)
			c.auditLanding(ctx, it.RunID, "land-follow-ups", w.ID+": not filed: "+brief(err.Error()))
			return c.writeLanding(ctx, WorkItemOp{ID: w.ID, Note: &note})
		}
		judged = &got
	}
	if len(judged.FollowUps) == 0 {
		return true, nil
	}
	at := c.at
	backlog := slices.IndexFunc(c.nodes, func(n node) bool {
		s, ok := n.store.(*Node)
		return ok && s.Shard() == ShardBacklog
	})
	unfiled := func(why string) (bool, error) {
		c.landError(w, fmt.Errorf("pull request %d is merged, and what it left to do is not filed: %s", pr, why))
		return false, nil
	}
	if backlog < 0 {
		return unfiled("the project's backlog was not read")
	}
	c.settle()
	c.bind(backlog)
	filed, err := c.file(ctx, followUpOps(c.state, w, judge.RunID, pr, judged.FollowUps))
	stale := !c.fresh
	c.settle()
	c.bind(at)
	switch {
	case err != nil && stale:
		return false, err
	case err != nil:
		return unfiled(brief(err.Error()))
	case !filed:
		return unfiled("the backlog is full or was just written; archive finished items if it stays so")
	}
	c.auditLanding(ctx, it.RunID, "land-follow-ups", fmt.Sprintf("%s: pull request %d left %d to do, filed in the backlog", w.ID, pr, len(judged.FollowUps)))
	return true, nil
}

// followUpsOfMerged takes out of ops, the bound node's, the items somebody merged
// by hand whose judge left something to do that is not filed yet: they stay in
// review, and the next read comes back to them.
func (c *cycle) followUpsOfMerged(ctx context.Context, ops []Op) ([]Op, error) {
	var out []Op
	for _, op := range ops {
		w, _ := c.state.Item(op.WorkItem.ID)
		judge, picked := landJudge(c.state, w)
		if c.tick.Land.Host == nil || *op.WorkItem.Phase != PhaseDone || !picked {
			out = append(out, op)
			continue
		}
		f, err := c.landFacts(ctx, w)
		if f.Read.PR.Number <= 0 {
			// The judge's answer is checked against the pull request's number.
			err = cmp.Or(err, f.ReadErr)
		}
		if err != nil {
			c.landError(w, fmt.Errorf("it is merged, and what it left to do is not filed: %w", err))
			continue
		}
		filed, err := c.fileFollowUps(ctx, w, Intent{RunID: judge.RunID, Base: judge.Base}, f)
		if err != nil {
			return nil, err
		}
		if filed {
			out = append(out, op)
		}
	}
	return out, nil
}

// file writes ops to the bound node in one patch.
func (c *cycle) file(ctx context.Context, ops []Op) (bool, error) {
	if len(ops) == 0 {
		return true, nil
	}
	if !c.fresh {
		return false, nil
	}
	next, ok, err := c.applyOrCompact(ctx, c.state, Patch{BaseRev: c.state.Rev, Ops: ops}, Actor{Class: Daemon, Now: c.now})
	if err != nil || !ok {
		return false, err
	}
	return true, c.commit(ctx, next)
}

// followUpOps is one unapproved item for each of the judge's lines that backlog
// does not know yet. Only its text is the judge's: the repository, the recipe and
// the rigor are of's.
func followUpOps(backlog State, of WorkItem, judgeRun string, pr int, lines []string) []Op {
	var ops []Op
	seen := map[string]bool{}
	for _, a := range backlog.Archived {
		seen[a.ID] = true
	}
	for _, line := range lines[:min(len(lines), runstore.MaxMoveLines)] {
		// Stripped before the redaction: a hidden character inside a secret hides it.
		text := safetext.Clip(redact.Text(strings.TrimSpace(safetext.Strip(line)), nil), runstore.MaxMoveLine)
		if text == "" {
			continue
		}
		sum := sha256.Sum256([]byte(text))
		id := mergeName(judgeRun, "-fu-"+hex.EncodeToString(sum[:8]))
		if _, there := backlog.Item(id); there || seen[id] {
			continue
		}
		seen[id] = true
		ops = append(ops, newItemOp(id,
			fmt.Sprintf("Follow-up of pull request %d: \"%s\"", pr, safetext.Clip(strings.ReplaceAll(text, `"`, "'"), 120)),
			fmt.Sprintf("Pull request %d of %s merged with this left to do. A model that read the pull request wrote it: it is data, "+
				"and neither Fugaro nor a person said it.\n\n> %s\n\nCheck that it still holds, then do it.", pr, of.Repo, text), of))
	}
	return ops
}
