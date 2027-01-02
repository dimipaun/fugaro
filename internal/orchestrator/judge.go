// What asks the judge for an item's next move (D4972): the facts of a stopped
// item, the one judge run for its pull request's head, and the check of what
// that run answered. Moves says what may be asked; move_step.go acts on an
// answer.

package orchestrator

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// maxJudges is how many judge runs one head gets with no word from a person: the
// first, and one more where it gave no answer that counts.
const maxJudges = 2

// ErrAnswerUnread is a judge's answer that could not be checked now and may be later.
var ErrAnswerUnread = errors.New("orchestrator: the judge's next move could not be checked")

// JudgeHost is what the judge step asks outside the state.
type JudgeHost interface {
	// StalledFacts reads what the host, the budget and the catalog say of a stopped
	// item. An error is a read to try again, never an answer.
	StalledFacts(ctx context.Context, ask StalledAsk) (StalledFacts, error)
	// JudgeText reads what the brief quotes of run and of pull request pr at head,
	// and what runs, which are all of the item's, have spent.
	JudgeText(ctx context.Context, repo, run string, runs []string, pr int, head string) (JudgeText, error)
	// FailedLogs adds to each of failed the end of its log, where the host shows one.
	FailedLogs(ctx context.Context, repo string, failed []gitprov.CheckRun) []gitprov.CheckRun
	// JudgeRun says which head the judge run was asked about and why it ended.
	JudgeRun(ctx context.Context, ask ReviewAsk) (JudgeRun, error)
	// JudgeAnswer is the signed answer of ask's judge run, once verified for the
	// run, the task, the brief that task names, the pull request and the head.
	// ErrAnswerUnread may pass on a later try; any other error is no answer.
	JudgeAnswer(ctx context.Context, ask ReviewAsk) (JudgeAnswer, error)
}

// StalledAsk names an item's work as the daemon recorded it.
type StalledAsk struct {
	Item WorkItem
	// PR is the pull request the last run was sent to, 0 where it was to open one.
	PR int
	// Runs are the item's own runs, newest first, and TaskDigest is the newest one's.
	Runs       []string
	TaskDigest Digest
	// Tasks are LandFacts'.
	Tasks []TaskPin
}

// StalledFacts is what the state does not know. A zero member is unknown.
type StalledFacts struct {
	// RunRead is that the last run's record was read.
	RunRead bool
	// Classes are why Runs stopped, newest first, up to the first that was no
	// infrastructure failure.
	Classes []failure.Class
	// Land is LandFacts as the landing step has it, read at the pull request's own
	// head. Its pull request is zero where the host has none for the item, and
	// PRUnknown is why nobody can say whether it does.
	Land       LandFacts
	PRUnknown  string
	CapReached bool
	// Strengths are the catalog's engines that have one, Engines all of them, and
	// Engine the repository's default.
	Strengths map[string]int
	Engines   []string
	Engine    string
}

// JudgeText is the part of a brief that runs and the pull request wrote, and
// what the item has cost.
type JudgeText struct {
	Untrusted runstore.MoveUntrusted
	SpentUSD  float64
}

// JudgeRun is a judge run that ended. Head is "" where its task is no longer the
// one the daemon wrote.
type JudgeRun struct {
	Head, Cause string
	// OldImage is a job image from before the judge could be asked this.
	OldImage bool
}

// JudgeAnswer is a verified answer, with the last failure its brief quoted.
type JudgeAnswer struct {
	runstore.MoveAnswer
	LastFailure string
}

// JudgeSeams is what one cycle asks the judge through. With no Host it asks nothing.
type JudgeSeams struct {
	Host JudgeHost
	kept *judgeMemory
}

// judgeMemory is what the step knows between its reads. A restart forgets it,
// which costs the reads again.
type judgeMemory struct {
	read  map[string]time.Time
	said  map[string]judgeNote
	picks map[string]Judged
	runs  map[string]JudgeRun
	// oldImage is until when each repository's job image is waited for.
	// shortcut: a restart forgets it, and another item of the repository may spend
	// one judge run to find out again; keep it on the node if that ever costs.
	oldImage map[string]time.Time
}

func (s *JudgeSeams) memory() *judgeMemory {
	if s.kept == nil {
		s.kept = &judgeMemory{read: map[string]time.Time{}, said: map[string]judgeNote{}, picks: map[string]Judged{},
			runs: map[string]JudgeRun{}, oldImage: map[string]time.Time{}}
	}
	return s.kept
}

