package runner

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/verify"
)

func TestParseVerdict(t *testing.T) {
	structured := agent.Result{Structured: json.RawMessage(`{"verdict":"changes","findings":[{"summary":"x"}]}`)}
	if v := ParseVerdict(structured); v.Verdict != "changes" || len(v.Findings) != 1 {
		t.Errorf("structured = %+v", v)
	}
	fenced := agent.Result{Text: "Looks good.\n```json\n{\"verdict\":\"ship\",\"findings\":[]}\n```\n"}
	if v := ParseVerdict(fenced); v.Verdict != "ship" {
		t.Errorf("fenced = %+v", v)
	}
	scored := agent.Result{Structured: json.RawMessage(`{"verdict":"changes","findings":[{"severity":"low","summary":"x","likelihood":5,"impact":1,"fix_cost":2,"class":"cosmetic"}]}`)}
	if f := ParseVerdict(scored).Findings[0]; f.Likelihood != 5 || f.Impact != 1 || f.FixCost != 2 || f.Class != "cosmetic" {
		t.Errorf("scored = %+v, want the score read alongside the summary", f)
	}
	for _, bad := range []agent.Result{{Text: "no verdict here"}, {Structured: json.RawMessage(`{"verdict":"maybe"}`)}} {
		v := ParseVerdict(bad)
		if v.Verdict != "changes" || len(v.Findings) != 1 || !strings.Contains(v.Findings[0].Summary, "no parseable verdict") {
			t.Errorf("unparseable %+v gave %+v", bad, v)
		}
	}
}

func TestDecide(t *testing.T) {
	pass := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true, Passed: true}
	fail := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true}
	dirty := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", Passed: true}
	old := verify.Record{Kind: verify.KindTest, HeadSHA: "old", CleanTree: true, Passed: true}
	build := verify.Record{Kind: verify.KindBuild, HeadSHA: "abc", CleanTree: true, Passed: true}
	ship := &runstore.ReviewSummary{Round: 1, Verdict: "ship"}
	changes := &runstore.ReviewSummary{Round: 2, Verdict: "changes", Findings: 3}
	// A mode whose split blocks: one finding above Startup's floor, which is
	// the half of the split the count's own reason is kept for (outcome.go).
	blocked := findingsPolicyOf(rigor.Config{Repo: rigor.Pro}, "", rigor.Startup, 2,
		[]rigor.Score{{Likelihood: 3, Impact: 3, FixCost: 1, Class: rigor.Correctness}}, "")
	cases := []struct {
		name    string
		records []verify.Record
		last    *runstore.ReviewSummary
		pol     FindingsPolicy
		ready   bool
		reason  string
	}{
		{"ready", []verify.Record{pass}, ship, FindingsPolicy{}, true, ""},
		{"latest matching run wins", []verify.Record{pass, fail}, ship, FindingsPolicy{}, false, "tests failing on the final commit"},
		{"fixed after failing", []verify.Record{fail, pass}, ship, FindingsPolicy{}, true, ""},
		{"dirty tree does not count", []verify.Record{dirty}, ship, FindingsPolicy{}, false, "no verified test run on the final commit"},
		{"old commit does not count", []verify.Record{old}, ship, FindingsPolicy{}, false, "no verified test run on the final commit"},
		{"build is not test", []verify.Record{build}, ship, FindingsPolicy{}, false, "no verified test run on the final commit"},
		{"review findings", []verify.Record{pass}, changes, FindingsPolicy{}, false, "review round 2 still has 3 findings"},
		{"no review", []verify.Record{pass}, nil, FindingsPolicy{}, false, "no review verdict"},
		{"a mode in play changes none of the four reasons", []verify.Record{pass},
			&runstore.ReviewSummary{Round: 2, Verdict: "changes", Findings: 1}, blocked, false, "review round 2 still has 1 finding"},
	}
	for _, tc := range cases {
		dec := decide(tc.records, "abc", tc.last, tc.pol, nil)
		ready, reason := dec.Ready, dec.Reason
		if ready != tc.ready || reason != tc.reason {
			t.Errorf("%s: Decide = %v %q, want %v %q", tc.name, ready, reason, tc.ready, tc.reason)
		}
	}
}

