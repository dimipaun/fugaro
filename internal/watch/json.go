package watch

import (
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// The JSON shapes of fugaro watch --json: one document per state change.
// Dollars are floats in USD, as in fugaro budget show --json.

type JSONKill struct {
	By     string `json:"by,omitempty"`
	At     string `json:"at,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type JSONBurn struct {
	Known     bool    `json:"known"`
	USDPerMin float64 `json:"usd_per_min"`
	FastAlert bool    `json:"fast"`
}

type JSONConn struct {
	State      string  `json:"state"` // live, stale, offline, refused or polling
	Reason     string  `json:"reason,omitempty"`
	AgeSeconds float64 `json:"age_seconds"`
}

type JSONTotal struct {
	CountedUSD  float64 `json:"counted_usd"`
	SpentUSD    float64 `json:"spent_usd"`
	NotionalUSD float64 `json:"notional_usd"` // subscription list price: never billed, never capped
	// LeasedUSD is counted minus spent, never negative: the money open leases
	// hold and have not yet spent. It is always present, 0 when nothing is
	// leased, and it is *leased, not yet spent* rather than "live leases" --
	// the sweeper never releases (internal/budget/sweep.go), so a crashed
	// run's lease stays in the figure for the rest of the (UTC) day.
	LeasedUSD   float64  `json:"leased_usd"`
	DailyCapUSD *float64 `json:"daily_cap_usd"`
	Percent     *float64 `json:"percent"`
	// MaxParallel is the concurrent-run cap a launch is checked against
	// (checkMaxParallel, internal/cli/run.go): the selected config's
	// max_parallel as the config repos resolved it, which is a figure no budget
	// node holds -- WatchDeps.emit sets it, not BuildJSON. The engine's own
	// default (20) is part of that resolution: localcfg hands it to a file that
	// names none, and it is reported here because 20 is then what the launcher
	// compares against. Null means unknown -- the shape for a writer with no
	// config to read, never a cap this package invented.
	MaxParallel *int      `json:"max_parallel"`
	Burn        JSONBurn  `json:"burn"`
	Kill        *JSONKill `json:"kill"`
	Runs        int       `json:"runs"`
	RunHours    float64   `json:"run_hours"`
	// Hold is absent, never null, when new runs are not on hold.
	Hold *budget.HoldJSON `json:"hold,omitempty"`
}

type JSONRepo struct {
	Slug        string    `json:"slug"`
	Repo        string    `json:"repo"`
	CountedUSD  float64   `json:"counted_usd"`
	SpentUSD    float64   `json:"spent_usd"`
	NotionalUSD float64   `json:"notional_usd"`
	LeasedUSD   float64   `json:"leased_usd"` // counted - spent, floored at 0: see JSONTotal
	DailyCapUSD *float64  `json:"daily_cap_usd"`
	Percent     *float64  `json:"percent"`
	Burn        JSONBurn  `json:"burn"`
	Kill        *JSONKill `json:"kill"`
	// Hold is the repository's own; the project's is in JSONTotal.
	Hold *budget.HoldJSON `json:"hold,omitempty"`
}

type JSONRun struct {
	Run  string `json:"run"`
	Slug string `json:"slug"`
	Repo string `json:"repo"`
	// AllRepos is every repository the run touches (`all_repos`, D3705,
	// C-REPOS): the one it writes (Repo) first, then its read-only context
	// repositories, in the task's own order, exactly the list RunRow.AllRepos
	// holds. It is the row's field, not a repository block's: the flat tables
	// shorten it (ShortRepos) and a screen puts the full list on hover, and a
	// reader that has only an older document reads Repo's one name instead.
	// JSONFinished carries it too, so a reader that follows a run out of runs[]
	// into finished[] keeps the row's repositories.
	AllRepos []string `json:"all_repos,omitempty"`
	Title    string   `json:"title"`
	Stage    string   `json:"stage"`
	Round    string   `json:"round"`
	Verify   string   `json:"verify"`
	Models   string   `json:"models"`
	Recipe   string   `json:"recipe,omitempty"`
	// Auth is the run's auth member, always the mark "-": the member stays
	// required with its D3070 meaning while the auth mode is retired, so a
	// release-behind console still decodes the document (D3763). Notional,
	// below, is the one fact an older entry's `auth` still states.
	Auth string `json:"auth"`
	// Mode is the rigor mode the run resolved and From is the layer that won
	// it (runstore.RigorRecord's Mode and From, which the run writes into its
	// registry entry and this document reads back from there; rigor-modes plan
	// T1.7). Always present, "-" when the entry carries neither, exactly as
	// Stage and Verify are: every live run has a mode, so an absent one is a
	// run whose rules predate the two children rather than a row with nothing to say.
	// The mode is the run's own — the project's observe/enforce switch is this
	// document's top-level `mode`, which is a different thing.
	Mode string `json:"mode"`
	From string `json:"from"`
	// Source is what the run's running stage goes out on, as the routing table
	// answered it: the kind of the source that served the stage and, when the
	// kind names one, its name after a colon (`pool:team`, `anthropic`)
	// (model-credentials-routing CS9, D3070). Always present, "-" when the
	// registry entry carries none, exactly as Stage, Verify and Mode are: a run
	// the project's table does not serve, or one whose rules predate the member
	// and whose entry goes without it, is a row with nothing recorded rather
	// than a member a reader has to decide the absence of.
	//
	// The entry's own `fallback` flag is deliberately not carried here: the
	// contract fixes this member and no other (contract-table.md), and the flag
	// qualifies the source on the row a person is looking at (RunRow.Fallback,
	// the expanded detail) rather than being a second fact of its own. A reader
	// that needs it for a live row is the console's Live screen, and it reads
	// the source this member carries.
	Source string `json:"source"`
	// Engine is the engine the run ran under, its name alone (docs/engines,
	// D4126; runstore.Record.Engine, plan task B3, through watch.MergeFacts):
	// the live half of the record's own `engine`, which `fugaro runs ls --json`
	// prints from `runview.Row`. Absent rather than "-" when there is none — a
	// run that resolved no engine, and one the reader has no record for —
	// because the console's engine column is blank then, not marked: the mark
	// would read as an engine called "-". A name a launcher wrote, so a reader
	// classifies it as text and never as an instruction.
	Engine   string   `json:"engine,omitempty"`
	Notional bool     `json:"notional"` // SpentUSD is a subscription's list price
	SpentUSD *float64 `json:"spent_usd"`
	AgeSecs  *float64 `json:"age_seconds"`
	Health   string   `json:"health"`   // ok, silent or lost
	Deadline string   `json:"deadline"` // ok, near or over
	Halted   string   `json:"halted,omitempty"`
	// Queued marks a run known only from the runs bucket: launched (or about
	// to be) but with no registry entry yet. Stuck means it has gone
	// QueuedStuckAfter without one showing up. Workflow and RequestedBy are
	// from task.json, when a queued run's; a live run leaves them "".
	Queued      bool   `json:"queued,omitempty"`
	Stuck       bool   `json:"stuck,omitempty"`
	Workflow    string `json:"workflow,omitempty"`
	RequestedBy string `json:"requested_by,omitempty"`
	// Failed says the queued row's run died before its runner wrote anything
	// -- the launch runview has given up on -- and Reason is the verdict that
	// says so ("ended before it started", the value `runs ls --json` prints
	// as `reason`). The two are set together and only on a queued row: a live
	// row is a registry entry that exists, so it is no failure of this
	// reader's, and `queued` keeps exactly the meaning it had for it -- a run
	// the runs bucket alone knows. A reader that counts running agents by
	// `queued == false` must read `failed` too.
	Failed bool   `json:"failed,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Job is the Cloud Run job this run is in, absent for a run whose
	// launch.json the reader does not have. It is launch.json's, which
	// launchers and shared-job runs can write: display text, never an
	// authority. Runs are one flat list (D3704): a row's repository is its own
	// Repo and AllRepos, never its position here.
	Job string `json:"job,omitempty"`
	// LaunchedBy is who started the run, as the run's own launch.json recorded
	// it at launch: a person's address, or the identity an automated launch
	// runs as (a service account, a CI runner). It is the full recorded
	// identity, where the text views show the short form a column has room for
	// (runview.LauncherShort). Absent when the record has none — one whose
	// launch.json the reader does not have, or a launch built without a
	// launcher (the recovery backfill, a local run with no execution, or the
	// synthetic launch `fugaro logs` builds) — never a value this package
	// invents.
	//
	// UNTRUSTED display text a launcher wrote: sanitised with safetext.Field
	// like every other bucket-derived string here, and never an authority — no
	// policy, admission or budget rule reads it.
	LaunchedBy string `json:"launched_by,omitempty"`
	// PlanTask is the plan task the run's launch.json recorded (task.Spec's
	// PlanTask, at fugaro run --plan-task): the display-only join hint the
	// console matches a run to a node of a plan's graph by (console
	// dependency graph plan, decision GD5). It is the same value runs ls
	// --json carries, sanitised the same way (RunFacts), and absent when the
	// launch record has none — never a value this package invents, and never
	// an identifier anything acts on.
	PlanTask string `json:"plan_task,omitempty"`
	// PRNumber is the pull request number the run has recorded, once it has
	// one: a draft PR opens early in a run (design generic-tool G24), so a
	// live row carries the number long before the run finishes, and the
	// console's graph screen shows it without waiting for a `plan status`
	// refresh (console dependency graph plan, task GV2.5). It is the number
	// the run's own record holds — runview.Row.RecordPR, the value `runs ls
	// --json` prints as record_pr — read from the registry entry's prUrl,
	// which the run writes from that same record, with this package's own
	// anchored GitHub pattern (internal/watch/prstate.go) rather than by a
	// second parse of the URL's text.
	//
	// Absent when the run has recorded no pull request — never 0, which no
	// repository numbering from 1 ever issues. Display-only, like the row's
	// other hints: no policy, admission or budget rule reads it, and a reader
	// builds no link from it (design §5.1 rule 2).
	PRNumber int `json:"pr_number,omitempty"`
	// Credential is the name — never the value — of the credential the run's
	// cascade is currently using (budget.AgentEntry.Credential, written by the
	// run itself under C1.3's rules; the credentials service chooses it). It is
	// a name a run wrote, sanitised like every other database-derived string
	// here, and absent when the run has not reported one — which is "not
	// recorded", never "no credential".
	Credential string `json:"credential,omitempty"`
	// WaitingUntil is when a run waiting for a credential expects to resume,
	// in RFC 3339 UTC, as the document spells every instant (`now`, a kill's
	// `at`). It is derived from budget.AgentEntry.WaitingUntil (epoch ms,
	// D152's "waiting, expected resume time") and is present only while the
	// run is still waiting: presence is the state, so a reader that sees the
	// field knows the run is held up rather than spending, and one that wants
	// a countdown compares it with `now`.
	WaitingUntil string `json:"waiting_until,omitempty"`
}

// JSONDrift is one model whose reported cost left the price table's band over
// the window this document's counters cover -- today and yesterday, UTC (R6;
// D2649, D2650, F30): the reported cost against the band's two ends, both of
// them over the calls that carried a report and neither carrying the route
// fee. Above means the report is above `table_hi_usd`, below that it is below
// `table_lo_usd`, and `factor` is the report over the end it left.
type JSONDrift struct {
	Model       string  `json:"model"`
	ReportedUSD float64 `json:"reported_usd"`
	TableLoUSD  float64 `json:"table_lo_usd"`
	TableHiUSD  float64 `json:"table_hi_usd"`
	Factor      float64 `json:"factor"`
	Direction   string  `json:"direction"` // above or below
}

// JSONFinished is a finished run (design generic-tool §10.1 and §10.3): a
// result.json already exists, so it is read from the runs bucket, not RTDB.
type JSONFinished struct {
	Run  string `json:"run"`
	Slug string `json:"slug"`
	Repo string `json:"repo"`
	// AllRepos is the run's repositories as JSONRun.AllRepos holds them (F14,
	// D3705): the written Repo first, then the read-only context repositories.
	// A finished row is a run's row, so a reader that follows a run out of
	// runs[] into finished[]/ready[] keeps the row's repositories.
	AllRepos []string `json:"all_repos,omitempty"`
	Title    string   `json:"title"`
	Status   string   `json:"status"` // the runstore status: succeeded, failed, halted, cancelled, infra_error
	Outcome  string   `json:"outcome"`
	// Recipe is the recipe the run launched under (F14): the record's own, else
	// the task's, the same value JSONRun.Recipe holds and absent when the launch
	// recorded none. It is here so a recipe filter covers finished rows too
	// (D3706), and it is the mirror of the live-only keys credential and
	// waiting_until being absent here.
	Recipe   string  `json:"recipe,omitempty"`
	Failed   bool    `json:"failed"`
	PRURL    string  `json:"pr_url,omitempty"`
	PRNumber int     `json:"pr_number,omitempty"`
	AgeSecs  float64 `json:"age_seconds"`
	// Job, as in JSONRun: a finished run's row is a run's row too, and a
	// reader that follows a run from runs[] into finished[] must not lose the
	// job it ran on.
	Job string `json:"job,omitempty"`
	// LaunchedBy is who started the run, as in JSONRun: a reader that follows a
	// run into finished[] must not lose who launched it either. Absent when the
	// launch record has none.
	LaunchedBy string `json:"launched_by,omitempty"`
	// PlanTask is the plan task the run's launch.json recorded, as in
	// JSONRun: a reader that follows a run into finished[] must not lose the
	// node it was joined to either. Absent when the launch record has none.
	PlanTask string `json:"plan_task,omitempty"`
	// ResumeAt and ResumedBy are a paused run's own two facts (contract-pause,
	// R15): the instant its resume is due at, in RFC 3339 UTC as this document
	// spells every instant, and the run that resumed it.
	//
	// Both are `JSONFinished`'s and not `JSONRun`'s, which is the asymmetry
	// `credential` and `waiting_until` carry on the other side: a run that
	// suspended itself is over — its registry entry is gone, so it is read from
	// the runs bucket like every other finished row — and a run still going is
	// not paused. So a reader that follows a run out of runs[] into finished[]
	// gains the two there and loses them nowhere.
	//
	// Each is absent rather than empty when the reader had nothing to fill it
	// from, and the two are absent independently: the instant comes from the
	// credentials service's own node for the pause (which a project whose rules
	// or service are older may not have) and the resumer from another run's
	// task, so a pause still standing has the instant alone and a node this
	// reader could not read leaves the resumer alone. `status: "paused"` is what
	// says the run suspended itself, and it is present either way: the run's own
	// record is the one thing a paused row always has.
	ResumeAt  string `json:"resume_at,omitempty"`
	ResumedBy string `json:"resumed_by,omitempty"`
	// PauseReason is the pause's own word for why it exists, absent for every
	// pause a refused credential ended and for a reader that had no node
	// (JSONFinished's ResumeAt above states the degradation).
	PauseReason string `json:"pause_reason,omitempty"`
}

// JSONOrchestrator is the orchestrator line of the document.
type JSONOrchestrator struct {
	State    string                    `json:"state"` // healthy, degraded or down
	Detail   string                    `json:"detail"`
	Breakers []JSONOrchestratorBreaker `json:"breakers,omitempty"`
	Active   int                       `json:"active"`
	Landing  int                       `json:"landing"`
	// NeedsPerson is the daemon's own count; Items lists them and the blocked.
	NeedsPerson int                    `json:"needs_person"`
	Items       []JSONOrchestratorItem `json:"items,omitempty"`
	// Waiting is the held and the overdue items, and those with no next move yet.
	Waiting []JSONOrchestratorWaiting `json:"waiting,omitempty"`
}

// JSONOrchestratorWaiting is one item that waits. Held work is not overdue.
type JSONOrchestratorWaiting struct {
	ID      string `json:"id"`
	State   string `json:"state"` // ready, starting, running or review
	HeldBy  string `json:"held_by,omitempty"`
	Overdue bool   `json:"overdue,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Since   string `json:"since,omitempty"`
}

// JSONOrchestratorBreaker is one breaker that is not closed.
type JSONOrchestratorBreaker struct {
	Dependency string `json:"dependency"`
	State      string `json:"state"`
	// Kind is why it opened: infrastructure or rate-limit.
	Kind      string `json:"kind,omitempty"`
	OpenedAt  string `json:"opened_at,omitempty"`
	RetryAt   string `json:"retry_at,omitempty"`
	LastError string `json:"last_error,omitempty"`
}

// JSONOrchestratorItem is one item that needs a person or is blocked.
type JSONOrchestratorItem struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"` // needs_person or blocked
	Reason string `json:"reason,omitempty"`
	Action string `json:"action,omitempty"`
}

// JSON is the line as `watch --json` and `orchestrator health --json` carry it;
// nil for a nil line.
func (l *OrchestratorLine) JSON() *JSONOrchestrator { return jsonOrchestrator(l) }

func jsonOrchestrator(l *OrchestratorLine) *JSONOrchestrator {
	if l == nil {
		return nil
	}
	stamp := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}
	j := &JSONOrchestrator{State: l.State, Detail: l.Detail,
		Active: l.Counts.Active, Landing: l.Counts.Landing, NeedsPerson: l.Counts.NeedsPerson}
	for _, b := range l.Breakers {
		j.Breakers = append(j.Breakers, JSONOrchestratorBreaker{Dependency: b.Dependency, State: b.State, Kind: b.Kind,
			OpenedAt: stamp(b.OpenedAt), RetryAt: stamp(b.RetryAt), LastError: b.LastError})
	}
	for _, it := range l.Items {
		kind := "needs_person"
		if it.Blocked {
			kind = "blocked"
		}
		j.Items = append(j.Items, JSONOrchestratorItem{ID: it.ID, Kind: kind, Reason: it.Reason, Action: it.Action})
	}
	for _, w := range l.Waiting {
		j.Waiting = append(j.Waiting, JSONOrchestratorWaiting{ID: w.ID, State: w.State, HeldBy: w.HeldBy, Overdue: w.Overdue, Reason: w.Reason, Since: stamp(w.Since)})
	}
	return j
}

