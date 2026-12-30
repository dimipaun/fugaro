package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// wantRetired is R3's list (docs/credentials-belong-to-models/reconciliation.md)
// spelled out as this test's own expectation, so it is red before the table and
// the note exist at all: `auth` and `defaults.auth`, a repository's
// `agent.crafts.<craft>.access`, `model_grades.<grade>.access` in a repository's
// file (F38), and `agent.oauth_token`. R3's other keys — a stage's
// `claude_account` and `default_claude_account` — are the installation config's
// and the published node's, not a file's or a layer's, so they are not here:
// CM3's function answers for the two documents a repository and a project
// write.
var wantRetired = func() []RetiredKey {
	out := []RetiredKey{
		{Key: "agent.auth", In: InRepo},
		{Key: "agent.auth", In: InProject},
	}
	for _, craft := range CraftNames {
		out = append(out, RetiredKey{Key: "agent.crafts." + craft + ".access", In: InRepo})
	}
	return append(out, RetiredKey{Key: "agent.oauth_token", In: InRepo})
}()

// TestEveryRetiredKeyIsNamedWhereItIsWritten is CM3's red step and its whole
// point: a document that still writes a retired key is told so, with the path
// as that document writes it and the sentence a person reads. R3's list is
// written into a document of its own — a repository's file or a project layer,
// whichever the entry names — and the note has to come back.
//
// Mutation (run, restored): unmark one row (drop its Retired bits) or add a key
// to the table that R3 does not hold, and this test names it.
func TestEveryRetiredKeyIsNamedWhereItIsWritten(t *testing.T) {
	if len(wantRetired) == 0 {
		t.Fatal("this test reads nothing")
	}
	if len(RetiredKeys) != len(wantRetired) {
		t.Errorf("RetiredKeys holds %d entries (%+v), want R3's %d", len(RetiredKeys), RetiredKeys, len(wantRetired))
	}
	for _, want := range wantRetired {
		row, ok := scopeRow(want.Key)
		if !ok {
			t.Errorf("R3 retires %q, which is no Scopes row", want.Key)
			continue
		}
		if row.Retired&want.In == 0 {
			t.Errorf("%q is retired in %v, but its Scopes row marks %v: config.Scopes does not mark it retired", want.Key, want.In, row.Retired)
		}
		if want.In&^row.In != 0 {
			t.Errorf("%q is retired in %v, a document its Scopes row never admits (%v)", want.Key, want.In, row.In)
		}
		if strings.TrimSpace(row.RetiredWhy) == "" {
			t.Errorf("the retired key %s carries no sentence for a person to read", want.Key)
		}
		if !namesRetired(RetiredKeys, want.Key, want.In) {
			t.Errorf("RetiredKeys does not name %q in %v", want.Key, want.In)
		} else if rk, _ := retiredIn(RetiredKeys, want.Key, want.In); rk.Why != row.RetiredWhy {
			t.Errorf("RetiredKeys names %q in %v with %q, want its Scopes row's own sentence", want.Key, want.In, rk.Why)
		}
		// A project layer writes every fugaro.yaml key under defaults:; a
		// repository's file writes it at the top level.
		path := want.Key
		if want.In == InProject {
			path = "defaults." + want.Key
		}
		notes := RetiredKeyNotes(docWriting(t, want.Key, want.In), want.In)
		if len(notes) != 1 {
			t.Errorf("a %s that writes %s: notes = %+v, want exactly one", docKindName(want.In), want.Key, notes)
			continue
		}
		if notes[0].Path != path || notes[0].Why != row.RetiredWhy {
			t.Errorf("a %s that writes %s: note = %+v, want the path %s and the row's own sentence", docKindName(want.In), want.Key, notes[0], path)
		}
	}
	// The other direction: a mark nothing reads, or a key RetiredKeys invents,
	// would let a document be told about a key R3 never retired.
	for _, rk := range RetiredKeys {
		if !namesRetired(wantRetired, rk.Key, rk.In) {
			t.Errorf("RetiredKeys names %q retired in %v, which R3 does not", rk.Key, rk.In)
		}
	}
	for _, row := range Scopes {
		for _, doc := range []Scope{InRepo, InProject} {
			if row.Retired&doc == 0 {
				continue
			}
			if !namesRetired(wantRetired, row.Key, doc) {
				t.Errorf("Scopes marks %q retired in %v, which R3 does not", row.Key, doc)
			}
		}
	}
}

