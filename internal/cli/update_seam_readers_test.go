package cli

//fugaro:labels update

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func rawFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// withLocalKeys splits the rig's file and adds localHalfKeys to its local half.
func withLocalKeys(t *testing.T, r *initRig) {
	t.Helper()
	splitRigConfig(t, r)
	addLocalKeys(t, r.cfg, localHalfKeys)
}

// addLocalKeys writes keys into the file's local half, through the seam.
func addLocalKeys(t *testing.T, path, keys string) {
	t.Helper()
	doc := bytes.TrimRight(readJoined(t, path), "\n")
	if err := localcfg.WriteConfigFile(path, append(doc, "\n"+keys...)); err != nil {
		t.Fatal(err)
	}
}

// noLocalKeyInTheProjectFile fails when a writer that bypassed the seam put a
// local key into the shared half, or lost the local half's own keys (D4483-D4487).
func noLocalKeyInTheProjectFile(t *testing.T, path, what string) {
	t.Helper()
	own := rawFile(t, path)
	for _, k := range []string{"commit_name:", "policy_generation:"} {
		if strings.Contains(own, k) {
			t.Errorf("%s put %s into the project file:\n%s", what, k, own)
		}
	}
	local := rawFile(t, localcfg.LocalHalfPath(path))
	for _, k := range []string{"commit_name: Local Me", "policy_generation:"} {
		if !strings.Contains(local, k) {
			t.Errorf("%s dropped %q from the local half:\n%s", what, k, local)
		}
	}
}

func TestSettingsSetLocalKeyLandsInLocalFile(t *testing.T) {
	_, path := settingsWriteHome(t)
	if out, _, err := execute(t, "settings", "set", "commit_name", "New Name"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := rawFile(t, localcfg.LocalHalfPath(path)); !strings.Contains(got, "commit_name: New Name") {
		t.Errorf("the local half does not hold the key:\n%s", got)
	}
	if own := rawFile(t, path); strings.Contains(own, "commit_name") {
		t.Errorf("the project file holds the local key:\n%s", own)
	}
}

// TestRetiredKeyRemovalsWriteThroughTheSeam: each removal reads the joined file
// and writes both halves apart, so the local half is kept and the project file
// takes no local key; the run's base follows.
func TestRetiredKeyRemovalsWriteThroughTheSeam(t *testing.T) {
	noAgentSession(t)
	for _, c := range []struct {
		name, yaml string
		remove     func(*initEngine)
	}{
		{"proxy key", "project_secrets:\n  " + config.BitbucketSecret + ": { allow_data_to: [acme/other], proxy: true }\n", (*initEngine).removeProxyKey},
		{"profile keys", retiredLocalKeysYAML, (*initEngine).removeRetiredLocalJobShapeKeys},
		{"pause mode", "pause:\n  mode: off\n", (*initEngine).rewriteLocalPauseMode},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := updateRig(t)
			r.appendConfig(t, c.yaml)
			withLocalKeys(t, r)
			e := rigEngine(t, r, &initOptions{door: updateDoor.name})
			e.r.w = &syncBuf{}
			before := rawFile(t, r.cfg)
			c.remove(e)
			if rawFile(t, r.cfg) == before {
				t.Fatal("the step wrote nothing")
			}
			noLocalKeyInTheProjectFile(t, r.cfg, c.name)
			if want := readJoined(t, r.cfg); !bytes.Equal(e.old, want) {
				t.Errorf("the run's base is not the joined file:\nbase:\n%s\nfile:\n%s", e.old, want)
			}
		})
	}
}

// TestProxyKeyRemovalReadsPastAnUnknownKey: a key a newer teammate's release
// wrote is set aside by the read, not a reason to skip the step (R16).
func TestProxyKeyRemovalReadsPastAnUnknownKey(t *testing.T) {
	noAgentSession(t)
	r := updateRig(t)
	r.appendConfig(t, "project_secrets:\n  "+config.BitbucketSecret+": { allow_data_to: [acme/other], proxy: true }\nfuture_key: 1\n")
	splitRigConfig(t, r)
	e := rigEngine(t, r, &initOptions{door: updateDoor.name})
	e.r.w = &syncBuf{}
	e.removeProxyKey()
	if got := rawFile(t, r.cfg); strings.Contains(got, "proxy") || !strings.Contains(got, "future_key: 1") {
		t.Errorf("the proxy key stayed, or the unknown key was lost:\n%s", got)
	}
}

