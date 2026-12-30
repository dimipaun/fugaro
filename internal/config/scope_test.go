package config

import (
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
)

func TestScopeOf(t *testing.T) {
	for path, want := range map[string]Scope{
		"workflows.web.commands.test":                 InTemplate | InRepo,
		"workflows.web.commands.rerun_failed.command": InTemplate | InRepo,
		"workflows.web.secrets":                       InTemplate | InRepo,
		"git.provider":                                InProject | InRepo,
		// agent.model is B3's move: the project sets it for every repository of
		// it and `--model` is the one override left to a run, so the
		// repository's own file is off the row (XB1).
		"agent.model": InProject | InOverride,
	} {
		row, ok := ScopeOf(path)
		if !ok || row.In != want {
			t.Errorf("ScopeOf(%s) = %v %v, want %v", path, row.In, ok, want)
		}
	}
	if _, ok := ScopeOf("agent.colour"); ok {
		t.Error("agent.colour has a scope")
	}
	if s := (InProject | InRepo).String(); s != "project, repo" {
		t.Errorf("String = %q", s)
	}
}

// TestScopesIncludesCompression pins agent.compression's scope (design
// headroom-compression.md §4, decision P11's fourth edit): the project layer
// and a template are the same launcher-writable bucket object agent.oauth_token
// already distrusts, so neither may set it — and the row must exist at all, or
// the project layer would treat the key as unknown instead of out of scope. A
// repository's file is refused too (F16: the launcher's compression gate admits
// no value but the empty one it defaults to), so the override is the one scope
// left, which is the direction --no-compression takes (DK1, D3299).
func TestScopesIncludesCompression(t *testing.T) {
	i := slices.IndexFunc(Scopes, func(r ScopeRow) bool { return r.Key == "agent.compression" })
	if i < 0 {
		t.Fatal("agent.compression has no Scopes row")
	}
	if Scopes[i].In != InOverride {
		t.Errorf("agent.compression scope = %v, want InOverride", Scopes[i].In)
	}
}

// TestProjectLayerRefusesCompression is the consequence TestScopesIncludesCompression
// only implies: a project layer that sets defaults.agent.compression is refused
// for being out of scope, not for naming an unknown key.
func TestProjectLayerRefusesCompression(t *testing.T) {
	const doc = `
defaults:
  agent:
    compression: headroom
`
	_, ps := ParseProjectRepos([]byte(doc), ReposAnchor{Project: "example", GCPProject: "example-1a2b3c"})
	if len(ps) == 0 {
		t.Fatal("the project layer accepted defaults.agent.compression")
	}
	if !slices.ContainsFunc(ps, func(p Problem) bool { return strings.Contains(p.Message, "may only be set in") }) {
		t.Errorf("the project layer refused compression for the wrong reason: %+v", ps)
	}
}

// TestGitAuthorIsRepoOnly pins git.author's row (A2a, D604/D606) and its
// consequence: the key is the repository's own opt-in, so a project layer
// that writes defaults.git.author is refused for being out of scope and not
// for naming a key the project layer does not know — the distinction the row
// itself makes, since an unlisted key falls through to the wrong sentence.
func TestGitAuthorIsRepoOnly(t *testing.T) {
	i := slices.IndexFunc(Scopes, func(r ScopeRow) bool { return r.Key == "git.author" })
	if i < 0 {
		t.Fatal("git.author has no Scopes row: a project layer that writes it is refused as an unknown key")
	}
	if Scopes[i].In != InRepo {
		t.Errorf("git.author scope = %v, want InRepo alone", Scopes[i].In)
	}
	_, ps := ParseProjectRepos([]byte("defaults:\n  git:\n    author: launcher\n"), ReposAnchor{Project: "example", GCPProject: "example-1a2b3c"})
	if !slices.ContainsFunc(ps, func(p Problem) bool { return strings.Contains(p.Message, "may only be set in") }) {
		t.Errorf("the project layer refused defaults.git.author for the wrong reason: %+v", ps)
	}
}

