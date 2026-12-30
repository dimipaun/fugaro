package cli

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"
	"time"

	"gocloud.dev/blob"
	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runindex"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

type upstreamRow struct {
	id      string
	pr      int // 0: the record names no pull request
	status  runstore.Status
	outcome runstore.Outcome
	mode    string // "": the task is not readable as one
}

// readUpstream is upstreamRecord's run ID over a bucket holding rows.
func readUpstream(t *testing.T, rows []upstreamRow, ids ...string) string {
	t.Helper()
	ctx := context.Background()
	b := memblob.OpenBucket(nil)
	t.Cleanup(func() { b.Close() })
	slug, err := task.Slug("github", "owner/repo")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		s := runstore.Open(b, slug, r.id)
		spec := &task.Spec{RunID: r.id}
		if r.mode != "" {
			spec = firstRunSpec(r.id)
			spec.Mode = r.mode
			if r.mode == recipe.ModeReview {
				spec.Task, spec.ReviewPRs = "", []int{r.pr}
			}
		}
		if err := s.CreateTask(ctx, spec); err != nil {
			t.Fatal(err)
		}
		rec := &runstore.Record{RunID: r.id, Repo: "owner/repo", Status: r.status, Outcome: r.outcome}
		if r.pr != 0 {
			rec.PR = &runstore.PRRef{Number: r.pr}
		}
		if err := s.CreateRecord(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	foldedIndex(t, b)
	env := &cloudEnv{lc: &localcfg.Config{Repos: map[string]localcfg.Repo{"owner/repo": {Provider: "github"}}}}
	rec, err := (&orchestratorRunView{bucket: b, env: env, warn: io.Discard}).upstreamRecord(ctx, "owner/repo", ids)
	if err != nil {
		t.Fatal(err)
	}
	if rec == nil {
		return ""
	}
	return rec.RunID
}

const (
	upFirst  = "20261107-090000-aaaa"
	upSecond = "20261107-100000-bbbb"
	upThird  = "20261107-110000-cccc"
)

func TestUpstreamRecordFallsBackToRunning(t *testing.T) {
	running := upstreamRow{upSecond, 7, runstore.StatusRunning, "", ""}
	for name, tc := range map[string]struct {
		rows []upstreamRow
		want string
	}{
		"the newest run":                       {[]upstreamRow{running}, upSecond},
		"a later run on its pull request":      {[]upstreamRow{running, {upThird, 7, runstore.StatusRunning, "", ""}}, upThird},
		"a later run on another pull request":  {[]upstreamRow{running, {upThird, 8, runstore.StatusRunning, "", ""}}, upSecond},
		"a ready run wins":                     {[]upstreamRow{{upFirst, 7, runstore.StatusSucceeded, runstore.OutcomeReady, ""}, running}, upFirst},
		"a run that ended without being ready": {[]upstreamRow{{upSecond, 7, runstore.StatusSucceeded, runstore.OutcomeDraft, ""}}, ""},
		"a paused run":                         {[]upstreamRow{{upSecond, 7, runstore.StatusPaused, "", ""}}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := readUpstream(t, tc.rows, upFirst, upSecond); got != tc.want {
				t.Fatalf("read %q, want %q", got, tc.want)
			}
		})
	}
}

// A killed run can leave its record at running for good.
func TestUpstreamRecordIgnoresAnEarlierAttempt(t *testing.T) {
	stale := upstreamRow{upFirst, 7, runstore.StatusRunning, "", ""}
	for name, rows := range map[string][]upstreamRow{
		"the newest has no record":            {stale},
		"the newest has no pull request":      {stale, {upSecond, 0, runstore.StatusRunning, "", ""}},
		"the newest is on another":            {stale, {upSecond, 8, runstore.StatusFailed, "", ""}},
		"the newest ended on the same one":    {stale, {upSecond, 7, runstore.StatusFailed, "", ""}},
		"a later run follows the earlier one": {stale, {upSecond, 0, runstore.StatusRunning, "", ""}, {upThird, 7, runstore.StatusRunning, "", ""}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := readUpstream(t, rows, upFirst, upSecond); got != "" {
				t.Fatalf("read %q, want none", got)
			}
		})
	}
}

// A review publishes nothing, so it never stands in for the run it reads.
func TestUpstreamRecordLooksPastAReview(t *testing.T) {
	running := runstore.StatusRunning
	builder := upstreamRow{upSecond, 7, running, "", recipe.ModeImplement}
	for name, tc := range map[string]struct {
		rows []upstreamRow
		want string
	}{
		"a review":                       {[]upstreamRow{builder, {upThird, 7, running, "", recipe.ModeReview}}, upSecond},
		"a judge":                        {[]upstreamRow{builder, {upThird, 7, running, "", recipe.ModeEvaluate}}, upSecond},
		"a follow-up":                    {[]upstreamRow{builder, {upThird, 7, running, "", recipe.ModeImplement}}, upThird},
		"a review of an earlier attempt": {[]upstreamRow{{upFirst, 7, running, "", recipe.ModeImplement}, {upThird, 7, running, "", recipe.ModeReview}}, ""},
		"a review of a dead newest run":  {[]upstreamRow{{upFirst, 7, running, "", recipe.ModeImplement}, {upSecond, 7, runstore.StatusFailed, "", recipe.ModeImplement}, {upThird, 7, running, "", recipe.ModeReview}}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := readUpstream(t, tc.rows, upFirst, upSecond); got != tc.want {
				t.Fatalf("read %q, want %q", got, tc.want)
			}
		})
	}
}

