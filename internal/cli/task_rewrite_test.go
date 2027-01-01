package cli

//fugaro:labels run

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testreg"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// A run refuses a task other than the one it was launched with, so no launcher
// rewrites task.json while an earlier launch of the run may be going.
func TestLaunchNeverRewritesATaskThatMayBeRunning(t *testing.T) {
	const id = "20260927-100000-abcd"
	for cmd, args := range map[string][]string{
		"retry":  {"run", "--retry", id},
		"run id": {"run", "--repo", "acme/app", "--ref", "main", "--run-id", id, "x"},
	} {
		for name, tc := range map[string]struct {
			age      time.Duration
			going    bool
			want     string
			launches bool
		}{
			"a launch in flight":              {want: "in flight"},
			"a cut launch, still going":       {age: 2 * claimTTL, going: true, want: "still going"},
			"a cut launch that never started": {age: 2 * claimTTL, launches: true},
		} {
			t.Run(cmd+"/"+name, func(t *testing.T) {
				f := newCloudFixture(t)
				projectJobCheckoutYAML(t, projectJobRepoYAML+"    known_failures: { workflow: ci, max: 2 }\n")
				shortWait(t)
				fakeCIRead(t, testreg.Failures{Commit: "abc1234", Tests: []string{"second"}}, nil)

				ctx := context.Background()
				spec := firstRunSpec(id)
				spec.KnownFailures = &task.KnownFailures{Commit: "abc1234", Tests: []string{"first"}}
				seedSpec(t, f, spec, false)
				b, err := blob.OpenBucket(ctx, f.bucket)
				if err != nil {
					t.Fatal(err)
				}
				defer b.Close()
				s := runstore.Open(b, appSlug, id)
				if ok, _, err := s.Claim(ctx, "first launcher", time.Now().Add(-tc.age)); !ok || err != nil {
					t.Fatal(ok, err)
				}
				started := 0
				if tc.going {
					f.run.SetState(f.run.StartWithEnv(testutil.JobNamed(appSlug, "web"), map[string]string{"FUGARO_RUN": appSlug + "/" + id}), backend.StateRunning)
					started = 1
				}
				before, err := s.ReadFile(ctx, "task.json")
				if err != nil {
					t.Fatal(err)
				}

				_, _, err = execute(t, args...)
				after, rerr := s.ReadFile(ctx, "task.json")
				if rerr != nil {
					t.Fatal(rerr)
				}
				if tc.launches {
					if n := len(f.run.Executions()); err != nil || n != 1 {
						t.Fatalf("err = %v, %d executions, want the run started", err, n)
					}
					return
				}
				if !bytes.Equal(before, after) {
					t.Error("task.json was rewritten under a run that may be reading it")
				}
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Errorf("err = %v, want it to name %q", err, tc.want)
				}
				if n := len(f.run.Executions()); n != started {
					t.Errorf("%d executions, want %d", n, started)
				}
			})
		}
	}
}

func TestTaskIsNotRewrittenWhenThePlatformCannotBeRead(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	ctx := context.Background()
	spec := raceSpec(t, env)
	s := runstore.Open(env.bucket.Bucket, appSlug, spec.RunID)
	if ok, _, err := s.Claim(ctx, "dead/1/1", time.Now().Add(-2*claimTTL)); !ok || err != nil {
		t.Fatal(ok, err)
	}
	env.be = unlistable{env.be}
	before, err := s.ReadFile(ctx, "task.json")
	if err != nil {
		t.Fatal(err)
	}
	next := *spec
	next.KnownFailures = &task.KnownFailures{Commit: "abc1234", Tests: []string{"second"}}
	for name, err := range map[string]error{
		"retry":  restampKnownFailures(ctx, env, s, &next, io.Discard),
		"run id": createTask(ctx, env, s, &next, io.Discard),
	} {
		if err == nil || !strings.Contains(err.Error(), "could not be read") || ExitCode(err) != ExitRemoteError {
			t.Errorf("%s: err = %v, want the platform named", name, err)
		}
	}
	if after, err := s.ReadFile(ctx, "task.json"); err != nil || !bytes.Equal(before, after) {
		t.Errorf("task.json was rewritten: %v", err)
	}
}
