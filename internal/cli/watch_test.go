package cli

//fugaro:labels watch

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/watch"
)

// seedWatch puts one capped repository with a killed switch-free api-key run
// and one subscription run into the fake.
func seedWatch(f *budgetFixture, title string) {
	seedCaps(f, 100, 20)
	d := today()
	now := time.Now().UnixMilli()
	f.db.Set(budget.PathSpendGlobal(d), map[string]any{"counted": 30 * usd1, "spent": 12 * usd1, "notional": 3 * usd1})
	f.db.Set(budget.PathSpendRepo(d, appSlug), map[string]any{"counted": 25 * usd1, "spent": 10 * usd1, "notional": 3 * usd1})
	f.db.Set(budget.PathAgent(appSlug, "20261002-090000-aaaa"), map[string]any{
		"repo": "acme/app", "title": title, "stage": "code", "round": 2, "auth": "api_key", "spent": 4 * usd1,
		"startedAt": now - 600_000, "updatedAt": now, "requestedBy": "someone@example.com"})
	f.db.Set(budget.PathAgent(appSlug, "20261002-090000-bbbb"), map[string]any{
		"repo": "acme/app", "title": "sub run", "stage": "review", "auth": "oauth", "spent": 2 * usd1,
		"startedAt": now - 300_000, "updatedAt": now, "requestedBy": "someone@example.com"})
}

