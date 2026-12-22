package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// update_budget_mode.go is D1548's consequence and T6(b): on a managed project
// `fugaro update` raises the project-wide budget mode to enforce, unless the
// installation's owner chose a mode of their own.
//
// Why it is this step's and not a command's: an absent mode is observe
// (D1548), and in observe a lease does not bite, so a default installation's
// nightly catalog-check lease (D1554) and every image build are unbounded. The
// HARD RULE says the upgrade is one command — `fugaro update` — so the raise
// happens here, at the end of the converge, in the run that would otherwise
// leave the installation observing nothing.
//
// The trigger is the RECORD of an owner's choice and never the mode's absence:
// the installation's own converge seeds `config/mode` = observe and keeps it
// ("changed only on request", internal/infra/firebasedb.go), so on every
// installation that could take a build lease the node is present and a step
// that fired on an absent mode would never fire. The writers beside the mode
// are what tell the two apart: `--budget-mode` on setup/update and `fugaro
// budget set --global --mode …` record `config/modeSet` = owner, the seed
// records nothing, and an update that raises stamps `config/modeSet` = update.
// A mode the owner sets afterwards is recorded as theirs and no later update
// touches it, ever (D1542: every way of choosing a mode is the owner's).
//
// Nothing here may fail the update. Every state that leaves the mode as it is
// — a project that is not managed, a database that is not this installation's,
// a read that did not answer, the caps being missing so that enforce would
// halt every run (D6) — is a warning or silence, and the mode is exactly what
// the run found. What each of those states means is said by the line that
// reports it, and `fugaro doctor` has a check of its own for the installation
// left in observe (doctor_budget_mode.go).
func (e *initEngine) raiseBudgetMode(ctx context.Context) {
	r, o := e.r, e.r.o
	// The door first: this is the upgrade's step, and the hook both doors
	// share is the end of the converge (init_stages.go's outcome, beside
	// D1553's self-flag). `fugaro setup` shows a plan and creates an
	// installation; the mode of one that exists is not its business.
	if o.doorName() != updateDoor.name || o.planOnly {
		return
	}
	// A run that never opened the cloud, or a project with no shared budget
	// backend at all, has no mode to raise: there is no node, nothing to
	// enforce, and the line about that installation is doctor's
	// (policy-published). The command that gives it a backend is
	// `fugaro update --firebase-project`, and this step runs at the end of
	// that very run.
	if e.c == nil || e.lc == nil || e.lc.Budget == nil || e.lc.Budget.RTDBURL == "" {
		return
	}
	// Whether this is a managed project, from the read this run already made.
	// The converge reads the two marks once for the whole run (update_managed
	// .go's gateRun) and its answer is the one every step of it uses; a run
	// whose own arguments shape the installation has no gate at all, and
	// --firebase-project is exactly that run — the one that deploys the
	// database this step writes into — so it asks the same fact itself,
	// through the engine's cached read (managedProject). A project that is not
	// managed keeps its mode exactly as it keeps every other confirmation:
	// D1553's flag is what makes such an installation managed, never this step.
	managed := r.gateUnderway()
	if r.gate == nil {
		var err error
		if managed, err = r.managedProject(ctx, e.c); err != nil {
			r.warn(fmt.Sprintf("the budget mode was left as it is: whether %s is managed could not be read (%s), and this step raises the mode on a managed project alone", safetext.Field(r.gcpProject), safetext.FieldErr(err)))
			return
		}
	}
	if !managed {
		return
	}
	db, err := newBudgetClient(ctx, e.lc.Budget.RTDBURL, e.lc.Endpoints.NoAuth)
	if err != nil {
		r.warn(fmt.Sprintf("the budget mode was left as it is: the budget database could not be opened (%s)", safetext.FieldErr(err)))
		return
	}
	// The one ownership question every writer into that database asks, before
	// anything is read out of it and before anything is written into it
	// (budgetDBUnadopted): a database that is not this installation's is not
	// this step's to change, whatever it holds.
	// Both of the predicate's answers are the same one here — the mode is left
	// as it is — so the string form is the whole of it and the error, which a
	// command turns into an exit code, is not: nothing in an update may fail
	// over this step.
	if why := budgetDBUnadopted(ctx, e.lc, infra.NewDB(db, e.lc.Name, e.lc.GCPProject, ""), "the budget mode was left as it is", selfCommand()+" update"); why != "" {
		r.warn(why)
		return
	}
	var cur string
	modeEtag, modeFound, err := db.GetETag(ctx, budget.PathMode, &cur)
	if err != nil {
		r.warn(fmt.Sprintf("the budget mode was left as it is: %s could not be read (%s)", budget.PathMode, safetext.FieldErr(err)))
		return
	}
	// D1548 again, in the one place the raise itself needs it: an absent mode
	// behaves as observe, and an installation whose mode node is absent is one
	// the raise is for as much as a seeded observe is.
	if !modeFound {
		cur = budget.ModeObserve
	}
	var set string
	setEtag, setFound, err := db.GetETag(ctx, budget.PathModeSet, &set)
	if err != nil {
		r.warn(fmt.Sprintf("the budget mode was left as it is: %s could not be read (%s)", budget.PathModeSet, safetext.FieldErr(err)))
		return
	}
	// An owner's own choice, left alone ever after — and the owner is the only
	// writer that records one, so this is the one state in which a mode that
	// is not enforce stays what it is.
	if setFound && set == budget.ChosenByOwner {
		return
	}
	// Nothing to raise. The second run over this installation reaches here,
	// which is what makes the step a no-op after the raise: it neither writes
	// nor says anything about the mode.
	if cur == budget.ModeEnforce {
		return
	}
	// Enforce compares every lease against three caps, and a side that is not
	// set halts the run rather than bounding it: the project-wide daily cap and
	// a per-run cap somewhere (D6, RequireCapsForEnforce's refusal, and the
	// runner's own Admit), and — the side the global caps do not cover — the
	// daily cap a repository's day counter is compared against, which is the
	// repository's own or the DEFAULT and never the project-wide one
	// (budget.Caps.RepoDaily, whose absence is evaluate.go's noRepoDailyCap). A database
	// with the project-wide pair alone therefore halts every repository that
	// has no daily cap of its own, which is exactly the state this step must
	// never raise into: it would stop the runs it exists to bound. Where a cap
	// is missing the step sets no mode and says which and that the installation
	// is unbounded — the caps have no writer here, they are `fugaro budget
	// set`'s, and doctor says the same line (doctor_budget_mode.go).
	//
	// The default is the side this step asks for rather than the repositories'
	// own, because it is the one that covers every repository without a cap of
	// its own: a repository the project adds later included, which holding each
	// repository to a cap of its own would leave uncapped and halting.
	var caps budget.GlobalCaps
	capsFound, err := db.Get(ctx, budget.PathCapsGlobal, &caps)
	if err != nil {
		r.warn(fmt.Sprintf("the budget mode was left as it is: %s could not be read (%s), and enforce on a database whose caps are unknown would halt every run", budget.PathCapsGlobal, safetext.FieldErr(err)))
		return
	}
	var defaults budget.DefaultCaps
	defaultsFound, err := db.Get(ctx, budget.PathCapsDefaults, &defaults)
	if err != nil {
		r.warn(fmt.Sprintf("the budget mode was left as it is: %s could not be read (%s), and enforce on a database whose caps are unknown would halt every run", budget.PathCapsDefaults, safetext.FieldErr(err)))
		return
	}
	var missing []string
	if !capsFound || caps.DailyMicros == nil {
		missing = append(missing, "dailyMicros in "+budget.PathCapsGlobal)
	}
	if !capsFound || caps.PerRunMicros == nil {
		missing = append(missing, "perRunMicros in "+budget.PathCapsGlobal)
	}
	if !defaultsFound || defaults.RepoDailyMicros == nil {
		missing = append(missing, "repoDailyMicros in "+budget.PathCapsDefaults+" (the daily cap a repository without one of its own is compared against)")
	}
	if len(missing) > 0 {
		r.warn(fmt.Sprintf("the budget mode stays %s on this managed project: enforce compares every lease against caps that are not set — %s — and neither setup nor update seeds them, so the installation is unbounded until it has them (nothing bounds how many image builds run) and raising the mode now would halt the lease whose cap is missing. Set them with `fugaro budget set --global --daily <usd> --per-run <usd>` and `fugaro budget set --defaults --daily <usd>`; the next `fugaro update` raises the mode itself",
			cur, strings.Join(missing, ", ")))
		return
	}
	// The mode first and the record after it, because the two halves fail in
	// opposite directions: a mode raised with the record missing leaves an
	// installation the next update finds already enforcing and says nothing
	// about, while a record written first would mark the owner's own choice
	// beside a mode the raise then failed to change — and no later update
	// would ever raise it.
	if err := db.PutIfMatch(ctx, budget.PathMode, modeEtag, budget.ModeEnforce); err != nil {
		r.warn(fmt.Sprintf("the budget mode was left as it is: writing %s failed (%s)", budget.PathMode, safetext.FieldErr(err)))
		return
	}
	if err := db.PutIfMatch(ctx, budget.PathModeSet, setEtag, budget.ChosenByUpdate); err != nil {
		r.warn(fmt.Sprintf("the budget mode is %s, but %s could not be written (%s): the next update finds the mode already raised and writes nothing, and `fugaro budget set --global --mode …` records the owner's own choice beside it",
			budget.ModeEnforce, budget.PathModeSet, safetext.FieldErr(err)))
		return
	}
	fmt.Fprintf(r.screen(), "budget mode: %s -> %s: the caps now bound the runs; to keep your own mode: fugaro budget set --global --mode observe\n", cur, budget.ModeEnforce)
	return
}

