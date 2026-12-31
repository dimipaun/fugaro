package watch

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

// Thresholds (fixed, design §6.5; not configuration).
const (
	SilentAfter = 60 * time.Second
	LostAfter   = 180 * time.Second
	// NearDeadline is the fraction of a stage's time after which it is amber.
	NearDeadline = 0.8
	// maxText is the clip of every database-derived string, in runes.
	maxText = 200
	// DefaultBurnHours spreads the daily cap into the default burn alert.
	DefaultBurnHours = 8
	// DriftGapPercent is how far a model's reported cost may leave the
	// table's band before watch says so, in either direction (R6, D2649).
	DriftGapPercent = 10
	// DriftMinSpend is the spend a model must have reached over the window
	// before its drift is named: below it a ratio says more about a rounding
	// error than about the price table (D2649).
	DriftMinSpend = budget.Micros(1_000_000) // $1
)

// Config is what Build needs besides the state.
type Config struct {
	// BurnAlertPerHour is watch.burn_alert_usd_per_hour in micro-dollars;
	// nil means the effective daily cap spread over DefaultBurnHours (none
	// when there is no cap).
	BurnAlertPerHour *budget.Micros
	// RepoNames maps a repository's wire slug key to the readable name the
	// local config gives it (as `fugaro budget show` prints it); a repository
	// not listed is named by its decoded slug.
	RepoNames map[string]string
}

// Connection is the state of the link, for the header.
type Connection struct {
	Kind   ConnKind
	Reason string        // sanitised
	Age    time.Duration // since the last event of any kind (0 before the first)
}

// Bar is a spend-against-cap figure. Only counted (model dollars) feeds it;
// notional dollars count toward no cap.
type Bar struct {
	Has     bool // false: no cap is set ("no cap", never 0%)
	Used    budget.Micros
	Cap     budget.Micros
	Percent float64
}

// Burn is a spend rate.
type Burn struct {
	Known  bool // false for the first BurnWarmup after a (re)connect
	PerMin budget.Micros
	Fast   bool // above the alert
}

// Drift is one model whose reported cost has left the price table's band over
// the window the counters cover: today and yesterday (R6; D2649 and D2650, and
// F30 for why the window is those two days). Rep is what the provider reported
// for the calls that came back with a report, and TLo and THi are the table's
// charge over those same calls at the cheapest and the dearest end of the tier
// that served them, neither of them carrying the route fee (ModelUse's leaves,
// docs/spend-accuracy/day-leaves.md). High says which end it left: above THi,
// or below TLo.
type Drift struct {
	Model    string
	Rep      budget.Micros
	TLo, THi budget.Micros
	High     bool
}

// Factor is the reported cost against the end of the band it left: over THi
// when it is above, over TLo when it is below. Past DriftGapPercent it is
// above 1.1 or below 0.9 respectively, which is what makes it a drift.
//
// A band with no positive end to compare against is no ratio, and 0 is that
// rather than an infinity: driftLines never builds one, and a document must
// stay marshallable.
func (d Drift) Factor() float64 {
	end := d.TLo
	if d.High {
		end = d.THi
	}
	if end <= 0 {
		return 0
	}
	return float64(d.Rep) / float64(end)
}

// Direction is which end of the band the report left, as --json spells it.
func (d Drift) Direction() string {
	if d.High {
		return "above"
	}
	return "below"
}

// KillState is a kill switch as shown.
type KillState struct {
	On     bool
	By     string // sanitised
	At     time.Time
	Reason string // sanitised
	// Unreadable: the node exists but does not decode. Runs treat that as ON
	// (budget.killNode), so it is shown as on.
	Unreadable bool
}

// ProjectLine is the whole project's totals.
type ProjectLine struct {
	Counted, Spent, Notional budget.Micros
	Bar                      Bar
	Burn                     Burn
	Kill                     KillState
	Runs                     int
	RunHours                 float64 // sum of now - startedAt over the runs
}

// Health is how recently a run reported.
type Health int

const (
	HealthOK Health = iota
	HealthSilent
	HealthLost
)

// Deadline is where a run is against its stage deadline.
type Deadline int

const (
	DeadlineOK Deadline = iota
	DeadlineNear
	DeadlineOver
)

