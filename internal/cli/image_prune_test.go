package cli

//fugaro:labels image

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// This file is `fugaro image prune`'s tests (design
// docs/forge-authorship-images/shared-images.md §9, §10): the two conditions
// of eligibility, the delete order, --dry-run, and the per-repository image
// the migration leaves behind.

// keyA and keyB are two dependency sets' keys: the full hex a lock entry
// carries, whose first 12 characters are the image's own name (§2.6).
var (
	keyA = strings.Repeat("a", 64)
	keyB = strings.Repeat("b", 64)
)

// sharedImageRef is the reference a key's shared image has: the
// installation's Artifact Registry, whose host is what a delete requires.
func sharedImageRef(key string) string {
	return "us-east5-docker.pkg.dev/proj-1234/fugaro-shared-0123456789ab/img-" + shortHash(key)
}

// lockedImage is one hand-written lock entry: the state a refresh leaves
// behind, written by hand so prune's two conditions are judged without one.
// lastUsed is both the entry's age and, an hour earlier, its build.
func lockedImage(key string, lastUsed time.Time, jobs map[string]string) imagecheck.LockedImage {
	return imagecheck.LockedImage{
		Key: key, Image: sharedImageRef(key), Digest: "sha256:" + strings.Repeat("ab", 32),
		Repositories: slices.Sorted(maps.Keys(jobs)), Jobs: jobs,
		BuiltAt: lastUsed.Add(-time.Hour), LastUsedAt: lastUsed,
	}
}

// writeSharedLock writes the lock the fixture's installation holds.
func writeSharedLock(t *testing.T, f *cloudFixture, images map[string]imagecheck.LockedImage) {
	t.Helper()
	data, err := json.Marshal(imagecheck.Lock{Version: imagecheck.LockVersion, Images: images})
	if err != nil {
		t.Fatal(err)
	}
	writeBucketFile(t, f, imagecheck.LockKey, string(data))
}

// imageRegistryFake starts a registry fake holding each entry's image at the
// digest the entry names, and returns it with the client that reads it: the
// command's own seam (pruneRegistry, doctorRegistry) is what a caller installs
// it into, since prune's delete and doctor's read share the fake.
func imageRegistryFake(t *testing.T, images ...imagecheck.LockedImage) (*gcpfake.Registry, *imagecheck.Registry) {
	t.Helper()
	reg := gcpfake.NewRegistry(t)
	for _, img := range images {
		name, ok := strings.CutPrefix(img.Image, "us-east5-docker.pkg.dev/")
		if !ok {
			t.Fatalf("the image %q is not on the fake's host", img.Image)
		}
		reg.SetManifest(name, img.Digest, img.Digest)
	}
	client := &imagecheck.Registry{Google: reg.Client(), Endpoint: func(string) string { return reg.URL }}
	return reg, client
}

// pruneRig points `image prune`'s registry at a fake and returns it, with
// each image of the lock registered as a manifest the registry holds, so a
// delete of one is a delete the fake answers 202 to.
func pruneRig(t *testing.T, images ...imagecheck.LockedImage) *gcpfake.Registry {
	t.Helper()
	reg, client := imageRegistryFake(t, images...)
	old := pruneRegistry
	pruneRegistry = func() *imagecheck.Registry { return client }
	t.Cleanup(func() { pruneRegistry = old })
	return reg
}

