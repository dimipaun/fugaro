package cache

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"
	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/blobx"
)

func TestSaveRestore(t *testing.T) {
	ctx := context.Background()
	s := &Store{Bucket: blobx.Wrap(memblob.OpenBucket(nil)), Slug: "acme-app", Workflow: "web", MaxBytes: 1 << 20}
	src := t.TempDir()
	write(t, src, map[string]string{"pkg/a.tgz": "A"})
	saved, err := s.Save(ctx, "k1", []string{src})
	if err != nil || !saved {
		t.Fatalf("Save = %v, %v", saved, err)
	}
	if saved, err := s.Save(ctx, "k1", []string{src}); err != nil || saved {
		t.Fatalf("second Save = %v, %v (an existing key must be left alone)", saved, err)
	}
	dst := filepath.Join(t.TempDir(), "cache")
	hit, err := s.Restore(ctx, "k1", []string{dst})
	if err != nil || !hit {
		t.Fatalf("Restore = %v, %v", hit, err)
	}
	if data, _ := os.ReadFile(filepath.Join(dst, "pkg/a.tgz")); string(data) != "A" {
		t.Fatalf("restored = %q", data)
	}
	if hit, err := s.Restore(ctx, "missing", []string{dst}); err != nil || hit {
		t.Fatalf("Restore miss = %v, %v", hit, err)
	}
}

func TestRestoreNewestEmpty(t *testing.T) {
	ctx := context.Background()
	s := &Store{Bucket: blobx.Wrap(memblob.OpenBucket(nil)), Slug: "acme-app", Workflow: "web", Entry: "e1", MaxBytes: 1 << 20}
	if key, hit, err := s.RestoreNewest(ctx, []string{t.TempDir()}); err != nil || hit || key != "" {
		t.Fatalf("RestoreNewest on an empty entry = %q, %v, %v", key, hit, err)
	}
	// With no entry there is no prefix to list, and a fallback across
	// entries is what R1 forbids, so it is a miss.
	s.Entry = ""
	src := t.TempDir()
	write(t, src, map[string]string{"f": "x"})
	if saved, err := s.Save(ctx, "k", []string{src}); err != nil || !saved {
		t.Fatalf("Save = %v, %v", saved, err)
	}
	if key, hit, err := s.RestoreNewest(ctx, []string{t.TempDir()}); err != nil || hit || key != "" {
		t.Fatalf("RestoreNewest with no entry = %q, %v, %v", key, hit, err)
	}
}

func TestRestoreNewestByCreation(t *testing.T) {
	ctx := context.Background()
	b := blobx.Wrap(memblob.OpenBucket(nil))
	s := &Store{Bucket: b, Slug: "acme-app", Workflow: "web", Entry: "e1", MaxBytes: 1 << 20}
	src := t.TempDir()
	write(t, src, map[string]string{"f": "a"})
	if saved, err := s.Save(ctx, "a", []string{src}); err != nil || !saved {
		t.Fatalf("Save a = %v, %v", saved, err)
	}
	write(t, src, map[string]string{"f": "b"})
	if saved, err := s.Save(ctx, "b", []string{src}); err != nil || !saved {
		t.Fatalf("Save b = %v, %v", saved, err)
	}
	// b was written (so touched) last, but a was created last: the creation
	// time must decide, not the touched one (F3).
	restore := SetObjectCreated(func(o *blob.ListObject) time.Time {
		if o.Key == s.Object("a") {
			return time.Unix(2000, 0)
		}
		return time.Unix(1000, 0)
	})
	defer restore()
	dst := filepath.Join(t.TempDir(), "d")
	key, hit, err := s.RestoreNewest(ctx, []string{dst})
	if err != nil || !hit {
		t.Fatalf("RestoreNewest = %q, %v, %v", key, hit, err)
	}
	if key != "a" {
		t.Fatalf("RestoreNewest restored %q, want a, the archive created last", key)
	}
	if data, _ := os.ReadFile(filepath.Join(dst, "f")); string(data) != "a" {
		t.Fatalf("restored content = %q, want a", data)
	}
}

