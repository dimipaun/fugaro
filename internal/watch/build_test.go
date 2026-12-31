package watch

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

var t0 = time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)

func ms(t time.Time) int64 { return t.UnixMilli() }

const usd = budget.Micros(1_000_000)

func put(t *testing.T, s *State, src Source, path, data string, at time.Time) {
	t.Helper()
	if err := s.Apply(src, rtdb.Event{Type: "put", Path: path, Data: json.RawMessage(data)}, at); err != nil {
		t.Fatal(err)
	}
}

func newState(t *testing.T) *State {
	s := NewState()
	s.SetDay(budget.Day(t0))
	return s
}

func agent(repo, title string, extra string) string {
	return agentAt(repo, title, t0.Add(-10*time.Minute), extra)
}

func agentAt(repo, title string, start time.Time, extra string) string {
	return fmt.Sprintf(`{"repo":%q,"title":%q,"requestedBy":"a@b.c","startedAt":%d,"updatedAt":%d%s}`,
		repo, title, ms(start), ms(t0), extra)
}

// TestBuildFlatOrder: Build gives one flat run list across repositories
// (View.Runs, D3704), in the order sortRuns gives a single block, so two
// repositories' runs interleave by when they began rather than staying
// grouped. A run names the repository it writes and its read-only context
// repositories (AllRepos, C-REPOS), and the kill switch of the repository it
// is in rides its own row (RepoKilled), since the flat frame draws no
// per-repository banner.
func TestBuildFlatOrder(t *testing.T) {
	s := newState(t)
	put(t, s, SrcAgents, "/", `{
	 "acme%2Fapp":{"r2":`+agentAt("acme/app", "second", t0.Add(-8*time.Minute), `,"auth":"api-key","spent":2000000`)+`,"r1":`+agentAt("acme/app", "first", t0.Add(-10*time.Minute), `,"coder":"opus","reviewer":"sonnet","round":2,"stage":"coding","verify":"tests","contextRepos":["acme/web","acme/db"]`)+`},
	 "lib":{"x":`+agentAt("lib", "t", t0.Add(-9*time.Minute), "")+`}}`, t0)
	put(t, s, SrcRepos, "/", `{"acme%2Fapp":{"counted":3000000,"spent":2000000},"lib":{"spent":500000}}`, t0)
	put(t, s, SrcGlobal, "/", `{"counted":4000000,"spent":2500000,"notional":100}`, t0)
	put(t, s, SrcConfig, "/", `{"mode":"enforce","caps":{"global":{"dailyMicros":10000000},"defaults":{"repoDailyMicros":6000000},"repos":{"lib":{"dailyMicros":1000000}}},"kill":{"repos":{"lib":{"on":true}}}}`, t0)
	v := Build(s, t0, Config{})
	if v.Mode != "enforce" || v.Day != "2026-10-03" {
		t.Fatalf("mode/day %q %q", v.Mode, v.Day)
	}
	blocks := map[string]RepoBlock{}
	for _, b := range v.Repos {
		blocks[b.Slug] = b
	}
	if len(v.Repos) != 2 || blocks["acme%2Fapp"].Name != "acme/app" || blocks["lib"].Name != "lib" {
		t.Fatalf("repos %+v", v.Repos)
	}

	// One flat list: app's two runs interleave with lib's, and no repository
	// groups them.
	runs := v.Runs()
	got := make([]string, 0, len(runs))
	for _, r := range runs {
		got = append(got, r.Slug+"/"+r.Run)
	}
	if want := []string{"acme%2Fapp/r1", "lib/x", "acme%2Fapp/r2"}; !slices.Equal(got, want) {
		t.Fatalf("flat order = %v, want %v", got, want)
	}

	// The first run names its repositories: the one it writes, then its
	// context repositories.
	if r := runs[0]; r.Repo != "acme/app" || !slices.Equal(r.AllRepos, []string{"acme/app", "acme/web", "acme/db"}) {
		t.Fatalf("r1 repos = %q %v", r.Repo, r.AllRepos)
	}
	if runs[0].RepoKilled {
		t.Fatalf("an unkilled repository's run carries the kill flag: %+v", runs[0])
	}
	// A run of a killed repository says so on its own row.
	if r := runs[1]; !r.RepoKilled || r.Repo != "lib" {
		t.Fatalf("lib run = %+v", r)
	}

	a := blocks["acme%2Fapp"]
	if len(a.Runs) != 2 || a.Runs[0].Run != "r1" || a.Runs[1].Run != "r2" {
		t.Fatalf("runs %+v", a.Runs)
	}
	r1 := a.Runs[0]
	if r1.Round != "2" || r1.Stage != "coding" || r1.Models != "opus / sonnet" || r1.Verify != "tests" {
		t.Fatalf("r1 %+v", r1)
	}
	if a.Bar.Cap != 6*usd || !a.Bar.Has || int(a.Bar.Percent) != 50 {
		t.Fatalf("default cap bar %+v", a.Bar)
	}
	if lib := blocks["lib"]; lib.Bar.Cap != usd || int(lib.Bar.Percent) != 0 && lib.Bar.Used != 0 {
		t.Fatalf("lib bar %+v", lib.Bar)
	}
	p := v.Project
	if p.Runs != 3 || p.Counted != 4*usd || p.Bar.Cap != 10*usd {
		t.Fatalf("project %+v", p)
	}
	if p.RunHours < 0.44 || p.RunHours > 0.46 { // 10 + 9 + 8 min
		t.Fatalf("run hours %v", p.RunHours)
	}
}

