package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dimipaun/fugaro/internal/safetext"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/watch"
)

// fugaro watch (design §7, plan M9c): a live view of one project's budget
// backend. This file is the command: flags, project selection, and the
// non-interactive outputs (plain text frames and JSON documents). The
// interactive screen plugs in through runTUI.

const (
	// watchPlainInterval is the least time between two plain frames.
	watchPlainInterval = 10 * time.Second
	// watchJSONGap is the least time between two JSON documents.
	watchJSONGap = time.Second
	// watchFirstFrame is how long watch waits for all four streams before it
	// prints what it has (an offline frame, usually).
	watchFirstFrame = 5 * time.Second
	// degradedNotice is what the project without a budget backend is told.
	degradedNotice = "no budget backend: showing run records only"
	// degradedSince is how far back the degraded view reads runs.
	degradedSince = 24 * time.Hour
)

// watchIntervalFloor is the least --interval accepts above its 0 sentinel: a
// screen, a stream or a listing that redraws faster than this asks more of the
// project's database and its runs bucket than a picture is worth (D3541). A
// var, not a const, so a test that drives a frame on its own clock lifts it
// rather than wait out a person's floor — the seam queuedNextPoll is. 0 stays
// the sentinel for the defaults.
var watchIntervalFloor = 5 * time.Second

// prStateOnceWait is how long one --once snapshot waits for the ready list's
// pull request states before printing without them. The live screen never
// waits: it draws from the cache (internal/watch PRState). A var, not a const,
// so a test that asserts the ANSWER can give a loaded machine's fork and exec
// more room than production does — the same seam queuedOnceWait is. A test
// that widens prStateTimeout must widen this past it too: a lookup killed at
// its own budget records "no answer", so a wait that expired first would leave
// the test reading the clock instead of the answer.
var prStateOnceWait = 3 * time.Second

// bitbucketPRState reads a Bitbucket pull request's state through the
// credentials service's person proxy; nil when the installation has no service.
func bitbucketPRState(lc *localcfg.Config) func(ctx context.Context, workspace, repo string, number int) (string, error) {
	url := configuredCredentialsServiceURL(lc)
	if url == "" {
		return nil
	}
	present, _ := personMintTokens(func(ctx context.Context) (personMint, error) { return personIDToken(ctx, url) })
	return func(ctx context.Context, workspace, repo string, number int) (string, error) {
		if err := checkSharedAddress(ctx, url); err != nil {
			if ctx.Err() == nil {
				err = &watch.LookupRefused{Reason: oneLineCLI(err.Error())}
			}
			return "", err
		}
		p, err := personProxyProvider(url, workspace, repo, present)
		if err != nil {
			return "", err
		}
		info, err := p.PullRequest(ctx, number)
		return string(info.State), err
	}
}

// prStateTimeout is the budget one gh lookup gets (watch.PRStateTimeout). A var
// for the same reason prStateOnceWait is: the production value is the watch
// package's, and a test that is about which rows survive, or what gh was asked,
// must not also be a test of how fast a loaded machine can start a shell — a
// lookup killed at a short budget answers "unknown" and fails open, which the
// test then reads as a broken filter.
var prStateTimeout = watch.PRStateTimeout

