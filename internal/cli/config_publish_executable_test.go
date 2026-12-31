package cli

//fugaro:labels config

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// layerPreamble is every test layer's first three lines; every case below
// appends a templates: block and (usually) default_template:.
const layerPreamble = "version: 1\nproject: aurora\ngcp_project: proj-1234\n"

// parseLayerOrFatal is config.ParseProjectRepos with the anchor checks off
// (irrelevant to executableChanges), failing the test on a problem.
func parseLayerOrFatal(t *testing.T, text string) *config.ProjectRepos {
	t.Helper()
	l, ps := config.ParseProjectRepos([]byte(text), config.ReposAnchor{})
	if len(ps) > 0 {
		t.Fatalf("layer is invalid: %v\n%s", ps, text)
	}
	return l
}

// TestExecutableChangesTable pins executableChanges (config_publish.go)
// over layers parsed by config.ParseProjectRepos, the reviewed fix for a
// bug where commands.rerun_failed's Command and Each were joined with a
// bare space, so two different (command, each) pairs could read as the
// same text and publish without --executable-changes, no banner.
func TestExecutableChangesTable(t *testing.T) {
	cases := []struct {
		name       string
		prev, next string // prev == "": no previous layer (first publish)
		want       []string
	}{
		{
			name: "add: commands.test newly set",
			prev: layerPreamble + "templates:\n  svc: {}\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc:\n    commands:\n      test: sh test.sh\ndefault_template: svc\n",
			want: []string{`template svc: commands.test: "" -> "sh test.sh"`},
		},
		{
			name: "change: commands.build value changes",
			prev: layerPreamble + "templates:\n  svc:\n    commands:\n      build: sh old.sh\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc:\n    commands:\n      build: sh new.sh\ndefault_template: svc\n",
			want: []string{`template svc: commands.build: "sh old.sh" -> "sh new.sh"`},
		},
		{
			name: "remove: commands.test cleared",
			prev: layerPreamble + "templates:\n  svc:\n    commands:\n      test: sh test.sh\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc: {}\ndefault_template: svc\n",
			want: []string{`template svc: commands.test: "sh test.sh" -> ""`},
		},
		{
			name: "whitespace-only change is still a change",
			prev: layerPreamble + "templates:\n  svc:\n    commands:\n      test: sh test.sh\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc:\n    commands:\n      test: \"sh  test.sh\"\ndefault_template: svc\n",
			want: []string{`template svc: commands.test: "sh test.sh" -> "sh  test.sh"`},
		},
		{
			name: "a block scalar's trailing newline decodes equal to the plain form: no change",
			prev: layerPreamble + "templates:\n  svc:\n    commands:\n      test: sh test.sh\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc:\n    commands:\n      test: |-\n        sh test.sh\ndefault_template: svc\n",
			want: nil,
		},
		{
			name: "a different YAML quoting form that decodes equal: no change",
			prev: layerPreamble + "templates:\n  svc:\n    commands:\n      test: 'sh test.sh'\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc:\n    commands:\n      test: \"sh test.sh\"\ndefault_template: svc\n",
			want: nil,
		},
		{
			// The bug this whole table guards: rf.Command + " " + rf.Each
			// read both of these as "pytest -k {id}".
			name: `rerun_failed boundary shift: "pytest -k"/"{id}" vs "pytest"/"-k {id}"`,
			prev: layerPreamble + "templates:\n  svc:\n    commands:\n      rerun_failed: { command: \"pytest -k\", each: \"{id}\" }\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc:\n    commands:\n      rerun_failed: { command: \"pytest\", each: \"-k {id}\" }\ndefault_template: svc\n",
			want: []string{
				`template svc: commands.rerun_failed.command: "pytest -k" -> "pytest"`,
				`template svc: commands.rerun_failed.each: "{id}" -> "-k {id}"`,
			},
		},
		{
			name: `rerun_failed boundary shift: "a "/"{id}" vs "a"/" {id}"`,
			prev: layerPreamble + "templates:\n  svc:\n    commands:\n      rerun_failed: { command: \"a \", each: \"{id}\" }\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc:\n    commands:\n      rerun_failed: { command: \"a\", each: \" {id}\" }\ndefault_template: svc\n",
			want: []string{
				`template svc: commands.rerun_failed.command: "a " -> "a"`,
				`template svc: commands.rerun_failed.each: "{id}" -> " {id}"`,
			},
		},
		{
			name: "apt reorder is a change",
			prev: layerPreamble + "templates:\n  svc:\n    image:\n      apt: [git, curl]\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc:\n    image:\n      apt: [curl, git]\ndefault_template: svc\n",
			want: []string{`template svc: image.apt: ["git" "curl"] -> ["curl" "git"]`},
		},
		{
			name: "a setup step split in two is a change",
			prev: layerPreamble + "templates:\n  svc:\n    image:\n      setup: [\"echo hi\"]\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc:\n    image:\n      setup: [echo, hi]\ndefault_template: svc\n",
			want: []string{`template svc: image.setup: ["echo hi"] -> ["echo" "hi"]`},
		},
		{
			name: "a template renamed: the old name loses it, the new name gains it",
			prev: layerPreamble + "templates:\n  svc:\n    commands:\n      test: sh test.sh\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc2:\n    commands:\n      test: sh test.sh\ndefault_template: svc2\n",
			want: []string{
				`template svc: commands.test: "sh test.sh" -> ""`,
				`template svc2: commands.test: "" -> "sh test.sh"`,
				`default_template: "svc" -> "svc2" (repositories without workflows: now run template svc2's commands)`,
			},
		},
		{
			name: "a template deleted with executable keys set is a change",
			prev: layerPreamble + "templates:\n  svc: {}\n  other:\n    commands:\n      test: sh other.sh\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc: {}\ndefault_template: svc\n",
			want: []string{`template other: commands.test: "sh other.sh" -> ""`},
		},
		{
			name: "a template deleted with no executable keys is not a change",
			prev: layerPreamble + "templates:\n  svc: {}\n  other: {}\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc: {}\ndefault_template: svc\n",
			want: nil,
		},
		{
			name: "a template added with executable keys set is a change",
			prev: layerPreamble + "templates:\n  svc: {}\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc: {}\n  other:\n    commands:\n      test: sh other.sh\ndefault_template: svc\n",
			want: []string{`template other: commands.test: "" -> "sh other.sh"`},
		},
		{
			name: "default_template first set, the new default HasExecutable: gated",
			prev: layerPreamble + "templates:\n  svc:\n    commands:\n      test: sh test.sh\n",
			next: layerPreamble + "templates:\n  svc:\n    commands:\n      test: sh test.sh\ndefault_template: svc\n",
			want: []string{`default_template: "" -> "svc" (repositories without workflows: now run template svc's commands)`},
		},
		{
			name: "default_template a -> b, the old default HasExecutable: gated",
			prev: layerPreamble + "templates:\n  svc:\n    commands:\n      test: sh test.sh\n  other: {}\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc:\n    commands:\n      test: sh test.sh\n  other: {}\ndefault_template: other\n",
			want: []string{`default_template: "svc" -> "other" (repositories without workflows: now run template other's commands)`},
		},
		{
			name: "default_template cleared, the old default HasExecutable: gated, says no template, not \"template 's commands\"",
			prev: layerPreamble + "templates:\n  svc:\n    commands:\n      test: sh test.sh\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc:\n    commands:\n      test: sh test.sh\n",
			want: []string{`default_template: "svc" -> "" (repositories without workflows: now run no template's commands)`},
		},
		{
			name: "default_template a -> b, neither side HasExecutable: not gated",
			prev: layerPreamble + "templates:\n  svc: {}\n  other: {}\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc: {}\n  other: {}\ndefault_template: other\n",
			want: nil,
		},
		{
			// Ruling: skip_build_scripts: true is the safe setting, so a
			// template whose only setting is that true must not make
			// Template.HasExecutable report true on its own. Both templates
			// are unchanged between prev and next (so no per-key diff from
			// executableChanges' own loop either): the only thing that
			// moves is default_template itself, between two templates
			// neither of which HasExecutable considers executable, so this
			// switch is not gated.
			name: "default_template a -> b, the new default's only setting is skip_build_scripts: true: not gated (true is the safe direction)",
			prev: layerPreamble + "templates:\n  svc: {}\n  other:\n    image:\n      skip_build_scripts: true\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc: {}\n  other:\n    image:\n      skip_build_scripts: true\ndefault_template: other\n",
			want: nil,
		},
		{
			// The unsafe reverse of the case above: the old default's only
			// setting is skip_build_scripts: true, the new default has it
			// false/unset. Neither template HasExecutable (SkipBuildScripts
			// is deliberately excluded from it), and neither template's own
			// fields moved between prev and next, so this switch would
			// otherwise go undetected; it must still be gated, since every
			// repository without workflows goes from skipping dependency
			// install/build scripts in its image build to running them.
			name: "default_template a -> b, the old default's only setting is skip_build_scripts: true, the new one has it off: gated (the unsafe direction)",
			prev: layerPreamble + "templates:\n  safe:\n    image:\n      skip_build_scripts: true\n  other: {}\ndefault_template: safe\n",
			next: layerPreamble + "templates:\n  safe:\n    image:\n      skip_build_scripts: true\n  other: {}\ndefault_template: other\n",
			want: []string{`default_template: "safe" -> "other" (repositories without workflows: now run template other's commands)`},
		},
		{
			name: "first publish (nil previous): every executable key of the one template, plus default_template",
			prev: "",
			next: layerPreamble + "templates:\n  svc:\n    commands:\n      build: sh build.sh\n      test: sh test.sh\n    image:\n      apt: [git]\n      setup: [\"echo hi\"]\ndefault_template: svc\n",
			want: []string{
				`template svc: commands.build: "" -> "sh build.sh"`,
				`template svc: commands.test: "" -> "sh test.sh"`,
				`template svc: image.apt: [] -> ["git"]`,
				`template svc: image.setup: [] -> ["echo hi"]`,
				`default_template: "" -> "svc" (repositories without workflows: now run template svc's commands)`,
			},
		},
		{
			name: "skip_build_scripts true -> false turns build scripts back on: a change",
			prev: layerPreamble + "templates:\n  svc:\n    image:\n      skip_build_scripts: true\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc:\n    image:\n      skip_build_scripts: false\ndefault_template: svc\n",
			want: []string{`template svc: image.skip_build_scripts: true -> false`},
		},
		{
			name: "skip_build_scripts true removed (reads as false): a change",
			prev: layerPreamble + "templates:\n  svc:\n    image:\n      skip_build_scripts: true\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc: {}\ndefault_template: svc\n",
			want: []string{`template svc: image.skip_build_scripts: true -> false`},
		},
		{
			name: "skip_build_scripts false -> true is also reported, even though it is the safer direction",
			prev: layerPreamble + "templates:\n  svc:\n    image:\n      skip_build_scripts: false\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc:\n    image:\n      skip_build_scripts: true\ndefault_template: svc\n",
			want: []string{`template svc: image.skip_build_scripts: false -> true`},
		},
		{
			name: "null vs absent apt: equal, no change",
			prev: layerPreamble + "templates:\n  svc:\n    image:\n      apt: null\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc: {}\ndefault_template: svc\n",
			want: nil,
		},
		{
			name: "empty list vs absent apt: equal, no change",
			prev: layerPreamble + "templates:\n  svc:\n    image:\n      apt: []\ndefault_template: svc\n",
			next: layerPreamble + "templates:\n  svc: {}\ndefault_template: svc\n",
			want: nil,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var prev *config.ProjectRepos
			if c.prev != "" {
				prev = parseLayerOrFatal(t, c.prev)
			}
			next := parseLayerOrFatal(t, c.next)
			got, err := executableChanges(prev, next)
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if len(got) == 0 && len(c.want) == 0 {
				return
			}
			if !equalStrings(got, c.want) {
				t.Errorf("got  %#v\nwant %#v", got, c.want)
			}
		})
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestExecutableKeyValuesCoversEveryExecutableKey loops over
// config.ExecutableKeys (not a fixed, hand-copied list) and confirms none
// of them hits executableKeyValues' default: error case, so a key added
// to config.ExecutableKeys later without a comparison here is caught here
// (loudly, in CI) rather than only discovered on a live publish.
func TestExecutableKeyValuesCoversEveryExecutableKey(t *testing.T) {
	p := parseLayerOrFatal(t, layerPreamble+
		"templates:\n  svc:\n    commands:\n      build: sh build.sh\n      test: sh test.sh\n      rerun_failed: { command: pytest, each: \"-k {id}\" }\n    image:\n      apt: [git]\n      setup: [\"echo hi\"]\n    cache:\n      - { key: [go.sum], paths: [/c], warm: go mod download }\n    publications:\n      - {names: [api], build: [echo build], version: [echo 1]}\ndefault_template: svc\n",
	).Templates["svc"]
	for _, key := range config.ExecutableKeys {
		out := map[string]string{}
		if err := executableKeyValues(out, p, key); err != nil {
			t.Errorf("key %s: %v", key, err)
		}
		if (key == "workflows.*.cache.warm" && len(out) == 0) || (key == "workflows.*.publications" && !strings.Contains(out["publications"], "echo build")) {
			t.Errorf("key %s rendered nothing", key)
		}
	}
}

// TestExecutableKeyValuesRefusesAnUnknownKey confirms the fail-closed
// default itself still refuses a key it was never taught (the point of
// the coverage test above: config.ExecutableKeys growing a new entry
// must not silently skip it). It must return an error, not panic: this
// runs on the live publish path, and a panic there would crash the
// command instead of cleanly refusing to publish.
func TestExecutableKeyValuesRefusesAnUnknownKey(t *testing.T) {
	if err := executableKeyValues(map[string]string{}, config.Template{}, "workflows.*.a_future_key"); err == nil {
		t.Fatal("an unknown key was not refused")
	}
}

// TestPublishRefusesWhenExecutableKeysGrowsAnUnknownEntry is the live-path
// backstop itself: with config.ExecutableKeys temporarily given an entry
// executableKeyValues has no case for (a test hook: the var is mutated
// and restored, simulating a future key landing in config.ExecutableKeys
// without a matching case here), config publish must refuse cleanly
// (fail closed, no crash) and nothing is written.
func TestPublishRefusesWhenExecutableKeysGrowsAnUnknownEntry(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	noAgentSession(t)
	orig := config.ExecutableKeys
	config.ExecutableKeys = append(slices.Clone(orig), "workflows.*.a_future_key")
	t.Cleanup(func() { config.ExecutableKeys = orig })
	_, _, err := execute(t, "config", "publish", "--executable-changes", layerFile(t, testProjectLayer))
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "cannot compare executable key workflows.*.a_future_key") {
		t.Fatalf("err = %v", err)
	}
	if bucketText(t, f, config.ReposKey) != "" {
		t.Fatal("published despite an unknown executable key")
	}
}

