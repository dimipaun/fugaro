package cli

//fugaro:labels update

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/lift"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// UR5's tests (docs/release-safety-audit/implementation-plan.md): a repository
// the run held before the checkout refresh and before the lift is left exactly
// as it is — neither built nor named — and the repositories beside it go on.
//
// The held set is fabricated through the loop's own wiring (UR1's HeldReporter),
// because nothing produces a hold yet: heldBefore is the stand-in for the
// repository stage that will, and the stage under test is handed the set the way
// every later stage is (Held, beside PastStops).

// heldBefore is a stage that holds the named repositories and does nothing else.
// It is named `repository` — the stage that produces the first holds — so the
// loop orders it before the checkout and the lift, and the two take the set off
// it exactly as they will off the real one.
//
// It holds only after its first check: the real repository stage calls
// Ledger.Hold during its apply, so the preview pass reads no hold and the
// execution pass does. A later stage that reads its plan once, in the preview,
// is then exercised against the set it really gets (UR5).
type heldBefore struct {
	held   []string
	checks int
}

func (*heldBefore) Name() string { return initflow.Repository }

func (h *heldBefore) Check(context.Context) (initflow.Status, error) {
	h.checks++
	return initflow.Status{State: initflow.Done}, nil
}

func (*heldBefore) Plan(context.Context, initflow.Env) (initflow.Plan, error) {
	return initflow.Plan{NothingToDo: true}, nil
}

func (*heldBefore) Apply(context.Context, initflow.Env) (initflow.Outcome, error) {
	return initflow.Outcome{}, nil
}

func (*heldBefore) Verify(context.Context) error { return nil }

func (*heldBefore) Left() initflow.Left { return initflow.Left{} }

func (h *heldBefore) Holds() []string {
	if h.checks < 2 {
		return nil
	}
	return h.held
}

// TestCheckoutSkipsAHeldRepository: the checkout refresh builds nothing for a
// repository the run held, names it in its line, and refreshes the repository
// beside it (D3644, UR5). The held repository's job images are built for the
// repository stage the run did not finish, so the stage drops its step; the
// other repository's images still move.
func TestCheckoutSkipsAHeldRepository(t *testing.T) {
	r, app := upgradeRig(t)
	web := repoCheckout(t, "https://github.com/acme/web.git", refreshYAML)
	stubEnrolledRepos(t, func(context.Context, enrolledIn) ([]repoView, []string) {
		return []repoView{viewFrom(t, app, "acme/app"), viewFrom(t, web, "acme/web")}, nil
	})
	t.Chdir(t.TempDir())
	ran := fakeSteps(t, "", nil)

	e, out := checkoutEngine(t, &initOptions{yes: true})
	e.lc, e.path, e.old = rigConfig(t, r, "acme/app", "acme/web")
	checkout := checkoutStageOf(t, e)
	res, err := initflow.Run(t.Context(), []initflow.Stage{&heldBefore{held: []string{"acme/app"}}, checkout}, e.options())
	if err != nil {
		t.Fatalf("the loop: %v", err)
	}
	if res.Failed != nil || len(res.Left) != 0 {
		t.Fatalf("the run did not finish: failed %+v, left %+v\n%s", res.Failed, res.Left, out)
	}
	// The held repository's step never runs; the other one's does.
	if want := []string{"base", "check job", "builds"}; !slices.Equal(*ran, want) {
		t.Errorf("the refresh ran %q, want %q: only acme/web's images move\n%s", *ran, want, out)
	}
	lines := checkout.(*checkoutStage).RepoLines()
	if len(lines) != 2 {
		t.Fatalf("the stage reported %+v, want one line per repository", lines)
	}
	held, other := lines[0], lines[1]
	if held.Repo != "acme/app" || held.State != initflow.RepoNeedsYou || !strings.Contains(held.Detail, "held for you") {
		t.Errorf("the held repository's line is %+v, want acme/app needs-you naming the hold", held)
	}
	if other.Repo != "acme/web" || other.State != initflow.RepoDone {
		t.Errorf("the other repository's line is %+v, want acme/web done: its images were refreshed", other)
	}
	if got := stateOf(res, checkoutStageName); got != initflow.Changed {
		t.Errorf("the checkout stage is %q, want %q: the other repository's images moved\n%s", got, initflow.Changed, out)
	}
}

// TestLiftSkipsAHeldRepository: the lift names nothing for a repository the run
// held — it is left exactly as it is — and names what the repositories beside it
// still write (D3644, UR5).
func TestLiftSkipsAHeldRepository(t *testing.T) {
	dir := t.TempDir()
	lc := &localcfg.Config{Name: "aurora", Bucket: "file://" + dir}
	list := []lift.Repo{
		{Repo: "acme/app", Provider: "github", Branch: "main", Config: []byte(liftStillWrittenFile)},
		{Repo: "acme/other", Provider: "github", Branch: "main", Config: []byte(liftStillWrittenFile)},
	}
	old := liftRepositories
	liftRepositories = func(context.Context, *initEngine, *localcfg.Config, []string) ([]lift.Repo, []string, error) {
		return list, nil, nil
	}
	t.Cleanup(func() { liftRepositories = old })

	e, out := checkoutEngine(t, &initOptions{yes: true})
	e.lc = lc
	res, err := initflow.Run(t.Context(), []initflow.Stage{&heldBefore{held: []string{"acme/app"}}, newLiftStage(e)}, e.options())
	if err != nil {
		t.Fatalf("the loop: %v", err)
	}
	if res.Failed != nil {
		t.Fatalf("the run failed: %+v\n%s", res.Failed, out)
	}
	got := out.String()
	if !strings.Contains(got, "acme/app: held for you in this run, so this run names nothing for it") {
		t.Errorf("the run does not name the held repository as held:\n%s", got)
	}
	if strings.Contains(got, "acme/app: agent.model") {
		t.Errorf("the run names what the held repository still writes, which would have the owner edit a repository the run held:\n%s", got)
	}
	if !strings.Contains(got, "acme/other: agent.model is the project's choice") {
		t.Errorf("the run names nothing for the repository beside the held one:\n%s", got)
	}
}