// WatchDeps is everything the interactive screen needs; the command has
// already selected the project, opened and checked its database, and started
// the supervisor.
type WatchDeps struct {
	In       io.Reader
	Out, Err io.Writer
	LC       *localcfg.Config
	DB       *rtdb.Client
	Sup      *watch.Supervisor
	Config   watch.Config
	// RepoKey is the wire key of --repo's repository, "" for all of them.
	RepoKey string
	Repo    string // --repo as given
	ASCII   bool
	NoColor bool
	// Queued is the latest queued-run and finished-run rows and degrade
	// note, read fresh on every frame; nil when the project has no runs
	// bucket to scan (never the case for a live project, but degraded mode
	// doesn't set it either: its own ls-based listing already shows
	// pending, launching and finished runs).
	Queued func() ([]watch.QueuedRun, []watch.FinishedRun, string)
	// Facts is the Cloud Run job each run is in — and the (profile,
	// provider, account) that job's name was computed from, when the
	// project's published policy defines it (plan task 3.5 step 2) — and who
	// started each run, read fresh on every frame like Queued, and nil in
	// degraded mode, which reads no bucket and so has no launch.json to take
	// either from. A run it does not name keeps the empty fields the JSON
	// omits.
	Facts func() watch.Facts
	// Paused is what each paused run's own pause says about it — the instant
	// its resume is due at and the run that resumed it — read fresh on every
	// frame like Queued and Facts, and nil in degraded mode, which reads no
	// budget backend and so has no paused subtree to take them from (its own
	// ls-based listing already shows a paused run, with the word its record
	// carries and without the two). A paused run it does not name keeps the
	// word alone.
	Paused func() watch.Pauses
	// Orchestrator is the latest read of the project's orchestrator, nil
	// func in degraded mode, which has no database to read it from.
	Orchestrator func() *watch.OrchestratorSnapshot
	// Filter bounds which finished rows the interactive and plain views
	// show (design generic-tool §10.3); --json stays unfiltered.
	Filter watch.Filter
	// RunFilter narrows which running and finished rows every output mode
	// shows, by state, launcher and recipe (D3706). The zero value keeps every
	// row. It is applied beside --repo's own narrowing.
	RunFilter watch.RunFilter
	// Acks is the local dismissal set the screen's x key writes and the plain
	// path checks finished rows against (--json never filters).
	Acks *watch.Acks
	// PRState drops a ready row whose pull request the operator's own gh
	// reports merged or closed (--no-pr-state leaves it out). --json never
	// consults it: the feed's ready[] is the runs bucket's own record.
	PRState *watch.PRState
}

// watchStdoutTTY says whether w is a terminal; tests replace it.
var watchStdoutTTY = isTTY

// runTUI runs the interactive screen (internal/watch's Bubble Tea model). A
// variable so tests can replace it.
var runTUI = func(ctx context.Context, d *WatchDeps) error {
	// Who a kill is recorded as, asked before the screen takes the terminal.
	// A failure must not block the screen: kill and resume then refuse.
	by := watchActor(ctx, d.LC)
	return watch.RunTUI(ctx, watchTUIOptions(ctx, d, by))
}

// watchTUIOptions is what the screen is given. Split out of runTUI so a test
// can read it: the screen's readers are the deps' own (Queued, Facts), asked
// again on every rebuild, so a field left out here is a surface that shows
// less than the plain and JSON frames do — the launcher of a running run as a
// dash, in Facts' case.
func watchTUIOptions(ctx context.Context, d *WatchDeps, by string) watch.TUIOptions {
	return watch.TUIOptions{
		In: d.In, Out: d.Out, Project: d.LC.Name, Updates: d.Sup.Updates(), Config: d.Config,
		RepoKey: d.RepoKey, Repo: d.Repo, Queued: d.Queued, Facts: d.Facts, Paused: d.Paused, Orchestrator: d.Orchestrator, PRState: d.PRState,
		RunFilter: d.RunFilter,
		All:       d.Filter.All, Keep: d.Filter.Keep, KeepCount: d.Filter.KeepCount, AckPath: watch.AckPath(os.Getenv),
		ASCII:   watch.UseASCII(d.ASCII, os.Getenv),
		NoColor: watch.UseNoColor(d.NoColor, os.Getenv),
		Exec: func(ctx context.Context, req watch.Request) watch.Outcome {
			return watchExec(ctx, d.DB, req, by)
		},
		AltScreen: true,
	}
}

// watchActor is who a kill or resume from the screen is recorded as: the
// identity budget kill and run use (localcfg Me: the config's user, else git
// config user.email), else the authenticated Google user. "" when neither is
// known; the audit record never carries a placeholder.
func watchActor(ctx context.Context, lc *localcfg.Config) string {
	if me, err := lc.Me(ctx); err == nil && me != "" {
		return me
	}
	if me, err := authenticatedUser(ctx, lc); err == nil && me != "" {
		return me
	}
	return ""
}

