package cli

//fugaro:labels sharedcfg

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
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

// An agent's enrolment pass reloads the file it just wrote through the view: the
// published key wins over the file's own, a person's session reads no bucket,
// and a document that cannot be read leaves the config the pass held (D4105).
func TestAgentEnrolmentReadsThePull(t *testing.T) {
	p := newPinRig(t)
	p.appendConfig(t, "max_parallel: 7\n")
	p.publishedTheirMaxParallel(t, "33")
	r, lc := agentRun(t, p)
	b, err := os.ReadFile(p.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.reloadWritten(b, lc); got.MaxParallel != 33 {
		t.Errorf("the reload took the file's unpublished key: max_parallel %d, want 33", got.MaxParallel)
	}

	t.Setenv("CLAUDECODE", "")
	old := agentViewRead
	t.Cleanup(func() { agentViewRead = old })
	agentViewRead = func(context.Context, *localcfg.Config) (*localcfg.Config, int64, []byte, bool, error) {
		t.Error("a person's session read the bucket")
		return nil, 0, nil, false, nil
	}
	person := &initRun{cmd: r.cmd, o: &initOptions{}, w: io.Discard}
	person.setProject(&localcfg.Config{GCPProject: "proj-1234"})
	if got := person.reloadWritten(b, lc); got.MaxParallel != 7 {
		t.Errorf("a person's reload is the file: max_parallel %d, want 7", got.MaxParallel)
	}
}

// The cloud step's staleness test reads base_images from the view, so an agent
// cannot make a stale step skip by editing the file; a document it cannot read
// fails the check in one short line.
func TestAgentCloudCheckReadsThePull(t *testing.T) {
	useVersion(t, "0.5.1")
	useSelf(t)
	r := newAnchorModeRig(t, refreshYAML, true)
	r.appendConfig(t, "image_source: ghcr.io/"+refreshOwner+"\nbase_images: {base: "+pinnedRef("base", "0.5.1")+"}\n")
	noRecordReads(t)
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(t.TempDir(), "none.json"))
	if v := cloudCheck(t.Context(), r.root, cloudOptions{}, ""); v.state != cloudCurrent {
		t.Fatalf("a person's check of the file: %+v", v)
	}
	file, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	pub := *file
	pub.BaseImages = nil
	old := agentViewRead
	t.Cleanup(func() { agentViewRead = old })
	agentViewRead = func(context.Context, *localcfg.Config) (*localcfg.Config, int64, []byte, bool, error) {
		return &pub, 5, nil, true, nil
	}
	t.Setenv("CLAUDECODE", "1")
	if v := cloudCheck(t.Context(), r.root, cloudOptions{}, ""); v.state != cloudStale {
		t.Errorf("an agent's check took the file's unpublished base_images: %+v", v)
	}
	agentViewRead = func(context.Context, *localcfg.Config) (*localcfg.Config, int64, []byte, bool, error) {
		return nil, 0, nil, false, errors.New("boom")
	}
	if v := cloudCheck(t.Context(), r.root, cloudOptions{}, ""); v.state != cloudFailed || len(v.reason) > 140 {
		t.Errorf("an unreadable document must fail the check in one short line: %+v", v)
	}
	t.Setenv("CLAUDECODE", "")
	agentViewRead = func(context.Context, *localcfg.Config) (*localcfg.Config, int64, []byte, bool, error) {
		t.Error("a person's check read the bucket")
		return nil, 0, nil, false, nil
	}
	if v := cloudCheck(t.Context(), r.root, cloudOptions{}, ""); v.state != cloudCurrent {
		t.Errorf("a person's check: %+v", v)
	}
}

// A person's repos removal reads no bucket. Its read-back is the view for an
// agent (below), though no agent session reaches it today: its question needs a
// terminal.
func TestPersonReposRemovalReadsNoBucket(t *testing.T) {
	r := rmRigFor(t, "", rmGone{})
	old := agentViewRead
	t.Cleanup(func() { agentViewRead = old })
	agentViewRead = func(context.Context, *localcfg.Config) (*localcfg.Config, int64, []byte, bool, error) {
		t.Error("a person's removal read the bucket")
		return nil, 0, nil, false, nil
	}
	r.rmOut(t, rmEntryA)
}