// A run's contextRepos are written by the run itself into its registry entry
// (C-REPOS's writer side), so they are untrusted like every other
// database-derived string and allRepos sanitises each one: an escape sequence
// in a context repository never reaches a REPOS cell.
//
// Mutation caught: dropping clean() from allRepos, which leaves the raw
// escape in AllRepos and fails the equality below.
func TestBuildSanitizesContextRepos(t *testing.T) {
	s := newState(t)
	put(t, s, SrcAgents, "/", `{"acme%2Fapp":{"r1":`+agent("acme/app", "t", `,"contextRepos":["acme/\u001b[2Jweb","acme/db"]`)+`}}`, t0)
	v := Build(s, t0, Config{})
	runs := v.Runs()
	if len(runs) != 1 {
		t.Fatalf("runs %+v", runs)
	}
	if want := []string{"acme/app", "acme/web", "acme/db"}; !slices.Equal(runs[0].AllRepos, want) {
		t.Fatalf("AllRepos = %q, want the sanitised %q", runs[0].AllRepos, want)
	}
}

func TestCapBarMissingCap(t *testing.T) {
	s := newState(t)
	put(t, s, SrcRepos, "/", `{"r":{"counted":5000000}}`, t0)
	put(t, s, SrcGlobal, "/", `{"counted":5000000}`, t0)
	v := Build(s, t0, Config{})
	if v.Project.Bar.Has || v.Repos[0].Bar.Has {
		t.Fatalf("no cap must not be a bar: %+v %+v", v.Project.Bar, v.Repos[0].Bar)
	}
	// A zero cap is a cap (everything is over it), not "no cap".
	put(t, s, SrcConfig, "/", `{"caps":{"global":{"dailyMicros":0}}}`, t0)
	if b := Build(s, t0, Config{}).Project.Bar; !b.Has || b.Percent < 100 {
		t.Fatalf("zero cap %+v", b)
	}
}

func TestNotionalNeverInCapBar(t *testing.T) {
	s := newState(t)
	put(t, s, SrcRepos, "/", `{"r":{"counted":1000000,"spent":1000000,"notional":9000000}}`, t0)
	put(t, s, SrcGlobal, "/", `{"counted":1000000,"spent":1000000,"notional":9000000}`, t0)
	put(t, s, SrcConfig, "/", `{"caps":{"global":{"dailyMicros":10000000},"defaults":{"repoDailyMicros":10000000}}}`, t0)
	put(t, s, SrcAgents, "/", `{"r":{"o":`+agent("r", "t", `,"auth":"oauth","spent":9000000`)+`}}`, t0)
	v := Build(s, t0, Config{})
	for _, b := range []Bar{v.Project.Bar, v.Repos[0].Bar} {
		if b.Used != usd || int(b.Percent) != 10 {
			t.Fatalf("bar %+v includes notional", b)
		}
	}
	if v.Repos[0].Notional != 9*usd || v.Project.Notional != 9*usd {
		t.Fatal("notional must still be reported")
	}
	if r := v.Repos[0].Runs[0]; !r.Notional || r.Spent != 9*usd {
		t.Fatalf("oauth run %+v", r)
	}
}

func spend(t *testing.T, s *State, at time.Time, spent int64) {
	put(t, s, SrcGlobal, "/", fmt.Sprintf(`{"spent":%d}`, spent), at)
}

func TestBurnWindow(t *testing.T) {
	min := func(n float64) time.Time { return t0.Add(time.Duration(n * float64(time.Minute))) }
	s := newState(t)

	// Empty window.
	if _, ok := s.Burn("", t0); ok {
		t.Fatal("no samples, no rate")
	}
	spend(t, s, min(0), 0)
	if _, ok := s.Burn("", min(0.5)); ok {
		t.Fatal("first 60 s show no rate")
	}
	spend(t, s, min(2), 2_000_000)
	if per, ok := s.Burn("", min(2)); !ok || per != 1_000_000 {
		t.Fatalf("rate %v %v, want $1/min", per, ok)
	}
	// A flat stretch dilutes the rate: the window ends at now.
	if per, ok := s.Burn("", min(4)); !ok || per != 500_000 {
		t.Fatalf("flat rate %v %v", per, ok)
	}
	// Samples older than five minutes leave the window.
	spend(t, s, min(8), 2_000_000)
	spend(t, s, min(9), 4_000_000)
	// Window at minute 9 holds the samples of minutes 8 and 9: $2 in 1 min.
	if per, ok := s.Burn("", min(9)); !ok || per != 2_000_000 {
		t.Fatalf("windowed rate %v %v", per, ok)
	}

	// A counter that goes back (midnight, a rewrite) restarts the window;
	// it is never a negative rate.
	spend(t, s, min(10), 100)
	if per, ok := s.Burn("", min(10.5)); ok {
		t.Fatalf("after a reset: %v", per)
	}
	if per, ok := s.Burn("", min(12)); !ok || per < 0 {
		t.Fatalf("after warmup: %v %v", per, ok)
	}

	// New day and reconnect start empty.
	s.SetDay(s.Day + 1)
	if _, ok := s.Burn("", min(13)); ok {
		t.Fatal("SetDay clears the window")
	}
	spend(t, s, min(13), 1)
	s.Reconnected()
	if _, ok := s.Burn("", min(20)); ok {
		t.Fatal("Reconnected clears the window")
	}
}

