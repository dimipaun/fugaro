package config

import (
	"strings"
	"testing"
)

func shardsEntry(shards string) string {
	return minimalYAML + "    cache:\n      - { key: [go.sum], paths: [~/go/pkg/mod]" + shards + " }\n"
}

// TestCacheEntryShards: a cache entry reads the shards that use it, in order;
// an absent key leaves it nil, the entry restored at bootstrap as before.
func TestCacheEntryShards(t *testing.T) {
	cfg, problems := Parse([]byte(shardsEntry(", shards: [app-a, app_b]")))
	if len(problems) > 0 {
		t.Fatalf("unexpected problems: %v", problems)
	}
	if got := strings.Join(cfg.Workflows["server"].Cache[0].Shards, ","); got != "app-a,app_b" {
		t.Errorf("Shards = %q, want app-a,app_b", got)
	}
	cfg, problems = Parse([]byte(shardsEntry("")))
	if len(problems) > 0 {
		t.Fatalf("absent shards: unexpected problems: %v", problems)
	}
	if got := cfg.Workflows["server"].Cache[0].Shards; got != nil {
		t.Errorf("absent Shards = %v, want nil", got)
	}
}

// TestCacheEntryShardsShape: shards is a non-empty list of shard-shaped names
// with no duplicate, and is not checked against any shard list (D4303, R6).
func TestCacheEntryShardsShape(t *testing.T) {
	for _, tc := range []struct{ name, suffix, shards, want string }{
		{"empty", "", ", shards: []", "must list at least one shard"},
		{"bad name", "[0]", ", shards: [\"a b\"]", "must be 1 to 40 letters"},
		{"duplicate", "[1]", ", shards: [app-a, app-a]", "listed twice"},
	} {
		_, problems := Parse([]byte(shardsEntry(tc.shards)))
		if !hasProblem(problems, "workflows.server.cache[0].shards"+tc.suffix, tc.want, 0) {
			t.Errorf("%s: want a problem containing %q, got %v", tc.name, tc.want, problems)
		}
	}
	if _, problems := Parse([]byte(shardsEntry(", shards: [no-such-shard]"))); len(problems) > 0 {
		t.Errorf("a name no shard has is refused: %v", problems)
	}
}

// TestTemplateCacheShards: a template's entry takes the same key under the same
// shape rules.
func TestTemplateCacheShards(t *testing.T) {
	prof := func(entry string) string {
		return layerHead + "templates:\n  p:\n    cache: [ " + entry + " ]\n"
	}
	l := mustLayer(t, prof("{ key: [go.sum], paths: [~/go/pkg/mod], shards: [app-a] }"))
	if got := l.Templates["p"].Cache[0].Shards; len(got) != 1 || got[0] != "app-a" {
		t.Errorf("template Shards = %v, want [app-a]", got)
	}
	if got := layerProblems(t, prof("{ key: [go.sum], paths: [~/go/pkg/mod], shards: [] }")); !strings.Contains(got, "templates.p.cache[0].shards: must list at least one shard") {
		t.Errorf("empty template shards: got %q", got)
	}
}

// TestMergedTemplateCacheShardsNeverRefused: a template's entry naming a shard
// the repository's test list lacks still resolves, because the template and the
// repository come from different documents (D4303).
func TestMergedTemplateCacheShardsNeverRefused(t *testing.T) {
	cfg, problems := Parse([]byte(shardsEntry(", shards: [app-z]")))
	if len(problems) > 0 {
		t.Fatalf("problems: %v", problems)
	}
	if ps := Validate(cfg); len(ps) > 0 {
		t.Errorf("Validate refused an entry naming an absent shard: %v", ps)
	}
}
