package cli

//fugaro:labels update

// update_retired_auth_test.go is RA20's own update test: an installation at the
// previous release whose repository's file still writes the retired
// `auth` converges with one `fugaro update`, and the key is dropped and
// named rather than refused as an unknown field (F12).

import (
	"bytes"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// TestUpdateConvergesWithTheRetiredAuth: the checkout the routing migration
// reads still writes the retired `auth`, as a branch a person has not
// migrated yet does (R3). The key is dropped before every strict decode (RA20,
// F12) and named in the resolution a person reads, so the update converges —
// the migration moves the old value into the table — instead of stopping on a
// field the reader no longer knows.
//
// The red step is the strict decode: before this task the field was a known one
// and the drop was unnecessary; with the field gone and no drop, this file is
// refused as an unknown key and the converge fails.
func TestUpdateConvergesWithTheRetiredAuth(t *testing.T) {
	file := []byte(routingMigrateRepoYAML)
	if got := config.RetiredAuthOf(file); got != "oauth" {
		t.Fatalf("the fixture's file no longer writes the retired agent.auth: %q", got)
	}
	// A branch file: dropped and named, never refused.
	_, res, ps := config.Resolve(file, nil)
	if len(ps) > 0 {
		t.Fatalf("a branch file that writes the retired key is refused: %v", ps)
	}
	var named bool
	for _, n := range res.Retired {
		if n.Path == "agent.auth" {
			named = true
		}
	}
	if !named {
		t.Errorf("the dropped agent.auth is not named in the resolution a person reads: %+v", res.Retired)
	}

	e, path, _ := routingMigrateRig(t, routingMigrateRepoYAML)
	convergeTail(t, e, path, nil)

	once := readFile(t, path)
	written := parseLocalConfigBytes(t, once)
	if _, ok := routingEntryFor(written.ModelRouting, "claude-haiku-4-5"); !ok {
		t.Fatalf("the converge wrote no entry for the model the repository calls: the retired key moved nothing into the table: %+v", written.ModelRouting)
	}

	// The second run, on the file the first one left: nothing changes.
	second, _, _ := routingMigrateRig(t, routingMigrateRepoYAML)
	second.lc = parseLocalConfigBytes(t, once)
	second.path = path
	convergeTail(t, second, path, once)
	if now := readFile(t, path); !bytes.Equal(once, now) {
		t.Errorf("the second update changed a converged installation:\n--- first\n%s\n--- second\n%s", once, now)
	}
}
