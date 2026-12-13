package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// shards_test.go is T1's tests (docs/test-shards/implementation-plan.md): a
// version-2 test written as a list of named shards decodes into Commands.Shards,
// Test joins every shard in a subshell, validation refuses a shard list's
// mistakes naming the key, and Check reads each shard's items.

// TestShardDecode: a list of mappings decodes into Shards with the fields the
// spec gives them, and Test is every shard's run, each in a subshell, the
// subshells joined in order (R1).
func TestShardDecode(t *testing.T) {
	w := parseV2(t, `  server:
    commands:
      build: [make]
      test:
        - name: cli
          when:
            changed: ["cli/**"]
            env: [RUN_E2E]
          run: [bash -n cli/main.sh]
        - name: unit
          run:
            - make test
          reports: ["junit.xml"]
          rerun_failed:
            command: make retest
            each: "TEST={id}"
`)
	c := w.Commands
	if len(c.Shards) != 2 {
		t.Fatalf("Shards = %+v, want two", c.Shards)
	}
	cli, unit := c.Shards[0], c.Shards[1]
	if cli.Name != "cli" || !slices.Equal(cli.Run, []string{"bash -n cli/main.sh"}) {
		t.Errorf("shard 0 = %+v, want the cli shard and its one line", cli)
	}
	if !slices.Equal(cli.When.Changed, []string{"cli/**"}) || !slices.Equal(cli.When.Env, []string{"RUN_E2E"}) {
		t.Errorf("cli when = %+v, want changed cli/** and env RUN_E2E", cli.When)
	}
	if unit.Name != "unit" || !slices.Equal(unit.Run, []string{"make test"}) {
		t.Errorf("shard 1 = %+v, want the unit shard and its one line", unit)
	}
	if !slices.Equal(unit.Reports, []string{"junit.xml"}) {
		t.Errorf("unit reports = %q, want junit.xml", unit.Reports)
	}
	if unit.RerunFailed == nil || unit.RerunFailed.Command != "make retest" || !strings.Contains(unit.RerunFailed.Each, "{id}") {
		t.Errorf("unit rerun_failed = %+v, want the shard's own", unit.RerunFailed)
	}
	// Test is the fallback a reader that never learns shards runs: every
	// shard's run, each in its own subshell, joined in order.
	if !strings.Contains(c.Test, "(") || !strings.Contains(c.Test, "cli/main.sh") || !strings.Contains(c.Test, "make test") {
		t.Errorf("Test = %q, want every shard's run in a subshell", c.Test)
	}
}

// TestShardDecodeMergedFromAnAnchor: a test: supplied through a YAML merge key
// reaches this decoder like one the block writes itself — yaml.v3 expands
// merges when decoding the block, where a hand walk of the block's own content
// would see neither the key nor its shards.
func TestShardDecodeMergedFromAnAnchor(t *testing.T) {
	cfg, ps := Parse([]byte(`version: 2
project: aurora
git: { provider: github }
workflows:
  base: &base
    commands:
      build: [make]
      test:
        - name: cli
          run: [bash -n cli/main.sh]
  server:
    <<: *base
`))
	if len(ps) > 0 {
		t.Fatalf("a test merged from an anchor does not parse: %v", ps)
	}
	c := cfg.Workflows["server"].Commands
	if len(c.Shards) != 1 || c.Shards[0].Name != "cli" {
		t.Errorf("Shards = %+v, want the anchored cli shard", c.Shards)
	}
	if c.Test != "(\n:\nbash -n cli/main.sh\n)" {
		t.Errorf("Test = %q, want the anchored shard joined", c.Test)
	}
	// A scalar test merged in is the other shape that must survive: it is the
	// version-1 string, read by the same walk.
	cfg, ps = Parse([]byte(`version: 2
project: aurora
git: { provider: github }
workflows:
  base: &base
    commands:
      build: [make]
      test: [make test]
  server:
    <<: *base
`))
	if len(ps) > 0 {
		t.Fatalf("a test list merged from an anchor does not parse: %v", ps)
	}
	if got := cfg.Workflows["server"].Commands.Test; got != "make test" {
		t.Errorf("Test = %q, want the anchored list joined", got)
	}
}

