package cli

//fugaro:labels backupprune

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func seedBackup(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func exists(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

func TestBackupPruneKeepsNewestTen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "p.yaml")
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for i := range 12 {
		if _, err := backupFile(path, []byte("old"), base.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := filepath.Glob(path + ".bak-*")
	if len(got) != 10 {
		t.Fatalf("%d backups remain, want 10", len(got))
	}
	for i := range 2 {
		if name := "p.yaml.bak-" + base.Add(time.Duration(i)*time.Second).Format("20060102T150405Z"); exists(dir, name) {
			t.Errorf("%s survived, it is among the two oldest", name)
		}
	}
}

func TestBackupPruneOrdersSuffixNumerically(t *testing.T) {
	dir := t.TempDir()
	const stamp = "20261201T100000Z"
	for i := 1; i <= 12; i++ {
		seedBackup(t, dir, fmt.Sprintf("p.yaml.bak-%s-%d", stamp, i))
	}
	if w := pruneBackups(dir, ""); len(w) != 0 {
		t.Fatal(w)
	}
	// -1 and -2 are the oldest; a name sort would drop -10 instead of -2.
	for _, gone := range []string{"-1", "-2"} {
		if exists(dir, "p.yaml.bak-"+stamp+gone) {
			t.Errorf("%s survived", gone)
		}
	}
	for _, kept := range []string{"-3", "-9", "-10", "-11", "-12"} {
		if !exists(dir, "p.yaml.bak-"+stamp+kept) {
			t.Errorf("%s was removed", kept)
		}
	}
}

func TestBackupPruneLeavesHandNamed(t *testing.T) {
	dir := t.TempDir()
	hand := []string{"p.yaml.bak-before-x", "p.yaml.bak", "p.yaml.bak-20261201", "p.yaml.bak-20261201T100000Z.old", "other.txt"}
	for _, n := range hand {
		seedBackup(t, dir, n)
	}
	for i := range 12 {
		seedBackup(t, dir, fmt.Sprintf("p.yaml.bak-20261201T1000%02dZ", i))
	}
	pruneBackups(dir, "")
	for _, n := range hand {
		if !exists(dir, n) {
			t.Errorf("%s was removed, Fugaro did not write it", n)
		}
	}
}

func TestBackupPruneFailureWarns(t *testing.T) {
	dir := filepath.Join(t.TempDir(), strings.Repeat("d", 100))
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range 11 {
		seedBackup(t, dir, fmt.Sprintf("p.yaml.bak-20261201T1000%02dZ", i))
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if os.Geteuid() == 0 {
		t.Skip("root removes from a read-only directory")
	}
	w := pruneBackups(dir, "")
	if len(w) != 1 {
		t.Fatalf("got %d warnings, want 1: %v", len(w), w)
	}
	if len(w[0]) >= 140 || strings.Contains(w[0], dir) {
		t.Errorf("warning is long or carries the full path: %q", w[0])
	}
}

func TestBackupPruneSkipsSymlinks(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "real.txt")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Oldest by name, so it would be the first removed were it a candidate.
	link := "p.yaml.bak-20260101T000000Z"
	if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
		t.Skip("no symlinks here")
	}
	for i := range 10 {
		seedBackup(t, dir, fmt.Sprintf("p.yaml.bak-20261201T1000%02dZ", i))
	}
	// 10 regular files plus the link: a prune that counted the link would remove it.
	pruneBackups(dir, "")
	if _, err := os.Lstat(filepath.Join(dir, link)); err != nil {
		t.Errorf("the symlink was removed: %v", err)
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "keep" {
		t.Errorf("the symlink's target changed: %q, %v", b, err)
	}
}

func TestUpdatePrunesBackupGroups(t *testing.T) {
	r := newConvergeRig(t, v3Node(nil))
	proj := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range 12 {
		seedBackup(t, proj, fmt.Sprintf("other.yaml.bak-20261201T1000%02dZ", i))
	}
	seedBackup(t, proj, "other.yaml.bak-before-x")
	convergeOn(t, r, nil)
	got, _ := filepath.Glob(filepath.Join(proj, "other.yaml.bak-2*"))
	if len(got) != 10 {
		t.Errorf("%d own backups remain after update, want 10", len(got))
	}
	if !exists(proj, "other.yaml.bak-before-x") {
		t.Error("the hand-named backup was removed")
	}
}
