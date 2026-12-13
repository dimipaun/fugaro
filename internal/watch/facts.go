package watch

import (
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

// What a run's launch.json says about it: the job it executes on, the identity
// that job's name carries (plan task 3.5 step 2, design §4.1), and who started
// it.
//
// Under the project-centric model the job a run is in is no longer one
// repository's: it is the shared job of a (profile, provider, account), whose
// name (gcp.ProjectJobName) does not spell any of the three back out. A reader
// gets them by *computing* the name of every (profile, provider, account) the
// project's published policy defines and matching (R2-5) — never by parsing
// the name — and that computation is internal/cli's, which holds the policy
// read; this package only carries the answer to the renderers.

// RunKey identifies one row: the wire slug key of its repository (as the
// view's blocks hold it) and the run id.
type RunKey struct {
	Slug, Run string
}

// RunKeyOf is the key a row of (slug, run) is looked up under, normalised
// exactly as the rows are (the wire slug key, and the run id cleaned like
// every other string that reaches the view), so a reader that reads the
// bucket never has to reproduce either rule.
func RunKeyOf(slug, run string) RunKey {
	return RunKey{Slug: budget.Key(slug), Run: clean(run)}
}

// JobRef is what is known about the Cloud Run job a run is in: the job's own
// name, and the (profile, provider, account) it was computed from.
//
// Job alone is the common case for a run the reader could place but whose name
// is not a project job's — a per-repository job (design §4.4: every baked
// workflow, and every repository of a project that has not migrated), or a
// project job of a policy that has since changed. The three are then empty,
// which is what the JSON's absent fields say.
type JobRef struct {
	Job      string
	Profile  string
	Provider string
	Account  string
}

// RunFacts is what a run's own records say about it that its row cannot carry
// by itself: the job it is in (JobRef, plan task 3.5 step 2), who started it,
// the engine it ran under, and the paused run it was launched to resume
// (Resumes).
//
// The job and the launcher travel together because they come from the same
// read; the engine comes from the run's record, which the same scan reads for
// every run it lists — live ones included. All of them are stamped onto the
// rows a frame draws by MergeFacts. None is in the RTDB registry entry a live
// row is built from: nothing writes a job there, and a launcher-writable field
// would not be trustworthy if something did. Resumes comes from the same scan
// and the run's task rather than its launch.json, and PausesOf is what reads
// it.
type RunFacts struct {
	JobRef
	// LaunchedBy is who started the run, as launch.json recorded it at launch:
	// a person's address, or the identity an automated launch runs as (a
	// service account, a CI runner). "" when the reader has no launch.json for
	// the run, or the one it has recorded no launcher (a backfilled launch, a
	// local run with no execution, or the synthetic launch `fugaro logs`
	// builds) — never a value this package invents.
	//
	// UNTRUSTED display text, like everything else a launcher writes: it is
	// sanitised here and shown, and nothing decides anything by it
	// (runview.Row.LaunchedBy, and the guard test beside it). It is sanitised
	// with safetext.Field rather than this package's clean because the same
	// value goes into watch --json beside fugaro runs ls --json's, which
	// sanitises it with Field (runview.Join): one launch.json must read the
	// same in both documents, cap included.
	LaunchedBy string
	// PlanTask is the plan task the run's launch.json recorded (task.Spec's
	// PlanTask, at fugaro run --plan-task): the display-only join hint the
	// console matches a run to a node of a plan's graph by (console
	// dependency graph plan, decision GD5). "" when the reader has no
	// launch.json for the run, or the one it has recorded none — never a
	// value this package invents.
	//
	// UNTRUSTED display text a launcher wrote, dropped by MergeFacts unless
	// it passes task.PlanTaskProblem and sanitised like the launcher beside
	// it (safetext.Field), exactly as runview.Join does, so one launch.json
	// reads the same in watch --json and fugaro runs ls --json; never an
	// authority: nothing decides anything by it.
	PlanTask string
	// Engine is the engine the run ran under, its name alone (docs/engines,
	// D4126): the run's own record (runstore.Record.Engine, plan task B3),
	// which is the value fugaro runs ls --json prints as runview.Row.Engine and
	// the name the console's Live table draws. A live row is built from the
	// registry entry, which carries no engine, so the record the same scan
	// already reads is where it comes from. "" when the reader has no record
	// for the run, or the record carries no engine — a run that resolved none,
	// which is every project with no catalog, and every record written before
	// the field existed — never a value this package invents.
	//
	// Sanitised by MergeFacts like the launcher beside it; never an authority:
	// nothing decides anything by it.
	Engine string
	// Resumes is the paused run this run was launched to resume (task.Spec's
	// Resumes, at the orchestrator's own launch): the run's task names it, so
	// it is not in the launch.json the two facts above come from and it is
	// read from the task the scan already has. It is what makes the paused
	// run's row say which run resumed it (PausesOf, contract-pause): the
	// contract keeps the resumer off the pause's node, so the chain is where a
	// reader finds it, and this is the chain read. "" for every run that
	// resumed nothing, which is nearly all of them.
	//
	// MergeFacts does not stamp it: it names another run, not this row, and
	// PausesOf is what turns it into the paused run's own ResumedBy.
	Resumes string
}

// Facts is the RunFacts of each run a scan saw, by the run's key.
type Facts map[RunKey]RunFacts

// MergeFacts stamps facts onto v's rows: the live runs of each repository block
// and the finished rows beside them. A run the map does not name is left
// exactly as it was, so a reader that could not place a run — no launch.json,
// a scan that has not run yet, a project with no published policy — degrades
// to the row it would have shown without this.
//
// It is applied to the view rather than to the queued and finished rows alone
// because a *live* run's facts are in the same place theirs are: the bucket's
// launch.json is the only record of either, and the scan reads it for every run
// it lists — live ones included.
func MergeFacts(v View, facts Facts) View {
	if len(facts) == 0 {
		return v
	}
	for i := range v.Repos {
		b := &v.Repos[i]
		for _, rows := range [][]RunRow{b.Runs, b.Finished} {
			for j := range rows {
				f, ok := facts[RunKey{Slug: b.Slug, Run: rows[j].Run}]
				if !ok {
					continue
				}
				rows[j].Job, rows[j].Profile = clean(f.Job), clean(f.Profile)
				rows[j].Provider, rows[j].Account = clean(f.Provider), clean(f.Account)
				rows[j].LaunchedBy = safetext.Field(f.LaunchedBy)
				rows[j].Engine = clean(f.Engine)
				rows[j].PlanTask = ""
				if task.PlanTaskProblem(f.PlanTask) == "" {
					rows[j].PlanTask = safetext.Field(f.PlanTask)
				}
			}
		}
	}
	return v
}