// TestReviewAllowForksScopeRemoved (owner ruling 2026-10-12): the key no
// longer exists at all (review mode is trusted-author-only; there is no
// opt-in for untrusted ones to remove a scope row for), so it must not be
// in Scopes under any layer.
func TestReviewAllowForksScopeRemoved(t *testing.T) {
	if _, ok := ScopeOf("review.allow_forks"); ok {
		t.Fatal("review.allow_forks is still a known scope; it should not exist at all")
	}
}

// TestScopesGoldenTableNamesTheVisionKey (V1, D2003) pins the row the golden
// table below gained, on its own so the reason survives the table: the vision
// slot is a model the project layer sets for every repository of it, exactly as
// the coder's row is — B3 moved the model choice out of a repository's file in
// release B (XB1) — and it is written beside the three slots it belongs to.
func TestScopesGoldenTableNamesTheVisionKey(t *testing.T) {
	i := slices.IndexFunc(Scopes, func(r ScopeRow) bool { return r.Key == "agent.models.vision" })
	if i < 0 {
		t.Fatal("agent.models.vision has no Scopes row: a repository that writes it is refused as an unknown key, and the project layer treats defaults.agent.models.vision as one")
	}
	if Scopes[i].In != InProject {
		t.Errorf("agent.models.vision scope = %v, want InProject: the model choice is the project's (XB1)", Scopes[i].In)
	}
	if i == 0 || Scopes[i-1].Key != "agent.models.background" {
		t.Errorf("agent.models.vision is written after %s, want it beside the three slots", Scopes[max(i-1, 0)].Key)
	}
}

// TestScopeRefusesTheVisionKeyInATemplate (V1, D2003): the vision slot is a
// project and repository key and not a template's. A template is the launcher's
// template for one run of one workflow (docs/layered-config/spec.md §5), and
// which model stands in for a stage that cannot read an image is the
// repository's decision about its own runs — so the project layer refuses the
// key inside templates:, at the template that wrote it.
func TestScopeRefusesTheVisionKeyInATemplate(t *testing.T) {
	const doc = `
version: 1
project: example
gcp_project: example-1a2b3c
templates:
  p:
    agent:
      models:
        vision: deepseek/deepseek-v4.1-flash
`
	row, ok := ScopeOf("agent.models.vision")
	if !ok || row.In&InTemplate != 0 {
		t.Errorf("ScopeOf(agent.models.vision) = %v %v, want a row without the template scope", row.In, ok)
	}
	_, ps := ParseProjectRepos([]byte(doc), ReposAnchor{Project: "example", GCPProject: "example-1a2b3c"})
	if len(ps) != 1 || ps[0].Path != "templates.p.agent" {
		t.Fatalf("a template that sets a vision model: problems = %v, want one at templates.p.agent", ps)
	}
	if !strings.Contains(ps[0].Message, "is not a fugaro.yaml key") {
		t.Errorf("the refusal reads %q, want the template-key one", ps[0].Message)
	}
}

