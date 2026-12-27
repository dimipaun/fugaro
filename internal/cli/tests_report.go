package cli

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testreg"
)

// testsReportRunRows is how many of the newest selections the text lists.
const testsReportRunRows = 20

type testsReportOptions struct {
	cloud       cloudOptions
	repo, since string
	asJSON      bool
}

type testsReportDoc struct {
	Version int    `json:"version"`
	Repo    string `json:"repo"`
	// Since is empty when the period is unbounded.
	Since string `json:"since,omitempty"`
	Until string `json:"until"`
	// Truncated means only the newest runs of the period were read, Unreadable
	// counts records left out.
	Truncated  bool `json:"truncated"`
	Unreadable int  `json:"unreadable"`
	// RegistryUnreadable means Slowest and Flakiest are empty for that reason.
	RegistryUnreadable bool `json:"registry_unreadable"`
	// NoFullCI means the registry was read and holds no full CI run: no miss is
	// counted.
	NoFullCI bool `json:"no_full_ci"`
	testreg.Report
}

func newTestsReportCmd() *cobra.Command {
	var o testsReportOptions
	cmd := &cobra.Command{
		Use:   "report",
		Short: "Report test selection: tests run, time saved, failures caught and missed",
		Long: "Report a repository's test selection over the runs started within --since, from\n" +
			"the tests.json each run left in the runs bucket: test files selected per run\n" +
			"against the whole suite, test time spent and saved, failures caught (in the loop\n" +
			"and at the end), tests full CI says were missed, the catch rate and the\n" +
			"selector's cost. The 20 slowest and 20 flakiest test files come from the\n" +
			"repository's test registry, over all its history.\n\n" +
			"The catch rate is caught / (caught + missed), both counted in test files.\n\n" +
			"--json prints a document with a schema version.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runTestsReport(cmd, &o) },
	}
	f := cmd.Flags()
	f.StringVar(&o.repo, "repo", "", "the repository to report (owner/name, or a path inside its checkout); default: this checkout's origin")
	f.StringVar(&o.since, "since", "7d", "only runs started within this long (7d, 36h; 0 for all)")
	f.BoolVar(&o.asJSON, "json", false, "print the report as JSON")
	addCloudFlags(cmd, &o.cloud)
	return cmd
}

func runTestsReport(cmd *cobra.Command, o *testsReportOptions) error {
	since, err := parseSince(o.since)
	if err != nil {
		return userErr("%v", err)
	}
	ctx := cmd.Context()
	env, err := openCloud(ctx, o.cloud)
	if err != nil {
		return err
	}
	defer env.Close()
	repo, slug, err := digestRepo(ctx, env, o.cloud, o.repo)
	if err != nil {
		return err
	}
	until := time.Now().UTC()
	doc := testsReportDoc{Version: testreg.ReportVersion, Repo: repo, Until: until.Format(time.RFC3339)}
	var from time.Time
	if since > 0 {
		from = until.Add(-since)
		doc.Since = from.Format(time.RFC3339)
	}

	ids, err := runstore.ListRunIDs(ctx, env.bucket.Bucket, slug, from)
	if err != nil {
		return remote(err)
	}
	if len(ids) > userStatsMaxRuns {
		ids, doc.Truncated = ids[:userStatsMaxRuns], true
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: over %d runs; only the newest are reported, use a shorter --since\n", userStatsMaxRuns)
	}
	store := testreg.BucketStore{Bucket: env.bucket, Slug: slug}
	found := make([]*testreg.RunResult, len(ids))
	errs := make([]error, len(ids))
	parallel(len(ids), func(i int) { found[i], errs[i] = store.Result(ctx, ids[i]) })
	var results []testreg.RunResult
	var failed []error
	var corrupt error
	for i, res := range found {
		switch {
		case corruptObject(errs[i]):
			doc.Unreadable++
			corrupt = cmp.Or(corrupt, errs[i])
		case errs[i] != nil:
			failed = append(failed, errs[i])
		case res != nil:
			results = append(results, *res)
		}
	}
	if err := errors.Join(failed...); err != nil {
		return remote(err)
	}
	if doc.Unreadable > 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: %d unreadable test records left out, first: %s\n", doc.Unreadable, oneLine(corrupt.Error()))
	}
	reg, err := store.Load(ctx)
	if err != nil {
		doc.RegistryUnreadable = true
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: no slowest or flakiest files: %s\n", oneLine(err.Error()))
	}
	doc.Report = testreg.BuildReport(results, reg)
	doc.NoFullCI = err == nil && reg.LastFull == nil

	if o.asJSON {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	writeTestsReport(cmd.OutOrStdout(), doc, o.since)
	return nil
}

