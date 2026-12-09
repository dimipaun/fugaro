package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/orchestrator/sensitivity"
)

// TestCatalogSchemaAcceptsTheNewKeys pins that fugaro.schema.json and the
// strict decoder agree about a workflow's catalog reference: image_name:
// names one entry of the project's catalog and needs: lists the tags a job
// needs (spec.md §Repo configuration, D1155). Two surfaces read the same
// file — the decoder a run uses and the published schema an editor or a
// repository's CI checks against — and a key one refuses while the other
// accepts is a red check nobody can reproduce. The schema carries the
// reference's grammar (its name shape, its tag shape) and the exclusion
// that keeps it beside no override, which is what makes the file readable
// before any command runs.
//
// compileABSchema and abSchemaAccepts are the package's one schema loader
// and instance reader, shared since both AB and this key set are read
// against the same two surfaces.
func TestCatalogSchemaAcceptsTheNewKeys(t *testing.T) {
	sch := compileABSchema(t, "fugaro.schema.json")
	const head = minimalRepo + "git: { provider: github }\nworkflows:\n  web:\n    commands: { build: make, test: make test }\n"
	for _, tc := range []struct {
		name string
		body string
		ok   bool
	}{
		{"nothing set", "", true},
		{"image_name", "    image_name: backend\n", true},
		{"needs", "    needs: [node, postgres]\n", true},
		// D1155's precedence is first match wins, so a repository that names
		// both pins the entry and the tags are then only checked to warn.
		{"image_name and needs", "    image_name: backend\n    needs: [node]\n", true},
		{"an override and a name", "    image: { apt: [jq] }\n    image_name: backend\n", false},
		{"an override and needs", "    image: { apt: [jq] }\n    needs: [node]\n", false},
		{"a dockerfile and a name", "    dockerfile: .fugaro/web.Dockerfile\n    image_name: backend\n", false},
		{"a dockerfile and needs", "    dockerfile: .fugaro/web.Dockerfile\n    needs: [node]\n", false},
		{"an upper-case name", "    image_name: Backend\n", false},
		{"a name over 40 characters", "    image_name: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n", false},
		{"a tag with a space", "    needs: [\"postgres redis\"]\n", false},
		{"the same tag twice", "    needs: [node, node]\n", false},
		{"a retired checkout with a reference", "    checkout: clone\n    needs: [node]\n", true},
		// An empty value means none on both surfaces. The decoder cannot tell
		// an absent key from an empty one, so a dockerfile beside needs: [] or
		// image_name: "" is a workflow with no catalog reference at all: the
		// schema must not read the empty value as the reference the decoder
		// does not see.
		{"a dockerfile and an empty needs", "    dockerfile: .fugaro/web.Dockerfile\n    needs: []\n", true},
		{"a dockerfile and an empty name", "    dockerfile: .fugaro/web.Dockerfile\n    image_name: \"\"\n", true},
		{"an empty needs alone", "    needs: []\n", true},
		{"an empty name alone", "    image_name: \"\"\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := head + tc.body
			_, ps := Parse([]byte(text))
			if got := len(ps) == 0; got != tc.ok {
				t.Fatalf("the decoder accepted = %v, want %v (problems: %v)", got, tc.ok, ps)
			}
			if got := abSchemaAccepts(t, sch, text); got != tc.ok {
				t.Errorf("fugaro.schema.json accepted = %v, want %v: the schema and the decoder disagree", got, tc.ok)
			}
		})
	}
}