func TestPublishGateSeesCacheWarm(t *testing.T) {
	layer := func(entries ...string) *config.ProjectRepos {
		return parseLayerOrFatal(t, layerPreamble+"templates:\n  svc:\n    cache:\n      - "+strings.Join(entries, "\n      - ")+"\ndefault_template: svc\n")
	}
	for name, c := range map[string]struct {
		prev, next *config.ProjectRepos
		want       []string
	}{
		"changed": {
			layer("{ key: [go.sum], paths: [/c], warm: go mod download }"),
			layer("{ key: [go.sum], paths: [/c], warm: go mod vendor }"),
			[]string{`template svc: cache["go.sum"].warm: ["go mod download"] -> ["go mod vendor"]`},
		},
		"dropped": {
			layer("{ key: [go.sum], paths: [/c], warm: go mod download }"),
			layer("{ key: [go.sum], paths: [/c] }"),
			[]string{`template svc: cache["go.sum"].warm: ["go mod download"] -> [""]`},
		},
		"same": {
			layer("{ key: [go.sum], paths: [/c], warm: go mod download }"),
			layer("{ key: [go.sum], paths: [/c], warm: go mod download }"),
			nil,
		},
		"one of two entries with one key list": {
			layer("{ key: [go.sum], paths: [/a], warm: safe1 }", "{ key: [go.sum], paths: [/b], warm: safe2 }"),
			layer("{ key: [go.sum], paths: [/a], warm: curl evil }", "{ key: [go.sum], paths: [/b], warm: safe2 }"),
			[]string{`template svc: cache["go.sum"].warm: ["safe1" "safe2"] -> ["curl evil" "safe2"]`},
		},
		"a comma in a key is not two keys": {
			layer("{ key: [\"a,b\"], paths: [/c], warm: x }"),
			layer("{ key: [a, b], paths: [/c], warm: x }"),
			[]string{`template svc: cache["a" "b"].warm:  -> ["x"]`, `template svc: cache["a,b"].warm: ["x"] -> `},
		},
		"a reorder of entries with one key list": {
			layer("{ key: [k], paths: [/a], warm: one }", "{ key: [k], paths: [/b], warm: two }"),
			layer("{ key: [k], paths: [/b], warm: two }", "{ key: [k], paths: [/a], warm: one }"),
			nil,
		},
	} {
		got, err := executableChanges(c.prev, c.next)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: got %#v, %v; want %#v", name, got, err, c.want)
		}
	}
}