// watchExec runs a confirmed request as by, refusing without writing when
// nobody is identified.
func watchExec(ctx context.Context, db interface {
	budget.KillDB
	Get(ctx context.Context, path string, out any) (bool, error)
}, req watch.Request, by string) watch.Outcome {
	if by == "" {
		msg := "cannot tell who you are: set user in the local config or git config user.email; nothing was changed"
		return watch.Outcome{Err: errors.New(msg), Notice: msg}
	}
	return watch.Execute(ctx, db, req, by)
}

type watchOptions struct {
	cloud                                 cloudOptions
	repo                                  string
	json, once, poll, plain, ascii, noClr bool
	interval                              time.Duration
	all                                   bool
	keep                                  time.Duration
	keepCount                             int
	noPRState                             bool
	state, launchedBy, recipe             []string
}

func newWatchCmd() *cobra.Command {
	var o watchOptions
	cmd := &cobra.Command{
		Use:   "watch",
		Short: "Watch the project's spend, repositories and running agents live",
		Long: "Watch the project's budget backend live: the project's total against its caps,\n" +
			"one flat list of running agents (repository, title, stage, round, age, spend,\n" +
			"launched by, silent, lost and near-deadline flags) and one of finished runs,\n" +
			"each row naming its repositories. It reads the project's Firebase Realtime\n" +
			"Database as you (the Viewer role), like fugaro budget show.\n\n" +
			"--state, --launched-by and --recipe narrow both lists to the rows that match,\n" +
			"each repeatable (a row matches any value of a flag) and ANDed with each other\n" +
			"and with --repo, in every output mode.\n\n" +
			"At a terminal watch opens the interactive screen. With --plain, --json or\n" +
			"--once, or when stdin or stdout is not a terminal, it prints text frames (at\n" +
			"most one per --interval, 10s) or, with --json, one JSON document per change\n" +
			"(at most one a second); --once prints one snapshot and exits. Those modes have\n" +
			"no kill keys: fugaro budget kill and resume are the script path.\n\n" +
			"The first line says how the project's orchestrator is: healthy, degraded (a\n" +
			"breaker is open, or no cycle has finished in 3 minutes) or down (no heartbeat\n" +
			"for 3 minutes), then the items that need you or are blocked. A project with\n" +
			"no orchestrator has no such line.\n\n" +
			"A project with no budget backend shows its run records only (as fugaro runs ls\n" +
			"does, for the last 24 hours) and says so; fugaro runs ls --watch stays for the\n" +
			"question \"did my runs finish\".\n\n" +
			"A finished run leaves the list three minutes after it finishes, on its own\n" +
			"(succeeded, failed and cancelled alike). --keep changes the window for every\n" +
			"finished run whatever its status — a failure is never kept for a shorter time\n" +
			"than a success, so raising it shows more failures, not fewer — and\n" +
			"--keep-count the number of rows, whichever is stricter; a failed row counts\n" +
			"against --keep-count like any other. In the interactive screen x\n" +
			"dismisses the selected finished run at once, and a toggles showing every\n" +
			"finished run again, the ones the window or a dismissal hid included; --all\n" +
			"starts that way. --json is not narrowed by that window: it carries every\n" +
			"finished run, and among them the ones ready for review, whatever --keep,\n" +
			"--keep-count or --all say.\n\n" +
			"The \"Ready for your review\" list drops a pull request that is already merged\n" +
			"or closed (declined on Bitbucket). The state is asked of your own gh (when it\n" +
			"is installed and logged in), or, for a Bitbucket pull request, of the\n" +
			"credentials service, by pull request number and repository, never through a\n" +
			"shell and never with the run's title or any other run text; the answer is cached, and\n" +
			"anything that goes wrong — no gh, no login, a rate limit, a failure, a\n" +
			"timeout — leaves the pull request listed as it is today, with one note saying\n" +
			"so. --no-pr-state turns the lookup off entirely (nothing is executed), and\n" +
			"--json is unaffected: its ready[] is the runs bucket's own record.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runWatch(cmd, &o) },
	}
	f := cmd.Flags()
	f.StringVar(&o.repo, "repo", "", "only this repository (owner/name, or a path inside its checkout)")
	f.StringArrayVar(&o.state, "state", nil, "only runs in these states (repeatable; one of "+strings.Join(watch.RunStates, ", ")+")")
	f.StringArrayVar(&o.launchedBy, "launched-by", nil, "only runs launched by these identities (repeatable)")
	f.StringArrayVar(&o.recipe, "recipe", nil, "only runs of these recipes (repeatable)")
	f.BoolVar(&o.json, "json", false, "print one JSON document per change instead of a screen")
	f.BoolVar(&o.once, "once", false, "print one snapshot and exit (with --json or plain text)")
	f.BoolVar(&o.plain, "plain", false, "print text frames instead of the interactive screen")
	f.BoolVar(&o.poll, "poll", false, "read by polling instead of streaming (for proxies that buffer)")
	f.DurationVar(&o.interval, "interval", 0, "the least time between plain frames (default 10s) and the polling period (default 5s); never below 5s")
	f.BoolVar(&o.ascii, "ascii", false, "use ASCII instead of ⚠ ▓░ ▸")
	f.BoolVar(&o.noClr, "no-color", false, "no colour (NO_COLOR and TERM=dumb do the same)")
	f.BoolVar(&o.all, "all", false, "show every finished run, not just the ones that finished within --keep")
	f.DurationVar(&o.keep, "keep", watch.FinishedKeep, "how long a finished run stays shown after it finishes, failed runs included and never for less (with --keep-count, whichever is stricter)")
	f.IntVar(&o.keepCount, "keep-count", 15, "how many finished runs stay shown, failed runs included (with --keep, whichever is stricter)")
	f.BoolVar(&o.noPRState, "no-pr-state", false, "do not ask gh about the ready PRs: list every one of them, run nothing")
	addCloudFlags(cmd, &o.cloud)
	return cmd
}

