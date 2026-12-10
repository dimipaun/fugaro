package cli

//fugaro:labels unplaced

import (
	"context"
	"io"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// This file is AG2a's: what a coding agent's `update` reaches (D3425) and which
// flags still refuse it. The reach is one predicate — initEngine.managedStage,
// which is the loop's own Options.ManagedGate — so the sweep drives that
// predicate over every stage this door registers, and one arm of the loop
// itself shows what the predicate buys: a stage the gate opens has its Apply
// entered in a session, and a stage of the never-list is refused without it.
//
// The flag table is the other half, and docs/ground-rules/agent-flags.md is its
// written form: every flag refused here is named there, and every name there is
// refused here (the one row that is not a flag of the command any more says so).

// agentUpdateEngine is a `fugaro update` in the world this file is about: the
// marks answer managed, so the gate is open for every stage of the door but
// the two no gate may open, and the installation's own opt-in fact puts the
// Compute stage in the list (the flag that registers it is `setup`'s).
func agentUpdateEngine(t *testing.T) *initEngine {
	t.Helper()
	t.Setenv("CLAUDECODE", "1")
	r := &initRun{o: &initOptions{door: updateDoor.name}, w: io.Discard, cmd: NewRootCmd()}
	r.gate = &initGate{managed: true}
	return &initEngine{r: r, lc: &localcfg.Config{
		Name: initProjectName, GCPProject: initProject, Region: "us-east5",
		Batch: &localcfg.Batch{OptIn: localcfg.BatchOptInOn},
	}}
}

// TestAgentUpdateReachesEveryStage: the loop routes every stage of an agent's
// `update` through the gate (D3425). Compute is the one the acceptance names,
// and it is the one no line of the run can tell: the stage's own fence refuses
// a session with the same sentence the loop's own refusal carries
// (initflow.AgentError's text IS AgentRefusal's), so what this asserts is the
// ROUTE — the gate opens the stage and the stage's own judgement is what
// refuses the step — and then the loop itself, driven with a stage that counts
// its own Apply.
func TestAgentUpdateReachesEveryStage(t *testing.T) {
	e := agentUpdateEngine(t)
	stages := initStages(e)
	if _, ok := stageNamed(stages, initflow.Compute); !ok {
		t.Fatalf("this door registers no %s stage: %v; the sweep below would pass without the stage the acceptance names", initflow.Compute, namesOf(stages))
	}
	// Compute first, so this is where the red step lands.
	if !e.managedStage(initflow.Compute) {
		t.Errorf("the loop leaves the %s stage to its own initflow.AgentRefusal(marker) instead of the gate: an agent's update reaches every stage of its door (D3425), and what refuses the compute step is the stage's own fence", initflow.Compute)
	}
	for _, name := range namesOf(stages) {
		if got, want := e.managedStage(name), !gateNeverStages[name]; got != want {
			t.Errorf("the gate answers %v for the %s stage and the never-list says %v: every stage of an agent's update runs through the gate (D3425) — the retirement beside the Terraform roots and Compute included — and the two stages in gateNeverStages are the only ones the loop's own initflow.AgentRefusal is left for (docs/ground-rules/agent-flags.md)", got, name, want)
		}
	}
	// The never-list is those two and no others, for the reasons the table
	// gives: the environment check changes nothing, and the secrets stage's
	// document is a value only a person types.
	if len(gateNeverStages) != 2 || !gateNeverStages[initflow.Preflight] || !gateNeverStages[initflow.Secrets] {
		t.Errorf("gateNeverStages is %v: the two stages no gate may open are %s and %s (D1016, spec §4.2)", gateNeverStages, initflow.Preflight, initflow.Secrets)
	}
	// The stages that carry the retirement are ones the gate opens, which is
	// the half of "Compute and retirement included" this file can see: what the
	// retirement does inside them is its own (init_retire.go).
	for _, name := range []string{initflow.Installation, initflow.Installation2, initflow.Repository} {
		if !e.managedStage(name) {
			t.Errorf("the %s stage is refused the gate, so the retirement beside the Terraform roots is not reachable in a session at all", name)
		}
	}

	// What the predicate buys, driven through the loop: the gate's answer is
	// per stage, and the loop's own arm for a session is the one that applies a
	// stage it opened. A stage that counts its Apply is what shows which arm
	// ran; its name is the whole of what the loop decides on.
	applied := 0
	res, err := initflow.Run(t.Context(), []initflow.Stage{countingStage{name: initflow.Compute, applied: &applied}}, e.options())
	if err != nil {
		t.Fatalf("the loop failed the run instead of running the stage: %v", err)
	}
	if applied != 1 {
		t.Errorf("the loop entered the %s stage's Apply %d time(s) in a coding agent's session: a stage the gate opens is applied there, and the stage's own steps judge what it writes (D1016)", initflow.Compute, applied)
	}
	if stateOf(res, initflow.Compute) != initflow.Changed {
		t.Errorf("the stage the gate opened is %s in the result, want %s: %+v", stateOf(res, initflow.Compute), initflow.Changed, res.Stages)
	}

	// And the other way round: a stage of the never-list is refused by the
	// loop, before anything of it runs.
	refusedApplied := 0
	res, err = initflow.Run(t.Context(), []initflow.Stage{countingStage{name: initflow.Secrets, applied: &refusedApplied}}, e.options())
	if err != nil {
		t.Fatalf("the loop failed the run: %v", err)
	}
	if refusedApplied != 0 {
		t.Errorf("the loop entered the %s stage's Apply: no gate may open it, so the session's own refusal is what it gets", initflow.Secrets)
	}
	if stateOf(res, initflow.Secrets) != initflow.NeedsYou || len(res.Left) != 1 {
		t.Fatalf("a stage of the never-list is %s with %d step(s) left, want the owner's own step", stateOf(res, initflow.Secrets), len(res.Left))
	}
	if why := res.Left[0].Why + res.Left[0].Text; !strings.Contains(why, initflow.AgentRefusal("CLAUDECODE")) {
		t.Errorf("the never-list's step does not carry the session's own refusal: %q", why)
	}
}

// countingStage is a stage of a test's own with a name out of the program's
// table: what the loop decides on is the name (Options.ManagedGate is asked
// with it), so this is how a test sees which arm ran.
type countingStage struct {
	name    string
	applied *int
}

func (s countingStage) Name() string { return s.name }

func (s countingStage) Check(context.Context) (initflow.Status, error) {
	return initflow.Status{State: initflow.Todo}, nil
}

func (s countingStage) Plan(context.Context, initflow.Env) (initflow.Plan, error) {
	return initflow.Plan{Detail: "one change"}, nil
}

func (s countingStage) Apply(context.Context, initflow.Env) (initflow.Outcome, error) {
	*s.applied++
	return initflow.Outcome{Changed: true, Detail: "one change"}, nil
}

func (s countingStage) Verify(context.Context) error { return nil }

func (s countingStage) Left() initflow.Left {
	return initflow.Left{Stage: s.name, Kind: initflow.LeftCommand, Text: "run it at a terminal"}
}

// agentFlagTable is the refused set, exactly: the flags of a converge that
// shape the installation, with the option field each fills. table says whether
// the flag is a row of initOptions.installationFlagSet (the shaping rows) or
// one of the three the read adds beside the table — the state bucket, the
// region and the GitHub App ID — which is the difference the doc's own rows
// carry. Those three are not rows of the table because they are read from this
// run's options rather than being flags of a converge's own list, and one of
// them, --github-app-id, is a flag the --repo walk accepts (init.go's
// installationFlags reads the table, and the App ID has never been in it).
type agentFlagCase struct {
	flag  string
	table bool
	set   func(*initOptions)
}

func refusedAgentFlags() []agentFlagCase {
	return []agentFlagCase{
		{"--budget", true, func(o *initOptions) { o.budget = 5 }},
		{"--budget-currency", true, func(o *initOptions) { o.budgetCurrency = "USD" }},
		{"--budget-mode", true, func(o *initOptions) { o.budgetMode = "enforce" }},
		{"--budget-admin", true, func(o *initOptions) { o.budgetAdminsChanged = true }},
		{"--alert-email", true, func(o *initOptions) { o.alertEmailChanged = true }},
		{"--billing-account", true, func(o *initOptions) { o.billingAccount = "012345-6789AB-CDEF01" }},
		{"--link-billing", true, func(o *initOptions) { o.linkBilling = "012345-6789AB-CDEF01" }},
		{"--operator", true, func(o *initOptions) { o.operatorsChanged = true }},
		{"--admin", true, func(o *initOptions) { o.adminsChanged = true }},
		{"--create-project", true, func(o *initOptions) { o.createProject = true }},
		{"--display-name", true, func(o *initOptions) { o.displayName = "Aurora" }},
		{"--parent", true, func(o *initOptions) { o.parent = "organizations/1" }},
		{"--firebase-project", true, func(o *initOptions) { o.firebase = initProject }},
		{"--runs-bucket", true, func(o *initOptions) { o.runsBucket = "fugaro-runs-proj-1234" }},
		{"--base", true, func(o *initOptions) { o.baseKinds = []string{"go"} }},
		{"--base-image", true, func(o *initOptions) { o.baseImageChanged = true }},
		{"--image-source", true, func(o *initOptions) { o.imageSource = "gcr.io/x/y" }},
		{"--expect-digest", true, func(o *initOptions) { o.expectDigests = []string{"sha256:0"} }},
		{"--replace-image", true, func(o *initOptions) { o.replaceImages = []string{"a=b"} }},
		{"--github-app-id", false, func(o *initOptions) { o.githubAppID = "42" }},
		{"--config-only", true, func(o *initOptions) { o.configOnly = true }},
		{"--no-log-isolation", true, func(o *initOptions) { o.noLogIsolation = true }},
		{"--bake-repos", true, func(o *initOptions) { o.bakeReposChanged = true }},
		{"--rigor", true, func(o *initOptions) { o.rigor = "strict" }},
		{"--location", true, func(o *initOptions) { o.location = "eu" }},
		{"--state-bucket", false, func(o *initOptions) { o.stateBucket = "gs://state" }},
		{"--region", false, func(o *initOptions) { o.cloud.region = "us-east5" }},
	}
}

// liftedAgentFlags are the three the table does not refuse: the two D3425 lifts
// by name and the one the acceptance admits with them.
func liftedAgentFlags() []agentFlagCase {
	return []agentFlagCase{
		{"--publish-config", true, func(o *initOptions) { o.publishConfig = true }},
		{"--registry-cleanup", true, func(o *initOptions) { o.registryCleanup = "all" }},
		{"--scheduler-region", true, func(o *initOptions) { o.schedulerRegion = "us-east5" }},
	}
}

// TestAgentRefusedKeepListFlags: the keep list of D3425 as amended (O3) is the
// refused set and nothing else. Every flag of it refuses the run the gate whole
// — the run keeps its own confirmations and pays for no mark read, because the
// plan it writes is the argument's own — and the three the decision lifts are
// let through, so the doc's table is what the code reads and not the other way
// round.
func TestAgentRefusedKeepListFlags(t *testing.T) {
	doc := readDoc(t, "docs/ground-rules/agent-flags.md")
	refusedDoc := between(doc, "## Refused", "## Admitted")
	admittedDoc := between(doc, "## Admitted", "## Reads")

	gate := func(o *initOptions) *initRun {
		r := &initRun{o: o, w: io.Discard, cmd: NewRootCmd()}
		r.gate = &initGate{managed: true}
		return r
	}
	for _, c := range refusedAgentFlags() {
		o := &initOptions{door: updateDoor.name}
		c.set(o)
		r := gate(o)
		if !r.shapesTheInstallation() || r.gateable() {
			t.Errorf("%s does not refuse the run the gate (shapesTheInstallation %v, gateable %v): the installation-shaping flags of D3425's keep list stay a person's, and docs/ground-rules/agent-flags.md is the table", c.flag, r.shapesTheInstallation(), r.gateable())
		}
		if c.table {
			if got := o.shapingFlags(); !slices.Equal(got, []string{c.flag}) {
				t.Errorf("%s's set reads %v from shapingFlags, want just itself: the table is the refused set exactly", c.flag, got)
			}
		} else if got := o.shapingFlags(); len(got) != 0 {
			t.Errorf("%s is a shaping flag of the table: %v", c.flag, got)
		}
		if !strings.Contains(refusedDoc, "`"+c.flag+"`") {
			t.Errorf("docs/ground-rules/agent-flags.md does not refuse %s: the refused set is that table, exactly", c.flag)
		}
	}
	for _, c := range liftedAgentFlags() {
		o := &initOptions{door: updateDoor.name}
		c.set(o)
		if got := o.shapingFlags(); len(got) != 0 {
			t.Errorf("%s shapes the installation (%v): it is one of the flags D3425 lifts, so a run carrying it is admitted to the gate", c.flag, got)
		}
		if r := gate(o); !r.gateable() {
			t.Errorf("%s refuses the run the gate: the flag leaves the installation as it is", c.flag)
		}
		if !strings.Contains(admittedDoc, "`"+c.flag+"`") {
			t.Errorf("docs/ground-rules/agent-flags.md does not admit %s", c.flag)
		}
	}
	// The table's other direction: the doc may not refuse a flag this test does
	// not, or a row nobody reads would go on telling a reader that a flag is a
	// person's. --allow-delete is the one row that is not a flag of the command
	// at all, and the doc says so.
	known := map[string]bool{"--allow-delete": true}
	for _, c := range refusedAgentFlags() {
		known[c.flag] = true
	}
	for _, name := range flagNamesIn(refusedDoc) {
		if !known[name] {
			t.Errorf("docs/ground-rules/agent-flags.md refuses %s, and nothing in init.go reads it: the refused set is the table, exactly", name)
		}
	}
	// --allow-delete is gone from the command (DG2, D3431), which is the row
	// above saying so rather than the flag being refused.
	up, _, err := NewRootCmd().Find([]string{"update"})
	if err != nil {
		t.Fatalf("the root has no update command: %v", err)
	}
	if f := up.Flags().Lookup("allow-delete"); f != nil {
		t.Errorf("--allow-delete is still a flag of the command (%s): a removal is judged by what it deletes", f.Usage)
	}
}

// flagNamesIn is the `--flag` names a piece of the doc carries, in order.
func flagNamesIn(s string) []string {
	var out []string
	for _, m := range regexp.MustCompile("`--[a-z0-9-]+`").FindAllString(s, -1) {
		out = append(out, strings.Trim(m, "`"))
	}
	return out
}
