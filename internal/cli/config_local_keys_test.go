package cli

//fugaro:labels user,update

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

const localHalfKeys = "commit_name: Local Me\npolicy_generation: \"3\"\n"

func putLocalHalf(t *testing.T, path string) string {
	t.Helper()
	lp := localcfg.LocalHalfPath(path)
	if err := os.WriteFile(lp, []byte(localHalfKeys), 0o600); err != nil {
		t.Fatal(err)
	}
	return lp
}

func wantLocalKeysKept(t *testing.T, path, what string) {
	t.Helper()
	b, err := localcfg.ReadConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}
	local, err := os.ReadFile(localcfg.LocalHalfPath(path))
	if err != nil {
		t.Fatalf("%s: the local half is gone: %v", what, err)
	}
	for _, k := range []string{"commit_name: Local Me"} {
		if !strings.Contains(string(local), k) || !strings.Contains(string(b), k) {
			t.Errorf("%s dropped %q from the local half:\n%s", what, k, local)
		}
	}
}

// TestUserAddKeepsTheLocalHalf: a whole-config writer built from a project-only
// read would write a local half holding only the keys it was given.
func TestUserAddKeepsTheLocalHalf(t *testing.T) {
	r := userRigFor(t, nil, nil)
	lp := putLocalHalf(t, r.cfg)
	out, _, err := userCommand(t, "add", "user:person-1@example.com", "--role", "operator")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wantLocalKeysKept(t, r.cfg, "user add")
	if b, _ := os.ReadFile(lp); !strings.Contains(string(b), "policy_generation") {
		t.Errorf("user add dropped policy_generation from the local half:\n%s", b)
	}
}

// TestWriteRecordedLocationsKeepsTheLocalHalf is the same loss through the
// engine's re-read-and-write pattern (writeLocalConfig from a parsed copy).
func TestWriteRecordedLocationsKeepsTheLocalHalf(t *testing.T) {
	r := generationRun(t)
	path := filepath.Join(t.TempDir(), "aurora.yaml")
	lc := parseLocalConfig(t, strings.ReplaceAll(generationConfig, "project_config_generation: \"%s\"\n", ""))
	if err := r.writeLocalConfig(lc, path, nil, true); err != nil {
		t.Fatal(err)
	}
	lp := putLocalHalf(t, path)
	if _, err := r.writeRecordedLocations(&localcfg.Locations{Firestore: "nam5"}, path); err != nil {
		t.Fatal(err)
	}
	wantLocalKeysKept(t, path, "writeRecordedLocations")
	if b, _ := os.ReadFile(lp); !strings.Contains(string(b), "policy_generation") {
		t.Errorf("policy_generation lost:\n%s", b)
	}
}

// TestGenerationRecordsLandInTheLocalHalf: a record written into the project
// file would be shadowed by the stale value the local half holds, and the
// record would never be read back.
func TestGenerationRecordsLandInTheLocalHalf(t *testing.T) {
	r := generationRun(t)
	path := filepath.Join(t.TempDir(), "aurora.yaml")
	lc := parseLocalConfig(t, strings.ReplaceAll(generationConfig, "project_config_generation: \"%s\"\n", ""))
	if err := r.writeLocalConfig(lc, path, nil, true); err != nil {
		t.Fatal(err)
	}
	putLocalHalf(t, path)
	noneInProject := func(step string) {
		t.Helper()
		if own, _ := os.ReadFile(path); strings.Contains(string(own), "generation") {
			t.Errorf("%s wrote a generation into the project file:\n%s", step, own)
		}
	}
	if err := policyGenerationRecordOf(io.Discard, path, lc, "9", nil); err != nil {
		t.Fatal(err)
	}
	noneInProject("policyGenerationRecordOf")
	if err := layerGenerationRecord(io.Discard, path, lc, 4); err != nil {
		t.Fatal(err)
	}
	noneInProject("layerGenerationRecord")
	t.Setenv("FUGARO_CONFIG", path)
	doc := projectDocOf(t, lc)
	if err := recordProjectConfig(lc, doc, doc, 5, io.Discard); err != nil {
		t.Fatal(err)
	}
	noneInProject("recordProjectConfig")
	got, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.PolicyGeneration != "9" || got.LayerGeneration != "4" || got.ProjectConfigGeneration != "5" {
		t.Errorf("generations read back %q %q %q, want 9 4 5", got.PolicyGeneration, got.LayerGeneration, got.ProjectConfigGeneration)
	}
	wantLocalKeysKept(t, path, "the generation records")
}

