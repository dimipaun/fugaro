package cli

//fugaro:labels update

import (
	"context"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// A read the service refused before it moved is read again after it, and the
// re-checks see only the repositories that read answered (D4000, F6, F7).

const rereadRepo = "acme/app"

// rereadReads makes the enrolled reader refuse the first list, as a service a
// release behind does, and answer from the second on. It returns the call count.
func rereadReads(t *testing.T) *int {
	t.Helper()
	calls := new(int)
	old := enrolledReposImpl
	enrolledReposImpl = func(context.Context, enrolledIn) ([]repoView, []string) {
		*calls++
		if *calls == 1 {
			return []repoView{{Repo: rereadRepo, Unread: "service refused the read"}}, nil
		}
		return []repoView{{Repo: rereadRepo, Branch: "main", Head: "abc"}}, nil
	}
	t.Cleanup(func() { enrolledReposImpl = old })
	return calls
}

func rereadEngine(t *testing.T) *initEngine {
	t.Helper()
	run := newInitRun(NewRootCmd(), &initOptions{door: updateDoor.name})
	return &initEngine{r: run, lc: &localcfg.Config{}}
}

func rereadApply(t *testing.T, e *initEngine) initflow.Status {
	t.Helper()
	st := newRereadStage(e)
	status, err := st.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status.State == initflow.Todo {
		if _, err := st.Apply(context.Background(), initflow.Env{}); err != nil {
			t.Fatal(err)
		}
	}
	return status
}

func TestUpdateReReadsReposAfterServiceMoves(t *testing.T) {
	calls := rereadReads(t)
	e := rereadEngine(t)
	e.lift = newLiftStage(e)
	e.lift.planned, e.lift.said = true, true
	if vs, _ := e.repos(context.Background()); vs[0].Read() {
		t.Fatal("the first read should be the refused one")
	}
	var fresh []repoView
	e.afterServiceMoves("t", func(_ context.Context, f []repoView) error { fresh = f; return nil })

	e.serviceMoves()
	if e.lift.planned || e.lift.said {
		t.Error("lift keeps its plan after the service moved")
	}
	if rereadApply(t, e).State != initflow.Todo {
		t.Fatal("the reread stage should run after the service moved")
	}
	if *calls != 2 {
		t.Errorf("reads = %d, want 2", *calls)
	}
	if len(fresh) != 1 || fresh[0].Repo != rereadRepo || !fresh[0].Read() {
		t.Errorf("the re-check saw %v, want the repository now read", fresh)
	}
	if vs, _ := e.repos(context.Background()); !vs[0].Read() || *calls != 2 {
		t.Errorf("a later stage did not read through the new list from the memo (calls %d)", *calls)
	}
}

func TestUpdateReReadsReposAfterGitCopy(t *testing.T) {
	calls := rereadReads(t)
	h := newGitCopyRig(t, copyBundleSeed(t), "")
	h.sm.Seed(h.repoContainer(t), nil, []byte(credsValue(t, "own")))
	h.sm.Seed(gcp.ProjectSecretID(initProjectName, config.BitbucketSecret), nil, []byte(credsValue(t, "project")))
	h.sm.AllowAccess()
	h.eng.repos(context.Background())
	var ran bool
	h.eng.afterServiceMoves("t", func(context.Context, []repoView) error { ran = true; return nil })

	h.copyNow(t)
	if rereadApply(t, h.eng).State != initflow.Todo || !ran {
		t.Error("a git copy that wrote a value did not trigger the re-checks")
	}
	if *calls != 2 {
		t.Errorf("reads = %d, want 2", *calls)
	}
}

func TestUpdateReadsReposOnceWhenServiceUnchanged(t *testing.T) {
	calls := rereadReads(t)
	e := rereadEngine(t)
	e.afterServiceMoves("t", func(context.Context, []repoView) error { t.Error("a re-check ran with nothing moved"); return nil })
	e.repos(context.Background())
	if st := rereadApply(t, e); st.State != initflow.Skipped {
		t.Errorf("state = %v, want skipped", st.State)
	}
	e.repos(context.Background())
	if *calls != 1 {
		t.Errorf("reads = %d, want 1", *calls)
	}
}

func TestReChecksRunOnceInOrder(t *testing.T) {
	rereadReads(t)
	e := rereadEngine(t)
	e.repos(context.Background())
	var order []string
	for _, n := range []string{"a", "b", "c"} {
		e.afterServiceMoves(n, func(context.Context, []repoView) error { order = append(order, n); return nil })
	}
	e.serviceMoves()
	rereadApply(t, e)
	rereadApply(t, e)
	if !slices.Equal(order, []string{"a", "b", "c"}) {
		t.Errorf("re-checks ran %v, want a b c once", order)
	}
}

func TestReChecksSeeReposReadBetweenTwoMoves(t *testing.T) {
	rereadReads(t)
	e := rereadEngine(t)
	e.repos(context.Background())
	var fresh []repoView
	e.afterServiceMoves("t", func(_ context.Context, f []repoView) error { fresh = f; return nil })
	e.serviceMoves()
	e.repos(context.Background())
	e.serviceMoves()
	rereadApply(t, e)
	if len(fresh) != 1 || fresh[0].Repo != rereadRepo {
		t.Errorf("the re-check saw %v, want the repository read after the first move", fresh)
	}
}
