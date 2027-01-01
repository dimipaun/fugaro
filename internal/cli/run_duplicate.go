package cli

// The duplicate guard: a launch of a plan task refuses while that task is
// already being worked on.
//
// Why it exists: in one evening ten pairs of pull requests were duplicates of
// one plan task (#2608/#2653, #2606/#2650, #2603/#2652, #2700/#2710,
// #2637/#2692), because a second launch of a task happened while an open pull
// request or a live run for the same task already existed. Money and review
// time were spent twice over on one task, and a status file cannot be the gate
// (docs/status.md is a snapshot, and a task's own pull request never touches
// it): the launch itself has to read the live data.
//
// So the guard reads the rows `fugaro runs ls` builds — the same loader, with
// the same noCache rule resolvePR uses — and nothing else: a run in flight on
// the task, or a run of it that carries a pull request, is a duplicate. It
// reads no code host, which is the point of this shape rather than a
// limitation worked around. The launcher holds no App key and no Bitbucket
// token (docs/git-providers.md): opening the forge from a launch would fail on
// an ordinary operator's machine — every launch warns and goes ahead, and the
// guard is worth nothing exactly where the duplicates happened — and, where
// the operator does export one, it would mint an installation token from a
// coding agent's session, which is the read every other path refuses there.
// A run's own record already says what it left: the run id, and the pull
// request with the state the listing folds the records into (markPRStates).
//
// The cost is that the records cannot see a merge: a run that left its pull
// request ready reads ready after a person merged it, so re-running a task
// whose pull request is done is refused too. That is the safe direction for a
// guard whose whole purpose is a launch that would spend the money twice, it
// is a refusal with a way out rather than a silent stop, and the refusal says
// so.
//
// It is a fence and not a barrier, in three ways that are deliberate. A read
// that fails (a bucket that cannot be read, a backend that cannot be listed)
// warns once and launches: a guard that blocks on its own failure is worse
// than none, and the failure it would block on is this machine's rather than
// the task's. --allow-duplicate launches anyway, for the second attempt that
// is deliberate (the redundant attempts the parallelism skill plans). And a
// launch that names no plan task is matched by its text alone, against the runs
// still going (textDuplicate, #7531): with no task id, a run that ended says
// nothing about whether launching the same text again is a mistake.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/task"
)

// duplicateOf is what the guard found: the run of the plan task that is in
// flight, the pull request a run of it left, or both. Either alone is a
// duplicate, and a run in flight may carry a pull request of its own (a
// follow-up the task's own chain is on).
type duplicateOf struct {
	// live is the run of the task that is in flight, as the records name it
	// (the full <repo-slug>/<run-id>); "" when none is. A run a standing pause
	// suspended is one of these: it is not going, but the chain is in flight
	// and this launch would be its second run (F64). The prose shortens it to
	// its ending (task.ShortRun), which is how every listing shows a run.
	live string
	// status is that run's own word: launching, pending, running, or paused for
	// a suspended chain.
	status string
	// pauseAt is the instant the run's pause resumes at, when the run is one a
	// pause suspended and the node could be read (C3). It is the whole of what
	// tells the caller how long the wait it is offered is; the zero time is a
	// pause this machine could not read, which the refusal says by naming no
	// instant.
	pauseAt time.Time
	// pr is the pull request found on the task, 0 when none is: the run in
	// flight's own, or one a run that ended left behind.
	pr int
	// prRun is the same ref for the run whose row carries that pull request,
	// when it is not the run in flight.
	prRun string
	// prState is that pull request as the records fold it (markPRStates):
	// runview's live, paused, ready or stalled, the words `fugaro runs ls
	// --state` matches. "" when no pull request was found.
	prState string
}

// statusWord is the state the run in flight is named by, with the instant a
// pause comes back when it is one: a run that is going reads as its own status
// word, and a run a pause suspended reads "paused until <t>", which is what
// tells the caller whether the wait the refusal offers is minutes or hours (R15
// bounds a pause at pause.max_pause, six hours by default).
func (d duplicateOf) statusWord() string {
	if d.status != string(runstore.StatusPaused) {
		return d.status
	}
	if d.pauseAt.IsZero() {
		return "paused"
	}
	return "paused until " + d.pauseAt.Format(time.RFC3339)
}

