package cli

//fugaro:labels sharedcfg

import (
	"context"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// withStorageEndpoint gives a project fixture the fake runs bucket the agent's
// view is read from, which holds no document.
func withStorageEndpoint(t *testing.T, f *projectFixture) {
	t.Helper()
	gcs := gcpfake.NewGCS(t)
	// The endpoints are a local key, so the local half is where they are edited
	// and where they would otherwise shadow the edit.
	setConfigJoined(t, f.path, func(s string) string {
		return regexp.MustCompile(`endpoints: \{ ?firestore:`).ReplaceAllString(s, "endpoints: {storage: "+gcs.URL+"/storage/v1/, firestore:")
	})
}

// countLayerReads counts the stages' fresh reads of the published layer.
func countLayerReads(t *testing.T) *int {
	t.Helper()
	n := 0
	old := layerPublishedRead
	t.Cleanup(func() { layerPublishedRead = old })
	layerPublishedRead = func(ctx context.Context, lc *localcfg.Config, url string) ([]byte, int64, bool, error) {
		n++
		return old(ctx, lc, url)
	}
	return &n
}

func TestPublishDuringUpdateChangesNothingItApplies(t *testing.T) {
	p := newPinRig(t)
	n := countLayerReads(t)
	p.update(t)
	if *n != 0 {
		t.Errorf("the layer stages read the bucket %d times after the plan pinned it", *n)
	}
}

func TestLayerRoutingReadsThePin(t *testing.T) {
	p := newPinRig(t)
	n := countLayerReads(t)
	lc, err := localcfg.Load(p.cfg)
	if err != nil {
		t.Fatal(err)
	}
	r := &initRun{o: &initOptions{}, w: io.Discard, lc: lc, pin: &configPin{layerGen: p.layerGen, layer: []byte(testProjectLayer)}}
	(&initEngine{r: r, lc: lc}).rewriteTheLayer(context.Background())
	if *n != 0 {
		t.Errorf("the retired-key rewrite read the bucket %d times with a pin held", *n)
	}
}

func TestPolicyStepPublishesOnlyThePinnedGeneration(t *testing.T) {
	p := newPinRig(t)
	p.appendConfig(t, "max_parallel: 10\n")
	theirs := []byte(strings.Replace(string(p.projectBytes), "max_parallel: 20", "max_parallel: 30", 1))
	old := projectPublishRace
	t.Cleanup(func() { projectPublishRace = old })
	moved := false
	projectPublishRace = func(context.Context, *blobx.Bucket) {
		if !moved {
			moved = true
			p.moveProject(t, theirs)
		}
	}
	all := p.update(t)
	if !strings.Contains(all, pinMovedLine) {
		t.Errorf("the policy step did not leave the publish owed in one line:\n%s", all)
	}
	data, _, err := p.bucket.Read(context.Background(), "fugaro/project-config.yaml")
	if err != nil || string(data) != string(theirs) {
		t.Errorf("the policy step wrote over a moved document: %v\n%s", err, data)
	}
}

func TestAgentPinDoesNotReadTheLayerThroughTheAgentsBucket(t *testing.T) {
	p := newPinRig(t)
	r, _ := agentRun(t, p)
	if err := r.pinConfig(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.pin != nil && r.pin.layerGen != 0 {
		t.Errorf("an agent session pinned the layer through its own bucket: %+v", r.pin)
	}
}

func TestAgentPolicyPublishBuildsFromThePulledDocument(t *testing.T) {
	p := newPinRig(t)
	p.appendConfig(t, "max_parallel: 10\n")
	t.Setenv("CLAUDECODE", "1")
	lc, err := localcfg.Load(p.cfg)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := agentPolicyView(context.Background(), lc, &out); err != nil {
		t.Fatal(err)
	}
	if lc.MaxParallel != 20 || !strings.Contains(out.String(), "max_parallel") || !strings.Contains(out.String(), "fugaro apply") {
		t.Errorf("the node is not built from the pulled document (max_parallel %d): %q", lc.MaxParallel, out.String())
	}
}

// pinnedMigrationRig is the policy stage of an update that pinned a project
// config, over a node the local config would change.
func pinnedMigrationRig(t *testing.T, node map[string]any) (*migrationRig, *projectFixture) {
	t.Helper()
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), node)
	h := newMigrationRig(t, f, &initOptions{})
	h.s.e.r.pin = &configPin{projectGen: 7}
	return h, f
}