// TestPruneKeepsAnImageAJobPointsAt: an entry a job points at is never
// eligible, whatever its age, while an entry nothing points at and nothing
// has used for images.retention_days is removed (§9's two conditions). The
// registry image goes first and the lock entry second.
func TestPruneKeepsAnImageAJobPointsAt(t *testing.T) {
	f := newCloudFixture(t)
	now := time.Now().UTC()
	pinned := lockedImage(keyA, now.AddDate(0, 0, -400), map[string]string{"acme/app": "web"})
	unused := lockedImage(keyB, now.AddDate(0, 0, -40), nil)
	writeSharedLock(t, f, map[string]imagecheck.LockedImage{keyA: pinned, keyB: unused})
	reg := pruneRig(t, pinned, unused)

	out, _, err := execute(t, "image", "prune")
	if err != nil {
		t.Fatal(err)
	}
	if got := reg.Deleted(); len(got) != 1 || !strings.Contains(got[0], "img-"+shortHash(keyB)) {
		t.Errorf("the registry deletes = %v, want only the image no job points at (%s)", got, sharedImageRef(keyB))
	}
	lock := readLockOf(t, f)
	if _, ok := lock.Images[keyA]; !ok {
		t.Error("the pinned image's lock entry is gone: a job still points at it")
	}
	if _, ok := lock.Images[keyB]; ok {
		t.Error("the unused image's lock entry is still there")
	}
	if !strings.Contains(out, sharedImageRef(keyB)) {
		t.Errorf("the output does not name the image it removed:\n%s", out)
	}
	if strings.Contains(out, sharedImageRef(keyA)) {
		t.Errorf("the output names the pinned image:\n%s", out)
	}
}

