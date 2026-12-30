package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// build_shards_test.go is T7's tests (docs/build-shards/implementation-plan.md):
// a version-2 build written as a list of shards decodes into
// Commands.BuildShards, Build joins every shard, and the shard rules hold.

const buildShardHead = "version: 2\nproject: aurora\ngit: { provider: github }\nworkflows:\n  server:\n    commands:\n      test: [make test]\n      build:\n"

func TestBuildShardDecode(t *testing.T) {
	_, ps := Parse([]byte(buildShardHead + "        - {name: api, run: [make api]}\n        - {name: web, run: [make web], when: {changed: ['web/**']}}\n"))
	if len(ps) > 0 {
		t.Fatalf("build shards do not parse: %v", ps)
	}
	cfg, _ := Parse([]byte(buildShardHead + "        - {name: api, run: [make api]}\n        - {name: web, run: [make web]}\n"))
	c := cfg.Workflows["server"].Commands
	if len(c.BuildShards) != 2 || c.BuildShards[1].Name != "web" || c.Shards != nil {
		t.Fatalf("BuildShards = %+v, Shards = %+v", c.BuildShards, c.Shards)
	}
	_, ps = Parse([]byte(buildShardHead + "        - make\n        - {name: api, run: [make api]}\n"))
	if len(ps) == 0 || !strings.Contains(ps[0].Message, "commands.build mixes lines and shards") {
		t.Errorf("a mixed build list is not refused naming commands.build: %v", ps)
	}
}

// TestBuildShardsJoinEveryShard: Build runs every shard, so a reader that sees
// only Build never builds less (R3, R6).
func TestBuildShardsJoinEveryShard(t *testing.T) {
	cfg, ps := Parse([]byte(buildShardHead + "        - {name: a, run: [echo one]}\n        - {name: b, run: [echo two]}\n"))
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	c := cfg.Workflows["server"].Commands
	if c.Build != joinShards(c.BuildShards) {
		t.Errorf("Build = %q, want the shards' join", c.Build)
	}
	out, code := runJoined(t, c.Build)
	if code != 0 || !strings.Contains(out, "one") || !strings.Contains(out, "two") {
		t.Errorf("Build ran %q, exit %d, want both shards", out, code)
	}
}

func TestBuildShardValidation(t *testing.T) {
	for _, tc := range []struct{ name, build, path, msg string }{
		{"a duplicate name", "        - {name: a, run: [x]}\n        - {name: a, run: [y]}\n", "workflows.server.commands.build[1].name", "declared twice"},
		{"reports", "        - {name: a, run: [x], reports: [r.xml]}\n", "workflows.server.commands.build[0]", "no reports or rerun_failed"},
		{"rerun_failed", "        - {name: a, run: [x], rerun_failed: {command: x, each: '{id}'}}\n", "workflows.server.commands.build[0]", "no reports or rerun_failed"},
		{"a missing run", "        - {name: a}\n", "workflows.server.commands.build[0].run", "is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, ps := Parse([]byte(buildShardHead + tc.build))
			if !hasProblem(ps, tc.path, tc.msg, 0) {
				t.Errorf("not refused at %s: %v", tc.path, ps)
			}
		})
	}
	// A build and a test shard may share a name.
	_, ps := Parse([]byte("version: 2\nproject: aurora\ngit: { provider: github }\nworkflows:\n  server:\n    commands:\n      build:\n        - {name: a, run: [x]}\n      test:\n        - {name: a, run: [y]}\n"))
	if len(ps) > 0 {
		t.Errorf("a build and a test shard sharing a name is refused: %v", ps)
	}
}

func TestBuildShardScriptCheck(t *testing.T) {
	cfg, ps := Parse([]byte(buildShardHead + "        - {name: a, run: [./missing.sh]}\n"))
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	dir := t.TempDir()
	if !hasProblem(Check(cfg, dir), "workflows.server.commands.build", "missing.sh does not exist", 0) {
		t.Error("a build shard's ./script is unchecked")
	}
	if err := os.WriteFile(filepath.Join(dir, "missing.sh"), []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ps := Check(cfg, dir); len(ps) > 0 {
		t.Errorf("an existing ./script is reported: %v", ps)
	}
}

func TestLayerTemplateBuildShards(t *testing.T) {
	l := mustLayer(t, "version: 2\nproject: acme\ngcp_project: acme-fugaro\ntemplates:\n  svc:\n    commands:\n      build:\n        - {name: api, run: [make api]}\n        - {name: web, run: [make web]}\n      test: [make test]\n")
	c := l.Templates["svc"].Commands
	if len(c.BuildShards) != 2 || c.Build != joinShards(c.BuildShards) {
		t.Fatalf("template build = %q, shards %+v", c.Build, c.BuildShards)
	}
	got := layerProblems(t, "version: 2\nproject: acme\ngcp_project: acme-fugaro\ntemplates:\n  svc:\n    commands:\n      build:\n        - {name: api, run: [make], reports: [r.xml]}\n      test: [make test]\n")
	if !strings.Contains(got, "no reports or rerun_failed") {
		t.Errorf("a template build shard with reports is not refused: %s", got)
	}
	repo := "version: 2\nproject: acme\ngcp_project: acme-fugaro\ngit: { provider: github }\nworkflows:\n  server:\n    template: svc\n"
	cfg, _, rps := Resolve([]byte(repo), l)
	if len(rps) > 0 || len(cfg.Workflows["server"].Commands.BuildShards) != 2 {
		t.Errorf("a workflow does not inherit the template's build shards: %v", rps)
	}
}