func TestBurnFast(t *testing.T) {
	s := newState(t)
	put(t, s, SrcConfig, "/", `{"caps":{"global":{"dailyMicros":80000000}}}`, t0) // $10/h default alert
	put(t, s, SrcAgents, "/", `{"lib":{"x":`+agent("lib", "t", "")+`}}`, t0)      // a live run: burn is shown
	spend(t, s, t0, 0)
	spend(t, s, t0.Add(2*time.Minute), 4_000_000) // $2/min = $120/h
	v := Build(s, t0.Add(2*time.Minute), Config{})
	if !v.Project.Burn.Known || !v.Project.Burn.Fast {
		t.Fatalf("%+v", v.Project.Burn)
	}
	hi := 200 * usd
	if Build(s, t0.Add(2*time.Minute), Config{BurnAlertPerHour: &hi}).Project.Burn.Fast {
		t.Fatal("configured alert ignored")
	}
	// No cap, no alert: never fast.
	s2 := newState(t)
	put(t, s2, SrcAgents, "/", `{"lib":{"x":`+agent("lib", "t", "")+`}}`, t0)
	spend(t, s2, t0, 0)
	spend(t, s2, t0.Add(2*time.Minute), 4_000_000)
	if Build(s2, t0.Add(2*time.Minute), Config{}).Project.Burn.Fast {
		t.Fatal("fast without a cap")
	}
}

func TestStuckClassification(t *testing.T) {
	at := func(d time.Duration) int64 { return ms(t0.Add(d)) }
	tests := []struct {
		name  string
		extra string // entry JSON fields
		upd   time.Duration
		want  Health
		dl    Deadline
	}{
		{"fresh", ``, -10 * time.Second, HealthOK, DeadlineOK},
		{"edge 60s is ok", ``, -60 * time.Second, HealthOK, DeadlineOK},
		{"silent", ``, -61 * time.Second, HealthSilent, DeadlineOK},
		{"edge 180s silent", ``, -180 * time.Second, HealthSilent, DeadlineOK},
		{"lost", ``, -181 * time.Second, HealthLost, DeadlineOK},
		{"amber at 80%", fmt.Sprintf(`,"stageStartedAt":%d,"stageDeadline":%d`, at(-81*time.Second), at(19*time.Second)), 0, HealthOK, DeadlineNear},
		{"not yet amber", fmt.Sprintf(`,"stageStartedAt":%d,"stageDeadline":%d`, at(-79*time.Second), at(21*time.Second)), 0, HealthOK, DeadlineOK},
		{"over", fmt.Sprintf(`,"stageStartedAt":%d,"stageDeadline":%d`, at(-200*time.Second), at(-time.Second)), 0, HealthOK, DeadlineOver},
		{"deadline without stage start", fmt.Sprintf(`,"stageDeadline":%d`, at(time.Hour)), 0, HealthOK, DeadlineOK},
		{"over without stage start", fmt.Sprintf(`,"stageDeadline":%d`, at(-time.Second)), 0, HealthOK, DeadlineOver},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newState(t)
			e := fmt.Sprintf(`{"repo":"r","requestedBy":"x","startedAt":%d,"updatedAt":%d%s}`, at(-time.Hour), at(tt.upd), tt.extra)
			put(t, s, SrcAgents, "/", `{"r":{"a":`+e+`}}`, t0)
			r := Build(s, t0, Config{}).Repos[0].Runs[0]
			if r.Health != tt.want || r.Deadline != tt.dl {
				t.Fatalf("got health %v deadline %v, want %v %v", r.Health, r.Deadline, tt.want, tt.dl)
			}
		})
	}
	// No heartbeat yet: judged from the start.
	s := newState(t)
	put(t, s, SrcAgents, "/", fmt.Sprintf(`{"r":{"a":{"repo":"r","requestedBy":"x","startedAt":%d}}}`, at(-5*time.Minute)), t0)
	if r := Build(s, t0, Config{}).Repos[0].Runs[0]; r.Health != HealthLost {
		t.Fatalf("no updatedAt: %v", r.Health)
	}
	// No timestamps at all: no flag.
	s = newState(t)
	put(t, s, SrcAgents, "/", `{"r":{"a":{"repo":"r","requestedBy":"x"}}}`, t0)
	if r := Build(s, t0, Config{}).Repos[0].Runs[0]; r.Health != HealthOK || r.HasAge {
		t.Fatalf("no timestamps: %+v", r)
	}
}

