package cli

// DG4 (D3427, D3430, D3431, D3450, D3421): deletes by class, end to end.
//
// One `fugaro update` in a managed project, with a run in flight, and what it
// does with every kind of removal a plan can carry: the recreatable ones it
// destroys itself, the irreplaceable ones it refuses, and the job a person's
// run is executing on it leaves alone until that run has finished. Nothing here
// is a unit of the class table -- those are internal/infra/tf's -- and the only
// confirmations a managed converge asks are the retirement's own.
//
// TWO sessions, because the tree has two answers about the retirement. A whole
// root is retired through a typed confirmation (init_retire.go's retireConfirm:
// the person types the project's name), and a session that cannot type -- a
// coding agent's, --json, a pipe -- is told in one line that the root waits for
// a later update. The acceptance's first two bullets ("an agent's `update` ...
// retires an orphaned repository root", "applies a plan that replaces an idle
// job and destroys a registry") are therefore pinned in the terminal session,
// which is the session that makes them, and the agent's session pins what it
// does instead: both roots named, nothing of either removed, the converge's own
// plan applied. An agent's session retiring nothing is a gap against D3425
// ("retirement is automatic for everyone", docs/ground-rules/reconciliation.md,
// the §A row for `--retire`); it is reported in the pull request, not fixed
// here, because this task adds a test.
//
// The reading of "a plan that replaces an idle job and destroys a registry" is
// the update's own two applies: the converge's, whose plan replaces the runner
// job (an idle one -- the job a run is executing on is the sibling's), and the
// retired root's destroy plan, whose document deletes that root's registry
// (F18: a retired whole root takes its registry with it, and DG3 took the
// module's `prevent_destroy` away). It is the retirement's own plan and not the
// installation's, because the installation's cover still refuses a registry
// delete as D1551's type question reads it (tf.RefusesRemovalType): what admits
// the retirement's addresses is DG0's class table, before any cover is asked.

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend"
)

