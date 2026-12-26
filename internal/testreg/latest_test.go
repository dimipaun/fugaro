//fugaro:labels area/runner

package testreg

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
)

func TestLatestFailures(t *testing.T) {
	// Cases of a real CI artifact of this repository, two of them made to fail.
	real, err := os.ReadFile("testdata/latest_junit.xml")
	if err != nil {
		t.Fatal(err)
	}
	const pkg = "github.com/dimipaun/fugaro/internal/cli."
	two := []string{pkg + "TestAccessBudgetShowIsAProjectRead/a_repository_admin", pkg + "TestAllReposAdminCannotSetGlobalBudget"}

	run := func(id int64, conclusion string) gitprov.CIRun {
		r := ciOf(id)
		r.Conclusion = conclusion
		return r
	}
	of := func(id int64, unnamed bool, tests ...string) Failures {
		return Failures{Commit: ciOf(id).SHA, RanAt: ciOf(id).At, Tests: tests, Unnamed: unnamed}
	}
	fork, pr, cancelled := run(9, "failure"), run(8, "failure"), run(7, "cancelled")
	fork.HeadRepo, pr.Event = "fork/r", "pull_request"
	var deep []gitprov.CIRun
	for id := range int64(latestLookBack) {
		deep = append(deep, run(id+2, "success"))
	}

	for name, c := range map[string]struct {
		runs    []gitprov.CIRun
		reports map[int64]string
		want    Failures
	}{
		"two failures":               {[]gitprov.CIRun{run(1, "failure")}, map[int64]string{1: string(real)}, of(1, false, two...)},
		"newest report, any order":   {[]gitprov.CIRun{run(1, "failure"), run(2, "success")}, map[int64]string{1: report("!TestA"), 2: report("TestA")}, of(2, false)},
		"newer green keeps the list": {[]gitprov.CIRun{run(2, "success"), run(1, "failure")}, map[int64]string{1: string(real)}, of(1, false, two...)},
		"newer red without reports":  {[]gitprov.CIRun{run(2, "failure"), run(1, "failure")}, map[int64]string{1: string(real)}, of(2, true)},
		"red report naming no test":  {[]gitprov.CIRun{run(1, "failure")}, map[int64]string{1: report("TestA")}, of(1, true)},
		"build breaks are listed":    {[]gitprov.CIRun{run(1, "failure")}, map[int64]string{1: report("![build failed]", "![no test results]")}, of(1, false, "example.com/m/pkg.[build failed]", "example.com/m/pkg.[no test results]")},
		"a later green clears a red": {[]gitprov.CIRun{run(3, "success"), run(2, "failure"), run(1, "failure")}, map[int64]string{1: string(real)}, of(1, false, two...)},
		"and a red naming no test":   {[]gitprov.CIRun{run(2, "success"), run(1, "failure")}, map[int64]string{1: report("TestA")}, of(1, false)},
		"runs that do not count":     {[]gitprov.CIRun{fork, pr, cancelled, run(1, "failure")}, map[int64]string{1: string(real), 7: report("!TestA"), 8: report("!TestA"), 9: report("!TestA")}, of(1, false, two...)},
		"out of reach":               {append(deep, run(1, "failure")), map[int64]string{1: string(real)}, Failures{}},
		"no runs":                    {nil, nil, Failures{}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Latest(context.Background(), &fakeCI{runs: c.runs, reports: c.reports}, "O/R", "ci.yml", "main")
			if err != nil || !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %+v, %v\nwant %+v", got, err, c.want)
			}
		})
	}

	ci := &fakeCI{runs: []gitprov.CIRun{run(2, "failure"), run(1, "failure")}, reports: map[int64]string{1: string(real)},
		errs: map[int64]error{2: gitprov.ErrBadArtifact}}
	if got, err := Latest(context.Background(), ci, "o/r", "ci.yml", "main"); !errors.Is(err, gitprov.ErrBadArtifact) || got.Tests != nil {
		t.Errorf("an unreadable run gave %+v, %v: an older list must not stand in", got, err)
	}
}
