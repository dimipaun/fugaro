package cli

//fugaro:labels update

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/report"
)

func applyEngine(t *testing.T, run func(r *initRun), did func() string, declined func() string) initflow.Outcome {
	t.Helper()
	r := &initRun{o: &initOptions{}}
	s := &engineStage{e: &initEngine{r: r}, name: initflow.Firebase, did: did, declined: declined,
		run: func(context.Context) error { run(r); return nil }}
	out, err := s.Apply(context.Background(), initflow.Env{})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestStageSummariesEngine(t *testing.T) {
	out := applyEngine(t, func(r *initRun) {
		r.res.Applied = true
		r.res.Changes = &infra.PlanCounts{Creates: 3, Updates: 1, Deletes: 1, Replaces: 1}
	}, nil, nil)
	if want := "4 cloud resources changed"; out.Summary != want {
		t.Errorf("Summary = %q, want %q", out.Summary, want)
	}
	out = applyEngine(t, func(r *initRun) { r.res.Applied = true }, nil, nil)
	if out.Summary != "applied" {
		t.Errorf("bare apply Summary = %q, want applied", out.Summary)
	}
	out = applyEngine(t, func(*initRun) {}, func() string { return "wrote the local config" }, nil)
	if !out.Changed || out.Summary != "set up this machine" {
		t.Errorf("new-machine outcome = %+v", out)
	}
}

// Every arm that applied nothing keeps its Detail on the screen: a Summary
// there would hide the reason (a deferral, a decline).
func TestStageSummariesEngineLeavesDetail(t *testing.T) {
	cases := map[string]initflow.Outcome{
		"deferred": applyEngine(t, func(r *initRun) {
			r.rootDeferred, r.rootDeferredLine = true, "nothing was applied: a run is executing"
		}, nil, nil),
		"declined":   applyEngine(t, func(*initRun) {}, nil, func() string { return "not the project owner" }),
		"unchanged":  applyEngine(t, func(r *initRun) { r.rootSkipped = true }, nil, nil),
		"no changes": applyEngine(t, func(*initRun) {}, nil, nil),
	}
	for name, out := range cases {
		if out.Summary != "" || out.Detail == "" || out.Changed {
			t.Errorf("%s outcome = %+v, want a Detail and no Summary", name, out)
		}
	}
}

func TestResourcesTextAddsUp(t *testing.T) {
	for _, c := range []struct {
		counts infra.PlanCounts
		want   string
	}{
		{infra.PlanCounts{Updates: 5}, "5 cloud resources updated"},
		{infra.PlanCounts{Updates: 1}, "1 cloud resource updated"},
		{infra.PlanCounts{Creates: 1}, "1 cloud resource changed"},
		{infra.PlanCounts{Creates: 1, Deletes: 1, Replaces: 1}, "1 cloud resource changed"},
		{infra.PlanCounts{Updates: 1, Deletes: 1}, "2 cloud resources changed"},
	} {
		if got := resourcesChanged(&c.counts); got != c.want {
			t.Errorf("resourcesChanged(%+v) = %q, want %q", c.counts, got, c.want)
		}
	}
	for _, c := range []struct {
		a, b bool
		want string
	}{
		{false, false, "3 cloud resources updated"},
		{true, false, "3 cloud resources changed"},
		{false, true, "3 cloud resources changed"},
	} {
		e, out, _ := screenRun(t)
		e.endScreen(&initflow.Result{Stages: []initflow.StageResult{
			{Name: initflow.Installation, State: initflow.Changed, Summary: resourcesText(1, c.a)},
			{Name: initflow.Compute, State: initflow.Changed, Summary: resourcesText(2, c.b)},
		}})
		if !strings.Contains(out.String(), "Infrastructure  "+c.want+"\n") {
			t.Errorf("want %q in:\n%s", c.want, out)
		}
	}
}

// A Firebase-root apply is counted on the summary and not in --json's changes.
func TestFirebaseRootDeleteIsCounted(t *testing.T) {
	r := &initRun{o: &initOptions{}}
	s := &engineStage{e: &initEngine{r: r}, name: initflow.Firebase,
		run: func(context.Context) error {
			r.res.Applied, r.res.Changes = true, &infra.PlanCounts{}
			r.countExtra(infra.PlanCounts{Deletes: 1})
			return nil
		}}
	out, err := s.Apply(context.Background(), initflow.Env{})
	if err != nil {
		t.Fatal(err)
	}
	if want := "1 cloud resource changed"; out.Summary != want {
		t.Errorf("Summary = %q, want %q", out.Summary, want)
	}
	if *r.res.Changes != (infra.PlanCounts{}) {
		t.Errorf("res.Changes = %+v, want it untouched", *r.res.Changes)
	}
}

func TestCredentialsServiceSummary(t *testing.T) {
	r := &initRun{o: &initOptions{}}
	s := &engineStage{e: &initEngine{r: r}, name: initflow.CredentialsService,
		run: func(context.Context) error {
			r.res.Applied, r.res.Changes = true, &infra.PlanCounts{Updates: 3}
			return nil
		}}
	out, err := s.Apply(context.Background(), initflow.Env{})
	if err != nil {
		t.Fatal(err)
	}
	if want := "credentials service updated"; out.Summary != want {
		t.Errorf("Summary = %q, want %q", out.Summary, want)
	}
}

func TestEveryTailStepHasAGroup(t *testing.T) {
	// The real names, read from the calls that draw them, so a renamed step
	// without a summary fails here.
	src, err := os.ReadFile("init_stages.go")
	if err != nil {
		t.Fatal(err)
	}
	consts := map[string]string{"layerRoutingStep": layerRoutingStep, "jobShapeKeysStep": jobShapeKeysStep, "reviewSigningOrphansStep": reviewSigningOrphansStep, "mobileServiceStep": mobileServiceStep, "consumerKeyStep": consumerKeyStep, "macSweepStep": macSweepStep, "landingPermissionsStep": landingPermissionsStep}
	neverChange := []string{"Naming the values a release behind left", layerRoutingStep, reviewSigningOrphansStep, "Checking the orchestrator state's size", landingPermissionsStep}
	calls := regexp.MustCompile(`e\.tailStep\(("[^"]+"|\w+),`).FindAllStringSubmatch(string(src), -1)
	if len(calls) != 21 {
		t.Fatalf("%d tailStep calls, want 21", len(calls))
	}
	for _, c := range calls {
		name, ok := consts[c[1]]
		if !ok {
			name = strings.Trim(c[1], `"`)
		}
		silent := slices.Contains(neverChange, name)
		if (tailSummaries[name] == "") != silent {
			t.Errorf("tail step %q: summary %q, never changes %v", name, tailSummaries[name], silent)
		}
		if initflow.Group(name) == "" {
			t.Errorf("tail step %q has no group", name)
		}
	}
	if len(tailSummaries) != 16 {
		t.Errorf("%d tail summaries, want 16", len(tailSummaries))
	}
	for name, sum := range tailSummaries {
		if len(sum) > 60 {
			t.Errorf("summary of %q is %d characters", name, len(sum))
		}
	}
}

func TestTailStepSummary(t *testing.T) {
	var out bytes.Buffer
	r := &initRun{w: &out, o: &initOptions{door: updateDoor.name},
		rep: report.New(report.Options{Out: &out, Getenv: func(string) string { return "" }, NoColor: true})}
	e := &initEngine{r: r}
	e.tailStep("Rebuilding the run index", func() { fmt.Fprintln(r.w, "rebuilt 3 entries") })
	e.tailStep("Warns", func() {
		r.res.Warnings = append(r.res.Warnings, "no write")
		fmt.Fprintln(r.w, "warning: no write")
	})
	e.tailStep("Quiet", func() {})
	if len(e.tailResults) != 3 {
		t.Fatalf("%d results, want 3", len(e.tailResults))
	}
	if got := e.tailResults[0]; got.State != initflow.Changed || got.Summary != "rebuilt the run index" {
		t.Errorf("changed result = %+v", got)
	}
	if got := e.tailResults[1]; !got.Warned || got.Summary != "" {
		t.Errorf("warned result = %+v, want warned with no summary", got)
	}
	if got := e.tailResults[2]; got.State != initflow.Done || got.Summary != "" {
		t.Errorf("unchanged result = %+v", got)
	}
}

func TestPolicySummaryIsShort(t *testing.T) {
	cases := []struct {
		m    *policyMigration
		want string
	}{
		{&policyMigration{firstPublish: true}, "published the first policy"},
		{&policyMigration{moved: []byte("{}"), from: projectpolicy.Version - 1},
			fmt.Sprintf("policy migrated to version %d", projectpolicy.Version)},
		{&policyMigration{moved: []byte("{}"), from: projectpolicy.Version}, "policy rewritten in place"},
		{&policyMigration{pub: &policyPublish{}, from: projectpolicy.Version}, "policy published"},
		{&policyMigration{moved: []byte("{}"), pub: &policyPublish{}, from: projectpolicy.Version - 1},
			fmt.Sprintf("policy migrated to version %d", projectpolicy.Version)},
		{&policyMigration{}, "recorded the policy generation"},
	}
	for _, c := range cases {
		if got := c.m.summary(); got != c.want {
			t.Errorf("summary() = %q, want %q", got, c.want)
		}
	}
}

func TestPolicyOutcomeSummary(t *testing.T) {
	if out := policyOutcome(&policyMigration{}); !out.Changed || out.Summary == "" {
		t.Errorf("changed outcome = %+v, want a Summary", out)
	}
	// Refused: the reason is the line, so the Detail stays and Summary is empty.
	for _, m := range []*policyMigration{
		{refused: "a rule"},
		{refused: "a rule", moved: []byte("{}"), from: 1},
	} {
		out := policyOutcome(m)
		if !out.Warned || out.Summary != "" || out.Detail == "" {
			t.Errorf("refused outcome = %+v, want Warned, a Detail and no Summary", out)
		}
	}
}
