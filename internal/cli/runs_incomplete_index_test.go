package cli

//fugaro:labels runs

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/runindex"
)

// incompleteIndexRig is an index of five runs plus one bucket run the index
// never folded, which only a bucket read can list.
func incompleteIndexRig(t *testing.T, complete bool) (string, string) {
	t.Helper()
	defer func(old func() time.Time) { lsNow = old }(lsNow)
	at := time.Now().UTC().Truncate(time.Second)
	lsNow = func() time.Time { return at }
	f := newCloudFixture(t)
	fs := gcpfake.NewFirestore(t)
	fs.BuildIndexes()
	rewriteConfig(t, "endpoints: { ", "endpoints: { firestore: "+fs.URL+"/, ")
	rewriteConfig(t, "budget: { ", "budget: { firebase_project: proj-1234, ")
	rig := &stateIndexRig{f: f, fs: fs, history: 5}
	rig.seed(t, at)
	missing := mintRunID(func() time.Time { return at }, time.Hour, "beef")
	seedRun(t, f, missing, "", "", false)
	rig.b = lsLimitFixture(t, f)
	doc := indexSummaryDoc(t, at, 5)
	doc["complete"] = complete
	rig.fs.Set(runindex.SummaryCollection, runindex.SummaryDocument, doc)
	out, _, err := execute(t, "runs", "ls", "--json")
	if err != nil {
		t.Fatal(err)
	}
	return out, missing
}

func TestRunsLsIncompleteIndexReadsBucket(t *testing.T) {
	out, missing := incompleteIndexRig(t, false)
	var got struct {
		Runs []struct {
			RunID string `json:"run_id"`
		} `json:"runs"`
		IndexComplete *bool `json:"index_complete"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Runs) != 6 || got.IndexComplete == nil || *got.IndexComplete {
		t.Fatalf("runs=%d index_complete=%v, want 6 and false (missing %s): %s", len(got.Runs), got.IndexComplete, missing, out)
	}
}

func TestRunsLsCompleteIndexAnswers(t *testing.T) {
	out, _ := incompleteIndexRig(t, true)
	var got lsOut
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Runs) != 5 {
		t.Fatalf("runs=%d, want the index's 5", len(got.Runs))
	}
}