// TestGroundRulesUpdateEndToEnd is DG4's acceptance: one update per case, each
// one the whole of what its case reads.
func TestGroundRulesUpdateEndToEnd(t *testing.T) {
	t.Run("one update at a terminal retires the orphaned root, replaces an idle job, destroys its registry and defers the running root", func(t *testing.T) {
		const repo, sibling = enrolledRootsSandbox, enrolledRootsSibling
		r := endToEndRig(t, sibling, repo)
		out, err := r.update(t)
		if err != nil {
			t.Fatalf("one fugaro update did not do all of it: %v\n%s", err, out)
		}
		_, lg := onlyLog(t, "update")
		slug := r.slug[repo]

		// Bullet 1: the orphaned root is retired -- the jobs deleted through
		// the API, the secret container out of Terraform's state and never
		// deleted.
		for _, want := range []string{
			"⚠ This change retires",
			"deleted the orphaned Cloud Run job " + enrolledJobName(slug),
			"deleted the orphaned Cloud Run job " + enrolledCheckJobName(slug),
		} {
			if !strings.Contains(out, want) {
				t.Errorf("the update does not say %q:\n%s", want, out)
			}
		}
		removed := removedFromState(t, r)
		if !slices.Contains(removed, sharedSecretAddr) {
			t.Errorf("the retirement does not take %s out of Terraform's state: the container leaves the state unmanaged and Secret Manager is untouched (M1, D2313): %v",
				sharedSecretAddr, removed)
		}
		if gone := r.sm.Deleted(); len(gone) != 0 {
			t.Errorf("the update deleted the secret container(s) %v, and Fugaro never deletes one", gone)
		}
		// Bullet 2: two applies. The converge's replaces the idle runner job --
		// it is in the run's own account of what it judged, with the rules
		// D1545 records -- and the retirement's is the destroy plan, which is
		// where the registry goes: the run names it among the addresses the
		// plan deletes, and it is destroyed there rather than removed from the
		// state (F18, and the same update rebuilds what ran from it, DG6).
		if !strings.Contains(out, gateContentWarning) ||
			!strings.Contains(out, "module.installation.google_cloud_run_v2_job.runner") {
			t.Errorf("the replaced job is not in the run's own account of what it judged: a recreatable removal is applied with the rules D1545 records, and its findings print:\n%s", out)
		}
		if !callsPlanDestroy(r.calls(t)) {
			t.Errorf("the retirement planned with no -destroy, so it planned a root the module still declares:\n%s", strings.Join(r.retireCalls(t), "\n"))
		}
		if !strings.Contains(lg, sharedRegistryAddr) {
			t.Errorf("the retirement does not name the registry it destroys (%s): the whole summary is in the log\n%s", sharedRegistryAddr, lg)
		}
		if slices.Contains(removed, sharedRegistryAddr) {
			t.Errorf("the registry left Terraform's state instead of being destroyed by the plan: %v", removed)
		}
		if n := len(r.ran(t, "apply")); n != 2 {
			t.Errorf("apply ran %d time(s), want the converge's one and the retirement's: %q", n, r.retireCalls(t))
		}

		// Bullet 3: the job a person's run is executing on is deferred -- named,
		// and its root left exactly as it is -- and the run finishes untouched.
		job := enrolledJobName(r.slug[sibling])
		want := "note: " + sibling + "'s own root is not retired here: a run is executing on " + job +
			"; a later update retires it once that run has finished"
		if !strings.Contains(out, want) {
			t.Errorf("the run does not defer %s's root:\n  want %q\n%s", sibling, want, out)
		}
		for _, j := range []string{job, enrolledCheckJobName(r.slug[sibling])} {
			if !r.run.HasJob(j) {
				t.Errorf("%s is gone, and deleting it takes the execution running on it with it", j)
			}
		}
		if names := r.stateObjects(t, sibling); len(names) == 0 {
			t.Errorf("the deferred root's state object went, so a later update has nothing left to retire")
		}
		if execs := r.run.Executions(); len(execs) != 1 || r.run.State(execs[0]) != backend.StatePending {
			t.Errorf("the update touched the run in flight: executions %v, want the fixture's one still pending",
				execs)
		}
	})

	t.Run("an agent's update reaches the same stages, names both roots and removes neither", func(t *testing.T) {
		const repo, sibling = enrolledRootsSandbox, enrolledRootsSibling
		r := endToEndRig(t, sibling, repo)
		agentSession(t)
		out, err := r.update(t)
		if err != nil {
			t.Fatalf("one fugaro update did not finish in an agent's session: %v\n%s", err, out)
		}
		_, lg := onlyLog(t, "update")
		job := enrolledJobName(r.slug[sibling])
		// The in-flight root, and then the one the session's own fence leaves:
		// both are named, in the words of noteRootRetireHold.
		for _, want := range []string{
			"note: " + sibling + "'s own root is not retired here: a run is executing on " + job +
				"; a later update retires it once that run has finished",
			"note: " + repo + "'s own root is not retired here: no confirmation can be asked in this session; " +
				"a later update at a terminal retires it",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("the agent's update does not print %q:\n%s", want, out)
			}
		}
		// What it decided is still the whole retirement -- the record names it,
		// and the registry is among its addresses, destroyed rather than kept --
		// and none of it was made: the converge's one apply, no state removal,
		// no API delete, and both roots exactly as they were.
		if row, ok := retireEntry(updateDocOf(t, out), sharedRegistryAddr); !ok || row.Kept != "" {
			t.Errorf("the run does not name the registry of the root it decided to retire (%s):\n%s", sharedRegistryAddr, out)
		}
		if n := len(r.ran(t, "apply")); n != 1 {
			t.Errorf("apply ran %d time(s) in an agent's session, want the converge's one alone: %q", n, r.retireCalls(t))
		}
		if callsPlanDestroy(r.calls(t)) || len(r.ran(t, "state rm")) != 0 || len(r.run.JobDeletes()) != 0 {
			t.Errorf("the agent's update took a root apart: %q", r.retireCalls(t))
		}
		for _, name := range []string{sibling, repo} {
			slug := r.slug[name]
			for _, j := range []string{enrolledJobName(slug), enrolledCheckJobName(slug)} {
				if !r.run.HasJob(j) {
					t.Errorf("%s is gone in an agent's session", j)
				}
			}
			if names := r.stateObjects(t, name); len(names) == 0 {
				t.Errorf("the state object of %s went, so a later update has nothing left to retire", name)
			}
		}
		if !strings.Contains(lg, "⚠ This change retires") {
			t.Errorf("the run's log holds no retirement summary:\n%s", lg)
		}
		if execs := r.run.Executions(); len(execs) != 1 || r.run.State(execs[0]) != backend.StatePending {
			t.Errorf("the update touched the run in flight: executions %v, want the fixture's one still pending",
				execs)
		}
	})

	t.Run("a plan that destroys a secret is refused, in at most two sentences", func(t *testing.T) {
		r, out, err := refusedInstallationStep(t, destroyedSecret())
		if err == nil {
			t.Fatalf("the update applied a plan that destroys a secret container:\n%s", out)
		}
		if n := len(r.ran(t, "apply")); n != 0 {
			t.Errorf("apply ran %d time(s) for a plan the run refused: %q", n, r.retireCalls(t))
		}
		refusal := refusalSentence(t, out, secretAddr)
		if !strings.Contains(refusal, "irreplaceable") {
			t.Errorf("the refusal does not say the removal is irreplaceable:\n%s", refusal)
		}
		if strings.Contains(refusal, "--") {
			t.Errorf("the refusal names a flag, and no flag admits a removal of this class (D3431):\n%s", refusal)
		}
		if n := sentenceCount(refusal); n > 2 {
			t.Errorf("the refusal is %d sentences, want at most two:\n%s", n, refusal)
		}
	})

	t.Run("a plan that destroys a person's grant is refused, in at most two sentences", func(t *testing.T) {
		r, out, err := refusedInstallationStep(t, destroyedPersonGrant())
		if err == nil {
			t.Fatalf("the update applied a plan that destroys a person's grant:\n%s", out)
		}
		if n := len(r.ran(t, "apply")); n != 0 {
			t.Errorf("apply ran %d time(s) for a plan the run refused: %q", n, r.retireCalls(t))
		}
		refusal := refusalSentence(t, out, personGrantAddr)
		if !strings.Contains(refusal, "irreplaceable") {
			t.Errorf("the refusal does not say the removal is irreplaceable:\n%s", refusal)
		}
		if strings.Contains(refusal, "--") {
			t.Errorf("the refusal names a flag, and no flag admits a removal of this class (D3431):\n%s", refusal)
		}
		if n := sentenceCount(refusal); n > 2 {
			t.Errorf("the refusal is %d sentences, want at most two:\n%s", n, refusal)
		}
	})

	t.Run("--allow-delete and --base-image are refused", func(t *testing.T) {
		for _, flag := range []string{"--allow-delete", "--base-image"} {
			newEnrolledRootsRig(t, enrolledRootsOpts{repos: []string{enrolledRootsSandbox}, proxy: true})
			agentSession(t)
			out, errOut, err := executeStdin(t, "aurora\n", "update", flag)
			out += errOut
			if err == nil {
				t.Errorf("%s was accepted by an agent's update:\n%s", flag, out)
				continue
			}
			if !strings.Contains(out+err.Error(), strings.TrimPrefix(flag, "--")) {
				t.Errorf("the refusal does not name %s:\n%s\n%v", flag, out, err)
			}
		}
	})
}