// TestRetiredNotesNameTheRoutingTable is MG5's red step
// (docs/model-credentials-routing/implementation-plan.md, F46 of its
// reconciliation.md): a note is what a person reads where a document still
// writes a retired key, and what replaced every one of these keys is the
// project's routing table and its pools. A note that still sends the reader to
// a craft's access sends them to a key this release no longer honours, and the
// key it names is not the one that decides the source.
func TestRetiredNotesNameTheRoutingTable(t *testing.T) {
	if len(RetiredKeys) == 0 {
		t.Fatal("this test reads nothing")
	}
	for _, rk := range RetiredKeys {
		why := rk.Why
		if strings.Contains(why, "craft's access") || strings.Contains(why, "crafts' access") {
			t.Errorf("%s (%s): the note still sends the reader to a craft's access: %q", rk.Key, docKindName(rk.In), why)
		}
		if !strings.Contains(why, "routing table") {
			t.Errorf("%s (%s): the note does not name the project's routing table: %q", rk.Key, docKindName(rk.In), why)
		}
		if !strings.Contains(why, "pool") {
			t.Errorf("%s (%s): the note does not name the project's pools: %q", rk.Key, docKindName(rk.In), why)
		}
	}
}

// namesRetired reports whether keys names key retired in doc, and retiredIn is
// its entry — the pair compared on Key and In alone, so an empty Why in a
// test's own expectation is not what decides the answer.
func namesRetired(keys []RetiredKey, key string, doc Scope) bool {
	_, ok := retiredIn(keys, key, doc)
	return ok
}

func retiredIn(keys []RetiredKey, key string, doc Scope) (RetiredKey, bool) {
	for _, rk := range keys {
		if rk.Key == key && rk.In == doc {
			return rk, true
		}
	}
	return RetiredKey{}, false
}

// TestAFileWithNoRetiredKeySaysNothing: the note is about the keys a document
// writes and never about the ones it leaves out — a file that names none of
// them is silent, a block that is empty is silent, and so is bytes this cannot
// read as YAML at all (the strict decode reports that, and this must not turn
// into a second, quieter answer).
func TestAFileWithNoRetiredKeySaysNothing(t *testing.T) {
	for _, tc := range []struct {
		what string
		doc  string
		in   Scope
	}{
		{"a repository's file", minimalYAML, InRepo},
		{"a project layer", "version: 1\nproject: aurora\n", InProject},
		// The retired grades fold away before any note is read (D4577).
		{"a layer that still writes the retired grades",
			"defaults:\n  model_grades:\n    strong:\n      model: claude-opus-5-5\n      access: our-key\n", InProject},
		{"a file with an empty agent block",
			"version: 1\nproject: aurora\nagent:\nworkflows:\n  server:\n    commands: {build: b, test: t}\n", InRepo},
		{"bytes that are no YAML document", "\tnot: yaml\n", InRepo},
	} {
		if notes := RetiredKeyNotes([]byte(tc.doc), tc.in); len(notes) != 0 {
			t.Errorf("%s: notes = %+v, want none", tc.what, notes)
		}
	}
}

// TestARetiredKeyIsIgnored is release 2's reading of CM3's own fixture (X2):
// where release 1 decoded the retired keys and set nothing (D3063), release 2
// reads them as ignored off the default branch — the resolution drops every one
// and names it, and the config a run carries holds none of the file's values —
// while the same file on the default branch is refused (ResolveDefaultBranch)
// and a project layer that writes defaults.auth is refused outright. The
// note CM3 added is now the refusal's sentence, and the drop is what makes the
// key decide nothing.
func TestARetiredKeyIsIgnored(t *testing.T) {
	const doc = `
version: 1
project: aurora
git:
  provider: github
agent:
  auth: api-key
  oauth_token: bmb
  crafts:
    coder:
      access: our-key
model_grades:
  strong:
    model: claude-opus-5-5
    access: our-key
workflows:
  server:
    commands: {build: b, test: t}
`
	cfg, res, ps := Resolve([]byte(doc), nil)
	if len(ps) > 0 {
		t.Fatalf("a file that writes the retired keys is refused on an older ref: %v", ps)
	}
	if cfg.Agent.OAuthToken == "bmb" {
		t.Errorf("agent = %+v, want the retired keys dropped, not honoured", cfg.Agent)
	}
	if got := cfg.Agent.Crafts.Of(CraftCoder).Access; got != "" {
		t.Errorf("agent.crafts.coder.access = %q, want it dropped", got)
	}
	if len(res.Retired) != 3 {
		t.Errorf("the resolution names %d retired keys (%+v), want the three the file writes; the grades fold away unnamed", len(res.Retired), res.Retired)
	}
	// The same file on the default branch is refused, naming the key and the fix.
	if _, _, ps := ResolveDefaultBranch([]byte(doc), nil); !RefusesRetiredKeys(ps) {
		t.Errorf("a default branch's file that writes the retired keys is not refused: %v", ps)
	}

	const layer = `
version: 1
project: aurora
gcp_project: proj-1234
defaults:
  agent:
    auth: oauth
`
	if _, ps := ParseProjectRepos([]byte(layer), ReposAnchor{Project: "aurora", GCPProject: "proj-1234"}); len(ps) == 0 {
		t.Fatal("a project layer that writes defaults.agent.auth is accepted, want the refusal")
	}
}