// JSONDoc is one watch --json document.
type JSONDoc struct {
	// Orchestrator is absent when the project has none, or it could not be read.
	Orchestrator *JSONOrchestrator `json:"orchestrator,omitempty"`

	Project    string     `json:"project"`
	Mode       string     `json:"mode"`
	Day        string     `json:"day"`
	Now        string     `json:"now"`
	Connection JSONConn   `json:"connection"`
	Total      JSONTotal  `json:"total"`
	Repos      []JSONRepo `json:"repos"`
	Runs       []JSONRun  `json:"runs"`
	// Drift is the models whose reported cost has left the price table's band
	// (R6, View.Drift): one entry per model, ordered by model name. It is
	// absent rather than empty when nothing drifted, so a document the reader
	// has always decoded is unchanged by the field's arrival.
	Drift []JSONDrift `json:"drift,omitempty"`
	// Finished and Ready are unfiltered (design generic-tool §10.3): every
	// finished run, and the ones among them whose Outcome is "ready", are
	// listed regardless of age or count; --all, --keep and --keep-count only
	// bound the interactive and plain views.
	Finished []JSONFinished `json:"finished"`
	Ready    []JSONFinished `json:"ready"`
	// QueuedNote is a one-line, already-sanitised reason the runs bucket
	// could not be read for queued rows; absent when it was (or wasn't asked).
	QueuedNote string `json:"queued_note,omitempty"`
}