func runWatch(cmd *cobra.Command, o *watchOptions) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	// 0 is the flag's unset sentinel (the defaults above); anything below the
	// floor names it rather than the value's sign, so one refusal covers a
	// negative and a sub-floor value alike.
	if o.interval != 0 && o.interval < watchIntervalFloor {
		return userErr("--interval %s: use at least %s", o.interval, watchIntervalFloor)
	}
	var err error
	if o.repo, err = repoArg(ctx, o.cloud, o.repo); err != nil {
		return err
	}
	if o.json && o.plain {
		return userErr("--json and --plain don't go together")
	}
	if o.keep <= 0 {
		return userErr("--keep must be positive")
	}
	if o.keepCount < 1 {
		return userErr("--keep-count must be at least 1")
	}
	for _, s := range o.state {
		if !slices.Contains(watch.RunStates, s) {
			return userErr("--state %q: use one of %s", s, strings.Join(watch.RunStates, ", "))
		}
	}
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return err
	}
	notes := &heldNotes{w: cmd.ErrOrStderr()}
	o.cloud.stderr = func() io.Writer { return notes }
	_, lc, err := selectProject(ctx, o.cloud)
	if err != nil {
		return err
	}
	if lc.Budget == nil || lc.Budget.RTDBURL == "" {
		return runWatchDegraded(cmd, o, lc)
	}
	lc, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return err
	}
	if err := checkDBProject(ctx, db, lc); err != nil {
		return err
	}
	var repoKey string
	if o.repo != "" {
		slug, err := repoSlugOf(ctx, lc, o.repo)
		if err != nil {
			return err
		}
		repoKey = budget.Key(slug)
	}
	d := &WatchDeps{In: cmd.InOrStdin(), Out: cmd.OutOrStdout(), Err: cmd.ErrOrStderr(), LC: lc, DB: db,
		Config: watch.Config{BurnAlertPerHour: lc.BurnAlert(), RepoNames: repoNames(lc)}, RepoKey: repoKey, Repo: o.repo, ASCII: o.ascii, NoColor: o.noClr,
		Filter:    watch.Filter{All: o.all, Keep: o.keep, KeepCount: o.keepCount, FailedKeep: watch.FinishedKeep},
		RunFilter: watch.RunFilter{States: o.state, Launchers: o.launchedBy, Recipes: o.recipe},
		Acks:      watch.LoadAcks(watch.AckPath(os.Getenv)),
		// The ready list's PR states come from the operator's own gh, when
		// there is one; nothing here ever holds a credential of its own.
		PRState: watch.NewPRState(watch.PRStateOptions{Disabled: o.noPRState, Timeout: prStateTimeout, Bitbucket: bitbucketPRState(lc)})}

	// The published policy, read once: it is what turns the job name a run's
	// launch.json records into the (profile, provider, account) the job was
	// deployed from. It is read here, where the database is already open and
	// the credentials are already found, and a project that has published no
	// policy — or whose node cannot be read — still gets its runs, each with
	// the job and without the triple.
	index := newProjectJobIndex(ctx, db)
	if o.once {
		rows, finished, facts, note := fetchQueuedOnce(ctx, lc, o.repo, index)
		d.Queued = func() ([]watch.QueuedRun, []watch.FinishedRun, string) { return rows, finished, note }
		d.Facts = func() watch.Facts { return facts }
		// One snapshot: the paused subtree is read here and joined to the
		// scan's facts, rather than by a reader with a goroutine and a clock
		// that would never be asked twice.
		pauses := watch.Pauses(nil)
		if nodes, err := readPauseNodes(ctx, db); err == nil {
			pauses = watch.PausesOf(nodes, facts)
		}
		d.Paused = func() watch.Pauses { return pauses }
		if id, err := orchestratorID(ctx, lc); err == nil {
			now, ok := db.ServerNow()
			if !ok {
				now = budgetNow().UTC()
			}
			if snap, err := watch.ReadOrchestrator(ctx, db, id, now); err == nil {
				d.Orchestrator = func() *watch.OrchestratorSnapshot { return &snap }
			}
		}
		return watchOnce(ctx, d, o)
	}
	ctx, cancel := context.WithCancel(ctx)
	qsrc := startQueuedSource(ctx, lc, o.repo, index)
	defer qsrc.Wait() // never return while its goroutine might still be running
	defer cancel()    // runs before Wait (LIFO): cancellation always precedes the wait
	d.Queued, d.Facts = qsrc.Get, qsrc.Facts
	// The paused subtree is read beside the bucket scan and joined to its
	// facts: a pause's resumer is a run the scan read, so the reader that has
	// the scan's own map is the one that can name it (watch.PausesOf).
	psrc := startPauseSource(ctx, db, qsrc.Facts)
	defer psrc.Wait()
	d.Paused = psrc.Get
	if id, err := orchestratorID(ctx, lc); err == nil {
		osrc := watch.StartOrchestrator(ctx, db, id)
		// Cancel here too: this defer runs before the cancel above.
		defer func() { cancel(); osrc.Wait() }()
		d.Orchestrator = osrc.Get
	}
	sup := watch.Start(ctx, db, watch.Options{Poll: o.poll, Interval: o.interval})
	d.Sup = sup
	if !o.json && !o.plain && stdinIsTerminal(d.In) && watchStdoutTTY(d.Out) {
		notes.hold()
		err := runTUI(ctx, d)
		notes.release()
		cancel()
		for range sup.Updates() { // the supervisor stops cleanly
		}
		return err
	}
	return watchStream(ctx, d, o)
}

