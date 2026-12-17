package cli

//fugaro:labels unplaced

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// runEnvDoc is the user-facing list of the variables a run's stages see.
const runEnvDoc = "docs/run-env.md"

// runEnvInternal are the FUGARO_ names the bootstrap sets that are the
// runner's own plumbing, not part of the documented contract.
var runEnvInternal = []string{"FUGARO_STATE_DIR", "FUGARO_INPUTS_DIR"}

// runEnvNamesInRunner reads the variable names the runner sets out of its
// source: every FUGARO name in the bootstrap's set (less runEnvInternal), the
// CI opt-in and the per-stage constants. A name added there and neither to the
// page nor to runEnvInternal fails the test.
func runEnvNamesInRunner(t *testing.T) []string {
	t.Helper()
	runner := readDoc(t, "internal/runner/runner.go")
	start := strings.Index(runner, "set := map[string]string{")
	end := strings.Index(runner, "gitops.IdentityFor(r.identity)")
	if start < 0 || end < start || !strings.Contains(runner[start:end], `set["CI"] = "true"`) {
		t.Fatal("internal/runner/runner.go: the bootstrap's set or the CI opt-in moved; update this test")
	}
	var names []string
	for _, m := range regexp.MustCompile(`"(FUGARO[A-Z_]*)"`).FindAllStringSubmatch(runner[start:end], -1) {
		if !slices.Contains(runEnvInternal, m[1]) {
			names = append(names, m[1])
		}
	}
	names = append(names, "CI")
	agentenv := readDoc(t, "internal/runner/agentenv.go")
	for _, m := range regexp.MustCompile(`(?m)^\s+env[A-Z]\w*\s+= "(FUGARO_[A-Z_]+)"`).FindAllStringSubmatch(agentenv, -1) {
		names = append(names, m[1])
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// TestDocsRunEnvListsEveryVariable pins docs/run-env.md's table to the
// runner: every name it sets is a row, and no row names one it does not set.
func TestDocsRunEnvListsEveryVariable(t *testing.T) {
	want := runEnvNamesInRunner(t)
	if len(want) != 10 {
		t.Fatalf("read %d names from the runner, want 10 (%v): update this test with the runner", len(want), want)
	}
	doc := readDoc(t, runEnvDoc)
	var rows []string
	for _, m := range regexp.MustCompile("(?m)^\\| `([A-Z_]+)` \\|").FindAllStringSubmatch(doc, -1) {
		rows = append(rows, m[1])
	}
	slices.Sort(rows)
	if !slices.Equal(rows, want) {
		t.Errorf("%s lists %v; the runner sets %v", runEnvDoc, rows, want)
	}
}

// TestDocsRunEnvValues pins the two fixed vocabularies to the runner's own:
// FUGARO_STAGE's public stage names and FUGARO_VERIFY's two scopes.
func TestDocsRunEnvValues(t *testing.T) {
	agentenv := readDoc(t, "internal/runner/agentenv.go")
	body := agentenv[strings.Index(agentenv, "func publicStage("):]
	body = body[:strings.Index(body, "\n}\n")]
	var values []string
	for _, m := range regexp.MustCompile(`"([a-z]+)"`).FindAllStringSubmatch(body, -1) {
		values = append(values, m[1])
	}
	for _, m := range regexp.MustCompile(`verify(?:Intermediate|Final)\s+= "([a-z]+)"`).FindAllStringSubmatch(agentenv, -1) {
		values = append(values, m[1])
	}
	slices.Sort(values)
	values = slices.Compact(values)
	if len(values) != 7 {
		t.Fatalf("read %d values from the runner, want 7 (%v): update this test with the runner", len(values), values)
	}
	doc := readDoc(t, runEnvDoc)
	for _, v := range values {
		if !strings.Contains(doc, "`"+v+"`") {
			t.Errorf("%s does not name the value `%s`", runEnvDoc, v)
		}
	}
	for _, want := range []string{"never renamed", "Quote", "no credential", "agent.ci: true"} {
		if !strings.Contains(doc, want) {
			t.Errorf("%s does not say %q", runEnvDoc, want)
		}
	}
	if !strings.Contains(readDoc(t, "SECURITY.md"), "(docs/run-env.md)") {
		t.Error("SECURITY.md does not link docs/run-env.md")
	}
}
