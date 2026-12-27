package cli

//fugaro:labels run

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testreg"
)

// fakeCIRead swaps the CI reader and counts its calls.
func fakeCIRead(t *testing.T, f testreg.Failures, err error) *int {
	t.Helper()
	calls := new(int)
	was := readKnownFailures
	readKnownFailures = func(ctx context.Context, _ *cloudEnv, repo, workflow, branch string) (testreg.Failures, error) {
		*calls++
		if _, bounded := ctx.Deadline(); !bounded || repo != "acme/app" || workflow != "ci" || branch != "main" {
			t.Errorf("read %s %s %s, bounded %v", repo, workflow, branch, bounded)
		}
		return f, err
	}
	t.Cleanup(func() { readKnownFailures = was })
	return calls
}

func TestKnownFailuresGate(t *testing.T) {
	const id = "20260927-100000-abcd"
	at := time.Date(2026, 9, 27, 1, 0, 0, 0, time.UTC)
	red := func(tests ...string) testreg.Failures {
		return testreg.Failures{Commit: "abc1234", RanAt: at, Tests: tests}
	}
	setup := func(t *testing.T) (*cloudFixture, func() *task.Spec) {
		f := newCloudFixture(t)
		projectJobCheckoutYAML(t, projectJobRepoYAML+"    known_failures: { workflow: ci, max: 2 }\n")
		return f, func() *task.Spec {
			b, _ := blob.OpenBucket(context.Background(), f.bucket)
			defer b.Close()
			spec, err := runstore.Open(b, appSlug, id).ReadTask(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			return spec
		}
	}
	launch := []string{"run", "--repo", "acme/app", "--ref", "main", "--run-id", id, "Add a feature"}

	t.Run("over the limit is refused", func(t *testing.T) {
		f, _ := setup(t)
		fakeCIRead(t, red("a", "b", "c"), nil)
		_, _, err := execute(t, launch...)
		if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "3 failing tests") || !strings.Contains(err.Error(), "--fix-ci") || len(err.Error()) > 140 {
			t.Fatalf("err = %v", err)
		}
		if n := len(f.run.Executions()); n != 0 {
			t.Fatalf("%d executions", n)
		}
	})
	t.Run("at the limit carries the usable names", func(t *testing.T) {
		_, read := setup(t)
		fakeCIRead(t, red("pkg.TestA", "bad\x1bname"), nil)
		if _, _, err := execute(t, launch...); err != nil {
			t.Fatal(err)
		}
		k := read().KnownFailures
		if k == nil || k.Commit != "abc1234" || !k.RanAt.Equal(at) || !slices.Equal(k.Tests, []string{"pkg.TestA"}) || k.FixCI {
			t.Fatalf("known_failures = %+v", k)
		}
	})
	t.Run("omitted names still count", func(t *testing.T) {
		setup(t)
		fakeCIRead(t, red("", strings.Repeat("x", 513), "\xff"), nil)
		if _, _, err := execute(t, launch...); err == nil {
			t.Fatal("launched")
		}
	})
	t.Run("--fix-ci reads nothing", func(t *testing.T) {
		_, read := setup(t)
		calls := fakeCIRead(t, red("a", "b", "c"), nil)
		if _, _, err := execute(t, append(slices.Clone(launch), "--fix-ci")...); err != nil {
			t.Fatal(err)
		}
		k := read().KnownFailures
		if *calls != 0 || k == nil || !k.FixCI || len(k.Tests) != 0 {
			t.Fatalf("calls %d, known_failures = %+v", *calls, k)
		}
	})
	for name, c := range map[string]struct {
		f    testreg.Failures
		err  error
		warn string
	}{
		"unreadable":    {err: errors.New("403 Forbidden"), warn: "CI not read (403 Forbidden)"},
		"older service": {err: github.ErrNoPersonActions, warn: "older than this release"},
		"red, unnamed":  {f: testreg.Failures{Commit: "abc1234", Unnamed: true}, warn: "names no failing test"},
		// A refusal names its fix last: the 60-rune cut keeps the fix, never
		// the head that would take it with it.
		"long cause keeps the fix": {
			err:  userErr("CI is read with a Google ID token, and this machine has no Google account: run `%s auth application-default login`", "gcloud"),
			warn: "`gcloud auth application-default login`",
		},
		"green": {f: red()},
	} {
		t.Run(name+" launches with no list", func(t *testing.T) {
			_, read := setup(t)
			fakeCIRead(t, c.f, c.err)
			_, errOut, err := execute(t, launch...)
			if err != nil || !strings.Contains(errOut, c.warn) {
				t.Fatalf("%q, %v", errOut, err)
			}
			if k := read().KnownFailures; k != nil {
				t.Fatalf("known_failures = %+v", k)
			}
		})
	}
	t.Run("--retry reads afresh and keeps only fix_ci", func(t *testing.T) {
		f, read := setup(t)
		spec := firstRunSpec(id)
		spec.KnownFailures = &task.KnownFailures{Tests: []string{"planted"}}
		seedSpec(t, f, spec, false)
		fakeCIRead(t, red("real"), nil)
		if _, _, err := execute(t, "run", "--retry", id); err != nil {
			t.Fatal(err)
		}
		if k := read().KnownFailures; k == nil || !slices.Equal(k.Tests, []string{"real"}) {
			t.Fatalf("known_failures = %+v", k)
		}
	})
	t.Run("--retry inherits fix_ci", func(t *testing.T) {
		f, read := setup(t)
		spec := firstRunSpec(id)
		spec.KnownFailures = &task.KnownFailures{FixCI: true}
		seedSpec(t, f, spec, false)
		calls := fakeCIRead(t, red("a", "b", "c"), nil)
		if _, _, err := execute(t, "run", "--retry", id); err != nil {
			t.Fatal(err)
		}
		if k := read().KnownFailures; *calls != 0 || k == nil || !k.FixCI {
			t.Fatalf("calls %d, known_failures = %+v", *calls, k)
		}
	})
	t.Run("a repeated run ID inherits fix_ci", func(t *testing.T) {
		f, read := setup(t)
		spec := firstRunSpec(id)
		spec.KnownFailures = &task.KnownFailures{FixCI: true}
		seedSpec(t, f, spec, false)
		calls := fakeCIRead(t, red("a", "b", "c"), nil)
		if _, _, err := execute(t, "run", "--repo", "acme/app", "--ref", "main", "--run-id", id, "x"); err != nil {
			t.Fatal(err)
		}
		if k := read().KnownFailures; *calls != 0 || k == nil || !k.FixCI || len(k.Tests) != 0 {
			t.Fatalf("calls %d, known_failures = %+v", *calls, k)
		}
	})
	t.Run("a repeated run ID ignores the field", func(t *testing.T) {
		setup(t)
		fakeCIRead(t, red("a"), nil)
		if _, _, err := execute(t, launch...); err != nil {
			t.Fatal(err)
		}
		fakeCIRead(t, red("b"), nil)
		if _, _, err := execute(t, launch...); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("a repeated run ID restamps the stored list", func(t *testing.T) {
		f, read := setup(t)
		spec := firstRunSpec(id)
		spec.KnownFailures = &task.KnownFailures{Tests: []string{"planted"}}
		seedSpec(t, f, spec, false)
		fakeCIRead(t, red("real"), nil)
		if _, _, err := execute(t, "run", "--repo", "acme/app", "--ref", "main", "--run-id", id, "x"); err != nil {
			t.Fatal(err)
		}
		if k := read().KnownFailures; k == nil || !slices.Equal(k.Tests, []string{"real"}) {
			t.Fatalf("known_failures = %+v", k)
		}
	})
	t.Run("a repeated run ID clears the list for a non-gated run", func(t *testing.T) {
		f, read := setup(t)
		// A review launch gates no known failures, so it stores no list of its
		// own; a list a run's job account wrote onto the task must not survive
		// the repeat either, since the runner reads the field whatever the
		// recipe.
		args := []string{"run", "--repo", "acme/app", "--ref", "main", "--run-id", id, "--recipe", "review-only", "--pr", "7"}
		if _, _, err := execute(t, args...); err != nil {
			t.Fatal(err)
		}
		// The task a launcher stored but never started: drop its launch record
		// and claim, plant a list, and repeat.
		b, _ := blob.OpenBucket(context.Background(), f.bucket)
		defer b.Close()
		s := runstore.Open(b, appSlug, id)
		for _, name := range []string{"launch.json", "launching"} {
			if err := s.DeleteFile(context.Background(), name); err != nil {
				t.Fatal(err)
			}
		}
		ts, err := s.ReadTask(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		ts.KnownFailures = &task.KnownFailures{Tests: []string{"planted"}}
		if err := s.WriteTask(context.Background(), ts); err != nil {
			t.Fatal(err)
		}
		if _, _, err := execute(t, args...); err != nil {
			t.Fatal(err)
		}
		if k := read().KnownFailures; k != nil {
			t.Fatalf("known_failures = %+v", k)
		}
	})
	t.Run("attempts read once", func(t *testing.T) {
		setup(t)
		calls := fakeCIRead(t, red("a"), nil)
		if _, _, err := execute(t, "run", "--repo", "acme/app", "--ref", "main", "--attempts", "2", "x"); err != nil {
			t.Fatal(err)
		}
		if *calls != 1 {
			t.Fatalf("%d reads", *calls)
		}
	})
}

func TestKnownFailuresNotGated(t *testing.T) {
	rebase, err := os.ReadFile("../recipe/catalog/rebase.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for name, spec := range map[string]*task.Spec{
		"review job":  {ReviewPRs: []int{7}},
		"review mode": {Mode: recipe.ModeReview},
		"rebase":      {Recipe: &task.Recipe{Name: "rebase", YAML: string(rebase)}},
	} {
		if gatesKnownFailures(context.Background(), spec) {
			t.Errorf("%s is gated", name)
		}
	}
	if !gatesKnownFailures(context.Background(), &task.Spec{}) {
		t.Error("a coding run is not gated")
	}
}

func TestKnownFailuresResumeAndFollowUp(t *testing.T) {
	const prev = "20260927-100000-abcd"
	old := &task.Spec{KnownFailures: &task.KnownFailures{Tests: []string{"planted"}}}
	if next := resumeTask(old, &runstore.Record{}, prev, "x"); next.KnownFailures != nil {
		t.Errorf("a resume carries the stored list: %+v", next.KnownFailures)
	}
	old.KnownFailures = &task.KnownFailures{FixCI: true}
	if next := resumeTask(old, &runstore.Record{}, prev, "x"); next.KnownFailures == nil || !next.KnownFailures.FixCI {
		t.Error("a resume drops fix_ci")
	}

	f := newCloudFixture(t)
	spec := firstRunSpec(prev)
	spec.KnownFailures = &task.KnownFailures{FixCI: true}
	seedSpec(t, f, spec, false)
	b, _ := blob.OpenBucket(context.Background(), f.bucket)
	defer b.Close()
	env := &cloudEnv{bucket: &blobx.Bucket{Bucket: b}}
	fix, err := inheritsFixCI(context.Background(), env, &runOptions{}, appSlug, &task.Spec{PreviousRun: prev})
	if err != nil || !fix {
		t.Fatalf("a follow-up of a CI fix: %v, %v", fix, err)
	}
}

// The real reader asks the person's CI route, and a service without it says so.
func TestKnownFailuresReaderMints(t *testing.T) {
	mint := startReadMintStandIn(t)
	mint.status = http.StatusNotFound
	setReviewReadIdentity(t)
	_, err := readKnownFailures(t.Context(), reviewHeadEnv(t, mint.url), "acme/app", "ci", "main")
	if !errors.Is(err, github.ErrNoPersonActions) || len(mint.paths) == 0 || mint.paths[0] != github.ServicePersonActionsTokenPath {
		t.Fatalf("err = %v, paths = %v", err, mint.paths)
	}
}

// A resume keeps the fresh read over a list the job planted in the resumer's
// task, and its refusal names no flag resume lacks.
func TestKnownFailuresOnResume(t *testing.T) {
	const paused = "20261206-000100-abd1"
	r := newResumeRig(t)
	pausedRunDue(t, r.f, paused, time.Now().UTC().Add(-pauseOverdue-time.Minute))
	projectJobCheckoutYAML(t, projectJobRepoYAML+"    known_failures: { workflow: ci, max: 1 }\n")

	fakeCIRead(t, testreg.Failures{Tests: []string{"a", "b"}}, nil)
	_, _, err := execute(t, "resume", paused)
	if err == nil || !strings.Contains(err.Error(), "then resume") || strings.Contains(err.Error(), "--fix-ci") || len(err.Error()) > 140 {
		t.Fatalf("err = %v", err)
	}

	fakeCIRead(t, testreg.Failures{Tests: []string{"real"}}, nil)
	r.refuse = errors.New("the credentials service did not answer")
	if _, _, err := execute(t, "resume", paused); err == nil {
		t.Fatal("the spoiled resume succeeded")
	}
	b, _ := blob.OpenBucket(context.Background(), r.f.bucket)
	defer b.Close()
	s := runstore.Open(b, appSlug, r.req.Run)
	spec, err := s.ReadTask(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	spec.KnownFailures = &task.KnownFailures{Tests: []string{"planted"}}
	if err := s.WriteTask(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	r.refuse = nil
	if _, _, err := execute(t, "resume", paused); err != nil {
		t.Fatal(err)
	}
	spec, err = s.ReadTask(context.Background())
	if err != nil || spec.KnownFailures == nil || !slices.Equal(spec.KnownFailures.Tests, []string{"real"}) {
		t.Fatalf("known_failures = %+v, %v", spec.KnownFailures, err)
	}
}