// TestTheExampleWritesNoRetiredKey: `fugaro config example` prints the template
// a person starts from, so it may not offer a key no release honours (CM3).
func TestTheExampleWritesNoRetiredKey(t *testing.T) {
	for _, doc := range []Scope{InRepo, InProject} {
		if notes := RetiredKeyNotes(Example, doc); len(notes) > 0 {
			t.Errorf("example.yaml writes the retired key %s: the template must not offer it", notes[0].Path)
		}
	}
}

// TestRetiredWorkflowResources is D3421's
// (docs/ground-rules/reconciliation.md): every repository runs on the project's
// shared jobs, the template the workflow starts from decides the sizing, and a
// repository's workflows.*.resources is read and ignored. The key still loads
// and the file is still judged as written — nothing refuses a document for it —
// and the resolution drops the block and names the template in its place.
//
// The drop is in both arms, as the lifted keys' is (R2): a file resolved with
// no project layer is the config Parse reads, byte for byte
// (TestResolveOverAnEmptyLayerIsParse), so the arm that has no template to name
// drops the block just the same and names Fugaro's defaults.
//
// Mutation (honour the repository's block again, drop the note, name a template
// the workflow does not start from, or drop the key before the file is judged):
// this test fails.
func TestRetiredWorkflowResources(t *testing.T) {
	const written = "    resources: { cpu: 16, memory: 32Gi }\n"
	const git = "git: { provider: github }\n"
	const api = git + "workflows:\n  api:\n    template: java-service\n    commands: { build: ./gradlew assemble, test: ./gradlew test }\n" + written
	const web = git + "workflows:\n  web:\n    commands: { build: make, test: make test }\n" + written

	// A workflow that starts from a template is sized by that template's own
	// resources: java-service's 4/16Gi, not the file's 16/32Gi.
	c, res, ps := Resolve([]byte(minimalRepo+api), mustLayer(t, testLayer))
	if len(ps) > 0 {
		t.Fatalf("a file that writes workflows.*.resources is refused: %v", ps)
	}
	if got := c.Workflows["api"].Resources; got != (Resources{CPU: 4, Memory: "16Gi"}) {
		t.Errorf("workflows.api.resources = %+v, want the template's own 4/16Gi", got)
	}
	if got := res.SourceOf("workflows.api.resources.memory"); got != SourceTemplate("java-service") {
		t.Errorf("the memory in force is sourced %q, want the template's", got)
	}
	if len(res.IgnoredKeys) != 1 || res.IgnoredKeys[0].Path != "workflows.api.resources" {
		t.Fatalf("the resolution names %+v, want the one resources block the file wrote", res.IgnoredKeys)
	}
	if why := res.IgnoredKeys[0].Why; !strings.HasPrefix(why, "workflows.api.resources") || !strings.Contains(why, "java-service") {
		t.Errorf("the note is %q, want it to open with the key and name the template that decides the sizing", why)
	}

	// A workflow that names no template is sized by Fugaro's defaults, and the
	// note names none: no template decides that workflow's sizing.
	c, res, ps = Resolve([]byte(minimalRepo+web), mustLayer(t, testLayer))
	if len(ps) > 0 {
		t.Fatalf("a file that writes workflows.*.resources is refused: %v", ps)
	}
	if got := c.Workflows["web"].Resources; got != (Resources{CPU: DefaultCPU, Memory: DefaultMemory}) {
		t.Errorf("workflows.web.resources = %+v, want Fugaro's own defaults", got)
	}
	if len(res.IgnoredKeys) != 1 || strings.Contains(res.IgnoredKeys[0].Why, "java-service") {
		t.Errorf("the resolution names %+v, want one note that names no template", res.IgnoredKeys)
	}

	// Without a project layer there is no template at all, and the block is
	// dropped all the same.
	c, res, ps = Resolve([]byte(minimalRepo+web), nil)
	if len(ps) > 0 {
		t.Fatalf("a file that writes workflows.*.resources is refused: %v", ps)
	}
	if got := c.Workflows["web"].Resources; got != (Resources{CPU: DefaultCPU, Memory: DefaultMemory}) {
		t.Errorf("without a layer workflows.web.resources = %+v, want Fugaro's own defaults", got)
	}
	if len(res.IgnoredKeys) != 1 {
		t.Errorf("without a layer the resolution names %+v, want the one block the file wrote", res.IgnoredKeys)
	}

	// The drop is not a loosening: the file as written is still judged, so a
	// resources block no reader could honour is still refused where it stands.
	if _, ps := Parse([]byte(minimalRepo + strings.Replace(web, "cpu: 16", "cpu: -1", 1))); len(ps) == 0 {
		t.Error("a file whose workflows.*.resources.cpu is -1 parsed: the file as written is still judged")
	}
}