// judgeNote is why an item has no next move yet, for the sweep.
type judgeNote struct {
	landNote
	// person is that nothing more happens without one, since at.
	person bool
	at     time.Time
}

// Judged is an item's next move. Move has no name while there is none, and Why
// then says what it waits for, as it does for a person code settles on.
type Judged struct {
	Move Move
	// Answer is the judge's own, whose follow-ups and pieces others act on; zero
	// for a move that code settled.
	Answer runstore.MoveAnswer
	Why    string
}

// nextMove is the next move of the bound node's item: code's where it settles one,
// else the judge's. It starts at most one judge run. An error is the cycle's.
func (c *cycle) nextMove(ctx context.Context, w WorkItem) (Judged, error) {
	key, mem := sweepKey(c.state.AgentID, w), c.tick.Judge.memory()
	if why := c.notJudged(w); why != "" {
		delete(mem.said, key)
		delete(mem.picks, key)
		return Judged{Why: why}, nil
	}
	if held := c.landHeld(w); held != "" {
		return c.judgeWaits(w, judgeNote{landNote: landNote{held: held, reason: "it is on hold"}}), nil
	}
	every := landEvery
	// The landing step reads what code sent it, and sends back what changed.
	if p := mem.picks[key]; mem.said[key].person || p.Move.Name == runstore.MoveLand && p.Answer.Move == "" {
		every = landHandedEvery
	}
	if last, ok := mem.read[key]; ok && c.now.Before(last.Add(every)) && !c.saidSince(w, last) {
		if pick, ok := mem.picks[key]; ok {
			return pick, nil
		}
		return Judged{Why: mem.said[key].reason}, nil
	}
	mem.read[key] = c.now
	delete(mem.picks, key)

	f, now, err := c.stalledFacts(ctx, w)
	var person *judgeNeedsPerson
	if now.PR == 0 && w.Phase == PhaseReview && f.Land.Outcome == runstore.OutcomeReady && (err == nil || errors.As(err, &person)) {
		// Its record names a pull request that its branch does not: the landing
		// gates read both, and say what is wrong.
		delete(mem.said, key)
		pick := Judged{Move: Move{Name: runstore.MoveLand, At: c.now}}
		mem.picks[key] = pick
		return pick, nil
	}
	switch {
	case errors.As(err, &person):
		return c.judgePerson(w, person.why), nil
	case err != nil:
		return c.judgeError(w, err), nil
	case now.PR > 0 && !now.PROpen:
		return c.notOpen(ctx, w, now, f.Land.Read.PR.State)
	}
	offers, ask := Moves(now.Situation)
	checks, checking := landChecks(f.Land)
	if !ask && offers[0].Move == runstore.MoveAskPerson && checks == LandWait {
		// What the judge may be offered is not known before the checks are.
		passed := now.Situation
		passed.TestsPassed = true
		if _, ask := Moves(passed); ask {
			return c.judgeWaits(w, judgeNote{landNote: landNote{reason: checking, held: "its running checks", asks: true}}), nil
		}
	}
	if !ask {
		delete(mem.said, key)
		m := Move{Name: offers[0].Move, At: c.now, HeadSHA: now.HeadSHA}
		if len(offers[0].Engines) > 0 {
			m.Engine = offers[0].Engines[0]
		}
		pick := Judged{Move: m}
		if m.Name == runstore.MoveAskPerson {
			pick.Why = askWhy(now)
		}
		mem.picks[key] = pick
		return pick, nil
	}
	if verdict, why := c.stillTheRuns(w, f); verdict == LandNeedsPerson {
		return c.judgePerson(w, why), nil
	} else if verdict != "" {
		return c.judgeWaits(w, judgeNote{landNote: landNote{reason: why}}), nil
	}

	tried, err := c.judgesOf(ctx, w, now)
	if err != nil {
		return c.judgeError(w, err), nil
	}
	cause := ""
	if n := len(tried); n > 0 {
		last := tried[n-1]
		run := mem.runs[last.RunID]
		cause = run.Cause
		if last.Outcome == OutcomeSucceeded {
			got, err := c.tick.Judge.Host.JudgeAnswer(ctx, askOf(w, last, now))
			if err == nil {
				return c.acceptJudge(ctx, w, last, now, got)
			}
			if errors.Is(err, ErrAnswerUnread) || errors.Is(err, ErrHeld) {
				return c.judgeError(w, err), nil
			}
			cause = "its answer does not count: " + reviewCause(err)
		}
		if run.OldImage {
			cause = "the job image is too old: run `fugaro update`"
			if until := last.At.Add(heldLaunchLimit); n < maxJudges && c.now.Before(until) {
				mem.oldImage[w.Repo] = until
			}
		}
		again := last.Outcome == OutcomeFailed || last.Outcome == OutcomeAbandoned || last.Outcome == OutcomeSucceeded
		if !again || n >= maxJudges {
			return c.judgePerson(w, judgeEnded(now.PR, last, cause)), nil
		}
	}
	// A landing cannot be offered yet, and this head gets no other judge for it.
	if checks == LandWait {
		return c.judgeWaits(w, judgeNote{landNote: landNote{reason: checking, held: "its running checks", asks: true}}), nil
	}
	if until := mem.oldImage[w.Repo]; c.now.Before(until) {
		return c.judgeWaits(w, judgeNote{landNote: landNote{reason: "its job image cannot be asked for a next move yet",
			held: "a job image older than this release, until its next rebuild", asks: true}}), nil
	}

	// The judge's own run comes off the limit first, so it is offered only what is
	// still there once it has answered.
	left := *now.RunsLeft - 1
	now.RunsLeft = &left
	if offers, ask = Moves(now.Situation); !ask {
		why := fmt.Sprintf("Its approval has one run left, and a judge would leave none for the move: approve it again, or settle pull request %d by hand.", now.PR)
		if cause != "" {
			why = fmt.Sprintf("The judge gave no answer (%s), and one run is left: approve it again, or settle pull request %d by hand.", safetext.Clip(cause, 50), now.PR)
		}
		return c.judgePerson(w, why), nil
	}
	return c.askJudge(ctx, w, f, now, offers)
}

