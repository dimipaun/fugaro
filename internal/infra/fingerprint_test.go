package infra

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"testing/fstest"
	"time"
)

// fingerprintTree is a stand-in for the embedded Terraform tree: one root's
// directory and one shared module, which is what ComputeFingerprint covers.
func fingerprintTree() fstest.MapFS {
	return fstest.MapFS{
		"gcp/roots/installation/main.tf":             &fstest.MapFile{Data: []byte("# the root\n")},
		"gcp/roots/installation/.terraform.lock.hcl": &fstest.MapFile{Data: []byte("# the lock\n")},
		"gcp/modules/workflow/sa.tf":                 &fstest.MapFile{Data: []byte("# the module\n")},
	}
}

func fingerprintInputs() FingerprintInputs {
	return FingerprintInputs{
		Tree:             fingerprintTree(),
		Dir:              "gcp/roots/installation",
		Tfvars:           []byte(`{"project_id":"proj-1234"}`),
		Release:          "0.30.6",
		TerraformVersion: "1.9.5",
	}
}

func hashOf(t *testing.T, in FingerprintInputs) string {
	t.Helper()
	h, err := ComputeFingerprint(in)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// Two machines that hold the same tree, tfvars and versions compute the same
// hash: nothing in it is a clock, a path or a value read from the cloud.
func TestFingerprintStable(t *testing.T) {
	first := hashOf(t, fingerprintInputs())
	if second := hashOf(t, fingerprintInputs()); first != second {
		t.Fatalf("the same inputs hashed %q and %q", first, second)
	}
	in := fingerprintInputs()
	in.Tree = fingerprintTree()
	if again := hashOf(t, in); first != again {
		t.Fatalf("a freshly built tree hashed %q, want %q", again, first)
	}
}

func TestFingerprintMovesOnTfvars(t *testing.T) {
	in := fingerprintInputs()
	first := hashOf(t, in)
	in.Tfvars = []byte(`{"project_id":"proj-1234","extra":true}`)
	if second := hashOf(t, in); first == second {
		t.Fatalf("the rendered tfvars moved and the hash did not: %q", first)
	}
}

func TestFingerprintMovesOnModules(t *testing.T) {
	first := hashOf(t, fingerprintInputs())

	module := fingerprintInputs()
	tree := fingerprintTree()
	tree["gcp/modules/workflow/sa.tf"] = &fstest.MapFile{Data: []byte("# the module, changed\n")}
	module.Tree = tree
	if second := hashOf(t, module); first == second {
		t.Fatalf("a shared module moved and the hash did not: %q", first)
	}

	root := fingerprintInputs()
	tree = fingerprintTree()
	tree["gcp/roots/installation/main.tf"] = &fstest.MapFile{Data: []byte("# the root, changed\n")}
	root.Tree = tree
	if third := hashOf(t, root); first == third {
		t.Fatalf("the root's own file moved and the hash did not: %q", first)
	}
}

func TestFingerprintMovesOnRelease(t *testing.T) {
	in := fingerprintInputs()
	first := hashOf(t, in)
	in.Release = "0.30.7"
	if second := hashOf(t, in); first == second {
		t.Fatalf("the fugaro release moved and the hash did not: %q", first)
	}
}

func TestFingerprintMovesOnTerraform(t *testing.T) {
	in := fingerprintInputs()
	first := hashOf(t, in)
	in.TerraformVersion = "1.9.6"
	if second := hashOf(t, in); first == second {
		t.Fatalf("the terraform version moved and the hash did not: %q", first)
	}
}

// seedState gives root a state object, which every fingerprint names the
// generation of.
func seedState(t *testing.T, f *cloud, root string) {
	t.Helper()
	f.gcs.Put(testStateBucket, fingerprintStateObject(root), []byte(`{"version":4}`))
}

func TestFingerprintStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	f := newCloud(t)
	f.gcs.AddBucket(testStateBucket, testProjectNumber, tfstate)
	const root = StatePrefixInstallation
	seedState(t, f, root)
	s := NewFingerprintStore(f.c.Storage, testStateBucket)

	fp := Fingerprint{Root: root, Hash: "aaa", Outputs: json.RawMessage(`{"bucket":"b"}`)}
	if err := s.Write(ctx, fp); err != nil {
		t.Fatal(err)
	}
	got, updated, ok, err := s.Read(ctx, root)
	if err != nil || !ok {
		t.Fatalf("read: ok %v, err %v", ok, err)
	}
	if !reflect.DeepEqual(got, fp) {
		t.Fatalf("read %+v, want %+v", got, fp)
	}
	if FingerprintStale(updated, time.Now()) {
		t.Fatalf("a fingerprint just written reads as stale at %v", updated)
	}

	// A second write replaces the first: Write is the one place a fingerprint
	// changes, and the read after it is the new one.
	fp.Hash = "bbb"
	if err := s.Write(ctx, fp); err != nil {
		t.Fatal(err)
	}
	if got, _, ok, err := s.Read(ctx, root); err != nil || !ok || got.Hash != "bbb" {
		t.Fatalf("after the second write: %+v, ok %v, err %v", got, ok, err)
	}
}