func TestHostileTitlesSanitized(t *testing.T) {
	hostile := []string{
		"a\x1b[2Jb", "a\x1b]52;c;ZXZpbA==\x07b", "a\x1b]8;;http://x\x1b\\link\x1b]8;;\x1b\\", "a\u009b2Jb",
		"x‮evil", "a​b", "line1\nline2", "a\rb", "a\x00b", "bad\xffutf",
		strings.Repeat("A", 10_000), strings.Repeat("\x1b[31m", 3000) + "z", strings.Repeat("é", 10_000),
	}
	for i, h := range hostile {
		s := newState(t)
		entry := func(f string) string {
			j, _ := json.Marshal(h)
			return fmt.Sprintf(`{"repo":%s,"title":%s,"stage":%s,"verify":%s,"coder":%s,"reviewer":%s,"auth":%s,"halted":%s,"requestedBy":"x"}`, j, j, j, j, j, j, j, j)
		}
		j, _ := json.Marshal(h)
		put(t, s, SrcAgents, "/", fmt.Sprintf(`{%s:{%s:%s}}`, j2(h), j2(h), entry("")), t0)
		put(t, s, SrcConfig, "/", fmt.Sprintf(`{"kill":{"global":{"on":true,"by":%s,"reason":%s,"at":1},"repos":{%s:{"on":true,"by":%s,"reason":%s}}},"mode":%s}`, j, j, j2(h), j, j, j), t0)
		s.Apply(SrcConfig, rtdb.Event{Type: "error", Err: errors.New(h)}, t0)
		v := Build(s, t0, Config{})

		var all []string
		all = append(all, v.Mode, v.Conn.Reason, v.Project.Kill.By, v.Project.Kill.Reason)
		for _, b := range v.Repos {
			all = append(all, b.Name, b.Kill.By, b.Kill.Reason) // Slug is the raw wire key, for paths only
			for _, r := range b.Runs {
				all = append(all, r.Run, r.Title, r.Stage, r.Round, r.Verify, r.Models, r.Halted)
			}
		}
		for _, f := range all {
			for _, r := range f {
				if r < 0x20 || (r >= 0x7f && r <= 0x9f) || r == 0x200b || r == 0x202e {
					t.Fatalf("case %d: %q holds %U", i, f, r)
				}
			}
			if n := len([]rune(f)); n > maxText+1 {
				t.Fatalf("case %d: %d runes", i, n)
			}
			if strings.Contains(f, "]52;") || strings.Contains(f, "[2J") && strings.Contains(f, "\x1b") {
				t.Fatalf("case %d: escape survived in %q", i, f)
			}
		}
	}
}

// j2 is h as a JSON object key (RTDB keys cannot hold control characters on
// the wire, but a hostile writer's key reaches Build as whatever Unkey gives).
func j2(h string) string { j, _ := json.Marshal(budget.Key(h)); return string(j) }

func TestAbsentFieldsShowDash(t *testing.T) {
	s := newState(t)
	put(t, s, SrcAgents, "/", `{"r":{"a":{"repo":"r","requestedBy":"x"}}}`, t0)
	r := Build(s, t0, Config{}).Repos[0].Runs[0]
	for name, v := range map[string]string{"title": r.Title, "stage": r.Stage, "round": r.Round, "verify": r.Verify, "models": r.Models} {
		if v != "-" {
			t.Errorf("%s = %q, want -", name, v)
		}
	}
	if r.HasSpent || r.Halted != "" || r.Notional {
		t.Fatalf("%+v", r)
	}
}

func TestKilledFirst(t *testing.T) {
	s := newState(t)
	put(t, s, SrcRepos, "/", `{"big":{"spent":9000000},"mid":{"spent":5000000},"dead":{"spent":1}}`, t0)
	put(t, s, SrcConfig, "/", `{"kill":{"repos":{"dead":{"on":true,"by":"me","at":1000,"reason":"why"},"off":{"on":false}}}}`, t0)
	v := Build(s, t0, Config{})
	var order []string
	for _, b := range v.Repos {
		order = append(order, b.Slug)
	}
	if strings.Join(order, ",") != "dead,big,mid" {
		t.Fatalf("order %v (a switch that is off adds no block)", order)
	}
	if k := v.Repos[0].Kill; !k.On || k.By != "me" || k.Reason != "why" || !k.At.Equal(time.UnixMilli(1000)) {
		t.Fatalf("%+v", k)
	}
	put(t, s, SrcConfig, "/", `{"kill":{"global":{"on":true,"by":"op"}}}`, t0)
	if v := Build(s, t0, Config{}); !v.Project.Kill.On || v.Project.Kill.By != "op" {
		t.Fatalf("%+v", v.Project.Kill)
	}
}