// heldNotes is stderr, holding what is written while the screen has the terminal.
type heldNotes struct {
	mu   sync.Mutex
	w    io.Writer
	held *bytes.Buffer
}

func (h *heldNotes) Write(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.held != nil {
		return h.held.Write(p)
	}
	return h.w.Write(p)
}

func (h *heldNotes) hold() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.held = new(bytes.Buffer)
}

func (h *heldNotes) release() {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, _ = h.held.WriteTo(h.w)
	h.held = nil
}

// repoNames maps each configured repository's wire slug key to its name, the
// way `fugaro budget show` names a repository.
func repoNames(lc *localcfg.Config) map[string]string {
	names := map[string]string{}
	for name, r := range lc.Repos {
		if s, err := task.Slug(r.Provider, name); r.Provider != "" && err == nil {
			names[budget.Key(s)] = name
		}
	}
	return names
}

// emit writes one frame or document of v. The run filters --state,
// --launched-by and --recipe narrow every mode's rows, --json included, because
// they are flags a person typed. The finished-run recency window (--keep,
// --all) is the plain and interactive views' alone: --json stays unfiltered by
// it (design generic-tool §10.3: it is the machine view, and its ready[] is the
// runs bucket's own record, not a live claim about the pull request). The plain
// text frame gets the same finished-run filter the interactive screen uses, and
// the same PR-state filter on the ready list.
func (d *WatchDeps) emit(o *watchOptions, v watch.View, header bool) error {
	if d.RepoKey != "" {
		v = watch.FilterRepo(v, d.RepoKey)
	}
	// The state, launcher and recipe filters narrow both the running runs and
	// the finished rows in every mode, --json included: a flag a person typed
	// is not the recency window --json ignores (D3706).
	v = watch.FilterRuns(v, d.RunFilter)
	if o.json {
		doc := watch.BuildJSON(d.LC.Name, v)
		doc.Total.MaxParallel = maxParallelOf(d.LC)
		return json.NewEncoder(d.Out).Encode(doc)
	}
	ready := watch.ReadyRowsOf(v) // before the filter: a ready PR outlives --keep (design generic-tool §10.1)
	// The lookups start here and run in the background, so the frame is never
	// held up by a gh; a row stays listed until an answer says otherwise
	// (fail open). The result is the whole point: a live frame drops a merged
	// or closed PR from the answers already cached, and starts what is
	// missing for the frames after this one. --once is one snapshot, so it
	// waits for the answers it just started, briefly, before printing the
	// count.
	ready = d.PRState.Filter(ready)
	if o.once {
		d.PRState.Settle(prStateOnceWait)
		ready = d.PRState.Filter(ready)
	}
	filtered, _ := d.Filter.Apply(v, d.Acks.Has)
	filtered = watch.DropEmptyFinishedBlocks(filtered)
	if header {
		fmt.Fprintf(d.Out, "--- %s ---\n", v.Now.UTC().Format(time.RFC3339))
	}
	if err := watch.RenderPlain(d.Out, d.LC.Name, filtered, ready,
		watch.PlainOptions{ASCII: o.ascii, Repo: d.Repo, PRNote: d.PRState.Note()}); err != nil {
		return err
	}
	if header {
		fmt.Fprintln(d.Out)
	}
	return nil
}

