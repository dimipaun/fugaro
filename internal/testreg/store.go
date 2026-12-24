package testreg

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"unicode"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// The registry and a pending file are written by runs, and so by their agents:
// every read is capped, and every list the registry keeps is bounded.
const (
	maxRegistryBytes = 64 << 20
	maxPendingBytes  = 16 << 20
	// maxFoldBatch is how many pending files one write takes in. It stays well
	// under maxFolded, so a file that outlives its delete is still remembered.
	maxFoldBatch = 200
	maxFolded    = 1000
	maxIngested  = 1000
	// maxSelected caps the paths held across every PR.
	maxSelected = 100_000
	// maxChanged caps the changed paths held across every LastFailure: each
	// failed file of a run holds the run's whole list.
	maxChanged   = 200_000
	maxDurations = 10
	// maxGone caps the entries, and the directories, that a checkout lacks. Some
	// are kept: a file of another branch is missing from this one.
	maxGone      = 5000
	foldAttempts = 10
)

// BucketStore is the Store in the runs bucket (D5002, D5008).
type BucketStore struct {
	Bucket *blobx.Bucket
	// Slug is the repository's prefix in the bucket.
	Slug string
}

var _ Store = BucketStore{}

// The leading underscore keeps _tests/ apart from every workflow's cache.
func (s BucketStore) prefix() string {
	return identitywire.StorageCacheRoot + s.Slug + "/_tests/"
}

func (s BucketStore) registryKey() string { return s.prefix() + "registry.json" }

func (s BucketStore) pendingPrefix() string { return s.prefix() + "pending/" }

// Load returns the registry, empty when there is none.
func (s BucketStore) Load(ctx context.Context) (Registry, error) {
	reg, _, _, err := s.load(ctx)
	return reg, err
}

// load also returns what a conditional replace needs; data is nil when there is
// no registry yet.
func (s BucketStore) load(ctx context.Context) (Registry, []byte, int64, error) {
	var reg Registry
	key := s.registryKey()
	data, gen, err := s.read(ctx, key, maxRegistryBytes)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
		return reg, nil, 0, nil
	case err != nil:
		return reg, nil, 0, fmt.Errorf("reading the test registry: %w", err)
	}
	if err := json.Unmarshal(data, &reg); err != nil {
		return Registry{}, nil, 0, fmt.Errorf("reading the test registry: %s: %w", key, err)
	}
	return reg, data, gen, nil
}

// read is ReadMaxStrict, with ErrNotExist for a missing object GCS answers 403
// for: a run's downscoped token cannot list the bucket, so only a listing
// without the object says it is missing.
func (s BucketStore) read(ctx context.Context, key string, limit int) ([]byte, int64, error) {
	data, gen, err := s.Bucket.ReadMaxStrict(ctx, key, limit)
	if !errors.Is(err, blobx.ErrForbidden) {
		return data, gen, err
	}
	keys, lerr := s.list(ctx, key)
	if lerr == nil && !slices.Contains(keys, key) {
		return nil, 0, fmt.Errorf("%s: %w", key, blobx.ErrNotExist)
	}
	return nil, 0, errors.Join(err, lerr)
}

func (s BucketStore) list(ctx context.Context, prefix string) ([]string, error) {
	var keys []string
	it := s.Bucket.List(&blob.ListOptions{Prefix: prefix})
	for {
		obj, err := it.Next(ctx)
		if errors.Is(err, io.EOF) {
			return keys, nil
		}
		if err != nil {
			return nil, fmt.Errorf("listing %s: %w", prefix, err)
		}
		keys = append(keys, obj.Key)
	}
}

