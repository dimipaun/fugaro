package runstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/blobx"
)

// ResumeIndexVersion is the format version of one resume index entry. It is
// written on every entry and it is the only version this reader reads: an
// entry of another version is treated as absent rather than read as this one,
// because a field never changes meaning and a version this reader does not
// know is a shape it cannot vouch for.
//
// Treating an entry of another version as absent is the safe direction, and it
// is the direction the daemon reads an absent entry in: it asks the
// credentials service for the resume, and the service's once-only grant
// refuses the ask of a pause that is already resumed (contract-pause,
// "Once") — so the pause is never resumed twice.
const ResumeIndexVersion = 1

// ResumeIndexDir is the object-name segment the resume index lives under, a
// sibling of a repository's run prefixes and never a run of its own:
// runs/<slug>/resume-index/<paused-run-id>.json. It sits under the job
// account's existing runs/<slug>/ grant, so it needs no IAM change.
const ResumeIndexDir = "resume-index"

// ResumeIndexEntry is one pause's entry in the resume index: a small object
// naming the run that continues the paused run, so a tick finds the resumer of
// every due pause in one read of that pause's own name, without listing the
// repository. It is written before the resume is asked for, and every attempt is
// of the run it names: an entry says which run, never that it started.
//
// One object per paused run and not one per resume: a resume is granted once
// (contract-pause, "Resuming"), so a pause has at most one resumer and a
// second write is a no-op (PutResumeIndex is create-if-absent). The object is
// keyed by the paused run so that the reader needs no listing at all: the
// paused run's id is what the node gives it, and that is the whole path.
//
// It is a hint and never a source of a decision. It sits where the job account
// of the repository can write (SECURITY.md, bucket-iam §2.1), so a reader
// checks the resumer it names against that run's own task — the record that
// already answers this question (task.Spec.Resumes) — and a launcher takes a run
// ID from it and nothing else. A forged entry can hold up its repository's own
// resume, never start a task the job wrote. An erased entry leaves the pause to
// be resumed, which the service's once-only grant refuses to any other run.
type ResumeIndexEntry struct {
	// Version is ResumeIndexVersion on every entry this tree writes. A reader
	// treats any other value as an absent entry rather than read it as this
	// shape.
	Version int `json:"version"`
	// Slug is the repository slug, which is the directory the entry sits
	// under. A reader skips an entry that names another slug.
	Slug string `json:"slug"`
	// PausedRun is the run that suspended itself, which is also the object's
	// name: the write is one object per paused run, and a reader skips an
	// entry that names another.
	PausedRun string `json:"paused_run"`
	// Resumer is the run that continues the paused run, started or not: the run
	// whose task names PausedRun under `resumes`.
	Resumer string `json:"resumer"`
	// At is when the entry was written, in UTC, from the writer's own clock.
	// It orders nothing and decides nothing.
	At time.Time `json:"at"`
}

// ResumeIndexPath is the object name of one pause's index entry. Every segment
// is validated, and a value that is not one this tree writes is refused rather
// than joined into a path: the slug becomes a directory and the run ids become
// the leaf, so a value carrying a separator or a ".." would name an object
// outside the index.
func ResumeIndexPath(slug, pausedRun string) (string, error) {
	if !slugRE.MatchString(slug) {
		return "", fmt.Errorf("%q is not a repo slug", slug)
	}
	if !runIDRE.MatchString(pausedRun) {
		return "", fmt.Errorf("%q is not a run ID", pausedRun)
	}
	return "runs/" + slug + "/" + ResumeIndexDir + "/" + pausedRun + ".json", nil
}

// PutResumeIndex writes one pause's index entry, and only if that pause has
// none yet: a second write is a no-op and never an overwrite. The first write
// is the resume that was asked for first, and a retry of a launch, or the daemon
// and the pause's own launcher both writing, must leave what it said. A caller
// reads the entry back to learn which run that is.
//
// Version is set here and never taken from the caller, so an entry this
// function wrote always carries ResumeIndexVersion. A slug, a run id or a time
// this tree does not write is refused before the bucket is touched.
func PutResumeIndex(ctx context.Context, b *blob.Bucket, e ResumeIndexEntry) error {
	e.Version = ResumeIndexVersion
	key, err := ResumeIndexPath(e.Slug, e.PausedRun)
	if err != nil {
		return err
	}
	if !runIDRE.MatchString(e.Resumer) {
		return fmt.Errorf("%q is not a run ID", e.Resumer)
	}
	if e.At.IsZero() {
		return fmt.Errorf("the resume index entry for %s names no time", e.PausedRun)
	}
	data, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the resume index entry for %s: %w", e.PausedRun, err)
	}
	if _, err := blobx.Wrap(b).Create(ctx, key, data, "application/json"); err != nil {
		// An entry already there is the create-if-absent rule working, not a
		// failure: the first write of this pause stands.
		if errors.Is(err, blobx.ErrExists) {
			return nil
		}
		return fmt.Errorf("writing %s: %w", key, err)
	}
	return nil
}

// ReadResumeIndex answers one pause's index entry, from one read of its own
// object name. A pause with no entry answers nil and no error, which is the
// answer every reader must treat as "nothing recorded that this pause was
// resumed".
//
// It is a reader of an object the repository's job account can write, so it
// trusts nothing in it: the object is decoded strictly (an unknown member, a
// second JSON value or a value of the wrong type is refused) and then checked
// against the name and the slug it was asked for. An entry that fails any of
// those is nil and no error — the same answer as an absent one — and the
// caller decides what to do about it.
//
// The writer is a launcher of this installation, and a newer release than this
// reader is one of its writers, so the strict decode does refuse an entry that
// release wrote. That is the safe direction here and not the trap CLAUDE.md
// names: what a refused entry means is the absent one's, which every reader of
// this index already handles — the pause is asked for again, and the
// credentials service's once-only grant settles it (ResumeIndexEntry's own
// note). A read that failed for any other reason is returned: a bucket that
// refused this one object is not an absent entry.
func ReadResumeIndex(ctx context.Context, b *blob.Bucket, slug, pausedRun string) (*ResumeIndexEntry, error) {
	key, err := ResumeIndexPath(slug, pausedRun)
	if err != nil {
		return nil, err
	}
	data, _, err := blobx.Wrap(b).Read(ctx, key)
	if err != nil {
		// A missing entry is the ordinary answer here: most pauses are simply
		// not resumed yet, and every pause resumed before this index existed
		// has none either.
		if errors.Is(err, blobx.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading %s: %w", key, err)
	}
	e, err := decodeResumeIndexEntry(slug, pausedRun, data)
	if err != nil {
		return nil, nil
	}
	return e, nil
}

// decodeResumeIndexEntry reads one object as an index entry, refusing
// everything about it that does not agree with what it was asked for.
func decodeResumeIndexEntry(slug, pausedRun string, data []byte) (*ResumeIndexEntry, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var e ResumeIndexEntry
	if err := dec.Decode(&e); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("the entry carries more than one JSON value")
	}
	switch {
	case e.Version != ResumeIndexVersion:
		return nil, fmt.Errorf("the entry's version is %d, not %d", e.Version, ResumeIndexVersion)
	case e.Slug != slug || e.PausedRun != pausedRun:
		return nil, fmt.Errorf("the entry is for %s/%s, not %s/%s", e.Slug, e.PausedRun, slug, pausedRun)
	case !runIDRE.MatchString(e.Resumer):
		return nil, fmt.Errorf("%q is not a run ID", e.Resumer)
	case e.At.IsZero():
		return nil, errors.New("the entry names no time")
	}
	return &e, nil
}