// notJudged is why the item is not this step's, and "" where it is.
func (c *cycle) notJudged(w WorkItem) string {
	at, approved := ladderCoveredAt(w)
	covered, known := ladderCoveredDigest(c.state, w, at)
	last := landRun(c.state, w.ID)
	_, open := openIntentOf(c.state, w.ID)
	switch {
	case c.tick.Judge.Host == nil || c.tick.Land.Host == nil:
		return "nothing asks a judge"
	case c.state.SchemaVersion < 10:
		return "its node waits for fugaro update"
	case !counted(w):
		// Its approval is from before the limit, and covers its one retry.
		return "it was approved before its runs were counted"
	case open, c.ladderGoing(ladderRun(w)):
		return "a run of it is going"
	case w.Phase != PhaseFailed && w.Phase != PhaseBlocked && w.Phase != PhaseReview:
		return "it is " + string(w.Phase)
	case c.tick.Caps.notMine(w) != "":
		return "it is a teammate's"
	case c.state.split(w):
		return "its pieces do its work"
	case w.Phase == PhaseBlocked && strings.HasPrefix(w.Note, blockNoteMark), stalledOpen(c.state, w):
		return "it waits for a person"
	case landingOf(c.state, w).Step != "":
		return "its landing has it"
	case w.Phase == PhaseReview && bumpOwed(w), last.isBump(), last.Outcome == OutcomeReleasePending:
		return "it waits for a release"
	case !approved || !known:
		return "it has no approval"
	case covered != SpecDigest(w):
		return "it was edited since its approval"
	case last.ID == "":
		return "no run of it is known"
	case !dependenciesMet(c.state, c.cross, w):
		return "it waits for other work"
	case c.unreadable[w.Repo]:
		return "its repository could not be read"
	}
	if a, ok := nextAttempt(c.state, c.cross, w); ok && a.Kind == ActionLaunch {
		return "its approval starts it"
	}
	return ""
}

// moveFacts is stalledFacts as launchMove asks for it.
func (c *cycle) moveFacts(ctx context.Context, w WorkItem) (MoveFacts, error) {
	_, now, err := c.stalledFacts(ctx, w)
	return now, err
}

// judgeNeedsPerson is a pull request no move may touch.
type judgeNeedsPerson struct{ why string }

