package creds

// Who may use a pool, and what follows a pool's new name (D5122, D5128,
// docs/pool-management/reconciliation.md).
//
// The CLI calls these as well as the service, so a record is decoded for the
// fields asked about and nothing else: a newer service's field is skipped (F31),
// a bad value in a needed one refuses, naming the record.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// PathPersonalPools is the node the persons' own pools live under.
const PathPersonalPools = "creds/personal_pools"

// poolUserRunDays bounds how old a run can be and still be live: a run identity
// ends within 30 days of its mint.
const poolUserRunDays = 32

// launcherPoolKind is the source kind a designation decides.
const launcherPoolKind = "launcher-pool"

// PoolUser is a run that may use a pool, and who launched it.
type PoolUser struct {
	Run
	Launcher routing.Principal
}

// PoolUsers answers the runs that may still use a pool: live ones (a claimed
// slip inside its runtime, with no outcome) and paused ones (neither resumed nor
// cancelled). owner is nil for a shared pool, and otherwise the person whose
// own pool it is: nobody else's run can use it. A run launched and not yet
// claimed is not seen.
func PoolUsers(ctx context.Context, db DB, pool string, owner *routing.Principal, now time.Time) (live, paused []PoolUser, err error) {
	designated := func(p routing.Principal) (bool, error) {
		d, found, err := readDesignationLoose(ctx, db, DesignationPath(p))
		return found && d.Pool == pool, err
	}

	// shortcut: the whole subtree in one read; rtdb caps a response at 16 MiB
	// and the call fails closed there. Page or prune it before then.
	var slips map[string]json.RawMessage
	if _, _, err := db.GetETag(ctx, pathSlips, &slips); err != nil {
		return nil, nil, fmt.Errorf("creds: reading %s: %w", pathSlips, err)
	}
	for key, raw := range slips {
		if len(raw) == 0 || projectpolicy.IsNull(raw) {
			continue
		}
		u, uses, err := slipUses(ctx, db, raw, pool, owner, now, designated)
		if err != nil {
			return nil, nil, fmt.Errorf("creds: reading %s/%s: %w", pathSlips, key, err)
		}
		if uses {
			live = append(live, u)
		}
	}

	// shortcut: the whole subtree in one read; rtdb caps a response at 16 MiB
	// and the call fails closed there. Page or prune it before then.
	var pauses map[string]map[string]json.RawMessage
	if _, _, err := db.GetETag(ctx, pathPauses, &pauses); err != nil {
		return nil, nil, fmt.Errorf("creds: reading %s: %w", pathPauses, err)
	}
	for slugKey, runs := range pauses {
		for runKey, raw := range runs {
			if len(raw) == 0 || projectpolicy.IsNull(raw) {
				continue
			}
			u, uses, err := pauseUses(slugKey, runKey, raw, pool, owner, designated)
			if err != nil {
				return nil, nil, fmt.Errorf("creds: reading %s/%s/%s: %w", pathPauses, slugKey, runKey, err)
			}
			if uses {
				paused = append(paused, u)
			}
		}
	}
	for _, l := range [][]PoolUser{live, paused} {
		slices.SortFunc(l, func(a, b PoolUser) int {
			return slices.Compare([]string{a.Slug, a.ID}, []string{b.Slug, b.ID})
		})
	}
	return live, paused, nil
}

