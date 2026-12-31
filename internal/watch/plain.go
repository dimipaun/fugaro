package watch

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/task"
)

// reposMax is how many repository names a REPOS cell writes before the "+N"
// count (D3705; C-REPOS's own example, `api, web +2`).
const reposMax = 2

// rowRepos is a run's repositories for a reader that has an older document's
// one name as a fallback: AllRepos when the row carries it, else the block's
// own name, else nothing. The plain cell and `watch --json`'s `all_repos` read
// the same list from it, so a finished row (the scanner fills its context
// repos) and a hand-built one agree.
func rowRepos(r RunRow, fallback string) []string {
	if len(r.AllRepos) > 0 {
		return r.AllRepos
	}
	if fallback == "" {
		return nil
	}
	return []string{fallback}
}

// reposCell is a run's REPOS cell: the repositories it touches, shortened by
// C-REPOS's rule to the same string the console's Live table draws. A row
// built without AllRepos (a View a caller made by hand) falls back to the name
// of the block it is in, and a row with neither reads the dash every empty
// cell reads.
func reposCell(r RunRow, fallback string) string {
	names := rowRepos(r, fallback)
	if len(names) == 0 {
		return "-"
	}
	return ShortRepos(names[0], names[1:], reposMax)
}

// repoNames maps a block's wire slug to the name its rows show, so a row that
// carries no AllRepos of its own can still name its repository.
func repoNames(v View) map[string]string {
	m := make(map[string]string, len(v.Repos))
	for _, b := range v.Repos {
		m[b.Slug] = b.Name
	}
	return m
}

// finishedRuns is every finished row of v, newest first, with no repository
// grouping: the flat frame's FINISHED table is one table, like its RUN one.
func finishedRuns(v View) []RunRow {
	var out []RunRow
	for _, b := range v.Repos {
		for _, r := range b.Finished {
			r.Slug = b.Slug // the flat row's Slug is its block's, as View.Runs sets it
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartedAt > out[j].StartedAt })
	return out
}

// waitingText is what a waiting run waits for, and until when at the latest.
func waitingText(r RunRow) string {
	return cmp.Or(r.WaitingFor, "waiting for a credential") + ", expected resume " + stampText(r.WaitingUntil)
}

// plainFlags is a run's FLAGS cell: flags() plus the repository kill switch,
// which the flat frame no longer draws a banner for (D3704). A run of a killed
// repository says so on its own row.
func plainFlags(r RunRow, warn string) string {
	f := flags(r, warn)
	if !r.RepoKilled {
		return f
	}
	if f == "" {
		return "killed"
	}
	return "killed, " + f
}

// PlainOptions tune RenderPlain.
type PlainOptions struct {
	// ASCII replaces the warning sign and the middle dot with "!" and "|".
	ASCII bool
	// Repo, when set, is the repository name the view was narrowed to (the
	// project line then still shows the whole project).
	Repo string
	// PRNote is a one-line reason the ready list's pull request states could
	// not be read from the operator's gh; it is printed once, under the ready
	// section, and never carries the gh output itself.
	PRNote string
}

