package cli

import (
	"path/filepath"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runindex"
)

func zzSharedNode() map[string]any {
	n := currentNode()
	n["profiles"] = map[string]any{
		projectpolicy.DefaultProfileName: map[string]any{
			"provider": "github", "cpu": 4, "memory": "8Gi", "timeout_class": "6h",
			"allow_repos": []string{"github/acme/app"},
		},
	}
	return n
}

func TestZZDebugRepeat(t *testing.T) {
	r := newConvergeRig(t, zzSharedNode())
	r.fs.SetDatabase("us-east5")
	r.fs.Set(runindex.SummaryCollection, runindex.SummaryDocument, map[string]any{"version": int64(runindex.Version), "complete": true})
	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	for i := 1; i <= 2; i++ {
		if out, errOut, err := executeStdin(t, "aurora\n", "update"); err != nil {
			t.Fatalf("settle %d: %v\n%s\n%s", i, err, out, errOut)
		}
	}
	tfBefore := len(noopTerraformCalls(t, r.initRig))
	runBefore := len(r.run.Requests())
	gcsBefore, rtdbBefore := len(r.gcs.Requests()), len(r.db.Requests())

	currentRelease(t)
	fakeTerminal(t)
	isolateGateCredentials(t)
	out, errOut, err := executeStdin(t, "aurora\n", "update")
	if err != nil {
		t.Fatalf("repeat: %v\n%s\n%s", err, out, errOut)
	}
	for i, c := range noopTerraformCalls(t, r.initRig)[tfBefore:] {
		t.Logf("TF %d root=%s args=%v", i, filepath.Base(c.Dir), c.Args)
	}
	for _, rq := range r.run.Requests()[runBefore:] {
		if rq.Method != "GET" {
			t.Logf("RUN %s %s", rq.Method, rq.Path)
		}
	}
	for _, rq := range r.gcs.Requests()[gcsBefore:] {
		if rq.Method != "GET" {
			t.Logf("GCS %s %s", rq.Method, rq.Path)
		}
	}
	for _, rq := range r.db.Requests()[rtdbBefore:] {
		if rq.Method != "GET" {
			t.Logf("RTDB %s %s body=%.100s", rq.Method, rq.Path, rq.Body)
		}
	}
	t.Logf("OUT %s", out)
}
