package cli

//fugaro:labels update

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
)

const gradesLayerYAML = "version: 1\nproject: aurora\ngcp_project: proj-1234\ndefaults:\n  model_grades:\n    strong:\n      model: anthropic/claude-sonnet-5.5\n"

// TestLayerReadNamesFugaroUpdateForGrades: reading a layer that still holds
// grades warns once, naming fugaro update.
func TestLayerReadNamesFugaroUpdateForGrades(t *testing.T) {
	fl, err := findLayer(context.Background(), getenvOS, []byte("project: aurora\ngcp_project: proj-1234\n"), nil,
		layerOptions{Data: []byte(gradesLayerYAML), Where: "the layer"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fl.Note, "model_grades") || !strings.Contains(fl.Note, "update") {
		t.Errorf("note = %q, want it to name model_grades and update", fl.Note)
	}
}

// TestUpdateRemovesGradesFromTheLayerFile: update migrates the layer file's
// grades and leaves no defaults.model_grades in it.
func TestUpdateRemovesGradesFromTheLayerFile(t *testing.T) {
	r, _, path := noNodeGradesRig(t, "", gradesLayerYAML)
	// The rig's fake record bucket forgets what a publish wrote; the file
	// bucket the rig's bucket_url names is the one the layer stage reads back.
	prev := openRecordBucket
	openRecordBucket = blobx.Open
	t.Cleanup(func() { openRecordBucket = prev })
	convergeOn(t, r, nil)
	wantNoGradesAnywhere(t, r, path)
	wantGradeEngine(t, convergeNode(t, r).Engines, "grade-strong", "anthropic/claude-sonnet-5.5", 10)
}
