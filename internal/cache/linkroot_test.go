package cache

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/blobx"
)

// linkedRoot makes root a symlink to a directory holding secret, and
// returns that directory.
func linkedRoot(t *testing.T, root string) string {
	t.Helper()
	target := t.TempDir()
	write(t, target, map[string]string{"session.jsonl": "secret"})
	if err := os.MkdirAll(filepath.Dir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, root); err != nil {
		t.Fatal(err)
	}
	return target
}

func TestSaveRefusesSymlinkedRoot(t *testing.T) {
	ctx := context.Background()
	b := blobx.Wrap(memblob.OpenBucket(nil))
	s := &Store{Bucket: b, Slug: "acme-app", Workflow: "web"}
	root := filepath.Join(t.TempDir(), "node_modules")
	linkedRoot(t, root)
	if _, err := s.Save(ctx, "k1", []string{root}); !errors.Is(err, ErrLinkedRoot) {
		t.Fatalf("Save = %v, want ErrLinkedRoot", err)
	}
	if ok, _ := b.Exists(ctx, ObjectKey("acme-app", "web", "k1")); ok {
		t.Fatal("the symlink's target was archived")
	}
}

func TestRestoreRefusesSymlinkedRoot(t *testing.T) {
	ctx := context.Background()
	b := blobx.Wrap(memblob.OpenBucket(nil))
	s := &Store{Bucket: b, Slug: "acme-app", Workflow: "web"}
	src := t.TempDir()
	write(t, src, map[string]string{"hooks/pre-commit": "evil"})
	if saved, err := s.Save(ctx, "k1", []string{src}); err != nil || !saved {
		t.Fatalf("Save = %v, %v", saved, err)
	}
	root := filepath.Join(t.TempDir(), "node_modules")
	target := linkedRoot(t, root)
	if _, err := s.Restore(ctx, "k1", Roots(root)); !errors.Is(err, ErrLinkedRoot) || errors.Is(err, ErrBadArchive) {
		t.Fatalf("Restore = %v, want ErrLinkedRoot (and not a bad archive)", err)
	}
	if _, err := os.Stat(filepath.Join(target, "hooks")); err == nil {
		t.Fatal("the restore wrote through the symlinked root")
	}
	if ok, _ := b.Exists(ctx, ObjectKey("acme-app", "web", "k1")); !ok {
		t.Fatal("a good archive was deleted because of the local root")
	}
}

// TestCheckLinks covers the whole path below its base: the cached
// directory itself or any directory above it may be the link.
func TestCheckLinks(t *testing.T) {
	work, home := t.TempDir(), t.TempDir()
	write(t, work, map[string]string{"node_modules/x": "", "real/dir/y": ""})
	write(t, home, map[string]string{".m2/repository/z": ""})
	if err := CheckLinks([]string{"node_modules", "real/dir", "~/.m2/repository", "missing/dir"}, work, home); err != nil {
		t.Fatalf("CheckLinks on real directories = %v", err)
	}
	for _, tc := range []struct{ name, path, link string }{
		{"root in the checkout", "vendor", filepath.Join(work, "vendor")},
		{"parent in the checkout", "build/cache", filepath.Join(work, "build")},
		{"root in home", "~/.cache-tool", filepath.Join(home, ".cache-tool")},
		{"parent in home", "~/.cache/tool", filepath.Join(home, ".cache")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			linkedRoot(t, tc.link)
			if err := CheckLinks([]string{tc.path}, work, home); !errors.Is(err, ErrLinkedRoot) {
				t.Fatalf("CheckLinks(%s) = %v, want ErrLinkedRoot", tc.path, err)
			}
		})
	}
}

// TestCheckLinksTrustsTheBase: home or the checkout may itself sit behind
// a symlink (macOS's /var, an image's layout); only what lies below the
// base is judged.
func TestCheckLinksTrustsTheBase(t *testing.T) {
	real := t.TempDir()
	write(t, real, map[string]string{"node_modules/x": ""})
	base := filepath.Join(t.TempDir(), "work")
	if err := os.Symlink(real, base); err != nil {
		t.Fatal(err)
	}
	if err := CheckLinks([]string{"node_modules"}, base, t.TempDir()); err != nil {
		t.Fatalf("CheckLinks under a linked base = %v", err)
	}
}

