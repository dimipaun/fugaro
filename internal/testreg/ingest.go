package testreg

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/dimipaun/fugaro/internal/verify"
)

// ErrBadArtifact marks an artifact read that would fail the same way again. A
// CIRuns wraps it, and the run is remembered rather than downloaded again.
var ErrBadArtifact = errors.New("unusable CI artifact")

// FullEvents are the events whose runs can be full CI (D5009). A fork reaches
// a repository's CI only by pull_request, which is not one.
var FullEvents = []string{"schedule", "workflow_dispatch", "push"}

// ArtifactPrefix names the artifacts that make a run a full one (D5009).
const ArtifactPrefix = "fugaro-junit"

// A report is written by whatever CI executed, so what is kept of it is bounded.
const (
	maxIngestRuns  = 10 // a run of Fugaro does not wait for a long backlog
	maxCaseID      = 1024
	maxPassedBytes = 16 << 20
	maxMisses      = 200
)

// Ingest reads a repository's full CI into its history.
type Ingest struct {
	Store Store
	CI    CIRuns
	// Dir is the checkout the cases are mapped in.
	Dir string
	// Repo is owner/name: a run whose head is another repository never counts.
	Repo             string
	Workflow, Branch string
	// ReadTimeout bounds what the CI host is waited for, 0 for no bound of its
	// own. The runs read by then are counted, the rest left to a later call.
	ReadTimeout time.Duration
}

// ciRun is a full CI run read but not yet counted; cases is empty for one that
// is only to be remembered.
type ciRun struct {
	CIRun
	cases []verify.TestCase
	files map[string][]verify.TestCase
}

// Run counts the full CI runs not yet counted and returns the misses it found
// (D5010).
//
// An error beside misses means they were written and something else was
// skipped.
func (in Ingest) Run(ctx context.Context) ([]Miss, error) {
	reg, err := in.Store.Load(ctx)
	if err != nil {
		return nil, err
	}
	rctx, cancel := ctx, context.CancelFunc(func() {})
	if in.ReadTimeout > 0 {
		rctx, cancel = context.WithTimeout(ctx, in.ReadTimeout)
	}
	defer cancel()
	all, err := in.CI.Runs(rctx, in.Workflow, in.Branch)
	if err != nil {
		return nil, err
	}
	todo := slices.DeleteFunc(all, func(r CIRun) bool {
		return !strings.EqualFold(r.HeadRepo, in.Repo) || !slices.Contains(FullEvents, r.Event) || slices.Contains(reg.Ingested, r.ID) ||
			// An ID trimmed off the full list was counted too.
			len(reg.Ingested) >= maxIngested && r.ID < reg.Ingested[0]
	})
	slices.SortFunc(todo, func(a, b CIRun) int { return cmp.Compare(a.ID, b.ID) })
	todo = last(todo, maxIngestRuns)

	var errs []error
	var got []ciRun
	for i, r := range todo {
		cases, err := in.read(rctx, r.ID)
		if err != nil {
			// The first run read had the whole time to itself: it would use up
			// every later call's too.
			if i == 0 && rctx.Err() != nil && ctx.Err() == nil {
				err = fmt.Errorf("%w: not read in %s: %w", ErrBadArtifact, in.ReadTimeout, err)
			}
			errs = append(errs, fmt.Errorf("reading CI run %d: %w", r.ID, err))
			// One older than the last full run is history only: it blocks nothing.
			if !errors.Is(err, ErrBadArtifact) && reg.LastFull != nil && r.ID < reg.LastFull.ID {
				continue
			}
			// A later run must not be judged before this one is read.
			if !errors.Is(err, ErrBadArtifact) {
				break
			}
		}
		run := ciRun{CIRun: r, cases: cases}
		run.files, _ = MapCases(in.Dir, cases)
		got = append(got, run)
	}
	if len(got) == 0 {
		return nil, errors.Join(errs...)
	}

	var misses []Miss
	var judged []error
	reg, err = in.Store.Fold(ctx, func(reg *Registry) {
		misses, judged = nil, nil
		for _, run := range got {
			// Another run of Fugaro may have counted it meanwhile.
			if slices.Contains(reg.Ingested, run.ID) {
				continue
			}
			reg.Ingested = append(reg.Ingested, run.ID)
			if len(run.cases) == 0 {
				continue
			}
			m, err := in.count(ctx, reg, run)
			misses = append(misses, m...)
			if err != nil {
				judged = append(judged, fmt.Errorf("CI run %d: %w", run.ID, err))
			}
		}
	})
	// An empty registry beside an error was not written.
	if err != nil && len(reg.Ingested) == 0 {
		misses = nil
	}
	return misses, errors.Join(append(append(errs, judged...), err)...)
}

