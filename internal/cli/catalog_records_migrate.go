package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
)

// migrateCatalogRecords moves every catalog entry's build record from the
// per-repository key a release behind wrote (gcp.CatalogLegacyRecordKey) to
// the project-wide key this release reads and writes (gcp.CatalogRecordKey),
// and returns how many it moved (D3812).
//
// `fugaro update` runs it before the images stage reads any record, so a
// record the release behind left under a repository's slug is at the
// project's key by the time the stage judges the entry: an installation
// reaches this release with `update` alone (the HARD RULE).
//
// It copies and never deletes. A run in flight under the release behind still
// holds the old key — its build writes there and its lease reads there — and
// a migration that removed it would take the record out from under that run
// (docs/design/update-in-flight.md). The old key stays readable for one
// release; CatalogRecordReadKeys is the fallback that reads it until then.
//
// An entry whose record is already at the project's key keeps the newer of
// the two: a run in flight may have written the old key after an earlier
// migration copied it, and the newer record is the one the stage must judge.
// built_at is what newer means, the field a record carries its own build time
// in. The step is idempotent — a second run over records it already moved
// finds the project's key current and writes nothing.
//
// repos are the repositories the installation builds the catalog's entries
// in, each with the entries assigned to it (infra.CatalogRepos): the slug of
// a legacy key is a repository's, and only a repository this installation
// builds an entry in can have written that entry's record. cat is the
// effective catalog, so an entry the catalog no longer names is left where it
// is rather than migrated.
func migrateCatalogRecords(ctx context.Context, b *blobx.Bucket, cat *config.Catalog, repos []infra.CatalogCheckRepoSpec) (int, error) {
	if b == nil || cat == nil {
		return 0, nil
	}
	slugsFor := map[string][]string{}
	for _, rs := range repos {
		if rs.Slug == "" {
			continue
		}
		for _, name := range rs.Entries {
			slugsFor[name] = append(slugsFor[name], rs.Slug)
		}
	}
	moved := 0
	for _, e := range cat.Entries {
		for _, slug := range slugsFor[e.Name] {
			ok, err := migrateCatalogRecord(ctx, b, slug, e.Name)
			if err != nil {
				return moved, err
			}
			if ok {
				moved++
			}
		}
	}
	return moved, nil
}

// migrateCatalogRecord moves one entry's record from slug's legacy key to the
// project's key, and reports whether it wrote. It writes only when the legacy
// key holds a record and that record is newer than the one the project's key
// already holds, or the project's key holds none.
func migrateCatalogRecord(ctx context.Context, b *blobx.Bucket, slug, entry string) (bool, error) {
	legacyKey, err := gcp.CatalogLegacyRecordKey(slug, entry)
	if err != nil {
		// A slug or entry no key can spell: there is nothing under it to move.
		return false, nil
	}
	data, _, err := b.Read(ctx, legacyKey)
	if errors.Is(err, blobx.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("reading %s: %w", legacyKey, err)
	}
	newKey, err := gcp.CatalogRecordKey(entry)
	if err != nil {
		return false, nil
	}
	cur, _, err := b.Read(ctx, newKey)
	switch {
	case err == nil:
		if !catalogRecordIsNewer(data, cur) {
			return false, nil
		}
	case errors.Is(err, blobx.ErrNotExist):
		// The project's key holds none: the legacy record moves.
	default:
		return false, fmt.Errorf("reading %s: %w", newKey, err)
	}
	if err := b.Put(ctx, newKey, data, "application/json"); err != nil {
		return false, fmt.Errorf("writing %s: %w", newKey, err)
	}
	return true, nil
}

// catalogRecordIsNewer reports whether legacy describes a newer build than
// cur: its built_at is later. A record either side cannot parse is not newer —
// the migration keeps the record it cannot compare rather than overwriting
// one record with another it cannot order, and the stage reports the
// unreadable record itself.
func catalogRecordIsNewer(legacy, cur []byte) bool {
	l, err := imagecheck.ParseCatalogRecordState(legacy)
	if err != nil {
		return false
	}
	c, err := imagecheck.ParseCatalogRecordState(cur)
	if err != nil {
		return false
	}
	return l.BuiltAt.After(c.BuiltAt)
}
