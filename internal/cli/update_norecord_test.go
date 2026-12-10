package cli

//fugaro:labels update

// The repository auth record `fugaro update` used to write
// (creds/repoauth/<slug>, B2.3 of docs/secrets-brokering, D2070 (a)) is gone:
// the credentials service serves a Claude call an account where the bundle
// holds one and the key otherwise, and nothing a repository recorded decides
// it. What this release owes is that the ONE command the user runs leaves no
// such node — and, above all, that it deletes none that a run in flight may
// still read, which is what makes a leftover node in an installation harmless.

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/runstore"
)

// repoAuthPath is the node a release behind wrote for one repository's runs
// (creds/repoauth/<slug>). This release neither writes nor reads it, so the
// path is spelled here rather than by a helper internal/creds no longer has.
func repoAuthPath(slug string) string { return "creds/repoauth/" + slug }

// TestTheOldRecordIsNoLongerWritten (X4, F42): `fugaro update` writes no
// creds/repoauth/<slug> record, and the one a release behind left in the
// database is still there afterwards, node for node — nothing reads it any
// more, so removing it would be an operation on a run in flight for no gain.
// The update's note loses MG3's line with the write: a run whose image predates
// the routing table is no longer said to resolve from a record this release
// does not write (X1's gate keeps an image old enough to need the record from
// launching at all).
func TestTheOldRecordIsNoLongerWritten(t *testing.T) {
	prev := records
	t.Cleanup(func() { records = prev })
	r := newConvergeRig(t, v7Node())
	startRunInFlight(t, r)
	// The run's own record, naming an image built long before the routing table:
	// the image a run in flight has to carry for MG3's line to fire, which this
	// release no longer prints.
	built := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	data, err := json.Marshal(&runstore.Record{
		Version: 1, RunID: inFlightRunID, Repo: "acme/app", Workflow: "app",
		Status: runstore.StatusRunning, Stage: "implement", Outcome: runstore.OutcomeNone,
		Image: &runstore.ImageInfo{BuiltAt: &built, BakedCommit: "0123456789abcdef"},
	})
	if err != nil {
		t.Fatalf("encoding the run's record: %v", err)
	}
	slug := mustSlug("github", "acme/app")
	records["runs/"+slug+"/"+inFlightRunID+"/result.json"] = string(data)

	// A leftover of the shape a release behind wrote, in another repository's
	// name: the converge of this one must leave it exactly as it is.
	leftover := map[string]any{"version": 1, "auth": "cascade"}
	other := mustSlug("github", "acme/other")
	r.db.Set(repoAuthPath(other), leftover)

	note := inFlightLine(t, convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"}))

	if strings.Contains(note, "old access record") {
		t.Errorf("the note names the old access record over a run whose image predates the table: this release writes none, so nothing resolves from it:\n%s", note)
	}
	if v := r.db.Value(repoAuthPath(slug)); v != nil {
		t.Errorf("%s exists after `fugaro update` (%v): the service decides from the call's own verified identity what a repository's runs go out on, and nothing reads this node", repoAuthPath(slug), v)
	}
	if got := r.db.Value(repoAuthPath(other)); got == nil {
		t.Errorf("%s is gone after `fugaro update`: this release deletes no record, so a run in flight still reads the one it was launched under", repoAuthPath(other))
	}
}
