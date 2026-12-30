package cli

//fugaro:labels orchestrator

import (
	"context"
	"io"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/recipe"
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
			if err := runstore.PutPRIndex(ctx, b, runstore.PRIndexEntry{RunID: r.id, Slug: slug, PR: r.pr, Kind: runstore.PRIndexFollowed, At: time.Now()}); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.CreateRecord(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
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