// TestStopFractionSchemaAgreesOnZero pins the stop fraction's one disputed
// value (the owner's ruling of 2026-11-08, item 5): agent.review_stop_fraction
// is 0 as well as the (0, 1] range, because a file writing 0 asks for the
// default the release before this one already has — the runner reads it as
// absent (config.DefaultReviewStopFraction) and the key's own gate refuses the
// key whatever it says, for the same reason. A schema that refused 0 while the
// decoder admitted it would be the red check nobody can reproduce the doctrine
// above names, on the one value a file writing the key out in full is most
// likely to write.
//
// Both files that may write the key are read, each against its own decoder and
// its own published schema (fugaro.yaml against Parse and fugaro.schema.json,
// a project layer against ParseProjectLayer and project-layer.schema.json): the
// layer's key resolves into the same Agent.ReviewStopFraction the repository's
// does, so a 0 there asks for the same default, and the surfaces an author
// checks the file with have to admit it for the same reason the repository's
// do.
func TestStopFractionSchemaAgreesOnZero(t *testing.T) {
	for _, s := range []struct {
		name, schema, head, indent, tail string
		parse                            func([]byte) []Problem
	}{
		{
			name:   "fugaro.yaml",
			schema: "fugaro.schema.json",
			head:   minimalRepo + "git: { provider: github }\nagent:\n  review_rounds: 1\n",
			indent: "  ",
			tail:   "workflows:\n  app:\n    commands: { build: make, test: make test }\n",
			parse:  func(b []byte) []Problem { _, ps := Parse(b); return ps },
		},
		{
			name:   "project-layer.yaml",
			schema: "project-layer.schema.json",
			// A sibling key of the same block, so the row under test is the
			// only thing a case changes and an absent one is a block the
			// decoder still reads as a mapping.
			head:   layerHead + "defaults:\n  agent:\n    review_rounds: 3\n",
			indent: "    ",
			parse:  func(b []byte) []Problem { _, ps := ParseProjectLayer(b, testAnchor); return ps },
		},
	} {
		sch := compileABSchema(t, s.schema)
		for _, tc := range []struct {
			name string
			body string
			ok   bool
		}{
			{"nothing set", "", true},
			{"zero, the default", "review_stop_fraction: 0\n", true},
			{"a part of the budget", "review_stop_fraction: 0.5\n", true},
			{"the whole budget", "review_stop_fraction: 1\n", true},
			{"more than the whole budget", "review_stop_fraction: 1.5\n", false},
			{"a negative share", "review_stop_fraction: -0.1\n", false},
		} {
			t.Run(s.name+"/"+tc.name, func(t *testing.T) {
				text := s.head
				if tc.body != "" {
					text += s.indent + tc.body
				}
				text += s.tail
				if ps := s.parse([]byte(text)); (len(ps) == 0) != tc.ok {
					t.Fatalf("the decoder accepted = %v, want %v (problems: %v)", len(ps) == 0, tc.ok, ps)
				}
				if got := abSchemaAccepts(t, sch, text); got != tc.ok {
					t.Errorf("%s accepted = %v, want %v: the schema and the decoder disagree", s.schema, got, tc.ok)
				}
			})
		}
	}
}