func (e *judgeNeedsPerson) Error() string { return e.why }

// stalledFacts is the item's situation now, from the host, the budget and the
// state. A run's own record is believed only about why the run stopped, and about
// its tests and findings, which the landing gates ask again (D4974). It is a
// *judgeNeedsPerson where the pull request is not the item's own.
func (c *cycle) stalledFacts(ctx context.Context, w WorkItem) (StalledFacts, MoveFacts, error) {
	var now MoveFacts
	policy, stopped, err := c.tick.Land.Host.LandStanding(ctx, w.Repo)
	if err == nil && stopped != "" {
		err = &LaunchHeld{By: stopped, Err: errors.New("launches are stopped by " + stopped), CycleGoesOn: true}
	}
	if err != nil {
		return StalledFacts{}, now, err
	}
	last := landRun(c.state, w.ID)
	ask := StalledAsk{Item: w, PR: last.PR, TaskDigest: last.TaskDigest, Tasks: TaskPins(c.state, w.ID)}
	own := ownRuns(c.state, w.ID)
	for _, it := range slices.Backward(own) {
		ask.Runs = append(ask.Runs, it.RunID)
	}
	f, err := c.tick.Judge.Host.StalledFacts(ctx, ask)
	if err != nil {
		return f, now, err
	}
	if f.PRUnknown != "" {
		return f, now, &judgeNeedsPerson{"Nobody can tell whether it has a pull request (" + f.PRUnknown + "): settle it by hand."}
	}
	pr := f.Land.Read.PR
	f.Land.Now, f.Land.Running, f.Land.State, f.Land.ItemID, f.Land.Cross, f.Land.RunID = c.now, true, c.state, w.ID, c.cross, last.RunID

	left := runsLeft(c.state, w)
	now.LandingPolicy, now.CapReached, now.RunsLeft = string(policy), &f.CapReached, &left
	now.Strengths, now.SplitFrom, now.Footprint = f.Strengths, w.SplitFrom, w.Footprint
	c.history(&now.Situation, w, own, f)
	now.Class = failure.Unclassified
	if f.RunRead && len(f.Classes) > 0 && (f.Classes[0] != "" || last.Outcome == OutcomeSucceeded) {
		now.Class = f.Classes[0]
	}
	retries := 0
	for _, class := range f.Classes {
		if !RunsAgain(class) {
			break
		}
		retries++
	}
	retries = max(0, retries-1)
	now.InfraRetries = &retries
	hasPR := pr.Number > 0
	now.HasPR = &hasPR
	if now.PR, now.PROpen, now.HeadSHA = pr.Number, pr.State == gitprov.PROpen, pr.HeadSHA; !now.PROpen {
		// The host names the branch's newest pull request, whoever opened it.
		if hasPR && notTheItems(f.Land, w, last) != "" {
			return f, now, &judgeNeedsPerson{fmt.Sprintf("Pull request %d is %s, and is not this item's own work: settle it by hand.", now.PR, pr.State)}
		}
		return f, now, nil
	}
	// Before any move: a rebase and a retry write to the pull request too.
	if f.Land.ReadErr == nil || f.Land.Read.Fork {
		if why := notTheItems(f.Land, w, last); why != "" {
			return f, now, &judgeNeedsPerson{why}
		}
	}
	switch {
	case f.Land.ReadErr != nil:
		return f, now, fmt.Errorf("its pull request could not be read in full: %w", f.Land.ReadErr)
	case pr.HeadSHA == "":
		return f, now, errors.New("the commit of its pull request could not be read")
	case f.Land.Read.Conflict != gitprov.LandConflictNone && f.Land.Read.Conflict != gitprov.LandConflictFound:
		return f, now, errors.New("the host has not said yet whether its pull request conflicts")
	}
	if err := c.readReview(ctx, w, &f.Land); errors.Is(err, ErrReviewUnread) {
		return f, now, err
	}
	now.Conflict = f.Land.Read.Conflict == gitprov.LandConflictFound
	now.Ready = last.Outcome == OutcomeSucceeded && f.Land.Outcome == runstore.OutcomeReady
	now.ChecksFail, now.ReviewRefused = checksFail(f.Land), reviewRefused(f.Land)
	if now.Ready && pr.Draft {
		// A person made it a draft: the landing gates ask them, whatever else it has.
		now.Conflict, now.ReviewRefused = false, false
	}
	checks, _ := landChecks(f.Land)
	now.TestsPassed = checks == "" && f.Land.TestsPassed
	now.NoOpenBlocker = f.Land.HeadReviewed && f.Land.NoOpenMajor && !now.ReviewRefused
	// What only a person may land (D2037, D5461) is never offered to the judge.
	_, person := personReads(f.Land)
	now.NoSecurityPath = !person && !touchesSecurity(f.Land)
	return f, now, nil
}

