package cli

//fugaro:labels init

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
	"github.com/dimipaun/fugaro/internal/task"
)

// init_retire_managed_test.go: plain `fugaro update` on a MANAGED project
// retires the repository's own derived addresses by itself — no prompt, no
// typed confirmation, no `--retire` (issue #1794, the owner's ruling of
// 2026-11-06, and CLAUDE.md's HARD RULE that `fugaro update` is the whole
// upgrade). The retirement's own flow is pinned by init_retire_test.go; what
// these tests are for is the one difference a managed project makes — who
// confirms — and, in the same breath, everything it does NOT change: an
// unmanaged project, an agent's session, and any address that holds data.
//
// Every one of them runs the command the user runs, `fugaro update` in the
// checkout, which is the converge. That is not a shortcut: the retirement is
// reached by the Repository stage's repoEngine call, and the managed gate is
// read by the converge alone — `update --repo` is the repo engine's own door
// and reads no mark at all, so a retirement there can never be the managed
// project's own. The rig is built for the other door, so the three things the
// converge needs and the repo engine does not have are added below: the
// repository's secrets stored (its secrets step runs before the repository
// one), a fake Cloud Build (the converge's own image step builds), and the
// credentials an audit record is written with isolated.
//
// The build is scripted rather than left to fail, and the run therefore goes
// all the way through: the person at the rig's fake terminal confirms the
// billable first build with nothing typed (T7), the re-plan that follows it
// finds the root settled, and the retirement's last step — the API delete of
// the orphaned job, which comes after every apply by design (init.go's step
// 7b) — is reached and recorded. A rig without the builder stops at the
// submit, before that step, and the tests would read a retirement that never
// finished.
//
// The re-plan is scripted apart from the retirement's own, because the fake
// terraform answers every invocation of a key from the same script and the
// retirement's plan is not what a root whose deletes have applied shows: the
// second plan is the one the world the retirement left makes. Nothing in the
// rig writes that world — the fake applies nothing — so what the re-plan
// finds is a repository with no changes left, which is the answer the
// converge's own repository root has everywhere else (repoReady, and the
// checkout upgrade's rig): the plan before the images are built is the
// retirement's, and this is the one after them.
func newManagedRetireRig(t *testing.T, o retireOpts) *retireRig {
	t.Helper()
	useFakeBuilder(t)
	r := newRetireRig(t, o)
	r.managedRuns(t, initProjectName, initProject)
	isolateGateCredentials(t)
	storedRepoSecrets(t, r)
	r.script["plan@repo"] = []map[string]any{{"exit": 2}, {"exit": 0}}
	r.save(t)
	return r
}

// storedRepoSecrets gives the rig's repository the values its jobs mount,
// carrying this installation's own marks: without them a plain `fugaro
// update` stops at its secrets step, before the repository stage these tests
// are about. The marks are the same on an unmanaged project — the gate's read
// is what makes a run a managed one, not a container's labels.
func storedRepoSecrets(t *testing.T, r *retireRig) {
	t.Helper()
	slug, err := task.Slug("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"bitbucket-token", "claude-oauth-token"}
	if r.auth == "api-key" {
		// The model credential an api-key repository's job mounts: the secrets
		// stage reads the mounts the configuration declares, so the rig has to
		// store the one the checkout names.
		names = []string{"bitbucket-token", config.AnthropicSecret}
	}
	for _, name := range names {
		r.sm.Seed(gcp.SecretID(slug, name), map[string]string{
			gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: r.label, gcp.LabelSecret: name,
		}, []byte("v"))
	}
}

// retirementRecords are the audit records of the retirement's own document.
// The converge judges other documents too (the installation root's plan is
// one), and what these tests are about is the admission of this one, so the
// records are told apart by the rules the retirement ran: they are the only
// ones that say "derived", which is the word the ruling turns on and the cover
// of the embedded roots never uses for a plan that deletes.
func retirementRecords(t *testing.T, r *retireRig) []managedmode.AuditRecord {
	t.Helper()
	var out []managedmode.AuditRecord
	for _, rec := range audits(t, r.initRig) {
		if strings.Contains(strings.Join(rec.Rules, " "), "derived") {
			out = append(out, rec)
		}
	}
	return out
}

// repoSteps are the REPOSITORY root's own terraform steps, in order, "state
// rm" as one. The converge runs the installation's terraform in the same fake
// and in the same run, so an order read off the whole log would compare two
// roots' steps; the fake logs the working directory, and the root's workdir is
// the one named after it (infra.Workdir.Root).
func (r *retireRig) repoSteps(t *testing.T) []string {
	t.Helper()
	f, err := os.Open(r.log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []string
	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 1<<20), 1<<24)
	for s.Scan() {
		var c struct {
			Args []string `json:"args"`
			Dir  string   `json:"dir"`
		}
		if err := json.Unmarshal(s.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		if filepath.Base(c.Dir) != "repo" || len(c.Args) == 0 {
			continue
		}
		name := c.Args[0]
		if name == "state" && len(c.Args) > 1 {
			name += " " + c.Args[1]
		}
		out = append(out, name)
	}
	return out
}

// after is the first step of sub strictly after from, or -1. The repository
// root plans for other reasons before the retirement does (the run's own
// ordinary plan), so the retirement's plan is the one after its state removal.
func after(steps []string, from int, sub string) int {
	if from < 0 {
		return -1
	}
	for i := from + 1; i < len(steps); i++ {
		if steps[i] == sub {
			return i
		}
	}
	return -1
}

// retirementOrder is the repository root's own state removal, then the plan it
// makes possible, then the apply, and it is the whole reason the state removal
// exists: the plan in between is the one no apply could make before it.
func retirementOrder(t *testing.T, r *retireRig, text string) (int, int, int) {
	t.Helper()
	steps := r.repoSteps(t)
	rm := slices.Index(steps, "state rm")
	plan, apply := after(steps, rm, "plan"), -1
	if plan != -1 {
		apply = after(steps, plan, "apply")
	}
	if rm == -1 || plan == -1 || apply == -1 {
		t.Fatalf("the repository root's steps %v have no state rm -> plan -> apply\n%s", steps, text)
	}
	return rm, plan, apply
}

// noRetirementRan is the whole of "nothing happened": the retirement's own
// state removal, its apply and the API delete, and the three lines that are
// printed only when it runs. No other step of the converge makes any of them
// (the state removal is the retirement's alone, and so is a job delete), so a
// retirement that must not run is pinned by their absence.
func noRetirementRan(t *testing.T, r *retireRig, text string) {
	t.Helper()
	if calls := r.ran(t, "state rm"); len(calls) != 0 {
		t.Errorf("state rm ran: %v", calls)
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 0 {
		t.Errorf("deletes attempted: %v", deletes)
	}
	for _, want := range []string{
		"nothing was destroyed",
		"the plan above is the retirement's",
		"deleted the orphaned Cloud Run job",
	} {
		if strings.Contains(text, want) {
			t.Errorf("the retirement ran (%q):\n%s", want, text)
		}
	}
}

// flatten is the recorded terraform calls as lines, so a test asserts about
// the arguments of every one of them at once.
func flatten(calls [][]string) []string {
	var out []string
	for _, c := range calls {
		out = append(out, strings.Join(c, " "))
	}
	return out
}
