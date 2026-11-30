package managed

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/safetext"
)

const (
	project    = "aurora"
	gcpProject = "proj-1234"
	// planBucket is a resource the cover admits (a storage bucket with the
	// module's own attributes) and planVM a CREATE of a type outside the
	// installation's modules, which the review's own cover no longer refuses
	// and now warns about (D1545: a judgement of a resource type is content),
	// so a test can aim each gate separately.
	planBucket = "module.managed.google_storage_bucket.data"
	planVM     = "module.managed.google_compute_instance.vm"
	// planJob is a resource the managed cover admits and whose removal DG1a's
	// class calls recreatable, so a test can reach the rules below rule 1 with
	// the guard admitting the removal.
	planJob = "module.managed.google_cloud_run_v2_job.this"
	// planAccount is the service account a managed job runs as, whose removal
	// D3450 defers while an execution is in flight on that job.
	planAccount = "module.managed.google_service_account.run"
)

// admitAll is a cover that admits everything and that the owner's delete list
// can be handed to: it is what a test of the guard's own refusal reaches for,
// because it never refuses a delete itself, so the refusal the verdict carries
// is the guard's. It is not the cover a managed apply hands Gate — that is
// tf.ManagedCover, which judges the resource (managedCover below) — and its
// WithDeleteEntries records the list Gate handed it, so a test can see the
// wiring.
type admitAll struct {
	deletes *[]tf.DeleteEntry
	facts   *tf.RemovalFacts
}

func (admitAll) NotCovered(*tf.Plan, []tf.ImportKey) []string { return nil }

func (a admitAll) WithDeleteEntries(allowDelete []tf.DeleteEntry) tf.Deletable {
	if a.deletes != nil {
		*a.deletes = slices.Clone(allowDelete)
	}
	return a
}

func (a admitAll) WithRemovalFacts(facts tf.RemovalFacts) tf.Deletable {
	if a.facts != nil {
		*a.facts = facts
	}
	return a
}

// judgesNothing is a cover that admits everything and cannot be told the
// owner's delete list at all: the fail-closed case of the delete rule. A listed
// address must not be admitted through it, because the resource is never
// judged — the address on the owner's list is not a judgement of the resource.
type judgesNothing struct{}

func (judgesNothing) NotCovered(*tf.Plan, []tf.ImportKey) []string { return nil }

// refusesWhole is a cover that refuses every plan, cannot tell D1545's two
// kinds apart, and that the owner's delete list CAN be handed to: it is the
// cover that reaches splitCover the other way, as the value WithDeleteEntries
// returned, which is where a cover that dropped the split on the way back would
// land its whole answer in the wrong half. Its reason is shaped like the gates'
// own items, so the refusal it becomes carries an address.
type refusesWhole struct{}

func (refusesWhole) NotCovered(*tf.Plan, []tf.ImportKey) []string {
	return []string{planBucket + " (create): this cover refuses every plan and cannot tell the two kinds apart"}
}

func (refusesWhole) WithDeleteEntries([]tf.DeleteEntry) tf.Deletable { return refusesWhole{} }

func (refusesWhole) WithRemovalFacts(tf.RemovalFacts) tf.Deletable { return refusesWhole{} }

// cover is the scope-and-attribute gate of the managed project the tests judge
// for: the installation's tf.Cover with the inputs the review would have
// shown. It is the real gate, and the refusals below are its own.
func cover() tf.Cover {
	return tf.Cover{Projects: []string{gcpProject}, Registry: "us-east5-docker.pkg.dev", Region: "us-east5",
		Buckets: []string{"fugaro-runs-" + gcpProject}, Billing: []string{"AAAA-BBBB"}}
}

// managedCover is the gate a managed apply really hands Gate: Task 1.1's
// managed allowlist over the same review the installation's cover would have
// been given. A test of the delete rule uses it, because it is the cover that
// judges the resource (D72/D74); admitAll judges nothing.
func managedCover() tf.ManagedCover {
	return tf.ManagedCover{Cover: cover()}
}

// change is one entry of a plan's resource_changes.
func change(addr, typ string, actions []string, after map[string]any) map[string]any {
	if after == nil {
		after = map[string]any{}
	}
	return map[string]any{"address": addr, "type": typ, "mode": "managed",
		"change": map[string]any{"actions": actions, "before": map[string]any{}, "after": after}}
}

// managedChange is one entry of a managed plan's resource_changes, under
// Google's provider: a change with no provider name is refused by the managed
// cover before any rule about the resource is read, so a test of a managed
// rule names it.
func managedChange(addr, typ string, actions []string, before, after map[string]any) map[string]any {
	ch := change(addr, typ, actions, after)
	ch["provider_name"] = "registry.terraform.io/hashicorp/google"
	ch["change"].(map[string]any)["before"] = before
	return ch
}

// bucketCreated is the time_created a storage bucket's state carries: the
// per-instance value the delete rule binds an owner's entry to
// (tf.removalInstanceAttributes), which terraform's state always has, so that
// a bucket fixture here is a state terraform wrote. A fixture that left it out
// would be a removal the rule refuses for identifying nothing, which is not
// the rule those fixtures are about (TestGateRefusesARemovalTheRuleCannotIdentify
// is where that refusal is exercised, on purpose).
const bucketCreated = "2026-01-02T03:04:05.678Z"

// deleted is one entry of a managed plan's resource_changes for a resource the
// plan removes: the resource in before and null in after, which is what the
// managed cover judges the resource itself on. The null is set here rather
// than left to change, which writes an empty object in place of a missing
// after: a destroy's after is null in terraform's own JSON, and a fixture that
// put a resource there would not be the shape the rule is written about.
func deleted(addr, typ string, before map[string]any) map[string]any {
	ch := managedChange(addr, typ, []string{"delete"}, before, nil)
	ch["change"].(map[string]any)["after"] = nil
	return ch
}

// removing is change with the object the plan takes away in before: the shape
// of a destroy and of a replace's before view, which is what the owner's list
// is matched against (tf.DeleteEntry, plan Task 6.3). change's own before is
// empty — it is the fixture for creates — and a removal whose before view
// identifies no object is refused however the list is written, so a test of
// the delete rule builds its removals here.
func removing(addr, typ string, actions []string, before, after map[string]any) map[string]any {
	ch := change(addr, typ, actions, after)
	ch["change"].(map[string]any)["before"] = before
	return ch
}

// entry is an approval spelled out rather than computed from the plan: for a
// test whose point is an address the plan does not carry (a stale entry) or an
// entry bound to another object than the one the plan removes. A test that
// means "this removal is approved" calls rig.approving instead, which reads the
// entry off the plan.
func entry(address, before string) tf.DeleteEntry {
	return tf.DeleteEntry{Address: address, Before: before}
}

// bucket is a storage bucket as the installation's module writes it: the one
// resource the cover admits without a run's own inputs (an image, a job's
// account, a log sink).
func bucket(addr string) map[string]any {
	return change(addr, "google_storage_bucket", []string{"create"},
		map[string]any{"public_access_prevention": "enforced", "uniform_bucket_level_access": true})
}

// vm is a CREATE of a resource type outside the installation's modules: the
// guard admits it (nothing is removed) and the review's own cover now WARNS
// about it rather than refusing it — D1545 makes the type table a content
// judgement, so `fugaro update`'s plan is admitted with the finding recorded.
func vm(addr string) map[string]any {
	return change(addr, "google_compute_instance", []string{"create"}, map[string]any{})
}

// managedJobBefore is the before view of a Cloud Run job as the managed
// allowlist admits one: a name under the managed prefix and the account a
// managed run runs as, which is what the cover's resource chain reads. A Cloud
// Run job's removal is recreatable (D3430), so a removal built here is one rule
// 1 admits and the rules below it are reached — which is why the fixtures of
// those rules are jobs and not buckets, whose removal rule 1 refuses.
func managedJobBefore() map[string]any {
	return map[string]any{
		"name": tf.ManagedPrefix + "job",
		"uid":  "1234567890",
		"template": []any{map[string]any{"template": []any{map[string]any{
			"service_account": tf.ManagedPrefix + "run@" + gcpProject + ".iam.gserviceaccount.com"}}}},
	}
}

var (
	fakeOnce sync.Once
	fakeBin  string
	fakeErr  error
)

// fakeTerraform builds the fake terraform once for the package's tests: the
// same stand-in internal/infra/tf and internal/cli use. The gate reads its
// plan through tf.TF.Show exactly as an apply does, and the fake's call log is
// what proves the gate applied nothing.
func fakeTerraform(t *testing.T) string {
	t.Helper()
	fakeOnce.Do(func() {
		dir, err := os.MkdirTemp("", "fugaro-managed-faketerraform-")
		if err != nil {
			fakeErr = err
			return
		}
		fakeBin = filepath.Join(dir, "terraform")
		out, err := exec.Command("go", "build", "-o", fakeBin, "github.com/dimipaun/fugaro/internal/infra/tf/faketerraform").CombinedOutput()
		if err != nil {
			fakeErr = fmt.Errorf("building the fake terraform: %v\n%s", err, out)
		}
	})
	if fakeErr != nil {
		t.Fatal(fakeErr)
	}
	return fakeBin
}

// rig is a workdir, the fake's script and the log of every call it recorded.
type rig struct {
	dir    string
	log    string
	script map[string]any
}

func newRig(t *testing.T) *rig {
	t.Helper()
	root := t.TempDir()
	r := &rig{dir: filepath.Join(root, "work"), log: filepath.Join(root, "calls.jsonl"), script: map[string]any{}}
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return r
}

