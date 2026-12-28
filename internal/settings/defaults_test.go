package settings

import (
	"slices"
	"strconv"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// minimalRepo and minimalRepoWorkflow are the smallest fugaro.yaml
// config.Resolve accepts, without and with a workflow: the resolved config
// applyDefaults produces is what every row claiming a concrete default is
// pinned against.
const (
	minimalRepo = `version: 1
project: workspace-a
git:
  provider: github
workflows:
  web:
    commands:
      test: go test ./...
      build: go build ./...
`
	minimalRepoWorkflow = minimalRepo + `  api:
    commands:
      test: go test ./...
      build: go build ./...
`
)

// minimalLocal is the smallest local config localcfg.Parse accepts, which is
// what the local loader's own defaults are read back out of. It writes no
// version: so the loader's own fill for that key is what the reader below
// reads back.
const minimalLocal = `name: workspace-a
gcp_project: proj-1234
region: us-east5
runs_bucket: fugaro-runs-proj-1234
`

// TestRegistryDefaultsMatchApplyDefaults is what keeps the DEFAULT column from
// parting company with a real run: every row that claims a concrete default
// must name the value applyDefaults actually leaves in place. A row whose
// default is an "unset means" sentence states a decision rather than a value
// and is out of scope here by design (spec §2.4) — which is why the test also
// fails when a row acquires a value and no reader.
func TestRegistryDefaultsMatchApplyDefaults(t *testing.T) {
	plain, _, ps := config.Resolve([]byte(minimalRepo), nil)
	if len(ps) > 0 {
		t.Fatalf("the minimal repository is refused: %v", ps)
	}
	withWorkflow, _, ps := config.Resolve([]byte(minimalRepoWorkflow), nil)
	if len(ps) > 0 {
		t.Fatalf("the minimal repository with a workflow is refused: %v", ps)
	}
	web := withWorkflow.Workflows["web"]
	// local is the local config the loader leaves in place for a file that
	// sets no key the loader fills (localcfg.Parse).
	local, err := localcfg.Parse([]byte(minimalLocal))
	if err != nil {
		t.Fatalf("the minimal local config is refused: %v", err)
	}

	readers := map[string]func() string{
		"git.base_branch":    func() string { return plain.Git.BaseBranch },
		"git.pr.early_draft": func() string { return strconv.FormatBool(*plain.Git.PR.EarlyDraft) },

		"agent.max_budget_usd": func() string {
			return strconv.FormatFloat(plain.Agent.MaxBudgetUSD, 'f', -1, 64)
		},
		"agent.first_line_review":      func() string { return plain.Agent.FirstLineReview },
		"agent.workspace_beat":         func() string { return strconv.FormatBool(plain.Agent.WorkspaceBeatOn()) },
		"planning.decoupling":          func() string { return strconv.FormatBool(plain.Planning.DecouplingOn()) },
		"workflows.*.checkout":         func() string { return web.Checkout },
		"workflows.*.resources.cpu":    func() string { return strconv.Itoa(web.Resources.CPU) },
		"workflows.*.resources.memory": func() string { return web.Resources.Memory },
		"workflows.*.commands.reports": func() string { return joinReports(web.Commands.Reports) },
		"update_check": func() string {
			return strconv.FormatBool((&localcfg.Config{}).UpdateCheckEnabled())
		},
		"max_parallel":       func() string { return strconv.Itoa(local.MaxParallel) },
		"build.machine_type": func() string { return local.Build.MachineType },
		"local.version":      func() string { return strconv.Itoa(local.Version) },
		// The Issues section's two thresholds (T-IS15): the minimal local
		// file writes neither, so each reader reads the loader's own answer
		// back out through the accessor — the value a run gets.
		"issues.nudge_after_days": func() string {
			return strconv.Itoa((&localcfg.Config{}).NudgeAfterDays())
		},
		"issues.nudge_recurrence": func() string {
			return strconv.Itoa((&localcfg.Config{}).NudgeRecurrence())
		},
		// The ladder's own two (E3): the minimal local file states no
		// escalation: block, so each reader reads the loader's own answer back
		// out — the shipped scale, and the switch that ships on (D2046).
		"escalation.critical_path_factor": func() string {
			return strconv.FormatFloat((&localcfg.Config{}).EscalationThresholds().CriticalPathFactor, 'f', -1, 64)
		},
		"escalation.enabled": func() string {
			return strconv.FormatBool((&localcfg.Config{}).EscalationEnabled())
		},
		"escalation.ready_drafts": func() string {
			return strconv.FormatBool((&localcfg.Config{}).EscalationReadyDrafts())
		},
		// The shared images' retention (C8c): the minimal local file states no
		// images: block, so the reader reads the loader's own answer back out
		// — the 30 days a prune uses.
		"images.retention_days": func() string {
			return strconv.Itoa((&localcfg.Config{}).ImageRetentionDays())
		},
		// The two schedules (R13), with the defaults the rows claim (D3444):
		// the reports job paused, the catalog check not.
		"layer.jobs.reports.paused":       func() string { return strconv.FormatBool((&config.ProjectRepos{}).ReportsPaused()) },
		"layer.jobs.catalog_check.paused": func() string { return strconv.FormatBool((&config.ProjectRepos{}).CatalogCheckPaused()) },
		// The level-3 switch (D1517, SC8): a layer with no security: block —
		// and a block that writes no always_level_3 — forces nothing, which is
		// the false the row claims. The reader is the one a run has: the
		// block's field, read off a layer that has none.
		"layer.security.always_level_3": func() string {
			l := &config.ProjectRepos{}
			return strconv.FormatBool(l.Security != nil && l.Security.AlwaysLevel3)
		},
	}
	for _, r := range Rows() {
		if r.Default.Value == "" {
			continue
		}
		read, ok := readers[r.Key]
		if !ok {
			t.Errorf("%s: claims the default %q and nothing pins it", r.Key, r.Default.Value)
			continue
		}
		if got := read(); got != r.Default.Value {
			t.Errorf("%s: the registry says %q, applyDefaults leaves %q", r.Key, r.Default.Value, got)
		}
	}
	for key := range readers {
		r, ok := Lookup(key)
		if !ok {
			t.Errorf("%s: a reader for a key the registry does not hold", key)
			continue
		}
		if r.Default.Value == "" {
			t.Errorf("%s: a reader for a row whose default is a sentence", key)
		}
	}
}

// TestRetiredAuthRowsCarryNoDefault: the two retired rows stay (D3766, D3761)
// and claim no built-in default value: a repository has no auth setting any more,
// the project's routing table and pools decide a model call's credential, and
// what each row reads is an "unset means" sentence rather than the `vertex` it
// used to read from "vertex" (RA15).
func TestRetiredAuthRowsCarryNoDefault(t *testing.T) {
	for _, key := range []string{"agent.auth", "layer.defaults.agent.auth"} {
		r, ok := Lookup(key)
		if !ok {
			t.Fatalf("%s: the retired row is gone, and it stays as a retired key's projection", key)
		}
		if r.Default.Value != "" || r.Default.Const != "" {
			t.Errorf("%s: Default = {%q %q}, want no default value", key, r.Default.Value, r.Default.Const)
		}
		if r.RetiredWhy == "" {
			t.Errorf("%s: the row is not retired any more", key)
		}
	}
}

// TestPlanningDecouplingDefaultsOn: Fugaro ships the dependency-breaking pass
// on, so the registry states a value rather than an "unset means" sentence and
// a repository that writes no planning: block gets that value — what
// `fugaro settings planning.decoupling --json` prints for it, and what the
// parallelism skill reads before it decides to run the pass at all (D1813).
func TestPlanningDecouplingDefaultsOn(t *testing.T) {
	r, ok := Lookup("planning.decoupling")
	if !ok {
		t.Fatal("planning.decoupling: the registry has no such key")
	}
	if r.Default.Value != "true" || r.Default.Const != "config.DefaultPlanningDecoupling" {
		t.Errorf("planning.decoupling: Default = {%q %q}, want the pass on and the constant that holds it", r.Default.Value, r.Default.Const)
	}
	// The narrowest layer that sets the key decides (D1813): the key is a
	// preference, not a bound, so a repository's own value replaces the
	// project's rather than only tightening it.
	if r.Merge != Replace {
		t.Errorf("planning.decoupling: Merge = %q, want %q", r.Merge, Replace)
	}
	if !slices.Equal(r.Layers, []string{LayerProject, LayerRepo}) {
		t.Errorf("planning.decoupling: Layers = %v, want the project and the repository", r.Layers)
	}
	c, _, ps := config.Resolve([]byte(minimalRepo), nil)
	if len(ps) > 0 {
		t.Fatalf("the minimal repository is refused: %v", ps)
	}
	if !c.Planning.DecouplingOn() {
		t.Error("a file that writes no planning: block resolved the pass off")
	}
}

// joinReports renders a report list the way the DEFAULT column does.
func joinReports(v []string) string {
	out := ""
	for i, s := range v {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}