// The item's own run ended a draft, and a follow-up outside the item published.
func TestUpstreamRecordFindsAFollowUpOutsideTheItem(t *testing.T) {
	rows := []upstreamRow{
		{upFirst, 7, runstore.StatusSucceeded, runstore.OutcomeDraft, ""},
		{upThird, 7, runstore.StatusSucceeded, runstore.OutcomeReady, ""},
	}
	if got := readUpstream(t, rows, upFirst); got != upThird {
		t.Fatalf("read %q, want %q", got, upThird)
	}
}

// An index that cannot be read is no answer, so the dependents wait.
func TestUpstreamRecordUnreadableIndexIsAnError(t *testing.T) {
	f := newCloudFixture(t)
	supPut(t, f, supUp, 7, runstore.StatusSucceeded, published("api", "2.0.0-a"))
	b, err := blob.OpenBucket(t.Context(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	env := &cloudEnv{lc: &localcfg.Config{Repos: map[string]localcfg.Repo{"acme/app": {Provider: "github"}}}}
	v := &orchestratorRunView{bucket: b, env: env, warn: io.Discard}
	lsIndexOpenErr(t, errors.New("no credentials"))
	if rec, err := v.upstreamRecord(t.Context(), "acme/app", []string{supUp}); err == nil {
		t.Errorf("answered %+v", rec)
	}
	if at, err := v.indexedThrough(t.Context()); err == nil {
		t.Errorf("the index is through %s", at)
	}
}

// Only an index whose history is whole says that a run is not there.
func TestUpstreamIndexedThrough(t *testing.T) {
	at := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		sum  runindex.Summary
		want time.Time
	}{
		"whole":        {runindex.Summary{Complete: true, FoldedThrough: &at}, at},
		"incomplete":   {runindex.Summary{FoldedThrough: &at}, time.Time{}},
		"never folded": {runindex.Summary{Complete: true}, time.Time{}},
	} {
		lsIndex(t, &indexFake{summary: tc.sum})
		got, err := (&orchestratorRunView{env: &cloudEnv{}, warn: io.Discard}).indexedThrough(t.Context())
		if err != nil || !got.Equal(tc.want) {
			t.Errorf("%s: %s, %v, want %s", name, got, err, tc.want)
		}
	}
}

// A settled run that left nothing to build on is told by its entry alone.
func TestUpstreamRecordOpensNoSettledDraft(t *testing.T) {
	f := newCloudFixture(t)
	supPut(t, f, supUp, 7, runstore.StatusSucceeded, published("api", "2.0.0-a"))
	b, err := blob.OpenBucket(t.Context(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	// Its record is corrupt, so opening it would be an error.
	if err := b.WriteAll(t.Context(), "runs/"+appSlug+"/"+supFollow+"/result.json", []byte("{"), nil); err != nil {
		t.Fatal(err)
	}
	lsIndex(t, &indexFake{entries: []runindex.Entry{{RunID: supFollow, Slug: appSlug, PR: 7, Status: runstore.StatusFailed,
		Record: &runstore.Record{Status: runstore.StatusFailed, Outcome: runstore.OutcomeDraft}}}})
	env := &cloudEnv{lc: &localcfg.Config{Repos: map[string]localcfg.Repo{"acme/app": {Provider: "github"}}}}
	rec, err := (&orchestratorRunView{bucket: b, env: env, warn: io.Discard}).upstreamRecord(t.Context(), "acme/app", []string{supUp})
	if err != nil || rec == nil || rec.RunID != supUp {
		t.Fatalf("answered %+v, %v", rec, err)
	}
}

// A run on another pull request or in another repository is no later run of the
// upstream, and the index is not even asked for one.
func TestUpstreamRecordAsksForItsPullRequestAlone(t *testing.T) {
	f := newCloudFixture(t)
	supPut(t, f, supUp, 7, runstore.StatusSucceeded, published("api", "2.0.0-a"))
	supPut(t, f, supFollow, 8, runstore.StatusSucceeded, published("api", "2.0.0-b"))
	b, err := blob.OpenBucket(t.Context(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ready := &runstore.Record{Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady}
	idx := &indexFake{entries: []runindex.Entry{
		{RunID: supFollow, Slug: appSlug, PR: 8, Status: runstore.StatusSucceeded, Record: ready},
		{RunID: supFollow, Slug: mustSlug("github", "acme/lib"), PR: 7, Status: runstore.StatusSucceeded, Record: ready},
	}}
	lsIndex(t, idx)
	env := &cloudEnv{lc: &localcfg.Config{Repos: map[string]localcfg.Repo{"acme/app": {Provider: "github"}}}}
	rec, err := (&orchestratorRunView{bucket: b, env: env, warn: io.Discard}).upstreamRecord(t.Context(), "acme/app", []string{supUp})
	if err != nil || rec == nil || rec.RunID != supUp {
		t.Fatalf("answered %+v, %v, want %s", rec, err, supUp)
	}
	if got := idx.asked(); len(got) != 1 || got[0].PR != 7 || !slices.Equal(got[0].Slugs, []string{appSlug}) {
		t.Errorf("the index was asked %+v", got)
	}
}