func TestMalformedNodesDoNotPanic(t *testing.T) {
	s := newState(t)
	put(t, s, SrcAgents, "/", `{"r":{"a":"string","b":{"round":"x"},"c":{"repo":"r","spent":-5}}}`, t0)
	put(t, s, SrcRepos, "/", `{"r":{"counted":"nan"}}`, t0)
	put(t, s, SrcGlobal, "/", `{"counted":-9}`, t0)
	put(t, s, SrcConfig, "/", `{"mode":5,"caps":{"global":"x"},"kill":{"global":3}}`, t0)
	v := Build(s, t0, Config{})
	if v.Project.Counted != 0 || v.Mode != "observe" || len(v.Repos) != 1 || len(v.Repos[0].Runs) != 1 || v.Repos[0].Runs[0].Spent != 0 {
		t.Fatalf("%+v", v)
	}
}

func TestConnection(t *testing.T) {
	s := newState(t)
	if c := Build(s, t0, Config{}).Conn; c.Kind != ConnOffline || c.Reason != "connecting" {
		t.Fatalf("before first event: %+v", c)
	}
	alive(s, t0)
	if c := Build(s, t0.Add(45*time.Second), Config{}).Conn; c.Kind != ConnLive || c.Age != 45*time.Second {
		t.Fatalf("%+v", c)
	}
	if c := Build(s, t0.Add(46*time.Second), Config{}).Conn; c.Kind != ConnStale {
		t.Fatalf("%+v", c)
	}
	s.Polling = true
	alive(s, t0.Add(time.Minute))
	if c := Build(s, t0.Add(time.Minute), Config{}).Conn; c.Kind != ConnPolling {
		t.Fatalf("%+v", c)
	}
	s.Apply(SrcAgents, rtdb.Event{Type: "error", Err: fmt.Errorf("x: %w", rtdb.ErrUnavailable)}, t0.Add(time.Minute))
	if c := Build(s, t0.Add(time.Minute), Config{}).Conn; c.Kind != ConnOffline || c.Age != 0 {
		t.Fatalf("%+v", c)
	}
	s.Apply(SrcAgents, rtdb.Event{Type: "error", Err: fmt.Errorf("x: %w", rtdb.ErrPermission)}, t0.Add(time.Minute))
	if c := Build(s, t0.Add(time.Minute), Config{}).Conn; c.Kind != ConnRefused {
		t.Fatalf("%+v", c)
	}
	// Any later event clears it; the first put rebuilds the tree.
	alive(s, t0.Add(2*time.Minute))
	if c := Build(s, t0.Add(2*time.Minute), Config{}).Conn; c.Kind != ConnPolling {
		t.Fatalf("%+v", c)
	}
}

// What finished during an outage is gone after the next put "/".
func TestStatePutAfterReconnectReplacesTree(t *testing.T) {
	s := newState(t)
	put(t, s, SrcAgents, "/", `{"r":{"a":`+agent("r", "t", "")+`,"b":`+agent("r", "t", "")+`}}`, t0)
	s.Apply(SrcAgents, rtdb.Event{Type: "error", Err: rtdb.ErrUnavailable}, t0)
	put(t, s, SrcAgents, "/", `{"r":{"b":`+agent("r", "t", "")+`}}`, t0.Add(time.Minute))
	if rs := Build(s, t0.Add(time.Minute), Config{}).Repos[0].Runs; len(rs) != 1 || rs[0].Run != "b" {
		t.Fatalf("%+v", rs)
	}
}

func TestBadEventDataIsReturned(t *testing.T) {
	s := newState(t)
	if err := s.Apply(SrcAgents, rtdb.Event{Type: "put", Path: "/", Data: json.RawMessage(`{`)}, t0); err == nil {
		t.Fatal("want an error")
	}
}

func alive(s *State, at time.Time) {
	for src := SrcConfig; src <= SrcAgents; src++ {
		s.Apply(src, rtdb.Event{Type: "keep-alive"}, at)
	}
}