// TestSecurityKeySchemaAgreesWithTheDecoder is TestCatalogSchemaAcceptsTheNewKeys'
// shape for SC7's block (D1501, D1502, D1503): one table of files, each read by
// the decoder a run uses and by fugaro.schema.json, the two surfaces a
// repository's CI and an editor see. A case they disagree about is a red check
// nobody can reproduce — a file the published schema calls valid and the run
// refuses, or worse the other way round: a pattern the schema blesses and the
// matcher can never fire.
//
// The cases are the ones both surfaces can judge. Three of the decoder's
// refusals are not expressible in JSON Schema and are named in $defs.
// securityPattern's own description instead: a glob doublestar itself cannot
// read and a glob holding an alternation, both refused by
// sensitivity.Pattern.Validate at the row's own index before a run ever reads
// the file, and a name repeated inside one list, refused by
// config.validateSecurity, which reads the whole list where a row's own schema
// reads one row. A fourth refusal is made here as well: a name the engine's own
// floor already carries ($defs.securityFloorName), which is a list of names and
// so the one rule of validateSecurity this file can state —
// TestSecurityFloorNamesAgreeWithGo holds that list to sensitivity.Floor.
func TestSecurityKeySchemaAgreesWithTheDecoder(t *testing.T) {
	sch := compileABSchema(t, "fugaro.schema.json")
	// A row of the engine's own floor, taken from the table rather than spelled
	// here: the case is about the name being the floor's, whichever row the
	// floor holds first.
	floorName := sensitivity.Floor()[0].Name
	const head = minimalRepo + `git: { provider: github }
workflows:
  app: { commands: { build: sh build.sh, test: sh test.sh } }
`
	for _, tc := range []struct {
		name string
		body string
		ok   bool
	}{
		{"nothing set", "", true},
		{"one row", "security:\n  patterns:\n    - { name: payments, match: \"payments/**\", category: credentials }\n", true},
		{"all seven categories", "security:\n  patterns:\n    - { name: a, match: \"a/**\", category: credentials }\n    - { name: b, match: \"b/**\", category: guards }\n    - { name: c, match: \"c/**\", category: targets }\n    - { name: d, match: \"d/**\", category: infrastructure }\n    - { name: e, match: \"e/**\", category: prompts }\n    - { name: f, match: \"f/**\", category: CI }\n    - { name: g, match: \"g/**\", category: artifacts }\n", true},
		// D1506's inheritance, as a file writes it: the key present and
		// empty is a layer that adds nothing, and the floor is what a run
		// then has. Neither spelling may be refused, or a repository could
		// not say "the project's list is the whole of mine".
		{"an empty block", "security: {}\n", true},
		{"an empty list", "security:\n  patterns: []\n", true},
		// A row whose tree does not exist yet (D1503): the schema cannot
		// know the tree, and the decoder must not refuse it either.
		{"a tree that does not exist", "security:\n  patterns:\n    - { name: search, match: \"internal/search/**\", category: guards }\n", true},
		{"an unknown category", "security:\n  patterns:\n    - { name: deploy, match: \"deploy/**\", category: deployment }\n", false},
		{"a category in the wrong case", "security:\n  patterns:\n    - { name: deploy, match: \"deploy/**\", category: Credentials }\n", false},
		{"a row with no category", "security:\n  patterns:\n    - { name: deploy, match: \"deploy/**\" }\n", false},
		{"a row with no name", "security:\n  patterns:\n    - { match: \"deploy/**\", category: targets }\n", false},
		{"a row with an empty name", "security:\n  patterns:\n    - { name: \"\", match: \"deploy/**\", category: targets }\n", false},
		{"a name with a slash", "security:\n  patterns:\n    - { name: a/b, match: \"deploy/**\", category: targets }\n", false},
		{"a name over 40 characters", "security:\n  patterns:\n    - { name: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa, match: \"deploy/**\", category: targets }\n", false},
		{"an empty match", "security:\n  patterns:\n    - { name: deploy, match: \"\", category: targets }\n", false},
		{"a match of *", "security:\n  patterns:\n    - { name: all, match: \"*\", category: targets }\n", false},
		{"a match of **", "security:\n  patterns:\n    - { name: all, match: \"**\", category: targets }\n", false},
		{"an absolute match", "security:\n  patterns:\n    - { name: etc, match: \"/etc/**\", category: targets }\n", false},
		{"a match with a .. component", "security:\n  patterns:\n    - { name: out, match: \"../secrets/**\", category: targets }\n", false},
		{"a match over 200 characters", "security:\n  patterns:\n    - { name: deep, match: \"" + strings.Repeat("d/", 100) + "**\", category: targets }\n", false},
		// The floor's own name (D1506): dropped by the union whichever glob
		// it carries, so both surfaces refuse it at the row's index.
		{"a name the engine's floor already carries", "security:\n  patterns:\n    - { name: " + floorName + ", match: \"deploy/**\", category: targets }\n", false},
		{"an unknown key of the block", "security:\n  severity: high\n", false},
		// always_level_3 is the project layer's member (D1517) and not this
		// file's: a repository that could write it would be saying "every
		// change of mine is security-sensitive", which is the whole-repository
		// answer the project owns.
		{"always_level_3", "security:\n  always_level_3: true\n", false},
		{"an unknown key of a row", "security:\n  patterns:\n    - { name: deploy, match: \"deploy/**\", category: targets, mode: pro }\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := head + tc.body
			_, ps := Parse([]byte(text))
			if got := len(ps) == 0; got != tc.ok {
				t.Fatalf("the decoder accepted = %v, want %v (problems: %v)", got, tc.ok, ps)
			}
			if got := abSchemaAccepts(t, sch, text); got != tc.ok {
				t.Errorf("fugaro.schema.json accepted = %v, want %v: the schema and the decoder disagree", got, tc.ok)
			}
		})
	}
}