// TestScopesMatchDesignDoc pins, row by row, the layer set of every key in
// config.Scopes against the table of docs/layered-config/spec.md §5 (the
// plan's Task 1). A key whose scope changes, or a key added without a row
// here, fails this test. (Renamed from TestScopeTableMatchesDocs, Task 18:
// that name now belongs to docs_scope_test.go's test against
// docs/repo-settings.md, the user-facing doc this design table feeds.)
func TestScopesMatchDesignDoc(t *testing.T) {
	want := map[string]Scope{
		"version":     InRepo,
		"project":     InRepo,
		"gcp_project": InRepo,
		"template":    InRepo,

		"git.provider":                 InProject | InRepo,
		"git.base_branch":              InRepo,
		"git.author":                   InRepo,
		"git.pr.labels":                InProject | InRepo,
		"git.pr.reviewers":             InRepo,
		"git.pr.early_draft":           InProject | InRepo,
		"git.pr.checkpoints":           InProject | InRepo,
		"git.pr.title_pattern":         InProject | InRepo,
		"git.pr.title_fallback_prefix": InProject | InRepo,
		"readonly_paths":               InRepo,
		"merge.rules":                  InRepo,
		"merge.tests":                  InRepo,
		"merge.method":                 InRepo,

		"agent.auth": InProject | InRepo,
		// D3237 lifted the model choice to the project, and release B took the
		// repository half off these rows (XB1): the project sets each model,
		// `--model` is the one override a run has, and a repository's own file
		// is refused on the default branch and dropped, named, on any other ref.
		"agent.model":             InProject | InOverride,
		"agent.models.coder":      InProject,
		"agent.models.reviewer":   InProject,
		"agent.models.background": InProject,
		// The vision slot (V1, D2003): a model a stage runs when its own
		// cannot read an image, set by a repository as its own or by the
		// project for every repository of it.
		"agent.models.vision": InProject,
		// The diagnose slot (D1607): the model a local diagnosis runs on, set
		// by a repository as its own or by the project for every repository of
		// it, as the four slots above are.
		"agent.models.diagnose": InProject,
		// The five crafts — the spec's four (docs/model-crafts/spec.md §3) and
		// the escalation ladder's merge judge (E6). A craft's model is a
		// project default, as agent.models.* is; its access is not, and is a
		// repository's own choice among the credentials the owner allow-lists.
		"agent.crafts.coder.model":            InProject,
		"agent.crafts.coder.access":           InRepo,
		"agent.crafts.review.model":           InProject,
		"agent.crafts.review.access":          InRepo,
		"agent.crafts.senior-review.model":    InProject,
		"agent.crafts.senior-review.access":   InRepo,
		"agent.crafts.security-review.model":  InProject,
		"agent.crafts.security-review.access": InRepo,
		"agent.crafts.merge-judge.model":      InProject,
		"agent.crafts.test-selector.model":    InProject,
		"agent.crafts.merge-judge.access":     InRepo,
		"agent.crafts.test-selector.access":   InRepo,
		// A craft's skill list is both layers' (docs/craft-skills, D5520).
		"agent.crafts.coder.skills":           InProject | InRepo,
		"agent.crafts.review.skills":          InProject | InRepo,
		"agent.crafts.senior-review.skills":   InProject | InRepo,
		"agent.crafts.security-review.skills": InProject | InRepo,
		// The retired grades' models stay lifted keys (D4577).
		"model_grades.strong.model":        InNoLayer,
		"model_grades.strongest.model":     InNoLayer,
		"agent.review_rounds":              InProject | InRepo | InOverride,
		"agent.max_budget_usd":             InProject | InRepo | InOverride,
		"agent.instructions":               InRepo,
		"agent.review":                     InRepo,
		"agent.max_output_tokens.coder":    InRepo,
		"agent.max_output_tokens.reviewer": InRepo,
		"agent.max_run_tokens":             InRepo,
		"agent.first_line_review":          InProject | InRepo,
		"agent.first_line_rounds":          InProject | InRepo,
		// The per-level review block (L1.3, D722): four keys per level, each its
		// own row because a level's settings are read one by one. The level's
		// model is B3's move like the roles' (XB1); effort, none and focus stay
		// the repository's to set.
		"agent.levels.l1.model":    InProject,
		"agent.levels.l1.effort":   InProject | InRepo,
		"agent.levels.l1.none":     InProject | InRepo,
		"agent.levels.l1.focus":    InProject | InRepo,
		"agent.levels.l2.model":    InProject,
		"agent.levels.l2.effort":   InProject | InRepo,
		"agent.levels.l2.none":     InProject | InRepo,
		"agent.levels.l2.focus":    InProject | InRepo,
		"agent.levels.l3.model":    InProject,
		"agent.levels.l3.effort":   InProject | InRepo,
		"agent.levels.l3.none":     InProject | InRepo,
		"agent.levels.l3.focus":    InProject | InRepo,
		"agent.adversarial_rounds": InProject | InRepo,
		// The stop rule's time half (the owner's ruling of 2026-11-08): a share
		// of the run's budget, so it sits where the workflow's timeouts do and
		// the project layer — the layer that knows them — may set it.
		"agent.review_stop_fraction": InProject | InRepo,
		// The keep-warm beat's switch (R10 of docs/workspace-service/, D2985):
		// both scopes for the stop fraction's reason — a run's own behaviour,
		// configured where the run's other behaviour is. A launcher-writable
		// layer is not the sharper concern here that it is for agent.triage:
		// a beat nobody sends costs a cold start at a call and never a
		// credential, so the narrowest layer deciding it is not a widening.
		// The row is printed in docs/repo-settings.md, which
		// TestScopeTableMatchesDocs keeps equal to config.Scopes.
		"agent.workspace_beat": InProject | InRepo,
		"agent.recipe":         InProject | InRepo | InOverride,
		// Named oauth tokens plan Task 6 (docs/named-oauth-tokens/spec.md §3
		// T2): added after agent.recipe, in config.Scopes already; the design
		// doc's own §5 table (which this golden map otherwise mirrors) gains
		// its row in Task 9, once the shipped shape is documented.
		"agent.oauth_token": InRepo | InOverride,
		// Headroom compression plan Task 1 (docs/headroom-compression/spec.md
		// §4): the project layer is out for the reason agent.oauth_token's is,
		// and the override is one-directional (--no-compression only), which the
		// scope table does not express. A repository's file lost its bit in DK1
		// (D3299): F16's compression gate refuses it already, so the row names
		// the one scope that still reaches the key.
		"agent.compression": InOverride,
		// The triage stage's switch (docs/post-review-triage, T-TR5, D1854) is
		// repo-only, and not even a task flag: a launcher writes the task, and
		// the project layer travels inside it (task.Spec.ProjectRepos), so a
		// layer key would be a second home for the switch — reachable from
		// whatever revision the launcher read, including the checkout under
		// review, which could put the stage back after the base branch took it
		// away. The design doc's §5 table does not name every key
		// (agent.compression and agent.review_stop_fraction are not there
		// either); the row is printed in docs/repo-settings.md, which
		// TestScopeTableMatchesDocs keeps equal to config.Scopes.
		"agent.triage": InRepo,
		// The review-against-task switch (R7 of docs/review-against-task/) is
		// repo-only for the triage switch's reason one step sharper: the key
		// decides whether a review judges a run's own work against what was
		// asked, so a launcher-writable layer is the one home that could turn
		// the check off from the revision under review. The design doc's §5
		// table is not the pin here, for the reason above; the row is printed
		// in docs/repo-settings.md, which TestScopeTableMatchesDocs keeps equal
		// to config.Scopes.
		"agent.review_against_task": InRepo,
		"agent.ci":                  InRepo,

		"budget.mode":           InRepo,
		"budget.per_run_usd":    InRepo,
		"budget.allowed_models": InRepo,
		"budget.per_day_usd":    InRepo,

		"governance.review_ratio":       InProject | InRepo,
		"governance.review_floor_calls": InProject | InRepo,
		"governance.max_subagents":      InProject | InRepo,
		"governance.stage_budget":       InProject | InRepo,
		"governance.stage_tokens":       InProject | InRepo,
		"governance.stage_timeout":      InProject | InRepo,
		"governance.tiers":              InProject | InRepo,

		"workflows.*.template":                  InRepo,
		"workflows.*.job_shape":                 InRepo,
		"workflows.*.base":                      InTemplate | InRepo,
		"workflows.*.image.node":                InTemplate | InRepo,
		"workflows.*.image.jdk":                 InRepo,
		"workflows.*.image.apt":                 InTemplate | InRepo,
		"workflows.*.image.setup":               InTemplate | InRepo,
		"workflows.*.image.skip_build_scripts":  InTemplate | InRepo,
		"workflows.*.checkout":                  InTemplate | InRepo,
		"workflows.*.image.tools":               InTemplate | InRepo,
		"workflows.*.image.key_files":           InRepo,
		"workflows.*.dockerfile":                InRepo,
		"workflows.*.commands.build":            InTemplate | InRepo,
		"workflows.*.commands.test":             InTemplate | InRepo,
		"workflows.*.commands.lint":             InTemplate | InRepo,
		"workflows.*.commands.fix":              InTemplate | InRepo,
		"workflows.*.commands.render":           InTemplate | InRepo,
		"workflows.*.commands.probe":            InTemplate | InRepo,
		"workflows.*.commands.preflight":        InRepo,
		"workflows.*.commands.rerun_failed":     InTemplate | InRepo,
		"workflows.*.commands.reports":          InTemplate | InRepo,
		"workflows.*.cache":                     InTemplate | InRepo,
		"workflows.*.secrets":                   InTemplate | InRepo,
		"workflows.*.publications":              InTemplate | InRepo,
		"workflows.*.env":                       InTemplate,
		"workflows.*.resources.cpu":             InTemplate | InRepo,
		"workflows.*.resources.memory":          InTemplate | InRepo,
		"workflows.*.timeouts.total":            InTemplate | InRepo | InOverride,
		"workflows.*.timeouts.stage":            InTemplate | InRepo,
		"workflows.*.timeouts.verify":           InTemplate | InRepo,
		"workflows.*.timeouts.render":           InTemplate | InRepo,
		"workflows.*.timeouts.finalize_reserve": InTemplate | InRepo,
		"workflows.*.rebuild.check":             InTemplate | InRepo,
		"workflows.*.rebuild.max_age":           InTemplate | InRepo,
		"workflows.*.rebuild.lockfiles":         InTemplate | InRepo,
		"workflows.*.rebuild.base":              InTemplate | InRepo,
		"workflows.*.rebuild.paths":             InTemplate | InRepo,

		"workflows.*.inputs.max_files":       InTemplate | InRepo,
		"workflows.*.inputs.max_bytes":       InTemplate | InRepo,
		"workflows.*.inputs.max_total_bytes": InTemplate | InRepo,

		"workflows.*.test_selection.loop_budget":      InRepo,
		"workflows.*.test_selection.final_budget":     InRepo,
		"workflows.*.test_selection.full_ci.workflow": InRepo,
		"workflows.*.known_failures.workflow":         InRepo,
		"workflows.*.known_failures.max":              InRepo,
		"workflows.*.needs":                           InRepo,
		// A repository's ask for an A/B reviewer arm (O12, the owner's ruling
		// of 2026-11-16): the repository's own file, as workflows.*.needs
		// beside it is, and for its reason.
		"workflows.*.ab.reviewer_arm": InRepo,

		// B9 (D3237): release B took the repository half off the row, and the
		// project layer's own ab: block — where `ab.repos.<owner/name>` and the
		// block's rate live — is not a document this table governs (XB1).
		"ab.rate": InNoLayer,

		"followup.trusted":      InRepo,
		"followup.allow_public": InRepo,

		// B11 (D3237): a repository's level and areas are the project's from
		// release B on (XB1) — `defaults.rigor.repos.<owner/name>`, and member
		// areas of the project's own — so the two rows keep the project alone.
		"rigor.default": InProject,
		"rigor.areas":   InProject,
		"rigor.repos":   InProject,

		"planning.decoupling": InProject | InRepo,
		"security.patterns":   InProject | InRepo,
	}

	seen := make(map[string]bool, len(Scopes))
	for _, row := range Scopes {
		seen[row.Key] = true
		wantIn, ok := want[row.Key]
		if !ok {
			t.Errorf("config.Scopes has key %q with no row in this test's golden table; add one from docs/layered-config/spec.md §5", row.Key)
			continue
		}
		if row.In != wantIn {
			t.Errorf("Scopes[%q].In = %v, want %v (docs/layered-config/spec.md §5)", row.Key, row.In, wantIn)
		}
	}
	for key := range want {
		if !seen[key] {
			t.Errorf("golden table has key %q, which is not in config.Scopes", key)
		}
	}
}

