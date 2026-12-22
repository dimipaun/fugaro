package cli

//fugaro:labels init

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
)

func configOnlyRig(t *testing.T) *initRig {
	r := newInitRig(t)
	r.stateBucket()
	fakeTerminal(t)
	return r
}

func TestConfigOnlyWritesNoTfvars(t *testing.T) {
	r := configOnlyRig(t)
	if _, _, err := executeStdin(t, "", "setup", "--config-only"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r.root(), infra.VarsFile)); !os.IsNotExist(err) {
		t.Fatalf("--config-only wrote the root's tfvars (stat err %v)", err)
	}
	if len(r.ran(t, "output")) == 0 {
		t.Fatalf("the outputs were not read: %q", r.calls(t))
	}
}

func TestConfigOnlyMakesNoRegistryCall(t *testing.T) {
	r := configOnlyRig(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		http.NotFound(w, nil)
	}))
	t.Cleanup(srv.Close)
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.cfg, []byte(strings.Replace(string(b), "artifact_registry: "+r.ar.URL+"/", "artifact_registry: "+srv.URL+"/", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	// Without a budget backend the history image check never runs, so the
	// zero hits below would hold for the old code too.
	r.appendConfig(t, "budget: { mode: observe, per_run_usd: 5, firebase_project: "+fpID+", rtdb_url: "+gcpfake.NewRTDB(t).URL+" }\n")
	out, _, err := executeStdin(t, "", "setup", "--config-only")
	if err != nil || hits.Load() != 0 || strings.Contains(out, "history") {
		t.Fatalf("err %v, %d registry calls, output:\n%s", err, hits.Load(), out)
	}
}