// TestSecurityFloorNamesAgreeWithGo holds $defs.securityFloorName's enum, in
// fugaro.schema.json and in project-layer.schema.json, to sensitivity.Floor,
// the one table that decides which names a layer may not spend again (D1505,
// D1506). The enum is a copy of a Go list, the way the routing sources' is of
// the binary's own source set: a copy that lags refuses at authoring time, in an editor
// and in a repository's CI, a row the binary reads, and a copy that runs ahead
// refuses a row the binary would have to refuse itself.
// TestSecurityKeySchemaAgreesWithTheDecoder says both surfaces agree about one
// floor name; this says they agree about all of them.
//
// Mutation (run, restored): drop a name from the enum, or add one, and this
// fails naming the side that has it.
func TestSecurityFloorNamesAgreeWithGo(t *testing.T) {
	want := make([]string, 0, len(sensitivity.Floor()))
	for _, row := range sensitivity.Floor() {
		want = append(want, row.Name)
	}
	slices.Sort(want)
	// Both schemas carry the copy: the repository's block and the project
	// layer's are judged by the same table, so a name either one may not
	// spend is a name neither may.
	for _, name := range []string{"fugaro.schema.json", "project-layer.schema.json"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("..", "..", "schemas", name))
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				Defs map[string]struct {
					Enum []string `json:"enum"`
				} `json:"$defs"`
			}
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			def, ok := doc.Defs["securityFloorName"]
			if !ok {
				t.Fatalf("%s has no $defs.securityFloorName", name)
			}
			got := slices.Clone(def.Enum)
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("$defs.securityFloorName.enum = %v, sensitivity.Floor's names = %v", got, want)
			}
		})
	}
}

// TestSchemaMatchesDecoder: settings.schema.json's DEFAULT column is where an
// operator reads what a key means before writing it, and the decoder is where
// the meaning is. A default the schema states and the decoder does not is a
// sentence nobody can reproduce, which is the same red check
// TestCatalogSchemaAcceptsTheNewKeys refuses for a key the two disagree about.
//
// The three keys a pool gained in policy version 5 (D1936, D1942): `owner` is
// required of a published pool, `allowed_users` defaults to the owner alone,
// and `legacy_open` is the migration's marker and no operator's key.
func TestSchemaMatchesDecoder(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "schemas", "settings.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	defs, _ := doc["$defs"].(map[string]any)
	kd, _ := defs["keyDefaults"].(map[string]any)
	props, _ := kd["properties"].(map[string]any)
	if props == nil {
		t.Fatal("settings.schema.json has no $defs.keyDefaults.properties")
	}
	want := map[string]string{
		"pools.*.owner":         "unset = required: the pool is served to its owner and the users it names",
		"pools.*.allowed_users": "unset = only the owner",
		"pools.*.legacy_open":   "unset = false: only the policy migration writes this, for a pool that predates owners",
	}
	for key, def := range want {
		entry, ok := props[key].(map[string]any)
		if !ok {
			t.Errorf("settings.schema.json has no %s: the key the decoder reads is one an operator looks up", key)
			continue
		}
		if got, _ := entry["default"].(string); got != def {
			t.Errorf("%s: the schema's default is %q, want %q", key, got, def)
		}
	}
	// The schema's own words against the decoder's behaviour: the default it
	// states for allowed_users is what Serves answers for a pool that names
	// none, and the marker it states for legacy_open is what it is for.
	p := Pool{Name: "claude", Members: []string{CredentialVertex}, Owner: "owner@example.com"}
	if !p.Serves("owner@example.com") || p.Serves("teammate@example.com") {
		t.Error("allowed_users' stated default is \"only the owner\", and a pool with none serves someone else")
	}
	if !(Pool{Name: "claude", Members: []string{CredentialVertex}, LegacyOpen: true}).Serves("teammate@example.com") {
		t.Error("legacy_open is the marker a migrated pool serves everyone by, and the decoder does not read it that way")
	}
	// And the requirement the schema states for owner is the one the published
	// node is held to — the rule TestNewPoolWithoutOwnerRefused pins, read here
	// against the sentence an operator has.
	if ps := ValidatePublishedPools([]Pool{{Name: "claude", Members: []string{CredentialVertex}}}, nil); len(ps) != 1 {
		t.Errorf("the schema says a pool's owner is required and the decoder answers %v for a published one without", ps)
	}
}