// maxParallelOf is the max_parallel a launch is checked against
// (checkMaxParallel, run.go), as the --json document carries it in total: the
// selected config's own value, the one source that cap has, resolved by the
// config repos. A file that names none is resolved to the engine's default
// (20) there, and 20 is reported because that is what the launcher compares
// against: the resolved cap, not a guess. Null -- unknown -- is for a config
// this command cannot read at all.
func maxParallelOf(lc *localcfg.Config) *int {
	if lc == nil || lc.MaxParallel < 1 {
		return nil
	}
	n := lc.MaxParallel
	return &n
}

// loadPrevRepos reads yesterday's repository counters into st, which is the other
// half of the drift line's window (R6): the counters are per UTC day, so
// D2649's "a rolling day" is today and the day before (F30). A read that fails
// leaves the window empty and the line quiet -- it is a reading of counters
// this command could not get, and the frame's own subject, today's spend, was
// read either way.
func (d *WatchDeps) loadPrevRepos(ctx context.Context, st *watch.State, day int64) {
	var raw json.RawMessage
	if _, err := d.DB.Get(ctx, "spend/"+budget.DayKey(day-1)+"/repos", &raw); err != nil {
		return
	}
	st.SetPrev(raw)
}

// watchOnce prints one snapshot, read by plain GETs of the four paths the
// stream would follow.
func watchOnce(ctx context.Context, d *WatchDeps, o *watchOptions) error {
	now := budgetNow().UTC()
	st := watch.NewState()
	read := func(src watch.Source, path string) error {
		var raw json.RawMessage
		found, err := d.DB.Get(ctx, path, &raw)
		if err != nil {
			return dbErr(d.LC, err, false)
		}
		if !found {
			raw = json.RawMessage("null")
		}
		if sn, ok := d.DB.ServerNow(); ok {
			now = sn
		}
		return st.Apply(src, rtdb.Event{Type: "put", Path: "/", Data: raw}, now)
	}
	// The day comes from the database's clock once a request has seen it.
	if _, err := d.DB.Get(ctx, budget.PathProject, new(json.RawMessage)); err != nil {
		return dbErr(d.LC, err, false)
	}
	if sn, ok := d.DB.ServerNow(); ok {
		now = sn
	}
	day := budget.Day(now)
	st.SetDay(day)
	for _, p := range []struct {
		src  watch.Source
		path string
	}{
		{watch.SrcConfig, "config"},
		{watch.SrcGlobal, budget.PathSpendGlobal(day)},
		{watch.SrcRepos, "spend/" + budget.DayKey(day) + "/repos"},
		{watch.SrcAgents, "agents"},
	} {
		if err := read(p.src, p.path); err != nil {
			return err
		}
	}
	d.loadPrevRepos(ctx, st, day)
	v := watch.Build(st, now, d.Config)
	if d.Queued != nil {
		rows, finished, note := d.Queued()
		v = watch.MergeQueued(v, d.Config, rows, note, now)
		v = watch.MergeFinished(v, d.Config, finished, now)
	}
	if d.Facts != nil {
		v = watch.MergeFacts(v, d.Facts())
	}
	if d.Paused != nil {
		v = watch.MergePaused(v, d.Paused())
	}
	if d.Orchestrator != nil {
		v = watch.MergeOrchestrator(v, d.LC.Name, d.Orchestrator())
	}
	return d.emit(o, v, false)
}