func writeTestsReport(w io.Writer, d testsReportDoc, since string) {
	period := "the last " + since
	if d.Since == "" {
		period = "all runs"
	}
	// Repo passed task.CanonicalRepo, and every other string is Report's own.
	fmt.Fprintf(w, "%s, %s: %d runs with test records, %d with a selection\n", d.Repo, period, d.Runs, d.Selections)
	mins := func(s float64) string { return fmt.Sprintf("%.1f min", s/60) }
	for _, s := range []struct {
		name string
		testreg.ReportSplit
	}{{"loop", d.Loop}, {"end", d.End}} {
		fmt.Fprintf(w, "%-4s  time %s, saved %s (estimate), compile %s, caught %d\n",
			s.name, mins(s.Seconds), mins(s.SavedSeconds), mins(s.CompileSeconds), s.Caught)
	}
	rate := "no data"
	if d.CatchRate != nil {
		rate = fmt.Sprintf("%.0f%%", *d.CatchRate*100)
		if d.MissesCapped {
			rate = "at most " + rate + " (misses hit the recording cap)"
		}
	}
	fmt.Fprintf(w, "caught %d, missed %d (test files), catch rate %s\nselector cost $%.2f\n", d.Caught, d.Missed, rate, d.CostUSD)
	if d.NoFullCI {
		fmt.Fprintln(w, "no full CI run in the registry: no miss is counted")
	}
	if d.FullCIUnread > 0 {
		runs := "runs"
		if d.FullCIUnread == 1 {
			runs = "run"
		}
		fmt.Fprintf(w, "full CI not fully read by %d %s, last: %s\n", d.FullCIUnread, runs, lastRunes(d.FullCIError, 90))
	}

	if n := len(d.Selected); n > 0 {
		fmt.Fprintln(w, "\nselected test files (loop, end, of the suite):")
		// Run IDs start with their time and arrive newest first.
		rows := d.Selected[:min(n, testsReportRunRows)]
		refs := make([]task.Ref, len(rows))
		for i, s := range rows {
			refs[i] = task.Ref{RunID: s.Run}
		}
		endings := task.DisplayRuns(refs)
		for i, s := range rows {
			fmt.Fprintf(w, "  %s  %d, %d of %d\n", endings[refs[i]], s.Loop, s.End, s.Total)
		}
		if n > testsReportRunRows {
			fmt.Fprintf(w, "  %d more in --json\n", n-testsReportRunRows)
		}
	}
	if len(d.Misses) > 0 {
		fmt.Fprintln(w, "\nmissed tests:")
		for _, m := range d.Misses {
			fmt.Fprintf(w, "  %s  %s  %.12s..%.12s\n", m.Test, m.File, m.From, m.To)
		}
	}
	if len(d.Slowest) > 0 {
		fmt.Fprintln(w, "\nslowest test files:")
		for _, f := range d.Slowest {
			fmt.Fprintf(w, "  %8.1fs  %s\n", f.Seconds, f.Path)
		}
	}
	if len(d.Flakiest) > 0 {
		fmt.Fprintln(w, "\nflakiest test files (flaky of runs):")
		for _, f := range d.Flakiest {
			fmt.Fprintf(w, "  %d of %d  %s\n", f.Flaky, f.Runs, f.Path)
		}
	}
}

// lastRunes keeps the end of s, where an error chain names its cause.
func lastRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return "…" + string(r[len(r)-n+1:])
}