// RenderPlain writes v as one readable text frame: lines of words and
// numbers, no escape sequences and no cursor movement, so it is the same in a
// pipe, a log and a terminal. Meaning is in words (KILLED, SILENT, LOST, OVER,
// FAST, NOTIONAL), never in colour. Every string of v is already safe
// (Build sanitised it); nothing here adds a control character but newlines.
//
// Every run it names is named by its short form (tableOf), the same ending the
// interactive table shows, so the text frame says a run the way every other
// surface does (spec.md §1). The ending is a name to read, not one to look a
// run up by: `logs`, `diagnose` and `artifacts get` resolve an ending through
// resolveRun but take a whole id too, so the whole id stays `--json`'s, and
// `runs ls` names each row by its ending beside the repository in its own
// column.
//
// ready is ReadyRowsOf the view before the finished-run filter hid anything
// (design generic-tool §10.1): a ready PR stays listed past --keep and
// --keep-count, which bound how much history the rest of the frame shows,
// not what still needs a look. The caller resolves it, since by the time
// RenderPlain runs, v may already be filtered and the run's own block gone.
// The caller also hands it through PRState first, so a pull request the gh of
// the operator's machine says is merged or closed is not listed here at all.
func RenderPlain(w io.Writer, project string, v View, ready []ReadyRow, o PlainOptions) error {
	warn, sep := "⚠", " · "
	if o.ASCII {
		warn, sep = "!", " | "
	}
	var b strings.Builder
	if l := v.Orchestrator; l != nil {
		for _, s := range l.Lines(o.ASCII) {
			fmt.Fprintln(&b, s)
		}
	}
	fmt.Fprintf(&b, "project %s%smode %s%sday %s%s%s\n", project, sep, v.Mode, sep, dashIfEmpty(v.Day), sep, ConnText(v.Conn, warn))
	if v.Conn.Kind != ConnLive && v.Conn.Kind != ConnPolling && v.Conn.Age > 0 {
		fmt.Fprintf(&b, "%s the figures below are the last ones received, %s ago\n", warn, durText(v.Conn.Age))
	}
	if v.QueuedNote != "" {
		fmt.Fprintf(&b, "%s %s\n", warn, v.QueuedNote)
	}

	p := v.Project
	fmt.Fprintf(&b, "total  %s%s%s%s\n", barText(p.Bar, p.Counted, warn), sep, spendText(p.Spent, p.Notional), burnSuffix(p.Burn, sep, warn))
	fmt.Fprintf(&b, "       %d runs%s%.1f run-hours\n", p.Runs, sep, p.RunHours)
	if p.Kill.On {
		fmt.Fprintf(&b, "       %s\n", killText(p.Kill, warn, "PROJECT KILLED"))
	}
	for _, l := range v.HoldLines() {
		fmt.Fprintf(&b, "       %s\n", l)
	}
	if o.Repo != "" {
		fmt.Fprintf(&b, "(narrowed to repository %s)\n", o.Repo)
	}

	table := tableOf(v)
	names := repoNames(v)
	// One table for every running run, whatever repository it is in (D3704):
	// the repository is a column, not a heading, and no per-repository meter
	// or kill banner is drawn -- the budget figures are the project line's and
	// `budget show`'s. The RUN cell keeps the frame's own ending (tableOf), so
	// a collision still widens it across every row the frame prints.
	if runs := v.Runs(); len(runs) > 0 {
		b.WriteString("\n")
		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  RUN\tREPOS\tTITLE\tSTAGE\tROUND\tAGE\tSPENT\tBY\tFLAGS")
		for _, run := range runs {
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", table.ending(run.Slug, run.Run), reposCell(run, names[run.Slug]), run.Title, run.Stage, run.Round, ageText(run), runSpend(run), launcherText(run), plainFlags(run, warn))
		}
		tw.Flush()
	}
	// The finished runs, one table too, newest first, with the same REPOS
	// column so a row still names its repository without a heading. The RESUME
	// column is the frame's, not a repository's: the whole table shows it when
	// any row suspended itself (the conditional-column rule `runs ls` uses).
	if finished := finishedRuns(v); len(finished) > 0 {
		b.WriteString("\n")
		showResume := slices.ContainsFunc(finished, func(f RunRow) bool { return f.Paused })
		ftw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		if showResume {
			fmt.Fprintln(ftw, "  FINISHED\tREPOS\tOUTCOME\tRESUME\tAGE\tBY\tPR")
		} else {
			fmt.Fprintln(ftw, "  FINISHED\tREPOS\tOUTCOME\tAGE\tBY\tPR")
		}
		for _, f := range finished {
			if showResume {
				fmt.Fprintf(ftw, "  %s\t%s\t%s\t%s\t%s\t%s\t%s\n", table.ending(f.Slug, f.Run), reposCell(f, names[f.Slug]), finishedOutcomeText(f), pauseCell(f), ageText(f), launcherText(f), dashIfEmpty(f.PRURL))
				continue
			}
			fmt.Fprintf(ftw, "  %s\t%s\t%s\t%s\t%s\t%s\n", table.ending(f.Slug, f.Run), reposCell(f, names[f.Slug]), finishedOutcomeText(f), ageText(f), launcherText(f), dashIfEmpty(f.PRURL))
		}
		ftw.Flush()
		for _, f := range finished {
			if l := overdueLine(f, v.Now, v.Holds.ForKey(f.Slug).ClearSince(v.Now), table.ending(f.Slug, f.Run), warn); l != "" {
				b.WriteString(l + "\n")
			}
		}
	}
	if len(v.Repos) == 0 {
		b.WriteString("\nno repository has spend, runs or a kill switch today\n")
	}
	// The drift is the project's, not a repository's -- one line per model,
	// over every repository that served it -- so it is drawn after the
	// repository blocks rather than inside one of them.
	if len(v.Drift) > 0 {
		b.WriteString("\n")
		for _, d := range v.Drift {
			fmt.Fprintf(&b, "%s %s\n", warn, driftText(d))
		}
	}
	if len(ready) > 0 {
		fmt.Fprintf(&b, "\nReady for your review (%d)\n", len(ready))
		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		for _, item := range ready {
			fmt.Fprintf(tw, "  %s\t#%d\t%s\t%s\n", item.Repo, item.Run.PRNumber, dashIfEmpty(item.Run.PRURL), dash(item.Run.Title))
		}
		tw.Flush()
	}
	if o.PRNote != "" {
		fmt.Fprintf(&b, "%s\n", o.PRNote)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// driftText is one drift line: the model, what the provider reported and the
// band it left. The window and the fact that the band covers the calls that
// carried a report are said, because a reader who sees only this line has the
// counters nowhere else (D2650), and the end named is the one the report left,
// which is what Factor is a multiple of.
func driftText(d Drift) string {
	end := "cheapest end"
	if d.High {
		end = "dearest end"
	}
	return fmt.Sprintf("drift: %s reported %s, %.2fx the %s of the table's band %s-%s over its reported calls (today and yesterday)",
		d.Model, USD(d.Rep), d.Factor(), end, USD(d.TLo), USD(d.THi))
}

// finishedOutcomeText is a finished run's status for the plain table: its
// status word, plus the outcome when it is ready, a draft that passed
// review, or an artifact run (whose deliverable is in the runs bucket and
// which opens no pull request, so its bare stage word would mislead)
// (design generic-tool §10.1, artifact-runs.md §3).
func finishedOutcomeText(f RunRow) string {
	word := strings.ToUpper(f.Stage)
	switch f.Outcome {
	case "ready":
		word = "READY FOR REVIEW"
	case "draft":
		word += ", passed review"
	case "artifacts":
		word = "ARTIFACTS, NO PR"
	}
	return word
}

// pauseCell is a finished row's RESUME cell: the instant its resume is due at
// and the run that resumed it, in the words the interactive screen uses for the
// same two facts. Either may be missing — the instant is the credentials
// service's node for the pause and the resumer is another run's task — and what
// is missing is not said, so a pause nothing recorded reads as the dash every
// unrecorded cell reads as (the row's own OUTCOME still says PAUSED, which is
// the run's record, the one thing a paused row always has).
func pauseCell(f RunRow) string {
	if !f.Paused {
		return "-"
	}
	var parts []string
	if f.ResumeAt > 0 {
		parts = append(parts, stampText(f.ResumeAt))
	}
	if f.ResumedBy != "" {
		parts = append(parts, "by "+task.ShortRun(f.ResumedBy))
	}
	return dashIfEmpty(strings.Join(parts, " "))
}

// ConnText is the connection as the header says it. warn is the warning
// sign ("⚠" or "!").
func ConnText(c Connection, warn string) string {
	switch c.Kind {
	case ConnStale:
		return fmt.Sprintf("%s live data stale (%s)", warn, durText(c.Age))
	case ConnOffline:
		return fmt.Sprintf("%s OFFLINE (reconnecting, %s)", warn, c.Reason)
	case ConnRefused:
		return warn + " access refused: you need the Viewer role"
	case ConnPolling:
		return "polling"
	}
	return "live"
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// launcherText is a row's BY cell: who started the run, in the short form a
// column has room for (the part before the @ of an address, the whole value for
// anything else — a service account name, a CI runner), or "-" for a run whose
// launch.json recorded no launcher. Several people start runs on one project at
// once, so the column is always there, and the dash is a fact ("not recorded"),
// never a placeholder for one.
//
// run.LaunchedBy is already sanitised (safetext.Field, in the row's own
// builder and again in MergeFacts) and already capped at safetext.FieldMax, so
// shortening it here cannot unsanitise it: LauncherShort only drops the domain
// of an address.
func launcherText(run RunRow) string {
	by := runview.LauncherShort(run.LaunchedBy)
	if r := []rune(by); len(r) > launcherCellRunes {
		by = string(r[:launcherCellRunes]) + "…"
	}
	return dashIfEmpty(by)
}

// launcherCellRunes bounds the BY cell, as fugaro runs ls bounds its own
// (maxNameCellRunes): the sanitiser's cap is far wider than a column.
const launcherCellRunes = 64

// USD is an amount for people: cents, or four places below a cent.
func USD(m budget.Micros) string {
	if m > 0 && m < 10_000 {
		return fmt.Sprintf("$%.4f", m.USD())
	}
	return fmt.Sprintf("$%.2f", m.USD())
}

// warnPercent is budget.WarnShare as the percentage a Bar carries. Every
// surface that prints a cap reads it: the colour (render.go's pctColour) and
// the warning marker both frames write.
const warnPercent = budget.WarnShare * 100

// capWarn is the warning marker a cap figure carries at or past warnPercent.
// The interactive screen and the plain frames both write it, since neither
// colour nor the colour-capable screen is always there; the rounded figure is
// not the test — 79.9% draws "(80%)" and no mark.
func capWarn(pct float64, warn string) string {
	if pct >= warnPercent {
		return " " + warn
	}
	return ""
}

func barText(b Bar, counted budget.Micros, warn string) string {
	if !b.Has {
		return "counted " + USD(counted) + ", no cap"
	}
	return fmt.Sprintf("counted %s of %s (%.0f%%%s)", USD(b.Used), USD(b.Cap), b.Percent, capWarn(b.Percent, warn))
}

func spendText(spent, notional budget.Micros) string {
	s := "spent " + USD(spent)
	if notional > 0 {
		s += " + " + USD(notional) + " NOTIONAL (subscription, not capped)"
	}
	return s
}

func burnSuffix(b Burn, sep, warn string) string {
	if !b.Known {
		return sep + "burn ..."
	}
	s := fmt.Sprintf("%sburn %s/min", sep, USD(b.PerMin))
	if b.Fast {
		s += " " + warn + " FAST"
	}
	return s
}

func killText(k KillState, warn, what string) string {
	at := "-"
	if !k.At.IsZero() {
		at = k.At.UTC().Format("2006-01-02 15:04Z")
	}
	if k.Unreadable {
		return fmt.Sprintf("%s %s %s", warn, what, k.Reason)
	}
	return fmt.Sprintf("%s %s by %s at %s %q", warn, what, dashIfEmpty(k.By), at, k.Reason)
}

func durText(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

func ageText(r RunRow) string {
	if !r.HasAge {
		return "-"
	}
	return durText(r.Age)
}

func runSpend(r RunRow) string {
	if !r.HasSpent {
		return "-"
	}
	if r.Notional {
		return USD(r.Spent) + " NOTIONAL"
	}
	return USD(r.Spent)
}

func flags(r RunRow, warn string) string {
	// Keyed on the reason, not on Failed: a finished row is a failure too
	// (Finished, below), and the flag says why this run did not start, not
	// that something failed.
	if r.Reason != "" {
		return r.Reason
	}
	if r.Queued {
		if r.Stuck {
			return fmt.Sprintf("%s not started after %d min", warn, int(r.Age/time.Minute))
		}
		return "QUEUED"
	}
	var f []string
	// Waiting leads: it is the reason the run is doing no work at all, and
	// the one flag that says when it will (D152's "waiting, expected resume
	// time").
	if r.Waiting {
		f = append(f, waitingText(r))
	}
	switch r.Health {
	case HealthSilent:
		f = append(f, "SILENT")
	case HealthLost:
		f = append(f, "LOST (sweeper pending)")
	}
	switch r.Deadline {
	case DeadlineNear:
		f = append(f, warn+" near deadline")
	case DeadlineOver:
		f = append(f, "OVER deadline")
	}
	if r.Halted != "" {
		f = append(f, "halted: "+r.Halted)
	}
	return strings.Join(f, ", ")
}
