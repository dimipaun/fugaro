package infra

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	storage "google.golang.org/api/storage/v1"
)

// maxFingerprintObject is as much of a fingerprint object as this build
// reads. A fingerprint is a hash and one root's outputs — a few kilobytes of
// JSON — so an object of this size is not one this program wrote, and reading
// an object of unbounded size into memory to parse it is a way for a bucket's
// contents to decide this program's memory.
const maxFingerprintObject = 1 << 20

// GCSFingerprintStore is the FingerprintStore backed by the state bucket:
// each root's fingerprint is one object beside that root's state, written and
// read with Google's Storage API and never through Terraform, so nothing
// about it is planned.
//
// The state bucket is the one place in the cloud only operators may write
// (google_storage_bucket_iam_member.state, F31): a job, a build or the
// catalog check can write parts of the runs bucket, but not this, so nothing
// a run's own agent holds can plant a fingerprint that makes an update skip
// the root it should have planned.
type GCSFingerprintStore struct {
	storage *storage.Service
	bucket  string
}

// NewFingerprintStore returns the store of bucket's fingerprints.
func NewFingerprintStore(s *storage.Service, bucket string) *GCSFingerprintStore {
	return &GCSFingerprintStore{storage: s, bucket: bucket}
}

var _ FingerprintStore = (*GCSFingerprintStore)(nil)

// RootFingerprintExists is whether root ever converged: its fingerprint object
// is there, whatever the state has done since.
func RootFingerprintExists(ctx context.Context, c *Clients, bucket, root string) (bool, error) {
	_, err := c.Storage.Objects.Get(bucket, fingerprintObject(root)).Context(ctx).Do()
	switch {
	case notFound(err):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("reading gs://%s/%s: %w", bucket, fingerprintObject(root), err)
	}
	return true, nil
}

// Read reads a root's fingerprint. The time is the fingerprint object's own
// Updated, which is the server's clock and not this machine's. The bool is
// false when there is no usable fingerprint: none was ever written, or the
// root's state has moved since it was (F35 — an apply by any other command or
// machine voids it), or the state object is gone. Only GCS's own 404 for the
// object is read as absence; every other failure, a 403 included, is the
// error, and no caller may read one as "no fingerprint" (Global Constraint 3):
// planning a root that did not need it is cheap, skipping one that did is not.
func (s *GCSFingerprintStore) Read(ctx context.Context, root string) (Fingerprint, time.Time, bool, error) {
	if err := checkRoot(root); err != nil {
		return Fingerprint{}, time.Time{}, false, err
	}
	name := fingerprintObject(root)
	meta, err := s.storage.Objects.Get(s.bucket, name).Context(ctx).Do()
	switch {
	case notFound(err):
		return Fingerprint{}, time.Time{}, false, nil
	case err != nil:
		return Fingerprint{}, time.Time{}, false, fmt.Errorf("reading gs://%s/%s: %w", s.bucket, name, err)
	}
	data, err := s.download(ctx, name)
	if err != nil {
		return Fingerprint{}, time.Time{}, false, err
	}
	var doc fingerprintDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return Fingerprint{}, time.Time{}, false, fmt.Errorf("gs://%s/%s: %w", s.bucket, name, err)
	}
	updated, err := time.Parse(time.RFC3339, meta.Updated)
	if err != nil {
		return Fingerprint{}, time.Time{}, false, fmt.Errorf("gs://%s/%s: its Updated %q is not a time: %w", s.bucket, name, meta.Updated, err)
	}
	gen, found, err := s.stateGeneration(ctx, root)
	if err != nil {
		return Fingerprint{}, time.Time{}, false, err
	}
	if !found || gen != doc.StateGeneration {
		// The state moved, or is gone: the fingerprint no longer describes
		// the root it was written for.
		return Fingerprint{}, updated, false, nil
	}
	return doc.Fingerprint, updated, true, nil
}

// Write writes a root's fingerprint, replacing any earlier one, and names the
// generation of the root's state object as it stands now. The write carries
// the fingerprint object's own generation as its precondition — 0 when there
// is none — so two writers cannot both replace one unseen. A root with no
// state object has nothing to tie a fingerprint to and is refused: a
// fingerprint names a generation, and there is none.
func (s *GCSFingerprintStore) Write(ctx context.Context, fp Fingerprint) error {
	if err := checkRoot(fp.Root); err != nil {
		return err
	}
	stateGen, found, err := s.stateGeneration(ctx, fp.Root)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("gs://%s/%s: the root has no state object, so a fingerprint has no generation to name", s.bucket, fingerprintObject(fp.Root))
	}
	name := fingerprintObject(fp.Root)
	current, err := s.storage.Objects.Get(s.bucket, name).Context(ctx).Do()
	var gen int64
	switch {
	case notFound(err):
	case err != nil:
		return fmt.Errorf("reading gs://%s/%s: %w", s.bucket, name, err)
	default:
		gen = current.Generation
	}
	body, err := json.Marshal(fingerprintDocument{Fingerprint: fp, StateGeneration: stateGen})
	if err != nil {
		return fmt.Errorf("encoding the fingerprint: %w", err)
	}
	_, err = s.storage.Objects.Insert(s.bucket, &storage.Object{Name: name, ContentType: "application/json"}).
		IfGenerationMatch(gen).Media(bytes.NewReader(body)).Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("writing gs://%s/%s: %w", s.bucket, name, err)
	}
	return nil
}

// stateGeneration reads the generation of a root's state object: one metadata
// read, never the state itself. A missing object is (0, false, nil).
func (s *GCSFingerprintStore) stateGeneration(ctx context.Context, root string) (int64, bool, error) {
	name := fingerprintStateObject(root)
	o, err := s.storage.Objects.Get(s.bucket, name).Context(ctx).Do()
	switch {
	case notFound(err):
		return 0, false, nil
	case err != nil:
		return 0, false, fmt.Errorf("reading gs://%s/%s: %w", s.bucket, name, err)
	}
	return o.Generation, true, nil
}

// download reads an object's contents, bounded.
func (s *GCSFingerprintStore) download(ctx context.Context, name string) ([]byte, error) {
	resp, err := s.storage.Objects.Get(s.bucket, name).Download()
	if err != nil {
		return nil, fmt.Errorf("reading gs://%s/%s: %w", s.bucket, name, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxFingerprintObject+1))
	if err != nil {
		return nil, fmt.Errorf("reading gs://%s/%s: %w", s.bucket, name, err)
	}
	if len(data) > maxFingerprintObject {
		return nil, fmt.Errorf("gs://%s/%s is larger than %d bytes, which is not a fingerprint this program writes", s.bucket, name, maxFingerprintObject)
	}
	return data, nil
}