func jsonFinished(slug, repo string, r RunRow) JSONFinished {
	j := JSONFinished{Run: r.Run, Slug: slug, Repo: repo, AllRepos: rowRepos(r, repo), Title: r.Title, Status: r.Stage, Outcome: r.Outcome,
		Recipe: r.Recipe,
		Failed: r.Failed, PRURL: r.PRURL, PRNumber: r.PRNumber, AgeSecs: r.Age.Seconds(),
		Job:        r.Job,
		LaunchedBy: r.LaunchedBy, PlanTask: r.PlanTask, ResumedBy: r.ResumedBy, PauseReason: r.PauseReason}
	if r.ResumeAt > 0 {
		j.ResumeAt = time.UnixMilli(r.ResumeAt).UTC().Format(time.RFC3339)
	}
	return j
}

// LeasedUSD is the outstanding leased dollars: counted minus spent, floored at
// zero. A lease grant raises counted by the reserved amount and the gateway
// moves settled spend into spent (internal/budget/lease.go), so the difference
// is what open leases hold and have not yet spent. It is floored rather than
// trusted because counted below spent is a state no normal write makes, and a
// negative figure would read as a credit.
//
// Exported because both documents that carry the figure compute it from the
// two counters they already hold -- this file's JSONTotal/JSONRepo and `budget
// show --json`'s (internal/cli/budget.go) -- and one implementation is what
// keeps the two from disagreeing.
func LeasedUSD(counted, spent budget.Micros) float64 {
	return max(counted-spent, 0).USD()
}