// endToEndRig is the world DG4's first two bullets are read in: two enrolled
// repositories, each with a root of its own in the installation's state bucket,
// and a run executing on the sibling's job. The roots are read in canonical
// order (canonicalViews), one state read for the sibling's -- whose retirement
// every session defers -- and two for the repository's: the one the plan is
// made from, and the one that says the emptied state object may go.
func endToEndRig(t *testing.T, sibling, repo string) *enrolledRootsRig {
	t.Helper()
	r := newEnrolledRootsRig(t, enrolledRootsOpts{
		repos: []string{sibling, repo}, rooted: []string{sibling, repo},
		proxy: true, forget: true, runningOn: enrolledJobNameMust(t, sibling),
	})
	r.script["show -json@repo"] = []map[string]any{
		{"stdout": repoRootStateDoc(t, r.slug[sibling])},
		{"stdout": repoRootStateDoc(t, r.slug[repo])},
		{"stdout": emptyStateDoc},
	}
	// The converge's own plan: the installation's runner job is replaced,
	// because its image pin moved. Nothing executes on it -- D3450's deferral is
	// about the sibling repository's job, which is not in this root at all.
	installationPlan(t, r, idleJobReplace())
	return r
}

// refusedInstallationStep is one plain update in an agent's session whose
// installation plan is ch: the step the classes refuse is what a case reads,
// and the plan is not applied. It answers the run's record alone, because the
// report a terminal shows shortens a refusal to one line (report.Short) and the
// whole sentence is the record's.
func refusedInstallationStep(t *testing.T, ch planChange) (*enrolledRootsRig, string, error) {
	t.Helper()
	r := newEnrolledRootsRig(t, enrolledRootsOpts{repos: []string{enrolledRootsSandbox}, proxy: true})
	agentSession(t)
	installationPlan(t, r, ch)
	out, _, err := executeStdin(t, "aurora\n", "update")
	return r, out, err
}