func TestPrompts(t *testing.T) {
	sys := SystemPrompt(PromptData{Branch: "fugaro/x", Base: "main", StateDir: "/work/state"}, "Use tabs.", "")
	for _, want := range []string{"fugaro/x", "main", "/work/state/pr.md", "fugaro verify test", "--rerun-failed", "Use tabs."} {
		if !strings.Contains(sys, want) {
			t.Errorf("system prompt lacks %q", want)
		}
	}
	if got := ReviewPrompt("/review", "", "origin/main", DiffSize{}, false, ""); !strings.HasPrefix(got, "/review ") || !strings.Contains(got, "origin/main") {
		t.Errorf("skill review prompt = %q", got)
	}
	if got := ReviewPrompt("", "Check the SQL.", "origin/develop", DiffSize{}, false, ""); !strings.HasPrefix(got, "Check the SQL.") || !strings.Contains(got, "origin/develop") {
		t.Errorf("file review prompt = %q", got)
	}
	if got := ReviewPrompt("", "", "origin/main", DiffSize{}, false, ""); !strings.Contains(got, "correctness bugs") {
		t.Errorf("default review prompt = %q", got)
	}
	fix := FixPrompt([]Finding{{Severity: "major", File: "a.go", Summary: "nil deref"}, {Summary: "add a test"}}, "", "")
	if !strings.Contains(fix, "- [major] a.go: nil deref\n- add a test\n") {
		t.Errorf("fix prompt = %q", fix)
	}
}

func TestReport(t *testing.T) {
	rec := &runstore.Record{
		RunID: "20260926-221530-abcd", Outcome: runstore.OutcomeDraft, Reason: "tests failing on the final commit",
		HeadSHA: "abcdef1234567", CostUSD: 4.126,
		Stages:  []runstore.StageTiming{{Name: "implement", DurationS: 61}},
		Reviews: []runstore.ReviewSummary{{Round: 1, Verdict: "changes", Findings: 1}, {Round: 2, Verdict: "ship"}},
		Verify:  []verify.Record{{Kind: verify.KindTest, HeadSHA: "abcdef1234567", CleanTree: true, Tests: 3, Failures: 1, Flaky: []string{"pkg.A.b"}, Runner: true}},
	}
	got := Report(rec, "runs/acme-app/20260926-221530-abcd/", nil)
	for _, want := range []string{"draft — tests failing on the final commit", "| implement | 1m1s |", "round 1: changes (1 finding)", "round 2: ship", "failed on abcdef1 (3 tests, 1 failure, flaky: pkg.A.b)", "$4.13", "runs/acme-app/20260926-221530-abcd/"} {
		if !strings.Contains(got, want) {
			t.Errorf("report lacks %q:\n%s", want, got)
		}
	}
}

func TestReportConsistentWithDecide(t *testing.T) {
	// Test that report and outcome agree: clean-failed followed by dirty-passed
	// on the same SHA. Report should say "failed", Decide should say "tests failing".
	// Both are the runner's own verifies (Runner, F26): the report counts only
	// marked records.
	cleanFailed := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true, Passed: false, Tests: 2, Failures: 1, Runner: true}
	dirtyPassed := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: false, Passed: true, Tests: 2, Runner: true}
	ship := &runstore.ReviewSummary{Round: 1, Verdict: "ship"}

	rec := &runstore.Record{
		RunID:   "20260927-000000-xxxx",
		Outcome: runstore.OutcomeDraft,
		Reason:  "tests failing on the final commit",
		HeadSHA: "abc",
		Verify:  []verify.Record{cleanFailed, dirtyPassed},
	}

	// Decide should report tests failing (uses clean record)
	dec := decide(rec.Verify, rec.HeadSHA, ship, FindingsPolicy{}, nil)
	ready, reason := dec.Ready, dec.Reason
	if ready || reason != "tests failing on the final commit" {
		t.Errorf("Decide = %v %q, want false %q", ready, reason, "tests failing on the final commit")
	}

	// Report should also say failed (uses clean record via latestVerifiedTest)
	got := Report(rec, "location/", nil)
	if !strings.Contains(got, "failed on abc (2 tests, 1 failure)") {
		t.Errorf("report should say failed, got:\n%s", got)
	}
}

func TestReportLogTail(t *testing.T) {
	rec := &runstore.Record{RunID: "20260927-000000-abcd", Outcome: runstore.OutcomeDraft, Reason: "stage implement failed: boom"}
	got := Report(rec, "loc/", &LogTail{Source: "stage implement-1, stderr", Lines: []string{"a ``` b", "boom"}})
	// The fence is longer than any backtick run in the tail, so the tail
	// cannot close the code block early.
	want := "**Log tail** (stage implement-1, stderr):\n\n````text\na ``` b\nboom\n````\n\n"
	if !strings.Contains(got, want) {
		t.Fatalf("report lacks %q:\n%s", want, got)
	}
	if strings.Contains(Report(rec, "loc/", nil), "Log tail") {
		t.Fatal("a nil tail rendered a section")
	}
}

