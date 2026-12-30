package config

import (
	"strings"
	"testing"
)

// TestCacheEntryRollover: a cache entry's rollover is week, month or none, an
// entry that sets none answers month, and any other value is refused naming the
// three (R2). The layer's validation holds the same rule.
func TestCacheEntryRollover(t *testing.T) {
	cacheLine := func(fields string) string {
		return minimalYAML + "    cache:\n      - { key: [go.sum], paths: [~/go/pkg/mod]" + fields + " }\n"
	}
	for _, tc := range []struct{ value, want string }{
		{"week", "week"},
		{"month", "month"},
		{"none", "none"},
	} {
		cfg, problems := Parse([]byte(cacheLine(", rollover: " + tc.value)))
		if len(problems) > 0 {
			t.Fatalf("rollover %s: unexpected problems: %v", tc.value, problems)
		}
		ce := cfg.Workflows["server"].Cache[0]
		if ce.Rollover != tc.value || ce.RolloverOrDefault() != tc.want {
			t.Errorf("rollover %s: Rollover = %q, RolloverOrDefault() = %q", tc.value, ce.Rollover, ce.RolloverOrDefault())
		}
	}
	cfg, problems := Parse([]byte(cacheLine("")))
	if len(problems) > 0 {
		t.Fatalf("absent rollover: unexpected problems: %v", problems)
	}
	if ce := cfg.Workflows["server"].Cache[0]; ce.Rollover != "" || ce.RolloverOrDefault() != CacheRolloverMonth {
		t.Errorf("absent rollover: Rollover = %q, RolloverOrDefault() = %q, want month", ce.Rollover, ce.RolloverOrDefault())
	}
	_, problems = Parse([]byte(cacheLine(", rollover: daily")))
	if !hasProblem(problems, "workflows.server.cache[0].rollover", "week, month or none", 0) {
		t.Fatalf("rollover daily: want a problem naming week, month or none, got %v", problems)
	}
	prof := func(entry string) string {
		return layerHead + "templates:\n  p:\n    cache: [ " + entry + " ]\n"
	}
	if got := layerProblems(t, prof("{ key: [go.sum], paths: [~/go/pkg/mod], rollover: daily }")); !strings.Contains(got, "templates.p.cache[0].rollover: must be week, month or none") {
		t.Fatalf("layer rollover daily: got %q", got)
	}
	mustLayer(t, prof("{ key: [go.sum], paths: [~/go/pkg/mod], rollover: week }"))
}

// TestCacheEntryWarm: a cache entry's warm is one command, a string at version
// 1; an absent or empty one is unset.
func TestCacheEntryWarm(t *testing.T) {
	cfg, problems := Parse([]byte(minimalYAML + "    cache:\n      - { key: [go.sum], paths: [~/go/pkg/mod], warm: go mod download }\n"))
	if len(problems) > 0 {
		t.Fatalf("warm: unexpected problems: %v", problems)
	}
	if got := cfg.Workflows["server"].Cache[0].Warm; got != "go mod download" {
		t.Errorf("Warm = %q, want go mod download", got)
	}
	cfg, problems = Parse([]byte(minimalYAML + "    cache:\n      - { key: [go.sum], paths: [~/go/pkg/mod] }\n"))
	if len(problems) > 0 {
		t.Fatalf("absent warm: unexpected problems: %v", problems)
	}
	if got := cfg.Workflows["server"].Cache[0].Warm; got != "" {
		t.Errorf("absent Warm = %q, want unset", got)
	}
	cfg, problems = Parse([]byte(minimalYAML + "    cache:\n      - { key: [go.sum], paths: [~/go/pkg/mod], warm: \"\" }\n"))
	if len(problems) > 0 {
		t.Fatalf("empty warm: unexpected problems: %v", problems)
	}
	if got := cfg.Workflows["server"].Cache[0].Warm; got != "" {
		t.Errorf("empty Warm = %q, want unset", got)
	}
}

