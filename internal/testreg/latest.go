package testreg

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
)

// Failures is what the latest full CI of a branch says is failing (D5406). The
// zero value means no run within reach says anything.
type Failures struct {
	// Commit and RanAt are of the run that was believed.
	Commit string
	RanAt  time.Time
	// Tests are the failing case IDs, sorted. CI wrote them: untrusted text.
	Tests []string
	// Unnamed is a newest run that is red and names no failing test (D5404).
	Unnamed bool
}

// How far back a run with reports is looked for.
const latestLookBack = 20

// Latest reads the failing tests of the newest full run of workflow on branch
// that has reports. An error means no list: an older one must not stand in
// (D5412).
func Latest(ctx context.Context, ci CIRuns, repo, workflow, branch string) (Failures, error) {
	runs, err := ci.Runs(ctx, workflow, branch)
	if err != nil {
		return Failures{}, err
	}
	runs = slices.DeleteFunc(runs, func(r gitprov.CIRun) bool {
		return !strings.EqualFold(r.HeadRepo, repo) || !slices.Contains(gitprov.FullCIEvents, r.Event) || r.Conclusion == "cancelled"
	})
	slices.SortFunc(runs, func(a, b gitprov.CIRun) int { return cmp.Compare(b.ID, a.ID) })
	for i, r := range runs[:min(len(runs), latestLookBack)] {
		cases, err := Ingest{CI: ci}.read(ctx, r.ID)
		if err != nil {
			return Failures{}, fmt.Errorf("reading CI run %d: %w", r.ID, err)
		}
		// Only the newest run's colour counts: a later green one clears an older red.
		red := i == 0 && (r.Conclusion == "failure" || r.Conclusion == "timed_out" || r.Conclusion == "startup_failure")
		if len(cases) == 0 && !red {
			continue
		}
		f := Failures{Commit: r.SHA, RanAt: r.At}
		for _, c := range cases {
			// Build breaks are listed so they count toward the limit; only the runner
			// refuses to excuse them (D5408).
			if c.Failed {
				f.Tests = append(f.Tests, c.ID)
			}
		}
		f.Unnamed = red && len(f.Tests) == 0
		return f, nil
	}
	return Failures{}, nil
}