// prWord is the pull request's state as a reader of the refusal meets it: the
// listing's own word where it is a fact about the pull request after its runs
// ended, and the sentence for live and paused, where the row of the task is not
// itself the run that is going or suspended.
func (d duplicateOf) prWord() string {
	switch d.prState {
	case prStateReady, prStateStalled:
		return d.prState
	case prStateLive:
		return "still being worked on"
	case prStatePaused:
		return "suspended in a pause that will resume it"
	}
	return "still there"
}

// what names the duplicate, as the whole of the --allow-duplicate note and the
// opening of the refusal below: the plan task, and what holds it. A run is
// named by its ending, the way every listing shows it; the repository is the
// caller's own <owner/name> and never the runs bucket's slug, which no command
// the refusal prints would accept.
func (d duplicateOf) what(planTask, repo string) string {
	switch {
	case d.live != "" && d.pr != 0:
		return fmt.Sprintf("plan task %s is already being worked on (run %s is still %s, on pull request #%d of %s)", planTask, task.ShortRun(d.live), d.statusWord(), d.pr, repo)
	case d.live != "":
		return fmt.Sprintf("plan task %s is already being worked on (run %s is still %s)", planTask, task.ShortRun(d.live), d.statusWord())
	default:
		return fmt.Sprintf("plan task %s is already being worked on (run %s left pull request #%d of %s, %s)", planTask, task.ShortRun(d.prRun), d.pr, repo, d.prWord())
	}
}