// TestTemplateCacheWarmIsExecutable: a template whose only shell is a cache
// entry's warm runs shell, so publishing it needs --executable-changes (R6).
func TestTemplateCacheWarmIsExecutable(t *testing.T) {
	withWarm := mustLayer(t, layerHead+"templates:\n  p:\n    cache: [ { key: [go.sum], paths: [~/go/pkg/mod], warm: go mod download } ]\n")
	if !withWarm.Templates["p"].HasExecutable() {
		t.Error("a template whose cache entry sets warm has HasExecutable() = false")
	}
	withoutWarm := mustLayer(t, layerHead+"templates:\n  p:\n    cache: [ { key: [go.sum], paths: [~/go/pkg/mod] } ]\n")
	if withoutWarm.Templates["p"].HasExecutable() {
		t.Error("a template whose cache entry sets no warm has HasExecutable() = true")
	}
}

// TestCacheEntryWarmList: at version 2 a cache entry's warm is a list joined as
// a workflow's command is, and a string there is refused; version 1 refuses a
// list. The layer holds the same rule.
func TestCacheEntryWarmList(t *testing.T) {
	v2 := strings.Replace(minimalYAML, "version: 1", "version: 2", 1)
	v2 = strings.Replace(v2, "build: ./gradlew assemble", "build: [./gradlew assemble]", 1)
	v2 = strings.Replace(v2, "test: ./gradlew test", "test: [./gradlew test]", 1)
	entry := func(base, warm string) string {
		return base + "    cache:\n      - { key: [go.sum], paths: [~/go/pkg/mod], warm: " + warm + " }\n"
	}
	cfg, ps := Parse([]byte(entry(v2, "[go mod download, go build ./...]")))
	if len(ps) > 0 {
		t.Fatalf("v2 list: %v", ps)
	}
	if got, want := string(cfg.Workflows["server"].Cache[0].Warm), joinCommand([]string{"go mod download", "go build ./..."}); got != want {
		t.Errorf("Warm = %q, want %q", got, want)
	}
	if _, ps = Parse([]byte(entry(v2, `""`))); len(ps) > 0 {
		t.Errorf("v2 empty warm: %v", ps)
	}
	if _, ps = Parse([]byte(entry(v2, "[go mod download, '']"))); len(ps) == 0 {
		t.Error("v2 empty item accepted")
	}
	if _, ps = Parse([]byte(entry(v2, "go mod download"))); !hasProblem(ps, "workflows.server.cache[0].warm", "must be a list of lines", 0) {
		t.Errorf("v2 string: got %v", ps)
	}
	if _, ps = Parse([]byte(entry(minimalYAML, "[go mod download]"))); !hasProblem(ps, "workflows.server.cache[0].warm", "write version: 2", 0) {
		t.Errorf("v1 list: got %v", ps)
	}
	lay := func(version, warm string) string {
		return "version: " + version + "\nproject: acme\ngcp_project: acme-fugaro\ntemplates:\n  p:\n    cache: [ { key: [go.sum], paths: [~/go/pkg/mod], warm: " + warm + " } ]\n"
	}
	l := mustLayer(t, lay("2", "[go mod download, go vet ./...]"))
	if got, want := string(l.Templates["p"].Cache[0].Warm), joinCommand([]string{"go mod download", "go vet ./..."}); got != want {
		t.Errorf("layer Warm = %q, want %q", got, want)
	}
	if !l.Templates["p"].HasExecutable() {
		t.Error("v2 layer warm list is not executable")
	}
	if got := layerProblems(t, lay("2", "go mod download")); !strings.Contains(got, "templates.p.cache[0].warm: must be a list of lines") {
		t.Errorf("layer v2 string: %q", got)
	}
	if got := layerProblems(t, lay("1", "[go mod download]")); !strings.Contains(got, "templates.p.cache[0].warm: is a list of lines; write version: 2") {
		t.Errorf("layer v1 list: %q", got)
	}
}