// A keep-alive on one stream must not hide a dead one.
func TestHealthIsPerSource(t *testing.T) {
	s := newState(t)
	alive(s, t0)
	s.Apply(SrcAgents, rtdb.Event{Type: "error", Err: rtdb.ErrUnavailable}, t0.Add(10*time.Second))
	for i := 0; i < 5; i++ { // config keeps sending keep-alives
		at := t0.Add(time.Duration(11+i) * time.Second)
		s.Apply(SrcConfig, rtdb.Event{Type: "keep-alive"}, at)
		if c := Build(s, at, Config{}).Conn; c.Kind != ConnOffline {
			t.Fatalf("agents errored, config alive: %+v", c)
		}
	}
	// A silent stream goes stale although the others keep talking.
	s = newState(t)
	alive(s, t0)
	for _, src := range []Source{SrcConfig, SrcGlobal, SrcRepos} {
		s.Apply(src, rtdb.Event{Type: "keep-alive"}, t0.Add(40*time.Second))
	}
	if c := Build(s, t0.Add(50*time.Second), Config{}).Conn; c.Kind != ConnStale {
		t.Fatalf("agents silent 50s: %+v", c)
	}
	// Only that source's own event clears its error.
	s.Apply(SrcAgents, rtdb.Event{Type: "error", Err: rtdb.ErrUnavailable}, t0.Add(51*time.Second))
	s.Apply(SrcAgents, rtdb.Event{Type: "put", Path: "/", Data: json.RawMessage("null")}, t0.Add(52*time.Second))
	alive(s, t0.Add(52*time.Second))
	if c := Build(s, t0.Add(52*time.Second), Config{}).Conn; c.Kind != ConnLive {
		t.Fatalf("%+v", c)
	}
}

func TestAuthRevokedIsNotProofOfLife(t *testing.T) {
	s := newState(t)
	alive(s, t0)
	s.Apply(SrcAgents, rtdb.Event{Type: "auth_revoked"}, t0.Add(time.Second))
	c := Build(s, t0.Add(time.Second), Config{}).Conn
	if c.Kind != ConnOffline || !strings.Contains(c.Reason, "revoked") {
		t.Fatalf("%+v", c)
	}
}

// The block's name is the wire key decoded, never the job-written repo field.
func TestRepoNameIgnoresJobWrittenField(t *testing.T) {
	s := newState(t)
	put(t, s, SrcAgents, "/", `{"acme%2Fa":{"r1":`+agent("acme/prod", "t", "")+`}}`, t0)
	v := Build(s, t0, Config{})
	if len(v.Repos) != 1 || v.Repos[0].Name != "acme/a" {
		t.Fatalf("%+v", v.Repos)
	}
}

// An unreadable switch is shown as on, and its repository stays on screen.
func TestMalformedKillIsShownOn(t *testing.T) {
	s := newState(t)
	put(t, s, SrcConfig, "/", `{"kill":{"global":3,"repos":{"x":"junk"}}}`, t0)
	v := Build(s, t0, Config{})
	if !v.Project.Kill.On || !v.Project.Kill.Unreadable || !strings.Contains(v.Project.Kill.Reason, "unreadable kill switch (runs treat it as ON)") {
		t.Fatalf("%+v", v.Project.Kill)
	}
	if len(v.Repos) != 1 || !v.Repos[0].Kill.On {
		t.Fatalf("block vanished: %+v", v.Repos)
	}
	if got := killText(v.Repos[0].Kill, "!", "KILLED"); !strings.Contains(got, "unreadable kill switch") {
		t.Fatal(got)
	}
}

func TestCleanDropsInvisibles(t *testing.T) {
	for _, in := range []string{"a\tb", "a\u00adb", "a\U000e0041b", "a\u3164b", "a\u2028b", "a\u200bb", "a\u0085b", "a\x1b[2Jb"} {
		if got := clean(in); got != "ab" && got != "a[2Jb" {
			t.Errorf("clean(%q) = %q", in, got)
		}
	}
	s := newState(t)
	put(t, s, SrcAgents, "/", `{"r":{"a":`+agent("r", "ti\ttle", "")+`}}`, t0)
	if got := Build(s, t0, Config{}).Repos[0].Runs[0].Title; got != "title" {
		t.Fatalf("title %q", got)
	}
}

// A poll delivers a full tree every time and must not clear the burn windows.
func TestPollingKeepsBurnWindows(t *testing.T) {
	s := newState(t)
	s.Handle(Update{Kind: UpdPolling, On: true})
	for i := 0; i <= 12; i++ {
		at := t0.Add(time.Duration(i*5) * time.Second)
		s.Handle(Update{Kind: UpdEvent, Src: SrcGlobal, Now: at,
			Ev: rtdb.Event{Type: "put", Path: "/", Data: json.RawMessage(fmt.Sprintf(`{"spent":%d}`, i*1000000))}})
	}
	if _, ok := s.Burn("", t0.Add(60*time.Second)); !ok {
		t.Fatal("burn unknown under polling")
	}
}

// With no run live the trailing window still holds the spend of runs that
// just ended (or were killed): that is not a rate, so no burn is shown.
func TestNoBurnWhenNoRunIsLive(t *testing.T) {
	s := newState(t)
	put(t, s, SrcAgents, "/", `{"lib":{"x":`+agent("lib", "t", "")+`}}`, t0)
	put(t, s, SrcRepos, "/", `{"lib":{"spent":0}}`, t0)
	spend(t, s, t0, 0)
	spend(t, s, t0.Add(2*time.Minute), 4_000_000)
	now := t0.Add(2 * time.Minute)
	if v := Build(s, now, Config{}); !v.Project.Burn.Known {
		t.Fatalf("a live run shows burn: %+v", v.Project.Burn)
	}
	put(t, s, SrcAgents, "/", `null`, now) // the run was killed
	v := Build(s, now, Config{})
	if v.Project.Burn.Known || v.Project.Burn.PerMin != 0 || v.Project.Burn.Fast {
		t.Fatalf("project burn with no run: %+v", v.Project.Burn)
	}
	for _, r := range v.Repos {
		if r.Burn.Known || r.Burn.PerMin != 0 {
			t.Fatalf("repo burn with no run: %+v", r)
		}
	}
}