// refusal is the message a launch of the same task is refused with: what holds
// the task, that nothing was launched, and the ways out -- each of them a
// command the CLI takes that starts nothing on the task already being worked on,
// because a way out that is itself refused, that launches nothing, or that
// starts the second run by another door, sends the caller into a second error or
// into the duplicate instead of out of it.
//
// So the ways out are shaped by what holds the task. A run in flight is waited
// for, and the deliberate second attempt is the other thing a caller may do: a
// run that is going is continued by nothing the CLI takes, so a wait is the
// whole of it. --retry is missing from every shape: it starts only a run that
// never launched (its own help), and every run this guard can name has -- the
// one in flight holds a launch claim or a launch.json, and the one behind a pull
// request ended -- so existingLaunch answers a --retry of either with
// already-launched and the launch does nothing. --continues is missing from
// every shape too: it is for a halted run that opened nothing, and the launch it
// asks for is a way out of this guard rather than one that could meet it (the
// call site skips the check for it), so naming the run in flight would aim the
// caller at a second run of the very task this refusal just stopped, one that
// also inherits the chain's remainder from the ledgers the live run is still
// spending against -- the two between them spending up to twice what one chain
// holds. --pr is named only where a run of the task ended and left its pull
// request behind and no run of that pull request is in flight: continuing the
// pull request is the one way its chain is continued (chainFrom refuses a
// --continues of a run that is part of one), and resolvePR refuses a follow-up
// while any run of the pull request is still live -- the run of the task
// itself, or one the guard did not match at all, a --pr follow-up launched
// without --plan-task (followup.go records o.planTask, so the command this
// refusal prints itself leaves it empty) whose row carries the pull request and
// no task -- and a run of it that suspended itself into a standing pause is one
// of those, which is why that shape is waited for too. So naming --pr in any of
// those cases would be one more dead end, and the pull request's own listing is
// the way out instead.
//
// Every launch a way out prints carries --repo, and the listings carry it too:
// the caller that reads the refusal may be in another checkout, or in none at
// all (a launch that resolves the repository from the flag), and a launch
// without it is refused there or silently aimed at the checkout's own
// repository -- the duplicate this refusal exists to stop, one repository over.
func (d duplicateOf) refusal(planTask, repo string) string {
	second := "launch a deliberate second attempt of the same task with --allow-duplicate"
	var ways string
	switch {
	case d.status == string(runstore.StatusPaused):
		// A chain a pause suspended comes back on its own: the orchestrator
		// resumes it at the instant named above, and nothing the CLI takes
		// continues it from here -- --pr would meet resolvePR's own refusal and
		// --retry and --continues are the dead ends the note above sets out.
		// So waiting is the whole of what the caller may do, beside the
		// deliberate second attempt, and it is read over the repository rather
		// than over a pull request: a run that opened none is suspended just
		// the same.
		ways = fmt.Sprintf("wait for the chain to resume it (fugaro runs ls --repo %s), or %s", repo, second)
	case d.live != "":
		// A run in flight is waited for, and the deliberate second attempt is
		// the other thing the caller may do. Nothing else is named: --pr does
		// not apply to a run that is going, as resolvePR refuses a follow-up
		// while one of the pull request's runs is still live, and --retry and
		// --continues are the dead ends the note above sets out.
		ways = fmt.Sprintf("wait for that run (fugaro runs ls --repo %s), or %s", repo, second)
	case d.prState == prStateLive:
		// The pull request a run of the task left is itself being worked on: a
		// run of it is going that this guard did not match, so a --pr of it
		// would meet the very resolvePR refusal the run in flight above does
		// (resolvePR reads one pull request's runs, whatever task they name).
		// Waiting is the whole of the way out here too, read over that one pull
		// request rather than the repository.
		ways = fmt.Sprintf("wait for the run going on that pull request (fugaro runs ls --pr %d --repo %s), or %s", d.pr, repo, second)
	case d.prState == prStatePaused:
		// The pull request a run of the task left has a run of its own suspended
		// in a pause that still stands -- a --pr follow-up launched without
		// --plan-task, or any other run of it that this guard never matches --
		// so it is in flight exactly as a pull request with a run going is, and
		// for the same reason: resolvePR refuses a follow-up while one of its
		// runs is suspended too (followup.go), so the --pr the default below
		// prints would be a way out that is itself refused. The wait is read
		// over that one pull request, and the resume instant is not named: the
		// node that holds it belongs to a run of the pull request, not to any
		// row of the task this launch is about.
		ways = fmt.Sprintf("wait for the pause on that pull request to be resumed (fugaro runs ls --pr %d --repo %s), or %s", d.pr, repo, second)
	default:
		// The caveat belongs where the pull request is named and nowhere else:
		// the records cannot see a merge, so one that is done with still
		// refuses, and the caller has to hear that before it reaches for the
		// flag.
		second += " (the run records, and not the code host, are where that pull request is read from, so one since merged or closed refuses too)"
		ways = fmt.Sprintf("continue that pull request with fugaro run --pr %d --repo %s, or %s", d.pr, repo, second)
	}
	return fmt.Sprintf("%s, so this launch would be its second run: nothing was launched. %s.", d.what(planTask, repo), ways)
}

// refuseDuplicate is the guard itself, called by every launch shape that
// starts a new task (a plain launch and a best-of-N batch): it refuses
// o.planTask while the task is already being worked on, unless
// --allow-duplicate says the second attempt is deliberate, and it launches as
// today whenever it cannot find out. slug is the repository's name in the runs
// bucket, which is all the read below is made over; next is the task this
// launch would store. Its Repo is what the refusal names, since no command it
// prints takes the slug, and its RunID is left out of the read so that a
// repeated --run-id reports its own launch instead of being refused as its own
// duplicate; it is "" for a batch, whose attempts are minted after this call.
//
// A --pr follow-up, a --retry and a --continues launch never reach it: they
// are the ways out of the refusal, and each continues a run that already
// exists rather than starting a second one.
func refuseDuplicate(ctx context.Context, env *cloudEnv, o *runOptions, slug string, next *task.Spec, warn io.Writer) error {
	if warn == nil {
		warn = io.Discard
	}
	if o.planTask == "" {
		return textDuplicate(ctx, env, o, slug, next, warn)
	}
	d, found := findPlanTaskDuplicate(ctx, env, o, slug, next.RunID, warn)
	if !found {
		return nil
	}
	if o.allowDuplicate {
		fmt.Fprintf(warn, "note: --allow-duplicate: %s; launching a second run of it\n", d.what(oneLine(o.planTask), next.Repo))
		return nil
	}
	return userErr("%s", d.refusal(oneLine(o.planTask), next.Repo))
}

