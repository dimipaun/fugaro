package cli

// update_tail_noop_test.go is NU5's door-level test (D3464, F5): an update run
// a second time over the installation the run before it left writes nothing.
//
// A repeat run is what a person runs after every CLI upgrade, and what D3464
// makes cost under a minute: the stages skip by fingerprint (NU1, NU2) and the
// tail steps of initEngine.outcome are what is left. Every one of those steps
// is a no-op when the world is already what it derives — the roster the admin
// list is derived from has not moved, the runs all have their summaries, the
// located things are where the config already says they are — so a step that
// writes anyway is a write nobody asked for, and the one this test was written
// for is the object the intake reads, which an update rewrote with the bytes it
// already held (F5).
//
// It measures the world rather than the code: what a step writes is a fact of
// the installation (a bucket object, a database node, a document, a config
// file), so what the test holds is that every one of them is exactly as the
// previous run left it — the same bytes, and, for a file, the same file, which
// is what catches a rewrite that lands identical bytes (the file driver writes
// a new file and renames it into place, so an object written again is a
// different file). The second run's own calls are read from the fakes' request
// logs as well, so a write this snapshot cannot see — a byte-identical one to a
// database — is a failure too, with the two writes a repeat run does make
// named below.

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/runindex"
)

// TestRepeatTailStepsWriteNothing: the second `fugaro update` leaves the
// installation exactly as the first one left it.
//
// The fixture is the converge fixture brought all the way up first, with the
// two things it is deliberately not — a Firebase project whose Firestore
// database exists, which newFBRig removes because a fresh project has none, and
// a run index whose summary the history job has written — settled before that
// run, because the run this test measures has to start from an installation
// with nothing left to do: a rebuild of the index would cover the tail steps'
// own answer with the walk's.
//
// The failure this pins is silent: a step that rewrites what it already wrote
// looks like any other run. What it costs is the whole point of D3464 — a
// second `fugaro update` that is over in seconds — and, for the admin list, an
// object the intake reads replaced under it for no reason at all.
func TestRepeatTailStepsWriteNothing(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	r.fs.SetDatabase("us-east5")
	r.fs.Set(runindex.SummaryCollection, runindex.SummaryDocument, map[string]any{"version": int64(runindex.Version), "complete": true})
	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	// The first run pins the job images after it stamps the root's fingerprint,
	// so the next run stamps it once more; the run measured is the one after.
	if _, errOut, err := executeStdin(t, "aurora\n", "update"); err != nil {
		t.Fatalf("the settling run stopped (exit %d):\n%s", ExitCode(err), errOut)
	}

	before := readNoopWorld(t, r)
	marks := noopMarks(r)
	built := len(r.builder.specs)

	currentRelease(t)
	fakeTerminal(t)
	isolateGateCredentials(t)
	out, errOut, err := executeStdin(t, "aurora\n", "update")
	if err != nil {
		t.Fatalf("the repeat run stopped (exit %d), so the installation needs a second command:\n%s\n%s", ExitCode(err), out, errOut)
	}

	noopWorldSame(t, before, readNoopWorld(t, r))
	noopWritesOnlyTheRepositoryRecords(t, marks, out)
	if now := len(r.builder.specs); now != built {
		t.Errorf("the repeat run submitted %d job image build(s) to Cloud Build: a build is the write this run has least reason to make\n%s", now-built, out)
	}
}

// noopFile is one file a step can write: what it holds, and which file it is.
// The pair is what tells a step that left an object alone from one that wrote
// the bytes it already held and left an identical one behind.
type noopFile struct {
	fi   os.FileInfo
	data string
}

// noopWorld is everything a tail step of the converge can write. The runs
// bucket is where the steps' derived objects land (the admin list), the local
// config tree is where the machine's own record of the installation lives
// (the located things), and the two database surfaces are read whole — the
// budget database as one document, and the run index's summary, which the
// index's own steps move.
type noopWorld struct {
	files map[string]noopFile
	rtdb  string
	rules string
	index string
}

// readNoopWorld reads the installation as it stands.
func readNoopWorld(t *testing.T, r *convergeRig) noopWorld {
	t.Helper()
	w := noopWorld{files: map[string]noopFile{}}
	raw, err := json.Marshal(r.db.Value(""))
	if err != nil {
		t.Fatal(err)
	}
	w.rtdb = string(raw)
	w.rules = string(r.db.Rules())
	w.index = fmt.Sprint(r.fs.Value(runindex.SummaryCollection, runindex.SummaryDocument))
	w.walk(t, strings.TrimPrefix(projectConfigOf(t, r).BucketURL(), "file://"), "bucket")
	w.walk(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro"), "config")
	return w
}

// walk records every file under root, with its bytes.
func (w noopWorld) walk(t *testing.T, root, label string) {
	t.Helper()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		st, err := os.Stat(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		w.files[label+"/"+filepath.ToSlash(rel)] = noopFile{fi: st, data: string(data)}
		return nil
	})
	if err != nil {
		t.Fatalf("reading %s at %s: %v", label, root, err)
	}
}

