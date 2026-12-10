package cli

//fugaro:labels imagecheck

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/testutil"
)

func cloneOf(t *testing.T, files map[string]string) *imagecheck.GitTree {
	t.Helper()
	testutil.IsolateGit(t)
	remote := testutil.NewRemote(t, files)
	tree, err := imagecheck.Clone(context.Background(), imagecheck.CloneOptions{URL: remote, Branch: "main", Dir: filepath.Join(t.TempDir(), "repo")})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// TestLocalImageCheckReadsHeadStrictly: fugaro image check (run from a
// checkout, no --job) passes readHeadConfig the operator's own lc and a
// strict layerOptions{} (runImageCheckLocal), unlike the copy the check job
// read: it reads the project's own published layer fresh, the same way
// fugaro validate or fugaro run would, not a lenient, cache-only fallback.
//
// Mutation (run, restore): change runImageCheckLocal's
// readHeadConfig(ctx, tree, lc, layerOptions{}) call to pass nil and
// layerOptions{Lenient: true} instead, and this test fails: with no cache
// populated, the minimal file can no longer resolve its implicit workflow
// from the published layer.
func TestLocalImageCheckReadsHeadStrictly(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	env := fileEnv(t, f)
	tree := cloneOf(t, map[string]string{"fugaro.yaml": minimalAnchored})
	ctx := context.Background()
	rf, err := readHeadConfig(ctx, tree, env.lc, layerOptions{})
	cfg := rf.Cfg
	if err != nil || cfg.Workflows[config.ImplicitWorkflow].Commands.Test != "sh test.sh" {
		t.Fatalf("cfg %+v, %v", cfg, err)
	}
}