// textDuplicate refuses a launch with no plan task while a run still going has
// the same repository, ref, workflow, recipe and task text: the same brief on
// another branch is a backport, and on another workflow or recipe it is other
// work. A launch that left the recipe to the runner matches only another that
// did. The window is a run's longest life, not findPlanTaskDuplicate's 90 days:
// a run that ended never matches, and pausedBefore finds the older paused ones.
//
// shortcut: --attach is not compared, so the same text over other files is
// refused too. This launch's files are hashed only as they upload, after this.
func textDuplicate(ctx context.Context, env *cloudEnv, o *runOptions, slug string, next *task.Spec, warn io.Writer) error {
	now := time.Now()
	since := now.Add(-runInFlightWindow)
	rows, resumers, err := loadRowsResumers(ctx, env, lsFilter{slugs: []string{slug}, since: since, warn: warn, noCache: true, noPauses: true}, now)
	if err != nil {
		warnUnchecked(warn, "launching without the running-task check", err)
		return nil
	}
	older, err := pausedBefore(ctx, env, slug, since, now, resumers, warn)
	if err != nil {
		warnUnchecked(warn, "older paused runs not all checked for this task", err)
	}
	rows = append(rows, older...)
	pauses := pauseFactsFor(ctx, env, func(format string, a ...any) { fmt.Fprintf(warn, format, a...) })
	var newest *runview.Row
	var unread error
	for i, r := range rows {
		if r.RunID == next.RunID || newest != nil && !r.Created.After(newest.Created) {
			continue
		}
		if !liveStatus(r.Status) && r.Status != string(runstore.StatusPaused) {
			continue
		}
		// A task that cannot be read is no evidence of a duplicate.
		spec, err := runstore.Open(env.bucket.Bucket, slug, r.RunID).ReadTask(ctx)
		if err != nil {
			if unread == nil {
				unread = fmt.Errorf("run %s: %w", task.ShortRun(r.RunID), err)
			}
			continue
		}
		if abShadow(spec) || spec.Ref != next.Ref || spec.Workflow != next.Workflow ||
			recipeName(spec) != recipeName(next) || spec.Task != next.Task {
			continue
		}
		// Asked after the text: a pause it cannot read is one line, owed only to
		// a launch of the same task.
		if _, paused := pauseInFlight(r, resumers, pauses); !paused && !liveStatus(r.Status) {
			continue
		}
		newest = &rows[i]
	}
	if newest == nil && unread != nil {
		warnUnchecked(warn, "this task not compared with every running one", unread)
	}
	if newest == nil {
		return nil
	}
	what := fmt.Sprintf("run %s, started %s ago, is already doing this task", task.ShortRun(oneLine(newest.Run)), humanAge(max(0, now.Sub(newest.Created))))
	if o.allowDuplicate {
		fmt.Fprintf(warn, "note: --allow-duplicate: %s; launching it again\n", what)
		return nil
	}
	return userErr("%s; to launch it again: --allow-duplicate", what)
}

// warnUnchecked is one line: what was not checked, and err.
func warnUnchecked(warn io.Writer, what string, err error) {
	fmt.Fprintln(warn, lineWithCause("fugaro: warning: "+what+": ", err))
}

// missingPermission is the part of a Google refusal that names its cause. It
// stands in the middle of the text.
var missingPermission = regexp.MustCompile(`does not have [\w.]+ access|Permission '[\w.]+' denied`)