func TestCostLine(t *testing.T) {
	cases := map[string]runstore.Cost{
		"**Cost:** ≈ $4.50 (model $4.12 + compute $0.38, estimate)":                                           runstore.NewCost(4.12, 0.38, runstore.BasisAPIList),
		"**Cost:** ≈ $0.38 compute (estimate); model $4.12 notional, counted against the Claude subscription": runstore.NewCost(4.12, 0.38, runstore.BasisSubscription),
		"**Cost:** model $4.12 (compute not estimated)":                                                       runstore.ModelOnlyCost(4.12, runstore.BasisAPIList),
		"**Cost:** model $4.12 notional, counted against the Claude subscription (compute not estimated)":     runstore.ModelOnlyCost(4.12, runstore.BasisSubscription),
		// An estimated compute figure of zero is shown as an estimate, not as "not estimated".
		"**Cost:** ≈ $4.12 (model $4.12 + compute $0.00, estimate)": runstore.NewCost(4.12, 0, runstore.BasisAPIList),
	}
	for want, c := range cases {
		if got := CostLine(c); got != want {
			t.Errorf("CostLine(%+v) = %q, want %q", c, got, want)
		}
	}
	// The notional clause, and the split that decides which sentence is drawn
	// (C1.16, P12, D140): a mixed cascade run's notional dollars are said
	// beside the money, and a run whose whole model figure the plan paid is the
	// notional sentence whatever its basis says -- api-list, for a cascade run
	// the plan served in full, exactly as for a mixed one.
	for want, c := range map[string]runstore.Cost{
		"**Cost:** ≈ $2.50 (model $2.12 + compute $0.38, estimate); model $2.00 notional, counted against the Claude subscription": runstore.NewCost(4.12, 0.38, runstore.BasisAPIList).WithNotional(2.00),
		"**Cost:** model $2.12 (compute not estimated); model $2.00 notional, counted against the Claude subscription":             runstore.ModelOnlyCost(4.12, runstore.BasisAPIList).WithNotional(2.00),
		"**Cost:** ≈ $0.38 compute (estimate); model $4.12 notional, counted against the Claude subscription":                      runstore.NewCost(4.12, 0.38, runstore.BasisAPIList).WithNotional(4.12),
		"**Cost:** model $4.12 notional, counted against the Claude subscription (compute not estimated)":                          runstore.ModelOnlyCost(4.12, runstore.BasisAPIList).WithNotional(4.12),
	} {
		if got := CostLine(c); got != want {
			t.Errorf("CostLine(%+v) = %q, want %q", c, got, want)
		}
	}
}

// TestReportCarriesMarker: the report ends with the run's marker, which
// names the run that posted it.
func TestReportCarriesMarker(t *testing.T) {
	rec := &runstore.Record{RunID: "20260926-221530-abcd", Outcome: runstore.OutcomeReady}
	got := Report(rec, "loc/", nil)
	if !strings.HasSuffix(got, "\n"+gitprov.ReportMarker(rec.RunID)+"\n") {
		t.Fatalf("report does not end with the marker:\n%s", got)
	}
	if id, ok := gitprov.FugaroRun(got); !ok || id != rec.RunID {
		t.Fatalf("FugaroRun(report) = %q, %v", id, ok)
	}
}

func TestPromptWorkflowRule(t *testing.T) {
	d := PromptData{Branch: "fugaro/x", Base: "main", StateDir: "/s"}
	if got := SystemPrompt(d, "", ""); strings.Contains(got, ".github/workflows") {
		t.Errorf("a prompt without NoWorkflows names workflow files: %s", got)
	}
	d.NoWorkflows = true
	got := SystemPrompt(d, "", "")
	if !strings.Contains(got, ".github/workflows/") || strings.Count(got, ".github/workflows") != 1 {
		t.Errorf("the rule is missing or repeated: %s", got)
	}
}