// read returns a full run's cases, one per ID across its reports; none when the
// run is not a full one.
func (in Ingest) read(ctx context.Context, id int64) ([]verify.TestCase, error) {
	arts, err := in.CI.Artifacts(ctx, id, ArtifactPrefix)
	if err != nil {
		return nil, err
	}
	byID := map[string]verify.TestCase{}
	for _, a := range arts {
		for _, data := range a.Files {
			cases, err := verify.ParseJUnit(bytes.NewReader(data))
			if err != nil {
				return nil, fmt.Errorf("%w: %w", ErrBadArtifact, err)
			}
			for _, c := range cases {
				if c.ID == "" || len(c.ID) > maxCaseID || strings.ContainsFunc(c.ID, unicode.IsControl) {
					continue
				}
				// One leg's failure fails the case; its time is one execution.
				if p, ok := byID[c.ID]; ok {
					c.Failed = c.Failed || p.Failed
					c.Skipped = c.Skipped && p.Skipped
					c.Duration = max(c.Duration, p.Duration)
					c.File = cmp.Or(p.File, c.File)
				}
				byID[c.ID] = c
			}
		}
	}
	out := make([]verify.TestCase, 0, len(byID))
	for _, c := range byID {
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b verify.TestCase) int { return cmp.Compare(a.ID, b.ID) })
	return out, nil
}

// count adds one full run to reg. A run older than the last full one is
// history only: it has no misses and does not replace it.
func (in Ingest) count(ctx context.Context, reg *Registry, run ciRun) ([]Miss, error) {
	newer := reg.LastFull == nil || run.ID > reg.LastFull.ID
	var changed []string
	var merged []int
	var errs []error
	judge := false
	// On the same commit nothing changed, so a new failure is no miss.
	if newer && reg.LastFull != nil && reg.LastFull.SHA != run.SHA {
		var err error
		if changed, err = in.CI.ChangedFiles(ctx, reg.LastFull.SHA, run.SHA); err != nil {
			errs = append(errs, err)
		}
		// Without the merged PRs nobody can say a test went unselected.
		if merged, err = in.CI.MergedPRs(ctx, reg.LastFull.SHA, run.SHA); err != nil {
			errs = append(errs, err)
		} else {
			judge = true
		}
	}

	fileOf := map[string]string{}
	if reg.Files == nil {
		reg.Files = map[string]Entry{}
	}
	for path, cases := range run.files {
		ids := map[string]bool{}
		for _, c := range cases {
			ids[c.ID], fileOf[c.ID] = true, path
		}
		var total time.Duration
		ran, failed := false, false
		for _, c := range cases {
			if c.Skipped {
				continue
			}
			ran, failed = true, failed || c.Failed
			// A parent's time already holds its subtests'.
			if !hasParent(c.ID, ids) {
				total += min(c.Duration, math.MaxInt64-total)
			}
		}
		if !ran {
			continue
		}
		e := reg.Files[path]
		e.Runs++
		// CI reruns nothing, so it says nothing about flakiness: no mark.
		if total > 0 {
			e.Durations = last(append(e.Durations, total.Seconds()), maxDurations)
		}
		if failed {
			e.Failures++
			// A failure with no changed files must not erase the ones known.
			if e.LastFailure == nil || !run.At.Before(e.LastFailure.At) && (len(changed) > 0 || len(e.LastFailure.Changed) == 0) {
				e.LastFailure = &Failure{At: run.At, Changed: changed}
			}
		}
		reg.Files[path] = e
	}
	if !newer {
		return nil, errors.Join(errs...)
	}

	var misses []Miss
	if judge {
		selected := map[string]bool{}
		for _, pr := range merged {
			for _, path := range reg.Selected[pr] {
				selected[path] = true
			}
		}
		var failed []string
		ids := map[string]bool{}
		for _, c := range run.cases {
			if c.Failed && reg.LastFull.Passed[c.ID] {
				failed, ids[c.ID] = append(failed, c.ID), true
			}
		}
		// A test that failed only because its subtest did is not a second miss.
		parents := map[string]bool{}
		for _, id := range failed {
			for i := range len(id) {
				if id[i] == '/' && ids[id[:i]] {
					parents[id[:i]] = true
				}
			}
		}
		for _, id := range failed {
			path := fileOf[id]
			if parents[id] || selected[path] || reg.Files[path].Flaky > 0 || len(misses) == maxMisses {
				continue
			}
			misses = append(misses, Miss{Test: id, File: path, From: reg.LastFull.SHA, To: run.SHA})
		}
		for _, pr := range merged {
			delete(reg.Selected, pr)
		}
	}

	full := &FullRun{ID: run.ID, SHA: run.SHA, Passed: map[string]bool{}}
	size := 0
	for _, c := range run.cases {
		if c.Failed || c.Skipped {
			continue
		}
		if size += len(c.ID); size > maxPassedBytes {
			// Part of the list would pass for all of it.
			full.Passed = nil
			errs = append(errs, errors.New("too many test names to keep: the next run's misses are not counted"))
			break
		}
		full.Passed[c.ID] = true
	}
	reg.LastFull = full
	return misses, errors.Join(errs...)
}

// hasParent reports whether a prefix of id ending before a slash is in ids.
func hasParent(id string, ids map[string]bool) bool {
	for i := range len(id) {
		if id[i] == '/' && ids[id[:i]] {
			return true
		}
	}
	return false
}