// TestExecutableKeys pins decision L7 option A: the keys a template may set
// that run as shell, in the job or in the image build.
func TestExecutableKeys(t *testing.T) {
	want := []string{
		"workflows.*.commands.build",
		"workflows.*.commands.test",
		"workflows.*.commands.lint",
		"workflows.*.commands.fix",
		"workflows.*.commands.render",
		"workflows.*.commands.probe",
		"workflows.*.commands.preflight",
		"workflows.*.commands.rerun_failed",
		"workflows.*.image.apt",
		"workflows.*.image.setup",
		"workflows.*.image.skip_build_scripts",
		"workflows.*.image.tools",
		"workflows.*.cache.warm",
		"workflows.*.publications",
		"workflows.*.env",
	}
	got := append([]string(nil), ExecutableKeys...)
	sort.Strings(got)
	sort.Strings(want)
	if len(got) != len(want) {
		t.Fatalf("ExecutableKeys = %v, want %v", ExecutableKeys, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("ExecutableKeys = %v, want %v", ExecutableKeys, want)
			break
		}
	}
}

// TestEveryImageFieldIsClassified walks the Image struct by reflection: every
// field's workflows.*.image.<yaml tag> path must be in ExecutableKeys or in
// NonExecutableImageKeys with a non-empty reason. A field added to Image
// without updating either list fails this test, so a future executable
// field (the next image.tools) cannot silently skip the
// --executable-changes gate (PR #244).
func TestEveryImageFieldIsClassified(t *testing.T) {
	typ := reflect.TypeOf(Image{})
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		tag, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		if tag == "" || tag == "-" {
			t.Fatalf("Image.%s has no yaml tag to classify", f.Name)
		}
		key := "workflows.*.image." + tag
		executable := slices.Contains(ExecutableKeys, key)
		reason, nonExecutable := NonExecutableImageKeys[key]
		switch {
		case executable && nonExecutable:
			t.Errorf("%s is in both ExecutableKeys and NonExecutableImageKeys", key)
		case !executable && !nonExecutable:
			t.Errorf("Image.%s (%s) is in neither ExecutableKeys nor NonExecutableImageKeys: classify it", f.Name, key)
		case nonExecutable && strings.TrimSpace(reason) == "":
			t.Errorf("%s has no reason in NonExecutableImageKeys", key)
		}
	}
}