// TestShardMergedFromAnAnchor: a shard, and its when: block, supplied through a
// YAML merge key reaches the decoder like one written out — run and when are
// read from the node the decode fills, not from a walk of the shard's own keys,
// which never sees a key an anchor supplies.
func TestShardMergedFromAnAnchor(t *testing.T) {
	w := parseV2(t, `  server:
    commands:
      build: [make]
      test:
        - &shared
          name: shared
          run: [make test]
          when: &on_cli {changed: ["cli/**"]}
        - <<: *shared
          name: merged
        - <<: *shared
          name: merged-when
          when:
            <<: *on_cli
`)
	c := w.Commands
	if len(c.Shards) != 3 {
		t.Fatalf("Shards = %+v, want three", c.Shards)
	}
	for i, name := range []string{"shared", "merged", "merged-when"} {
		s := c.Shards[i]
		if s.Name != name || !slices.Equal(s.Run, []string{"make test"}) {
			t.Errorf("shard %d = %+v, want %q with the anchored run", i, s, name)
		}
		if !slices.Equal(s.When.Changed, []string{"cli/**"}) {
			t.Errorf("shard %d when = %+v, want the anchored changed glob", i, s.When)
		}
	}
}

// TestShardDecodeRefusesAMixedList: a test list that mixes lines and shards is
// refused, one line naming the key (R1).
func TestShardDecodeRefusesAMixedList(t *testing.T) {
	_, ps := Parse([]byte("version: 2\nproject: aurora\ngit: { provider: github }\nworkflows:\n  server:\n    commands:\n      build: [make]\n      test:\n        - make test\n        - name: cli\n          run: [ok]\n"))
	if !hasProblem(ps, "", "commands.test mixes lines and shards", 0) {
		t.Errorf("a mixed list is not refused naming commands.test: %v", ps)
	}
}

// TestShardDecodeRefusesAnUnknownKey: a shard accepts name, run, when, reports
// and rerun_failed, and no other key, the way the commands block refuses its
// own unknown keys.
func TestShardDecodeRefusesAnUnknownKey(t *testing.T) {
	_, ps := Parse([]byte("version: 2\nproject: aurora\ngit: { provider: github }\nworkflows:\n  server:\n    commands:\n      build: [make]\n      test:\n        - name: cli\n          run: [ok]\n          reportsx: [a]\n"))
	if len(ps) == 0 {
		t.Fatal("a shard with an unknown key parsed, want a refusal")
	}
}

// TestShardedTestJoinsEveryShard: the joined Test string runs the shards in
// order, each in its own subshell, so a cd in one leaves the next in the root
// (F19), and the string stops at the first shard that fails (R1).
func TestShardedTestJoinsEveryShard(t *testing.T) {
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	w := parseV2(t, `  server:
    commands:
      build: [make]
      test:
        - name: one
          run:
            - cd /tmp
            - pwd
        - name: two
          run: [pwd]
`)
	out, code := runJoined(t, w.Commands.Test)
	if code != 0 {
		t.Fatalf("the joined shard string failed: %q", out)
	}
	lines := strings.Fields(out)
	if len(lines) != 2 || lines[0] != "/tmp" || lines[1] != root {
		t.Errorf("joined shard output = %q, want the shard's cd isolated from the next (root %q)", out, root)
	}

	// A failing first shard fails the string and the ones after it do not run
	// (the join's return check), the way command-lists stops at the first
	// failing item.
	w = parseV2(t, `  server:
    commands:
      build: [make]
      test:
        - name: one
          run: ['false']
        - name: two
          run: [echo second-shard-ran]
`)
	out, code = runJoined(t, w.Commands.Test)
	if code == 0 {
		t.Errorf("the joined shard string passed, want the first shard's failure")
	}
	if strings.Contains(out, "second-shard-ran") {
		t.Errorf("the second shard ran after the first failed: %q", out)
	}

	// A shard's last line may be a trailing comment: the subshell's closing
	// parenthesis sits on its own line, so the comment does not swallow it
	// (a run's own trailing comment is ordinary shell text, not a syntax error).
	w = parseV2(t, `  server:
    commands:
      build: [make]
      test:
        - name: one
          run: ['echo hi  # unit']
        - name: two
          run: [echo second-shard-ran]
`)
	out, code = runJoined(t, w.Commands.Test)
	if code != 0 {
		t.Fatalf("a trailing comment in a shard's run broke the joined string: %q", out)
	}
	if !strings.Contains(out, "hi") || !strings.Contains(out, "second-shard-ran") {
		t.Errorf("joined shard output = %q, want both shards to run", out)
	}

	// A run whose only line is a comment leaves the subshell an empty compound
	// list, which sh refuses: the body opens with a no-op, so the shards after
	// it still run.
	w = parseV2(t, `  server:
    commands:
      build: [make]
      test:
        - name: one
          run: ['# nothing to do']
        - name: two
          run: [echo second-shard-ran]
`)
	out, code = runJoined(t, w.Commands.Test)
	if code != 0 {
		t.Fatalf("a comment-only shard's run broke the joined string: %q", out)
	}
	if !strings.Contains(out, "second-shard-ran") {
		t.Errorf("joined shard output = %q, want the shard after a comment-only one to run", out)
	}
}

