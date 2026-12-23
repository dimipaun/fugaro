package toolpath

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tree is a temp root whose every path reads as root's and 0755, except those
// the test says otherwise: a hermetic test cannot own files as root.
func tree(t *testing.T, modes map[string]fs.FileMode) (string, ownerFunc) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root, func(p string) (uint32, fs.FileMode, error) {
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return 0, 0, err
		}
		if m, ok := modes[rel]; ok {
			if m == 0 {
				return 1000, 0o755, nil // the run's user owns it
			}
			return 0, m, nil
		}
		return 0, 0o755, nil
	}
}

func tool(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func pathOf(dirs ...string) string { return strings.Join(dirs, string(os.PathListSeparator)) }

func skips(t *testing.T, badMode fs.FileMode) {
	t.Helper()
	root, owner := tree(t, map[string]fs.FileMode{"home": badMode})
	tool(t, filepath.Join(root, "home", "claude"))
	tool(t, filepath.Join(root, "usr", "claude"))
	path := pathOf(filepath.Join(root, "home"), filepath.Join(root, "usr"))
	got, err := look("claude", path, owner)
	if err != nil || got != filepath.Join(root, "usr", "claude") {
		t.Errorf("look = %q, %v; want the root-owned copy", got, err)
	}
	if got := filter(path, owner); got != filepath.Join(root, "usr") {
		t.Errorf("filter = %q", got)
	}
	// Only the writable copy: refused, naming the tool and the path.
	_, err = look("claude", filepath.Join(root, "home"), owner)
	if err == nil || !strings.Contains(err.Error(), "claude") || !strings.Contains(err.Error(), filepath.Join(root, "home", "claude")) {
		t.Errorf("err = %v, want one naming the tool and its path", err)
	}
}

func TestToolpathSkipsAUserWritableDir(t *testing.T)  { skips(t, 0) }
func TestToolpathSkipsAGroupWritableDir(t *testing.T) { skips(t, 0o775) }

func TestToolpathChecksEveryAncestorAndTheFile(t *testing.T) {
	for _, bad := range []string{".", "a", "a/b", "a/b/git"} {
		root, owner := tree(t, map[string]fs.FileMode{filepath.FromSlash(bad): 0o757})
		tool(t, filepath.Join(root, "a", "b", "git"))
		if got, err := look("git", filepath.Join(root, "a", "b"), owner); err == nil {
			t.Errorf("%s writable by others: look = %q, want a refusal", bad, got)
		}
	}
}

func TestToolpathFollowsSymlinks(t *testing.T) {
	root, owner := tree(t, map[string]fs.FileMode{"home": 0})
	tool(t, filepath.Join(root, "home", "mise"))
	tool(t, filepath.Join(root, "opt", "unshare"))
	bin := filepath.Join(root, "usr")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, to := range map[string]string{"mise": "home", "unshare": "opt"} {
		if err := os.Symlink(filepath.Join(root, to, name), filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := look("mise", bin, owner); err == nil {
		t.Errorf("a link into the user's directory: look = %q, want a refusal", got)
	}
	if got, err := look("unshare", bin, owner); err != nil || got != filepath.Join(root, "opt", "unshare") {
		t.Errorf("look = %q, %v; want the link's target", got, err)
	}
}

func TestToolpathLookIsOffUntilTheImageSaysSo(t *testing.T) {
	t.Cleanup(func(old string) func() { return func() { Mark, enforced = old, false } }(Mark))
	Mark = filepath.Join(t.TempDir(), "root-tools")
	dir := t.TempDir() // the test's own user's
	tool(t, filepath.Join(dir, "claude"))
	t.Setenv("PATH", dir)
	if Enforce() {
		t.Fatal("enforced with no mark")
	}
	if got, err := Look("claude"); got != "claude" || err != nil {
		t.Errorf("unmarked: Look = %q, %v", got, err)
	}
	tool(t, Mark)
	if !Enforce() {
		t.Fatal("not enforced with the mark")
	}
	if os.Getuid() != 0 {
		if got, err := Look("claude"); err == nil {
			t.Errorf("marked: Look = %q, want a refusal", got)
		}
	}
	// A path is the caller's own word (the checksummed install), and a tool
	// found nowhere keeps its caller's not-found message.
	for _, name := range []string{filepath.Join(dir, "claude"), "nosuchtool"} {
		if got, err := Look(name); got != name || err != nil {
			t.Errorf("Look(%q) = %q, %v", name, got, err)
		}
	}
}

func link(t *testing.T, target, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

// A link in a directory the run's user can write picks which root-owned binary
// runs, so every directory a link sits in is checked, not only the target's.
func TestToolpathChecksEveryLinksDirectory(t *testing.T) {
	root, owner := tree(t, map[string]fs.FileMode{"home": 0})
	at := func(p string) string { return filepath.Join(root, filepath.FromSlash(p)) }
	tool(t, at("usr/bash"))
	tool(t, at("usr/claude"))
	// Planted: the user's own directory, naming a root-owned binary.
	link(t, at("usr/bash"), at("home/claude"))
	got, err := look("claude", pathOf(at("home"), at("usr")), owner)
	if err != nil || got != at("usr/claude") {
		t.Errorf("look = %q, %v; want the real claude, not the planted link's", got, err)
	}
	// A hop in the middle of a chain, and a relative one.
	link(t, at("usr/bash"), at("home/hop"))
	link(t, at("home/hop"), at("opt/unshare"))
	link(t, "../home/hop", at("opt/mise"))
	for _, name := range []string{"unshare", "mise"} {
		if got, err := look(name, at("opt"), owner); err == nil {
			t.Errorf("%s through a writable directory: look = %q, want a refusal", name, got)
		}
	}
	// A PATH directory that is itself a link the run's user can repoint.
	link(t, at("usr"), at("home/bin"))
	if got := filter(pathOf(at("home/bin"), at("usr")), owner); got != at("usr") {
		t.Errorf("filter = %q", got)
	}
	if got, err := look("claude", at("home/bin"), owner); err == nil {
		t.Errorf("a linked PATH directory: look = %q, want a refusal", got)
	}
}