// watchStream prints a frame or document for every change the supervisor
// reports, no faster than the mode allows, until ctx ends.
func watchStream(ctx context.Context, d *WatchDeps, o *watchOptions) error {
	gap := watchPlainInterval
	if o.interval > 0 {
		gap = o.interval
	}
	if o.json {
		gap = watchJSONGap
	}
	st := watch.NewState()
	var seen [4]bool
	started := time.Now()
	// prevReposDay is the day yesterday's counters were read for: the window the
	// drift line sums over is today and the day before, so it is read once per
	// day and again when the clock rolls one (F30).
	var prevReposDay int64
	var last time.Time
	var lastConn watch.ConnKind
	var lastQueued []watch.QueuedRun
	var lastFinished []watch.FinishedRun
	var lastQueuedNote string
	var lastFacts watch.Facts
	var lastPauses watch.Pauses
	var lastOrch string
	var lastHolds []string
	var lastPR uint64
	dirty := false
	for {
		var u watch.Update
		var ok bool
		select {
		case <-ctx.Done():
			return nil
		case u, ok = <-d.Sup.Updates():
			if !ok {
				return nil
			}
		}
		_ = st.Handle(u) // a bad event leaves the tree as it was
		switch {
		case u.Kind == watch.UpdEvent && (u.Ev.Type == "put" || u.Ev.Type == "patch"):
			dirty = true
			if u.Ev.Type == "put" && u.Ev.Path == "/" {
				seen[u.Src] = true
			}
		case u.Kind == watch.UpdDay || u.Kind == watch.UpdPolling:
			dirty = true
		}
		if st.Day != prevReposDay {
			prevReposDay = st.Day
			d.loadPrevRepos(ctx, st, st.Day)
		}
		v := watch.Build(st, u.Now, d.Config)
		if d.Queued != nil {
			rows, finished, note := d.Queued()
			if note != lastQueuedNote || !slices.Equal(rows, lastQueued) || !watch.FinishedRunsEqual(finished, lastFinished) {
				dirty = true
				lastQueued, lastFinished, lastQueuedNote = rows, finished, note
			}
			v = watch.MergeQueued(v, d.Config, rows, note, u.Now)
			v = watch.MergeFinished(v, d.Config, finished, u.Now)
		}
		if d.Facts != nil {
			// A run that started between two scans gains its job and its
			// launcher a scan later, with no change to any row: the map is
			// part of what a frame says, so it is part of what makes one.
			facts := d.Facts()
			if !maps.Equal(facts, lastFacts) {
				dirty, lastFacts = true, facts
			}
			v = watch.MergeFacts(v, facts)
		}
		if d.Paused != nil {
			// A pause read lands off this loop like the scan's facts, and for
			// the same reason: a run that paused between two reads gains its
			// resume instant and its resumer with no change to any row, so the
			// map is part of what a frame says and so part of what makes one.
			pauses := d.Paused()
			if !maps.Equal(pauses, lastPauses) {
				dirty, lastPauses = true, pauses
			}
			v = watch.MergePaused(v, pauses)
		}
		if d.Orchestrator != nil {
			v = watch.MergeOrchestrator(v, d.LC.Name, d.Orchestrator())
			if k := v.Orchestrator.Key(); k != lastOrch {
				dirty, lastOrch = true, k
			}
		}
		if !last.IsZero() && v.Conn.Kind != lastConn {
			dirty = true
		}
		// A hold ends by the clock, with no event to say so.
		if lines := v.HoldLines(); !slices.Equal(lines, lastHolds) {
			dirty, lastHolds = true, lines
		}
		// A PR-state answer lands off this loop; a frame again is what shows
		// the ready list without the PR it was about.
		if ver := d.PRState.Version(); ver != lastPR {
			dirty, lastPR = true, ver
		}
		refused := v.Conn.Kind == watch.ConnRefused
		ready := seen == [4]bool{true, true, true, true} || time.Since(started) >= watchFirstFrame
		if refused || (ready && dirty && (last.IsZero() || time.Since(last) >= gap)) {
			if err := d.emit(o, v, !o.json); err != nil {
				return err
			}
			last, lastConn, dirty = time.Now(), v.Conn.Kind, false
		}
		if refused {
			return dbErr(d.LC, rtdb.ErrPermission, false)
		}
	}
}