// TestCraftBlockDescriptionsNameTheCraftTheyFollow: a crafts block's own
// sentence is where an owner reads what a craft that sets nothing takes, and it
// is the one place the DEFAULT column cannot correct him — `fugaro settings ls`
// prints a row per craft, while this prose is what an editor's hover and a
// repository's own CI schema show. config.CraftParent is the rule (the
// first-line review and the merge judge follow the coder, the security review
// follows the senior review), and the judge is the craft where a wrong sentence
// costs: an owner who reads that it follows the senior review, and sets
// agent.crafts.senior-review.model for it, leaves the judge on the coder's
// model, on the stage whose verdict gates a merge (E6, D2047).
func TestCraftBlockDescriptionsNameTheCraftTheyFollow(t *testing.T) {
	followed := map[string]string{CraftCoder: "coder", CraftSeniorReview: "senior-review"}
	for _, tc := range []struct {
		file string
		path []string
	}{
		{"fugaro.schema.json", []string{"properties", "agent", "properties", "crafts"}},
		{"project-layer.schema.json", []string{"properties", "defaults", "properties", "agent", "properties", "crafts"}},
	} {
		t.Run(tc.file, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("..", "..", "schemas", tc.file))
			if err != nil {
				t.Fatal(err)
			}
			var doc map[string]any
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			var node any = doc
			for _, key := range tc.path {
				obj, ok := node.(map[string]any)
				if !ok {
					t.Fatalf("%s: %q is not an object", tc.file, strings.Join(tc.path, "."))
				}
				if node, ok = obj[key]; !ok {
					t.Fatalf("%s has no %s", tc.file, strings.Join(tc.path, "."))
				}
			}
			block, _ := node.(map[string]any)
			desc, _ := block["description"].(string)
			if desc == "" {
				t.Fatalf("%s's crafts block has no description", tc.file)
			}
			for _, craft := range CraftNames {
				parent := CraftParent(craft)
				if parent == "" {
					// The coder and the senior review follow nobody: the spec
					// makes both required, and the sentence says so rather than
					// naming a craft.
					continue
				}
				// The craft and the craft it follows in one sentence: "review
				// and merge-judge follow coder, security-review follows
				// senior-review". A sentence that puts another craft after this
				// one, or does not name it at all, is the one that tells an
				// owner the wrong craft.
				re := regexp.MustCompile(regexp.QuoteMeta(craft) + `[^.]*follows? ` + regexp.QuoteMeta(followed[parent]))
				if !re.MatchString(desc) {
					t.Errorf("%s's crafts block does not say %s follows %s: it reads %q, and config.CraftParent says %q", tc.file, craft, followed[parent], desc, parent)
				}
			}
		})
	}
}

