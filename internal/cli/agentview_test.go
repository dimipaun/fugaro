package cli

//fugaro:labels sharedcfg

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/spf13/cobra"
)

func refreshViewPlan(t *testing.T, p *pinRig, lc *localcfg.Config) *refreshPlan {
	t.Helper()
	cfg := &config.Config{Git: config.Git{Provider: "bitbucket"}}
	return &refreshPlan{
		repo:   "acme/sandbox",
		lc:     lc,
		lcPath: p.cfg,
		cfg:    cfg,
		view:   &refreshView{v: repoView{Repo: "acme/sandbox", Provider: "bitbucket", Cfg: cfg}, lc: lc, lcPath: p.cfg},
	}
}

// The refresh's reload takes the pulled project keys and keeps the agent's own
// unpublished ones out of the target it builds from (D4105, R28).
func TestAgentImageRefreshReadsThePull(t *testing.T) {
	p := newPinRig(t)
	p.appendConfig(t, "max_parallel: 7\n")
	p.publishedTheirMaxParallel(t, "33")
	r, lc := agentRun(t, p)
	plan := refreshViewPlan(t, p, lc)
	tg, err := newRefreshSteps(r, &initEngine{r: r, lc: lc, path: p.cfg}, plan).reload(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if tg.lc.MaxParallel != 33 {
		t.Errorf("the refresh applied the agent's unpublished key: max_parallel %d, want the published 33", tg.lc.MaxParallel)
	}
}

// A refresh stage inside an update takes the update's pinned view: a document
// published after the pull is not read in the middle of the run.
func TestAgentRefreshStageInsideUpdateReadsThePull(t *testing.T) {
	p := newPinRig(t)
	p.appendConfig(t, "max_parallel: 7\n")
	p.publishedTheirMaxParallel(t, "33")
	outer, lc := agentRun(t, p)
	p.publishedTheirMaxParallel(t, "44")
	inner := &initRun{cmd: outer.cmd, o: &initOptions{}, w: outer.w}
	inner.adoptView(outer, lc)
	inner.setProject(lc)
	if inner.agentViewErr != nil || inner.agentGen != outer.agentGen {
		t.Fatalf("the nested refresh pulled again: gen %d, want %d (%v)", inner.agentGen, outer.agentGen, inner.agentViewErr)
	}
	tg, err := newRefreshSteps(inner, &initEngine{r: inner, lc: lc, path: p.cfg}, refreshViewPlan(t, p, lc)).reload(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if tg.lc.MaxParallel != 33 {
		t.Errorf("the nested refresh did not take the update's pinned view: max_parallel %d, want 33", tg.lc.MaxParallel)
	}
}

// With no document published, or outside an agent's session, the loader is the
// file and makes no read; a document it cannot read is refused in one line.
func TestLoaderReadsTheFileWithNoDocument(t *testing.T) {
	p := newPinRig(t)
	p.appendConfig(t, "max_parallel: 7\n")
	noAgentView(t)
	r, _ := agentRun(t, p)
	lc, err := r.loadView(context.Background(), p.cfg)
	if err != nil || lc.MaxParallel != 7 {
		t.Fatalf("no document: got %v, %v; want the file's 7", lc, err)
	}

	old := agentViewRead
	agentViewRead = func(context.Context, *localcfg.Config) (*localcfg.Config, int64, []byte, bool, error) {
		t.Error("a session that is not an agent's read the bucket")
		return nil, 0, nil, false, nil
	}
	t.Cleanup(func() { agentViewRead = old })
	t.Setenv("CLAUDECODE", "")
	person := &initRun{cmd: r.cmd, o: &initOptions{}, w: r.w}
	person.setProject(&localcfg.Config{GCPProject: "proj-1234"})
	if lc, err = person.loadView(context.Background(), p.cfg); err != nil || lc.MaxParallel != 7 {
		t.Fatalf("a person's session: got %v, %v; want the file's 7", lc, err)
	}

	t.Setenv("CLAUDECODE", "1")
	agentViewRead = func(context.Context, *localcfg.Config) (*localcfg.Config, int64, []byte, bool, error) {
		return nil, 0, nil, false, errors.New("boom")
	}
	bad := &initRun{cmd: r.cmd, o: &initOptions{}, w: r.w}
	bad.setProject(&localcfg.Config{GCPProject: "proj-1234"})
	_, err = bad.loadView(context.Background(), p.cfg)
	if err == nil || len(err.Error()) > 140 {
		t.Errorf("an unreadable document must refuse in one short line: %v", err)
	}
}

// publishedView stubs the bucket read with the file's own config carrying a
// max_parallel the file does not have, and returns that figure.
func publishedView(t *testing.T, cfg string) int {
	t.Helper()
	file, err := localcfg.Load(cfg)
	if err != nil {
		t.Fatal(err)
	}
	pub := *file
	pub.MaxParallel = file.MaxParallel + 26
	old := agentViewRead
	agentViewRead = func(context.Context, *localcfg.Config) (*localcfg.Config, int64, []byte, bool, error) {
		return &pub, 5, nil, true, nil
	}
	t.Cleanup(func() { agentViewRead = old })
	return pub.MaxParallel
}

func runViewRefresh(t *testing.T, r *anchorModeRig, o refreshOptions) (plan *refreshPlan, e *initEngine) {
	t.Helper()
	fakeSteps(t, "base", userErr("declined"))
	inner := newRefreshSteps
	newRefreshSteps = func(rr *initRun, ee *initEngine, p *refreshPlan) refreshSteps {
		e = ee
		return inner(rr, ee, p)
	}
	cmd := newImageRefreshCmd()
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetContext(t.Context())
	o.dir, o.yes = r.dir, true
	o.onPlan = func(p *refreshPlan) { plan = p }
	_ = runImageRefresh(cmd, o)
	if plan == nil || e == nil {
		t.Fatalf("the refresh stopped before its steps: plan %v, engine %v", plan, e)
	}
	return plan, e
}

// A refresh on a checkout inside an update (pulled set, no view) plans and
// builds its engine from the update's view, not from the file.
func TestAgentRefreshOnACheckoutInsideUpdateAppliesThePull(t *testing.T) {
	useVersion(t, "0.5.1")
	useSelf(t)
	r := newAnchorModeRig(t, refreshYAML, true)
	want := publishedView(t, r.cfg)
	outer := &initRun{cmd: &cobra.Command{}, o: &initOptions{}, w: io.Discard}
	pub, _ := localcfg.Load(r.cfg)
	pub.MaxParallel = want
	outer.agentPub = pub
	agentViewRead = func(context.Context, *localcfg.Config) (*localcfg.Config, int64, []byte, bool, error) {
		t.Error("the nested refresh read the bucket again")
		return nil, 0, nil, false, errors.New("no")
	}
	plan, e := runViewRefresh(t, r, refreshOptions{pulled: outer})
	if plan.lc.MaxParallel != want || e.lc.MaxParallel != want {
		t.Errorf("plan %d, engine %d: want the published %d", plan.lc.MaxParallel, e.lc.MaxParallel, want)
	}
}

// A standalone agent refresh makes its plan from the view too: the overlay
// runs in preflight, before the plan is built.
func TestAgentImageRefreshPlansFromThePull(t *testing.T) {
	useVersion(t, "0.5.1")
	useSelf(t)
	r := newAnchorModeRig(t, refreshYAML, true)
	t.Setenv("CLAUDECODE", "1")
	want := publishedView(t, r.cfg)
	plan, e := runViewRefresh(t, r, refreshOptions{})
	if plan.lc.MaxParallel != want || e.lc.MaxParallel != want {
		t.Errorf("plan %d, engine %d: want the published %d", plan.lc.MaxParallel, e.lc.MaxParallel, want)
	}
}