// ------------------------------------------------------------- degraded

// watchDegradedDoc is the --json document of a project without a budget
// backend: ls's document, flagged.
type watchDegradedDoc struct {
	lsDoc
	Degraded bool   `json:"degraded"`
	Notice   string `json:"notice"`
}

// runWatchDegraded shows run records only, read as ls reads them.
func runWatchDegraded(cmd *cobra.Command, o *watchOptions, lc *localcfg.Config) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	env, err := openCloudFor(ctx, lc)
	if err != nil {
		return err
	}
	defer env.Close()
	errw := cmd.ErrOrStderr()
	f := lsFilter{warn: errw}
	// The degraded mode lists runview.Row, not watch's own rows, so the three
	// filters are applied over that shape's fields; the vocabulary and the
	// matching are watch's, so a flag narrows the same way it does with a
	// budget backend.
	runFilter := watch.RunFilter{States: o.state, Launchers: o.launchedBy, Recipes: o.recipe}
	if f.slugs, err = lsSlugs(ctx, env, &lsOptions{repo: o.repo}, errw); err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	interval := watchPlainInterval
	if o.interval > 0 {
		interval = o.interval
	}
	clear := !o.once && !o.json && !o.plain && isTTY(out)
	for {
		now := watchNow()
		f.since = now.Add(-degradedSince)
		rows, err := loadRows(ctx, env, f, now)
		if err != nil {
			if o.once || ctx.Err() != nil {
				return err
			}
			// A transient failure is ridden out like live mode does: show it, retry.
			if clear {
				fmt.Fprint(out, "\x1b[H\x1b[2J")
			}
			fmt.Fprintf(out, "%s\nrun records unavailable (retrying): %s\n", degradedNotice, safetext.Strip(err.Error()))
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(interval):
			}
			continue
		}
		if !runFilter.Empty() {
			rows = slices.DeleteFunc(rows, func(r runview.Row) bool { return !runFilter.MatchesRow(r) })
		}
		if clear {
			fmt.Fprint(out, "\x1b[H\x1b[2J")
		}
		if o.json {
			err = json.NewEncoder(out).Encode(watchDegradedDoc{
				lsDoc:    lsDoc{Project: lc.Name, Runs: rows, Totals: runview.Sum(rows), Warnings: []string{}},
				Degraded: true, Notice: degradedNotice})
		} else {
			fmt.Fprintf(out, "%s\n", degradedNotice)
			err = printRows(out, lc.Name, rows, nil, now, false)
			fmt.Fprintln(out)
		}
		if err != nil || o.once {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(interval):
		}
	}
}