// TestRigorAreaKeySchemaAgreesWithTheDecoder: an area rule's level is written
// `level:` since LD2 renamed the axis, and `mode:` — the key the level was
// released under — is still read as that rule's level in both loaders. Both
// published schemas have to admit it for the same reason the decoder does: a
// project layer `fugaro update` publishes is a file nobody has rewritten, and
// the schema is the half an editor or a consumer checks it against, so a schema
// that called the old key invalid would be the red check nobody can reproduce.
//
// The fallback is a fallback and not a second truth: `level:` decides where a
// rule carries both, and a value outside the vocabulary is refused under either
// key — by the decoder at load and by the schema's enum — which is why every
// row below carries one verdict for both surfaces.
//
// A repository's own file is checked apart, below the table, because from
// release B (D3237, B11; XB3) it is the one surface where the two disagree: its
// `rigor.areas` is a lifted key, so fugaro.schema.json refuses the document
// whatever its rules say, while the decoder this release ships still reads the
// list and the resolution drops it.
func TestRigorAreaKeySchemaAgreesWithTheDecoder(t *testing.T) {
	for _, s := range []struct {
		name, schema, head, line string
		parse                    func([]byte) []Problem
	}{
		{
			name:   "project-layer.yaml",
			schema: "project-layer.schema.json",
			head:   layerHead + "defaults:\n  rigor:\n    areas:\n",
			line:   "      - RULE\n",
			parse:  func(b []byte) []Problem { _, ps := ParseProjectLayer(b, testAnchor); return ps },
		},
	} {
		sch := compileABSchema(t, s.schema)
		for _, tc := range []struct {
			name, rule string
			ok         bool
		}{
			{"the new key", `{ name: docs, match: "docs/**", level: pro }`, true},
			{"the old key alone", `{ name: docs, match: "docs/**", mode: pro }`, true},
			// One rule carrying both: `level:` decides, so a rule a person has
			// already upgraded cannot be dragged back by the line beside it, and
			// the document is one both surfaces still take.
			{"both keys", `{ name: docs, match: "docs/**", mode: poc, level: critical }`, true},
			{"neither key", `{ name: docs, match: "docs/**" }`, false},
			{"a level outside the vocabulary, new key", `{ name: docs, match: "docs/**", level: Paranoid }`, false},
			{"a level outside the vocabulary, old key", `{ name: docs, match: "docs/**", mode: Paranoid }`, false},
			{"a level outside the vocabulary beside a good one", `{ name: docs, match: "docs/**", mode: pro, level: Paranoid }`, false},
			{"a key the rule does not carry", `{ name: docs, match: "docs/**", mode: pro, mode_of: pro }`, false},
		} {
			t.Run(s.name+"/"+tc.name, func(t *testing.T) {
				text := s.head + strings.Replace(s.line, "RULE", tc.rule, 1)
				if ps := s.parse([]byte(text)); (len(ps) == 0) != tc.ok {
					t.Fatalf("the decoder accepted = %v, want %v (problems: %v)", len(ps) == 0, tc.ok, ps)
				}
				if got := abSchemaAccepts(t, sch, text); got != tc.ok {
					t.Errorf("%s accepted = %v, want %v: the schema and the decoder disagree", s.schema, got, tc.ok)
				}
			})
		}
	}

	// The repository's file, where release B parts the two: the same rule under
	// a repository's own `rigor:` block is read by this release's decoder (the
	// list is dropped and named, XB1) and refused by the schema a repository's
	// CI checks, so a repository cannot be handed a green check on a document
	// the project owns.
	text := minimalRepo + "git: { provider: github }\nrigor:\n  areas:\n    - { name: docs, match: \"docs/**\", level: pro }\n" +
		"workflows:\n  app:\n    commands: { build: make, test: make test }\n"
	if _, ps := Parse([]byte(text)); len(ps) != 0 {
		t.Errorf("the decoder refused a repository's area rule, which this release still reads and drops: %v", ps)
	}
	if abSchemaAccepts(t, compileABSchema(t, "fugaro.schema.json"), text) {
		t.Error("fugaro.schema.json accepted a repository's rigor.areas, and the list is the project's from release B on (D3237, B11)")
	}
}
