package cli

//fugaro:labels update

import (
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// markSwitchRepoVertex writes the flag `fugaro update --repo` publishes for a
// repository whose document authenticates through Vertex AI
// (localcfg.Repo.Vertex), which is where the installation door reads the auth
// of an entry whose document it does not hold: the backfill walks the local
// config alone, and for a console machine's entry — no checkout of that
// repository anywhere — this flag is the only record of the auth there is.
func markSwitchRepoVertex(t *testing.T, r *initRig, name string) {
	t.Helper()
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	entry := "  " + name + ": {"
	if !strings.Contains(string(b), entry) {
		t.Fatalf("the rig's local config holds no entry for %s:\n%s", name, b)
	}
	written := strings.Replace(string(b), entry, entry+" vertex: true,", 1)
	if err := os.WriteFile(r.cfg, []byte(written), 0o600); err != nil {
		t.Fatal(err)
	}
	if lc, err := localcfg.Load(r.cfg); err != nil || !lc.Repos[name].Vertex {
		t.Fatalf("the vertex flag the helper wrote does not read back (err %v): the fixture is not the state this test starts from", err)
	}
}