// noopWorldSame fails on every difference between two readings of the world,
// and on every rewrite: a file that is not the file the previous run left is
// one this run wrote, whatever it wrote into it.
func noopWorldSame(t *testing.T, before, after noopWorld) {
	t.Helper()
	for _, c := range []struct{ what, was, now string }{
		{"the budget database", before.rtdb, after.rtdb},
		{"the deployed security rules", before.rules, after.rules},
		{"the run index's summary", before.index, after.index},
	} {
		if c.was != c.now {
			t.Errorf("the repeat run changed %s:\n%s\nwant:\n%s", c.what, c.now, c.was)
		}
	}
	for name, was := range before.files {
		now, ok := after.files[name]
		if !ok {
			t.Errorf("the repeat run deleted %s", name)
			continue
		}
		if was.data != now.data {
			t.Errorf("the repeat run changed %s:\n%s\nwant:\n%s", name, now.data, was.data)
			continue
		}
		if !noopSameFile(was.fi, now.fi) {
			t.Errorf("the repeat run rewrote %s with the bytes it already held: a step that has nothing to change writes nothing (D3464)", name)
		}
	}
	for name := range after.files {
		if _, ok := before.files[name]; !ok {
			t.Errorf("the repeat run wrote %s, which the run before it did not leave", name)
		}
	}
}

// noopSameFile reports whether two readings of one path are the same file left
// where it was: the same file, and one nothing has written to since (a writer
// that opens a file and rewrites it in place moves its modification time
// without replacing it).
func noopSameFile(was, now os.FileInfo) bool {
	return os.SameFile(was, now) && was.ModTime().Equal(now.ModTime())
}

// noopMark is how far each fake had answered when the repeat run started. What
// the run asks them next is read from there: a GET is the read every step
// makes, and anything else is a write — except the two records of a repository's
// own credentials, `creds/workflowsecrets/<slug>` and `creds/repoauth/<slug>`,
// which the repository stage rewrites on every run it plans (init.go's initRepo
// calls writeWorkflowSecrets and writeRepoAuth from the plan it just took).
// Those two are a stage's writes and not a tail step's — the stage plans the
// repository's root on every run (F2), which is what NU1 and NU2 are for — and
// both land the bytes the world above already holds.
type noopMark struct {
	srv  *gcpfake.Server
	from int
}

// noopMarks records where the repeat run starts in every fake's log.
func noopMarks(r *convergeRig) []noopMark {
	var out []noopMark
	for _, s := range []*gcpfake.Server{r.db.Server, r.gcs.Server, r.ar.Server, r.iam.Server, r.crm.Server,
		r.run.Server, r.sm.Server, r.logs.Server, r.sched.Server, r.su.Server, r.fs.Server,
		r.rules.Server, r.billing.Server, r.fbdb.Server, r.idt.Server, r.keys.Server} {
		if s != nil {
			out = append(out, noopMark{srv: s, from: len(s.Requests())})
		}
	}
	return out
}

// noopWritesOnlyTheRepositoryRecords fails on every write the repeat run made
// that is not one of the two records a stage's own plan writes or the door's
// own update lease. The lease is the run's and not a step's: it is taken before
// the first stage and given back after the last, and a run that finds nothing
// to do takes it like any other (UP1b, the plan's own exception for it).
func noopWritesOnlyTheRepositoryRecords(t *testing.T, marks []noopMark, out string) {
	t.Helper()
	for _, m := range marks {
		for _, rq := range m.srv.Requests()[m.from:] {
			if !noopWrite(rq) || leaseWrite(rq) {
				continue
			}
			if strings.HasPrefix(rq.Path, "/creds/workflowsecrets/") || strings.HasPrefix(rq.Path, "/creds/repoauth/") {
				continue
			}
			t.Errorf("the repeat run wrote %s %s (body %.120s): a tail step with nothing to change writes nothing (D3464)\n%s",
				rq.Method, rq.Path, rq.Body, out)
		}
	}
}

// noopWrite is whether a call changes a fake's state: PUT, PATCH and DELETE,
// and POST, which every create of the APIs these fakes stand for is — with the
// one read Fugaro makes with a POST excluded, the Firebase stage's probe of the
// caller's own rights over the project (CanMakeIAMChanges).
func noopWrite(rq gcpfake.Request) bool {
	if strings.Contains(rq.Path, ":testIamPermissions") {
		return false
	}
	switch rq.Method {
	case "PUT", "PATCH", "DELETE", "POST":
		return true
	}
	return false
}