// An apply by anything else moves the state's generation, and the fingerprint
// that named the old one no longer describes the root.
func TestForeignApplyVoidsFingerprint(t *testing.T) {
	ctx := context.Background()
	f := newCloud(t)
	f.gcs.AddBucket(testStateBucket, testProjectNumber, tfstate)
	const root = StatePrefixInstallation
	seedState(t, f, root)
	s := NewFingerprintStore(f.c.Storage, testStateBucket)

	if err := s.Write(ctx, Fingerprint{Root: root, Hash: "aaa"}); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := s.Read(ctx, root); err != nil || !ok {
		t.Fatalf("the fingerprint just written: ok %v, err %v", ok, err)
	}

	f.gcs.Put(testStateBucket, fingerprintStateObject(root), []byte(`{"version":4,"serial":2}`))
	if _, _, ok, err := s.Read(ctx, root); err != nil || ok {
		t.Fatalf("after the state moved: ok %v (want false), err %v", ok, err)
	}
}

// Only an object that is not there is "no fingerprint": a read that was
// refused is the error, because a caller that read it as absent would plan —
// or, worse, skip — on a fingerprint it never saw.
func TestFingerprintReadFailureIsAnError(t *testing.T) {
	ctx := context.Background()
	f := newCloud(t)
	f.gcs.AddBucket(testStateBucket, testProjectNumber, tfstate)
	const root = StatePrefixInstallation
	seedState(t, f, root)
	s := NewFingerprintStore(f.c.Storage, testStateBucket)

	if _, _, ok, err := s.Read(ctx, root); err != nil || ok {
		t.Fatalf("no fingerprint yet: ok %v, err %v (want ok false and no error)", ok, err)
	}
	if err := s.Write(ctx, Fingerprint{Root: root, Hash: "aaa"}); err != nil {
		t.Fatal(err)
	}
	f.gcs.FailObjectGetsAfter(testStateBucket, fingerprintObject(root), 0)
	if _, _, ok, err := s.Read(ctx, root); err == nil || ok {
		t.Fatalf("a refused read: ok %v, err %v (want an error)", ok, err)
	}
}

// A root with no state object has no generation for a fingerprint to name, so
// the write is refused rather than stored untied to anything.
func TestFingerprintWriteWithoutStateIsRefused(t *testing.T) {
	ctx := context.Background()
	f := newCloud(t)
	f.gcs.AddBucket(testStateBucket, testProjectNumber, tfstate)
	const root = StatePrefixFirebase
	s := NewFingerprintStore(f.c.Storage, testStateBucket)

	if err := s.Write(ctx, Fingerprint{Root: root, Hash: "aaa"}); err == nil {
		t.Fatal("a root with no state object accepted a fingerprint")
	}
	if _, _, ok, err := s.Read(ctx, root); err != nil || ok {
		t.Fatalf("the refused write left a fingerprint: ok %v, err %v", ok, err)
	}
}

// An empty root is the key of every root at once, so it is refused on both
// sides rather than shared: two roots that shared one fingerprint would each
// skip a plan they needed.
func TestFingerprintRefusesAnEmptyRoot(t *testing.T) {
	ctx := context.Background()
	f := newCloud(t)
	f.gcs.AddBucket(testStateBucket, testProjectNumber, tfstate)
	s := NewFingerprintStore(f.c.Storage, testStateBucket)

	if err := s.Write(ctx, Fingerprint{Hash: "aaa"}); err == nil {
		t.Fatal("a fingerprint of no root was written")
	}
	if _, _, ok, err := s.Read(ctx, ""); err == nil || ok {
		t.Fatalf("a read of no root: ok %v, err %v (want an error)", ok, err)
	}
}

func TestFutureFingerprintIsStale(t *testing.T) {
	now := time.Now()
	if !FingerprintStale(now.Add(time.Hour), now) {
		t.Fatal("a fingerprint updated in the future reads as fresh")
	}
	if FingerprintStale(now, now) {
		t.Fatal("a fingerprint updated now reads as stale")
	}
	if !FingerprintStale(now.Add(-FingerprintMaxAge-time.Minute), now) {
		t.Fatal("a fingerprint older than the maximum age reads as fresh")
	}
}