// TestShardValidation: each rule R2 states is refused, one line naming the key.
func TestShardValidation(t *testing.T) {
	for _, tc := range []struct {
		name, test, msg string
	}{
		{"a duplicate name", "        - {name: a, run: [x]}\n        - {name: a, run: [y]}\n", "declared twice"},
		{"a name outside the regex", "        - {name: 'bad name', run: [x]}\n", "must be 1 to 40"},
		{"an invalid glob", "        - {name: a, run: [x], when: {changed: ['[']}}\n", "not a valid glob"},
		{"an empty changed list", "        - {name: a, run: [x], when: {changed: []}}\n", "must list at least one glob"},
		{"an empty env list", "        - {name: a, run: [x], when: {env: []}}\n", "must list at least one variable"},
		{"a reserved name", "        - {name: a, run: [x], when: {env: [PATH]}}\n", "is reserved"},
		{"a Fugaro name", "        - {name: a, run: [x], when: {env: [FUGARO_X]}}\n", "is reserved"},
		{"a loader name", "        - {name: a, run: [x], when: {env: [LD_PRELOAD]}}\n", "is reserved"},
		{"a Go name", "        - {name: a, run: [x], when: {env: [GOFLAGS]}}\n", "is reserved"},
		{"a lower-case variable", "        - {name: a, run: [x], when: {env: [run_e2e]}}\n", "upper-case environment variable"},
		{"a missing run", "        - {name: a}\n", "is required"},
		{"an empty run", "        - {name: a, run: []}\n", "is required"},
		{"a missing name", "        - {run: [x]}\n", "is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, ps := Parse([]byte("version: 2\nproject: aurora\ngit: { provider: github }\nworkflows:\n  server:\n    commands:\n      build: [make]\n      test:\n" + tc.test))
			found := false
			for _, p := range ps {
				if strings.HasPrefix(p.Path, "workflows.server.commands.test") && strings.Contains(p.Message, tc.msg) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s is not refused at commands.test: %v", tc.name, ps)
			}
		})
	}
}

// TestShardScriptCheck: config.Check reads every shard's items, so a ./script a
// shard names is checked like one in the joined list form (F7).
func TestShardScriptCheck(t *testing.T) {
	cfg, ps := Parse([]byte("version: 2\nproject: aurora\ngit: { provider: github }\nworkflows:\n  server:\n    commands:\n      build: [make]\n      test:\n        - name: one\n          run:\n            - ./missing.sh\n"))
	if len(ps) > 0 {
		t.Fatalf("the version-2 file does not parse: %v", ps)
	}
	dir := t.TempDir()
	problems := Check(cfg, dir)
	if !hasProblem(problems, "workflows.server.commands.test", "missing.sh does not exist", 0) {
		t.Errorf("a shard's ./script is unchecked: %v", problems)
	}
	if err := os.WriteFile(filepath.Join(dir, "missing.sh"), []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if problems := Check(cfg, dir); len(problems) > 0 {
		t.Errorf("a shard's existing ./script is still reported: %v", problems)
	}
}