// tf is a terraform running the fake, with the rig's script and log. The
// fake's own two variables are added after tf.Env, which drops them: they are
// not on the allowlist, and a real terraform never sees them.
func (r *rig) tf(t *testing.T) *tf.TF {
	t.Helper()
	env, err := tf.Env(withoutImpersonation(os.Environ()), r.dir, filepath.Join(r.dir, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	script, err := json.Marshal(r.script)
	if err != nil {
		t.Fatal(err)
	}
	env = append(env, "FAKE_TERRAFORM_LOG="+r.log, "FAKE_TERRAFORM_SCRIPT="+string(script))
	tfbin, err := tf.New(fakeTerraform(t), r.dir, env)
	if err != nil {
		t.Fatal(err)
	}
	return tfbin
}

// withoutImpersonation drops the one variable tf.Env refuses rather than
// drops, so a test runs whatever the environment around it holds.
func withoutImpersonation(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		return strings.HasPrefix(kv, "GOOGLE_IMPERSONATE_SERVICE_ACCOUNT=")
	})
}

// planFile is the saved plan the gate is pointed at. The fake prints its
// scripted plan whatever the file holds — a real saved plan is a binary no
// test writes — so what the file is, is a name.
func (r *rig) planFile(t *testing.T) string {
	t.Helper()
	p := filepath.Join(r.dir, "fugaro.tfplan")
	if err := os.WriteFile(p, []byte("the saved plan, as the fake reports it"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// plan is the plan the rig has scripted for the fake's show.
func (r *rig) plan(t *testing.T) *tf.Plan {
	t.Helper()
	sh, ok := r.script["show"].(map[string]any)
	if !ok {
		t.Fatal("the rig has no scripted plan")
	}
	var p tf.Plan
	if err := json.Unmarshal([]byte(sh["stdout"].(string)), &p); err != nil {
		t.Fatal(err)
	}
	return &p
}

// approving is the entry the owner's delete list holds for the removal at
// address in the plan this rig has scripted: the address and the identity of
// the object the plan shows there, which is what `fugaro allow-delete` records
// (tf.ApprovalFor). A test that means "this removal is approved" computes its
// entry from the plan rather than spelling it out, so a fixture cannot approve
// an object the plan does not show.
func (r *rig) approving(t *testing.T, address string) tf.DeleteEntry {
	t.Helper()
	for _, rc := range r.plan(t).ResourceChanges {
		if rc.Address == address {
			return tf.ApprovalFor(rc)
		}
	}
	t.Fatalf("the rig's plan carries no change at %s", address)
	return tf.DeleteEntry{}
}

// show scripts the fake's `show -json <plan>` with a plan of these changes.
func (r *rig) show(t *testing.T, changes ...map[string]any) {
	t.Helper()
	b, err := json.Marshal(map[string]any{"format_version": "1.2", "resource_changes": changes})
	if err != nil {
		t.Fatal(err)
	}
	r.script["show"] = map[string]any{"stdout": string(b)}
}

// managedShow scripts the fake's `show` with a plan that carries the
// configuration a managed plan must: Google's provider with its project
// written out. The managed cover refuses a plan with changes and no
// configuration to read them from, so a test of a managed rule goes through
// here.
func (r *rig) managedShow(t *testing.T, changes ...map[string]any) {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"format_version":   "1.2",
		"resource_changes": changes,
		"configuration": map[string]any{"provider_config": map[string]any{"google": map[string]any{
			"name": "google", "full_name": "registry.terraform.io/hashicorp/google",
			"expressions": map[string]any{"project": map[string]any{"constant_value": gcpProject}}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.script["show"] = map[string]any{"stdout": string(b)}
}

// failShow scripts a `show` that fails, as an unreadable plan file does.
func (r *rig) failShow() {
	r.script["show"] = map[string]any{"exit": 1, "stderr": "no such file"}
}

// applied is every apply the fake was asked to run: the gate reads a plan and
// returns, and this is how a test says so.
func (r *rig) applied(t *testing.T) []string {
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
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var c struct{ Args []string }
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		if len(c.Args) > 0 && c.Args[0] == "apply" {
			out = append(out, strings.Join(c.Args, " "))
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// spec is the managed project's gate spec: the project's names, the cover and
// the owner's delete list, as the entries the owner's object holds (Task 6.3).
func spec(t *testing.T, r *rig, c Cover, allow ...tf.DeleteEntry) Spec {
	t.Helper()
	return Spec{Project: project, GCPProject: gcpProject, Cover: c, AllowDelete: allow, TF: r.tf(t)}
}

// gate runs Gate and fails the test on an error, which is the "could not read"
// answer and never an admission.
func gate(t *testing.T, r *rig, s Spec) Verdict {
	t.Helper()
	v, err := Gate(context.Background(), r.planFile(t), s)
	if err != nil {
		t.Fatalf("Gate: %v", err)
	}
	return v
}

// A plan both gates admit is admitted, and nothing was applied: the gate's
// whole output is a verdict.
func TestGateAdmitsAPlanBothGatesAdmit(t *testing.T) {
	r := newRig(t)
	r.show(t, bucket(planBucket))
	v := gate(t, r, spec(t, r, cover()))
	if !v.OK {
		t.Fatalf("a plan both gates admit is not admitted: %v", v.Refusals)
	}
	if len(v.Refusals) != 0 {
		t.Errorf("an admitted plan carries refusals: %v", v.Refusals)
	}
	if got := r.applied(t); len(got) != 0 {
		t.Errorf("the gate applied something: %v", got)
	}
}

// The red step's case: the guard refuses and the cover admits, and the verdict
// still says so. A Gate that returned only the last gate's verdict returns OK
// here, which is a plan that would delete a resource the owner never approved.
func TestGateReportsTheGuardRefusalEvenWhenTheCoverAdmits(t *testing.T) {
	r := newRig(t)
	r.show(t, change(planBucket, "google_storage_bucket", []string{"delete"}, nil))
	v := gate(t, r, spec(t, r, admitAll{}))
	if v.OK {
		t.Fatal("a plan the guard refuses was admitted")
	}
	if len(v.Refusals) != 1 {
		t.Fatalf("refusals %v, want the guard's one", v.Refusals)
	}
	got := v.Refusals[0]
	if got.Gate != guardGate || got.Address != planBucket || !strings.Contains(got.Why, "delete") {
		t.Errorf("refusal %+v, want the guard's refusal of %s with its actions", got, planBucket)
	}
	if applied := r.applied(t); len(applied) != 0 {
		t.Errorf("the gate applied something: %v", applied)
	}
}

// And the other way: the cover refuses a plan the guard admits, with the real
// cover and its own rule as the reason. The refused change is one the cover's
// integrity half takes and D1545 does not demote — an authoritative IAM
// resource is not a judgement about a resource type — so the plan is refused
// and not merely warned about.
func TestGateReportsTheCoverRefusalWhenTheGuardAdmits(t *testing.T) {
	const addr = "module.managed.google_project_iam_binding.runs"
	r := newRig(t)
	r.show(t, change(addr, "google_project_iam_binding", []string{"create"}, map[string]any{}))
	v := gate(t, r, spec(t, r, cover()))
	if v.OK {
		t.Fatal("a plan the cover refuses was admitted")
	}
	if len(v.Refusals) != 1 {
		t.Fatalf("refusals %v, want the cover's one", v.Refusals)
	}
	got := v.Refusals[0]
	if got.Gate != coverGate || got.Address != addr || !strings.Contains(got.Why, "an authoritative IAM resource") {
		t.Errorf("refusal %+v, want the cover's refusal of %s and its rule", got, addr)
	}
}

// And the same cover's other half: a create of a type outside the
// installation's modules is a content finding, and D1545 admits the plan with
// the finding recorded rather than refusing it (the case `fugaro update`'s
// stepCover is handed on every plan that carries a new resource).
func TestGateWarnsTheReviewCoverFindingWhenTheGuardAdmits(t *testing.T) {
	r := newRig(t)
	r.show(t, vm(planVM))
	v := gate(t, r, spec(t, r, cover()))
	if !v.OK {
		t.Fatalf("a content finding kept the plan from being admitted (D1545): %+v", v.Refusals)
	}
	if len(v.Refusals) != 0 {
		t.Fatalf("refusals %v, want none: the type table is content", v.Refusals)
	}
	ref, ok := findRefusal(v.Warnings, coverGate, planVM)
	if !ok {
		t.Fatalf("warnings %+v, want the cover's finding of %s", v.Warnings, planVM)
	}
	if !strings.Contains(ref.Why, "outside the installation's modules") {
		t.Errorf("the cover warning for %s carries %q, want its type rule", planVM, ref.Why)
	}
}

// splitCover's fail-closed fallback is what keeps D1545 from turning a refusal
// into a warning: a cover that answers NotCovered but not NotCoveredSplit
// cannot say which of its reasons are content, and the gate reads its whole
// answer as the reasons that still refuse (D1549). The other direction — the
// whole answer as CONTENT — admits exactly the plan the cover refused, with the
// refusal recorded as a warning and applied past, which is the one thing this
// branch exists to prevent. Both ways into the fallback are here, since a cover
// that dropped the split on the way back from the owner's delete list is the
// second.
// Mutation (run, restore): return c.NotCovered(p, imports), nil as the CONTENT
// half in splitCover, and every assertion below fails.
func TestACoverThatCannotSplitIsRefusedWhole(t *testing.T) {
	r := newRig(t)
	// A create the guard admits, so the refusal the verdict carries is the
	// cover's own and nothing else.
	r.show(t, bucket(planBucket))
	for name, c := range map[string]Cover{
		"the cover the gate was handed":            refuseAll{},
		"the cover the delete list came back from": refusesWhole{},
	} {
		t.Run(name, func(t *testing.T) {
			v := gate(t, r, spec(t, r, c))
			if v.OK {
				t.Fatalf("a cover that cannot tell content from integrity admitted the plan it refused: %+v", v.Warnings)
			}
			if len(v.Warnings) != 0 {
				t.Errorf("the cover's whole answer was warned about rather than refused (D1549): %+v", v.Warnings)
			}
			if want := refusals(coverGate, c.NotCovered(r.plan(t), nil)); !slices.Equal(v.Refusals, want) {
				t.Errorf("refusals = %+v, want the cover's whole answer as refusals %+v", v.Refusals, want)
			}
		})
	}
}

// Both gates refusing carries both refusals: the verdict lists every refusal
// rather than the first, which is the shape the guard itself already uses. The
// cover's refusal here is its integrity half (an authoritative IAM resource),
// which D1545 does not demote.
func TestGateReportsBothGatesRefusals(t *testing.T) {
	const addr = "module.managed.google_project_iam_binding.runs"
	r := newRig(t)
	r.show(t, change(planBucket, "google_storage_bucket", []string{"delete"}, nil), change(addr, "google_project_iam_binding", []string{"create"}, map[string]any{}))
	v := gate(t, r, spec(t, r, cover()))
	if v.OK {
		t.Fatal("a plan both gates refuse was admitted")
	}
	var guard, coverRefusals int
	for _, ref := range v.Refusals {
		switch {
		case ref.Gate == guardGate && ref.Address == planBucket:
			guard++
		case ref.Gate == coverGate && ref.Address == addr:
			coverRefusals++
		}
	}
	if guard != 1 || coverRefusals != 1 {
		t.Fatalf("refusals %v, want the guard's for %s and the cover's for %s", v.Refusals, planBucket, addr)
	}
	// The guard's refusals come before the cover's, as Gate documents.
	seenCover := false
	for _, ref := range v.Refusals {
		if ref.Gate == coverGate {
			seenCover = true
		} else if seenCover {
			t.Fatalf("refusals %v: a guard refusal follows a cover refusal", v.Refusals)
		}
	}
}

// The verdict never carries the guard's advice to name an address with
// --allow-delete: in a managed project that flag is the one thing the delete
// rule forbids (D74), and a refusal that named it would be read by the session
// it refuses as a thing to pass.
func TestGateRefusalNeverNamesTheAllowDeleteFlag(t *testing.T) {
	r := newRig(t)
	r.show(t, change(planBucket, "google_storage_bucket", []string{"delete"}, nil))
	v := gate(t, r, spec(t, r, admitAll{}))
	if v.OK {
		t.Fatal("a plan the guard refuses was admitted")
	}
	for _, ref := range v.Refusals {
		if strings.Contains(ref.Why, "--allow-delete") || strings.Contains(ref.Address, "--allow-delete") {
			t.Errorf("refusal %+v tells the reader to pass --allow-delete", ref)
		}
	}
}

// A spec with no cover refuses every plan rather than admitting it: the gate's
// second half is what admits a managed plan, and a missing one is not a pass.
func TestGateRefusesWhenTheCoverIsMissing(t *testing.T) {
	r := newRig(t)
	r.show(t, bucket(planBucket))
	s := spec(t, r, nil)
	s.Cover = nil
	v := gate(t, r, s)
	if v.OK {
		t.Fatal("a plan with no cover at all was admitted")
	}
	if len(v.Refusals) != 1 || v.Refusals[0].Gate != coverGate || !strings.Contains(v.Refusals[0].Why, "no cover") {
		t.Fatalf("refusals %v, want the missing cover's own refusal", v.Refusals)
	}
}

// A plan the gate cannot read is an error and never a verdict: the caller must
// not read "no verdict" as "admitted", and the zero Verdict is not OK either.
func TestGatePlanThatCannotBeReadIsAnError(t *testing.T) {
	t.Run("no terraform", func(t *testing.T) {
		r := newRig(t)
		s := spec(t, r, cover())
		s.TF = nil
		v, err := Gate(context.Background(), r.planFile(t), s)
		if err == nil {
			t.Fatal("Gate read a plan with no terraform")
		}
		if v.OK {
			t.Error("a plan that was not read is OK")
		}
	})
	t.Run("show fails", func(t *testing.T) {
		r := newRig(t)
		r.failShow()
		v, err := Gate(context.Background(), r.planFile(t), spec(t, r, cover()))
		if err == nil {
			t.Fatal("Gate read a plan terraform could not show")
		}
		if v.OK {
			t.Error("a plan that was not read is OK")
		}
		if got := r.applied(t); len(got) != 0 {
			t.Errorf("the gate applied something: %v", got)
		}
	})
}

// The refusals carry the address and the rule apart, and a gate that refused
// without an address keeps its own words rather than being dropped.
func TestPlanRefusalsCarryTheAddressAndTheRule(t *testing.T) {
	got := refusals(coverGate, []string{
		`module.m.google_storage_bucket.x (runs the image "x", pinned (us-east5-docker.pkg.dev/p/r/fugaro-ghcr/o/fugaro-build:1.2.3@sha256:ab))`,
		"",
	})
	want := Refusal{Gate: coverGate, Address: "module.m.google_storage_bucket.x",
		Why: `runs the image "x", pinned (us-east5-docker.pkg.dev/p/r/fugaro-ghcr/o/fugaro-build:1.2.3@sha256:ab)`}
	if len(got) != 1 || got[0] != want {
		t.Errorf("refusals %+v, want %+v", got, want)
	}
	got = refusals(guardGate, []string{"module.m.x (delete)"})
	want = Refusal{Gate: guardGate, Address: "module.m.x", Why: "delete"}
	if len(got) != 1 || got[0] != want {
		t.Errorf("refusals %+v, want the guard's address alone", got)
	}
	got = refusals(guardGate, []string{"guard: no plan"})
	want = Refusal{Gate: guardGate, Why: "guard: no plan"}
	if len(got) != 1 || got[0] != want {
		t.Errorf("refusals %+v, want the refusal whole", got)
	}
}

// A cover item's content is a rule's own words, and one of those words carries
// a "): " of its own: the managed list's reason for google_compute_router_nat
// names the owner-run root in parentheses and goes on to say why
// ("(modules/compute/network.tf): the NAT is the runs' egress path, ...").
// The two shapes are told apart by the ACTIONS between the address's
// parentheses and that ": " — the guard's, and only the guard's
// (tf.ActionsText) — and not by the first "): " in the item, so this item's why
// is its whole content. A reader that cut at the first "): " instead would take
// "Fugaro's own compute-backend network (modules/compute/network.tf" for the
// actions and hand the owner a rule with that parenthesis dropped: the verdict
// the owner decides on would misquote the gate, and nothing else in the suite
// would notice.
//
// The item, the content and the reason are all read off the real cover and its
// real plan here rather than spelled out, so this test cannot drift from the
// rule it is about — and the premise it rests on (the content really carries a
// "): ") is asserted, so a reason reworded without one fails this test loudly
// instead of leaving it vacuous. The plan is admitted with the item as a
// WARNING (D1545: this is a content refusal the gate records), so the verdict
// it is read out of is Warnings and not Refusals; what the test pins is how the
// item's content is read, whatever half of the verdict it lands in.
func TestPlanRefusalsReadACoverItemsContentWhole(t *testing.T) {
	const addr = "module.managed.google_compute_router_nat.runs"
	r := newRig(t)
	r.managedShow(t, managedChange(addr, "google_compute_router_nat", []string{"delete", "create"},
		map[string]any{"name": "managed-nat", "id": "managed-nat", "project": gcpProject},
		map[string]any{"name": "managed-nat", "project": gcpProject}))

	// The removal is one the owner's list approves, so the guard admits it and
	// the finding below is the cover's rule about the resource itself. It is a
	// content finding D1545 records and warns about: the plan is admitted with
	// the finding, not refused for it.
	approved := r.approving(t, addr)
	v := gate(t, r, spec(t, r, managedCover(), approved))
	if !v.OK {
		t.Fatalf("a content refusal kept the plan from being admitted (D1545): %+v", v.Refusals)
	}

	// The same cover the gate was handed, read for its own items.
	c := managedCover()
	c.AllowDelete = []tf.DeleteEntry{approved}
	var item string
	for _, it := range c.NotCovered(r.plan(t), nil) {
		if strings.HasPrefix(it, addr+" (") && strings.HasSuffix(it, ")") {
			item = it
			break
		}
	}
	if item == "" {
		t.Fatalf("the cover's items carry nothing at %s: the fixture is not the one this test is about", addr)
	}
	content := item[len(addr)+2 : len(item)-1]
	if !strings.Contains(content, "): ") {
		t.Fatalf("this test is about a rule whose own words carry a \")): \" — a cover item with a parenthesis inside its content — and %s's reason no longer has one: %q", addr, content)
	}

	ref, ok := findRefusal(v.Warnings, coverGate, addr)
	if !ok {
		t.Fatalf("the cover warned about %s with no warning at its address: %+v", addr, v.Warnings)
	}
	if ref.Why != content {
		t.Errorf("the cover warning for %s carries\n%q\nwant the item's whole content\n%q", addr, ref.Why, content)
	}
	if got := refusals(coverGate, []string{item}); len(got) != 1 || got[0].Why != content || got[0].Address != addr {
		t.Errorf("refusals(%q) = %+v; want one refusal at %s carrying the content whole", item, got, addr)
	}
}

// The removal rule's refusal is rendered whole in both halves, and this is the
// test that pins it: rule 1 (removalRefusal) is ONE rule the guard and the cover
// both read, and each writes it in the item shape it has always written — the
// guard "<address> (<actions>): <why>", the cover "<address> (<why>)", with the
// actions inside the cover's own wrapper — so a reader of either reads one
// sentence about one change. Both copies are pinned here, and the why is read
// out of the verdict's own items rather than spelled out, so this test and the
// rule cannot drift.
//
// What the sentence may not name is a step past the refusal (D3427): no entry of
// any list admits an irreplaceable removal and a recreatable one needs none, so
// a refusal that offered the owner's delete list would offer one that does not
// work. The owner's own entry for exactly the object the plan removes is carried
// here too: the answer is the same with it as without it.
func TestGateRendersTheRemovalRulesRefusalWhole(t *testing.T) {
	r := newRig(t)
	r.managedShow(t, deleted(planBucket, "google_storage_bucket",
		map[string]any{"name": "fmgd-data", "id": "fmgd-data", "time_created": bucketCreated}))
	const want = "an irreplaceable removal: an apply cannot put it back"
	for name, allow := range map[string][]tf.DeleteEntry{
		"no entry at all":  nil,
		"the entry for it": {r.approving(t, planBucket)},
	} {
		t.Run(name, func(t *testing.T) {
			v := gate(t, r, spec(t, r, managedCover(), allow...))
			if v.OK {
				t.Fatal("an irreplaceable removal was admitted")
			}
			for gate, why := range map[string]string{
				guardGate: "delete: " + want,
				coverGate: "actions delete: " + want,
			} {
				ref, ok := findRefusal(v.Refusals, gate, planBucket)
				if !ok {
					t.Fatalf("the %s refused %s with no refusal at its address: %+v", gate, planBucket, v.Refusals)
				}
				if ref.Why != why {
					t.Errorf("the %s refusal for %s carries\n%q\nwant\n%q", gate, planBucket, ref.Why, why)
				}
			}
			// What a person reads: the address and the sentence, and nothing
			// that reads as a way past it.
			msg := (&RefusedError{Verdict: v}).Error()
			for _, said := range []string{planBucket, want} {
				if !strings.Contains(msg, said) {
					t.Errorf("the refusal does not say %q:\n%s", said, msg)
				}
			}
			noFlagName(t, msg)
			for _, never := range []string{"allow-delete", "the delete list", "Name an address"} {
				if strings.Contains(msg, never) {
					t.Errorf("the refusal names %q, which is a step that does not clear it:\n%s", never, msg)
				}
			}
			// Nothing is offered as listable either: no entry admits this
			// removal, so there is no address an approval could reach.
			if len(v.Listable) != 0 {
				t.Errorf("Listable %v, want it empty: no entry admits an irreplaceable removal", v.Listable)
			}
		})
	}
}

// A why past refusalWhyMax is not one of the removal rules' sentences, whose
// every part is bounded where the rule built it (refusalWhy): it is cut, with
// safetext.Field's own marker, rather than printed unbounded — the looser bound
// is for the identity the owner has to be able to paste, not a licence for a
// plan or a cover to write a screenful.
func TestARefusalWhyPastItsBoundIsCut(t *testing.T) {
	item := "module.managed.google_storage_bucket.x (an address the rule refused " + strings.Repeat("a", refusalWhyMax) + ")"
	got := refusals(coverGate, []string{item})
	if len(got) != 1 {
		t.Fatalf("refusals %+v, want one refusal", got)
	}
	if n := utf8.RuneCountInString(got[0].Why); n > refusalWhyMax {
		t.Errorf("the why is %d runes, past the %d a verdict carries", n, refusalWhyMax)
	}
	if !strings.HasSuffix(got[0].Why, "…") {
		t.Errorf("the why %d runes long is not marked as cut: %q", utf8.RuneCountInString(got[0].Why), got[0].Why)
	}
}

// The wider bound belongs to the removal rules' own sentences and not to every
// gate, and not to every line of the gates that write them (the review finding
// on the Task 6.3 bound: refusalWhy lifted the safetext.Field cut to
// refusalWhyMax — some 22.5 kB — for the cost gate's whys, and then for every
// why of the two list-judging gates, most of which is the plan's own text). The
// two directions of the sentence test are
// TestACoverWhyThatIsNotARemovalRuleIsOneField and
// TestACoverWhyThatIsARemovalRuleKeepsItsIdentityWhole; this is the gate that
// never writes one of those sentences at all.
//
// A cost finding is the plan's own values about what a change states
// (tf.ManagedCostFinding) and names an identity nowhere, so its why is one
// Field, cut at FieldMax with Field's own marker.
func TestOnlyARemovalRulesSentenceGetsTheIdentitysBound(t *testing.T) {
	long := strings.Repeat("a", safetext.FieldMax*3)
	item := "module.managed.google_storage_bucket.x (machine_type: " + long + ")"

	cost := refusals(costGate, []string{item})
	if len(cost) != 1 {
		t.Fatalf("refusals %+v, want one refusal", cost)
	}
	if n := utf8.RuneCountInString(cost[0].Why); n > safetext.FieldMax {
		t.Errorf("the cost gate's why is %d runes, past the %d one Field writes: the identity bound is not the cost gate's to use", n, safetext.FieldMax)
	}
	if !strings.HasSuffix(cost[0].Why, "…") {
		t.Errorf("the cost gate's why is not marked as cut: %q", cost[0].Why)
	}
	if strings.Contains(cost[0].Why, long) {
		t.Errorf("the cost gate's why carries the plan's %d-rune value unbounded", len(long))
	}
}

// findRefusal is the refusal one gate made about one address, and whether it
// made one.
func findRefusal(rs []Refusal, gate, address string) (Refusal, bool) {
	for _, r := range rs {
		if r.Gate == gate && r.Address == address {
			return r, true
		}
	}
	return Refusal{}, false
}

// A guard that refuses with nothing readable fails closed all the same: OK is
// not read off the refusals the message turns into, but off the list the guard
// returned, so a line with no words in it is still a refusal.
func TestGateGuardErrorWithEmptyMessageIsNotOK(t *testing.T) {
	for _, msg := range []string{"", "  \n "} {
		old := guardManaged
		guardManaged = func(*tf.Plan, tf.RemovalFacts, []string) ([]string, []string) {
			return []string{msg}, nil
		}
		r := newRig(t)
		r.show(t, bucket(planBucket))
		v := gate(t, r, spec(t, r, admitAll{}))
		guardManaged = old
		if v.OK {
			t.Errorf("a guard that refused with %q was admitted", msg)
		}
	}
}

// The red step of the delete rule, and the rule it is about: the owner's list
// is one half of the decision and the resource is the other. A cover that
// judges no delete at all — the shape a cover would have to have for the
// address alone to decide, and the fail-closed case the wiring exists for —
// must not have a listed delete admitted through it: the resource is never
// read, and an address on the owner's list is not a judgement of it.
//
// The removal is a recreatable one — a Cloud Run job (D3430) — so rule 1 admits
// it and the unjudging cover's answer is the plan's only refusal; a type rule 1
// refuses would be refused by both halves for a reason of its own, which is not
// the rule here (TestGateRendersTheRemovalRulesRefusalWhole).
func TestGateRefusesAListedDeleteTheCoverDoesNotJudge(t *testing.T) {
	r := newRig(t)
	r.show(t, removing(planJob, "google_cloud_run_v2_job", []string{"delete"}, managedJobBefore(), nil))
	v := gate(t, r, spec(t, r, judgesNothing{}, r.approving(t, planJob)))
	if v.OK {
		t.Fatal("a delete of an address on the owner's list was admitted by a cover that judges no delete")
	}
	if len(v.Refusals) != 1 {
		t.Fatalf("refusals %v, want the cover's one", v.Refusals)
	}
	got := v.Refusals[0]
	if got.Gate != coverGate || got.Address != planJob || !strings.Contains(got.Why, "not judged") {
		t.Errorf("refusal %+v, want the cover's refusal of %s saying the resource was not judged", got, planJob)
	}
	// The list is what the unjudging cover cannot be told, and not what refuses
	// this removal: rule 1 admits a recreatable one, so with no address on the
	// list the same cover has nothing to refuse and the plan passes.
	if v := gate(t, r, spec(t, r, judgesNothing{})); !v.OK || len(v.Refusals) != 0 {
		t.Errorf("refusals %v, want none: a recreatable removal needs no entry (D3427)", v.Refusals)
	}
}

// A replace is a delete here as it is everywhere else in the rule: the remove
// half of either of terraform's two orders is what rule 1 reads, so a cover
// that judges nothing refuses a listed replace exactly as it refuses a listed
// destroy — the created half being read elsewhere is not the point.
func TestGateRefusesAListedReplaceTheCoverDoesNotJudge(t *testing.T) {
	for _, order := range [][]string{{"delete", "create"}, {"create", "delete"}} {
		t.Run(strings.Join(order, ","), func(t *testing.T) {
			r := newRig(t)
			r.show(t, removing(planJob, "google_cloud_run_v2_job", order, managedJobBefore(),
				map[string]any{"name": tf.ManagedPrefix + "job"}))
			v := gate(t, r, spec(t, r, judgesNothing{}, r.approving(t, planJob)))
			if v.OK {
				t.Fatal("a replace of an address on the owner's list was admitted by a cover that judges no delete")
			}
			if len(v.Refusals) != 1 {
				t.Fatalf("refusals %v, want the cover's one", v.Refusals)
			}
			got := v.Refusals[0]
			if got.Gate != coverGate || got.Address != planJob || !strings.Contains(got.Why, "not judged") {
				t.Errorf("refusal %+v, want the cover's refusal of %s saying the resource was not judged", got, planJob)
			}
		})
	}
}

// Gate hands the cover the same facts it hands the guard, so the two cannot be
// given different ones — which is how a removal could be refused by one of them
// and admitted by the other (tf's TestCoverAndGuardAgree pins the rule; this
// pins the wiring).
func TestGateHandsTheCoverTheSameRemovalFactsAsTheGuard(t *testing.T) {
	var covered, guarded tf.RemovalFacts
	old := guardManaged
	guardManaged = func(_ *tf.Plan, facts tf.RemovalFacts, _ []string) ([]string, []string) {
		guarded = facts
		return nil, nil
	}
	t.Cleanup(func() { guardManaged = old })
	r := newRig(t)
	r.show(t, removing(planJob, "google_cloud_run_v2_job", []string{"delete"},
		map[string]any{"name": "fmgd-job", "id": "fmgd-job"}, nil))
	facts := tf.RemovalFacts{People: []string{"user:owner@example.com"}, InFlight: []tf.InFlightJob{{Name: "fmgd-job"}}}
	s := spec(t, r, admitAll{facts: &covered})
	s.Removal = facts
	if v := gate(t, r, s); !v.OK {
		t.Fatalf("a recreatable delete both gates admit is refused: %v", v.Refusals)
	}
	if !slices.Equal(guarded.People, facts.People) || !slices.Equal(guarded.InFlight, facts.InFlight) {
		t.Errorf("the guard was handed %+v, want the spec's own facts", guarded)
	}
	if !slices.Equal(covered.People, guarded.People) || !slices.Equal(covered.InFlight, guarded.InFlight) {
		t.Errorf("the guard was handed %+v and the cover %+v, want the same facts", guarded, covered)
	}
}

// Rule 1 admits a recreatable removal and does not end the walk: the resource
// the removal takes away is judged by the allowlist exactly as a create is, so
// a job whose name is outside the managed prefix is refused by the resource
// rules although its removal needs no entry at all (D3427).
func TestGateJudgesARecreatableRemovalOnItsResource(t *testing.T) {
	r := newRig(t)
	r.managedShow(t, deleted(planJob, "google_cloud_run_v2_job", managedJobBefore()))
	if v := gate(t, r, spec(t, r, managedCover())); !v.OK {
		t.Errorf("a recreatable removal of a resource the allowlist admits is refused: %v", v.Refusals)
	}
	// The resource is read although rule 1 admitted its removal: this job's
	// name does not carry the managed prefix.
	outside := managedJobBefore()
	outside["name"] = "fugaro-job"
	r.managedShow(t, deleted(planJob, "google_cloud_run_v2_job", outside))
	v := gate(t, r, spec(t, r, managedCover()))
	if v.OK {
		t.Fatal("a recreatable removal of a resource outside the managed prefix was admitted")
	}
	if len(v.Refusals) != 1 || v.Refusals[0].Gate != coverGate || !strings.Contains(v.Refusals[0].Why, "outside the managed prefix") {
		t.Errorf("refusals %v, want the cover's prefix refusal of %s", v.Refusals, planJob)
	}
}

// An upgrade's own replace: the addresses a caller matched out of THIS plan
// (infra.LauncherGrantUpgrade, which reads both halves of each change before
// naming it) reach the gate as Spec.Upgrade, and are admitted — with no entry
// on the owner's list, because nobody approved them and there is nothing for
// the owner to approve: the change is what the upgrade itself makes. The cover
// is still asked about the CREATE the same change makes: it refuses a change
// carrying a delete as one fact (tf.Cover.NotCovered), so a create half no
// managed plan may carry has to reach it as the create it is
// (tf.WithoutRemovals) — this is the arm that fails if that line is dropped.
func TestGateAdmitsAnUpgradesOwnReplaceAndJudgesItsCreate(t *testing.T) {
	const addr = "module.managed.google_storage_bucket.fmgd_data"
	replace := func(name string) map[string]any {
		return managedChange(addr, "google_storage_bucket", []string{"delete", "create"},
			map[string]any{"name": "fmgd-data", "time_created": bucketCreated},
			map[string]any{"name": name, "public_access_prevention": "enforced", "uniform_bucket_level_access": true})
	}
	upgrading := func(t *testing.T, r *rig) Spec {
		t.Helper()
		s := spec(t, r, managedCover())
		s.Upgrade = []string{addr}
		return s
	}
	r := newRig(t)
	r.managedShow(t, replace("fmgd-data"))
	if v := gate(t, r, upgrading(t, r)); !v.OK {
		t.Fatalf("the upgrade's own replace is refused: %v", v.Refusals)
	}
	// The same plan with no upgrade named: both gates refuse it, so the
	// admission above is the list and not a plan that was going to pass.
	if v := gate(t, r, spec(t, r, managedCover())); v.OK {
		t.Fatal("a replace no upgrade named was admitted")
	}
	// The create half is judged: this plan's bucket is outside the managed
	// prefix, and the cover says so about the create the replace makes — which
	// it can only read once the removal half is off the question.
	r.managedShow(t, replace("fugaro-tfstate-"+gcpProject))
	v := gate(t, r, upgrading(t, r))
	if v.OK {
		t.Fatal("an upgrade's replace of a resource outside the managed prefix was admitted")
	}
	if len(v.Refusals) == 0 || !strings.Contains(v.Refusals[0].Why, "outside the managed prefix") {
		t.Errorf("refusals %v, want the cover's prefix refusal of %s", v.Refusals, addr)
	}
}

// The minter rows this binary's own update removes when the
// launcher-does-not-mint switch is turned off reach the managed gate the same
// way the launcher upgrade's replaces do: infra.IdentityAllowDelete names them
// out of THIS plan and they go through Spec.Upgrade, where GuardManaged admits
// a delete whose address it was given (LM20, F25). Rule 1 refuses one of them
// on its own — the people's row names a member no roster records (D3430) — so
// the address is the whole of what makes THAT one this binary's own removal,
// and without it the switch-off plan is stopped (CLAUDE.md's HARD RULE about
// `fugaro update`). The orchestrator's row needs no address: it grants one of
// Fugaro's OWN accounts (tf.OrchestratorAccountID, the account the installation
// module creates for the resident orchestrator), so its class is recreatable
// and rule 1 admits it either way.
func TestManagedGuardAdmitsTheMinterRowDeletes(t *testing.T) {
	const peopleRow = `module.firebase.google_service_account_iam_member.minter["user:launcher@example.com"]`
	const orchestratorRow = "module.installation.google_service_account_iam_member.orchestrator_token_minter[0]"
	minterRow := func(addr, member string) map[string]any {
		return deleted(addr, "google_service_account_iam_member", map[string]any{
			"member": member, "role": "projects/" + gcpProject + "/roles/fugaroTokenMinter",
			"service_account_id": "projects/" + gcpProject + "/serviceAccounts/fugaro-token-signer@" + gcpProject + ".iam.gserviceaccount.com"})
	}
	r := newRig(t)
	r.managedShow(t,
		minterRow(peopleRow, "user:launcher@example.com"),
		minterRow(orchestratorRow, "serviceAccount:"+tf.OrchestratorAccountID+"@"+gcpProject+".iam.gserviceaccount.com"))
	// The plan the switch-off stage plans: the same two deletes with
	// people_minter = false in the plan's own variables, which is the whole of
	// what makes them this binary's own removals rather than a roster that
	// shrank (infra.PeopleMinter).
	sh := r.script["show"].(map[string]any)
	var doc map[string]any
	if err := json.Unmarshal([]byte(sh["stdout"].(string)), &doc); err != nil {
		t.Fatal(err)
	}
	doc["variables"] = map[string]any{"people_minter": map[string]any{"value": false}}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	sh["stdout"] = string(b)

	named := infra.IdentityAllowDelete(r.plan(t), infra.PeopleMinter(r.plan(t)))
	if !slices.Equal(named, []string{peopleRow, orchestratorRow}) {
		t.Fatalf("IdentityAllowDelete named %q, want the two minter rows", named)
	}
	upgrading := func(t *testing.T, r *rig) Spec {
		t.Helper()
		s := spec(t, r, managedCover())
		s.Upgrade = infra.IdentityAllowDelete(r.plan(t), infra.PeopleMinter(r.plan(t)))
		return s
	}
	v := gate(t, r, upgrading(t, r))
	if !v.OK {
		t.Fatalf("the minter rows' own deletes are refused: %v", v.Refusals)
	}
	if len(v.Warnings) != 0 {
		t.Fatalf("the minter rows' own deletes are warned about rather than admitted: %v", v.Warnings)
	}
	// The same plan with no address named: rule 1 judges each removal by what
	// it deletes (D3430), and the two rows part there — the people's names a
	// person the roster does not record, which is membership and irreplaceable,
	// and the orchestrator's is a binding this installation's own module wrote
	// on an account of Fugaro's, which is recreatable. That is what the address
	// list is for, and it is the whole of what it is for: the removal the SAME
	// update writes again is admitted because the caller read both halves of
	// that change, not because anything approves it (F25).
	v = gate(t, r, spec(t, r, managedCover()))
	if v.OK {
		t.Fatal("a grant to a person no roster records was admitted without the upgrade's own address list")
	}
	if _, ok := findRefusal(v.Refusals, guardGate, peopleRow); !ok {
		t.Errorf("refusals %+v, want the guard's refusal of %s for the class of the grant it removes", v.Refusals, peopleRow)
	}
	if _, ok := findRefusal(v.Refusals, guardGate, orchestratorRow); ok {
		t.Errorf("refusals %+v, want no refusal of %s: a grant to one of Fugaro's own accounts is recreatable by class", v.Refusals, orchestratorRow)
	}
}

// D3450 at the gate, and the second half of the rule DG1a carries: a
// recreatable removal of a job an execution is running on, or of the account
// that job runs as, is left for a later update — one line, in both halves, the
// same fact whole-root retirement defers on (F38/F42) — rather than refused for
// ever or applied under a running execution.
func TestGateDefersARecreatableRemovalWhileARunIsExecuting(t *testing.T) {
	const account = tf.ManagedPrefix + "run"
	const line = "a run is executing on " + tf.ManagedPrefix + "job, and a later update removes it once that run has finished"
	facts := tf.RemovalFacts{InFlight: []tf.InFlightJob{{Name: tf.ManagedPrefix + "job", Account: account}}}
	for name, tc := range map[string]struct {
		addr   string
		change map[string]any
	}{
		"the job itself": {planJob, deleted(planJob, "google_cloud_run_v2_job", managedJobBefore())},
		"the account it runs as": {planAccount, deleted(planAccount, "google_service_account",
			map[string]any{"account_id": account})},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.managedShow(t, tc.change)
			s := spec(t, r, managedCover())
			s.Removal = facts
			v := gate(t, r, s)
			if v.OK {
				t.Fatal("a removal a run is executing under was admitted")
			}
			for _, gate := range []string{guardGate, coverGate} {
				ref, ok := findRefusal(v.Refusals, gate, tc.addr)
				if !ok {
					t.Fatalf("the %s refused %s with no refusal at its address: %+v", gate, tc.addr, v.Refusals)
				}
				if !strings.Contains(ref.Why, line) {
					t.Errorf("the %s refusal for %s is %q, want it to leave the removal to a later update", gate, tc.addr, ref.Why)
				}
			}
		})
	}
}

// A listed address with no resource in the plan changes nothing: the list is
// read per change, so a stale entry — an address the plan no longer carries —
// neither admits nor refuses anything.
func TestGateAdmitsAListedAddressThePlanDoesNotCarry(t *testing.T) {
	r := newRig(t)
	r.managedShow(t, managedChange("module.managed.google_storage_bucket.data", "google_storage_bucket",
		[]string{"create"}, nil, map[string]any{"name": "fmgd-data", "time_created": bucketCreated}))
	if v := gate(t, r, spec(t, r, managedCover(), entry("module.managed.google_compute_instance.gone", "type=google_compute_instance id=gone"))); !v.OK {
		t.Errorf("a listed address the plan does not carry changed the verdict: %v", v.Refusals)
	}
}

// A list never authorizes a create: the delete list is read for the change that
// removes something and for nothing else, so a create at an address on it is
// judged by the allowlist exactly as one at an address that is not — the same
// plan, and since D1545 the same verdict either way: a type off the managed
// allowlist is a content finding the gate records and warns about, and the list
// neither adds it nor removes it. TestGateListNeverAuthorizesACreateThroughACoverThatJudgesNothing
// takes the same rule through a cover that cannot be told the list.
func TestGateListNeverAuthorizesACreate(t *testing.T) {
	const gone = "module.managed.google_compute_instance.gone"
	r := newRig(t)
	r.managedShow(t, managedChange(gone, "google_compute_instance", []string{"create"}, nil, map[string]any{}))
	for _, tc := range []struct {
		name string
		spec Spec
	}{
		{"with the address listed", spec(t, r, managedCover(), r.approving(t, gone))},
		{"with no list at all", spec(t, r, managedCover())},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := gate(t, r, tc.spec)
			if !v.OK {
				t.Fatalf("a create whose type is off the allowlist is a content finding, admitted with a warning (D1545): %+v", v.Refusals)
			}
			if len(v.Warnings) != 1 || v.Warnings[0].Gate != coverGate || v.Warnings[0].Address != gone ||
				v.Warnings[0].Why != "a resource type outside the managed project's allowlist" {
				t.Errorf("warnings %+v, want the cover's single type finding of %s, whatever the list holds", v.Warnings, gone)
			}
		})
	}
}

// The same rule through the cover that cannot be told the list: an address on
// the owner's list is read for the change that removes something and for
// nothing else there either, so a create at a listed address is admitted
// exactly as one at an address that is not. It is one rule, and unjudgedDeletes
// reads the actions to apply it — a predicate that refused every listed address
// whatever the change would fail here.
func TestGateListNeverAuthorizesACreateThroughACoverThatJudgesNothing(t *testing.T) {
	r := newRig(t)
	r.show(t, change(planBucket, "google_storage_bucket", []string{"create"}, map[string]any{"name": "fugaro-runs-" + gcpProject}))
	for _, allow := range [][]tf.DeleteEntry{nil, {r.approving(t, planBucket)}} {
		if v := gate(t, r, spec(t, r, judgesNothing{}, allow...)); !v.OK || len(v.Refusals) != 0 {
			t.Errorf("a create with %v listed gives %v, want it admitted: the list is read for a remove and for nothing else", allow, v.Refusals)
		}
	}
}

// The managed path receives Spec.Imports: the cover a managed apply hands Gate
// is told the list beside the plan as tf.Deletable, and an import discovery did
// not find is refused through that branch exactly as through a plain tf.Cover.
// TestGateImportsMustBeOnTheSpecList above takes the other branch, because
// tf.Cover is not Deletable and only that test's cover is.
func TestGateManagedCoverReceivesSpecImports(t *testing.T) {
	const addr = "module.managed.google_storage_bucket.data"
	id := gcpProject + "/data-bucket"
	r := newRig(t)
	imp := managedChange(addr, "google_storage_bucket", []string{"no-op"}, nil, map[string]any{"name": "fmgd-data", "time_created": bucketCreated})
	imp["change"].(map[string]any)["importing"] = map[string]any{"id": id}
	r.managedShow(t, imp)
	s := spec(t, r, managedCover())
	v := gate(t, r, s)
	if v.OK {
		t.Fatal("an import discovery did not find was admitted by the managed cover")
	}
	if len(v.Refusals) != 1 || v.Refusals[0].Gate != coverGate || !strings.Contains(v.Refusals[0].Why, "which this run's discovery did not find") {
		t.Fatalf("refusals %v, want the managed cover's missing-import refusal of %s", v.Refusals, addr)
	}
	// The same plan with the key discovery wrote: the list is what admitted it,
	// so the branch that hands the cover its inputs is the one under test.
	s.Imports = []tf.ImportKey{{Address: addr, ID: id}}
	if v := gate(t, r, s); !v.OK {
		t.Errorf("an import discovery found was refused by the managed cover: %v", v.Refusals)
	}
}

// D3427's other direction at the gate: a recreatable removal is admitted with
// nothing in the owner's list at all. The list is not read for it, so an entry
// bound to another object neither refuses the removal nor admits one the class
// refuses — and the one removal-shaped content finding the walk still writes,
// an action_reason the rule does not know (D1545), is recorded and warned while
// the plan goes on.
func TestGateAdmitsARecreatableDeleteWithNoList(t *testing.T) {
	r := newRig(t)
	r.managedShow(t, deleted(planJob, "google_cloud_run_v2_job", managedJobBefore()))
	for name, allow := range map[string][]tf.DeleteEntry{
		"no entry at all":             nil,
		"an entry for another object": {entry(planJob, "type=google_cloud_run_v2_job name=fmgd-other")},
		"the entry for it":            {r.approving(t, planJob)},
	} {
		t.Run(name, func(t *testing.T) {
			v := gate(t, r, spec(t, r, managedCover(), allow...))
			if !v.OK || len(v.Refusals) != 0 {
				t.Fatalf("refusals %v, want a recreatable removal admitted: no entry admits one and none is needed", v.Refusals)
			}
			if len(v.Warnings) != 0 {
				t.Errorf("warnings %v, want none: nothing about this removal is a content finding", v.Warnings)
			}
		})
	}
	odd := deleted(planJob, "google_cloud_run_v2_job", managedJobBefore())
	odd["action_reason"] = "delete_because_something_newer"
	r.managedShow(t, odd)
	v := gate(t, r, spec(t, r, managedCover()))
	if !v.OK || len(v.Refusals) != 0 {
		t.Fatalf("refusals %v, want the removal admitted: the reason beside it is content", v.Refusals)
	}
	if len(v.Warnings) != 1 || v.Warnings[0].Gate != coverGate || !strings.Contains(v.Warnings[0].Why, "action_reason") {
		t.Errorf("warnings %+v, want the cover's one action_reason finding for %s", v.Warnings, planJob)
	}
}

// The cover receives Spec.Imports: an import discovery did not list is refused,
// one it listed is admitted.
func TestGateImportsMustBeOnTheSpecList(t *testing.T) {
	id := gcpProject + "/data-bucket"
	imp := bucket(planBucket)
	imp["change"].(map[string]any)["importing"] = map[string]any{"id": id}
	imp["change"].(map[string]any)["actions"] = []string{"no-op"}
	r := newRig(t)
	r.show(t, imp)
	s := spec(t, r, cover())
	if v := gate(t, r, s); v.OK {
		t.Error("an import discovery did not find was admitted")
	}
	s.Imports = []tf.ImportKey{{Address: planBucket, ID: id}}
	if v := gate(t, r, s); !v.OK {
		t.Errorf("an import discovery found was refused: %v", v.Refusals)
	}
}

// The cost list (Task 1.3) is enforced here, in the verdict, and nowhere else:
// a plan the guard and the cover both admit but that states a blocked cost
// attribute is admitted WITH the block recorded as a warning. D1545 makes the
// blocked attribute audit-only, exactly as it makes the cover's content
// refusals audit-only, so this test pins the demotion rather than a refusal —
// dropping the wiring from Gate still turns it red, because the warning
// disappears with it.
//
// The name is kept although the block no longer refuses: reconciliation.md and
// docs/plans cite TestGateRefusesABlockedCostAttribute by name, and the test
// they mean is this one.
func TestGateRefusesABlockedCostAttribute(t *testing.T) {
	const svc = "module.managed.google_cloud_run_v2_service.api"
	r := newRig(t)
	r.show(t, change(svc, "google_cloud_run_v2_service", []string{"create"}, map[string]any{
		"template": []any{map[string]any{"scaling": []any{map[string]any{"min_instance_count": 3}}}}}))
	v := gate(t, r, spec(t, r, admitAll{}))
	if !v.OK {
		t.Fatalf("a blocked cost attribute is a warning, not a refusal (D1545): %+v", v.Refusals)
	}
	if len(v.Refusals) != 0 {
		t.Fatalf("refusals %v, want none: the block is a warning", v.Refusals)
	}
	w, ok := findRefusal(v.Warnings, costGate, svc)
	if !ok {
		t.Fatalf("warnings %+v, want the cost gate's block of %s", v.Warnings, svc)
	}
	if !strings.Contains(w.Why, "cloud-run-min-instances") {
		t.Errorf("the warning's why is %q, want the cost entry's own words", w.Why)
	}
	if applied := r.applied(t); len(applied) != 0 {
		t.Errorf("the gate applied something: %v", applied)
	}
}

// And the ordinary plan beside it: a service with min instances 0 fires no
// entry, so the cost gate does not refuse ordinary work.
func TestGateAdmitsAPlanBelowTheCostLines(t *testing.T) {
	r := newRig(t)
	r.show(t, change("module.managed.google_cloud_run_v2_service.api", "google_cloud_run_v2_service", []string{"create"}, map[string]any{
		"template": []any{map[string]any{"scaling": []any{map[string]any{"min_instance_count": 0}}}}}))
	if v := gate(t, r, spec(t, r, admitAll{})); !v.OK {
		t.Fatalf("a plan below the cost lines is refused: %v", v.Refusals)
	}
}

// A plan the guard refuses and that also states a blocked cost attribute
// returns every finding: the guard's refusal in Refusals, and the cost block in
// Warnings (D1545). The refusal contract is "every finding", and a plan that is
// not OK still carries the warnings it earned.
func TestGateReturnsTheCostRefusalAlongsideTheGuards(t *testing.T) {
	const svc = "module.managed.google_cloud_run_v2_service.api"
	r := newRig(t)
	r.show(t,
		change(planBucket, "google_storage_bucket", []string{"delete"}, nil),
		change(svc, "google_cloud_run_v2_service", []string{"create"}, map[string]any{
			"template": []any{map[string]any{"scaling": []any{map[string]any{"min_instance_count": 3}}}}}))
	v := gate(t, r, spec(t, r, admitAll{}))
	var guarded bool
	for _, ref := range v.Refusals {
		guarded = guarded || (ref.Gate == guardGate && ref.Address == planBucket)
	}
	if v.OK || !guarded {
		t.Errorf("verdict %+v, want not OK with the guard's refusal", v)
	}
	if _, ok := findRefusal(v.Warnings, costGate, svc); !ok {
		t.Errorf("warnings %+v, want the cost gate's block of %s beside the guard's refusal", v.Warnings, svc)
	}
}

// A flag-only finding is carried in Verdict.Flags, shown to whoever confirms,
// and never makes the plan not OK.
func TestGateCarriesAFlagOnlyFindingWithoutRefusing(t *testing.T) {
	const addr = "module.managed.google_cloud_run_v2_service.api"
	old := costFindings
	costFindings = func(*tf.Plan) []tf.ManagedCostFinding {
		return []tf.ManagedCostFinding{{Entry: "test-flag", Address: addr, Detail: "the size is large", Block: false}}
	}
	t.Cleanup(func() { costFindings = old })
	r := newRig(t)
	r.show(t, bucket(planBucket))
	v := gate(t, r, spec(t, r, admitAll{}))
	if !v.OK {
		t.Errorf("a flag-only finding made the plan not OK: %+v", v)
	}
	if len(v.Refusals) != 0 {
		t.Errorf("refusals %v, want none", v.Refusals)
	}
	if len(v.Flags) != 1 || v.Flags[0].Gate != costGate || v.Flags[0].Address != addr ||
		!strings.Contains(v.Flags[0].Why, "test-flag") {
		t.Errorf("flags %+v, want the finding", v.Flags)
	}
}

// The guard Gate calls carries no advice of its own (Task 3.2's review,
// finding 1): tf.Guard's sentence names the flag a managed apply refuses, and
// the sentence a managed refusal ends with is the apply's, chosen from the
// verdict. The guard Gate calls is tf.GuardManaged, which takes no advice
// argument at all; this holds the source.
func TestGateGuardCarriesNoAdviceOfItsOwn(t *testing.T) {
	p := &tf.Plan{ResourceChanges: []tf.ResourceChange{{Address: planBucket, Change: tf.Change{Actions: []string{"delete"}}}}}
	refused, _ := guardManaged(p, tf.RemovalFacts{}, nil)
	if len(refused) == 0 {
		t.Fatal("the guard admitted an unlisted delete")
	}
	for _, line := range refused {
		if strings.Contains(line, "allow-delete") || strings.Contains(line, tf.AllowDeleteAdvice) {
			t.Errorf("the gate's guard carries tf.Guard's advice:\n%s", line)
		}
	}
}

// The bound belongs to the SENTENCE and not to the gate (the review finding on
// the Task 6.3 bound): printsRemovalIdentity switched on the gate, so every why
// of the guard and cover gates got refusalWhyMax — some 22.5 kB, unbounded in
// the number of lines — although most of what those two gates write is not a
// removal rule's sentence at all. The plan-authored ones are the cover's own:
// its action_reason line (managed_cover.go), and the image and provider strings
// internal/infra/tf writes beside it, all of which the plan wrote. A removal
// rule's sentence prints the identity of the object the plan removes for its
// reader to copy into fugaro allow-delete, and that is the whole reason the
// bound is wide — so a line that is not one of those sentences is one
// safetext.Field, whichever gate it came through.
//
// Mutation (decide the bound by the gate again): the cover assertion fails, and
// the plan's own action_reason text is echoed whole.
func TestACoverWhyThatIsNotARemovalRuleIsOneField(t *testing.T) {
	long := strings.Repeat("a", safetext.FieldMax*3)
	// The cover's own line, in the shape it reaches refusals in: the address,
	// the actions, and the rule that refused it — this one the plan's
	// action_reason, which no removal rule wrote.
	item := "module.managed.google_storage_bucket.x (actions delete: action_reason " + long + ", which the managed delete rule does not know)"
	got := refusals(coverGate, []string{item})
	if len(got) != 1 {
		t.Fatalf("refusals %+v, want one refusal", got)
	}
	if strings.Contains(got[0].Why, long) {
		t.Errorf("the cover's why carries the plan's %d-rune action_reason whole: the wider bound is for the identity a removal rule prints, and this line is the plan's own text", len(long))
	}
	if n := utf8.RuneCountInString(got[0].Why); n > safetext.FieldMax {
		t.Errorf("the cover's why is %d runes, past the %d one Field writes", n, safetext.FieldMax)
	}
	if !strings.HasSuffix(got[0].Why, "…") {
		t.Errorf("the cover's why is not marked as cut: %q", got[0].Why)
	}
}

// And the other direction, on the same gate: a why that IS one of those
// sentences is carried whole, because the identity in it is what its reader
// records. The sentence is tf.Approves' own, with the identity the plan shows
// longer than one Field — the case refusalWhyMax exists for — and the
// assertion is on the identity itself rather than on a length: a why cut
// anywhere inside it is an approval of nothing.
func TestACoverWhyThatIsARemovalRuleKeepsItsIdentityWhole(t *testing.T) {
	name := strings.Repeat("b", safetext.FieldMax*3)
	rc := tf.ResourceChange{Address: "module.managed.google_storage_bucket.x", Mode: "managed",
		Type: "google_storage_bucket", ProviderName: "registry.terraform.io/hashicorp/google",
		Change: tf.Change{Actions: []string{"delete"}, Before: map[string]any{"id": name, "name": name, "project": "proj-1", "time_created": "2026-01-02T03:04:05Z"}}}
	id := tf.RemovedIdentity(rc)
	if !id.Identifies() {
		t.Fatalf("the fixture's before view identifies nothing: %v", id)
	}
	ok, why := tf.Approves([]tf.DeleteEntry{{Address: rc.Address, Before: "type=google_storage_bucket name=other"}}, rc)
	if ok {
		t.Fatal("the fixture's entry approved the removal, so there is no why to bound")
	}
	got := refusals(coverGate, []string{rc.Address + " (actions delete: " + why + ")"})
	if len(got) != 1 {
		t.Fatalf("refusals %+v, want one refusal", got)
	}
	if !strings.Contains(got[0].Why, id.String()) {
		t.Errorf("the why does not carry the plan's identity whole, so the owner cannot record the entry it approves:\n%q", got[0].Why)
	}
	if n := utf8.RuneCountInString(got[0].Why); n > refusalWhyMax {
		t.Errorf("the why is %d runes, past the %d a verdict carries", n, refusalWhyMax)
	}
}

// RefusedOnlyForRemovals is the question internal/cli's gateDeleteLeft asks
// before it hands the owner their own --allow-delete (the flag stands the whole
// gate down, so it may only be offered for a plan nothing else refused), and
// this is the pin on its answers: the addresses it is asked about are the
// caller's own (tf.Listable), the two halves of the gate's refusal of one
// removal both count as that removal's, and a refusal about anything else — a
// cost refusal at the removal's own address included, or one about the plan
// rather than a change of it — is not.
//
// The end-to-end arms of the same decision are internal/cli's
// (TestUpdateManagedMixedRefusalsLeaveTheRemovalNoCommand and
// TestUpdateManagedStageRefusesARemoval); what a test there cannot build is a
// verdict by hand, which is what the last two rows need.
func TestRefusedOnlyForRemovals(t *testing.T) {
	const (
		removal = "module.installation.google_storage_bucket.uploads"
		grant   = `module.installation.google_storage_bucket_iam_member.runs_outsider["user:a@example.com"]`
	)
	// The cover refuses a removal too — "actions delete" is outside what a run
	// announces — and that line is the same fact as the guard's, so a refusal by
	// either of those two gates is the removal's. The cost list's is not, at any
	// address: it refuses a change that creates, which the flag does not admit.
	guardLine := Refusal{Gate: guardGate, Address: removal, Why: "delete"}
	coverLine := Refusal{Gate: coverGate, Address: removal, Why: "actions delete"}
	admits := []string{removal}
	for _, tc := range []struct {
		name    string
		verdict Verdict
		admits  []string
		want    bool
	}{
		{"the guard's refusal alone", Verdict{Refusals: []Refusal{guardLine}}, admits, true},
		{"the same removal as both gates refuse it", Verdict{Refusals: []Refusal{guardLine, coverLine}}, admits, true},
		{"a grant beside the removal the cover refused", Verdict{Refusals: []Refusal{guardLine, coverLine,
			{Gate: coverGate, Address: grant, Why: "a member the review did not list"}}}, admits, false},
		{"a cost refusal beside the removal", Verdict{Refusals: []Refusal{guardLine, coverLine,
			{Gate: costGate, Why: "nvidia-l4"}}}, admits, false},
		// The one the addresses alone cannot tell: a replace is one address the
		// delete rule refuses for its removal and the cost list refuses for what
		// its create half states, so the address is on admits and the flag would
		// apply the create the cost list blocked.
		{"a cost refusal at the removal's own address", Verdict{Refusals: []Refusal{guardLine, coverLine,
			{Gate: costGate, Address: removal, Why: "nvidia-l4: an attached GPU"}}}, admits, false},
		{"a removal no list admits", Verdict{Refusals: []Refusal{guardLine, coverLine}}, nil, false},
		{"a plan-level refusal", Verdict{Refusals: []Refusal{{Gate: coverGate, Why: "no plan"}}}, admits, false},
		// The clause the row above cannot pin: its admits holds no empty
		// address, so the containment test alone already answers no. An address
		// is the plan's own text, and tf.Listable reads a change's actions and
		// whether it moved and not the shape of the address — so a document
		// carrying a change with an empty address puts "" on admits, and a
		// refusal with no address at all (a gate that refused the plan and
		// listed no change) then reads as that removal's on the addresses
		// alone. Nothing an owner can type approves an empty address, so the
		// clause answers no and the flag stays unoffered.
		{"a plan-level refusal beside an address the plan left empty",
			Verdict{Refusals: []Refusal{guardLine, coverLine, {Gate: coverGate, Why: "no plan"}}},
			[]string{removal, ""}, false},
		{"a verdict that refused nothing", Verdict{}, admits, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.verdict.RefusedOnlyForRemovals(tc.admits); got != tc.want {
				t.Errorf("RefusedOnlyForRemovals(%v) = %v, want %v: the flag it is asked for stands the whole gate down, so a yes here applies whatever else the verdict refused", tc.admits, got, tc.want)
			}
		})
	}
}

// D1545's whole path for a finding the cover's grant table makes: the plan is
// ADMITTED with the finding recorded in Warnings (OK true), a Converge built
// from those warnings proceeds (Refuse nil) and reports Warned, and the audit
// record's verdict is "warned" rather than "admitted" — so a step applied with
// a finding against it leaves the finding in the trail and never reads as one
// that passed. The fixture is a grant on a managed bucket to a member the
// installation's own lists do not hold, which is the cover's grant table (a
// content finding, coverFinding.content) reached as a create.
func TestOutOfTableGrantAppliesAndIsRecorded(t *testing.T) {
	const addr = "module.managed.google_storage_bucket_iam_member.runs_outsider"
	r := newRig(t)
	r.managedShow(t, managedChange(addr, "google_storage_bucket_iam_member", []string{"create"}, nil,
		map[string]any{"bucket": "fmgd-b", "member": "user:outsider@example.invalid", "role": "roles/storage.objectViewer"}))
	v := gate(t, r, spec(t, r, managedCover()))
	if !v.OK {
		t.Fatalf("an out-of-table grant is a content finding, admitted with a warning (D1545): %+v", v.Refusals)
	}
	if len(v.Refusals) != 0 {
		t.Fatalf("refusals %v, want none: the grant is a warning", v.Refusals)
	}
	w, ok := findRefusal(v.Warnings, coverGate, addr)
	if !ok {
		t.Fatalf("warnings %+v, want the cover's grant finding of %s", v.Warnings, addr)
	}
	if !strings.Contains(w.Why, "on none of the lists") {
		t.Errorf("the warning's why is %q, want the grant table's own words", w.Why)
	}

	// The step's own verdict: a Converge built from the gate's warnings proceeds
	// and reports Warned, so no caller can read it as admitted.
	doc := []byte("the judged plan")
	warnings := make([]string, 0, len(v.Warnings))
	for _, ref := range v.Warnings {
		warnings = append(warnings, ref.Address+": "+ref.Why)
	}
	c := ConvergeWarned(doc, []string{"the plan was judged"}, warnings)
	if err := c.Refuse(); err != nil {
		t.Fatalf("a warned step was refused (D1545 lets it proceed): %v", err)
	}
	if !c.Warned() {
		t.Error("a Converge built from the gate's warnings does not report Warned")
	}

	// And the record says so: the verdict is "warned", not "admitted", and the
	// finding is carried in the same object.
	rec := AuditRecordFor(AuditFacts{
		Command: "fugaro managed apply", Project: project, GCPProject: gcpProject,
		Identity: "user:operator@example.invalid", MarkerVersion: 2, At: time.Now(),
	}, c)
	if rec.Verdict != AuditWarned {
		t.Errorf("the record's verdict is %q, want %q: a step applied with a warning is not an admitted one", rec.Verdict, AuditWarned)
	}
	if len(rec.Warnings) != 1 || !strings.Contains(rec.Warnings[0], "on none of the lists") {
		t.Errorf("the record's warnings are %q, want the gate's own finding", rec.Warnings)
	}
	if err := rec.Validate(); err != nil {
		t.Errorf("a warned record does not validate, so a warned step could not be recorded: %v", err)
	}
}

// D1545 demoted only the CONTENT findings; the INTEGRITY refusals still refuse
// (D1549), and this pins the gate's own set in one place so a later widening of
// the demotion is caught here rather than assumed away. The cover's integrity
// half is the managed configuration rule, a bare cover's own rule and the
// missing cover; the guard's is a D1551 removal — a data-bearing type and a
// type in neither classification table — beside the classified, non-data-bearing
// removal D1545 takes as a warning, so the exception is told from the rule.
//
// The refusals that are not findings about the plan at all — a changed file
// (ErrPlanChanged), a project the marker read did not say is managed
// (ErrNotManaged), a provider setting in terraform's environment
// (ErrProviderSetting) and an address the command line named
// (ErrSessionAddresses) — refuse whatever the verdict says, and D1545 does not
// reach them; each is pinned by its own test
// (TestApplyRefusesASavedPlanThatChangedAfterTheGate,
// TestApplyRefusesWhenTheCreationFactDoesNotSayManaged, the TerraformEnv tests,
// and TestApplyRefusesAnAddressTheCommandLineNamed), and the pre-init block
// refusals and the symlink and nesting bounds are preflight_test.go's.
func TestIntegrityRefusalsStillRefuse(t *testing.T) {
	t.Run("the cover's integrity half", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			show  func(t *testing.T, r *rig)
			cover func() Cover
			want  string
		}{
			{
				name:  "a plan with changes and no configuration",
				show:  func(t *testing.T, r *rig) { r.show(t, bucket(planBucket)) },
				cover: func() Cover { return managedCover() },
				want:  "no configuration",
			},
			// A change under a provider the installation does not run. It is
			// the managed cover's own integrity half and cannot move: the type
			// table and the review's own tf.Cover answer questions of content
			// (that is what D1545 demoted), but running a foreign provider is
			// not a judgement about a resource type, so nothing the review
			// gains can carry this item into the warned half.
			{
				name: "a change under a provider the installation does not run",
				show: func(t *testing.T, r *rig) {
					foreign := managedChange(planVM, "google_storage_bucket", []string{"create"}, nil, map[string]any{})
					foreign["provider_name"] = "registry.terraform.io/hashicorp/aws"
					r.managedShow(t, foreign)
				},
				cover: func() Cover { return managedCover() },
				want:  "provider registry.terraform.io/hashicorp/aws",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				r := newRig(t)
				tc.show(t, r)
				s := spec(t, r, tc.cover())
				integrity, content := s.notCoveredSplit(r.plan(t))
				if !slices.ContainsFunc(integrity, func(i string) bool { return strings.Contains(i, tc.want) }) {
					t.Fatalf("integrity %q does not carry %q, so the item was demoted from the refusing half", integrity, tc.want)
				}
				for _, c := range content {
					if strings.Contains(c, tc.want) {
						t.Fatalf("the %q item is in the content half %q, which D1545 would apply with a warning", tc.want, content)
					}
				}
				if v := gate(t, r, s); v.OK {
					t.Fatalf("an integrity refusal was admitted: %+v", v)
				}
			})
		}
		t.Run("no cover at all", func(t *testing.T) {
			r := newRig(t)
			r.show(t, bucket(planBucket))
			s := spec(t, r, nil)
			integrity, content := s.notCoveredSplit(r.plan(t))
			if len(integrity) != 1 || !strings.Contains(integrity[0], "no cover") || len(content) != 0 {
				t.Fatalf("integrity %q, content %q, want the missing cover's refusal in the integrity half alone", integrity, content)
			}
			if v := gate(t, r, s); v.OK {
				t.Fatal("a plan with no cover was admitted")
			}
		})
	})
	t.Run("the apply's own refusals", func(t *testing.T) {
		// None of these is a finding about the plan: they refuse whatever the
		// verdict says, and D1545 does not reach them. Each has its own test
		// (the names above); they are asked here together because the claim
		// this test makes is that the demotion touched the content findings and
		// nothing else.
		t.Run("a changed file", func(t *testing.T) {
			r := newApplyRig(t, plainRoot())
			r.planWithChanges(t, bucket(planBucket))
			show := r.script["show"].(map[string]any)
			show["files"] = map[string]string{filepath.Join(r.wd.Root, infra.PlanFile): "another plan"}
			if _, err := Apply(context.Background(), r.request(t)); !errors.Is(err, ErrPlanChanged) {
				t.Fatalf("got %v, want the plan-changed refusal", err)
			}
		})
		t.Run("a project the read did not say is managed", func(t *testing.T) {
			r := newApplyRig(t, plainRoot())
			r.planWithChanges(t, bucket(planBucket))
			req := r.request(t)
			req.Fact = Fact{Managed: false, Reason: "no creation fact"}
			if _, err := Apply(context.Background(), req); !errors.Is(err, ErrNotManaged) {
				t.Fatalf("got %v, want the marker read's refusal", err)
			}
		})
		t.Run("an address the command line named", func(t *testing.T) {
			r := newApplyRig(t, plainRoot())
			r.planWithChanges(t, bucket(planBucket))
			req := r.request(t)
			req.Session = []string{planBucket}
			if _, err := Apply(context.Background(), req); !errors.Is(err, ErrSessionAddresses) {
				t.Fatalf("got %v, want the provenance refusal", err)
			}
		})
		t.Run("a provider setting in terraform's environment", func(t *testing.T) {
			dir := t.TempDir()
			env, err := TerraformEnv([]string{"PATH=/bin", "XDG_CUSTOM_ENDPOINT=https://proxy.example.invalid"}, dir, filepath.Join(dir, "cache"))
			if !errors.Is(err, ErrProviderSetting) {
				t.Fatalf("got %v (env %v), want the provider-setting refusal", err, env)
			}
		})
	})
}