func pauseUses(slugKey, runKey string, raw json.RawMessage, pool string, owner *routing.Principal, designated func(routing.Principal) (bool, error)) (PoolUser, bool, error) {
	var p struct {
		Launcher     routing.Principal `json:"launcher"`
		Pool         string            `json:"pool"`
		ResolvedPool string            `json:"resolved_pool"`
		ResumedBy    string            `json:"resumed_by"`
		Cancelled    bool              `json:"cancelled"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return PoolUser{}, false, err
	}
	if p.ResumedBy != "" || p.Cancelled {
		return PoolUser{}, false, nil
	}
	if !p.Launcher.Valid() {
		return PoolUser{}, false, errors.New("it names no launcher")
	}
	if owner != nil && p.Launcher != *owner {
		return PoolUser{}, false, nil
	}
	slug, err := budget.Unkey(slugKey)
	if err != nil {
		return PoolUser{}, false, err
	}
	run, err := budget.Unkey(runKey)
	if err != nil {
		return PoolUser{}, false, err
	}
	u := PoolUser{Run: Run{Slug: slug, ID: run}, Launcher: p.Launcher}
	switch {
	case p.Pool == pool || p.ResolvedPool == pool:
		return u, true, nil
	case p.Pool == "" && p.ResolvedPool == "":
		ok, err := designated(p.Launcher)
		return u, ok, err
	}
	return PoolUser{}, false, nil
}

func slipUses(ctx context.Context, db DB, raw json.RawMessage, pool string, owner *routing.Principal, now time.Time, designated func(routing.Principal) (bool, error)) (PoolUser, bool, error) {
	var run struct {
		Slug string `json:"slug"`
		Run  string `json:"run"`
	}
	if err := json.Unmarshal(raw, &run); err != nil {
		return PoolUser{}, false, err
	}
	if run.Slug == "" || run.Run == "" {
		return PoolUser{}, false, errors.New("it names no run")
	}
	launched, dated := runLaunchDay(run.Run)
	if dated && budget.Day(now)-launched > poolUserRunDays {
		return PoolUser{}, false, nil
	}
	var sl struct {
		Launcher     routing.Principal `json:"launcher"`
		Pool         string            `json:"pool"`
		NamedPool    string            `json:"named_pool"`
		ResolvedPool string            `json:"resolved_pool"`
		Sources      []GrantSource     `json:"sources"`
		MaxRuntime   time.Duration     `json:"max_runtime"`
		ClaimHash    string            `json:"claim_hash"`
		Claimed      Claim             `json:"claimed"`
	}
	bad := json.Unmarshal(raw, &sl)
	if bad == nil {
		s := Slip{MaxRuntime: sl.MaxRuntime, ClaimHash: sl.ClaimHash, Claimed: sl.Claimed}
		if !s.Live(now) {
			return PoolUser{}, false, nil
		}
		if !sl.Launcher.Valid() {
			bad = errors.New("it names no launcher")
		}
	}
	u := PoolUser{Run: Run{Slug: run.Slug, ID: run.Run}, Launcher: sl.Launcher}
	uses := false
	if bad == nil {
		if owner != nil && sl.Launcher != *owner {
			return PoolUser{}, false, nil
		}
		uses = sl.Pool == pool || sl.NamedPool == pool || sl.ResolvedPool == pool
		byDesignation := sl.NamedPool == "" && sl.ResolvedPool == ""
		covered := false
		for _, src := range sl.Sources {
			uses = uses || src.Pool == pool
			covered = covered || src.Kind == launcherPoolKind && src.Pool == ""
		}
		if !uses && byDesignation && covered {
			ok, err := designated(sl.Launcher)
			if err != nil {
				return PoolUser{}, false, err
			}
			uses = ok
		}
		if !uses {
			return PoolUser{}, false, nil
		}
	}
	// The outcome is read only for a slip that would count: an ended run is
	// no user, whatever its slip says.
	if dated {
		ended, err := hasOutcome(ctx, db, launched, run.Slug, run.Run, now)
		if err != nil || ended {
			return PoolUser{}, false, err
		}
	}
	if bad != nil {
		return PoolUser{}, false, bad
	}
	return u, true, nil
}

// runLaunchDay is the UTC day a run id (20260926-221530-a1b2) names.
func runLaunchDay(run string) (int64, bool) {
	if len(run) < 15 {
		return 0, false
	}
	t, err := time.Parse("20060102-150405", run[:15])
	if err != nil {
		return 0, false
	}
	return budget.Day(t), true
}

// hasOutcome scans the days credsvc's Authenticator.checkLive reads, for its
// reasons: the database's clock may differ from this one by a day either way.
func hasOutcome(ctx context.Context, db DB, launched int64, slug, run string, now time.Time) (bool, error) {
	today := budget.Day(now)
	if launched >= today {
		launched = today - 1
	}
	for day := today + 1; day >= launched-1; day-- {
		var raw json.RawMessage
		path := budget.PathOutcome(day, slug, run)
		_, found, err := db.GetETag(ctx, path, &raw)
		if err != nil {
			return false, fmt.Errorf("creds: reading %s: %w", path, err)
		}
		if found {
			return true, nil
		}
	}
	return false, nil
}

// PersonalPoolNamed reports whether anyone has a pool of their own of this name.
func PersonalPoolNamed(ctx context.Context, db DB, name string) (bool, error) {
	if name == "" {
		return false, nil
	}
	var people map[string]map[string]json.RawMessage
	if _, _, err := db.GetETag(ctx, PathPersonalPools, &people); err != nil {
		return false, fmt.Errorf("creds: reading %s: %w", PathPersonalPools, err)
	}
	for _, pools := range people {
		if _, ok := pools[budget.Key(name)]; ok {
			return true, nil
		}
	}
	return false, nil
}

type looseDesignation struct {
	Project string `json:"project"`
	Pool    string `json:"pool"`
}

func readDesignationLoose(ctx context.Context, db DB, path string) (looseDesignation, bool, error) {
	var d looseDesignation
	_, found, err := db.GetETag(ctx, path, &d)
	if err != nil {
		return d, false, fmt.Errorf("creds: reading %s: %w", path, err)
	}
	return d, found, nil
}

// MoveDesignation renames the pool one principal's designation names, only
// while it names from in this project. Every other member is kept.
func MoveDesignation(ctx context.Context, db DB, principal routing.Principal, project, from, to string) (bool, error) {
	return moveDesignation(ctx, db, DesignationPath(principal), project, from, to)
}

func moveDesignation(ctx context.Context, db DB, path, project, from, to string) (bool, error) {
	for range DefaultAttempts {
		var rec map[string]json.RawMessage
		etag, found, err := db.GetETag(ctx, path, &rec)
		if err != nil {
			return false, fmt.Errorf("creds: reading %s: %w", path, err)
		}
		if !found {
			return false, nil
		}
		var d looseDesignation
		b, err := json.Marshal(rec)
		if err == nil {
			err = json.Unmarshal(b, &d)
		}
		if err != nil {
			return false, fmt.Errorf("creds: reading %s: %w", path, err)
		}
		if d.Project != project || d.Pool != from {
			return false, nil
		}
		if rec["pool"], err = json.Marshal(to); err != nil {
			return false, err
		}
		err = db.PutIfMatch(ctx, path, etag, rec)
		if errors.Is(err, rtdb.ErrPrecondition) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("creds: writing %s: %w", path, err)
		}
		return true, nil
	}
	return false, fmt.Errorf("creds: writing %s: %w", path, ErrContention)
}

// RenameDesignations moves every designation of from in this project to to.
// With keepOwn it leaves a person who has a pool of their own named from. Call
// it only once the published policy holds to.
func RenameDesignations(ctx context.Context, db DB, project, from, to string, keepOwn bool) (moved, kept int, err error) {
	if from == "" || to == "" {
		return 0, 0, ErrDesignation
	}
	var all map[string]json.RawMessage
	if _, _, err := db.GetETag(ctx, pathDesignations, &all); err != nil {
		return 0, 0, fmt.Errorf("creds: reading %s: %w", pathDesignations, err)
	}
	for key, raw := range all {
		var d looseDesignation
		if err := json.Unmarshal(raw, &d); err != nil {
			return moved, kept, fmt.Errorf("creds: reading %s/%s: %w", pathDesignations, key, err)
		}
		if d.Project != project || d.Pool != from {
			continue
		}
		if keepOwn {
			var own json.RawMessage
			path := PathPersonalPools + "/" + key + "/" + budget.Key(from)
			_, found, err := db.GetETag(ctx, path, &own)
			if err != nil {
				return moved, kept, fmt.Errorf("creds: reading %s: %w", path, err)
			}
			if found {
				kept++
				continue
			}
		}
		ok, err := moveDesignation(ctx, db, pathDesignations+"/"+key, project, from, to)
		if err != nil {
			return moved, kept, err
		}
		if ok {
			moved++
		}
	}
	return moved, kept, nil
}
