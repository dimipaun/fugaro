package creds

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

var (
	puNow   = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	puAnn   = routing.Principal{Kind: routing.PrincipalPerson, ID: "100"}
	puBob   = routing.Principal{Kind: routing.PrincipalPerson, ID: "200"}
	puToday = puNow.Format("20060102-150405")
)

func puDB(t *testing.T) (*gcpfake.RTDB, DB) {
	t.Helper()
	f := gcpfake.NewRTDB(t)
	c, err := rtdb.New(f.URL, rtdb.Auth{IDToken: func() string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	return f, c
}

func puSlip(run string, who routing.Principal, extra map[string]any) map[string]any {
	m := map[string]any{"slug": "acme-app", "run": run, "launcher": who, "max_runtime": int64(time.Hour),
		"claim_hash": "h", "claimed": map[string]any{"account": "x", "at": puNow}}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func puUsers(t *testing.T, db DB, pool string, owner *routing.Principal) (live, paused []string) {
	t.Helper()
	l, p, err := PoolUsers(context.Background(), db, pool, owner, puNow)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range l {
		live = append(live, u.ID)
	}
	for _, u := range p {
		paused = append(paused, u.ID)
	}
	return live, paused
}

func TestPoolUsersFindsARunByEveryNameItHas(t *testing.T) {
	f, db := puDB(t)
	for i, extra := range []map[string]any{
		{"pool": "p"}, {"named_pool": "p"}, {"resolved_pool": "p"},
		{"sources": []any{map[string]any{"kind": "pool", "pool": "p"}}},
		{"pool": "q"},
	} {
		run := puToday + "-000" + string(rune('0'+i))
		f.Set("creds/slips/s"+string(rune('0'+i)), puSlip(run, puAnn, extra))
	}
	live, _ := puUsers(t, db, "p", nil)
	if len(live) != 4 {
		t.Errorf("live %v, want 4", live)
	}
	if live, _ := puUsers(t, db, "p", &puBob); len(live) != 0 {
		t.Errorf("another's runs counted: %v", live)
	}
}

func TestPoolUsersFindsARunByItsDesignation(t *testing.T) {
	f, db := puDB(t)
	covers := map[string]any{"sources": []any{map[string]any{"kind": "launcher-pool", "pool": ""}}}
	f.Set("creds/slips/a", puSlip(puToday+"-aaaa", puAnn, covers))
	f.Set("creds/slips/b", puSlip(puToday+"-bbbb", puBob, covers))
	f.Set(DesignationPath(puAnn), routing.Designation{Principal: puAnn, Project: "x", Pool: "p"})
	if live, _ := puUsers(t, db, "p", nil); !reflect.DeepEqual(live, []string{puToday + "-aaaa"}) {
		t.Errorf("live %v", live)
	}
}

func TestPoolUsersFindsAPauseByItsDesignation(t *testing.T) {
	f, db := puDB(t)
	f.Set(PathPause("acme-app", "r1"), map[string]any{"launcher": puAnn})
	f.Set(PathPause("acme-app", "r2"), map[string]any{"launcher": puBob, "resolved_pool": "p"})
	f.Set(DesignationPath(puAnn), routing.Designation{Principal: puAnn, Project: "x", Pool: "p"})
	if _, paused := puUsers(t, db, "p", nil); !reflect.DeepEqual(paused, []string{"r1", "r2"}) {
		t.Errorf("paused %v", paused)
	}
}

func TestPoolUsersLeavesOutWhatEnded(t *testing.T) {
	f, db := puDB(t)
	p := map[string]any{"pool": "p"}
	done := puToday + "-dddd"
	f.Set("creds/slips/outcome", puSlip(done, puAnn, p))
	f.Set(budget.PathOutcome(budget.Day(puNow), "acme-app", done), map[string]any{"status": "done"})
	f.Set("creds/slips/expired", puSlip(puToday+"-eeee", puAnn, map[string]any{"pool": "p", "claimed": map[string]any{"at": puNow.Add(-2 * time.Hour)}}))
	f.Set("creds/slips/unclaimed", map[string]any{"slug": "acme-app", "run": puToday + "-ffff", "launcher": puAnn, "pool": "p"})
	f.Set("creds/slips/old", puSlip("20260101-000000-0000", puAnn, p))
	f.Set(PathPause("acme-app", "resumed"), map[string]any{"launcher": puAnn, "pool": "p", "resumed_by": "next"})
	f.Set(PathPause("acme-app", "cancelled"), map[string]any{"launcher": puAnn, "pool": "p", "cancelled": true})
	if live, paused := puUsers(t, db, "p", nil); len(live)+len(paused) != 0 {
		t.Errorf("live %v paused %v, want none", live, paused)
	}
}

func TestPoolUsersRefusesABadNeededField(t *testing.T) {
	for path, v := range map[string]any{
		"creds/slips/bad":            puSlip(puToday+"-aaaa", puAnn, map[string]any{"pool": 7}),
		PathSlip("nolauncher"):       puSlip(puToday+"-aaaa", routing.Principal{}, map[string]any{"pool": "p"}),
		PathSlip("norun"):            map[string]any{"pool": "p"},
		PathPause("acme-app", "bad"): map[string]any{"launcher": puAnn, "cancelled": "yes"},
	} {
		f, db := puDB(t)
		f.Set(path, v)
		_, _, err := PoolUsers(context.Background(), db, "p", nil, puNow)
		if err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("%s: %v, want a refusal naming the record", path, err)
		}
	}
}

func TestPoolUsersSkipsAFieldItDoesNotKnow(t *testing.T) {
	f, db := puDB(t)
	f.Set("creds/slips/a", puSlip(puToday+"-aaaa", puAnn, map[string]any{"pool": "p", "newer": 1}))
	f.Set(PathPause("acme-app", "r"), map[string]any{"launcher": puAnn, "pool": "p", "newer": 1})
	if live, paused := puUsers(t, db, "p", nil); len(live) != 1 || len(paused) != 1 {
		t.Errorf("live %v paused %v", live, paused)
	}
}

func TestPersonalPoolNamed(t *testing.T) {
	f, db := puDB(t)
	f.Set(PathPersonalPools+"/100/"+budget.Key("a.b"), map[string]any{"pool": "a.b"})
	for name, want := range map[string]bool{"a.b": true, "other": false} {
		got, err := PersonalPoolNamed(context.Background(), db, name)
		if err != nil || got != want {
			t.Errorf("%q: %v %v", name, got, err)
		}
	}
}

func TestRenameDesignationsKeepOwn(t *testing.T) {
	for _, keep := range []bool{true, false} {
		f, db := puDB(t)
		f.Set(DesignationPath(puAnn), map[string]any{"principal": puAnn, "project": "x", "pool": "old", "newer": "kept"})
		f.Set(DesignationPath(puBob), routing.Designation{Principal: puBob, Project: "x", Pool: "old"})
		f.Set(PathPersonalPools+"/200/old", map[string]any{"pool": "old"})
		f.Set("creds/designations/300", routing.Designation{Principal: puBob, Project: "y", Pool: "old"})
		moved, kept, err := RenameDesignations(context.Background(), db, "x", "old", "new", keep)
		wantMoved, wantKept, bob := 2, 0, "new"
		if keep {
			wantMoved, wantKept, bob = 1, 1, "old"
		}
		if err != nil || moved != wantMoved || kept != wantKept {
			t.Fatalf("keep %v: %d %d %v", keep, moved, kept, err)
		}
		ann := f.Value(DesignationPath(puAnn)).(map[string]any)
		if ann["pool"] != "new" || ann["newer"] != "kept" {
			t.Errorf("ann %v", ann)
		}
		if got := f.Value(DesignationPath(puBob)).(map[string]any)["pool"]; got != bob {
			t.Errorf("keep %v: bob %v", keep, got)
		}
	}
}
