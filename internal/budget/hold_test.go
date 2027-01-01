package budget_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/budget"
)

var holdNow = time.Date(2026, 12, 30, 14, 5, 0, 0, time.Local)

func TestHoldInForce(t *testing.T) {
	ms := holdNow.UnixMilli()
	for _, c := range []struct {
		h    budget.Hold
		want bool
	}{
		{budget.Hold{On: true}, true},
		{budget.Hold{On: true, Until: ms + 1}, true},
		{budget.Hold{On: true, Until: ms}, false},
		{budget.Hold{On: false, At: ms}, false},
	} {
		if got := c.h.InForce(holdNow); got != c.want {
			t.Errorf("%+v InForce = %v, want %v", c.h, got, c.want)
		}
	}
}

func TestHoldsClearSince(t *testing.T) {
	t1, t2 := holdNow.Add(-2*time.Hour), holdNow.Add(-time.Hour)
	lifted := &budget.Hold{At: t1.UnixMilli()}
	ended := &budget.Hold{On: true, Until: t2.UnixMilli()}
	on := &budget.Hold{On: true}
	for name, c := range map[string]struct {
		h    budget.Holds
		want time.Time
	}{
		"none":                 {budget.Holds{}, time.Time{}},
		"global in force":      {budget.Holds{Global: on}, holdNow},
		"latest end":           {budget.Holds{Repo: lifted, Global: ended}, t2},
		"latest end, swapped":  {budget.Holds{Repo: ended, Global: lifted}, t2},
		"repo still in force":  {budget.Holds{Repo: on, Global: lifted}, holdNow},
		"a node with no times": {budget.Holds{Global: &budget.Hold{}}, time.Time{}},
	} {
		if got := c.h.ClearSince(holdNow); !got.Equal(c.want) {
			t.Errorf("%s: ClearSince = %v, want %v", name, got, c.want)
		}
	}
}

func TestHoldsInForceProjectWins(t *testing.T) {
	g, r := &budget.Hold{On: true, Reason: "g"}, &budget.Hold{On: true, Reason: "r"}
	if h, scope := (budget.Holds{Global: g, Repo: r}).InForce(holdNow); h != g || scope != "project" {
		t.Errorf("InForce = %v %q, want the project's", h, scope)
	}
	if h, scope := (budget.Holds{Global: &budget.Hold{}, Repo: r}).InForce(holdNow); h != r || scope != "repo" {
		t.Errorf("InForce = %v %q, want the repo's", h, scope)
	}
}

func TestReadHoldsUnreadableNodeHolds(t *testing.T) {
	ctx := context.Background()
	for _, path := range []string{budget.PathHoldGlobal, budget.PathHold} {
		client, db := readKillClient(t)
		db.Set(path, "stop")
		pair, err1 := budget.ReadHolds(ctx, client, "acme/app")
		global, err2 := budget.ReadGlobalHold(ctx, client)
		all, err3 := budget.ReadAllHolds(ctx, client)
		if err1 != nil || err2 != nil || err3 != nil {
			t.Fatal(err1, err2, err3)
		}
		for name, h := range map[string]budget.Holds{"pair": pair, "global": global, "all": all.For("acme/app")} {
			if _, scope := h.InForce(holdNow); scope != "project" {
				t.Errorf("%s at %s: scope %q, want project", name, path, scope)
			}
		}
	}
}

func TestReadAllHoldsOneBadRepoNode(t *testing.T) {
	ctx := context.Background()
	client, db := readKillClient(t)
	db.Set(budget.PathHoldRepo("acme/bad"), "stop")
	db.Set(budget.PathHoldRepo("acme/other"), budget.Hold{})
	all, err := budget.ReadAllHolds(ctx, client)
	if err != nil {
		t.Fatal(err)
	}
	if _, scope := all.For("acme/bad").InForce(holdNow); scope != "repo" {
		t.Errorf("bad node: scope %q, want repo", scope)
	}
	if h, _ := all.For("acme/other").InForce(holdNow); h != nil {
		t.Errorf("other repo is held: %+v", h)
	}
	got, err := budget.ReadGlobalHold(ctx, client)
	if err != nil || got.Global != nil || got.Repo != nil {
		t.Errorf("ReadGlobalHold = %+v, %v; want nothing", got, err)
	}
}