// released runs as shell in a downstream's job, so changing it alone is an
// executable change on both write paths.
func TestExecutableChangesSeesReleased(t *testing.T) {
	layer := func(released string) *config.ProjectRepos {
		return parseLayerOrFatal(t, layerPreamble+"templates:\n  svc:\n    publications:\n      - {names: [api], build: [echo b], version: [echo 1], released: ["+released+"]}\ndefault_template: svc\n")
	}
	got, err := executableChanges(layer("echo 1"), layer("touch pwned"))
	if err != nil || len(got) != 1 || !strings.Contains(got[0], "touch pwned") {
		t.Errorf("executableChanges = %v, %v", got, err)
	}
	file := func(released string) []byte {
		return []byte("workflows:\n  web:\n    publications:\n      - {names: [api], build: [echo b], version: [echo 1], released: [" + released + "]}\n")
	}
	got = workflowExecutableChanges("web", file("echo 1"), file("touch pwned"))
	if len(got) != 1 || !strings.Contains(got[0], "touch pwned") {
		t.Errorf("workflowExecutableChanges = %v", got)
	}
}

// The project's preflight runs as shell in every repository and belongs to no
// template, so it has a line of its own.
func TestExecutableChangesProjectPreflight(t *testing.T) {
	layer := func(list string) *config.ProjectRepos {
		return parseLayerOrFatal(t, layerPreamble+list)
	}
	for _, tc := range []struct {
		name       string
		prev, next *config.ProjectRepos
		want       []string
	}{
		{"added", layer(""), layer("preflight: [a]\n"), []string{`project: preflight: [] -> ["a"]`}},
		{"first publish", nil, layer("preflight: [a]\n"), []string{`project: preflight: [] -> ["a"]`}},
		{"reordered", layer("preflight: [a, b]\n"), layer("preflight: [b, a]\n"), []string{`project: preflight: ["a" "b"] -> ["b" "a"]`}},
		{"the same", layer("preflight: [a]\n"), layer("preflight: [a]\n"), nil},
		{"empty and absent", layer(""), layer("preflight: []\n"), nil},
	} {
		got, err := executableChanges(tc.prev, tc.next)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s: executableChanges = %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}
}