func TestPromptCheckpointRule(t *testing.T) {
	d := PromptData{Branch: "fugaro/x", Base: "main", StateDir: "/s"}
	if got := SystemPrompt(d, "", ""); strings.Contains(got, "Commit early and often") {
		t.Errorf("a prompt without checkpoints asks for early commits: %s", got)
	}
	d.Checkpoints = true
	got := SystemPrompt(d, "", "")
	for _, want := range []string{"Commit early and often", "fugaro/x within about a minute", "only pushed commits survive", "uncommitted changes are lost", "rather than amending or rebasing"} {
		if !strings.Contains(got, want) {
			t.Errorf("the checkpoint rule lacks %q: %s", want, got)
		}
	}
}

func TestPromptNeverWaitRule(t *testing.T) {
	for _, d := range []PromptData{
		{Branch: "fugaro/x", Base: "main", StateDir: "/s"},
		{Branch: "fugaro/x", Base: "main", StateDir: "/s", Checkpoints: true, FollowUp: []string{"- follow-up rule"}},
	} {
		got := SystemPrompt(d, "", "")
		for _, want := range []string{"Never end your turn to wait", "ends the moment you stop", "fugaro verify test` blocks until done"} {
			if !strings.Contains(got, want) {
				t.Errorf("the prompt %+v lacks %q", d, want)
			}
		}
	}
}

// The reviewer's scoring contract: D1's five anchored values on each of the
// three axes, and D2's five labels. Every anchor word is written once, in the
// review prompt alone — a meaning stated twice is a meaning that can drift,
// and a coder handed the scoring instruction would be grading its own work.
var promptScoringAxes = []struct {
	axis    string
	anchors []string
}{
	{"likelihood", []string{"rare", "uncommon", "occasional", "common", "certain"}},
	{"impact", []string{"cosmetic", "minor", "degrading", "severe", "catastrophic"}},
	{"fix_cost", []string{"trivial", "small", "moderate", "large", "rewrite"}},
}

var promptScoringLabels = []string{"blocker", "high", "medium", "low", "nit"}

// countWord counts whole-word occurrences, so an anchor is not found inside a
// longer word: "common" is not "uncommon", and "low" is not "follow".
func countWord(s, word string) int {
	return len(regexp.MustCompile(`\b`+regexp.QuoteMeta(word)+`\b`).FindAllString(s, -1))
}

func TestPromptScoringAnchors(t *testing.T) {
	for name, p := range map[string]string{
		"the default review prompt": ReviewPrompt("", "", "origin/main", DiffSize{}, false, ""),
		"a skill review prompt":     ReviewPrompt("/review", "", "origin/main", DiffSize{}, false, ""),
		"a prompt-file review":      ReviewPrompt("", "Check the SQL.", "origin/main", DiffSize{}, false, ""),
		"a pick prompt":             PickPrompt("", "", []int{9, 7}, []string{"/review/9", "/review/7"}, ""),
	} {
		for _, ax := range promptScoringAxes {
			if !strings.Contains(p, ax.axis) {
				t.Errorf("%s does not name the %s axis: %s", name, ax.axis, p)
			}
			for i, anchor := range ax.anchors {
				// "cosmetic" is both impact's first anchor and a class, so
				// the class line is its second, deliberate, occurrence.
				want := 1
				if rigor.KnownClass(rigor.Class(anchor)) {
					want = 2
				}
				if got := countWord(p, anchor); got != want {
					t.Errorf("%s writes %q (%s %d) %d times, want %d: %s", name, anchor, ax.axis, i+1, got, want, p)
				}
			}
		}
		// A finding without a known class is unscored and blocks in every
		// mode (D4), so the prompt asks for one and names every class the
		// schema admits.
		if !strings.Contains(p, "- class,") {
			t.Errorf("%s does not ask the reviewer to set class: %s", name, p)
		}
		for _, c := range rigor.Classes {
			if countWord(p, string(c)) == 0 {
				t.Errorf("%s does not name the class %q: %s", name, c, p)
			}
		}
		for _, label := range promptScoringLabels {
			if got := countWord(p, label); got != 1 {
				t.Errorf("%s writes the label %q %d times, want once: %s", name, label, got, p)
			}
		}
		if !strings.Contains(p, "an integer from 1 to 5") {
			t.Errorf("%s does not state the scale the axes are scored on: %s", name, p)
		}
	}
}