// TestRetiredCheckoutKey is CF2b's red step (docs/ground-rules,
// implementation-plan.md; D3440): the checkout key is read and ignored. A
// repository's file may still write workflows.*.checkout and a project layer
// may still write a template's checkout — both load — and the resolution drops
// the value, so the workflow runs the baked default the run decides for itself
// (a usable bake or a fresh clone), and leaves one note naming it. The
// clone-only key refusals go with the key: checkout: clone beside image.apt is
// valid config, because the key no longer decides the build.
//
// The file as written is still judged (as for D3421's resources): the enum
// still refuses a value that is not baked, clone or shared, and only the
// repository's own key leaves a note — a template's checkout is dropped with the
// layer and names nothing, its document being the project's own.
//
// Mutation (re-instate the clone refusals, honour the key again, drop the note,
// or drop the key before the file is judged): this test fails.
func TestRetiredCheckoutKey(t *testing.T) {
	const clone = minimalRepo + `git: { provider: github }
workflows:
  web:
    checkout: clone
    commands: { build: make, test: make test }
    image: { apt: [jq] }
`
	c, res, ps := Resolve([]byte(clone), nil)
	if len(ps) > 0 {
		t.Fatalf("checkout: clone beside image.apt is refused: %v", ps)
	}
	if got := c.Workflows["web"].Checkout; got != CheckoutBaked {
		t.Errorf("the resolved checkout is %q, want the baked default the drop leaves", got)
	}
	if len(res.IgnoredKeys) != 1 || res.IgnoredKeys[0].Path != "workflows.web.checkout" {
		t.Fatalf("the resolution names %+v, want the one checkout key the file wrote", res.IgnoredKeys)
	}
	if why := res.IgnoredKeys[0].Why; !strings.Contains(why, "checkout") || !strings.Contains(why, "baked") {
		t.Errorf("the note is %q, want it to name the key and the baked image every run gets", why)
	}

	// A template's checkout loads and is dropped with the layer: the workflow
	// runs the baked default, and the repository's file wrote no key of its own.
	l := mustLayer(t, "version: 1\nproject: acme\ngcp_project: acme-fugaro\ntemplates:\n  p:\n    checkout: clone\n    commands: { build: make, test: make test }\n")
	c, res, ps = Resolve([]byte(minimalRepo+`git: { provider: github }
workflows:
  web: { template: p, commands: { build: make, test: make test } }
`), l)
	if len(ps) > 0 {
		t.Fatalf("a workflow whose template writes checkout: clone is refused: %v", ps)
	}
	if got := c.Workflows["web"].Checkout; got != CheckoutBaked {
		t.Errorf("a template's checkout reached the resolved config: %q", got)
	}
	if len(res.IgnoredKeys) != 0 {
		t.Errorf("a template's checkout left the note %+v, want none: the project owns the layer", res.IgnoredKeys)
	}

	// The drop is not a loosening: the enum still refuses a value that is not a
	// checkout kind.
	if _, _, ps := Resolve([]byte(minimalRepo+"git: { provider: github }\nworkflows:\n  web:\n    checkout: sometimes\n    commands: { build: make, test: make test }\n"), nil); len(ps) == 0 {
		t.Error("a file whose workflows.*.checkout is sometimes resolved: the file as written is still judged")
	}
}

