package cli

//fugaro:labels sharedcfg

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// withStorageEndpoint gives a project fixture the fake runs bucket the agent's
// view is read from, which holds no document.
func withStorageEndpoint(t *testing.T, f *projectFixture) {
	t.Helper()
	gcs := gcpfake.NewGCS(t)
	b, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Replace(string(b), "endpoints: { firestore:", "endpoints: { storage: "+gcs.URL+"/storage/v1/, firestore:", 1)
	if err := os.WriteFile(f.path, []byte(got), 0o600); err != nil {
		t.Fatal(err)
	}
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