// setConfigJoined edits a fixture's config as one joined document, for a key
// that lives in the local half.
func setConfigJoined(t *testing.T, path string, mutate func(string) string) {
	t.Helper()
	b, err := localcfg.ReadConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := mutate(string(b))
	if out == string(b) {
		t.Fatalf("the edit changed nothing in:\n%s", b)
	}
	if err := localcfg.WriteConfigFile(path, []byte(out)); err != nil {
		t.Fatal(err)
	}
}

// splitConfig moves a fixture's local keys into the local half, as the first
// write through the seam does, so a test of a later write's splice reads the
// project file as that write finds it.
func splitConfig(t *testing.T, path string) {
	t.Helper()
	b, err := localcfg.ReadConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := localcfg.WriteConfigFile(path, b); err != nil {
		t.Fatal(err)
	}
}

// A local key already held by the local half must not hide a settings edit:
// the edit reads the joined document and writes through the seam.
func TestSettingsSetLocalKeyBeatsTheLocalHalf(t *testing.T) {
	_, path := settingsWriteHome(t)
	if err := os.WriteFile(localcfg.LocalHalfPath(path), []byte("commit_name: Old Name\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _, err := execute(t, "settings", "set", "commit_name", "New Name"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	lc, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if lc.CommitName != "New Name" {
		t.Errorf("commit_name = %q, want the new value: the local half's stale one hid the edit", lc.CommitName)
	}
	if own, _ := os.ReadFile(path); strings.Contains(string(own), "commit_name") {
		t.Errorf("a local key was written into the project file:\n%s", own)
	}
}

// The writers of node_removals (accounts rm, pool rm) read the document through
// settingsReadDocument: a removal already pending in the local half has to be
// in what they edit, or their record is hidden by it.
func TestSettingsReadDocumentSeesTheLocalHalf(t *testing.T) {
	_, path := settingsWriteHome(t)
	if err := os.WriteFile(localcfg.LocalHalfPath(path), []byte("node_removals:\n  pools: [old-pool]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := settingsReadDocument(settingsTarget{kind: settingsDocLocal, path: path})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "old-pool") {
		t.Errorf("the document an accounts edit starts from lacks the pending removal:\n%s", b)
	}
}

// The layer stage clears the wizard's rigor answer from wherever it lives.
func TestClearRigorPendingClearsTheLocalHalf(t *testing.T) {
	r := generationRun(t)
	path := filepath.Join(t.TempDir(), "aurora.yaml")
	lc := parseLocalConfig(t, strings.ReplaceAll(generationConfig, "project_config_generation: \"%s\"\n", ""))
	if err := r.writeLocalConfig(lc, path, nil, true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localcfg.LocalHalfPath(path), []byte("rigor_pending: critical\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	held, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := &layerStage{e: &initEngine{r: r}}
	if err := s.clearRigorPending(&layerPlan{lc: held, configPath: path}); err != nil {
		t.Fatal(err)
	}
	after, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.RigorPending != "" {
		t.Errorf("rigor_pending = %q after the layer stage cleared it", after.RigorPending)
	}
}

// canonicalConfig is what a read of path returns once data is written there:
// a write then a read reorders keys, so a restore is compared in that form.
func canonicalConfig(t *testing.T, path, data string) string {
	t.Helper()
	got, err := localcfg.CanonicalConfig(path, []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	return string(got)
}

// projectDocOf is lc's project half, the document a publish of it uploads.
func projectDocOf(t *testing.T, lc *localcfg.Config) []byte {
	t.Helper()
	full, err := lc.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	doc, err := projectHalf(full)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}