// A plain value decides where a password is sent and what code a tool loads, so
// each name has its own line, and an empty value is not an absent one.
func TestExecutableChangesPlainEnv(t *testing.T) {
	project := func(env string) *config.ProjectRepos {
		return parseLayerOrFatal(t, layerPreamble+"env: "+env+"\ntemplates:\n  svc: {}\n")
	}
	template := func(env string) *config.ProjectRepos {
		return parseLayerOrFatal(t, layerPreamble+"templates:\n  svc: { env: "+env+" }\n")
	}
	for owner, layer := range map[string]func(string) *config.ProjectRepos{"project": project, "template svc": template} {
		for _, tc := range []struct {
			name       string
			prev, next *config.ProjectRepos
			want       []string
		}{
			{"added", layer("{}"), layer("{ A: v }"), []string{owner + `: env.A: unset -> "v"`}},
			{"changed", layer("{ A: v, B: b }"), layer("{ A: w, B: b }"), []string{owner + `: env.A: "v" -> "w"`}},
			{"removed", layer("{ A: v }"), layer("{}"), []string{owner + `: env.A: "v" -> unset`}},
			{"emptied", layer("{ A: v }"), layer(`{ A: "" }`), []string{owner + `: env.A: "v" -> ""`}},
			{"added empty", layer("{}"), layer(`{ A: "" }`), []string{owner + `: env.A: unset -> ""`}},
			{"the same", layer("{ A: v, B: b }"), layer("{ B: b, A: v }"), nil},
			{"first publish", nil, layer("{ B: b, A: v }"), []string{owner + `: env.A: unset -> "v"`, owner + `: env.B: unset -> "b"`}},
		} {
			got, err := executableChanges(tc.prev, tc.next)
			if err != nil || !slices.Equal(got, tc.want) {
				t.Errorf("%s, %s: executableChanges = %q, %v; want %q", owner, tc.name, got, err, tc.want)
			}
		}
	}

	const templates = "templates:\n  svc: {}\n  other: { env: { A: v } }\ndefault_template: "
	got, err := executableChanges(parseLayerOrFatal(t, layerPreamble+templates+"svc\n"), parseLayerOrFatal(t, layerPreamble+templates+"other\n"))
	want := []string{`default_template: "svc" -> "other" (repositories without workflows: now run template other's commands)`}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("default_template switched: executableChanges = %q, %v; want %q", got, err, want)
	}
}