// docWriting is a document that writes key and nothing else of fugaro.yaml's: a
// repository's file for InRepo, a project layer for InProject.
func docWriting(t *testing.T, key string, doc Scope) []byte {
	t.Helper()
	parts := strings.Split(key, ".")
	var v any = "x"
	for i := len(parts) - 1; i >= 0; i-- {
		v = map[string]any{parts[i]: v}
	}
	if doc == InProject {
		v = map[string]any{"defaults": v}
	}
	out, err := yaml.Marshal(v)
	if err != nil {
		t.Fatalf("marshalling a document that writes %s: %v", key, err)
	}
	return out
}

// docKindName is the document a retired key's In bit names, for a test message.
func docKindName(doc Scope) string {
	if doc == InProject {
		return "project layer"
	}
	return "repository's file"
}

// TestOldTemplateKeysAreRefusedByName: a fugaro.yaml that says profile is
// refused with one problem per key, all at once and each at its own line,
// however the key got there and whatever it holds, by every reader of the file.
func TestOldTemplateKeysAreRefusedByName(t *testing.T) {
	const fix = "is now template: rename it in fugaro.yaml"
	for _, tc := range []struct {
		name, text string
		want       []Problem
	}{
		{"every key", minimalRepo + "agent: { auth: oauth }\nprofile: web\nworkflows:\n  api: { profile: api }\n  web:\n    commands: { build: make, test: make }\n    profile: web\n", []Problem{
			{Path: "profile", Line: 5, Message: fix, Code: CodeRenamedKey},
			{Path: "workflows.api.profile", Line: 7, Message: fix, Code: CodeRenamedKey},
			{Path: "workflows.web.profile", Line: 10, Message: fix, Code: CodeRenamedKey},
		}},
		{"a null value", minimalRepo + "profile:\n", []Problem{{Path: "profile", Line: 4, Message: fix, Code: CodeRenamedKey}}},
		{"both keys", minimalRepo + "template: web\nprofile: web\n", []Problem{{Path: "profile", Line: 5, Message: fix, Code: CodeRenamedKey}}},
		{"a merge key", minimalRepo + "workflows:\n  api: { <<: { profile: api }, commands: { build: make, test: make } }\n", []Problem{
			{Path: "workflows.api.profile", Message: fix, Code: CodeRenamedKey}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte(tc.text)
			for mode, resolve := range map[string]func([]byte, *ProjectRepos) (*Config, *Resolution, []Problem){
				"any ref": Resolve, "the runner": ResolveKeepingRetired, "the default branch": ResolveDefaultBranch,
			} {
				if _, _, ps := resolve(data, mustLayer(t, testLayer)); !slices.Equal(ps, tc.want) {
					t.Errorf("%s: problems = %v, want %v", mode, ps, tc.want)
				}
			}
			if _, ok := RepoOf(data); ok {
				t.Error("RepoOf reads the file")
			}
			if _, ok := AgentOf(data); ok {
				t.Error("AgentOf reads the file")
			}
			for _, p := range tc.want {
				if n := len(p.String()); n > 140 {
					t.Errorf("%q is %d characters", p, n)
				}
			}
		})
	}
	// A workflow or a template a person named profile is not the old key.
	repo := minimalRepo + "git: { provider: github }\nworkflows:\n  profile: { template: profiles }\n"
	l := mustLayer(t, "version: 1\nproject: acme\ngcp_project: acme-fugaro\ntemplates:\n  profiles:\n    commands: { build: make, test: make }\n")
	if _, _, ps := Resolve([]byte(repo), l); len(ps) > 0 {
		t.Errorf("a workflow named profile over a template named profiles: %v", ps)
	}
}

