package blobx_test

import (
	"context"
	"errors"
	"testing"

	"gocloud.dev/blob"
	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gcpfake"
)

// TestReadGenerationReadsANoncurrentVersion: a publish merges against the
// generation it recorded as its base, which the object has since moved past,
// so the read has to reach a version the current object is not.
func TestReadGenerationReadsANoncurrentVersion(t *testing.T) {
	ctx := context.Background()
	b := gcpfake.NewGCS(t).Bucket(t, "runs")
	const key = "fugaro/project-config.yaml"
	gen1, err := b.Create(ctx, key, []byte("a: 1\n"), "application/yaml")
	if err != nil {
		t.Fatal(err)
	}
	gen2, err := b.ReplaceIfType(ctx, key, []byte("a: 2\n"), "application/yaml", gen1, []byte("a: 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := b.ReadGeneration(ctx, key, gen1)
	if err != nil || string(got) != "a: 1\n" {
		t.Fatalf("ReadGeneration of the noncurrent version = %q, %v", got, err)
	}
	if cur, err := b.ReadGeneration(ctx, key, gen2); err != nil || string(cur) != "a: 2\n" {
		t.Fatalf("ReadGeneration of the current version = %q, %v", cur, err)
	}
}

// TestReadGenerationMissing: a generation the object does not hold is absent,
// which is what a publish names as "the base is gone".
func TestReadGenerationMissing(t *testing.T) {
	ctx := context.Background()
	b := gcpfake.NewGCS(t).Bucket(t, "runs")
	gen, err := b.Create(ctx, "k", []byte("v"), "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.ReadGeneration(ctx, "k", gen+1000); !errors.Is(err, blobx.ErrNotExist) {
		t.Fatalf("ReadGeneration of a generation the object does not hold = %v, want ErrNotExist", err)
	}
	if _, err := b.ReadGeneration(ctx, "missing", 1); !errors.Is(err, blobx.ErrNotExist) {
		t.Fatalf("ReadGeneration of a missing key = %v, want ErrNotExist", err)
	}
}

// TestReadGenerationNoGenerations: file:// and mem:// keep no versions, and a
// caller there must be told so rather than given an empty base (R17).
func TestReadGenerationNoGenerations(t *testing.T) {
	ctx := context.Background()
	fb, err := blobx.Open(ctx, "file://"+t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fb.Close() })
	for name, b := range map[string]*blobx.Bucket{
		"mem":  blobx.Wrap(memblob.OpenBucket(nil)),
		"file": fb,
	} {
		if _, err := b.ReadGeneration(ctx, "k", 1); !errors.Is(err, blobx.ErrNoGenerations) {
			t.Errorf("%s: ReadGeneration = %v, want ErrNoGenerations", name, err)
		}
		if _, err := b.ListVersions(ctx, "k"); !errors.Is(err, blobx.ErrNoGenerations) {
			t.Errorf("%s: ListVersions = %v, want ErrNoGenerations", name, err)
		}
	}
}

// TestListVersionsNewestFirst: history lists each generation with its time and
// the metadata the publish wrote (CH1), newest first.
func TestListVersionsNewestFirst(t *testing.T) {
	ctx := context.Background()
	b := gcpfake.NewGCS(t).Bucket(t, "runs")
	const key = "fugaro/project-config.yaml"
	write := func(data string, meta map[string]string) {
		t.Helper()
		if err := b.WriteAll(ctx, key, []byte(data), &blob.WriterOptions{ContentType: "application/yaml", Metadata: meta}); err != nil {
			t.Fatal(err)
		}
	}
	write("a: 1\n", nil)
	write("a: 2\n", nil)
	write("a: 3\n", map[string]string{"fugaro-user": "alice", "fugaro-version": "0.42.0"})
	gens, err := b.ListVersions(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if len(gens) != 3 {
		t.Fatalf("ListVersions returned %d generations, want 3", len(gens))
	}
	for i := 1; i < len(gens); i++ {
		if gens[i-1].Generation <= gens[i].Generation {
			t.Fatalf("generations are not newest first: %d then %d", gens[i-1].Generation, gens[i].Generation)
		}
	}
	if gens[0].Updated.IsZero() {
		t.Error("the newest generation has no time")
	}
	if got := gens[0].Metadata["fugaro-user"]; got != "alice" {
		t.Fatalf("the newest generation's metadata = %v, want fugaro-user alice", gens[0].Metadata)
	}
	if len(gens[1].Metadata) != 0 {
		t.Fatalf("an earlier generation carries metadata it was not written with: %v", gens[1].Metadata)
	}
}