// Record writes the run's tests.json and its pending copy.
func (s BucketStore) Record(ctx context.Context, res RunResult) error {
	if res.Run == "" || strings.Contains(res.Run, "/") {
		return fmt.Errorf("recording test results: %q is not a run ID", res.Run)
	}
	data, err := json.Marshal(res)
	if err != nil {
		return fmt.Errorf("recording test results: %w", err)
	}
	for _, key := range []string{"runs/" + s.Slug + "/" + res.Run + "/tests.json", s.pendingPrefix() + res.Run + ".json"} {
		if err := s.Bucket.Put(ctx, key, data, "application/json"); err != nil {
			return fmt.Errorf("writing %s: %w", key, err)
		}
	}
	return nil
}

// pending is a pending file a written registry includes, so it may be deleted.
type pending struct {
	key  string
	gen  int64
	prev []byte
}

// Fold merges the pending files into the registry, applies edit, writes it and
// deletes the files that write included.
//
// An error beside a non-empty registry means it was written, and a pending file
// was skipped or not deleted.
func (s BucketStore) Fold(ctx context.Context, edit func(*Registry)) (Registry, error) {
	var err error
	for range foldAttempts {
		// The registry is read before the pending files: a fold that deletes one
		// of them has written since, so this write conflicts.
		reg, prev, gen, lerr := s.load(ctx)
		if lerr != nil {
			return Registry{}, lerr
		}
		done, skipped, lerr := s.merge(ctx, &reg)
		if lerr != nil {
			return Registry{}, lerr
		}
		if edit != nil {
			edit(&reg)
		}
		trim(&reg)
		data, merr := json.Marshal(reg)
		if merr != nil {
			return Registry{}, fmt.Errorf("writing the test registry: %w", merr)
		}
		if len(data) > maxRegistryBytes {
			return Registry{}, fmt.Errorf("writing the test registry: %d bytes is over the cap of %d", len(data), maxRegistryBytes)
		}
		if prev == nil {
			_, err = s.Bucket.Create(ctx, s.registryKey(), data, "application/json")
		} else {
			_, err = s.Bucket.ReplaceIf(ctx, s.registryKey(), data, gen, prev)
		}
		if errors.Is(err, blobx.ErrExists) || errors.Is(err, blobx.ErrConflict) {
			continue
		}
		if err != nil {
			return Registry{}, fmt.Errorf("writing the test registry: %w", err)
		}
		for _, p := range done {
			// A conflict is a run that recorded again; a later fold drops it.
			if derr := s.Bucket.DeleteIf(ctx, p.key, p.gen, p.prev); derr != nil && !errors.Is(derr, blobx.ErrConflict) {
				skipped = append(skipped, fmt.Errorf("deleting %s: %w", safetext.OneLine(p.key), derr))
			}
		}
		return reg, errors.Join(skipped...)
	}
	return Registry{}, fmt.Errorf("writing the test registry: %d attempts lost to other runs: %w", foldAttempts, err)
}

// merge counts the pending files reg has not counted, and returns those reg now
// includes. A file it cannot read stays where it is.
func (s BucketStore) merge(ctx context.Context, reg *Registry) (done []pending, skipped []error, err error) {
	// Run IDs start with their time, so the listing's order is oldest first.
	keys, err := s.list(ctx, s.pendingPrefix())
	if err != nil {
		return nil, nil, err
	}
	folded := map[string]bool{}
	for _, run := range reg.Folded {
		folded[run] = true
	}
	batch := 0
	for _, key := range keys {
		run := strings.TrimSuffix(strings.TrimPrefix(key, s.pendingPrefix()), ".json")
		if !folded[run] && batch == maxFoldBatch {
			continue
		}
		data, gen, err := s.Bucket.ReadMaxStrict(ctx, key, maxPendingBytes)
		if errors.Is(err, blobx.ErrNotExist) {
			continue
		}
		var res RunResult
		if err == nil && !folded[run] {
			err = json.Unmarshal(data, &res)
		}
		if err != nil {
			skipped = append(skipped, fmt.Errorf("skipping %s: %w", safetext.OneLine(key), err))
			continue
		}
		p := pending{key: key, gen: gen}
		if gen == 0 {
			p.prev = data // a driver without generations compares contents
		}
		done = append(done, p)
		if folded[run] {
			continue
		}
		batch++
		add(reg, res)
		reg.Folded = append(reg.Folded, run)
	}
	return done, skipped, nil
}