// RunRow is one running agent. Text fields hold "-" when the registry has
// no value; every string is sanitised and clipped.
type RunRow struct {
	Run, Slug string // run id; wire slug
	// Repo is the repository the run writes, as its block names it (the wire
	// key decoded, or the local config's readable name), and AllRepos is that
	// repository first and then the run's read-only context repositories, in
	// the task's own order, without duplicates or empty names (D3705,
	// C-REPOS). The flat views show AllRepos as one shortened REPOS cell
	// (ShortRepos) and never the row's position; `watch --json` carries the
	// same list as `all_repos` (FL3b). RepoKilled says the run's repository
	// has its kill switch on, which the flat views no longer draw a banner
	// for (D3704): the fact rides the row's flags instead.
	Repo       string
	AllRepos   []string
	RepoKilled bool
	Title      string
	Stage      string
	Round      string
	Verify     string
	Models     string
	Recipe     string // the run's recipe when not default
	// Mode is the rigor mode the run resolved and From is the layer that won
	// it (rigor-modes plan T1.7): the run writes the two from its own record
	// (budget.AgentEntry.Mode and .From), so watch shows the same value the
	// record's Mode/From hold rather than a second resolution. "-" when the
	// entry has neither — a run under rules that predate the children writes its
	// entry without them, which is "not recorded", never a mode this package
	// picked.
	Mode string
	From string
	// Source is what the run's running stage goes out on, as the routing table
	// answered it — the kind of the source that served the stage, and its name
	// after a colon when the kind names one (`pool:team`, `anthropic`)
	// (budget.AgentEntry.Source, D3070, model-credentials-routing CS9). "-" when
	// the entry has none: a run the project's table does not serve, or one whose
	// rules predate the member and whose entry therefore goes without it. The
	// dash is "not recorded", never "no source".
	//
	// Fallback is true when that stage was served by a source that is not the
	// first of its chain (budget.AgentEntry.Fallback): the run is paying on what
	// comes after its first source, which is the one thing a person watching the
	// row has to see. It is false for an entry that carries no flag, which is
	// the same "not recorded" the dash spells for Source.
	Source   string
	Fallback bool
	// Notional says Spent is a subscription's list price, not billed dollars.
	// An older registry entry whose `auth` is `oauth` is notional; a new entry
	// writes no auth, so the credential it is being served by and its source's
	// kind answer instead (notionalRun). The row's `watch --json` member is
	// always the mark "-", never this entry value.
	Notional bool
	Spent    budget.Micros
	HasSpent bool
	Age      time.Duration
	HasAge   bool
	Health   Health
	Deadline Deadline
	// DeadlineAt is e.StageDeadline, epoch ms; 0 when the registry has none.
	// The detail view formats it; Deadline above is only the OK/near/over
	// flag the row and the colour of FLAGS use.
	DeadlineAt int64
	Halted     string // reason, "" when not halted
	StartedAt  int64  // epoch ms, for ordering

	// Queued marks a run known only from the runs bucket (a launch claim or
	// launch.json, no registry entry yet): its stage, round and spend are
	// unknown, so only Age, Workflow, Recipe and RequestedBy carry anything.
	// Stuck means it has gone QueuedStuckAfter since launch without a
	// registry entry showing up.
	Queued      bool
	Stuck       bool
	Workflow    string
	RequestedBy string
	// Requester is who asked for the run, for RunFilter.Mine: a live row's from
	// its registry entry until its task is read (RunFacts.RequestedBy). It is
	// not RequestedBy because the feed writes that one, for queued rows alone.
	Requester string

	// Job is the Cloud Run job this run executes on (MergeFacts). It is ""
	// for a run whose launch.json the reader does not have, and in the
	// interactive view, which groups by repository and reads none of it.
	Job string
	// LaunchedBy is who started the run, as its launch.json recorded it at
	// launch: a person's address, or the identity an automated launch runs as
	// (a service account, a CI runner). It comes from the same read as Job
	// (MergeFacts), and like Job it is "" for a run the reader has no
	// launch.json for and for one whose launch.json recorded no launcher --
	// a launch the recovery path backfilled from result.json, a local run
	// with no cloud execution, or the synthetic launch `fugaro logs` builds
	// from a record. So an absent value means "not recorded", never "nobody".
	//
	// It is untrusted text a launcher wrote, sanitised by MergeFacts (clean)
	// like every other bucket-derived string; the renderers only shorten it
	// (LauncherShort). Nothing decides anything by it.
	LaunchedBy string
	// PlanTask is the plan task the run's launch.json recorded (task.Spec's
	// PlanTask, at fugaro run --plan-task): the display-only join hint the
	// console matches a run to a node of a plan's graph by (console
	// dependency graph plan, decision GD5). It comes from the same read as
	// LaunchedBy (MergeFacts), and like it is "" for a run the reader has no
	// launch.json for and for one whose launch.json recorded none. An
	// absent value means "not recorded", never "joined to nothing".
	//
	// It is untrusted text a launcher wrote, sanitised by MergeFacts like
	// every other bucket-derived string; nothing decides anything by it, and
	// it is never joined into a path.
	PlanTask string
	// Engine is the engine the run ran under, its name alone (docs/engines,
	// D4126, plan task B3): the run's own record (runstore.Record.Engine),
	// which is the value `fugaro runs ls --json` prints as runview.Row.Engine.
	// This row is built from the registry entry, which carries no engine, so
	// MergeFacts stamps it from the record the scan already reads. It is "" for
	// a run the reader has no record for and for one whose record named none.
	// An absent value means "not recorded", never "no engine": a run under a
	// project with no catalog has none to record.
	//
	// Sanitised by MergeFacts like every other bucket-derived string; nothing
	// decides anything by it.
	Engine string

	// Credential is the name — never the value — of the credential the run's
	// cascade is spending on, as the run itself reported it
	// (budget.AgentEntry.Credential, written by the run under the rules of
	// C1.3). "" when the run is not a cascade run or has not reported one:
	// an absent name is "not recorded", never "no credential" — a run that
	// has not written it is one this reader cannot account for, not one that
	// is spending on nothing. A run wrote it, so it is sanitised (clean) like
	// every other database-derived string here, and it is never an authority:
	// nothing decides anything by it.
	Credential string

	// WaitingUntil is the instant, epoch milliseconds, a run waiting for a
	// credential expects to resume at (budget.AgentEntry.WaitingUntil, D152's
	// "waiting, expected resume time"); 0 when nothing is pending. Waiting is
	// true only while now is still before it — a wait that has lapsed is not
	// one this view claims, and a run that resumed clears the field.
	WaitingUntil int64
	// WaitingFor is what the run waits for when another run holds the account
	// (budget.AccountHeldPrefix), "" for any other wait.
	WaitingFor string
	Waiting    bool

	// Finished marks a row built from the runs bucket's result.json, not
	// RTDB: the run's registry entry is already gone (design generic-tool
	// §10.1). Outcome is the record's outcome (ready, draft or none); Failed
	// is set when Stage's status is not "succeeded", and on a queued row
	// Reason says the failure was runview giving the launch up -- a run whose
	// runner died before it wrote anything.
	Finished bool
	Outcome  string
	Failed   bool
	// Reason is the verdict the reader derived for a bucket-only row: set on
	// the queued row runview has given up, whose runner never started
	// (runview's "ended before it started"), and "" on every other row -- a
	// live row carries the registry's own facts, not a verdict of this
	// reader's. Failed says a row is a failure; this one says why, and it is
	// what the FLAGS column and the --json row read.
	Reason string
	// PRURL is the run's PR link, once it has one: for a live run, from the
	// registry's prUrl (design generic-tool G24); for a finished row, from
	// the runs bucket's result.json. Always an https:// URL or "" (cleanURL).
	PRURL string
	// PRNumber is the number that link names, once the run has one: a live
	// run's comes from the registry's prUrl, which the run writes from its
	// own record the moment its draft PR opens (internal/runner/prflow.go's
	// notePR), so it is the record's PR — runview.Row.RecordPR, the value
	// `runs ls --json` prints as record_pr — read here with this package's
	// anchored GitHub pattern (parseGHPRURL) rather than by a second parse of
	// the URL's text; a finished row's is result.json's own. 0 when the run
	// has opened none, or when the URL is not one that pattern reads, which
	// the JSON writes as an absent key rather than as a number (watch --json,
	// task GV2.5).
	PRNumber int

	// Paused is the run's own record saying it suspended itself and the
	// orchestrator will resume its chain at ResumeAt (runstore.StatusPaused,
	// contract-pause R15). A paused run is a finished row here: its registry
	// entry is gone, so it is read from the runs bucket like every other row
	// whose run is over.
	//
	// ResumeAt is the instant the resume is due at, epoch milliseconds, and
	// ResumedBy is the run that resumed this one — both stamped by MergePaused
	// from outside the row, because neither is in the run's own record: the
	// instant is on the credentials service's node for the pause
	// (runstore.PauseNode) and the resumer is another run's task naming this
	// run under `resumes`. So a frame built without those two reads draws the
	// word alone, which is the run's own record saying all it knows.
	Paused    bool
	ResumeAt  int64
	ResumedBy string
	// PauseReason is why the pause exists at all, stamped by MergePaused from
	// the service's node (Pause.Reason): runstore.PauseReasonRequested for the
	// pause a run's launcher asked for, and "" for every pause a refused
	// credential ended. Display data, like the two members above it.
	PauseReason string
}