func TestPolicyNodeWritesKeepTheLocalHalf(t *testing.T) {
	t.Run("reseed", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "aurora.yaml")
		if err := os.WriteFile(path, []byte("followup:\n  trusted:\n    - \"100000002\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		putLocalHalf(t, path)
		lc := &localcfg.Config{}
		p := &projectpolicy.Policy{Followup: &config.Followup{Trusted: []string{followupLocalTrusted}, AllowPublic: true}}
		if _, _, err := applyPolicyReseed(NewRootCmd(), path, lc, p, []policyDrift{{Member: "followup"}}, nil); err != nil {
			t.Fatal(err)
		}
		if got := rawFile(t, path); !strings.Contains(got, followupLocalTrusted) {
			t.Fatalf("the re-seed wrote nothing:\n%s", got)
		}
		noLocalKeyInTheProjectFile(t, path, "the re-seed")
		if bs, _ := filepath.Glob(localcfg.LocalHalfPath(path) + ".bak-*"); len(bs) == 0 {
			t.Error("the local half was not backed up")
		}
	})
	t.Run("clone_urls import", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "aurora.yaml")
		if err := os.WriteFile(path, []byte("name: aurora\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		putLocalHalf(t, path)
		m := &policyMigration{lc: &localcfg.Config{}, path: path, importCloneURLs: map[string]string{"github/acme/app": "https://example.test/acme/app"}}
		if err := m.importPolicyNodeCloneURLs(io.Discard); err != nil {
			t.Fatal(err)
		}
		if got := rawFile(t, path); !strings.Contains(got, "https://example.test/acme/app") {
			t.Fatalf("the import wrote nothing:\n%s", got)
		}
		noLocalKeyInTheProjectFile(t, path, "the import")
	})
}

// TestPolicyStageLeavesTheRunsBaseJoined: the clone_urls import writes the
// file the run's later write compares with.
func TestPolicyStageLeavesTheRunsBaseJoined(t *testing.T) {
	noAgentSession(t)
	r := updateRig(t)
	withLocalKeys(t, r)
	e := rigEngine(t, r, &initOptions{door: updateDoor.name})
	m := &policyMigration{lc: e.lc, path: r.cfg, importCloneURLs: map[string]string{"github/acme/app": "https://example.test/acme/app"}}
	func() {
		defer e.reloadOld()
		if err := m.importPolicyNodeCloneURLs(io.Discard); err != nil {
			t.Fatal(err)
		}
	}()
	if want := readJoined(t, r.cfg); !bytes.Equal(e.old, want) {
		t.Errorf("the run's base is not the joined file:\nbase:\n%s\nfile:\n%s", e.old, want)
	}
}

func TestPairSweepKeepsTheLocalHalf(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aurora.yaml")
	if err := os.WriteFile(path, []byte("name: aurora\nmailbox:\n  keychain_item:\n    u1: item-1\n    u2: item-2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	putLocalHalf(t, path)
	if err := pairRemoveConfigItems(path, []string{"u1"}); err != nil {
		t.Fatal(err)
	}
	if got := rawFile(t, path); strings.Contains(got, "u1") || !strings.Contains(got, "u2") {
		t.Errorf("the sweep did not remove just u1:\n%s", got)
	}
	noLocalKeyInTheProjectFile(t, path, "the sweep")
}

// TestCreationBacksUpAStrayLocalHalf: a local half with no project file beside
// it is replaced by the creation's write, so it is kept first.
func TestCreationBacksUpAStrayLocalHalf(t *testing.T) {
	r := generationRun(t)
	path := filepath.Join(t.TempDir(), "aurora.yaml")
	lp := localcfg.LocalHalfPath(path)
	if err := os.WriteFile(lp, []byte(localHalfKeys), 0o600); err != nil {
		t.Fatal(err)
	}
	lc := parseLocalConfig(t, strings.ReplaceAll(generationConfig, "project_config_generation: \"%s\"\n", ""))
	if err := r.writeLocalConfig(lc, path, nil, true); err != nil {
		t.Fatal(err)
	}
	bs, _ := filepath.Glob(lp + ".bak-*")
	if len(bs) != 1 || rawFile(t, bs[0]) != localHalfKeys {
		t.Errorf("the stray local half was not backed up as it was: %v", bs)
	}
}

// TestCatalogGuardUnpinKeepsTheLocalHalf: the guard reads the joined file and
// writes it back through the seam, so the pin's removal leaves the local half
// where it is.
func TestCatalogGuardUnpinKeepsTheLocalHalf(t *testing.T) {
	h, _ := newGuardRig(t, guardPinnedYAML, guardState())
	path := h.s.e.path
	addLocalKeys(t, path, localHalfKeys)
	h.s.e.guardCatalogEntries(context.Background())
	if got := rawFile(t, path); strings.Contains(got, "fugaro/2026-11-01-abc") {
		t.Fatalf("the pin stayed:\n%s", got)
	}
	noLocalKeyInTheProjectFile(t, path, "the guard")
}