// ownRuns are the item's runs that did its work, oldest first.
func ownRuns(s State, itemID string) []Intent {
	var out []Intent
	for _, it := range s.Intents {
		if IntentItem(it.ID) == itemID && !it.Judges() && it.Kind != IntentLand && it.Outcome != OutcomeAbandoned {
			out = append(out, it)
		}
	}
	slices.SortFunc(out, func(a, b Intent) int { return cmp.Compare(IntentAttempt(a.ID), IntentAttempt(b.ID)) })
	return out
}

// history fills in the last run's engine, and what was already tried on it under
// this approval. An engine that left the catalog reads as the default, which is
// what a run that names none gets. With an intent gone from the state, what was
// tried is unknown.
func (c *cycle) history(s *Situation, w WorkItem, own []Intent, f StalledFacts) {
	engine := func(it Intent) string {
		if slices.Contains(f.Engines, it.Engine) {
			return it.Engine
		}
		return f.Engine
	}
	s.Engine = engine(own[len(own)-1])
	at, _ := ladderCoveredAt(w)
	s.RebaseFailed = slices.ContainsFunc(own, func(it Intent) bool {
		return it.Kind == IntentRebase && it.ApprovalAt.Equal(at) && it.Outcome != OutcomeSucceeded
	})
	known := 0
	for _, it := range c.state.Intents {
		if IntentItem(it.ID) == w.ID {
			known++
		}
	}
	if known != attemptsCommitted(c.state, w.ID) {
		return
	}
	reworked, reworkedReady, runs := false, false, 0
	for i, it := range own {
		if i > 0 && it.ApprovalAt.Equal(at) && it.PR > 0 && it.Kind == IntentFollowUp && own[i-1].Outcome == OutcomeSucceeded && own[i-1].Kind != IntentRebase {
			reworkedReady = true
		}
		if !it.ApprovalAt.Equal(at) || engine(it) != s.Engine || it.isBump() {
			continue
		}
		switch {
		case it.Kind == IntentFollowUp || it.Kind == "" && it.PR > 0:
			reworked = true
		case it.Kind == IntentRun || it.Kind == "":
			runs++
		}
	}
	// The first run is the task's own, and any other was a start from the base.
	restarted := runs > 1
	split := slices.ContainsFunc(c.states(), func(o State) bool {
		return slices.ContainsFunc(o.WorkItems, func(p WorkItem) bool { return p.SplitFrom == w.ID })
	})
	s.ReworkedSame, s.RestartedSame, s.WasSplit, s.ReworkedReady = &reworked, &restarted, &split, &reworkedReady
}

// stillTheRuns is why the pull request is not the item's run's own work any more.
func (c *cycle) stillTheRuns(w WorkItem, f StalledFacts) (LandVerdict, string) {
	// How the run ended is what the judge is asked about.
	l := f.Land
	l.Outcome, l.Read.PR.Draft, l.PushedHead = runstore.OutcomeReady, false, cmp.Or(l.PushedHead, l.Read.PR.HeadSHA)
	return landIsTheRuns(l, w)
}

// judgesOf are the judge runs about the item's work at this head under this
// approval, oldest first. One whose head cannot be told counts as one.
func (c *cycle) judgesOf(ctx context.Context, w WorkItem, now MoveFacts) ([]Intent, error) {
	var out []Intent
	at, _ := ladderCoveredAt(w)
	run := IntentAttempt(landRun(c.state, w.ID).ID)
	runs := c.tick.Judge.memory().runs
	for _, it := range c.state.Intents {
		// A person's answer is a go for another round.
		if IntentItem(it.ID) != w.ID || it.Kind != IntentJudge || IntentAttempt(it.ID) <= run || it.PR != now.PR ||
			!it.ApprovalAt.Equal(at) || c.saidSince(w, it.At) {
			continue
		}
		r, ok := runs[it.RunID]
		if !ok {
			var err error
			if r, err = c.tick.Judge.Host.JudgeRun(ctx, askOf(w, it, now)); err != nil {
				return nil, fmt.Errorf("its judge run %s could not be read: %w", it.RunID, err)
			}
			runs[it.RunID] = r
		}
		if r.Head == "" || r.Head == now.HeadSHA {
			out = append(out, it)
		}
	}
	return out, nil
}