func TestPolicyMovedMidRunIsOwed(t *testing.T) {
	h, f := pinnedMigrationRig(t, staleBudgetNode())
	if err := h.check(); err != nil {
		t.Fatal(err)
	}
	f.db.Set(projectpolicy.PathShared(), staleBudgetNodeAt(7))
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("a node that moved mid-update failed the update: %v\n%s", err, out)
	}
	if !strings.Contains(out, policyMovedLine) || len(policyMovedLine) > 140 {
		t.Errorf("the owed step is not named in one line:\n%s", out)
	}
	if got := nodeCeiling(t, f); got != 7 {
		t.Errorf("the update wrote over the other writer's node: ceiling %v", got)
	}
}

func TestRefusedPulledRaiseLeavesOnlyPolicyOwed(t *testing.T) {
	old := selfCommand
	selfCommand = func() string { return "fugaro" }
	t.Cleanup(func() { selfCommand = old })
	h, f := pinnedMigrationRig(t, staleBudgetNodeAt(3))
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("a pulled raise with no terminal failed the update: %v\n%s", err, out)
	}
	if !strings.Contains(out, "a widening needs a terminal; run fugaro update at a terminal") {
		t.Errorf("the owed step is not named in one line:\n%s", out)
	}
	if got := nodeCeiling(t, f); got != 3 {
		t.Errorf("the raise was written with no terminal: ceiling %v", got)
	}
	if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
		t.Errorf("the node is at version %d, want the migration written: %d", got, projectpolicy.Version)
	}
	h2 := newMigrationRig(t, f, &initOptions{})
	if st, err := h2.s.Check(context.Background()); err != nil || st.State != initflow.Todo {
		t.Errorf("a later check does not show the policy step owed: %v %v", st, err)
	}
}

func TestPulledCeilingRaiseMeetsTheLooseningCheck(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNodeAt(3))
	h := newMigrationRig(t, f, &initOptions{})
	h.s.e.r.pin = nil // no pulled document: the loosening check alone keeps the raise off the node
	if out, err := h.apply(t, true); err != nil {
		t.Fatalf("a ceiling raise with no terminal failed the update: %v\n%s", err, out)
	}
	if got := nodeCeiling(t, f); got != 3 {
		t.Errorf("the raise was written with no terminal: ceiling %v", got)
	}
}

func TestPlainUpdateLeavesNothingOwed(t *testing.T) {
	h, f := pinnedMigrationRig(t, staleBudgetNodeAt(5))
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "fugaro apply") {
		t.Errorf("an update with nothing refused left a step owed:\n%s", out)
	}
	_ = f
}

// The policy step's own document publish is on the pinned generation: with a
// different key moved in the bucket it would otherwise merge and write.
func TestPolicyStepDocumentPublishIsOnThePin(t *testing.T) {
	p := newPinRig(t)
	p.appendConfig(t, "max_parallel: 10\n")
	lc, err := localcfg.Load(p.cfg)
	if err != nil {
		t.Fatal(err)
	}
	lc.Build.ServiceAccount = ""
	if lc.RegistryHost == "" {
		lc.RegistryHost, _ = infra.RegistryHost(lc)
	}
	r := &initRun{o: &initOptions{}, w: io.Discard, lc: lc, pin: &configPin{projectGen: p.projectGen, project: p.projectBytes}}
	moved := p.moveProject(t, []byte(string(p.projectBytes)+"update_check: false\n"))
	s := newPolicyMigrateStage(&initEngine{r: r, lc: lc})
	res, err := s.publishDocument(context.Background())
	if err != nil || res.Written {
		t.Fatalf("the policy step published past its pin: written=%v err=%v", res.Written, err)
	}
	if _, gen, _ := p.bucket.Read(context.Background(), infra.ProjectConfigObject); gen != moved {
		t.Errorf("the bucket moved from generation %d to %d", moved, gen)
	}
	if len(r.res.Warnings) == 0 || r.res.Warnings[len(r.res.Warnings)-1] != pinMovedLine {
		t.Errorf("the owed step is not named: %v", r.res.Warnings)
	}
}
