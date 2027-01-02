package cli

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/report"
)

// summaryGroupOrder is the order the summary lists its groups in (D4446).
var summaryGroupOrder = []string{
	initflow.GroupPreflight, initflow.GroupInfrastructure, initflow.GroupImages,
	initflow.GroupCredentials, initflow.GroupRepositories, initflow.GroupMachine,
	groupOther,
}

// groupOther holds a step no group names, so a new step is never left off the
// group lines.
const groupOther = "Other"

// drawsSummary is whether the run ends on the summary block: only a setup or an update
// that applied and kept a log, since the block names the log's path and the
// closing line stays for every other run.
func (e *initEngine) drawsSummary() bool {
	r := e.r
	return r.rep != nil && r.repLog != nil && r.quietScreen() && !r.o.planOnly
}

// endScreen closes the run's account: the reporter's own closing line, or for
// an update the summary block that replaces it (D4447). It is the one call the
// two ends of the converge make where they called Summary.
func (e *initEngine) endScreen(res *initflow.Result) {
	r := e.r
	if r.rep == nil {
		return
	}
	e.flushWarnRepeats()
	o := r.rep.Summary()
	if !e.drawsSummary() {
		return
	}
	e.summaryBlock(res, o).Render(r.screen(), r.rep.Style)
}

// summaryBlock files each stage's and tail step's result under its group: a
// step that changed, warned, failed or left something is named by its summary
// (or its own name), and every other step is only counted.
func (e *initEngine) summaryBlock(res *initflow.Result, o report.Outcome) report.SummaryBlock {
	r := e.r
	type item struct {
		name, summary string
		state         initflow.State
		warned        bool
		todo          []string
		undone        string
	}
	var items []item
	if res != nil {
		for _, s := range res.Stages {
			it := item{s.Name, s.Summary, s.State, s.Warned, s.Todo, ""}
			if s.State == initflow.Skipped && s.Undone {
				it.undone = s.Detail
			}
			items = append(items, it)
		}
	}
	for _, t := range e.tailResults {
		items = append(items, item{t.Name, t.Summary, t.State, t.Warned, t.Todo, ""})
	}
	rank := map[report.Kind]int{report.KindDone: 0, report.KindLeft: 1, report.KindFailed: 2}
	kinds := map[string]report.Kind{}
	steps := map[string][]string{}
	resAt, resN := map[string]int{}, map[string]int{}
	resChanged := map[string]bool{}
	other := 0
	var todo []string
	for _, it := range items {
		for _, t := range it.todo {
			if t != policyMovedTodo || it.name != initflow.Policy || !r.policyLanded {
				todo = append(todo, t)
			}
		}
		if it.undone != "" {
			todo = append(todo, initflow.DisplayName(it.name)+": "+strings.TrimSpace(strings.SplitN(it.undone, "\n", 2)[0]))
		}
		g := initflow.Group(it.name)
		kind := report.KindDone
		switch {
		case it.state == initflow.Failed:
			kind = report.KindFailed
		case it.state == initflow.NeedsYou || it.warned || it.undone != "":
			kind = report.KindLeft
		case it.state != initflow.Changed || summaryCounted[it.name]:
			other++
			continue
		}
		if g == "" {
			g = groupOther
		}
		text := it.summary
		if text == "" {
			text = initflow.DisplayName(it.name)
		}
		if _, seen := kinds[g]; !seen || rank[kind] > rank[kinds[g]] {
			kinds[g] = kind
		}
		// Two Terraform stages in one group read as one total, not "1 cloud resource updated" twice.
		if n, changed, ok := resourcesCount(text); ok {
			resChanged[g] = resChanged[g] || changed
			if i, seen := resAt[g]; seen {
				resN[g] += n
				steps[g][i] = resourcesText(resN[g], resChanged[g])
				continue
			}
			resAt[g], resN[g] = len(steps[g]), n
		}
		steps[g] = append(steps[g], text)
	}
	b := report.SummaryBlock{Header: e.summaryHeader(o), Other: other, ASCII: boolFlag(r.cmd, "ascii")}
	for _, g := range summaryGroupOrder {
		if len(steps[g]) > 0 {
			b.Groups = append(b.Groups, report.SummaryGroup{Kind: kinds[g], Name: g, Steps: steps[g]})
		}
	}
	if res != nil {
		for _, l := range res.Left {
			todo = append(todo, l.Text)
		}
	}
	todo = append(todo, r.owed...)
	for _, t := range todo {
		if t != "" && !slices.Contains(b.Todo, t) {
			b.Todo = append(b.Todo, t)
		}
	}
	if r.repLog != nil {
		b.Log = r.repLog.Path()
	}
	b.Rerun = r.rep.RerunLine()
	if r.sharedOutcome != "" {
		b.Note = "Shared config: " + r.sharedOutcome
	}
	return b
}