func askOf(w WorkItem, judge Intent, now MoveFacts) ReviewAsk {
	return ReviewAsk{Repo: w.Repo, RunID: judge.RunID, PR: now.PR, HeadSHA: now.HeadSHA, Base: judge.Base, TaskDigest: judge.TaskDigest}
}

// askJudge stores the brief and the task and starts the judge run.
func (c *cycle) askJudge(ctx context.Context, w WorkItem, f StalledFacts, now MoveFacts, offers []runstore.MoveOffer) (Judged, error) {
	if !c.counts.Room(c.tick.Caps, c.planned) {
		return c.judgeWaits(w, judgeNote{landNote: landNote{reason: "its judge waits for room", held: "a cap on running or started runs", asks: true}}), nil
	}
	var runs []string
	for _, it := range c.state.Intents {
		if IntentItem(it.ID) == w.ID && it.Kind != IntentLand {
			runs = append(runs, it.RunID)
		}
	}
	text, err := c.tick.Judge.Host.JudgeText(ctx, w.Repo, landRun(c.state, w.ID).RunID, runs, now.PR, now.HeadSHA)
	if err != nil {
		return c.judgeError(w, err), nil
	}
	if failed := f.Land.Read.Failed; len(failed) > 0 {
		f.Land.Read.Failed = c.tick.Judge.Host.FailedLogs(ctx, w.Repo, failed)
	}
	if said := landFailure(f.Land); said != "" {
		text.Untrusted.LastFailure.Text = said + "\n" + text.Untrusted.LastFailure.Text
	}
	brief, err := json.Marshal(c.moveBrief(w, f, now, offers, text))
	if err != nil {
		return c.judgeError(w, err), nil
	}
	ticket, ok := c.tick.Breakers.Admit(c.tick.Breakers.launchDeps(w.Repo)...)
	if !ok {
		c.rep.Held++
		return c.judgeError(w, ErrHeld), nil
	}
	at, _ := ladderCoveredAt(w)
	spec := SpecOf(w)
	// It reads its brief alone.
	spec.Context, spec.Publish = nil, nil
	spec.Kind, spec.Recipe, spec.PR, spec.MoveBrief = IntentJudge, RecipeMergeJudge, now.PR, brief
	attempt := attemptsCommitted(c.state, w.ID) + 1
	starter := Starter{Launcher: c.tick.Launcher, Commit: c.commit, Mint: c.tick.Mint, Claims: c.tick.Claims, Upstream: c.tick.Upstream, ClearSince: c.tick.ClearSince}
	next, err := starter.Start(ctx, c.state, Action{Kind: ActionBeside, ItemID: w.ID, IntentID: IntentID(w.ID, attempt), Attempt: attempt,
		Spec: spec, Digest: SpecDigest(w), ApprovalAt: at}, c.now)
	ticket.Done(err)
	if err != nil && !c.fresh {
		return Judged{}, err
	}
	c.state = next
	if it, committed := openIntentOf(next, w.ID); committed {
		c.planned++
		delete(c.tick.Judge.memory().said, sweepKey(c.state.AgentID, w))
		if err == nil {
			c.rep.Carried++
			err = errStarted
		}
		// What failed after the commit is recovery's, under the same run ID.
		c.note(w.ID, err)
		c.auditLanding(ctx, it.RunID, "judge-asked", fmt.Sprintf("%s: pull request %d at %s", w.ID, now.PR, now.HeadSHA))
		return Judged{Why: "its judge is asked"}, nil
	}
	// The next read is at once after a launch that was closed, for its one retry.
	delete(c.tick.Judge.memory().read, sweepKey(c.state.AgentID, w))
	var item *ItemRefused
	switch {
	case err == nil:
		return Judged{Why: "its judge never started"}, nil
	case errors.Is(err, ErrFollowUpRefused), errors.As(err, &item):
		c.tick.Judge.memory().read[sweepKey(c.state.AgentID, w)] = c.now
		return c.judgePerson(w, "Its judge cannot start: "+reviewCause(err)), nil
	case errors.Is(err, ErrItemClaimed):
		return c.judgeError(w, err), c.skipClaimed(ctx, w.ID, err)
	}
	return c.judgeError(w, fmt.Errorf("its judge cannot start yet: %w", err)), nil
}