// TestOldJobProfileKeyIsRefusedByName: a workflow that says job_profile is
// refused beside every other old key, each at its own line and with the code
// a reader of the default branch refuses on, by every reader of the file.
func TestOldJobProfileKeyIsRefusedByName(t *testing.T) {
	const fix = "is now job_shape: rename it in fugaro.yaml"
	for _, tc := range []struct {
		name, text string
		want       []Problem
	}{
		{"every key", minimalRepo + "profile: web\nworkflows:\n  api: { job_profile: big }\n  web:\n    commands: { build: make, test: make }\n    job_profile: big\n    profile: web\n", []Problem{
			{Path: "profile", Line: 4, Message: "is now template: rename it in fugaro.yaml", Code: CodeRenamedKey},
			{Path: "workflows.api.job_profile", Line: 6, Message: fix, Code: CodeRenamedKey},
			{Path: "workflows.web.profile", Line: 10, Message: "is now template: rename it in fugaro.yaml", Code: CodeRenamedKey},
			{Path: "workflows.web.job_profile", Line: 9, Message: fix, Code: CodeRenamedKey},
		}},
		{"a null value", minimalRepo + "workflows:\n  web:\n    job_profile:\n", []Problem{{Path: "workflows.web.job_profile", Line: 6, Message: fix, Code: CodeRenamedKey}}},
		{"both keys", minimalRepo + "workflows:\n  web:\n    job_shape: big\n    job_profile: big\n", []Problem{{Path: "workflows.web.job_profile", Line: 7, Message: fix, Code: CodeRenamedKey}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte(tc.text)
			for mode, resolve := range map[string]func([]byte, *ProjectRepos) (*Config, *Resolution, []Problem){
				"any ref": Resolve, "the runner": ResolveKeepingRetired, "the default branch": ResolveDefaultBranch,
			} {
				for _, l := range []*ProjectRepos{nil, mustLayer(t, testLayer)} {
					if _, _, ps := resolve(data, l); !slices.Equal(ps, tc.want) || !RefusesRenamedKeys(ps) {
						t.Errorf("%s: problems = %v, want %v", mode, ps, tc.want)
					}
				}
			}
			for _, p := range tc.want {
				if n := len(p.String()); n > 140 {
					t.Errorf("%q is %d characters", p, n)
				}
			}
		})
	}
	// A job shape a person named profiles is not an old key.
	repo := minimalRepo + "git: { provider: github }\nworkflows:\n  web: { job_shape: profiles, commands: { build: make, test: make } }\n"
	cfg, _, ps := Resolve([]byte(repo), nil)
	if len(ps) > 0 || cfg.Workflows["web"].JobShape != "profiles" {
		t.Errorf("a job shape named profiles: %v", ps)
	}
}

// TestOldRepoSettingsKeysAreRefused: repo settings that say profiles or
// default_profile are refused with both keys named, never read as settings
// with no templates.
func TestOldRepoSettingsKeysAreRefused(t *testing.T) {
	const doc = "version: 1\nproject: acme\ngcp_project: acme-fugaro\nprofiles:\n  web:\n    commands: { build: make, test: make }\ndefault_profile: web\n"
	want := []Problem{
		{Path: "default_profile", Message: "is now default_template: run fugaro update", Code: CodeRenamedKey},
		{Path: "profiles", Message: "is now templates: run fugaro update", Code: CodeRenamedKey},
	}
	l, ps := ParseProjectRepos([]byte(doc), ReposAnchor{Project: "acme", GCPProject: "acme-fugaro"})
	if l != nil || !slices.Equal(ps, want) || !RefusesRenamedKeys(ps) {
		t.Errorf("layer = %v, problems = %v, want %v", l, ps, want)
	}
}

// TestInvalidRepoSettingsFixturesFailForTheirOwnReason: each invalid fixture
// fails for the one thing it is about, never for an old key name.
func TestInvalidRepoSettingsFixturesFailForTheirOwnReason(t *testing.T) {
	a := ReposAnchor{Project: "aurora", GCPProject: "proj-1234"}
	read := func(path string) []byte {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	root := filepath.Join("..", "..", "testdata")
	files, err := filepath.Glob(filepath.Join(root, "project-layer", "invalid", "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no invalid repo settings (%v)", err)
	}
	for _, f := range files {
		if _, ps := ParseProjectRepos(read(f), a); len(ps) != 1 || strings.Contains(ps[0].Message, "is now ") {
			t.Errorf("%s: problems = %v, want its own one", f, ps)
		}
	}
	l, ps := ParseProjectRepos(read(filepath.Join(root, "project-layer", "valid", "full.yaml")), a)
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	files, err = filepath.Glob(filepath.Join(root, "config", "layered", "invalid", "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no invalid layered files (%v)", err)
	}
	for _, f := range files {
		if _, _, ps := Resolve(read(f), l); len(ps) == 0 || strings.Contains(ps[0].Message, "is now ") {
			t.Errorf("%s: problems = %v, want its own", f, ps)
		}
	}
}