// resourcesCount reads back the count resourcesText wrote.
func resourcesCount(s string) (n int, changed, ok bool) {
	num, rest, ok := strings.Cut(s, " cloud resource")
	if !ok {
		return 0, false, false
	}
	switch strings.TrimPrefix(rest, "s") {
	case " updated":
	case " changed":
		changed = true
	default:
		return 0, false, false
	}
	n, err := strconv.Atoi(num)
	return n, changed, err == nil
}

// summaryHeader is `fugaro <door> <release> · <project> (<GCP project>) ·
// <elapsed>`, with the runs in flight when there are any.
func (e *initEngine) summaryHeader(o report.Outcome) string {
	ver := releaseVersion()
	if ver == "" {
		ver = Version
	}
	parts := []string{"fugaro " + e.r.o.doorName() + " " + ver}
	if name := e.lc.Name; name != "" {
		if gcp := e.lc.GCPProject; gcp != "" {
			name += " (" + gcp + ")"
		}
		parts = append(parts, name)
	}
	parts = append(parts, report.ElapsedText(o.Elapsed))
	if n := runsCount(e.inFlightAgents) + e.inFlightPauses.paused; n > 0 {
		parts = append(parts, runsPhrase(n))
	}
	return strings.Join(parts, " · ")
}

// flushWarnRepeats says, for each warning that came more than once since the
// last call, how often: the text printed once when it first came, and a step
// that ends is where the count is shown (D4449). The text is cut short, since
// the full one is above.
func (e *initEngine) flushWarnRepeats() {
	r := e.r
	r.warnMu.Lock()
	notes := r.repoNotes
	r.repoNotes = nil
	var lines []string
	for msg, n := range r.warnRepeats {
		if d := n - e.repeatsShown[msg]; d > 1 {
			lines = append(lines, fmt.Sprintf("%s (×%d)", report.Short(msg), d))
		}
		if e.repeatsShown == nil {
			e.repeatsShown = map[string]int{}
		}
		e.repeatsShown[msg] = n
	}
	r.warnMu.Unlock()
	for _, n := range notes {
		defer r.warnOutage(n.first)
		if len(n.repos) == 1 {
			fmt.Fprintln(r.screen(), r.qs.Warning(n.first))
			continue
		}
		for _, l := range n.lines {
			fmt.Fprintln(r.progress(), l)
		}
		names := strings.Join(n.repos[:min(len(n.repos), 3)], ", ")
		if len(n.repos) > 3 {
			names += ", …"
		}
		fmt.Fprintln(r.screen(), r.qs.Warning(fmt.Sprintf("%s (%d repositories: %s)", n.key, len(n.repos), names)))
	}
	slices.Sort(lines)
	for _, l := range lines {
		fmt.Fprintln(r.screen(), r.qs.Warning(l))
	}
}

// screenKeeps are the marks of a line the update screen never hides: a
// warning, a confirmation, what is left for the person, a stop and its fix, a
// refusal or a failure (G1, G8).
var screenKeeps = []string{
	"warning:", "confirm", applyingLine, "needs you", "left for you", "stopped at", "fix:", "refus",
	"not finished", "failed", "error", "could not", "couldn't", "cannot", "can't",
	"not deployed", "not published", "not written", "in flight:", "retire", "delet", "destroy", "replacing", "this update moves", "can no longer", "what will stop", "needs an admin", "run stopped",
	"billable", "git diff", "grant", "it admits", "agent.auth",
	"rerun", "revoke", "read access", "heads-up", "re-attempt", "alive in gcp", "needs fugaro update", "owed", "bound the", "admission", "loosens", "policy changes:", "owner's own step", ": to land, ",
}

// screenLine is whether the update screen keeps the line (see screenKeeps).
func screenLine(line string) bool {
	low := strings.ToLower(line)
	for _, k := range screenKeeps {
		if strings.Contains(low, k) {
			return true
		}
	}
	return false
}

// summaryCounted are steps whose change is derived data a person never acts
// on: the summary counts them with the unchanged steps unless they warn or fail.
var summaryCounted = map[string]bool{"Rebuilding the run index": true}