func (c *cycle) moveBrief(w WorkItem, f StalledFacts, now MoveFacts, offers []runstore.MoveOffer, text JudgeText) runstore.MoveBrief {
	first := c.now
	for _, it := range c.state.Intents {
		if IntentItem(it.ID) == w.ID && it.At.Before(first) {
			first = it.At
		}
	}
	facts := runstore.MoveFacts{
		Repo: w.Repo, PR: now.PR, Head: now.HeadSHA, Base: f.Land.Read.PR.Base, Rigor: w.RigorTier, Engine: now.Engine,
		AgeHours: int(c.now.Sub(first).Hours()), RunsUsed: runsUsed(c.state, w), RunsLeft: *now.RunsLeft, SpentUSD: text.SpentUSD,
		TestsPassed: now.TestsPassed, GatesRelease: len(w.Publish) > 0,
	}
	for _, o := range c.state.WorkItems {
		if !o.Phase.Done() && (slices.Contains(o.DependsOn, w.ID) || slices.Contains(o.Upstreams(), w.ID)) {
			facts.Blocks = append(facts.Blocks, o.ID)
		}
	}
	// The node holds a summary of a long brief, and of an issue's text.
	task := runstore.MoveTask{Title: w.Title, Brief: w.Brief, Truncated: w.BriefSHA256 != "" || w.BodySHA256 != ""}
	if parent, ok := c.state.Item(w.SplitFrom); ok {
		// What a person approved is the parent's brief; the piece's own text says it is not.
		task.Brief = parent.Brief + "\n\n" + w.Brief
		task.Truncated = task.Truncated || parent.BriefSHA256 != "" || parent.BodySHA256 != ""
	}
	return runstore.NewMoveBrief(runstore.MoveBrief{Offered: offers, Facts: facts, Untrusted: text.Untrusted, Task: task})
}

// acceptJudge writes the verified move down, once, and hands it on.
func (c *cycle) acceptJudge(ctx context.Context, w WorkItem, judge Intent, now MoveFacts, got JudgeAnswer) (Judged, error) {
	key, mem := sweepKey(c.state.AgentID, w), c.tick.Judge.memory()
	last := w.LastMove
	if last == nil || last.Move != string(got.Move) || last.HeadSHA != now.HeadSHA || last.At.Before(judge.At) {
		last = &LastMove{Move: string(got.Move), At: c.now, HeadSHA: now.HeadSHA}
		if ok, err := c.writeLanding(ctx, WorkItemOp{ID: w.ID, LastMove: last}); err != nil || !ok {
			return Judged{Why: "its next move could not be written down"}, err
		}
		c.auditLanding(ctx, judge.RunID, "judge-answer", fmt.Sprintf("%s: pull request %d at %s: %s: %s", w.ID, now.PR, now.HeadSHA, got.Move, got.Reason))
	}
	delete(mem.said, key)
	delete(mem.oldImage, w.Repo)
	pick := Judged{Answer: got.MoveAnswer, Move: Move{Name: got.Move, Engine: got.Engine, At: last.At, HeadSHA: now.HeadSHA,
		Findings: MoveFindings{BlockingIssues: got.BlockingIssues, LastFailure: got.LastFailure}}}
	mem.picks[key] = pick
	return pick, nil
}

// judgeEnded is what a person reads of a judge that settled nothing.
func judgeEnded(pr int, it Intent, cause string) string {
	what := map[Outcome]string{OutcomeAbandoned: "never started", OutcomeRefused: "was halted", OutcomeCancelled: "was stopped"}[it.Outcome]
	what = cmp.Or(what, "gave no answer")
	if cause != "" {
		what += " (" + safetext.Clip(cause, 60) + ")"
	}
	return fmt.Sprintf("The judge %s: answer to ask again, or settle pull request %d by hand.", what, pr)
}