func TestReadHoldsFailedRead(t *testing.T) {
	client, db := readKillClient(t)
	db.DenyRead(budget.PathHold)
	if _, err := budget.ReadHolds(context.Background(), client, "acme/app"); err == nil {
		t.Error("a refused read answered no hold")
	}
}

func TestSetHoldReplaces(t *testing.T) {
	ctx := context.Background()
	client, _ := readKillClient(t)
	path := budget.PathHoldRepo("acme/app")
	first := budget.Hold{On: true, By: "a", At: 1, Reason: "one", Until: 2}
	second := budget.Hold{On: true, By: "b", At: 3, Reason: "two"}
	if _, err := budget.SetHold(ctx, client, path, first); err != nil {
		t.Fatal(err)
	}
	prev, err := budget.SetHold(ctx, client, path, second)
	if err != nil || prev != first {
		t.Fatalf("prev = %+v, %v; want %+v", prev, err, first)
	}
	got, err := budget.ReadHolds(ctx, client, "acme/app")
	if err != nil || got.Repo == nil || *got.Repo != second {
		t.Errorf("after the second set: %+v, %v", got.Repo, err)
	}
}

func TestLiftHold(t *testing.T) {
	ctx := context.Background()
	client, db := readKillClient(t)
	path := budget.PathHoldGlobal
	lift := func() (budget.Hold, bool) {
		t.Helper()
		prev, lifted, err := budget.LiftHold(ctx, client, path, "dana", holdNow)
		if err != nil {
			t.Fatal(err)
		}
		return prev, lifted
	}
	node := func() string {
		b, err := json.Marshal(db.Value(path))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	want := fmt.Sprintf(`{"at":%d,"by":"dana","on":false}`, holdNow.UnixMilli())

	if _, lifted := lift(); lifted || db.Value(path) != nil {
		t.Errorf("an absent hold: lifted %v, node %v", lifted, db.Value(path))
	}

	db.Set(path, budget.Hold{On: true, Reason: "r"})
	if prev, lifted := lift(); !lifted || prev.Reason != "r" || node() != want {
		t.Errorf("in force: lifted %v, prev %+v, node %v", lifted, prev, db.Value(path))
	}

	db.Set(path, budget.Hold{On: true, Until: holdNow.UnixMilli()})
	before := node()
	if _, lifted := lift(); lifted || node() != before {
		t.Errorf("ended: lifted %v, node %v", lifted, db.Value(path))
	}

	db.Set(path, "stop")
	if _, lifted := lift(); !lifted || node() != want {
		t.Errorf("unreadable: lifted %v, node %v", lifted, db.Value(path))
	}
}

func TestHoldText(t *testing.T) {
	at, until := holdNow.UnixMilli(), holdNow.Add(2*time.Hour).UnixMilli()
	h := budget.Hold{On: true, By: "dana@example.com", At: at, Until: until, Reason: "a\x1b[31mb\n" + strings.Repeat("é", 200)}
	got := h.Text(holdNow)
	if strings.ContainsAny(got, "\x1b\n") || !strings.Contains(got, "(dana, 14:05, until 16:05)") || utf8.RuneCountInString(got) > 110 {
		t.Errorf("Text = %q", got)
	}
	if want := `"ab` + strings.Repeat("é", 48) + `" (`; !strings.HasPrefix(got, want) {
		t.Errorf("Text = %q, want the reason cut to 50 runes", got)
	}
	for want, h := range map[string]budget.Hold{
		`(dana, Dec 29 14:05, until Jan 1 14:05)`: {By: "da\x1b[2Jna", At: holdNow.AddDate(0, 0, -1).UnixMilli(), Until: holdNow.AddDate(0, 0, 2).UnixMilli()},
		`"x" (14:05)`:       {At: at, Reason: "x"},
		`"unreadable hold"`: {Reason: "unreadable hold"},
	} {
		if got := h.Text(holdNow); got != want {
			t.Errorf("Text = %q, want %q", got, want)
		}
	}
}

func TestHoldTextClipsTheSetter(t *testing.T) {
	h := budget.Hold{By: strings.Repeat("é", 200) + "@example.com"}
	if got, want := h.Text(holdNow), "("+strings.Repeat("é", 30)+")"; got != want {
		t.Errorf("Text = %q, want %q", got, want)
	}
}

// overtakenDB lets another write land before the first conditional one.
type overtakenDB struct {
	budget.KillDB
	rival func()
}

func (o *overtakenDB) PutIfMatch(ctx context.Context, path, etag string, v any) error {
	if o.rival != nil {
		o.rival()
		o.rival = nil
	}
	return o.KillDB.PutIfMatch(ctx, path, etag, v)
}

func TestLiftHoldReReadsAfterALostRace(t *testing.T) {
	ctx := context.Background()
	client, db := readKillClient(t)
	db.Set(budget.PathHoldGlobal, budget.Hold{On: true, Reason: "first"})
	raced := &overtakenDB{KillDB: client, rival: func() {
		db.Set(budget.PathHoldGlobal, budget.Hold{On: true, Reason: "second"})
	}}
	prev, lifted, err := budget.LiftHold(ctx, raced, budget.PathHoldGlobal, "dana", holdNow)
	if err != nil || !lifted || prev.Reason != "second" {
		t.Fatalf("LiftHold = %+v, %v, %v; want the second hold lifted", prev, lifted, err)
	}
	got, err := budget.ReadGlobalHold(ctx, client)
	if err != nil || got.Global == nil || got.Global.On {
		t.Errorf("after the lift: %+v, %v", got.Global, err)
	}
}

func TestSetHoldUnlessHeld(t *testing.T) {
	ctx := context.Background()
	at := holdNow.UnixMilli()
	h := budget.Hold{On: true, By: "dana", At: at, Reason: "fugaro update", Until: at + 1000}
	dead := budget.Hold{On: true, By: "ada", At: 1, Reason: "fugaro update"}
	for name, tc := range map[string]struct {
		node any
		dead *budget.Hold
		set  bool
	}{
		"absent":            {nil, nil, true},
		"lifted":            {budget.Hold{By: "ada", At: 1}, nil, true},
		"ended":             {budget.Hold{On: true, Reason: "db move", Until: at - 1}, nil, true},
		"in force":          {budget.Hold{On: true, By: "ada", At: 1, Reason: "db move"}, &dead, false},
		"undecodable":       {"stop", &dead, false},
		"the dead one":      {dead, &dead, true},
		"none known dead":   {dead, nil, false},
		"set since by else": {budget.Hold{On: true, By: "ada", At: 2, Reason: "fugaro update"}, &dead, false},
	} {
		t.Run(name, func(t *testing.T) {
			client, db := readKillClient(t)
			if tc.node != nil {
				db.Set(budget.PathHoldGlobal, tc.node)
			}
			set, err := budget.SetHoldUnlessHeld(ctx, client, budget.PathHoldGlobal, h, tc.dead, holdNow)
			if err != nil || set != tc.set {
				t.Fatalf("set = %v, %v; want %v", set, err, tc.set)
			}
			got, err := budget.ReadGlobalHold(ctx, client)
			if err != nil || got.Global == nil || (*got.Global == h) != tc.set {
				t.Errorf("the node is %+v, %v", got.Global, err)
			}
		})
	}
}

func TestLiftOwnHold(t *testing.T) {
	ctx := context.Background()
	own := budget.Hold{On: true, By: "dana", At: 5, Reason: "fugaro update", Until: 9}
	for name, tc := range map[string]struct {
		edit   func(*budget.Hold)
		lifted bool
	}{
		"own":            {func(*budget.Hold) {}, true},
		"another time":   {func(h *budget.Hold) { h.At = 6 }, false},
		"another person": {func(h *budget.Hold) { h.By = "ada" }, false},
		"another reason": {func(h *budget.Hold) { h.Reason = "db move" }, false},
	} {
		t.Run(name, func(t *testing.T) {
			client, db := readKillClient(t)
			cur := own
			tc.edit(&cur)
			db.Set(budget.PathHoldGlobal, cur)
			lifted, err := budget.LiftOwnHold(ctx, client, budget.PathHoldGlobal, own, holdNow)
			if err != nil || lifted != tc.lifted {
				t.Fatalf("lifted = %v, %v; want %v", lifted, err, tc.lifted)
			}
			want := cur
			if tc.lifted {
				want = budget.Hold{By: "dana", At: holdNow.UnixMilli()}
			}
			if got, err := budget.ReadGlobalHold(ctx, client); err != nil || got.Global == nil || *got.Global != want {
				t.Errorf("the node is %+v, %v; want %+v", got.Global, err, want)
			}
		})
	}
}
