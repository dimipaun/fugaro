package testreg

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gitprov"
)

type fakeCI struct {
	runs      []gitprov.CIRun
	reports   map[int64]string
	errs      map[int64]error
	merged    []int
	mergedErr error
	reads     []int64
	onRead    func()
}

func (f *fakeCI) Runs(context.Context, string, string) ([]gitprov.CIRun, error) {
	return slices.Clone(f.runs), nil
}

func (f *fakeCI) Artifacts(_ context.Context, id int64, _ string) ([]gitprov.CIArtifact, error) {
	f.reads = append(f.reads, id)
	if f.onRead != nil {
		f.onRead()
	}
	if err := f.errs[id]; err != nil {
		return nil, err
	}
	if f.reports[id] == "" {
		return nil, nil
	}
	// A NUL separates the reports of a run's legs.
	var files [][]byte
	for _, leg := range strings.Split(f.reports[id], "\x00") {
		files = append(files, []byte(leg))
	}
	return []gitprov.CIArtifact{{Name: ArtifactPrefix, Files: files}}, nil
}

func (f *fakeCI) MergedPRs(context.Context, string, string) ([]int, error) {
	return f.merged, f.mergedErr
}

func (f *fakeCI) ChangedFiles(context.Context, string, string) ([]string, error) {
	return []string{"pkg/x.go"}, nil
}

func ciOf(id int64) gitprov.CIRun {
	return gitprov.CIRun{ID: id, SHA: fmt.Sprint("sha", id), HeadRepo: "o/r", Event: "schedule", At: time.Unix(id, 0)}
}

// report builds a JUnit report; a name starting with "!" failed.
func report(names ...string) string {
	var b strings.Builder
	b.WriteString("<testsuite>")
	for _, n := range names {
		name, failed := strings.CutPrefix(n, "!")
		fmt.Fprintf(&b, `<testcase classname="example.com/m/pkg" name="%s" time="2">`, name)
		if failed {
			b.WriteString("<failure/>")
		}
		b.WriteString("</testcase>")
	}
	b.WriteString("</testsuite>")
	return b.String()
}

func ingestFixture(t *testing.T, ci *fakeCI) (Ingest, BucketStore) {
	t.Helper()
	root := t.TempDir()
	for rel, body := range map[string]string{
		"go.mod":        "module example.com/m\n",
		"pkg/a_test.go": "package pkg\nfunc TestA(t *testing.T) {}\n",
		"pkg/b_test.go": "package pkg\nfunc TestB(t *testing.T) {}\n",
	} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := BucketStore{Bucket: blobx.Wrap(memblob.OpenBucket(nil)), Slug: "repo"}
	return Ingest{Store: s, CI: ci, Dir: root, Repo: "o/r", Workflow: "ci.yml", Branch: "main"}, s
}