func TestPromptScoringIsTheReviewersAlone(t *testing.T) {
	implement := SystemPrompt(PromptData{Branch: "fugaro/x", Base: "main", StateDir: "/s"}, "", "")
	words := append(append([]string{}, promptScoringLabels...), "likelihood", "impact", "fix_cost")
	for _, word := range words {
		if got := countWord(implement, word); got != 0 {
			t.Errorf("the implement prompt carries the reviewer's scoring word %q %d times: %s", word, got, implement)
		}
	}
	if strings.Contains(implement, "an integer from 1 to 5") {
		t.Errorf("the implement prompt carries the scoring instruction: %s", implement)
	}
}

// TestSystemPromptDataCheckpointRule pins what the run really gives the
// agent: the checkpoint rule follows the run's state.
func TestSystemPromptDataCheckpointRule(t *testing.T) {
	const rule = "Commit early and often"
	off := false
	mk := func(mod func(r *run)) string {
		r := &run{
			d:        Deps{StateDir: "/s"},
			rec:      &runstore.Record{Branch: "fugaro/x"},
			cfg:      &config.Config{},
			baseSHA:  "b",
			startSHA: "s",
			spec:     &task.Spec{},
		}
		r.cfg.Git.BaseBranch = "main"
		if mod != nil {
			mod(r)
		}
		return SystemPrompt(r.systemPromptData(), "", "")
	}
	if got := mk(nil); !strings.Contains(got, rule) {
		t.Errorf("a first run with checkpoints on lacks the rule: %s", got)
	}
	cases := map[string]func(r *run){
		"checkpoints false": func(r *run) { r.cfg.Git.PR.Checkpoints = &off },
		"follow-up":         func(r *run) { r.follow = &followState{} },
		"no start sha":      func(r *run) { r.startSHA = "" },
		"no base sha":       func(r *run) { r.baseSHA = "" },
	}
	for name, mod := range cases {
		if got := mk(mod); strings.Contains(got, rule) {
			t.Errorf("%s: the prompt has the checkpoint rule: %s", name, got)
		}
	}
	// the always-on rule is there in every case
	if got := mk(cases["follow-up"]); !strings.Contains(got, "ends the moment you stop") {
		t.Errorf("a follow-up lacks the never-wait rule")
	}
}

// TestSystemPromptDataLintRule pins what the run really gives the agent:
// `fugaro verify lint` is only named when the run's own fugaro.yaml
// configures commands.lint. verify.Run refuses an unconfigured lint
// outright ("this repository does not configure commands.lint"), so naming
// it unconditionally would tell most repositories' agents — commands.lint
// is optional, unlike build and test — to run a command that always errors.
func TestSystemPromptDataLintRule(t *testing.T) {
	const rule = "fugaro verify lint"
	mk := func(lint string) string {
		r := &run{
			d:    Deps{StateDir: "/s"},
			rec:  &runstore.Record{Branch: "fugaro/x"},
			cfg:  &config.Config{},
			spec: &task.Spec{},
		}
		r.cfg.Git.BaseBranch = "main"
		r.wf.Commands.Lint = lint
		return SystemPrompt(r.systemPromptData(), "", "")
	}
	if got := mk("golangci-lint run"); !strings.Contains(got, rule) {
		t.Errorf("commands.lint configured: the prompt lacks the lint rule: %s", got)
	}
	if got := mk(""); strings.Contains(got, rule) {
		t.Errorf("commands.lint unconfigured: the prompt still names fugaro verify lint: %s", got)
	}
	if got := mk("   "); strings.Contains(got, rule) {
		t.Errorf("commands.lint whitespace-only: the prompt still names fugaro verify lint: %s", got)
	}
}

// TestSystemPromptDataBuildRule: the build rule follows commands.build alone,
// not commands.test, and a blank build counts as none.
func TestSystemPromptDataBuildRule(t *testing.T) {
	const rule = "fugaro verify build"
	mk := func(build string) string {
		r := &run{
			d:    Deps{StateDir: "/s"},
			rec:  &runstore.Record{Branch: "fugaro/x"},
			cfg:  &config.Config{},
			spec: &task.Spec{},
		}
		r.cfg.Git.BaseBranch = "main"
		r.wf.Commands.Test = "go test ./..."
		r.wf.Commands.Build = build
		return SystemPrompt(r.systemPromptData(), "", "")
	}
	if got := mk("make"); !strings.Contains(got, rule) {
		t.Errorf("commands.build configured: the prompt lacks the build rule: %s", got)
	}
	for _, b := range []string{"", "   "} {
		if got := mk(b); strings.Contains(got, rule) {
			t.Errorf("commands.build %q: the prompt still names fugaro verify build: %s", b, got)
		}
	}
}