func TestWatchOnceJSON(t *testing.T) {
	f := newBudgetFixture(t, "")
	seedWatch(f, "fix the bug")
	out, errOut, err := execute(t, "watch", "--once", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(errOut, "project: aurora (GCP proj-1234)\n") {
		t.Fatalf("stderr = %q, want the project header first", errOut)
	}
	if strings.Count(strings.TrimSuffix(out, "\n"), "\n") != 0 {
		t.Fatalf("want one JSON line, got %q", out)
	}
	var doc struct {
		Project    string `json:"project"`
		Day        string `json:"day"`
		Connection struct {
			State string `json:"state"`
		} `json:"connection"`
		Total struct {
			CountedUSD  float64  `json:"counted_usd"`
			NotionalUSD float64  `json:"notional_usd"`
			DailyCapUSD *float64 `json:"daily_cap_usd"`
			Runs        int      `json:"runs"`
		} `json:"total"`
		Repos []struct{ Repo string } `json:"repos"`
		Runs  []struct {
			Run      string   `json:"run"`
			Title    string   `json:"title"`
			Notional bool     `json:"notional"`
			SpentUSD *float64 `json:"spent_usd"`
		} `json:"runs"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Project != "aurora" || doc.Day == "" || doc.Connection.State != "live" || doc.Total.CountedUSD != 30 ||
		doc.Total.NotionalUSD != 3 || doc.Total.DailyCapUSD == nil || *doc.Total.DailyCapUSD != 100 || doc.Total.Runs != 2 || len(doc.Repos) != 1 {
		t.Fatalf("doc = %+v", doc)
	}
	notional := map[string]bool{}
	for _, r := range doc.Runs {
		notional[r.Title] = r.Notional
	}
	if len(doc.Runs) != 2 || notional["fix the bug"] || !notional["sub run"] {
		t.Fatalf("runs = %+v, want the oauth run flagged notional and only it", doc.Runs)
	}
}

// The document carries the concurrent-run cap the launcher enforces
// (checkMaxParallel, run.go): the console draws its cap bar against it, and
// the local config is the one source that cap has. The fixture config sets
// max_parallel: 2.
func TestWatchJSONMaxParallel(t *testing.T) {
	f := newBudgetFixture(t, "")
	seedWatch(f, "fix the bug")
	out, _, err := execute(t, "watch", "--once", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Total struct {
			MaxParallel *int `json:"max_parallel"`
		} `json:"total"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Total.MaxParallel == nil || *doc.Total.MaxParallel != 2 {
		t.Fatalf("total.max_parallel = %v, want 2 (the local config's)", doc.Total.MaxParallel)
	}
}

// The document reports the cap a launch is checked against, which is the
// config's resolved value and not the file's text: a local config that names
// no max_parallel is given the engine's default (20) by the config repos
// before checkMaxParallel reads it, so 20 is the cap a launch meets and 20 is
// what the document says.
func TestWatchJSONMaxParallelResolvesTheDefault(t *testing.T) {
	f := newBudgetFixture(t, "")
	setMaxParallel(t, 0)
	seedWatch(f, "fix the bug")
	out, _, err := execute(t, "watch", "--once", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Total struct {
			MaxParallel *int `json:"max_parallel"`
		} `json:"total"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Total.MaxParallel == nil || *doc.Total.MaxParallel != 20 {
		t.Fatalf("total.max_parallel = %v, want the engine's default 20", doc.Total.MaxParallel)
	}
}

// A repository row shows the readable name the local config gives (as
// `budget show` does), not its slug; the slug stays its own JSON field.
func TestWatchShowsReadableRepoName(t *testing.T) {
	f := newBudgetFixture(t, "")
	seedWatch(f, "mine")
	out, _, err := execute(t, "watch", "--once", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Repos []struct{ Slug, Repo string }
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || len(doc.Repos) != 1 {
		t.Fatalf("err %v out %s", err, out)
	}
	if r := doc.Repos[0]; r.Repo != "acme/app" || r.Slug != appSlug {
		t.Fatalf("repo %+v, want name acme/app and slug %s", r, appSlug)
	}
	// The flat plain frame names a repository only in its shortened REPOS cell
	// (C-REPOS, D3705): the readable name without its owner, never the slug.
	plain, _, err := execute(t, "watch", "--once", "--plain")
	if err != nil || !strings.Contains(plain, "app") || strings.Contains(plain, appSlug) {
		t.Fatalf("err %v plain:\n%s", err, plain)
	}
}

func TestWatchPlainNoEscapes(t *testing.T) {
	f := newBudgetFixture(t, "")
	seedWatch(f, "fix \x1b]52;c;AAAA\x07the bug\x1b[2J\u202e")
	out, errOut, err := execute(t, "watch", "--once", "--plain")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{out, errOut} {
		if strings.ContainsAny(s, "\x1b\x07\u202e\r") {
			t.Fatalf("a control reached the output: %q", s)
		}
	}
	for _, want := range []string{"project aurora", "the bug", "NOTIONAL", "counted $30.00 of $100.00", "REPOS", task.ShortRun("20261002-090000-aaaa")} {
		if !strings.Contains(out, want) {
			t.Errorf("plain frame lacks %q:\n%s", want, out)
		}
	}
	// A pipe is not a terminal: no --plain needed, same text.
	out2, _, err := execute(t, "watch", "--once")
	if err != nil || strings.ContainsRune(out2, 0x1b) || !strings.Contains(out2, "the bug") {
		t.Fatalf("err %v out %q", err, out2)
	}
	ascii, _, err := execute(t, "watch", "--once", "--ascii")
	if err != nil || strings.ContainsAny(ascii, "⚠·") {
		t.Fatalf("err %v ascii %q", err, ascii)
	}
}

func TestWatchRepoFilter(t *testing.T) {
	f := newBudgetFixture(t, "")
	seedWatch(f, "mine")
	other := mustSlug("github", "acme/other")
	f.db.Set(budget.PathAgent(other, "r1"), map[string]any{"repo": "acme/other", "title": "theirs", "updatedAt": time.Now().UnixMilli(), "requestedBy": "x"})
	out, _, err := execute(t, "watch", "--once", "--json", "--repo", "acme/app")
	if err != nil || !strings.Contains(out, "mine") || strings.Contains(out, "theirs") {
		t.Fatalf("err %v out %s", err, out)
	}
	out, _, err = execute(t, "watch", "--once", "--json")
	if err != nil || !strings.Contains(out, "theirs") {
		t.Fatalf("err %v out %s", err, out)
	}
}

// deniedReads answers every read of the database with 403.
type deniedReads struct{ rt http.RoundTripper }

func (d deniedReads) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodGet {
		return &http.Response{StatusCode: 403, Status: "403 Forbidden", Body: io.NopCloser(strings.NewReader(`{"error":"Permission denied"}`)), Header: http.Header{}, Request: r}, nil
	}
	return d.rt.RoundTrip(r)
}

func TestWatchNeedsViewerRole(t *testing.T) {
	newBudgetFixture(t, "")
	budgetTransport = deniedReads{http.DefaultTransport}
	t.Cleanup(func() { budgetTransport = nil })
	for _, args := range [][]string{{"watch", "--once"}, {"watch", "--plain"}} {
		_, _, err := execute(t, args...)
		if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "Viewer role") {
			t.Fatalf("%v: err = %v (exit %d)", args, err, ExitCode(err))
		}
	}
}

func TestWatchWrongProjectDatabase(t *testing.T) {
	f := newBudgetFixture(t, "")
	f.db.Set("fugaro/project", "other")
	_, _, err := execute(t, "watch", "--once")
	if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), `belongs to project "other"`) {
		t.Fatalf("err = %v", err)
	}
	f.db.Set("fugaro/project", nil)
	if _, _, err = execute(t, "watch", "--once"); err == nil || !strings.Contains(err.Error(), "no /fugaro/project") {
		t.Fatalf("unmarked: err = %v", err)
	}
}

func TestWatchRefusesWithoutFirebaseConfigUsesDegraded(t *testing.T) {
	f := newCloudFixture(t)
	f.noBudget(t) // no budget block: the degraded view
	out, errOut, err := execute(t, "watch", "--once")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "no budget backend: showing run records only") || !strings.Contains(out, "RUN") {
		t.Fatalf("out = %q", out)
	}
	if !strings.HasPrefix(errOut, "project: aurora") || strings.ContainsRune(out, 0x1b) {
		t.Fatalf("stderr %q out %q", errOut, out)
	}
	js, _, err := execute(t, "watch", "--once", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Project  string `json:"project"`
		Degraded bool   `json:"degraded"`
		Notice   string `json:"notice"`
		Runs     []any  `json:"runs"`
	}
	if err := json.Unmarshal([]byte(js), &doc); err != nil || !doc.Degraded || doc.Project != "aurora" || doc.Notice == "" || doc.Runs == nil {
		t.Fatalf("err %v doc %+v from %s", err, doc, js)
	}
}

// In a project with no budget backend the three run filters narrow the run
// records the degraded listing shows, the same way they narrow watch's own
// view: they are validated and applied, never accepted and silently ignored.
// Mutation caught: runWatchDegraded dropping --state/--launched-by/--recipe on
// the floor after validating them.
func TestWatchDegradedAppliesTheRunFilters(t *testing.T) {
	// A budget block with no database address: the installation as the
	// degraded mode means it (lc.Budget.RTDBURL == "").
	f := newBudgetFixture(t, "budget: { mode: observe, firebase_project: proj-1234 }\n")
	mine := runID(2*time.Minute, "d001")
	f.writeTask(t, appSlug, mine, `,"recipe":{"name":"claude-solo","source":"repo"}`)
	f.writeResult(t, appSlug, mine, "succeeded")
	other := runID(2*time.Minute, "d002")
	f.writeTask(t, appSlug, other, `,"recipe":{"name":"codex-solo","source":"repo"}`)
	f.writeResult(t, appSlug, other, "succeeded")

	out, _, err := execute(t, "watch", "--once", "--json", "--recipe", "claude-solo")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Degraded bool `json:"degraded"`
		Runs     []struct {
			Run    string `json:"run"`
			Recipe string `json:"recipe"`
		} `json:"runs"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !doc.Degraded {
		t.Fatalf("the fixture is not in the degraded mode:\n%s", out)
	}
	if len(doc.Runs) != 1 || !strings.HasSuffix(doc.Runs[0].Run, mine) || doc.Runs[0].Recipe != "claude-solo" {
		t.Fatalf("--recipe did not narrow the degraded listing: %+v", doc.Runs)
	}
}

// lockedBuf is a writer the test can poll.
type lockedBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestWatchStreamJSONThenCancel(t *testing.T) {
	f := newBudgetFixture(t, "")
	seedWatch(f, "streamed")
	cmd := NewRootCmd()
	out := &lockedBuf{}
	cmd.SetOut(out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"watch", "--json"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- cmd.ExecuteContext(ctx) }()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(out.String(), "\n") && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	first := strings.SplitN(out.String(), "\n", 2)[0]
	var doc struct {
		Runs []struct{ Title string } `json:"runs"`
	}
	if err := json.Unmarshal([]byte(first), &doc); err != nil || len(doc.Runs) != 2 {
		t.Fatalf("err %v first %q", err, first)
	}
}

// tuiStub replaces the interactive screen with one that records the deps it
// was handed and returns at once. starts counts the times it ran, so a test
// can tell a mode that never reaches the screen from one that does.
type tuiStub struct {
	deps   *WatchDeps
	starts int
}

func stubTUI(t *testing.T) *tuiStub {
	t.Helper()
	oldTTY, oldRun := watchStdoutTTY, runTUI
	watchStdoutTTY = func(io.Writer) bool { return true }
	s := &tuiStub{}
	runTUI = func(ctx context.Context, d *WatchDeps) error { s.starts++; s.deps = d; return nil }
	t.Cleanup(func() { watchStdoutTTY, runTUI = oldTTY, oldRun })
	return s
}

func TestWatchTUIHook(t *testing.T) {
	f := newBudgetFixture(t, "")
	seedWatch(f, "x")
	typed(t)
	st := stubTUI(t)
	if _, _, err := execute(t, "watch", "--repo", "acme/app"); err != nil || st.starts != 1 {
		t.Fatalf("err %v starts %d", err, st.starts)
	}
	if got := st.deps; got == nil || got.Sup == nil || got.DB == nil || got.RepoKey == "" || got.LC.Name != "aurora" {
		t.Fatalf("deps %+v", st.deps)
	}
	// --once and --json never reach it, even at a terminal.
	for _, a := range []string{"--once", "--json"} {
		if _, _, err := execute(t, "watch", "--once", a); err != nil {
			t.Fatal(err)
		}
	}
	if st.starts != 1 {
		t.Fatal("a non-interactive mode started the screen")
	}
}

// The screen is handed the deps' own readers, not a snapshot of them: the
// model asks both again on every rebuild, so a run that starts later still
// gains its launcher and its job within one redraw. The facts are the ones
// only the bucket scan has — a live row is built from the registry entry,
// which carries neither (internal/watch's facts.go) — so a screen built
// without them shows a dash for the launcher of every running run while
// `watch --json` names it.
//
// Mutation caught: building the TUIOptions without Facts.
func TestWatchTUIPassesTheRunFacts(t *testing.T) {
	f := newBudgetFixture(t, "")
	seedWatch(f, "x")
	typed(t)
	st := stubTUI(t)
	if _, _, err := execute(t, "watch", "--repo", "acme/app"); err != nil || st.deps == nil {
		t.Fatalf("err %v deps %+v", err, st.deps)
	}
	want := watch.Facts{watch.RunKeyOf("acme/app", "20261002-090000-aaaa"): watch.RunFacts{
		JobRef:     watch.JobRef{Job: "fugaro-aurora-1a2b3c4d"},
		LaunchedBy: "dana@example.com"}}
	queued := []watch.QueuedRun{{Run: "r9", Slug: appSlug, Workflow: "web"}}
	st.deps.Facts = func() watch.Facts { return want }
	st.deps.Queued = func() ([]watch.QueuedRun, []watch.FinishedRun, string) { return queued, nil, "a note" }

	o := watchTUIOptions(context.Background(), st.deps, "me@x")
	if o.Facts == nil {
		t.Fatal("the screen was given no run-facts reader: every launcher line stays a dash")
	}
	if got := o.Facts()[watch.RunKeyOf("acme/app", "20261002-090000-aaaa")].LaunchedBy; got != "dana@example.com" {
		t.Fatalf("the screen's facts reader answered %q, want the deps' own reader", got)
	}
	rows, _, note := o.Queued()
	if len(rows) != 1 || rows[0].Run != "r9" || note != "a note" {
		t.Fatalf("the screen's queued reader = %+v %q, want the deps' own", rows, note)
	}
}

// allowShortWatchInterval lifts the --interval floor for a test that drives a
// frame on its own clock rather than a person's: the floor is what keeps a
// real screen, stream or listing from hammering the project's database and its
// runs bucket (D3541), and a test that waits it out is a test of the clock.
func allowShortWatchInterval(t *testing.T) {
	t.Helper()
	old := watchIntervalFloor
	watchIntervalFloor = 0
	t.Cleanup(func() { watchIntervalFloor = old })
}

// Both commands share one floor and each names it in one line. The red case is
// a sub-floor value that used to be accepted: watch took any positive duration
// (F28), and runs ls --watch refused only 0 and below.
func TestWatchIntervalFloor(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"watch 1s", []string{"watch", "--interval", "1s"}},
		{"watch 200ms", []string{"watch", "--interval", "200ms"}},
		{"watch negative", []string{"watch", "--interval", "-1s"}},
		{"runs ls --watch 1s", []string{"runs", "ls", "--watch", "--interval", "1s"}},
		{"runs ls --watch 3s", []string{"runs", "ls", "--watch", "--interval", "3s"}},
		{"runs ls --watch 0", []string{"runs", "ls", "--watch", "--interval", "0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			newCloudFixture(t)
			_, _, err := execute(t, tc.args...)
			if ExitCode(err) != ExitUserError {
				t.Fatalf("%v = %v, want a user error", tc.args, err)
			}
			got := err.Error()
			if !strings.Contains(got, "use at least 5s") {
				t.Fatalf("refusal %q does not name the 5s floor", got)
			}
			if strings.Count(got, "\n") != 0 {
				t.Fatalf("refusal is not one line: %q", got)
			}
		})
	}
	// 0 stays the flag's unset sentinel: it means the defaults (10s frames,
	// 5s polling), not a refusal. --once keeps it from watching.
	f := newBudgetFixture(t, "")
	seedWatch(f, "fix the bug")
	if _, _, err := execute(t, "watch", "--once", "--json", "--interval", "0"); err != nil {
		t.Fatalf("watch --interval 0: %v", err)
	}
}

// A run row names its job alone: nothing writes a profile, provider or account
// any more, so the keys leave the contract. Every exported field is set, so a
// key the struct still carries shows up whatever its omitempty.
func TestWatchJSONRunRowHasNoProfileProviderAccount(t *testing.T) {
	for _, v := range []any{&watch.JSONRun{}, &watch.JSONFinished{}} {
		rv := reflect.ValueOf(v).Elem()
		for i := 0; i < rv.NumField(); i++ {
			if f := rv.Field(i); f.Kind() == reflect.String && f.CanSet() {
				f.SetString("x")
			}
		}
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var keys map[string]any
		if err := json.Unmarshal(b, &keys); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"profile", "provider", "account"} {
			if _, ok := keys[k]; ok {
				t.Errorf("%T marshals %q: %s", v, k, b)
			}
		}
		if keys["job"] != "x" {
			t.Errorf("%T lost its job: %s", v, b)
		}
	}
}