// TestPruneRemovesImagesUnusedForRetentionDays: the age is
// images.retention_days, so an entry inside it is kept even with no job on
// it, and --dry-run prints the list and removes nothing.
func TestPruneRemovesImagesUnusedForRetentionDays(t *testing.T) {
	f := newCloudFixture(t)
	now := time.Now().UTC()
	old := lockedImage(keyA, now.AddDate(0, 0, -31), nil)
	fresh := lockedImage(keyB, now.AddDate(0, 0, -29), nil)
	writeSharedLock(t, f, map[string]imagecheck.LockedImage{keyA: old, keyB: fresh})
	reg := pruneRig(t, old, fresh)

	out, _, err := execute(t, "image", "prune", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	if got := reg.Deleted(); len(got) != 0 {
		t.Errorf("--dry-run deleted %v", got)
	}
	if lock := readLockOf(t, f); len(lock.Images) != 2 {
		t.Errorf("--dry-run left %d entries, want both", len(lock.Images))
	}
	if !strings.Contains(out, sharedImageRef(keyA)) || strings.Contains(out, sharedImageRef(keyB)) {
		t.Errorf("--dry-run's list is not the one entry older than the retention:\n%s", out)
	}
	if !strings.Contains(out, "nothing was removed") {
		t.Errorf("--dry-run does not say nothing was removed:\n%s", out)
	}

	out, _, err = execute(t, "image", "prune")
	if err != nil {
		t.Fatal(err)
	}
	lock := readLockOf(t, f)
	if _, ok := lock.Images[keyA]; ok {
		t.Error("the entry older than the retention is still in the lock")
	}
	if _, ok := lock.Images[keyB]; !ok {
		t.Error("the entry inside the retention was removed")
	}
	if !strings.Contains(out, "1 image removed") {
		t.Errorf("the removal line = %q", out)
	}
}

// TestPruneNothingToPrune: an installation with nothing eligible removes
// nothing, calls no registry and says so.
func TestPruneNothingToPrune(t *testing.T) {
	f := newCloudFixture(t)
	pinned := lockedImage(keyA, time.Now().UTC().AddDate(0, 0, -400), map[string]string{"acme/app": "web"})
	writeSharedLock(t, f, map[string]imagecheck.LockedImage{keyA: pinned})
	reg := pruneRig(t, pinned)

	out, _, err := execute(t, "image", "prune")
	if err != nil {
		t.Fatal(err)
	}
	if got := reg.Deleted(); len(got) != 0 {
		t.Errorf("the registry deletes = %v, want none", got)
	}
	if !strings.Contains(out, "nothing to prune") {
		t.Errorf("output = %q, want the nothing-to-prune line", out)
	}
}

// TestPruneRemovesTheImageAMigratedRepositoryLeftBehind: §10's second clause.
// A repository whose job is on a shared image stops building its own, and the
// image its build record still names is removed once the build is older than
// the retention — the registry manifest first, the record second.
func TestPruneRemovesTheImageAMigratedRepositoryLeftBehind(t *testing.T) {
	f := newCloudFixture(t)
	now := time.Now().UTC()
	own := "us-east5-docker.pkg.dev/proj-1234/fugaro-acme-app/web"
	rec := imagecheck.Record{Version: 1, Repo: "acme/app", Workflow: "web", Image: own,
		ImageDigest: "sha256:" + strings.Repeat("cd", 32), BuiltAt: now.AddDate(0, 0, -40)}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	writeBucketFile(t, f, imagecheck.RecordKey(appSlug, "web"), string(data))
	shared := lockedImage(keyA, now.AddDate(0, 0, -40), map[string]string{"acme/app": "web"})
	writeSharedLock(t, f, map[string]imagecheck.LockedImage{keyA: shared})
	reg := pruneRig(t, shared)
	reg.SetManifest("proj-1234/fugaro-acme-app/web", rec.ImageDigest, rec.ImageDigest)

	if _, _, err := execute(t, "image", "prune"); err != nil {
		t.Fatal(err)
	}
	if got := reg.Deleted(); len(got) != 1 || !strings.Contains(got[0], "fugaro-acme-app/web") {
		t.Errorf("the registry deletes = %v, want the repository's own old image %s", got, own)
	}
	if rec := readRecordOf(t, f); rec != nil {
		t.Errorf("the build record is still there: %+v", rec)
	}
}

// TestPruneJSONIsWhatItRemoved: `image prune --json` prints the removal as one
// document and nothing else — the human lines are what it replaces — with the
// installation, the retention the ages were measured against, and a row per
// image that names the lock entry by its key and a repository's own image by
// its build record's object.
func TestPruneJSONIsWhatItRemoved(t *testing.T) {
	f := newCloudFixture(t)
	now := time.Now().UTC()
	pinned := lockedImage(keyA, now.AddDate(0, 0, -400), map[string]string{"acme/app": "web"})
	unused := lockedImage(keyB, now.AddDate(0, 0, -40), nil)
	writeSharedLock(t, f, map[string]imagecheck.LockedImage{keyA: pinned, keyB: unused})
	own := "us-east5-docker.pkg.dev/proj-1234/fugaro-acme-app/web"
	rec := imagecheck.Record{Version: 1, Repo: "acme/app", Workflow: "web", Image: own,
		ImageDigest: "sha256:" + strings.Repeat("cd", 32), BuiltAt: now.AddDate(0, 0, -40)}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	writeBucketFile(t, f, imagecheck.RecordKey(appSlug, "web"), string(data))
	reg := pruneRig(t, pinned, unused)
	reg.SetManifest("proj-1234/fugaro-acme-app/web", rec.ImageDigest, rec.ImageDigest)

	out, _, err := execute(t, "image", "prune", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc imagePruneOut
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("not one JSON document: %v\n%s", err, out)
	}
	if doc.Version != 1 || doc.Project != "aurora" || doc.RetentionDays != 30 {
		t.Errorf("the document's head = %+v, want version 1, the project and images.retention_days", doc)
	}
	if doc.DryRun {
		t.Error("the document says dry_run on a run that removed the images")
	}
	if doc.Count != 2 || len(doc.Images) != 2 {
		t.Fatalf("the document lists %d of %d images, want the two eligible ones:\n%s", len(doc.Images), doc.Count, out)
	}
	rows := map[string]prunedImageRow{}
	for _, r := range doc.Images {
		switch {
		case r.Key != "" && r.Record != "":
			t.Errorf("the row %+v names a lock entry and a record", r)
		case r.Key != "":
			rows[r.Key] = r
		case r.Record != "":
			rows[r.Record] = r
		default:
			t.Errorf("the row %+v names neither a lock entry nor a record", r)
		}
	}
	lock, ok := rows[keyB]
	if !ok {
		t.Fatalf("no row for the lock entry nothing points at: %+v", doc.Images)
	}
	if lock.Image != sharedImageRef(keyB) || lock.Digest != unused.Digest || !lock.Since.Equal(unused.LastUsedAt) {
		t.Errorf("the lock entry's row = %+v, want %s at %s since %s", lock, sharedImageRef(keyB), unused.Digest, unused.LastUsedAt)
	}
	repo, ok := rows[imagecheck.RecordKey(appSlug, "web")]
	if !ok {
		t.Fatalf("no row for the migrated repository's own image: %+v", doc.Images)
	}
	if repo.Image != own || repo.Digest != rec.ImageDigest || !repo.Since.Equal(rec.BuiltAt) {
		t.Errorf("the record's row = %+v, want %s at %s since %s", repo, own, rec.ImageDigest, rec.BuiltAt)
	}
	if _, ok := rows[keyA]; ok {
		t.Error("the document lists the image a job points at")
	}
	if strings.Contains(out, "images removed (") {
		t.Errorf("--json printed the human summary too:\n%s", out)
	}
}

// TestPruneJSONDryRunRemovesNothing: the document is the whole of what --json
// prints, and --dry-run removes nothing whether or not it is asked with it.
func TestPruneJSONDryRunRemovesNothing(t *testing.T) {
	f := newCloudFixture(t)
	now := time.Now().UTC()
	old := lockedImage(keyA, now.AddDate(0, 0, -31), nil)
	fresh := lockedImage(keyB, now.AddDate(0, 0, -29), nil)
	writeSharedLock(t, f, map[string]imagecheck.LockedImage{keyA: old, keyB: fresh})
	reg := pruneRig(t, old, fresh)

	out, _, err := execute(t, "image", "prune", "--json", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	var doc imagePruneOut
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("not one JSON document: %v\n%s", err, out)
	}
	if !doc.DryRun {
		t.Error("the document does not say dry_run on a dry run")
	}
	if doc.Count != 1 || len(doc.Images) != 1 || doc.Images[0].Key != keyA {
		t.Errorf("the document = %+v, want the one entry older than the retention", doc)
	}
	if got := reg.Deleted(); len(got) != 0 {
		t.Errorf("--dry-run deleted %v", got)
	}
	if lock := readLockOf(t, f); len(lock.Images) != 2 {
		t.Errorf("--dry-run left %d entries, want both", len(lock.Images))
	}
	if strings.Contains(out, "nothing was removed") || strings.Contains(out, "to remove (") {
		t.Errorf("--json printed the human dry-run lines too:\n%s", out)
	}
}

// TestPruneJSONWithNoSharedImages: an installation with no lock at all is the
// same document with an empty list, rather than the note the human view
// prints.
func TestPruneJSONWithNoSharedImages(t *testing.T) {
	newCloudFixture(t)

	out, _, err := execute(t, "image", "prune", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc imagePruneOut
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("not one JSON document: %v\n%s", err, out)
	}
	if doc.Version != 1 || doc.Project != "aurora" || doc.Count != 0 || len(doc.Images) != 0 {
		t.Errorf("the document = %+v, want the installation and no images", doc)
	}
	if !strings.Contains(out, `"images": []`) {
		t.Errorf("the empty list is not an empty list:\n%s", out)
	}
	if strings.Contains(out, "nothing to prune") {
		t.Errorf("--json printed the human note too:\n%s", out)
	}
}

// recordBucketOf is the fixture's runs bucket, opened as the record bucket
// the commands read and write it through.
func recordBucketOf(t *testing.T, f *cloudFixture) *blobx.Bucket {
	t.Helper()
	b, err := blobx.Open(t.Context(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

// readLockOf reads the fixture's lock as the command left it.
func readLockOf(t *testing.T, f *cloudFixture) *imagecheck.Lock {
	t.Helper()
	lock, err := imagecheck.ReadLock(t.Context(), recordBucketOf(t, f))
	if err != nil {
		t.Fatal(err)
	}
	if lock == nil {
		t.Fatal("the lock is gone")
	}
	return lock
}

// readRecordOf reads one build record of the fixture, nil when it is gone.
func readRecordOf(t *testing.T, f *cloudFixture) *imagecheck.Record {
	t.Helper()
	rec, err := readStoredBuildRecord(t.Context(), recordBucketOf(t, f), imagecheck.RecordKey(appSlug, "web"))
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

// pruneMirrorRig is a cloud fixture whose published node names the given
// downloads, with the runs bucket holding no copy yet.
func pruneMirrorRig(t *testing.T, dl projectpolicy.ImageDownloads) (*cloudFixture, *gcpfake.RTDB) {
	t.Helper()
	return publishedBlockFixture(t, &projectpolicy.Policy{ImageDownloads: dl})
}

func sum256(data string) string {
	h := sha256.Sum256([]byte(data))
	return hex.EncodeToString(h[:])
}

func sum512(data string) string {
	h := sha512.Sum512([]byte(data))
	return hex.EncodeToString(h[:])
}

func bucketHas(t *testing.T, f *cloudFixture, key string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(f.dir, "runs", filepath.FromSlash(key)))
	return err == nil
}

func mirrorDownload(sha string) []config.Download {
	return []config.Download{{URL: "https://example.com/f.tgz", SHA256: sha}}
}

// TestImagePruneMirrorUnreferenced: a copy no entry names goes, from a
// listing; a named one, a prefix sibling and another prefix stay; --dry-run
// lists and deletes nothing.
func TestImagePruneMirrorUnreferenced(t *testing.T) {
	keep, gone := sum256("keep"), sum256("gone")
	f, _ := pruneMirrorRig(t, projectpolicy.ImageDownloads{"app": mirrorDownload(keep)})
	for k, v := range map[string]string{
		"mirror/sha256/" + keep: "keep", "mirror/sha256/" + gone: "gone",
		"mirror-x/sha256/" + gone: "x", "builds/other.json": "{}",
	} {
		writeBucketFile(t, f, k, v)
	}

	out, _, err := execute(t, "image", "prune", "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc imagePruneOut
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(doc.Mirror) != 1 || doc.Mirror[0].Key != "mirror/sha256/"+gone {
		t.Fatalf("mirror rows = %+v, want only the unnamed copy", doc.Mirror)
	}
	if !bucketHas(t, f, "mirror/sha256/"+gone) {
		t.Fatal("--dry-run deleted a copy")
	}

	if _, _, err := execute(t, "image", "prune"); err != nil {
		t.Fatal(err)
	}
	if bucketHas(t, f, "mirror/sha256/"+gone) {
		t.Error("the unreferenced copy is still there")
	}
	for _, k := range []string{"mirror/sha256/" + keep, "mirror-x/sha256/" + gone, "builds/other.json"} {
		if !bucketHas(t, f, k) {
			t.Errorf("%s was deleted", k)
		}
	}
}

// TestImagePruneMirrorReadsNothingWithoutVerify: without --verify no copy is
// read (an unreadable one is still deleted or kept by its name alone), and a
// named copy with wrong bytes stays.
func TestImagePruneMirrorReadsNothingWithoutVerify(t *testing.T) {
	named, gone := sum256("not these bytes"), sum256("gone")
	f, _ := pruneMirrorRig(t, projectpolicy.ImageDownloads{"app": mirrorDownload(named)})
	writeBucketFile(t, f, "mirror/sha256/"+named, "wrong")
	writeBucketFile(t, f, "mirror/sha256/"+gone, "gone")
	for _, k := range []string{named, gone} {
		p := filepath.Join(f.dir, "runs", "mirror", "sha256", k)
		if err := os.Chmod(p, 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := execute(t, "image", "prune"); err != nil {
		t.Fatal(err)
	}
	if bucketHas(t, f, "mirror/sha256/"+gone) || !bucketHas(t, f, "mirror/sha256/"+named) {
		t.Error("without --verify only the unnamed copy goes, with no read")
	}
}

// TestImagePruneMirrorMismatch: --verify deletes a named copy whose bytes do
// not hash to its name, in either algorithm, and keeps a good one.
func TestImagePruneMirrorMismatch(t *testing.T) {
	good, bad := sum256("good"), sum256("expected")
	good512, bad512 := sum512("good512"), sum512("expected512")
	f, _ := pruneMirrorRig(t, projectpolicy.ImageDownloads{"app": {
		{URL: "https://example.com/a", SHA256: good}, {URL: "https://example.com/b", SHA256: bad},
		{URL: "https://example.com/c", SHA512: good512}, {URL: "https://example.com/d", SHA512: bad512},
	}})
	writeBucketFile(t, f, "mirror/sha256/"+good, "good")
	writeBucketFile(t, f, "mirror/sha256/"+bad, "tampered")
	writeBucketFile(t, f, "mirror/sha512/"+good512, "good512")
	writeBucketFile(t, f, "mirror/sha512/"+bad512, "tampered")

	out, _, err := execute(t, "image", "prune", "--verify", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "nothing was removed") || !strings.Contains(out, bad) || strings.Contains(out, good) || !bucketHas(t, f, "mirror/sha256/"+bad) {
		t.Errorf("--verify --dry-run must list the bad copy only and delete nothing:\n%s", out)
	}
	if _, _, err := execute(t, "image", "prune", "--verify"); err != nil {
		t.Fatal(err)
	}
	if bucketHas(t, f, "mirror/sha256/"+bad) || bucketHas(t, f, "mirror/sha512/"+bad512) {
		t.Error("a mismatching copy is still there")
	}
	if !bucketHas(t, f, "mirror/sha256/"+good) || !bucketHas(t, f, "mirror/sha512/"+good512) {
		t.Error("a matching copy was deleted")
	}
}

// TestImagePruneMirrorKeepsReferenced: every name the node derives is kept,
// including one file shared by two entries and an entry with an unusual name.
func TestImagePruneMirrorKeepsReferenced(t *testing.T) {
	shared, other := sum256("shared"), sum512("other")
	f, _ := pruneMirrorRig(t, projectpolicy.ImageDownloads{
		"app":         mirrorDownload(shared),
		"we ird/ü-é.": mirrorDownload(shared),
		"tools":       {{URL: "https://example.com/o", SHA512: other}},
	})
	writeBucketFile(t, f, "mirror/sha256/"+shared, "shared")
	writeBucketFile(t, f, "mirror/sha512/"+other, "other")
	writeBucketFile(t, f, "mirror/sha512/"+shared, "wrong alg")
	for _, args := range [][]string{{"image", "prune"}, {"image", "prune", "--verify"}} {
		if _, _, err := execute(t, args...); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"mirror/sha256/" + shared, "mirror/sha512/" + other} {
			if !bucketHas(t, f, k) {
				t.Fatalf("%v deleted the referenced %s", args, k)
			}
		}
	}
	if bucketHas(t, f, "mirror/sha512/"+shared) {
		t.Error("a copy under the other algorithm's name is not the referenced one")
	}
}

// TestImagePruneMirrorFailsClosed: whatever stops prune knowing what the node
// names, no copy is deleted, one short line says why, and nothing is asked.
func TestImagePruneMirrorFailsClosed(t *testing.T) {
	gone := sum256("gone")
	cases := map[string]func(t *testing.T, f *cloudFixture, db *gcpfake.RTDB){
		"node unreadable": func(t *testing.T, f *cloudFixture, db *gcpfake.RTDB) {
			db.DenyRead(projectpolicy.PathShared())
		},
		"node unparsable": func(t *testing.T, f *cloudFixture, db *gcpfake.RTDB) {
			db.Set(projectpolicy.PathShared(), "not a node")
		},
		"image_downloads dropped": func(t *testing.T, f *cloudFixture, db *gcpfake.RTDB) {
			db.Set(projectpolicy.PathShared(), map[string]any{
				"version": projectpolicy.Version, "budget": map[string]any{"mode": "observe"},
				"image_downloads": "not a map",
			})
		},
		"listing returns a key outside mirror/": func(t *testing.T, f *cloudFixture, db *gcpfake.RTDB) {
			old := pruneMirrorList
			pruneMirrorList = func(context.Context, *blobx.Bucket) ([]string, error) {
				return []string{"mirror/sha256/" + gone, "builds/lock.json"}, nil
			}
			t.Cleanup(func() { pruneMirrorList = old })
		},
		"a download this release cannot name": func(t *testing.T, f *cloudFixture, db *gcpfake.RTDB) {
			db.Set(projectpolicy.PathShared(), map[string]any{
				"version": projectpolicy.Version, "budget": map[string]any{"mode": "observe"},
				"image_downloads": map[string]any{"app": []any{map[string]any{"url": "https://example.com/f", "blake3": "ab"}}},
			})
		},
		"verify read fails": func(t *testing.T, f *cloudFixture, db *gcpfake.RTDB) {
			named := sum256("named")
			db.Set(projectpolicy.PathShared(), map[string]any{
				"version": projectpolicy.Version, "budget": map[string]any{"mode": "observe"},
				"image_downloads": map[string]any{"app": []any{map[string]any{"url": "https://example.com/f", "sha256": named}}},
			})
			writeBucketFile(t, f, "mirror/sha256/"+named, "named")
			if err := os.Chmod(filepath.Join(f.dir, "runs", "mirror", "sha256", named), 0); err != nil {
				t.Fatal(err)
			}
		},
		"no node": func(t *testing.T, f *cloudFixture, db *gcpfake.RTDB) {
			db.Set(projectpolicy.PathShared(), nil)
		},
		"bucket list error": func(t *testing.T, f *cloudFixture, db *gcpfake.RTDB) {
			old := pruneMirrorList
			pruneMirrorList = func(context.Context, *blobx.Bucket) ([]string, error) { return nil, errors.New("boom") }
			t.Cleanup(func() { pruneMirrorList = old })
		},
	}
	for name, break_ := range cases {
		t.Run(name, func(t *testing.T) {
			f, db := pruneMirrorRig(t, projectpolicy.ImageDownloads{"app": mirrorDownload(sum256("x"))})
			writeBucketFile(t, f, "mirror/sha256/"+gone, "gone")
			break_(t, f, db)
			out, errOut, err := execute(t, "image", "prune", "--verify")
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if !bucketHas(t, f, "mirror/sha256/"+gone) {
				t.Fatal("a copy was deleted without knowing what the node names")
			}
			var notes []string
			for _, l := range strings.Split(errOut, "\n") {
				if strings.HasPrefix(l, "mirror/ not pruned: ") {
					notes = append(notes, l)
				}
			}
			if len(notes) != 1 || len(notes[0]) > 140 {
				t.Errorf("want one short line saying why: %q", errOut)
			}
		})
	}
}

// TestImagePruneMirrorKeepsACopyPublishedDuringThePrune: a download published
// and built after the listing began is in the listing and must be in the node,
// so the node is read after the listing.
func TestImagePruneMirrorKeepsACopyPublishedDuringThePrune(t *testing.T) {
	late := sum256("late")
	f, db := pruneMirrorRig(t, nil)
	writeBucketFile(t, f, "mirror/sha256/"+late, "late")
	old := pruneMirrorList
	pruneMirrorList = func(ctx context.Context, b *blobx.Bucket) ([]string, error) {
		keys, err := old(ctx, b)
		db.Set(projectpolicy.PathShared(), map[string]any{
			"version": projectpolicy.Version, "budget": map[string]any{"mode": "observe"},
			"image_downloads": map[string]any{"app": []any{map[string]any{"url": "https://example.com/f", "sha256": late}}},
		})
		return keys, err
	}
	t.Cleanup(func() { pruneMirrorList = old })
	if _, _, err := execute(t, "image", "prune"); err != nil {
		t.Fatal(err)
	}
	if !bucketHas(t, f, "mirror/sha256/"+late) {
		t.Error("a copy published after the node was read was deleted")
	}
}

// TestImagePruneMirrorKeepsAnotherAlgorithm: a copy under an algorithm this
// release does not know is not this release's to delete.
func TestImagePruneMirrorKeepsAnotherAlgorithm(t *testing.T) {
	f, _ := pruneMirrorRig(t, nil)
	writeBucketFile(t, f, "mirror/blake3/abc", "x")
	if _, _, err := execute(t, "image", "prune"); err != nil {
		t.Fatal(err)
	}
	if !bucketHas(t, f, "mirror/blake3/abc") {
		t.Error("an unknown algorithm's copy was deleted")
	}
}
