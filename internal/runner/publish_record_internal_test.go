package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// earlyRun is publishRun with "lib" already published early, at version, and a
// build that leaves the file "built".
func earlyRun(t *testing.T, version string) (*run, runstore.Publication) {
	t.Helper()
	r := publishRun(t)
	r.wf.Publications[0].Secrets = nil
	r.wf.Publications[0].Version = []string{"echo 2.0.0"}
	r.wf.Publications[0].Build = []string{"touch built"}
	at := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	early := runstore.Publication{Name: "lib", Version: version, Commit: "early", PublishedAt: &at, Status: runstore.PublicationPublished}
	r.rec.Publications = []runstore.Publication{early}
	return r, early
}

// onlyPublication is the one entry the record holds for "lib".
func onlyPublication(t *testing.T, r *run) runstore.Publication {
	t.Helper()
	p, found, err := r.rec.FindPublication("lib")
	if err != nil || !found || len(r.rec.Publications) != 1 {
		t.Fatalf("publications = %+v (%v)", r.rec.Publications, err)
	}
	return p
}

func TestPublishKeepsEarlySameVersion(t *testing.T) {
	r, early := earlyRun(t, "2.0.0")
	r.publish(context.Background())
	if p := onlyPublication(t, r); p != early {
		t.Errorf("publication = %+v, want %+v", p, early)
	}
	if _, err := os.Stat(filepath.Join(r.d.WorkDir, "built")); err == nil {
		t.Error("a version published early was built again")
	}
}

// TestPublishReusesAKeptEarlyEntry: the previous run kept its early entry since
// its final commit gave the same version, so a follow-up at that final commit
// builds nothing. At another commit it builds (D4874).
func TestPublishReusesAKeptEarlyEntry(t *testing.T) {
	for _, tc := range []struct {
		commit, reason string
		want           runstore.PublicationStatus
	}{
		{"abc", "", runstore.PublicationReused},
		{"abc", "the final commit was not published: the version command exited 1", runstore.PublicationPublished},
		{"def", "", runstore.PublicationPublished},
	} {
		r, early := earlyRun(t, "2.0.0")
		prev := &runstore.Record{Version: 1, RunID: "run-1", Outcome: runstore.OutcomeReady, PushedHead: "abc", Publications: r.rec.Publications}
		prev.Publications[0].Reason = tc.reason
		if err := r.d.Store.Sibling("run-1").WriteRecord(context.Background(), prev); err != nil {
			t.Fatal(err)
		}
		r.spec.PreviousRun, r.rec.PushedHead, r.rec.Publications = "run-1", tc.commit, nil
		r.publish(context.Background())
		p := onlyPublication(t, r)
		if p.Status != tc.want || p.Commit != tc.commit || p.Version != "2.0.0" {
			t.Errorf("at %s: publication = %+v, want %s", tc.commit, p, tc.want)
		}
		if tc.want == runstore.PublicationReused && !p.PublishedAt.Equal(*early.PublishedAt) {
			t.Errorf("published at %v, want %v", p.PublishedAt, early.PublishedAt)
		}
	}
}

func TestPublishReplacesEarlyEntry(t *testing.T) {
	for _, status := range []runstore.PublicationStatus{runstore.PublicationPublished, runstore.PublicationFailed} {
		r, early := earlyRun(t, "1.0.0")
		r.rec.Publications[0].Status = status
		r.publish(context.Background())
		if p := onlyPublication(t, r); p.Version != "2.0.0" || p.Commit != "abc" || p.Status != runstore.PublicationPublished ||
			p.PublishedAt == nil || p.PublishedAt.Equal(*early.PublishedAt) {
			t.Errorf("after a %s entry: publication = %+v", status, p)
		}
	}
}

func TestPublishFailedKeepsEarlyEntry(t *testing.T) {
	for _, status := range []runstore.PublicationStatus{runstore.PublicationPublished, runstore.PublicationReused} {
		r, early := earlyRun(t, "1.0.0")
		r.rec.Publications[0].Status, early.Status = status, status
		r.wf.Publications[0].Build = []string{"exit 3"}
		r.publish(context.Background())
		p := onlyPublication(t, r)
		if !strings.Contains(p.Reason, "the final commit was not published") || !strings.Contains(p.Reason, "exited 3") {
			t.Errorf("reason = %q", p.Reason)
		}
		p.Reason = ""
		if p != early {
			t.Errorf("publication = %+v, want %+v", p, early)
		}
	}

	// A failed early publish holds nothing worth keeping.
	r, _ := earlyRun(t, "")
	r.rec.Publications[0] = runstore.Publication{Name: "lib", Status: runstore.PublicationFailed, Reason: "early"}
	r.wf.Publications[0].Build = []string{"exit 3"}
	r.publish(context.Background())
	if p := onlyPublication(t, r); p.Status != runstore.PublicationFailed || p.Version != "2.0.0" || p.Reason != "the build command exited 3" {
		t.Errorf("publication = %+v", p)
	}
}

// TestPublishStepUsesItsArguments: the step runs in the directory, for the
// commit, with the environment and the secret values it is given, and writes
// nothing to the run.
func TestPublishStepUsesItsArguments(t *testing.T) {
	r := publishRun(t)
	r.d.Env, r.env = nil, []string{"WHO=run"}
	r.wf.Publications[0].Secrets[0].File = false
	r.wf.Publications[0].Version = []string{`echo "1.0.0-$WHO"`}
	r.wf.Publications[0].Build = []string{`printf %s "$DEPLOY" > built`}
	dir := t.TempDir()
	step := publishStep{dir: dir, commit: "early", env: []string{"PATH=" + os.Getenv("PATH"), "WHO=step"},
		limit:  func() string { return "was stopped" },
		secret: func(context.Context, config.Secret) (string, error) { return "value-from-the-caller", nil }}
	entries, secretBuilt := r.publishEntry(context.Background(), r.wf.Publications[0], step)
	if len(entries) != 1 || entries[0].Version != "1.0.0-step" || entries[0].Commit != "early" || !secretBuilt {
		t.Fatalf("entries = %+v, secretBuilt = %v", entries, secretBuilt)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "built")); err != nil || string(b) != "value-from-the-caller" {
		t.Errorf("the build wrote %q (%v)", b, err)
	}
	if len(r.rec.Publications) != 0 || r.secretBuild {
		t.Errorf("the step wrote to the run: %+v, secretBuild = %v", r.rec.Publications, r.secretBuild)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	entries, _ = r.publishEntry(ctx, r.wf.Publications[0], step)
	if len(entries) != 1 || entries[0].Status != runstore.PublicationFailed || entries[0].Reason != "the version command was stopped" {
		t.Errorf("entries of a stopped step = %+v", entries)
	}
}
