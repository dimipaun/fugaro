package runner

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

func TestRegistryEntryRecipe(t *testing.T) {
	r := &run{spec: &task.Spec{Repo: "acme/app", Task: "x"}, cfg: &config.Config{},
		rec: &runstore.Record{Recipe: &runstore.RecipeRecord{Name: "claude-solo", Source: "catalog"}}}
	if e := r.registryEntry(); e.Recipe != "claude-solo" {
		t.Fatalf("entry = %+v", e)
	}
	r.rec.Recipe.Name = "default"
	if e := r.registryEntry(); e.Recipe != "" {
		t.Fatalf("a default run names its recipe: %+v", e)
	}
	r.rec.Recipe = nil
	if e := r.registryEntry(); e.Recipe != "" {
		t.Fatalf("entry = %+v", e)
	}
}

// The registry entry carries the repositories the run reads and never writes,
// in the task's own order (D3705): a live view spells them with the written
// repo in one cell, and `watch --json` and `runs ls --json` carry the row's
// `all_repos`. They come from the task, which is where the launcher recorded
// them.
func TestRegistryEntryContextRepos(t *testing.T) {
	r := &run{
		spec: &task.Spec{Repo: "o/api", Task: "x", ContextRepos: []string{"o/web", "o/db"}},
		cfg:  &config.Config{}, rec: &runstore.Record{},
	}
	if got := r.registryEntry().ContextRepos; !reflect.DeepEqual(got, []string{"o/web", "o/db"}) {
		t.Fatalf("contextRepos = %v, want the task's list in order", got)
	}
	// A task with no --context carries none, and the child is omitted.
	r.spec.ContextRepos = nil
	if got := r.registryEntry().ContextRepos; len(got) != 0 {
		t.Fatalf("a run with no context repositories writes %v", got)
	}
}

// The registry entry carries the rigor mode the run resolved and the layer
// that won it, read from the record the runner just folded them into: a live
// row in `fugaro watch` is built from this entry, so the two are one value
// (rigor-modes plan T1.7, F40).
func TestRegistryEntryMode(t *testing.T) {
	r := &run{spec: &task.Spec{Repo: "acme/app", Task: "x"}, cfg: &config.Config{},
		rec: &runstore.Record{Rigor: &runstore.RigorRecord{Level: rigor.Critical, From: rigor.FromArea}}}
	if e := r.registryEntry(); e.Mode != "critical" || e.From != "area" {
		t.Fatalf("entry = %+v", e)
	}
	// A record with no rigor block — every record written before the mode
	// existed — names neither, and the entry carries neither.
	r.rec.Rigor = nil
	if e := r.registryEntry(); e.Mode != "" || e.From != "" {
		t.Fatalf("entry = %+v", e)
	}
}

// The registry entry — what a run says about itself while it runs, and what
// the console lists it by — carries the run's own job title, from the ONE
// place every surface reads (task.Spec.TitleLine): the launcher's --title,
// else the task prompt's first line. A brief opening with a shared preamble
// would otherwise make every run of it read identically.
//
// Mutation (build the title from the task's first line instead of
// Spec.TitleLine): the entry shows "Read the plan first." and this test
// fails.
func TestRegistryEntryCarriesTheJobTitle(t *testing.T) {
	r := &run{
		spec: &task.Spec{Repo: "acme/app", Task: "Read the plan first.\n\nThen fix it.", Title: "Ship the flaky-test fix"},
		cfg:  &config.Config{}, rec: &runstore.Record{},
	}
	if got := r.registryEntry().Title; got != "Ship the flaky-test fix" {
		t.Fatalf("title = %q, want the run's own title", got)
	}
	// With no title the entry is exactly what it always was: the task's
	// first line.
	r.spec.Title = ""
	if got := r.registryEntry().Title; got != "Read the plan first." {
		t.Fatalf("title = %q, want the task's first line", got)
	}
}

// The registry entry names no auth (D3763, F8): what a run's calls go out on
// is the routing table's answer, carried per stage as `source`, and the member
// was the last place a run's feed carried one. It stays on budget.AgentEntry so
// an entry an older image wrote still decodes (RA26 reads its oauth mark), and
// the rules keep its leaf while such an image can run.
func TestRegistryEntryCarriesNoAuth(t *testing.T) {
	r := &run{
		spec: &task.Spec{Repo: "acme/app", Task: "x"},
		cfg:  &config.Config{}, rec: &runstore.Record{},
	}
	if got := r.registryEntry().Auth; got != "" {
		t.Fatalf("the entry names the auth %q, want none", got)
	}
}

// A long title is clipped to 80 runes and redacted, like every other string
// the run publishes about itself: the entry is shown in a terminal and sent
// to the registry.
func TestRegistryEntryTitleIsClippedAndRedacted(t *testing.T) {
	r := &run{
		spec: &task.Spec{Repo: "acme/app", Task: "x", Title: strings.Repeat("日", 100)},
		cfg:  &config.Config{}, rec: &runstore.Record{},
	}
	if got := []rune(r.registryEntry().Title); len(got) != 80 {
		t.Fatalf("title = %q (%d runes), want the first 80", string(got), len(got))
	}
	r.spec.Title = "deploy with super-secret-token"
	r.addSecret("super-secret-token")
	if got := r.registryEntry().Title; got != "deploy with [REDACTED]" {
		t.Fatalf("title = %q, want the secret redacted", got)
	}
}

// TestRegistryEntryNamesTheJudgeModel: a judge run's row names the model the
// judge runs on, and any other run's the coder's.
func TestRegistryEntryNamesTheJudgeModel(t *testing.T) {
	r := &run{spec: &task.Spec{Repo: "acme/app", Task: "x"}, rec: &runstore.Record{},
		cfg: &config.Config{Agent: config.Agent{Models: config.ModelRoles{Coder: "claude-opus-5-5"}}}}
	r.judgeModel = "vendor/model-b"
	if e := r.registryEntry(); e.Coder != "claude-opus-5-5" {
		t.Errorf("a run with no judge step names %q, want the coder", e.Coder)
	}
	r.rcp = judgeRecipe()
	if e := r.registryEntry(); e.Coder != "vendor/model-b" {
		t.Errorf("a judge run names %q, want the judge model", e.Coder)
	}
	r.judgeModel = ""
	if e := r.registryEntry(); e.Coder != "claude-opus-5-5" {
		t.Errorf("a judge run with no judge model names %q, want the coder", e.Coder)
	}
}