// A repository's name is the readable one the local config gives for its
// slug, else the decoded wire key; the slug stays its own field.
func TestRepoNameFromConfig(t *testing.T) {
	s := newState(t)
	put(t, s, SrcAgents, "/", `{"dimipaun-fugaro-a6023ed4":{"r1":`+agent("x/y", "t", "")+`},"other":{"r2":`+agent("o", "t", "")+`}}`, t0)
	v := Build(s, t0, Config{RepoNames: map[string]string{"dimipaun-fugaro-a6023ed4": "dimipaun/fugaro"}})
	got := map[string]string{}
	for _, b := range v.Repos {
		got[b.Slug] = b.Name
	}
	if got["dimipaun-fugaro-a6023ed4"] != "dimipaun/fugaro" || got["other"] != "other" {
		t.Fatalf("%v", got)
	}
	d := BuildJSON("p", v)
	for _, r := range d.Repos {
		if r.Slug == "dimipaun-fugaro-a6023ed4" && r.Repo != "dimipaun/fugaro" {
			t.Fatalf("%+v", r)
		}
	}
	// A hostile configured name is sanitised.
	v = Build(s, t0, Config{RepoNames: map[string]string{"other": "a\x1b[2Jb"}})
	for _, b := range v.Repos {
		if strings.ContainsRune(b.Name, 0x1b) {
			t.Fatalf("%q", b.Name)
		}
	}
}

// Blocks keep a stable order by repository name: a later spend change must
// not move the cursor's block (design generic-tool G23).
func TestBlocksKeepTheirOrderWhenSpendChanges(t *testing.T) {
	build := func(aSpent, bSpent int64) View {
		s := newState(t)
		put(t, s, SrcAgents, "/", `{"a":{"r1":`+agent("a", "t", "")+`},"b":{"r2":`+agent("b", "t", "")+`}}`, t0)
		put(t, s, SrcRepos, "/", fmt.Sprintf(`{"a":{"spent":%d},"b":{"spent":%d}}`, aSpent, bSpent), t0)
		return Build(s, t0, Config{})
	}
	v1 := build(1, 9)
	v2 := build(20, 9)
	if v1.Repos[0].Slug != "a" || v2.Repos[0].Slug != "a" {
		t.Fatalf("blocks re-sorted by spend: v1 %+v v2 %+v", v1.Repos, v2.Repos)
	}
}

// runRow fills PRURL from the registry (design generic-tool G24: the
// detail view's PR line) and DeadlineAt from StageDeadline (the detail
// view's deadline line); a hostile or non-https PRURL is dropped.
func TestRunRowPRURLAndDeadline(t *testing.T) {
	e := budget.AgentEntry{Repo: "acme/app", PRURL: "https://github.com/acme/app/pull/9", StageDeadline: ms(t0.Add(time.Hour))}
	r := runRow("acme__app", "r1", e, t0)
	if r.PRURL != "https://github.com/acme/app/pull/9" {
		t.Fatalf("PRURL = %q", r.PRURL)
	}
	if r.DeadlineAt != ms(t0.Add(time.Hour)) {
		t.Fatalf("DeadlineAt = %d", r.DeadlineAt)
	}
	hostile := runRow("acme__app", "r1", budget.AgentEntry{Repo: "acme/app", PRURL: "javascript:alert(1)"}, t0)
	if hostile.PRURL != "" {
		t.Fatalf("hostile PRURL kept: %q", hostile.PRURL)
	}
}

func TestRunRowRecipe(t *testing.T) {
	r := runRow("acme__app", "r1", budget.AgentEntry{Repo: "acme/app", Recipe: "claude-solo", Coder: "opus", Reviewer: "opus"}, time.Now())
	if r.Recipe != "claude-solo" {
		t.Fatalf("row = %+v", r)
	}
	v := View{Repos: []RepoBlock{{Slug: "acme__app", Name: "acme/app", Runs: []RunRow{r}}}}
	if doc := BuildJSON("aurora", v); len(doc.Runs) != 1 || doc.Runs[0].Recipe != "claude-solo" {
		t.Fatalf("json = %+v", doc.Runs)
	}
}

// holdFrames is s at now as the plain frame, the screen and the document.
func holdFrames(t *testing.T, s *State, now time.Time) (plain, screen, doc string) {
	t.Helper()
	v := Build(s, now, Config{})
	var b strings.Builder
	if err := RenderPlain(&b, "aurora", v, nil, PlainOptions{ASCII: true}); err != nil {
		t.Fatal(err)
	}
	js, err := json.Marshal(BuildJSON("aurora", v))
	if err != nil {
		t.Fatal(err)
	}
	return b.String(), frame(v, 120, 30), string(js)
}