func load(t *testing.T, s BucketStore) Registry {
	t.Helper()
	reg, err := s.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func TestIngestSeededMiss(t *testing.T) {
	ci := &fakeCI{runs: []gitprov.CIRun{ciOf(1)}, reports: map[int64]string{
		1: report("TestA", "TestA/sub", "TestB"),
		2: report("!TestA", "!TestA/sub", "!TestB"),
		3: report("!TestA", "!TestA/sub", "!TestB"),
	}, merged: []int{7}}
	in, s := ingestFixture(t, ci)
	ctx := context.Background()
	if misses, err := in.Run(ctx); err != nil || misses != nil {
		t.Fatal(misses, err)
	}
	// The run of PR 7, merged in between, selected b but not a.
	if err := s.Record(ctx, RunResult{Run: "r1", PR: 7, Selection: &Selection{Loop: []Pick{{Path: "pkg/b_test.go"}}}}); err != nil {
		t.Fatal(err)
	}
	ci.runs = []gitprov.CIRun{ciOf(2), ciOf(1)}
	misses, err := in.Run(ctx)
	want := []Miss{{Test: "example.com/m/pkg.TestA/sub", File: "pkg/a_test.go", From: "sha1", To: "sha2"}}
	if err != nil || !slices.Equal(misses, want) {
		t.Fatalf("misses = %+v, %v", misses, err)
	}
	ci.runs = []gitprov.CIRun{ciOf(3), ciOf(2), ciOf(1)}
	ci.reads = nil
	if misses, err := in.Run(ctx); err != nil || misses != nil {
		t.Fatal("counted twice", misses, err)
	}
	if !slices.Equal(ci.reads, []int64{3}) {
		t.Errorf("read %v, want only the new run", ci.reads)
	}
	reg := load(t, s)
	a, b := reg.Files["pkg/a_test.go"], reg.Files["pkg/b_test.go"]
	// The subtest's time is inside its parent's.
	if a.Runs != 3 || a.Failures != 2 || !slices.Equal(a.Durations, []float64{2, 2, 2}) || len(a.FlakyMarks) != 0 {
		t.Errorf("a = %+v", a)
	}
	if a.LastFailure == b.LastFailure || !slices.Equal(b.LastFailure.Changed, []string{"pkg/x.go"}) {
		t.Errorf("failures %+v %+v", a.LastFailure, b.LastFailure)
	}
	if len(reg.Selected) != 0 {
		t.Errorf("selected = %v, want PR 7 accounted for", reg.Selected)
	}
}

func TestIngestNotAMiss(t *testing.T) {
	for name, set := range map[string]func(*fakeCI, *RunResult){
		"flaky in history": func(_ *fakeCI, r *RunResult) { r.Files = []FileResult{{Path: "pkg/a_test.go", Flaky: true}} },
		"same commit":      func(c *fakeCI, _ *RunResult) { c.runs[0].SHA = "sha1" },
		"no clone answer":  func(c *fakeCI, _ *RunResult) { c.mergedErr = errors.New("shallow") },
	} {
		t.Run(name, func(t *testing.T) {
			ci := &fakeCI{runs: []gitprov.CIRun{ciOf(1)}, reports: map[int64]string{1: report("TestA"), 2: report("!TestA")}}
			in, s := ingestFixture(t, ci)
			in.Run(context.Background())
			ci.runs = []gitprov.CIRun{ciOf(2)}
			res := RunResult{Run: "r1"}
			set(ci, &res)
			if err := s.Record(context.Background(), res); err != nil {
				t.Fatal(err)
			}
			if misses, _ := in.Run(context.Background()); misses != nil {
				t.Fatal(misses)
			}
			if reg := load(t, s); reg.LastFull.ID != 2 {
				t.Errorf("last full = %+v", reg.LastFull)
			}
		})
	}
}

func TestIngestForkRun(t *testing.T) {
	fork, pr, other := ciOf(1), ciOf(2), ciOf(3)
	fork.HeadRepo, pr.Event, other.HeadRepo = "fork/r", "pull_request", ""
	ci := &fakeCI{runs: []gitprov.CIRun{fork, pr, other}, reports: map[int64]string{1: report("TestA"), 2: report("TestA"), 3: report("TestA")}}
	in, s := ingestFixture(t, ci)
	if _, err := in.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if reg := load(t, s); len(ci.reads) != 0 || len(reg.Files) != 0 || reg.LastFull != nil {
		t.Fatalf("read %v, registry %+v", ci.reads, reg)
	}
}

func TestIngestBadAndUnreadRuns(t *testing.T) {
	ci := &fakeCI{
		runs:    []gitprov.CIRun{ciOf(1), ciOf(2), ciOf(3), ciOf(4), ciOf(5)},
		reports: map[int64]string{2: "<nope", 5: report("TestA")},
		errs:    map[int64]error{3: fmt.Errorf("%w: too big", gitprov.ErrBadArtifact), 4: errors.New("HTTP 500")},
	}
	in, s := ingestFixture(t, ci)
	if _, err := in.Run(context.Background()); err == nil {
		t.Fatal("no error")
	}
	// No artifacts and bad ones are remembered; a failed read and what follows
	// it wait.
	if reg := load(t, s); !slices.Equal(reg.Ingested, []int64{1, 2, 3}) {
		t.Fatalf("ingested = %v", reg.Ingested)
	}
	delete(ci.errs, 4)
	if _, err := in.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if reg := load(t, s); reg.LastFull.ID != 5 || reg.Files["pkg/a_test.go"].Runs != 1 {
		t.Fatalf("registry %+v", reg)
	}
}

func TestIngestBacklogAndHugeTimes(t *testing.T) {
	huge := `<testsuite><testcase classname="example.com/m/pkg" name="TestA" time="9e9"/>` +
		`<testcase classname="example.com/m/pkg" name="TestA2" file="pkg/a_test.go" time="9e9"/></testsuite>`
	ci := &fakeCI{reports: map[int64]string{}}
	for id := range int64(maxIngestRuns + 2) {
		ci.runs = append(ci.runs, ciOf(id+1))
		ci.reports[id+1] = huge
	}
	in, s := ingestFixture(t, ci)
	for range 2 {
		if _, err := in.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	reg := load(t, s)
	e := reg.Files["pkg/a_test.go"]
	if len(reg.Ingested) != maxIngestRuns+2 || reg.LastFull.ID != maxIngestRuns+2 || e.Runs != maxIngestRuns+2 {
		t.Fatalf("ingested %v, last %+v, entry %+v", reg.Ingested, reg.LastFull, e)
	}
	if slices.Min(e.Durations) <= 9e9 {
		t.Errorf("durations = %v, want a saturated sum", e.Durations)
	}
}

func TestIngestTrimmedRunNotRecounted(t *testing.T) {
	ci := &fakeCI{runs: []gitprov.CIRun{ciOf(1)}, reports: map[int64]string{1: report("TestA")}}
	in, s := ingestFixture(t, ci)
	if _, err := s.Fold(context.Background(), func(reg *Registry) {
		for id := range int64(maxIngested) {
			reg.Ingested = append(reg.Ingested, id+2)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := in.Run(context.Background()); err != nil || len(ci.reads) != 0 {
		t.Fatal(ci.reads, err)
	}
}

func TestIngestSameCommitKeepsChanged(t *testing.T) {
	ci := &fakeCI{runs: []gitprov.CIRun{ciOf(1)}, reports: map[int64]string{1: report("TestA"), 2: report("!TestA"), 3: report("!TestA")}}
	in, s := ingestFixture(t, ci)
	for id := range int64(3) {
		r := ciOf(id + 1)
		if r.ID == 3 {
			r.SHA = "sha2"
		}
		ci.runs = []gitprov.CIRun{r}
		if _, err := in.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if f := load(t, s).Files["pkg/a_test.go"].LastFailure; !slices.Equal(f.Changed, []string{"pkg/x.go"}) {
		t.Errorf("last failure = %+v", f)
	}
}

func TestIngestOldUnreadRunBlocksNothing(t *testing.T) {
	ci := &fakeCI{runs: []gitprov.CIRun{ciOf(2)}, reports: map[int64]string{2: report("TestA"), 3: report("TestA")}, errs: map[int64]error{1: errors.New("HTTP 500")}}
	in, s := ingestFixture(t, ci)
	if _, err := in.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	ci.runs = []gitprov.CIRun{ciOf(1), ciOf(2), ciOf(3)}
	if _, err := in.Run(context.Background()); err == nil {
		t.Fatal("no error")
	}
	if reg := load(t, s); !slices.Equal(reg.Ingested, []int64{2, 3}) {
		t.Errorf("ingested = %v", reg.Ingested)
	}
}

func TestIngestCountedMeanwhile(t *testing.T) {
	ci := &fakeCI{runs: []gitprov.CIRun{ciOf(1)}, reports: map[int64]string{1: report("TestA")}}
	in, s := ingestFixture(t, ci)
	ci.onRead = func() {
		ci.onRead = nil
		if _, err := in.Run(context.Background()); err != nil {
			t.Error(err)
		}
	}
	if _, err := in.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if reg := load(t, s); reg.Files["pkg/a_test.go"].Runs != 1 || !slices.Equal(reg.Ingested, []int64{1}) {
		t.Errorf("counted twice: %+v", reg)
	}
}

func TestIngestLegsMerge(t *testing.T) {
	for _, legs := range []string{report("!TestA") + "\x00" + report("TestA"), report("TestA") + "\x00" + report("!TestA")} {
		ci := &fakeCI{runs: []gitprov.CIRun{ciOf(1)}, reports: map[int64]string{1: legs}}
		in, s := ingestFixture(t, ci)
		if _, err := in.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		reg := load(t, s)
		if e := reg.Files["pkg/a_test.go"]; e.Runs != 1 || e.Failures != 1 || len(reg.LastFull.Passed) != 0 {
			t.Errorf("entry %+v, passed %v", e, reg.LastFull.Passed)
		}
	}
}

// The CI host is waited for so long and no longer: what was read by then is
// counted, and a run that alone takes the whole time is remembered.
func TestIngestReadTimeout(t *testing.T) {
	ci := &fakeCI{runs: []gitprov.CIRun{ciOf(1), ciOf(2)}, reports: map[int64]string{1: report("TestA"), 2: report("TestB")}}
	in, s := ingestFixture(t, ci)
	in.ReadTimeout = 50 * time.Millisecond
	in.CI = slowCI{ci, 2}
	if _, err := in.Run(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if reg := load(t, s); !slices.Equal(reg.Ingested, []int64{1}) {
		t.Fatalf("ingested = %v", reg.Ingested)
	}
	if _, err := in.Run(context.Background()); !errors.Is(err, gitprov.ErrBadArtifact) {
		t.Fatalf("err = %v", err)
	}
	if reg := load(t, s); !slices.Equal(reg.Ingested, []int64{1, 2}) || reg.LastFull.ID != 1 {
		t.Fatalf("registry = %+v", reg)
	}
}

// slowCI never answers for the artifacts of run slow.
type slowCI struct {
	*fakeCI
	slow int64
}

func (s slowCI) Artifacts(ctx context.Context, id int64, prefix string) ([]gitprov.CIArtifact, error) {
	if id == s.slow {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return s.fakeCI.Artifacts(ctx, id, prefix)
}