// prNumberOf is the pull request number a registry entry's prUrl names, or 0
// when it names none. The URL is read with this package's own anchored GitHub
// pattern — the same reading MergeNow and PRRepo do before they build gh's
// argv, where the number is already an int (prRef.number) — so a host that is
// not GitHub, or text appended to the URL, is no number rather than a guess at
// one.
func prNumberOf(url string) int {
	if ref, ok := parsePRURL(url); ok {
		return ref.number
	}
	return 0
}

// RepoBlock is one repository.
type RepoBlock struct {
	Slug                     string // raw wire key, for paths and identity only: never render it (use Name)
	Name                     string // unescaped, sanitised
	Counted, Spent, Notional budget.Micros
	Bar                      Bar
	Burn                     Burn
	Kill                     KillState
	Runs                     []RunRow
	// Finished are rows from the runs bucket, not RTDB (MergeFinished):
	// runs whose registry entry is already gone. Newest first.
	Finished []RunRow
}

// View is the typed snapshot a renderer draws.
type View struct {
	Now     time.Time
	Day     string // YYYY-MM-DD, "" before the first day is set
	Mode    string // observe or enforce
	Conn    Connection
	Project ProjectLine
	Repos   []RepoBlock
	// Holds is what stops new runs; whether one stands is asked at Now.
	Holds budget.AllHolds
	// Drift is the models whose reported cost has left the price table's band
	// (R6), one entry per model however many repositories serve it, ordered
	// by model name so a frame that repaints does not move. It is empty when
	// nothing drifted, when the caller read no previous day (State.Prev) and
	// on a day whose counters predate the leaves.
	Drift []Drift
	// QueuedNote is a one-line, already-sanitised reason the runs bucket
	// could not be read for queued rows; "" when it was, or when nobody
	// asked (MergeQueued was never called).
	QueuedNote string
	// Orchestrator is the project's orchestrator line, nil when there is
	// none to show (MergeOrchestrator).
	Orchestrator *OrchestratorLine
}