// lineWithCause is head and err on one line, of at most 140 characters while
// head is under 100. A long err keeps its start, and the permission it says is
// missing or else its end: its cause is in one of them.
func lineWithCause(head string, err error) string {
	text := oneLine(strings.TrimSpace(err.Error()))
	// A head that names this binary by a long path still leaves the cause room.
	msg, room := []rune(text), max(140-len([]rune(head)), 40)
	if len(msg) <= room {
		return head + text
	}
	start := len(msg) - (room-1)/2
	tail := msg[start:]
	if at := missingPermission.FindStringIndex(text); at != nil && at[1]-at[0] < room {
		tail, start = []rune(text[at[0]:at[1]]), len([]rune(text[:at[0]]))
	}
	return head + string(msg[:min(start, room-1-len(tail))]) + "…" + string(tail)
}

// pausedBefore is slug's runs minted before since that a pause may still hold,
// found from the pauses the service recorded rather than from the history. A
// node is never deleted, so only a pause due after since counts: whatever
// resumed one was minted after that too, and is among the window's own runs, so
// resumers names it. The error is the first run that could not be read; the rows
// are every other one's.
//
// shortcut: a pause overdue by more than the window is missed; doctor names it.
// shortcut: it fetches the repository's whole pause history, which nothing prunes;
// query by resume_at if a launch gets slow.
func pausedBefore(ctx context.Context, env *cloudEnv, slug string, since, now time.Time, resumers map[string]string, warn io.Writer) ([]runview.Row, error) {
	_, db, err := budgetDBFor(ctx, env.lc)
	if err != nil {
		return nil, err
	}
	var nodes map[string]json.RawMessage
	if _, err := db.Get(ctx, runstore.PauseNodeRoot+"/"+budget.Key(slug), &nodes); err != nil {
		return nil, err
	}
	var rows []runview.Row
	var unread error
	// In order, so that the run the error names is the same one each time.
	for _, key := range slices.Sorted(maps.Keys(nodes)) {
		raw := nodes[key]
		// A node that decodes but is not valid still counts: pauseNode counts it
		// as standing too.
		node, _ := runstore.ParsePauseNode(raw)
		if node == nil || node.Cancelled || time.UnixMilli(node.ResumeAt).Before(since) {
			continue
		}
		run, err := budget.Unkey(key)
		if err != nil || resumers[pauseRowKey(slug, run)] != "" {
			continue
		}
		if minted, err := runstore.RunTime(run); err != nil || !minted.Before(since) {
			continue
		}
		got, err := loadRows(ctx, env, lsFilter{runRef: slug + "/" + run, warn: warn, noCache: true, noPauses: true}, now)
		if err != nil && unread == nil {
			unread = fmt.Errorf("run %s: %w", task.ShortRun(run), err)
		}
		rows = append(rows, got...)
	}
	return rows, unread
}

// abShadow reports whether a task is an A/B pair's challenger: it never opens a
// pull request, so it does not hold the task its champion does.
func abShadow(spec *task.Spec) bool {
	return spec.AB != nil && spec.AB.Arm == task.ABArmChallenger
}

func recipeName(spec *task.Spec) string {
	if spec.Recipe == nil {
		return ""
	}
	return spec.Recipe.Name
}