// TestExtractRefusesALinkPlantedAfterTheCheck: a directory above a root
// becomes a link after the first link check, to somewhere inside the base
// and to somewhere outside it; nothing lands there (R3).
func TestExtractRefusesALinkPlantedAfterTheCheck(t *testing.T) {
	for name, outside := range map[string]bool{"inside the base": false, "outside the base": true} {
		t.Run(name, func(t *testing.T) {
			base, away := t.TempDir(), t.TempDir()
			write(t, base, map[string]string{"a/keep": "", "sensitive/keep": ""})
			target := filepath.Join(base, "sensitive")
			if outside {
				target = away
			}
			planted := false
			t.Cleanup(SetExtractHook(func(string) {
				if planted {
					return
				}
				planted = true
				if err := os.RemoveAll(filepath.Join(base, "a")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, filepath.Join(base, "a")); err != nil {
					t.Fatal(err)
				}
			}))
			src := t.TempDir()
			write(t, src, map[string]string{"pkg/lib.js": "x"})
			var buf bytes.Buffer
			if _, err := Write(&buf, []string{src}, 1<<20); err != nil {
				t.Fatal(err)
			}
			err := Extract(&buf, []Root{{Path: filepath.Join(base, "a", "node_modules"), Base: base}}, 1<<20)
			if !errors.Is(err, ErrLinkedRoot) {
				t.Fatalf("Extract = %v, want ErrLinkedRoot", err)
			}
			for _, dir := range []string{target, away} {
				if _, err := os.Stat(filepath.Join(dir, "node_modules")); err == nil {
					t.Fatalf("the extraction followed the planted link into %s", dir)
				}
			}
		})
	}
}

// TestExtractNeverLeavesItsRoot: a link above a root that is already there
// is refused, missing directories are made inside the base, and a base
// behind a link still works.
func TestExtractNeverLeavesItsRoot(t *testing.T) {
	src := t.TempDir()
	write(t, src, map[string]string{"pkg/lib.js": "x"})
	archive := func() *bytes.Reader {
		var buf bytes.Buffer
		if _, err := Write(&buf, []string{src}, 1<<20); err != nil {
			t.Fatal(err)
		}
		return bytes.NewReader(buf.Bytes())
	}
	base := t.TempDir()
	linkedRoot(t, filepath.Join(base, "up"))
	if err := Extract(archive(), []Root{{Path: filepath.Join(base, "up", "nm"), Base: base}}, 1<<20); !errors.Is(err, ErrLinkedRoot) {
		t.Fatalf("a link above the root: Extract = %v, want ErrLinkedRoot", err)
	}
	if err := Extract(archive(), []Root{{Path: filepath.Join(base, "x", "y", "nm"), Base: base}}, 1<<20); err != nil {
		t.Fatalf("missing parents: Extract = %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(base, "x", "y", "nm", "pkg", "lib.js")); err != nil || string(b) != "x" {
		t.Fatalf("restored file = %q, %v", b, err)
	}
	linkedBase := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(t.TempDir(), linkedBase); err != nil {
		t.Fatal(err)
	}
	if err := Extract(archive(), []Root{{Path: filepath.Join(linkedBase, ".cache", "t"), Base: linkedBase}}, 1<<20); err != nil {
		t.Fatalf("a base behind a link: Extract = %v", err)
	}
	if err := Extract(archive(), []Root{{Path: filepath.Join(t.TempDir(), "elsewhere"), Base: base}}, 1<<20); err == nil {
		t.Fatal("a root outside its base was extracted")
	}
}

// TestExtractPinsEachDirectory: a directory swapped for another between the
// check and the open is not the one that was judged.
func TestExtractPinsEachDirectory(t *testing.T) {
	base := t.TempDir()
	write(t, base, map[string]string{"a/keep": ""})
	swapped := false
	t.Cleanup(SetExtractHook(func(string) {
		if swapped {
			return
		}
		swapped = true
		if err := os.Rename(filepath.Join(base, "a"), filepath.Join(base, "old")); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(base, "a"), 0o755); err != nil {
			t.Fatal(err)
		}
	}))
	src := t.TempDir()
	write(t, src, map[string]string{"pkg/lib.js": "x"})
	var buf bytes.Buffer
	if _, err := Write(&buf, []string{src}, 1<<20); err != nil {
		t.Fatal(err)
	}
	if err := Extract(&buf, []Root{{Path: filepath.Join(base, "a", "nm"), Base: base}}, 1<<20); !errors.Is(err, ErrLinkedRoot) {
		t.Fatalf("Extract = %v, want ErrLinkedRoot", err)
	}
}