// The command reads the project's own orchestrator into --once --json.
func TestWatchOnceJSONOrchestrator(t *testing.T) {
	f := newBudgetFixture(t, "")
	f.db.Set("orchestrator/"+orchestratorTestID+"/lease", map[string]any{"holder": "20261002-090000-aaaa", "at": "2026-01-01T00:00:00Z"})
	f.db.Set("orchestrator/"+orchestratorTestID+"/health", map[string]any{"needs_person": []any{map[string]any{"id": "7", "reason": "review failed"}}})
	out, _, err := execute(t, "watch", "--once", "--json")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"orchestrator":{"state":"down"`, `{"id":"7","kind":"needs_person","reason":"review failed"}`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in %s", want, out)
		}
	}
}

// A hold with an end leaves the document at that end, though nothing in the
// database changes then.
func TestWatchStreamDropsAHoldThatEnds(t *testing.T) {
	f := newBudgetFixture(t, "")
	noon := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	f.db.Set(budget.PathHoldGlobal, map[string]any{"on": true, "until": noon.Add(time.Second).UnixMilli()})
	db, err := newBudgetClient(t.Context(), f.db.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var seconds atomic.Int64
	sup := watch.Start(ctx, db, watch.Options{Tick: 10 * time.Millisecond,
		Now: func() time.Time { return noon.Add(time.Duration(seconds.Load()) * time.Second) }})
	out := &lockedBuf{}
	done := make(chan error, 1)
	go func() {
		done <- watchStream(ctx, &WatchDeps{Out: out, Err: io.Discard, LC: &localcfg.Config{}, DB: db, Sup: sup}, &watchOptions{json: true})
	}()
	held := func() bool {
		docs := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
		return strings.Contains(docs[len(docs)-1], `"hold"`)
	}
	// Only a watch that never says it meets the deadline.
	for deadline := time.Now().Add(time.Minute); seconds.Load() == 0 || held(); time.Sleep(10 * time.Millisecond) {
		if held() {
			seconds.Store(2)
		}
		if time.Now().After(deadline) {
			t.Fatalf("second %d and the last document is wrong about the hold:\n%s", seconds.Load(), out)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