func TestRestoreNewestStaysInItsEntry(t *testing.T) {
	ctx := context.Background()
	b := blobx.Wrap(memblob.OpenBucket(nil))
	src := t.TempDir()
	other := &Store{Bucket: b, Slug: "acme-app", Workflow: "web", Entry: "other-entry", MaxBytes: 1 << 20}
	write(t, src, map[string]string{"f": "other"})
	if saved, err := other.Save(ctx, "k", []string{src}); err != nil || !saved {
		t.Fatalf("Save other entry = %v, %v", saved, err)
	}
	// Another entry's archive, created later, must not reach this one (R1).
	restore := SetObjectCreated(func(o *blob.ListObject) time.Time {
		if o.Key == other.Object("k") {
			return time.Unix(2000, 0)
		}
		return time.Unix(1000, 0)
	})
	defer restore()
	s := &Store{Bucket: b, Slug: "acme-app", Workflow: "web", Entry: "e1", MaxBytes: 1 << 20}
	write(t, src, map[string]string{"f": "mine"})
	if saved, err := s.Save(ctx, "k", []string{src}); err != nil || !saved {
		t.Fatalf("Save = %v, %v", saved, err)
	}
	dst := filepath.Join(t.TempDir(), "d")
	key, hit, err := s.RestoreNewest(ctx, []string{dst})
	if err != nil || !hit || key != "k" {
		t.Fatalf("RestoreNewest = %q, %v, %v", key, hit, err)
	}
	if data, _ := os.ReadFile(filepath.Join(dst, "f")); string(data) != "mine" {
		t.Fatalf("restored %q, want this entry's archive, not another's", data)
	}
}

func TestSaveSkipsOversizedArchive(t *testing.T) {
	ctx := context.Background()
	b := blobx.Wrap(memblob.OpenBucket(nil))
	s := &Store{Bucket: b, Slug: "acme-app", Workflow: "web", MaxBytes: 1024}
	src := t.TempDir()
	write(t, src, map[string]string{"big": strings.Repeat("x", 8192)})
	if _, err := s.Save(ctx, "k1", []string{src}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Save = %v", err)
	}
	if ok, _ := b.Exists(ctx, ObjectKey("acme-app", "web", "k1")); ok {
		t.Fatal("an oversized archive was uploaded")
	}
}