// commandsNotExecutable lists Commands struct fields that never run as
// shell, with why. TestEveryCommandFieldIsExecutableOrExplained forces the
// next field someone adds to Commands into either ExecutableKeys or here,
// so it can't silently skip the config publish --executable-changes gate
// (L7 option A).
var commandsNotExecutable = map[string]string{
	"Reports":     "a list of result-file paths the agent reads, not code",
	"Shards":      "each shard's run folds into workflows.*.commands.test's joined string, already gated; when: and name: run no shell, and a shard's own rerun_failed is gated per shard (test-shards T12)",
	"BuildShards": "each shard's run folds into workflows.*.commands.build's joined string, already gated; when: and name: run no shell (build-shards T7)",
}

// TestEveryCommandFieldIsExecutableOrExplained walks every field of
// Commands by reflection: each must be in ExecutableKeys
// ("workflows.*.commands.<field>") or in commandsNotExecutable, never both,
// never neither.
func TestEveryCommandFieldIsExecutableOrExplained(t *testing.T) {
	typ := reflect.TypeOf(Commands{})
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if !f.IsExported() {
			continue // no yaml key to classify (Commands.items)
		}
		name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		if name == "" {
			t.Fatalf("Commands.%s has no yaml tag", f.Name)
		}
		key := "workflows.*.commands." + name
		_, explained := commandsNotExecutable[f.Name]
		inExec := slices.Contains(ExecutableKeys, key)
		switch {
		case inExec && explained:
			t.Errorf("Commands.%s (key %s) is in both ExecutableKeys and commandsNotExecutable", f.Name, key)
		case !inExec && !explained:
			t.Errorf("Commands.%s (key %s) is in neither ExecutableKeys nor commandsNotExecutable: classify it as one or the other", f.Name, key)
		}
	}
}
