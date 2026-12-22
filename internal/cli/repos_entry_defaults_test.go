package cli

//fugaro:labels repo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const defaultsLayer = "version: 1\nproject: aurora\ngcp_project: proj-1234\ndefaults:\n  git:\n    provider: github\n"

// defaultsRig is the enrolment rig over a config that states a project base
// branch, with the layer beside it so the provider fill has a source.
func defaultsRig(t *testing.T, local string) *addRig {
	t.Helper()
	r := enrolRigOver(t, strings.Replace(local, "name: aurora\n", "name: aurora\nbase_branch: main\n", 1))
	layer := filepath.Join(filepath.Dir(r.cfg), "aurora.repos.yaml")
	if err := os.WriteFile(layer, []byte(defaultsLayer), 0o600); err != nil {
		t.Fatal(err)
	}
	return r
}

// entryLine is the file's own block for the enrolled repository (its key and the
// deeper-indented lines under it): the written text, not a loaded config, which
// would fill what the write left out.
func entryLine(t *testing.T, r *addRig) string {
	t.Helper()
	lines := strings.Split(readFileString(t, r.cfg), "\n")
	for i, l := range lines {
		if !strings.Contains(l, enrolRepo+":") {
			continue
		}
		indent := len(l) - len(strings.TrimLeft(l, " "))
		block := []string{l}
		for _, n := range lines[i+1:] {
			if len(n)-len(strings.TrimLeft(n, " ")) <= indent && n != "" {
				break
			}
			block = append(block, n)
		}
		return strings.Join(block, "\n")
	}
	t.Fatalf("no %s entry in:\n%s", enrolRepo, readFileString(t, r.cfg))
	return ""
}

func TestReposAddLeavesOutTheLayerProvider(t *testing.T) {
	r := defaultsRig(t, enrolRigLocal)
	if _, _, err := r.enrol(t, enrolRepo, "--no-apply"); err != nil {
		t.Fatal(err)
	}
	if l := entryLine(t, r); strings.Contains(l, "provider") {
		t.Errorf("entry states the layer's provider: %s", l)
	}
}

func TestReposAddLeavesOutTheProjectBaseBranch(t *testing.T) {
	r := defaultsRig(t, enrolRigLocal)
	if _, _, err := r.enrol(t, enrolRepo, "--no-apply"); err != nil {
		t.Fatal(err)
	}
	if l := entryLine(t, r); strings.Contains(l, "base_branch") {
		t.Errorf("entry states the project's base branch: %s", l)
	}
}

func TestReposAddAgainIsANoOp(t *testing.T) {
	r := defaultsRig(t, enrolRigLocal)
	if _, _, err := r.enrol(t, enrolRepo, "--no-apply"); err != nil {
		t.Fatal(err)
	}
	enrolLanded(t)
	before := readFileString(t, r.cfg)
	if _, _, err := r.enrol(t, enrolRepo, "--no-apply"); err != nil {
		t.Fatal(err)
	}
	if got := readFileString(t, r.cfg); got != before {
		t.Errorf("a second add rewrote the config:\n%s\n--- was ---\n%s", got, before)
	}
}

func TestUpdateConvergesAnEntryStatingBothKeys(t *testing.T) {
	r := defaultsRig(t, enrolledRigLocal())
	if !strings.Contains(entryLine(t, r), "base_branch: main") {
		t.Fatalf("fixture entry does not state both keys: %s", entryLine(t, r))
	}
	if _, _, err := r.enrol(t, enrolRepo, "--no-apply"); err != nil {
		t.Fatal(err)
	}
	if l := entryLine(t, r); strings.Contains(l, "provider") || strings.Contains(l, "base_branch") {
		t.Errorf("redundant keys stayed: %s", l)
	}
}