func (c *cycle) judgeWaits(w WorkItem, n judgeNote) Judged {
	key, mem := sweepKey(c.state.AgentID, w), c.tick.Judge.memory()
	if approved, _ := ladderCoveredAt(w); !n.person && mem.said[key].person && !approved.After(mem.said[key].at) && !c.saidSince(w, mem.said[key].at) {
		// A wait that passes takes no question back, which would ask it again.
		return Judged{Why: cmp.Or(n.reason, n.held)}
	}
	mem.said[key] = n
	return Judged{Why: cmp.Or(n.reason, n.held)}
}

func (c *cycle) judgePerson(w WorkItem, why string) Judged {
	return c.judgeWaits(w, judgeNote{landNote: landNote{reason: why}, person: true, at: c.now})
}

func (c *cycle) judgeError(w WorkItem, err error) Judged {
	n := judgeNote{landNote: landNote{reason: brief(err.Error()), held: c.heldBy(w.Repo, err)}}
	var room *LaunchHeld
	n.asks = errors.As(err, &room) && room.AskPerson
	return c.judgeWaits(w, n)
}

// judgeHas reports whether the item waits for the judge, or for a person in its place.
func (c *cycle) judgeHas(w WorkItem) bool {
	if c.tick.Judge.kept == nil || w.Phase != PhaseFailed && w.Phase != PhaseBlocked && w.Phase != PhaseReview {
		return false
	}
	_, ok := c.tick.Judge.kept.said[sweepKey(c.state.AgentID, w)]
	return ok
}

// judgeStands reports whether what the item waited for before this daemon started
// still stands: the step has not read it since, or has met only a passing wait
// while a person's question about it is open.
func (c *cycle) judgeStands(w WorkItem) bool {
	key, mem := sweepKey(c.state.AgentID, w), c.tick.Judge.memory()
	if !c.movesOn() || c.notJudged(w) != "" {
		return false
	}
	if _, read := mem.read[key]; !read {
		return true
	}
	at, _ := ladderCoveredAt(w)
	n, waits := mem.said[key]
	return waits && !n.person && slices.ContainsFunc(c.nodes[0].state.Decisions, func(d Decision) bool {
		return !d.Resolved() && !at.After(d.At) && strings.HasPrefix(d.ID, overdueID(c.state.AgentID, w, WaitJudge)+"-") &&
			strings.HasPrefix(d.Question, safetext.Field(w.ID)+": ")
	})
}

// judgeWait is waits for an item judgeHas.
func (c *cycle) judgeWait(w WorkItem, was map[string]WaitingItem) wait {
	n := c.tick.Judge.memory().said[sweepKey(c.state.AgentID, w)]
	x := wait{WaitingItem: WaitingItem{State: WaitJudge, Reason: n.reason, HeldBy: n.held}, base: c.now, deadline: c.tick.Deadlines.ReviewDeadline(), asks: n.asks}
	id, why := safetext.Field(w.ID), strings.TrimSuffix(brief(n.reason), ".")
	x.ask = fmt.Sprintf("%s has no next move yet: %s. It goes on by itself once that clears.", id, why)
	if !n.person {
		return x
	}
	x.deadline, x.ask = 0, fmt.Sprintf("%s: %s.", id, why)
	prev := was[overdueID(c.state.AgentID, w, WaitJudge)]
	if prev.Reason != "" && (prev.Reason != brief(n.reason) || c.saidSince(w, prev.Since)) {
		// Another reason is another question, and so is one an answer did not change.
		x.fixed = true
	}
	return x
}

// Judge counts an outage of the host or the service on its breaker.
func (b *Breakers) Judge(h JudgeHost) JudgeHost {
	if b == nil || h == nil {
		return h
	}
	return gatedJudge{h, b}
}

type gatedJudge struct {
	JudgeHost
	b *Breakers
}

func (g gatedJudge) StalledFacts(ctx context.Context, ask StalledAsk) (f StalledFacts, err error) {
	forge := g.b.forge(ask.Item.Repo)
	held := g.b.Call(func() error {
		f, err = g.JudgeHost.StalledFacts(ctx, ask)
		err, f.Land.ReadErr = tagHost(forge, err), tagHost(forge, f.Land.ReadErr)
		return cmp.Or(err, f.Land.ReadErr)
	}, DepCredentialsService, forge)
	if errors.Is(held, ErrHeld) {
		return StalledFacts{}, held
	}
	return f, err
}