// findPlanTaskDuplicate reads the plan task's own runs and answers what holds
// it, if anything does. A read it cannot make warns and answers nothing found:
// the launch goes ahead, and the warning is the whole of what the caller hears
// about the check that did not happen.
func findPlanTaskDuplicate(ctx context.Context, env *cloudEnv, o *runOptions, slug, runID string, warn io.Writer) (duplicateOf, bool) {
	now := time.Now()
	// The window is the runs bucket's own lifecycle age, so every run it still
	// holds is seen, as --pr reads one pull request's chain; noCache, because
	// whether a task is being worked on is a launch decision and a cached
	// object is what a listing saw rather than what the bucket holds
	// (lsFilter's own note). The read is the same one fugaro runs ls --pr and
	// resolvePR make, over the one repository this launch resolved.
	rows, resumers, err := loadRowsResumers(ctx, env, lsFilter{slugs: []string{slug}, since: now.Add(-followUpLookback), warn: warn, noCache: true}, now)
	if err != nil {
		warnUnchecked(warn, "launching without the plan-task duplicate check", err)
		return duplicateOf{}, false
	}
	// The pull request's state comes from the rows themselves, exactly as a
	// listing computes it: the records' own word, and no code host read. The
	// guard is a launch decision, so it makes the call every launch-time read
	// makes and asks nothing of the network its environment may not have. The
	// one read beyond the bucket is the pause node of a run that ended paused
	// (pauseFactsFor): the cancellation that ends a chain's flight is written
	// there and nowhere the rows hold. The resumer map beside it (loadRowsResumers)
	// ends one too, and it is no read at all: a run of the window whose task
	// names the paused run under `resumes` is the orchestrator having resumed
	// the chain, so the paused row is the finished run its record says it is.
	pauses := pauseFactsFor(ctx, env, func(format string, a ...any) { fmt.Fprintf(warn, format, a...) })
	markPRStates(rows, nil, resumers, pauses)
	var (
		found  duplicateOf
		newest time.Time
		prs    []duplicatePR
	)
	for _, r := range rows {
		// The run this launch is about is not a duplicate of itself.
		if r.PlanTask != o.planTask || r.RunID == runID {
			continue
		}
		// A run in flight, or one that suspended itself into a pause that still
		// stands (pauseStands): both are the chain being worked on, which is
		// what F64 found the guard blind to — a run that ended paused is a
		// terminal record the words below read as a finished run, and the
		// second launch of the task was admitted between the pause and its
		// resume.
		if f, paused := pauseInFlight(r, resumers, pauses); liveStatus(r.Status) || paused {
			if spec, err := runstore.Open(env.bucket.Bucket, slug, r.RunID).ReadTask(ctx); err == nil && abShadow(spec) {
				continue
			}
			// The newest one is named, so a task whose runs piled up is
			// answered with the run a reader would look at.
			if found.live == "" || r.Created.After(newest) {
				found.live, found.status, found.pr, newest = oneLine(r.Run), r.Status, r.PR, r.Created
				found.pauseAt = f.resumeAt
			}
			continue
		}
		// A run that ended left its pull request behind, and that is the other
		// half of the guard. A run whose record names no pull request left
		// none: one that failed before it pushed, or that only put the branch
		// back on its base. A review of the task's pull request carries it
		// while its record names none (runview's PRState note), so the row
		// that has the number is the one that speaks for it.
		if r.PR != 0 && !slices.ContainsFunc(prs, func(p duplicatePR) bool { return p.pr == r.PR }) {
			prs = append(prs, duplicatePR{pr: r.PR, run: oneLine(r.Run), state: r.PRState, created: r.Created})
		}
	}
	if found.live != "" {
		// A run in flight is a duplicate on its own, and the pull request it
		// carries is its row's own: the rows that ended are asked only when no
		// run is going, which is the case this guard exists for -- the run
		// that finished and left its pull request waiting.
		return found, true
	}
	if len(prs) == 0 {
		return duplicateOf{}, false
	}
	// The newest pull request is the one a reader would look at first, and the
	// one the task's newest run is on.
	slices.SortFunc(prs, func(a, b duplicatePR) int { return b.created.Compare(a.created) })
	found.pr, found.prRun, found.prState = prs[0].pr, prs[0].run, prs[0].state
	return found, true
}

// duplicatePR is one pull request a run of the plan task carries, with the run
// whose row carries it and the state the records fold it into.
type duplicatePR struct {
	pr      int
	run     string
	state   string
	created time.Time
}

// liveStatus reports whether a row's status is a run in flight: the three
// words a listing uses for a run that is starting or going. They are the set
// resolvePR refuses a follow-up over, which is the CLI's existing answer to
// whether a task is being worked on, and a run whose objects cannot be read
// (runview.StatusError) is deliberately not one of them: the guard refuses on
// what it read.
func liveStatus(s string) bool {
	switch s {
	case runview.StatusLaunching, runview.StatusPending, string(runstore.StatusRunning):
		return true
	}
	return false
}
