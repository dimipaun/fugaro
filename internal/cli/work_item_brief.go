package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"cloud.google.com/go/storage"
	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// A work item's brief as a filer wrote it (#7546). One within
// orchestrator.MaxBriefRunes is the item's own; a longer one is an object of
// the runs bucket named by its SHA-256, and the item carries the hash and a
// summary. The hash is part of what a person approves.

// errBriefGone is a stored brief that is missing or is not the approved text:
// reading it again changes nothing.
var errBriefGone = errors.New("the stored brief is missing or is not the approved text")

// errBriefSummary is an item whose summary was written for another text.
var errBriefSummary = errors.New("the item's summary is not the start of its stored brief")

// itemBrief is what an item carries for one text. long is the text to store,
// "" where the item holds it whole.
type itemBrief struct {
	brief, sha256, long string
}

// newItemBrief cleans text as the state and the launch do, so that what is
// hashed is what a person reads and what the run is given.
func newItemBrief(text string) itemBrief {
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
	text = strings.TrimSpace(safetext.MultiLine(text))
	if utf8.RuneCountInString(text) <= orchestrator.MaxBriefRunes {
		return itemBrief{brief: text}
	}
	return itemBrief{
		// Cleaned again, as the state does: the cut may fall inside an emoji.
		brief: strings.TrimSpace(safetext.MultiLine(safetext.Clip(text, orchestrator.BriefSummaryRunes))), sha256: briefSHA256(text), long: text,
	}
}

