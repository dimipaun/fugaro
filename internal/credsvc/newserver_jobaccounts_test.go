package credsvc

// The empty job table at NewServer (T8, F13, R6): the three guards that refused
// a deployment with no job account are gone, so a service starts with an empty
// table and with no resolver of its own.

import (
	"io"
	"log/slog"
	"testing"
	"time"
)

// TestServerStartsWithAnEmptyJobTable is T8's red step at NewServer. The table
// the service resolved a run's slug through is gone, so a deployment that holds
// no job account — the first-key case the owner's answer of 2026-12-04 lifted —
// starts rather than being refused, and every run of one is refused at the
// pairing instead. The ticket route needs the repository name from the launcher
// (R2), so nothing is served by a table a deployment never had.
//
// The configuration below reaches NewServer and no further, which is why it is
// built here rather than through the fixture's own service.
func TestServerStartsWithAnEmptyJobTable(t *testing.T) {
	f := newFixtureWith(t, nil)
	// config is one deployment's configuration with no job account in it: every
	// reader NewServer validates. Its auth is the fixture's, because the
	// verifier is validated too.
	config := func() Config {
		return Config{
			Auth:     f.auth,
			Bundles:  &BundleLoader{Source: &scriptedSource{docs: [][]byte{testBundleDoc(t)}}, Now: func() time.Time { return f.now }},
			Policy:   &fakePolicy{},
			State:    newFakeStore(),
			Kills:    &fakeKills{repos: map[string]bool{}},
			DB:       &fakePatcher{nodes: map[string]any{}},
			Probes:   newFakeProbes(),
			Slips:    testSlips(t),
			AuditLog: slog.NewJSONHandler(io.Discard, nil),
			Now:      func() time.Time { return f.now },
		}
	}

	srv, err := NewServer(config())
	if err != nil {
		t.Fatalf("NewServer refused a job table with no row and no resolver of its own: %v", err)
	}
	if len(srv.jobs) != 0 {
		t.Errorf("the service holds %d job rows and the configuration named none", len(srv.jobs))
	}

	// A deployment that hands in a resolver of its own still starts, and keeps
	// that resolver: the table the installation's scope would have read is one
	// this deployment does not have.
	own := config()
	own.Resolver = unservedResolver{}
	srv, err = NewServer(own)
	if err != nil {
		t.Fatalf("NewServer refused a deployment that binds its runs through a resolver of its own: %v", err)
	}
	if _, ok := srv.resolver.(installationResolver); ok {
		t.Error("the service kept the installation's scope over a configuration that handed in a resolver of its own")
	}
}