func TestWatchShowsAHold(t *testing.T) {
	at, until := t0.Add(-time.Hour), t0.Add(time.Hour)
	project := fmt.Sprintf(`{"on":true,"by":"dana@example.com","at":%d,"until":%d,"reason":"Up\u001b[31mgrading"}`, ms(at), ms(until))
	projectLine := `NEW RUNS ON HOLD "Upgrading" (dana, ` + budget.Clock(ms(at), t0) + ", until " + budget.Clock(ms(until), t0) + ")"
	projectJSON := `"run_hours":0,"hold":{"by":"dana@example.com","at":"2026-10-03T11:00:00Z","reason":"Upgrading","until":"2026-10-03T13:00:00Z"}}`
	// acme/web.js has a dot, which the database's key escapes.
	web := budget.Key("acme-web.js")
	for name, tc := range map[string]struct {
		hold  string
		lines []string
		docs  []string
	}{
		"project":          {`{"global":` + project + `}`, []string{projectLine}, []string{projectJSON}},
		"one repository":   {`{"repos":{"` + web + `":{"on":true,"by":"lee"}}}`, []string{"1 repository on hold: acme-web.js"}, []string{`"kill":null,"hold":{"by":"lee"}}`}},
		"two repositories": {`{"repos":{"` + web + `":{"on":true},"app":{"on":true},"off":{"on":false,"at":5}}}`, []string{"2 repositories on hold"}, []string{`"hold":{}`}},
		"both":             {`{"global":` + project + `,"repos":{"app":{"on":true}}}`, []string{projectLine, "1 repository on hold: app"}, []string{projectJSON, `"hold":{}`}},
		"does not decode":  {`"stop"`, []string{`NEW RUNS ON HOLD "unreadable hold"`}, []string{`"hold":{"reason":"unreadable hold"}`}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newState(t)
			put(t, s, SrcConfig, "/", `{"kill":{"global":{"on":true,"by":"kim"}},"hold":`+tc.hold+`}`, t0)
			plain, screen, doc := holdFrames(t, s, t0)
			for what, out := range map[string]string{"plain": plain, "screen": screen} {
				last := strings.Index(out, "PROJECT KILLED")
				for _, l := range tc.lines {
					i := strings.Index(out, l+"\n")
					if what == "screen" {
						i = strings.Index(out, l)
					}
					if last < 0 || i < last {
						t.Errorf("%s: want %q below the kill banner:\n%s", what, l, out)
					}
					last = i
				}
				if strings.Contains(out, "\x1b[31m") {
					t.Errorf("%s: the reason's escape came through", what)
				}
			}
			for _, want := range tc.docs {
				if !strings.Contains(doc, want) {
					t.Errorf("the document has no %s:\n%s", want, doc)
				}
			}
			if short := frame(Build(s, t0, Config{}), 120, 6); !strings.Contains(short, tc.lines[0]) {
				t.Errorf("a short terminal drops the hold:\n%s", short)
			}
		})
	}
}

func TestWatchDropsAnEndedHold(t *testing.T) {
	s := newState(t)
	put(t, s, SrcConfig, "/", fmt.Sprintf(`{"hold":{"global":{"on":true,"until":%d},"repos":{"app":{"on":true,"until":%[1]d}}}}`, ms(t0.Add(time.Minute))), t0)
	if plain, _, _ := holdFrames(t, s, t0); !strings.Contains(plain, "NEW RUNS ON HOLD") || !strings.Contains(plain, "1 repository on hold: app") {
		t.Fatalf("the hold is not shown while it stands:\n%s", plain)
	}
	plain, screen, doc := holdFrames(t, s, t0.Add(time.Minute))
	if all := plain + screen + doc; strings.Contains(strings.ToLower(all), "hold") || strings.Contains(doc, `"app"`) {
		t.Errorf("an ended hold is still shown:\n%s", all)
	}
}

func TestWatchHoldAbsentKey(t *testing.T) {
	s := newState(t)
	put(t, s, SrcConfig, "/", `{"kill":{"repos":{"app":{"on":true}}}}`, t0)
	if _, _, doc := holdFrames(t, s, t0); strings.Contains(doc, `"hold"`) || !strings.Contains(doc, `"repo":"app"`) {
		t.Errorf("no hold, and the document has the key:\n%s", doc)
	}
}

func TestWatchHoldKeepsAFilteredBlock(t *testing.T) {
	s := newState(t)
	put(t, s, SrcConfig, "/", `{"hold":{"repos":{"app":{"on":true}}}}`, t0)
	if v := DropEmptyFinishedBlocks(Build(s, t0, Config{})); len(v.Repos) != 1 {
		t.Errorf("blocks = %+v, want the held repository's", v.Repos)
	}
}