// add counts one run's results.
func add(reg *Registry, res RunResult) {
	if reg.Files == nil {
		reg.Files = map[string]Entry{}
	}
	for _, f := range res.Files {
		if f.Path == "" || len(f.Path) > maxPath || strings.ContainsFunc(f.Path, unicode.IsControl) {
			continue
		}
		e := reg.Files[f.Path]
		e.Runs++
		if f.Flaky {
			e.Flaky++
		}
		e.FlakyMarks = last(append(e.FlakyMarks, f.Flaky), FlakyWindow)
		if f.Seconds > 0 {
			e.Durations = last(append(e.Durations, f.Seconds), maxDurations)
		}
		if f.Failed {
			e.Failures++
			if e.LastFailure == nil || !res.At.Before(e.LastFailure.At) {
				e.LastFailure = &Failure{At: res.At, Changed: res.Changed}
			}
		}
		reg.Files[f.Path] = e
	}
	if res.PR <= 0 || res.Selection == nil {
		return
	}
	paths := slices.Clone(reg.Selected[res.PR])
	for _, p := range slices.Concat(res.Selection.Loop, res.Selection.End) {
		paths = append(paths, p.Path)
	}
	if len(paths) == 0 {
		return
	}
	slices.Sort(paths)
	if reg.Selected == nil {
		reg.Selected = map[int][]string{}
	}
	reg.Selected[res.PR] = slices.Compact(paths)
}

// Prune drops the entries of deleted files past maxGone, those with the fewest
// runs first. root is the checkout. It belongs in a Fold's edit.
func Prune(reg *Registry, root string) {
	if len(reg.Files) > maxGone {
		var gone []string
		for file := range reg.Files {
			if !plain(root, file, fs.FileMode.IsRegular) {
				gone = append(gone, file)
			}
		}
		slices.SortFunc(gone, func(a, b string) int {
			return cmp.Or(cmp.Compare(reg.Files[a].Runs, reg.Files[b].Runs), cmp.Compare(a, b))
		})
		for _, file := range gone[:max(0, len(gone)-maxGone)] {
			delete(reg.Files, file)
		}
	}
	if len(reg.Dirs) > maxGone {
		maps.DeleteFunc(reg.Dirs, func(dir string, _ Summary) bool {
			return dir != "." && !plain(root, dir, fs.FileMode.IsDir)
		})
	}
}

// trim bounds the lists that otherwise grow with every run.
func trim(reg *Registry) {
	trimChanged(reg)
	reg.Folded = last(reg.Folded, maxFolded)
	slices.Sort(reg.Ingested)
	reg.Ingested = last(reg.Ingested, maxIngested)
	total := 0
	for _, paths := range reg.Selected {
		total += len(paths)
	}
	// The lowest PR numbers go first: the oldest ones.
	for _, pr := range slices.Sorted(maps.Keys(reg.Selected)) {
		if total <= maxSelected {
			break
		}
		total -= len(reg.Selected[pr])
		delete(reg.Selected, pr)
	}
}

// trimChanged keeps the newest failures' Changed lists, up to maxChanged paths.
// A failure that loses its list keeps its time.
func trimChanged(reg *Registry) {
	var failed []string
	for path, e := range reg.Files {
		if e.LastFailure != nil {
			failed = append(failed, path)
		}
	}
	slices.SortFunc(failed, func(a, b string) int {
		return cmp.Or(reg.Files[b].LastFailure.At.Compare(reg.Files[a].LastFailure.At), cmp.Compare(a, b))
	})
	total := 0
	for _, path := range failed {
		f := reg.Files[path].LastFailure
		if total += len(f.Changed); total > maxChanged {
			f.Changed = nil
		}
	}
}

func last[T any](s []T, n int) []T { return s[max(0, len(s)-n):] }