// The caps a launcher-pool chain gets when none is set (D4769): a person's
// subscription is offered first, so the paid tail behind it is bounded.
const (
	microsPerUSD              = 1_000_000
	launcherPoolPerRunUSD     = 5
	launcherPoolDailyUSD      = 50
	launcherPoolRepoDailyUSD  = 20
	launcherPoolCapsStillLine = "budget caps: $5 a run, $50 a day, $20 a day per repository, set by update; keep or change them with `fugaro budget set`"
)

// enforceBudgetForLauncherPool makes the budget enforce, so that a chain that
// pays behind `launcher-pool` passes R17, and answers "" when it does. Any other
// answer is the cause the caller skips the insert for; nothing here fails an
// update.
//
// The database is written first and in one Patch (mode, caps, both records), so
// a failed write leaves nothing half done and the mode never lands without the
// caps that keep enforce from halting every run (D6). lc.Budget follows, so the
// same update publishes it.
func (e *initEngine) enforceBudgetForLauncherPool(ctx context.Context) string {
	r, lc := e.r, e.lc
	if r.o.planOnly {
		return "this is a plan"
	}
	if lc == nil || lc.Budget == nil || lc.Budget.RTDBURL == "" {
		return "the project has no budget database"
	}
	if m := lc.Budget.Mode; m != "" && m != budget.ModeEnforce {
		return fmt.Sprintf("budget.mode is %s in the local config", safetext.Field(m))
	}
	managed := false
	if r.gate != nil {
		managed = r.gateUnderway()
	} else if m, err := r.managedProject(ctx, e.c); err != nil {
		return fmt.Sprintf("whether the project is managed could not be read (%s)", safetext.FieldErr(err))
	} else {
		managed = m
	}
	if !managed {
		return "the project is not managed"
	}
	db, err := newBudgetClient(ctx, lc.Budget.RTDBURL, lc.Endpoints.NoAuth)
	if err != nil {
		return fmt.Sprintf("the budget database could not be opened (%s)", safetext.FieldErr(err))
	}
	if why := budgetDBUnadopted(ctx, lc, infra.NewDB(db, lc.Name, lc.GCPProject, ""), "the budget was left as it is", selfCommand()+" update"); why != "" {
		return why
	}
	// One read of the whole config node and one conditional write of it, so a
	// concurrent `fugaro budget set` is never overwritten by what was read before it.
	var cfg map[string]any
	etag, found, err := getETagNumbers(ctx, db, "config", &cfg)
	if err != nil {
		return fmt.Sprintf("config could not be read (%s)", safetext.FieldErr(err))
	}
	if !found || cfg == nil {
		cfg = map[string]any{}
	}
	str := func(k string) string { s, _ := cfg[k].(string); return s }
	mode, set, capsSet := str("mode"), str("modeSet"), str("capsSet")
	hasCap := func(node, k string) bool {
		caps, _ := cfg["caps"].(map[string]any)
		n, _ := caps[node].(map[string]any)
		return n[k] != nil
	}
	if set == budget.ChosenByOwner && mode != budget.ModeEnforce {
		return "an owner chose the budget mode; to enforce: fugaro budget set --global --mode enforce"
	}
	capsList := []struct {
		node, key string
		usd       budget.Micros
		name      string
	}{
		{"global", "perRunMicros", launcherPoolPerRunUSD, "$5 a run"},
		{"global", "dailyMicros", launcherPoolDailyUSD, "$50 a day"},
		{"defaults", "repoDailyMicros", launcherPoolRepoDailyUSD, "$20 a day per repository"},
	}
	var wrote []string
	for _, c := range capsList {
		if !hasCap(c.node, c.key) {
			wrote = append(wrote, c.name)
		}
	}
	if mode != budget.ModeEnforce || len(wrote) > 0 {
		if mode != budget.ModeEnforce {
			cfg["mode"], cfg["modeSet"] = budget.ModeEnforce, budget.ChosenByUpdate
		}
		caps, _ := cfg["caps"].(map[string]any)
		if caps == nil {
			caps = map[string]any{}
			cfg["caps"] = caps
		}
		for _, c := range capsList {
			if hasCap(c.node, c.key) {
				continue
			}
			n, _ := caps[c.node].(map[string]any)
			if n == nil {
				n = map[string]any{}
				caps[c.node] = n
			}
			n[c.key] = int64(c.usd) * microsPerUSD
		}
		if len(wrote) > 0 && capsSet != budget.ChosenByOwner {
			cfg["capsSet"] = budget.ChosenByUpdate
		}
		if err := db.PutIfMatch(ctx, "config", etag, cfg); err != nil {
			if errors.Is(err, rtdb.ErrPrecondition) {
				return "the budget changed while update read it"
			}
			return fmt.Sprintf("writing the budget failed (%s)", safetext.FieldErr(err))
		}
		if mode != budget.ModeEnforce {
			fmt.Fprintf(r.screen(), "budget mode: %s -> %s: a chain that pays behind launcher-pool needs the caps\n", orObserve(mode), budget.ModeEnforce)
		}
		if len(wrote) > 0 {
			fmt.Fprintf(r.screen(), "budget caps: %s\n", strings.Join(wrote, ", "))
		}
		fmt.Fprintln(r.screen(), "a running run meets the caps at its next lease")
	}
	lc.Budget.Mode = budget.ModeEnforce
	if lc.Budget.PerRunUSD <= 0 {
		lc.Budget.PerRunUSD = launcherPoolPerRunUSD
	}
	return ""
}

func orObserve(mode string) string {
	if mode == "" {
		return budget.ModeObserve
	}
	return mode
}

// capsStillUpdates adds the caps update seeded to the summary's To do for as
// long as no owner has written one (R13a).
func (e *initEngine) capsStillUpdates(ctx context.Context) {
	lc := e.lc
	if lc == nil || lc.Budget == nil || lc.Budget.RTDBURL == "" {
		return
	}
	db, err := newBudgetClient(ctx, lc.Budget.RTDBURL, lc.Endpoints.NoAuth)
	if err != nil {
		return
	}
	var capsSet string
	if found, err := db.Get(ctx, budget.PathCapsSet, &capsSet); err == nil && found && capsSet == budget.ChosenByUpdate {
		e.r.owe(launcherPoolCapsStillLine)
	}
}

// getETagNumbers is GetETag with whole numbers kept whole: a map[string]any
// decoded the usual way turns a micro-dollar cap into a float on the way back.
func getETagNumbers(ctx context.Context, db *rtdb.Client, path string, out *map[string]any) (string, bool, error) {
	var raw json.RawMessage
	etag, found, err := db.GetETag(ctx, path, &raw)
	if err != nil || !found {
		return etag, false, err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	return etag, true, d.Decode(out)
}
