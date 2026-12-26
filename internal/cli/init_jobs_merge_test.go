package cli

//fugaro:labels layer

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// The installation's jobs setting is the one the layer stage's three-way merge
// publishes (D4091): a key this file did not change takes the published value,
// a key it changed keeps its own, and a conflict or a lost base answers with the
// published layer.
func TestTheInstallationTakesTheJobsSettingFromTheMergedLayer(t *testing.T) {
	const (
		started      = "version: 1\nproject: aurora\ngcp_project: proj-1234\njobs:\n  catalog_check: { paused: false }\n"
		stopped      = "version: 1\nproject: aurora\ngcp_project: proj-1234\njobs:\n  catalog_check: { paused: true }\n"
		stoppedMoved = "version: 1\nproject: aurora\ngcp_project: proj-1234\ndefaults:\n  rigor: { default: critical }\njobs:\n  catalog_check: { paused: true }\n"
		silent       = "version: 1\nproject: aurora\ngcp_project: proj-1234\n"
	)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, tc := range []struct {
		what                   string
		base, local, published string
		lostBase               bool
		want                   bool
	}{
		{"unchanged here, stopped there: the published stop wins", started, started, stopped, false, true},
		{"started here, untouched there: this file wins", stopped, started, stoppedMoved, false, false},
		{"changed on both sides: the published layer answers", silent, started, stopped, false, true},
		{"the base is gone: the published layer answers", started, started, stopped, true, true},
	} {
		t.Run(tc.what, func(t *testing.T) {
			gcs := gcpfake.NewGCS(t)
			b := gcs.Bucket(t, "fugaro-runs-proj-1234")
			base, err := b.Create(context.Background(), config.ReposKey, []byte(tc.base), "application/yaml")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := b.ReplaceIfType(context.Background(), config.ReposKey, []byte(tc.published), "application/yaml", base, nil); err != nil {
				t.Fatal(err)
			}
			old := openRecordBucket
			t.Cleanup(func() { openRecordBucket = old })
			openRecordBucket = func(context.Context, string) (*blobx.Bucket, error) {
				return gcs.Bucket(t, "fugaro-runs-proj-1234"), nil
			}
			lc, err := localcfg.Parse([]byte(catalogProducerLocal))
			if err != nil {
				t.Fatal(err)
			}
			lc.LayerGeneration = strconv.FormatInt(base, 10)
			if tc.lostBase {
				lc.LayerGeneration = "999999999"
			}
			path := localLayerPath(t)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.local), 0o600); err != nil {
				t.Fatal(err)
			}
			spec, err := installOptions(&initOptions{}, lc)
			if err != nil || spec.CatalogCheck == nil {
				t.Fatalf("installOptions: %v", err)
			}
			got, _ := (&initRun{}).publishedJobsPaused(context.Background(), lc, spec)
			if got.CatalogCheck.Paused != tc.want {
				t.Errorf("the installation applies paused %v, want %v", got.CatalogCheck.Paused, tc.want)
			}
		})
	}
}

func TestMergedLayerForJobsFallsBackWhenTheMergeIsInvalid(t *testing.T) {
	const (
		base      = "version: 1\nproject: aurora\ngcp_project: proj-1234\n"
		bad       = base + "jobs:\n  reports: { paused: notabool }\n"
		published = base + "defaults:\n  rigor: { default: critical }\n"
	)
	gcs := gcpfake.NewGCS(t)
	b := gcs.Bucket(t, "fugaro-runs-proj-1234")
	gen, err := b.Create(context.Background(), config.ReposKey, []byte(base), "application/yaml")
	if err != nil {
		t.Fatal(err)
	}
	old := openRecordBucket
	t.Cleanup(func() { openRecordBucket = old })
	openRecordBucket = func(context.Context, string) (*blobx.Bucket, error) {
		return gcs.Bucket(t, "fugaro-runs-proj-1234"), nil
	}
	lc, err := localcfg.Parse([]byte(catalogProducerLocal))
	if err != nil {
		t.Fatal(err)
	}
	p := &layerPlan{local: []byte(bad), published: []byte(published), recorded: strconv.FormatInt(gen, 10)}
	if got := mergedLayerForJobs(context.Background(), lc, p); string(got) != published {
		t.Errorf("an invalid merged layer was used:\n%s", got)
	}
}

// The installation stage reads the layer the update pinned, as the layer stage
// does (R27): a fresh read that moved past the pin must not answer.
func TestTheInstallationTakesTheJobsSettingFromThePinnedLayer(t *testing.T) {
	const (
		started = "version: 1\nproject: aurora\ngcp_project: proj-1234\njobs:\n  catalog_check: { paused: false }\n"
		stopped = "version: 1\nproject: aurora\ngcp_project: proj-1234\njobs:\n  catalog_check: { paused: true }\n"
	)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	lc, err := localcfg.Parse([]byte(catalogProducerLocal))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(localLayerPath(t)); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	old := layerPublishedRead
	t.Cleanup(func() { layerPublishedRead = old })
	layerPublishedRead = func(context.Context, *localcfg.Config, string) ([]byte, int64, bool, error) {
		return []byte(started), 8, true, nil
	}
	spec, err := installOptions(&initOptions{}, lc)
	if err != nil || spec.CatalogCheck == nil {
		t.Fatalf("installOptions: %v", err)
	}
	r := &initRun{pin: &configPin{layerGen: 7, layer: []byte(stopped)}}
	if got, _ := r.publishedJobsPaused(context.Background(), lc, spec); !got.CatalogCheck.Paused {
		t.Error("the installation applied a layer newer than the pinned one")
	}
}