func usdPtr(b Bar) (cap, pct *float64) {
	if !b.Has {
		return nil, nil
	}
	c, p := b.Cap.USD(), b.Percent
	return &c, &p
}

func jsonBurn(b Burn) JSONBurn {
	return JSONBurn{Known: b.Known, USDPerMin: b.PerMin.USD(), FastAlert: b.Fast}
}

func jsonKill(k KillState) *JSONKill {
	if !k.On {
		return nil
	}
	j := &JSONKill{By: k.By, Reason: k.Reason}
	if !k.At.IsZero() {
		j.At = k.At.UTC().Format(time.RFC3339)
	}
	return j
}

var connNames = [...]string{ConnLive: "live", ConnStale: "stale", ConnOffline: "offline", ConnRefused: "refused", ConnPolling: "polling"}

// BuildJSON is v as the --json document.
func BuildJSON(project string, v View) JSONDoc {
	d := JSONDoc{Project: project, Mode: v.Mode, Day: v.Day, Now: v.Now.UTC().Format(time.RFC3339),
		Connection: JSONConn{State: connNames[v.Conn.Kind], Reason: v.Conn.Reason, AgeSeconds: v.Conn.Age.Seconds()},
		Repos:      []JSONRepo{}, Runs: []JSONRun{}, Finished: []JSONFinished{}, Ready: []JSONFinished{}, QueuedNote: v.QueuedNote,
		Orchestrator: jsonOrchestrator(v.Orchestrator)}
	p := v.Project
	d.Total = JSONTotal{CountedUSD: p.Counted.USD(), SpentUSD: p.Spent.USD(), NotionalUSD: p.Notional.USD(),
		LeasedUSD: LeasedUSD(p.Counted, p.Spent),
		Burn:      jsonBurn(p.Burn), Kill: jsonKill(p.Kill), Runs: p.Runs, RunHours: p.RunHours,
		Hold: v.Holds.Global.JSON(v.Now)}
	d.Total.DailyCapUSD, d.Total.Percent = usdPtr(p.Bar)
	for _, r := range v.Repos {
		jr := JSONRepo{Slug: safetext.Strip(r.Slug), Repo: r.Name, CountedUSD: r.Counted.USD(), SpentUSD: r.Spent.USD(),
			NotionalUSD: r.Notional.USD(), LeasedUSD: LeasedUSD(r.Counted, r.Spent),
			Burn: jsonBurn(r.Burn), Kill: jsonKill(r.Kill), Hold: v.repoHold(r).JSON(v.Now)}
		jr.DailyCapUSD, jr.Percent = usdPtr(r.Bar)
		d.Repos = append(d.Repos, jr)
		for _, f := range r.Finished {
			d.Finished = append(d.Finished, jsonFinished(jr.Slug, r.Name, f))
		}
	}
	// One flat list for every running run, whatever repository it is in
	// (D3704): runs[] is View.Runs's own order, so `watch --json` lists runs
	// exactly as the plain and interactive views do and the console's Live tab
	// can draw the same order. A row's repository is its Repo and AllRepos,
	// never its block.
	names := repoNames(v)
	for _, run := range v.Runs() {
		repo := names[run.Slug]
		j := JSONRun{Run: run.Run, Slug: safetext.Strip(run.Slug), Repo: repo, AllRepos: rowRepos(run, repo),
			Title: run.Title, Stage: run.Stage, Round: run.Round,
			Verify: run.Verify, Models: run.Models, Recipe: run.Recipe, Auth: "-", Notional: run.Notional, Halted: run.Halted,
			Mode: run.Mode, From: run.From, Source: run.Source, Engine: run.Engine,
			Health:      [...]string{HealthOK: "ok", HealthSilent: "silent", HealthLost: "lost"}[run.Health],
			Deadline:    [...]string{DeadlineOK: "ok", DeadlineNear: "near", DeadlineOver: "over"}[run.Deadline],
			Queued:      run.Queued,
			Stuck:       run.Stuck,
			Workflow:    run.Workflow,
			RequestedBy: run.RequestedBy,
			Failed:      run.Failed,
			Reason:      run.Reason,
			Job:         run.Job,
			LaunchedBy:  run.LaunchedBy,
			PlanTask:    run.PlanTask,
			PRNumber:    run.PRNumber,
			Credential:  run.Credential}
		if run.Waiting {
			j.WaitingUntil = time.UnixMilli(run.WaitingUntil).UTC().Format(time.RFC3339)
		}
		if run.HasSpent {
			s := run.Spent.USD()
			j.SpentUSD = &s
		}
		if run.HasAge {
			a := run.Age.Seconds()
			j.AgeSecs = &a
		}
		d.Runs = append(d.Runs, j)
	}
	for _, dr := range v.Drift {
		d.Drift = append(d.Drift, JSONDrift{Model: dr.Model, ReportedUSD: dr.Rep.USD(),
			TableLoUSD: dr.TLo.USD(), TableHiUSD: dr.THi.USD(), Factor: dr.Factor(), Direction: dr.Direction()})
	}
	for _, item := range ReadyRowsOf(v) {
		d.Ready = append(d.Ready, jsonFinished(safetext.Strip(item.Run.Slug), item.Repo, item.Run))
	}
	return d
}

// FilterRepo narrows v to the repository whose wire slug key is key (the
// project line stays the whole project's).
func FilterRepo(v View, key string) View {
	var keep []RepoBlock
	for _, r := range v.Repos {
		if r.Slug == key {
			keep = append(keep, r)
		}
	}
	v.Repos = keep
	return v
}