func oneLine(s string) string { return safetext.Strip(s) }

// clip cuts s to maxText runes (an ellipsis marks the cut).
func clip(s string) string {
	n := 0
	for i := range s {
		if n == maxText {
			return s[:i] + "…"
		}
		n++
	}
	return s
}

// clean is a database-derived string made safe: no escapes or controls, one
// line, clipped. dash replaces an empty result when it is "-".
func clean(s string) string { return clip(safetext.Strip(s)) }

func dash(s string) string {
	if s = clean(s); s == "" {
		return "-"
	}
	return s
}

// stampText is an instant the registry recorded in epoch milliseconds as the
// text views spell one, in UTC: the form a stage deadline and a kill switch's
// time already use.
func stampText(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04Z") }

func nonneg(v budget.Micros) budget.Micros { return max(v, 0) }

func counters(get func(*budget.Counters) (bool, error)) budget.Counters {
	var c budget.Counters
	if ok, err := get(&c); !ok || err != nil {
		return budget.Counters{}
	}
	c.Counted, c.Spent, c.Notional = nonneg(c.Counted), nonneg(c.Spent), nonneg(c.Notional)
	return c
}

func bar(used budget.Micros, cap budget.Micros, has bool) Bar {
	if !has {
		return Bar{}
	}
	b := Bar{Has: true, Used: used, Cap: cap, Percent: 100}
	if cap > 0 {
		b.Percent = float64(used) / float64(cap) * 100
	}
	return b
}

func (s *State) kill(path string, now time.Time) KillState {
	var k budget.Kill
	ok, err := s.Config.Decode(path, &k)
	if ok && err != nil {
		return KillState{On: true, Unreadable: true, Reason: "unreadable kill switch (runs treat it as ON)"}
	}
	if !ok || err != nil || !k.On {
		return KillState{}
	}
	return KillState{On: true, By: clean(k.By), At: time.UnixMilli(k.At).UTC(), Reason: clean(k.Reason)}
}

func burnOf(s *State, key string, now time.Time, daily budget.Micros, hasCap bool, cfg Config) Burn {
	per, ok := s.Burn(key, now)
	if !ok {
		return Burn{}
	}
	b := Burn{Known: true, PerMin: per}
	var alert budget.Micros
	switch {
	case cfg.BurnAlertPerHour != nil:
		alert = *cfg.BurnAlertPerHour
	case hasCap:
		alert = daily / DefaultBurnHours
	default:
		return b
	}
	b.Fast = per*60 > alert
	return b
}

// Build is the view of s at now.
func Build(s *State, now time.Time, cfg Config) View {
	v := View{Now: now, Conn: s.conn(now), Mode: budget.ModeObserve}
	if s.Day != 0 {
		v.Day = budget.DayDate(s.Day)
	}
	var mode string
	s.Config.Decode("mode", &mode)
	if mode == budget.ModeEnforce {
		v.Mode = mode
	}

	var caps budget.Caps
	s.Config.Decode("caps/global", &caps.Global) // errors read as an absent node
	s.Config.Decode("caps/defaults", &caps.Defaults)
	gDaily, gHas := caps.GlobalDaily()

	g := counters(func(c *budget.Counters) (bool, error) { return s.Global.Decode("/", c) })
	v.Project = ProjectLine{
		Counted: g.Counted, Spent: g.Spent, Notional: g.Notional,
		Bar:  bar(g.Counted, gDaily, gHas),
		Burn: burnOf(s, "", now, gDaily, gHas, cfg),
		Kill: s.kill(budget.PathKillGlobal[len("config/"):], now),
	}

	if raw, ok := s.Config.Get(budget.PathHold[len("config/"):]); ok {
		v.Holds = budget.DecodeHolds(raw)
	}

	// Repositories: anything with an agent, a counter, a switch or a hold.
	slugs := map[string]bool{}
	for _, k := range s.Agents.Keys("/") {
		slugs[k] = true
	}
	for _, k := range s.Repos.Keys("/") {
		slugs[k] = true
	}
	for _, k := range s.Config.Keys("kill/repos") {
		if s.kill("kill/repos/"+k, now).On { // an unreadable switch counts as on
			slugs[k] = true
		}
	}
	for k, h := range v.Holds.Repos {
		if h.InForce(now) {
			slugs[k] = true
		}
	}

	for slug := range slugs {
		b := RepoBlock{Slug: slug}
		c := counters(func(c *budget.Counters) (bool, error) { return s.Repos.Decode(slug, c) })
		b.Counted, b.Spent, b.Notional = c.Counted, c.Spent, c.Notional
		b.Kill = s.kill("kill/repos/"+slug, now)

		rc := caps
		rc.Repo = nil
		var rcaps budget.RepoCaps
		if ok, err := s.Config.Decode("caps/repos/"+slug, &rcaps); ok && err == nil {
			rc.Repo = &rcaps
		}
		daily, has := rc.RepoDaily()
		b.Bar = bar(b.Counted, daily, has)
		b.Burn = burnOf(s, slug, now, daily, has, cfg)

		// The name is the wire key decoded: the authenticated identity. The
		// job-written repo field is free text and never names a block.
		// A readable name from the local config (trusted, still sanitised)
		// wins over the decoded slug; the slug stays in Slug.
		b.Name = repoDisplayName(slug, cfg)
		for _, run := range s.Agents.Keys(slug) {
			var e budget.AgentEntry
			if ok, err := s.Agents.Decode(slug+"/"+run, &e); !ok || err != nil {
				continue // a malformed entry shows no row
			}
			row := runRow(slug, run, e, now)
			row.Repo, row.AllRepos, row.RepoKilled = b.Name, allRepos(b.Name, e.ContextRepos), b.Kill.On
			b.Runs = append(b.Runs, row)
		}
		sortRuns(b.Runs)
		for _, r := range b.Runs {
			v.Project.Runs++
			if r.HasAge {
				v.Project.RunHours += r.Age.Hours()
			}
		}
		if len(b.Runs) == 0 {
			b.Burn = Burn{} // the window still holds the spend of runs that ended
		}
		v.Repos = append(v.Repos, b)
	}
	if v.Project.Runs == 0 {
		v.Project.Burn = Burn{} // no run is live: a decaying trailing value is no rate
	}

	sort.SliceStable(v.Repos, func(i, j int) bool { return lessRepoBlock(v.Repos[i], v.Repos[j]) })
	v.Drift = driftLines(s)
	return v
}

// repoHold is the hold of the block's own repository, nil when none is in force.
func (v View) repoHold(b RepoBlock) *budget.Hold {
	if h := v.Holds.ForKey(b.Slug).Repo; h != nil && h.InForce(v.Now) {
		return h
	}
	return nil
}

// HoldLines are the lines that say new runs are on hold, none when they are not.
func (v View) HoldLines() []string {
	var out []string
	if h := v.Holds.Global; h != nil && h.InForce(v.Now) {
		out = append(out, strings.TrimSpace("NEW RUNS ON HOLD "+h.Text(v.Now)))
	}
	var held []string
	for _, b := range v.Repos {
		if v.repoHold(b) != nil {
			held = append(held, b.Name)
		}
	}
	switch len(held) {
	case 0:
	case 1:
		out = append(out, "1 repository on hold: "+held[0])
	default:
		out = append(out, fmt.Sprintf("%d repositories on hold", len(held)))
	}
	return out
}

// Runs is every live run of v as one ordered list with no repository
// grouping (D3704, F16): the rows of every block, in the same order sortRuns
// gives them, so the flat list is watch's default order and a queued run
// sorts in among the running ones chronologically. A run's repository is its
// Repo and AllRepos, never its position in the list. Finished runs are not
// here: they are their block's Finished rows (design generic-tool §10.3).
//
// It is a method and not a stored field on purpose: the merges that fill a
// View (MergeQueued, MergeFacts, MergeFinished, MergePaused) mutate runs in
// place inside RepoBlock.Runs, so a field built once by Build would go stale
// the moment a later merge touched a run.
func (v View) Runs() []RunRow {
	var out []RunRow
	for _, b := range v.Repos {
		for _, r := range b.Runs {
			// The flat row's Slug is its block's: a row a caller built by hand
			// (tests, a decoded document) may carry the run id there, and the
			// RUN cell is resolved by the block's slug (tableOf).
			r.Slug = b.Slug
			out = append(out, r)
		}
	}
	sortRuns(out)
	return out
}

// allRepos is a run's repositories as RunRow.AllRepos holds them and
// `watch --json` writes `all_repos` (C-REPOS): the written repository first,
// then the context repositories, each sanitised and clipped like every other
// database-derived string, with duplicates and empty names dropped.
func allRepos(repo string, context []string) []string {
	names := make([]string, 0, len(context))
	for _, c := range context {
		bare, _ := task.SplitContextEntry(c)
		names = append(names, clean(bare))
	}
	return orderedRepos(clean(repo), names)
}

// driftLines are the models whose reported cost left the price table's band
// over the days the state holds: today's repository counters and yesterday's
// (F30: the counters are per UTC day, so D2649's "a rolling day" can only be
// read as those two). The leaves are summed per model across every repository,
// since what is being checked is the price table's reading of a model and not
// a repository's.
//
// It is quiet about a model under DriftMinSpend, and about one with no band at
// all, which is a day written before the leaves existed and a model no call
// brought a report back for (D2650: the band is over reported calls only).
func driftLines(s *State) []Drift {
	sums := map[string]budget.ModelUse{}
	for _, t := range []*rtdb.Tree{&s.Repos, &s.Prev} {
		for _, slug := range t.Keys("/") {
			var c budget.Counters
			if ok, err := t.Decode(slug, &c); !ok || err != nil {
				continue // an unreadable counter holds no figure to read
			}
			for model, u := range c.Models() {
				sum := sums[model]
				sum.Micros += nonneg(u.Micros)
				sum.Rep += nonneg(u.Rep)
				sum.TLo += nonneg(u.TLo)
				sum.THi += nonneg(u.THi)
				sums[model] = sum
			}
		}
	}
	gap := float64(DriftGapPercent) / 100
	var out []Drift
	for model, u := range sums {
		if u.Micros < DriftMinSpend || u.THi <= 0 {
			continue
		}
		d := Drift{Model: dash(model), Rep: u.Rep, TLo: u.TLo, THi: u.THi}
		switch {
		case float64(u.Rep) > float64(u.THi)*(1+gap):
			d.High = true
		case u.TLo > 0 && float64(u.Rep) < float64(u.TLo)*(1-gap):
		default:
			continue
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Model < out[j].Model })
	return out
}

func unkey(slug string) string {
	if u, err := budget.Unkey(slug); err == nil {
		return u
	}
	return slug
}

// repoDisplayName is slug's name as a repository block shows it: the wire
// key decoded, unless cfg.RepoNames gives it a readable one.
func repoDisplayName(slug string, cfg Config) string {
	name := clean(unkey(slug))
	if n := clean(cfg.RepoNames[slug]); n != "" {
		name = n
	}
	if name == "" {
		name = "-"
	}
	return name
}

// lessRepoBlock orders repository blocks: killed first, then by name and
// slug, so a later spend change never moves a block the cursor may be on
// (design generic-tool G23). Build and MergeQueued share this so a
// queued-only repository sorts in among the rest the same way.
func lessRepoBlock(a, b RepoBlock) bool {
	if a.Kill.On != b.Kill.On {
		return a.Kill.On
	}
	if a.Name != b.Name {
		return a.Name < b.Name
	}
	return a.Slug < b.Slug
}

// sortRuns orders b's runs by when each began (StartedAt), then by id: Build
// and MergeQueued share this so a queued run sorts in among the running ones
// chronologically.
func sortRuns(runs []RunRow) {
	sort.SliceStable(runs, func(i, j int) bool {
		a, c := runs[i], runs[j]
		if a.StartedAt != c.StartedAt {
			return a.StartedAt < c.StartedAt
		}
		return a.Run < c.Run
	})
}

// notionalRun reports whether a registry entry's spent dollars are a
// subscription's list price rather than money. Only a call the credentials
// service serves from a Claude OAuth account's token is billed to nobody; the
// gateway settles every other call as real money, a call the service did not
// answer included (internal/gateway's ledger, which reads a call as paid for
// any tier but A) — and that is what a run whose model calls are its own
// repository's is charged as, its auth taking the default (config.
// DefaultAgentAuth, vertex).
//
// An entry an older image wrote says which it was itself, in the `auth` member
// RA17 retired: `oauth` is the subscription and every other value it took is
// not (D3763). A new entry writes none, and the member that answers for it is
// the credential the credentials service served the run with (C1.19): the
// service answers an OAuth account under the account's own name and a paid
// credential under a name of its own family (paidCredential, whose own note has
// the one that reads otherwise). The source cannot answer alone — a pool holds
// tier A and tier B members together (credsvc's poolOfferingOf), so
// `pool:<name>` is the same for both — and it is the stage's own: the runner
// clears it with the stage's row, while the credential stays for the whole run
// (runner's chainStage), so between stages a cascade run carries the credential
// alone and the row would otherwise draw its whole spend as billed. A run whose
// entry names no credential had no answer of the service's, and its spend is
// money.
func notionalRun(e budget.AgentEntry) bool {
	if e.Auth != "" {
		return e.Auth == "oauth"
	}
	if e.Credential == "" {
		return false
	}
	return !paidSource(e.Source) && !paidCredential(e.Credential)
}

// paidSource reports whether a source's kind spends money per token: the three
// kinds that are a key or a project's own GCP identity rather than a
// subscription's token (routing's paidKind).
func paidSource(source string) bool {
	kind, _, _ := strings.Cut(source, ":")
	switch routing.Kind(kind) {
	case routing.KindAnthropic, routing.KindProvider, routing.KindVertex:
		return true
	}
	return false
}

// paidCredential reports whether a credential's name is one the project pays
// for per token: the project's Anthropic key, its provider key and the built-in
// Vertex, whose names are their own document keys, and the two provider
// families, whose names no Claude account may carry — their separator is a
// doubled dash, which config.ClaudeAccountNameRE refuses.
//
// It is not the whole of the answer: a key credential a person declared under a
// name of their own (config.KeyCredentialSecret, MC22) is served under that
// bare name, at the tier of a paid key, and the entry carries nothing that
// tells it from an account of the same name. Such a credential reads notional.
func paidCredential(name string) bool {
	switch {
	case name == config.AnthropicSecret, name == config.ProviderKeySecret, name == config.CredentialVertex:
		return true
	case strings.HasPrefix(name, credsvc.RepoCredentialPrefix):
		return true
	case strings.HasPrefix(name, credsvc.ProjectProviderPrefix):
		return true
	}
	return false
}

func runRow(slug, run string, e budget.AgentEntry, now time.Time) RunRow {
	// The number is read off the URL the row shows, not off the entry's own
	// text: a URL cleanURL refuses is one this view would not show either, and
	// the two then agree on "no pull request".
	prURL := cleanURL(e.PRURL)
	r := RunRow{
		Run: clean(unkey(run)), Slug: slug,
		Title: dash(e.Title), Stage: dash(e.Stage), Verify: dash(e.Verify),
		Round:      "-",
		Notional:   notionalRun(e),
		Spent:      nonneg(e.Spent),
		HasSpent:   e.Spent != 0,
		Halted:     clean(e.Halted),
		Recipe:     clean(e.Recipe),
		Mode:       dash(e.Mode),
		From:       dash(e.From),
		Source:     dash(e.Source),
		Fallback:   e.Fallback,
		StartedAt:  e.StartedAt,
		PRURL:      prURL,
		PRNumber:   prNumberOf(prURL),
		DeadlineAt: e.StageDeadline,
		Credential: clean(e.Credential),
	}
	// A resume the orchestrator starts carries its own service account here, not
	// the person the run is for: that names nobody until the task is read.
	if !strings.HasSuffix(e.RequestedBy, ".gserviceaccount.com") {
		r.Requester = clean(e.RequestedBy)
	}
	// A wait the entry still carries is one only while its instant is ahead:
	// the run clears waiting_until when it resumes, and a run that halted
	// before it could would otherwise read as waiting for ever.
	if e.WaitingUntil > 0 {
		r.WaitingUntil = e.WaitingUntil
		if strings.HasPrefix(e.Action, budget.AccountHeldPrefix) {
			r.WaitingFor = field(e.Action)
		}
		r.Waiting = now.Before(time.UnixMilli(e.WaitingUntil))
	}
	if e.Round > 0 {
		r.Round = strconv.Itoa(e.Round)
	}
	r.Models = models(e.Coder, e.Reviewer)
	if e.StartedAt > 0 {
		r.Age, r.HasAge = max(now.Sub(time.UnixMilli(e.StartedAt)), 0), true
	}

	// Silence: since the last heartbeat, else since the start.
	beat := e.UpdatedAt
	if beat == 0 {
		beat = e.StartedAt
	}
	if beat > 0 {
		switch quiet := now.Sub(time.UnixMilli(beat)); {
		case quiet > LostAfter:
			r.Health = HealthLost
		case quiet > SilentAfter:
			r.Health = HealthSilent
		}
	}

	// Stage deadline.
	if e.StageDeadline > 0 {
		dl := time.UnixMilli(e.StageDeadline)
		start := e.StageStartedAt
		if start == 0 {
			start = e.StartedAt
		}
		switch {
		case now.After(dl):
			r.Deadline = DeadlineOver
		case start > 0 && start < e.StageDeadline:
			amber := time.UnixMilli(start).Add(time.Duration(NearDeadline * float64(dl.Sub(time.UnixMilli(start)))))
			if now.After(amber) {
				r.Deadline = DeadlineNear
			}
		}
	}
	return r
}

func models(coder, reviewer string) string {
	coder, reviewer = clean(coder), clean(reviewer)
	switch {
	case coder == "" && reviewer == "":
		return "-"
	case reviewer == "" || reviewer == coder:
		return coder
	case coder == "":
		return reviewer
	}
	return clip(coder + " / " + reviewer)
}