func TestSaveSkipsEmptyRoots(t *testing.T) {
	ctx := context.Background()
	b := blobx.Wrap(memblob.OpenBucket(nil))
	s := &Store{Bucket: b, Slug: "acme-app", Workflow: "web"}
	empty := t.TempDir()
	if err := os.MkdirAll(filepath.Join(empty, "only-dirs"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, roots := range [][]string{{filepath.Join(t.TempDir(), "missing")}, {empty}} {
		if saved, err := s.Save(ctx, "k1", roots); saved || err != nil {
			t.Fatalf("Save(%v) = %v, %v", roots, saved, err)
		}
	}
	if ok, _ := b.Exists(ctx, ObjectKey("acme-app", "web", "k1")); ok {
		t.Fatal("an empty archive now blocks the key")
	}
}

func TestRestoreCorruptArchiveIsWarning(t *testing.T) {
	ctx := context.Background()
	b := blobx.Wrap(memblob.OpenBucket(nil))
	s := &Store{Bucket: b, Slug: "acme-app", Workflow: "web", MaxBytes: 1 << 20}
	_ = b.WriteAll(ctx, ObjectKey("acme-app", "web", "k1"), []byte("not zstd"), nil)
	hit, err := s.Restore(ctx, "k1", []string{t.TempDir()})
	if hit || err == nil {
		t.Fatalf("Restore corrupt = %v, %v (want a miss with an error the runner logs as a warning)", hit, err)
	}
	if !errors.Is(err, ErrBadArchive) {
		t.Fatalf("Restore corrupt = %v, want ErrBadArchive", err)
	}
	if ok, _ := b.Exists(ctx, ObjectKey("acme-app", "web", "k1")); ok {
		t.Fatal("a corrupt archive was kept, blocking its key")
	}
}

func TestRestoreKeepsArchiveReplacedSinceRead(t *testing.T) {
	ctx := context.Background()
	b := blobx.Wrap(memblob.OpenBucket(nil))
	s := &Store{Bucket: b, Slug: "acme-app", Workflow: "web", MaxBytes: 1 << 20}
	obj := ObjectKey("acme-app", "web", "k1")
	_ = b.WriteAll(ctx, obj, []byte("not zstd"), nil)
	r, err := b.NewReader(ctx, obj, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	_ = b.WriteAll(ctx, obj, []byte("a newer object"), nil)
	if err := s.discard(ctx, obj, r); err != nil {
		t.Fatal(err)
	}
	if ok, _ := b.Exists(ctx, obj); !ok {
		t.Fatal("discard deleted an object other than the one read")
	}
}

func TestSaveWarnsAboutSkippedLinks(t *testing.T) {
	ctx := context.Background()
	var warned []any
	s := &Store{Bucket: blobx.Wrap(memblob.OpenBucket(nil)), Slug: "acme-app", Workflow: "web",
		Warn: func(msg string, args ...any) { warned = append([]any{msg}, args...) }}
	src := t.TempDir()
	write(t, src, map[string]string{"f": "x"})
	if err := os.Symlink("/etc/passwd", filepath.Join(src, "abs")); err != nil {
		t.Fatal(err)
	}
	if saved, err := s.Save(ctx, "k1", []string{src}); err != nil || !saved {
		t.Fatalf("Save = %v, %v", saved, err)
	}
	if len(warned) != 5 || warned[4] != 1 {
		t.Fatalf("Warn got %v, want the key and skipped_links=1", warned)
	}
}

func TestSaveExcludesNpmLogs(t *testing.T) {
	ctx := context.Background()
	s := &Store{Bucket: blobx.Wrap(memblob.OpenBucket(nil)), Slug: "acme-app", Workflow: "web", MaxBytes: 1 << 20}
	src := filepath.Join(t.TempDir(), ".npm")
	write(t, src, map[string]string{"_cacache/index": "I", "_logs/debug-0.log": "npm ran with a token", "sub/_logs/keep": "K"})
	if saved, err := s.Save(ctx, "k", []string{src}); err != nil || !saved {
		t.Fatalf("Save = %v, %v", saved, err)
	}
	dst := filepath.Join(t.TempDir(), ".npm")
	if hit, err := s.Restore(ctx, "k", []string{dst}); err != nil || !hit {
		t.Fatalf("Restore = %v, %v", hit, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "_logs")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("~/.npm/_logs was archived: %v", err)
	}
	for _, f := range []string{"_cacache/index", "sub/_logs/keep"} {
		if _, err := os.Stat(filepath.Join(dst, f)); err != nil {
			t.Errorf("%s not archived: %v", f, err)
		}
	}
}

func TestSaveExcludesBuildToolCredentials(t *testing.T) {
	ctx := context.Background()
	s := &Store{Bucket: blobx.Wrap(memblob.OpenBucket(nil)), Slug: "acme-app", Workflow: "api", MaxBytes: 1 << 20}
	m2 := filepath.Join(t.TempDir(), ".m2")
	gradle := filepath.Join(t.TempDir(), ".gradle")
	write(t, m2, map[string]string{"settings.xml": "<password>s3cret</password>", "repository/a.jar": "A", "repository/settings.xml": "K"})
	write(t, gradle, map[string]string{"gradle.properties": "repoPassword=s3cret", "caches/b.jar": "B"})
	if saved, err := s.Save(ctx, "k", []string{m2, gradle}); err != nil || !saved {
		t.Fatalf("Save = %v, %v", saved, err)
	}
	dm2, dgradle := filepath.Join(t.TempDir(), ".m2"), filepath.Join(t.TempDir(), ".gradle")
	if hit, err := s.Restore(ctx, "k", []string{dm2, dgradle}); err != nil || !hit {
		t.Fatalf("Restore = %v, %v", hit, err)
	}
	for _, f := range []string{filepath.Join(dm2, "settings.xml"), filepath.Join(dgradle, "gradle.properties")} {
		if _, err := os.Stat(f); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s was archived: %v", f, err)
		}
	}
	for _, f := range []string{filepath.Join(dm2, "repository/a.jar"), filepath.Join(dm2, "repository/settings.xml"), filepath.Join(dgradle, "caches/b.jar")} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("%s not archived: %v", f, err)
		}
	}
}

func TestStoreRootNamesTheObject(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct{ root, want string }{
		{"", "cache/acme-app/web/k1.tar.zst"},
		{"cache2/", "cache2/acme-app/web/k1.tar.zst"},
	} {
		b := blobx.Wrap(memblob.OpenBucket(nil))
		s := &Store{Bucket: b, Slug: "acme-app", Workflow: "web", Root: c.root, MaxBytes: 1 << 20}
		src := t.TempDir()
		write(t, src, map[string]string{"a": "A"})
		if saved, err := s.Save(ctx, "k1", []string{src}); err != nil || !saved {
			t.Fatalf("root %q: Save = %v, %v", c.root, saved, err)
		}
		if ok, _ := b.Exists(ctx, c.want); !ok {
			t.Errorf("root %q: archive not at %s", c.root, c.want)
		}
		if hit, err := s.Restore(ctx, "k1", []string{filepath.Join(t.TempDir(), "d")}); err != nil || !hit {
			t.Errorf("root %q: Restore = %v, %v", c.root, hit, err)
		}
	}
}