// installationPlan aims the installation root's plan at ch, and leaves the
// state reads to the rig's own document. The two keys are separate because the
// fake answers a root-scoped key before the plain one (faketerraform's
// stepFor), and the installation's own root name carries both a state read and
// this plan: without the first, this plan is read as the installation's state,
// which manages nothing, and the run stops before the stage under test
// (update_converge_test.go's fixture, same collision).
func installationPlan(t *testing.T, r *enrolledRootsRig, ch planChange) {
	t.Helper()
	r.script["show -json"] = r.script["show"]
	r.script["plan@installation"] = map[string]any{"exit": 2}
	r.setPlanAt(t, "installation", ch)
}

// idleJobReplace is a plan that replaces one of the installation's jobs: the
// runner job's image pin moves, so terraform replaces the resource. Both images
// are the registry the rig's own installation pins, which is what the cover
// reads a job's container for (cover.go's baseImageOK).
func idleJobReplace() planChange {
	job := func(image string) map[string]any {
		return map[string]any{"template": []any{map[string]any{"template": []any{
			map[string]any{"containers": []any{map[string]any{"image": image}}}}}}}
	}
	return planChange{
		"address": "module.installation.google_cloud_run_v2_job.runner",
		"type":    "google_cloud_run_v2_job", "mode": "managed",
		"change": map[string]any{
			"actions": []string{"delete", "create"},
			"before":  job("us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-runner:0.2.0"),
			"after":   job("us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-runner:0.2.1"),
		},
	}
}

// secretAddr is one of the installation's own containers, and personGrantAddr
// a grant to a person the installation's plan wrote.
const (
	secretAddr      = `module.installation.google_secret_manager_secret.project["anthropic-api-key"]`
	personGrantAddr = "module.installation.google_project_iam_member.owner"
)

// destroyedSecret is a plan that destroys one of the installation's secret
// containers: D3430's irreplaceable class, refused whatever the session is.
func destroyedSecret() planChange {
	return planChange{
		"address": secretAddr,
		"type":    "google_secret_manager_secret", "mode": "managed",
		"change": map[string]any{
			"actions": []string{"delete"},
			"before":  map[string]any{"secret_id": "anthropic-api-key", "project": initProject},
			"after":   nil,
		},
	}
}