func briefSHA256(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func briefObject(sum string) string { return gcp.BriefsBucketPrefix + "/" + sum }

// readBriefFile reads the brief a filer named.
func readBriefFile(path string) (itemBrief, error) {
	f, err := os.Open(path)
	if err != nil {
		return itemBrief{}, userErr("reading the brief %s: %v", safetext.Field(path), err)
	}
	defer f.Close()
	data, err := readAllLimited(f, maxBriefFileBytes, fmt.Sprintf("the brief %s", safetext.Field(path)))
	if err != nil {
		return itemBrief{}, err
	}
	b := newItemBrief(string(data))
	if b.brief == "" {
		return itemBrief{}, userErr("the brief %s is empty", safetext.Field(path))
	}
	if len(b.long) > orchestrator.MaxStoredBriefBytes {
		return itemBrief{}, userErr("the brief %s is over %d KB: shorten it", safetext.Field(path), orchestrator.MaxStoredBriefBytes>>10)
	}
	return b, nil
}

// storeBriefs writes the long ones of briefs. It overwrites: the name is the
// text's hash, and a fresh object is one the daily sweep leaves alone.
func storeBriefs(ctx context.Context, b *blobx.Bucket, briefs []itemBrief) error {
	for _, it := range briefs {
		if it.long == "" {
			continue
		}
		err := b.Put(ctx, briefObject(it.sha256), []byte(it.long), "text/markdown; charset=utf-8")
		if errors.Is(err, blobx.ErrForbidden) || errors.Is(err, fs.ErrPermission) {
			return userErr("nothing was written: you cannot store a brief over %d characters yet: an operator runs `fugaro update`", orchestrator.MaxBriefRunes)
		}
		if err != nil {
			return remote(fmt.Errorf("storing the brief: %w", err))
		}
	}
	return nil
}

// readBrief is the stored text sum names, or errBriefGone. Any other error is
// one a later read may clear.
func readBrief(ctx context.Context, b *blobx.Bucket, sum string) (string, error) {
	data, _, err := b.ReadMaxStrict(ctx, briefObject(sum), orchestrator.MaxStoredBriefBytes)
	switch {
	case errors.Is(err, blobx.ErrNotExist), errors.Is(err, blobx.ErrTooLarge):
		return "", errBriefGone
	case err != nil:
		return "", fmt.Errorf("reading the stored brief: %w", err)
	case briefSHA256(string(data)) != sum:
		return "", errBriefGone
	}
	return string(data), nil
}

// patchBriefFiles replaces each `brief_file` of a patch document's items with
// what the item carries for that file, so a path never reaches the state. A
// document without one is returned as it is. dir is what a path is relative to.
func patchBriefFiles(raw []byte, dir string) ([]byte, []itemBrief, error) {
	var doc map[string]json.RawMessage
	var ops []map[string]json.RawMessage
	// A document of another shape is the strict decoder's to refuse.
	if json.Unmarshal(raw, &doc) != nil || json.Unmarshal(doc["ops"], &ops) != nil {
		return raw, nil, nil
	}
	var briefs []itemBrief
	for _, op := range ops {
		var item map[string]json.RawMessage
		if json.Unmarshal(op["work_item"], &item) != nil || item["brief_file"] == nil {
			continue
		}
		var path string
		if err := json.Unmarshal(item["brief_file"], &path); err != nil || path == "" {
			return nil, nil, userErr("nothing was written: brief_file is a file's path")
		}
		if item["brief"] != nil || item["brief_sha256"] != nil {
			return nil, nil, userErr("nothing was written: an item takes brief or brief_file, not both")
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		b, err := readBriefFile(path)
		if err != nil {
			return nil, nil, err
		}
		briefs = append(briefs, b)
		delete(item, "brief_file")
		item["brief"] = rawJSON(b.brief)
		if b.sha256 != "" {
			item["brief_sha256"] = rawJSON(b.sha256)
		}
		op["work_item"] = rawJSON(item)
	}
	if len(briefs) == 0 {
		return raw, nil, nil
	}
	doc["ops"] = rawJSON(ops)
	return rawJSON(doc), briefs, nil
}

// rawJSON is v as JSON; the strings and raw values above always marshal.
func rawJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

// briefSweepEvery is how often a project's stored briefs are swept, and
// briefKeep how old one no item names has to be before it goes.
const (
	briefSweepEvery = 24 * time.Hour
	briefKeep       = 7 * 24 * time.Hour
)

// sweepBriefs deletes the stored briefs no item of any node names and older
// than briefKeep, and reports how many. A node it cannot read deletes nothing.
//
// The order is what makes it safe beside a filer: the objects are listed before
// the nodes are read, and only a listed generation is deleted, so a brief filed
// again meanwhile, which rewrites the object before its item, stays.
func sweepBriefs(ctx context.Context, b *blobx.Bucket, db orchestrator.ShardDB, project string, now time.Time) (int, error) {
	old := map[string]int64{} // by hash, the generation listed
	it := b.List(&blob.ListOptions{Prefix: gcp.BriefsBucketPrefix + "/"})
	for {
		obj, err := it.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("listing the stored briefs: %w", err)
		}
		if now.Sub(obj.ModTime) < briefKeep {
			continue
		}
		var attrs storage.ObjectAttrs
		obj.As(&attrs)
		old[strings.TrimPrefix(obj.Key, gcp.BriefsBucketPrefix+"/")] = attrs.Generation
	}
	if len(old) == 0 {
		return 0, nil
	}
	ids, err := orchestrator.NodeIDs(ctx, db)
	if err != nil {
		return 0, err
	}
	if !slices.Contains(ids, project) {
		ids = append(ids, project)
	}
	for _, id := range ids {
		states, err := orchestrator.ReadShards(ctx, db, id, orchestrator.RoleOrchestrator)
		if err != nil {
			return 0, err
		}
		for _, s := range states {
			for _, w := range s.WorkItems {
				delete(old, w.BriefSHA256)
			}
		}
	}
	n := 0
	for sum, gen := range old {
		var prev []byte
		if gen == 0 { // a bucket with no generations is matched by its bytes
			if prev, _, err = b.Read(ctx, briefObject(sum)); err != nil {
				return n, err
			}
		}
		if err := b.DeleteIf(ctx, briefObject(sum), gen, prev); errors.Is(err, blobx.ErrConflict) {
			continue
		} else if err != nil {
			return n, fmt.Errorf("deleting a stored brief: %w", err)
		}
		n++
	}
	return n, nil
}

// briefSweptObject holds when the project's briefs were last swept, by any
// daemon. It is no brief's hash, and a sweep that deletes it costs one more.
const briefSweptObject = gcp.BriefsBucketPrefix + "/swept"

// sweepBriefsDaily sweeps unless somebody did in the last day. The stamp goes
// first, so a sweep that fails is tomorrow's to try again.
func sweepBriefsDaily(ctx context.Context, b *blobx.Bucket, db orchestrator.ShardDB, project string, now time.Time) error {
	raw, _, err := b.ReadMax(ctx, briefSweptObject, 64)
	if err != nil && !errors.Is(err, blobx.ErrNotExist) {
		return fmt.Errorf("reading when they last were: %w", err)
	}
	if last, err := time.Parse(time.RFC3339, string(raw)); err == nil && now.Sub(last) < briefSweepEvery {
		return nil
	}
	if err := b.Put(ctx, briefSweptObject, []byte(now.UTC().Format(time.RFC3339)), "text/plain"); err != nil {
		return fmt.Errorf("recording the cleanup: %w", err)
	}
	_, err = sweepBriefs(ctx, b, db, project, now)
	return err
}

// sweepBriefs asks for the day's sweep, once a day in one process.
func (d *orchestratorDaemon) sweepBriefs(ctx context.Context) {
	now, ok := d.db.ServerNow()
	if !ok || d.env == nil || ctx.Err() != nil || now.Sub(d.briefsSwept) < briefSweepEvery {
		return
	}
	d.briefsSwept = now
	if err := sweepBriefsDaily(ctx, d.env.bucket, d.db, d.lc.Name, now); err != nil {
		fmt.Fprintf(d.warn, "orchestrator %s: the stored briefs were not cleaned up: %s\n", safetext.Field(d.id), safetext.OneLine(err.Error()))
	}
}

// sweepBriefs is the hosted tick's, for a project no laptop's daemon works, once
// a day in one process too.
func (s *residentOrchestrator) sweepBriefs(ctx context.Context) {
	now, ok := s.db.ServerNow()
	if !ok || s.open == nil {
		return
	}
	last := s.briefsSwept.Load()
	if now.Sub(time.Unix(last, 0)) < briefSweepEvery || !s.briefsSwept.CompareAndSwap(last, now.Unix()) {
		return
	}
	env, err := s.open(ctx)
	if err == nil {
		defer env.Close()
		err = sweepBriefsDaily(ctx, env.bucket, s.db, s.id, now)
	}
	if err != nil {
		s.log.Warn("the stored briefs were not cleaned up",
			"process", orchestratorProcessName, "orchestrator", s.id, "error", oneLine(err.Error()))
	}
}
