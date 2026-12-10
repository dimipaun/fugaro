package cli

//fugaro:labels catalog

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
)

// These tests pin the one-time move of the catalog's build records from the
// per-repository key a release behind wrote to the project-wide key this
// release reads and writes (D3812, A3). The move is `fugaro update`'s, it
// runs before the images stage reads any record, and it copies rather than
// renames: a build in flight under the release behind still holds and writes
// the old key, so that key stays where it is (docs/design/update-in-flight.md).

// catalogRecordBytes is one entry's build record as the catalog fixtures
// write it, aged by the test so the migration's newer-wins rule can be
// driven (catalogRecordState, update_catalog_stale_test.go).
func catalogRecordBytes(t *testing.T, entry string, age time.Duration) []byte {
	t.Helper()
	data, err := json.Marshal(catalogRecordState(entry, catalogBuild{
		base: pinnedRef(config.BaseKind, convergeRelease), epoch: imagecheck.BaseEpoch, age: age,
	}))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// catalogRecordsBucket is the installation's records bucket holding objects,
// key to bytes, the way a release behind left it.
func catalogRecordsBucket(t *testing.T, objects map[string][]byte) *blobx.Bucket {
	t.Helper()
	b, err := blobx.Open(t.Context(), "mem://")
	if err != nil {
		t.Fatal(err)
	}
	for key, data := range objects {
		if _, err := b.Create(t.Context(), key, data, "application/json"); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

// catalogMigrationRig is an installation at the previous release: the two
// entries of catalogStaleYAML, each built in a different repository, with the
// legacy keys the tests' own records are written at.
func catalogMigrationRig(t *testing.T) (cat *config.Catalog, repos []infra.CatalogCheckRepoSpec, server, worker string) {
	t.Helper()
	server, worker = mustSlug("github", "acme/app"), mustSlug("bitbucket", "acme/sandbox")
	cat = &config.Catalog{Entries: []config.Entry{{Name: "server"}, {Name: "worker"}}}
	repos = []infra.CatalogCheckRepoSpec{
		{Slug: server, Entries: []string{"server"}},
		{Slug: worker, Entries: []string{"worker"}},
	}
	return cat, repos, server, worker
}

// TestMigrateCatalogRecordsConverges: an installation whose records are still
// under the per-repository keys reaches this release with `fugaro update`
// alone — every record is at the project's key afterwards, byte for byte, and
// a second run moves nothing (the step is idempotent). The old key stays,
// because a run in flight under the release behind still reads and writes it
// (docs/design/update-in-flight.md).
func TestMigrateCatalogRecordsConverges(t *testing.T) {
	ctx := t.Context()
	cat, repos, server, worker := catalogMigrationRig(t)

	records := map[string][]byte{}
	for _, tc := range []struct{ slug, entry string }{{server, "server"}, {worker, "worker"}} {
		records[mustLegacyKey(t, tc.slug, tc.entry)] = catalogRecordBytes(t, tc.entry, 0)
	}
	b := catalogRecordsBucket(t, records)

	moved, err := migrateCatalogRecords(ctx, b, cat, repos)
	if err != nil {
		t.Fatalf("the migration failed: %v", err)
	}
	if moved != 2 {
		t.Errorf("the migration moved %d record(s), want 2", moved)
	}

	for _, tc := range []struct{ slug, entry string }{{server, "server"}, {worker, "worker"}} {
		newKey, err := gcp.CatalogRecordKey(tc.entry)
		if err != nil {
			t.Fatal(err)
		}
		got, _, err := b.Read(ctx, newKey)
		if err != nil {
			t.Fatalf("the record of %s is not at the project's key after the migration: %v", tc.entry, err)
		}
		if want := records[mustLegacyKey(t, tc.slug, tc.entry)]; !bytes.Equal(got, want) {
			t.Errorf("the project's key of %s holds %s, want the record the release behind wrote (%s)", tc.entry, got, want)
		}
		legacy := mustLegacyKey(t, tc.slug, tc.entry)
		if _, _, err := b.Read(ctx, legacy); err != nil {
			t.Errorf("the migration removed the old record at %s, which a run in flight still holds: %v", legacy, err)
		}
	}

	// The stage's own read answers from the project's key: the record is
	// current for it, and it never reaches the fallback.
	rec, err := catalogEntryRecord(ctx, b, []string{server}, "server")
	if err != nil || rec == nil {
		t.Fatalf("the stage reads no record after the migration: %v, %v", rec, err)
	}
	want, err := imagecheck.ParseCatalogRecordState(records[mustLegacyKey(t, server, "server")])
	if err != nil {
		t.Fatal(err)
	}
	if !rec.BuiltAt.Equal(want.BuiltAt) {
		t.Errorf("the stage reads built_at %s, want %s", rec.BuiltAt, want.BuiltAt)
	}

	again, err := migrateCatalogRecords(ctx, b, cat, repos)
	if err != nil {
		t.Fatalf("the second run failed: %v", err)
	}
	if again != 0 {
		t.Errorf("the second run moved %d record(s), want 0: the step is idempotent", again)
	}
}

// TestMigrateCatalogRecordsKeepsNewer: an entry whose record is at both keys
// keeps the newer one — the one a run in flight wrote at the old key wins
// over the one already at the project's key, and the project's key wins over
// an older record the release behind left at the old key.
func TestMigrateCatalogRecordsKeepsNewer(t *testing.T) {
	ctx := t.Context()
	cat, repos, server, _ := catalogMigrationRig(t)
	legacyKey := mustLegacyKey(t, server, "server")
	newKey, err := gcp.CatalogRecordKey("server")
	if err != nil {
		t.Fatal(err)
	}
	olderRec, newerRec := catalogRecordBytes(t, "server", 2*time.Hour), catalogRecordBytes(t, "server", 0)

	b := catalogRecordsBucket(t, map[string][]byte{legacyKey: newerRec, newKey: olderRec})
	moved, err := migrateCatalogRecords(ctx, b, cat, repos)
	if err != nil {
		t.Fatalf("the migration failed: %v", err)
	}
	if moved != 1 {
		t.Errorf("the migration moved %d record(s), want 1: the newer record at the old key replaces the older one", moved)
	}
	if got, _, err := b.Read(ctx, newKey); err != nil || !bytes.Equal(got, newerRec) {
		t.Errorf("the project's key holds %s, want the newer record %s", got, newerRec)
	}

	b = catalogRecordsBucket(t, map[string][]byte{legacyKey: olderRec, newKey: newerRec})
	moved, err = migrateCatalogRecords(ctx, b, cat, repos)
	if err != nil {
		t.Fatalf("the migration failed: %v", err)
	}
	if moved != 0 {
		t.Errorf("the migration moved %d record(s), want 0: the project's key already holds the newer record", moved)
	}
	if got, _, err := b.Read(ctx, newKey); err != nil || !bytes.Equal(got, newerRec) {
		t.Errorf("the project's key holds %s, want the newer record %s", got, newerRec)
	}
}

// mustLegacyKey is gcp.CatalogLegacyRecordKey for a fixture whose slug and
// entry are known to be spellable.
func mustLegacyKey(t *testing.T, slug, entry string) string {
	t.Helper()
	key, err := gcp.CatalogLegacyRecordKey(slug, entry)
	if err != nil {
		t.Fatal(err)
	}
	return key
}