// destroyedPersonGrant is a plan that destroys a grant to a person: D3430's
// other irreplaceable class, which no list records a removal for (D3454's
// roster is the only thing that admits one).
func destroyedPersonGrant() planChange {
	return planChange{
		"address": personGrantAddr,
		"type":    "google_project_iam_member", "mode": "managed",
		"change": map[string]any{
			"actions": []string{"delete"},
			"before": map[string]any{
				"member": "user:owner@example.com", "role": "roles/run.viewer", "project": initProject},
			"after": nil,
		},
	}
}

// updateDoc is the run's own account of itself: the document a run with no
// terminal prints, which carries the sentences the report shortens and the
// retirement's own rows. Only the fields this file reads are named -- a reader
// of a document another binary writes ignores what it does not know.
type updateDoc struct {
	Retire     []retireRow `json:"retire"`
	LeftForYou []struct {
		Stage string `json:"stage"`
		Kind  string `json:"kind"`
		Text  string `json:"text"`
	} `json:"left_for_you"`
}

// retireRow is one address the run's retirement takes, as the record states it:
// the kind of thing it is, and why it is kept rather than destroyed ("" for one
// that goes away).
type retireRow struct {
	Address string `json:"address"`
	Kind    string `json:"kind"`
	Kept    string `json:"kept"`
}

// updateDocOf is the run's own account of itself, out of everything it printed:
// each step that applies its own plan writes one record, and the fields this
// file reads are spread over them -- the converge's carries the steps left for
// a person, the repository's carries the retirement. The document is taken from
// each line that opens one, because a run's stdout also holds the lines it
// reported as it went (report.Read's own stream, init_report.go).
func updateDocOf(t *testing.T, out string) updateDoc {
	t.Helper()
	lines := strings.Split(out, "\n")
	var doc updateDoc
	found := false
	for i, line := range lines {
		if strings.TrimSpace(line) != "{" {
			continue
		}
		var d updateDoc
		if err := json.NewDecoder(strings.NewReader(strings.Join(lines[i:], "\n"))).Decode(&d); err != nil {
			continue
		}
		if d.Retire != nil {
			doc.Retire, found = d.Retire, true
		}
		if d.LeftForYou != nil {
			doc.LeftForYou, found = d.LeftForYou, true
		}
	}
	if !found {
		t.Fatalf("the run wrote no record this test can read:\n%s", out)
	}
	return doc
}

// retireEntry is the retirement's own row for an address, false when the run
// named no address of its own to retire.
func retireEntry(doc updateDoc, addr string) (retireRow, bool) {
	for _, ret := range doc.Retire {
		if ret.Address == addr {
			return ret, true
		}
	}
	return retireRow{}, false
}

// refusalSentence is the one refusal the run left about an address, in the
// record's own words: the whole sentence the report's line truncates, which
// names the resource the class refused.
func refusalSentence(t *testing.T, out, addr string) string {
	t.Helper()
	for _, left := range updateDocOf(t, out).LeftForYou {
		if left.Kind == "refused" && strings.Contains(left.Text, addr) {
			return left.Text
		}
	}
	t.Fatalf("the run left no refusal naming %s:\n%s", addr, out)
	return ""
}

// removedFromState is what the run took out of Terraform's state, one address a
// line: a state rm's own last argument.
func removedFromState(t *testing.T, r *enrolledRootsRig) []string {
	t.Helper()
	var out []string
	for _, call := range r.ran(t, "state rm") {
		out = append(out, call[len(call)-1])
	}
	return out
}

// sentenceEnd is a sentence's own end: a full stop, question mark or
// exclamation mark followed by whitespace or the end of the text. An address
// holds full stops of its own, but never one before whitespace, so the count
// holds over a refusal that quotes one.
var sentenceEnd = regexp.MustCompile(`[.!?](\s|$)`)

func sentenceCount(s string) int { return len(sentenceEnd.FindAllString(s, -1)) }