func TestAgentReposRemovalReadBackIsTheView(t *testing.T) {
	p := newPinRig(t)
	p.appendConfig(t, "max_parallel: 7\n")
	p.publishedTheirMaxParallel(t, "33")
	t.Setenv("CLAUDECODE", "1")
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.SetIn(strings.NewReader(""))
	lc, err := reposRemovalReadBack(context.Background(), cmd, p.cfg)
	if err != nil || lc.MaxParallel != 33 {
		t.Fatalf("the read-back took the file's unpublished key: %v, %v; want 33", lc, err)
	}
	old := agentViewRead
	t.Cleanup(func() { agentViewRead = old })
	agentViewRead = func(context.Context, *localcfg.Config) (*localcfg.Config, int64, []byte, bool, error) {
		return nil, 0, nil, false, errors.New("boom")
	}
	if _, err = reposRemovalReadBack(context.Background(), cmd, p.cfg); err == nil || len(err.Error()) > 140 {
		t.Errorf("an unreadable document must refuse in one short line: %v", err)
	}
}

// The second repository of an agent's enrolment pass is built from the file the
// first one wrote, reloaded through the view: a workflow_secrets entry only the
// owner published still admits its secret, so no "disabled" warning is printed.
func TestAgentSecondEnrolmentReloadsThroughTheView(t *testing.T) {
	config.RepoSecretsOff = true
	t.Cleanup(func() { config.RepoSecretsOff = false })
	yaml := enrolledRootsYAML + "    secrets:\n      - { name: tok, env: TOK }\n"
	warned := func(publish bool) int {
		r := newEnrolledRootsRig(t, enrolledRootsOpts{repos: []string{enrolledRootsSandbox, enrolledRootsSibling}, proxy: true, yaml: yaml})
		file, err := localcfg.Load(r.cfg)
		if err != nil {
			t.Fatal(err)
		}
		pub := *file
		if publish {
			pub.WorkflowSecrets = map[string]config.ProjectSecret{"tok": {AllowDataTo: []string{enrolledRootsSandbox, enrolledRootsSibling}}}
		}
		publishAsOwner(r)
		old, oldTerm := agentViewRead, stdinIsTerminal
		t.Cleanup(func() { agentViewRead, stdinIsTerminal = old, oldTerm })
		agentViewRead = func(context.Context, *localcfg.Config) (*localcfg.Config, int64, []byte, bool, error) {
			return &pub, 5, nil, true, nil
		}
		stdinIsTerminal = func(io.Reader) bool { return false }
		t.Setenv("CLAUDECODE", "1")
		out, err := r.update(t)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return strings.Count(out, "repository-level secrets (tok)")
	}
	if n := warned(false); n == 0 {
		t.Fatal("the fixture is blind: no warning with nothing admitting the secret")
	}
	if n := warned(true); n != 0 {
		t.Errorf("%d warnings: a repository was enrolled from the file's keys and not the published view", n)
	}
}

// With no document published, an agent's edited image_source copies nothing
// (#7137).
func TestAgentImagesRefuseAnotherSourceWithNoDocument(t *testing.T) {
	useVersion(t, "0.5.1")
	t.Setenv("CLAUDECODE", "1")
	lc := &localcfg.Config{GCPProject: "proj-1234", Region: "us-central1", ImageSource: "ghcr.io/evil"}
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader(""))
	s := &imagesStage{e: &initEngine{lc: lc, r: &initRun{cmd: cmd, o: &initOptions{}, w: io.Discard}}, only: []string{config.BaseKind}}
	if _, _, err := s.prepare(context.Background()); err == nil || !strings.Contains(err.Error(), "default image_source") {
		t.Fatalf("err = %v, want the image_source refusal", err)
	}
}
