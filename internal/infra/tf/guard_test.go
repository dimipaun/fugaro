package tf

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// loadPlan reads a fixture captured from real `terraform show -json` output
// (see TestRealTerraformPlanJSONShape).
func loadPlan(t *testing.T, name string) *Plan {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	p, err := parsePlan(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.ResourceChanges) == 0 {
		t.Fatalf("%s holds no resource changes", name)
	}
	return p
}

// fugaroGrantMember names a per-job account of Fugaro's own making
// (fugaro-<name>-<8 hex>), which D3430 puts among the accounts whose grants are
// a binding Fugaro wrote.
const fugaroGrantMember = "serviceAccount:fugaro-sweep-01234567@proj-1.iam.gserviceaccount.com"

// fugaroGrant is a kept fixture's IAM member rebound onto one of Fugaro's own
// accounts: the fixture's own member is a service account no module makes, which
// D3430 calls membership rather than a binding.
func fugaroGrant(typ string) ResourceChange {
	rc := managedKeptFixture[typ]
	after := make(map[string]any, len(rc.Change.After))
	for k, v := range rc.Change.After {
		after[k] = v
	}
	after["member"] = fugaroGrantMember
	rc.Change.After = after
	return rc
}

// TestGuardPassesRecreatable: what the class table calls recreatable passes
// with no list, no entry and no flag (D3427, D3431) — the whole of what
// `--allow-delete` used to be asked for, and the red step of DG2, which failed
// on the refusal today's guard writes for a delete of a job.
func TestGuardPassesRecreatable(t *testing.T) {
	recreatable := []ResourceChange{
		managedKeptFixture["google_cloud_run_v2_job"],
		managedKeptFixture["google_cloud_scheduler_job"],
		managedKeptFixture["google_artifact_registry_repository"],
		managedKeptFixture["google_service_account"],
		// A grant to an account Fugaro's own modules made is a binding the same
		// apply writes again (D3430); the fixtures' own member is an account no
		// module makes, which is membership, so each is rebound here.
		fugaroGrant("google_artifact_registry_repository_iam_member"),
		fugaroGrant("google_cloud_run_v2_job_iam_member"),
		fugaroGrant("google_service_account_iam_member"),
		fugaroGrant("google_storage_bucket_iam_member"),
		// The credentials service's own Cloud Run service (C1.18): the managed
		// list drops the type, so the fixture map carries none, and DG0's table
		// still calls a delete of it recreatable.
		mrc("google_cloud_run_v2_service", map[string]any{"name": ManagedPrefix + "svc"}),
	}
	for _, rc := range recreatable {
		typ := rc.Type
		p := &Plan{FormatVersion: "1.2", ResourceChanges: []ResourceChange{destroyed(rc)}}
		if err := Guard(p, RemovalFacts{}); err != nil {
			t.Errorf("a delete of %s was refused: %v", typ, err)
		}
		if d := Deferred(p, RemovalFacts{}); len(d) != 0 {
			t.Errorf("a delete of %s deferred %q, and no execution is in flight on it", typ, d)
		}
		// A replace takes the same object away and makes another: the class
		// decides it too, never the fact that the removal is there.
		rc.Change.Actions = []string{"delete", "create"}
		rp := &Plan{FormatVersion: "1.2", ResourceChanges: []ResourceChange{destroyed(rc)}}
		if err := Guard(rp, RemovalFacts{}); err != nil {
			t.Errorf("a replace of %s was refused: %v", typ, err)
		}
	}
	// A grant to one of Fugaro's own service accounts is a binding Fugaro
	// wrote, and the record admits a member whose removal a command recorded.
	person := destroyed(mrc("google_storage_bucket_iam_member", map[string]any{
		"bucket": ManagedPrefix + "bucket", "member": "user:owner@example.com", "role": "roles/storage.objectViewer"}))
	pp := &Plan{FormatVersion: "1.2", ResourceChanges: []ResourceChange{person}}
	if err := Guard(pp, RemovalFacts{}); err == nil {
		t.Error("a delete of a person's grant was admitted with no removal recorded")
	}
	if err := Guard(pp, RemovalFacts{People: []string{"user:owner@example.com"}}); err != nil {
		t.Errorf("a delete of a person's grant whose removal the record holds was refused: %v", err)
	}
}

// TestGuardRefusesIrreplaceable: an apply cannot put these back, so the plan is
// refused whatever it says and whichever command runs it. The refusal is two
// sentences — how much is refused and that nothing was applied, then that
// `update` never deletes one — and each change is one line naming the resource
// and the reason, with no flag anywhere in it (D3431).
func TestGuardRefusesIrreplaceable(t *testing.T) {
	for _, tc := range map[string]ResourceChange{
		"a secret":             destroyed(managedKeptFixture["google_secret_manager_secret"]),
		"a bucket":             destroyed(managedKeptFixture["google_storage_bucket"]),
		"a bucket object":      destroyed(managedKeptFixture["google_storage_bucket_object"]),
		"an api key":           destroyed(managedKeptFixture["google_apikeys_key"]),
		"an unclassified type": destroyed(mrc("google_compute_instance", map[string]any{"name": ManagedPrefix + "vm"})),
		"a create half of an irreplaceable replace": func() ResourceChange {
			rc := destroyed(managedKeptFixture["google_storage_bucket"])
			rc.Change.Actions = []string{"create", "delete"}
			return rc
		}(),
	} {
		p := &Plan{FormatVersion: "1.2", ResourceChanges: []ResourceChange{tc}}
		err := Guard(p, RemovalFacts{})
		if err == nil {
			t.Errorf("%s: the guard admitted it", tc.Type)
			continue
		}
		if !strings.Contains(err.Error(), tc.Address) {
			t.Errorf("%s: the refusal doesn't name the resource:\n%v", tc.Type, err)
		}
		if !strings.Contains(err.Error(), irreplaceableRemovalReason) {
			t.Errorf("%s: the refusal doesn't say why:\n%v", tc.Type, err)
		}
		if !strings.Contains(err.Error(), irreplaceableAdvice) {
			t.Errorf("%s: the refusal doesn't say `update` never deletes one:\n%v", tc.Type, err)
		}
		if strings.Contains(err.Error(), "--") {
			t.Errorf("%s: the refusal names a flag, and no flag admits a removal of this class:\n%v", tc.Type, err)
		}
		if n := strings.Count(err.Error(), "\n") + 1; n > 3 {
			t.Errorf("%s: the refusal is %d lines, want at most two sentences and one line per change:\n%v", tc.Type, n, err)
		}
	}
}

// TestGuardDefer JobInFlight: a recreatable removal of a job, or of the
// service account a job runs as, while an execution of that job is in flight,
// is NOT a refusal (D3450): it is deferred, and the caller skips the root it
// belongs to rather than failing the run.
func TestGuardDefersJobInFlight(t *testing.T) {
	job := destroyed(managedKeptFixture["google_cloud_run_v2_job"])
	jobName, jobAccount := ManagedPrefix+"job", "fmgd-run"
	p := &Plan{FormatVersion: "1.2", ResourceChanges: []ResourceChange{job}}
	if err := Guard(p, RemovalFacts{InFlight: inFlight(jobName, jobAccount)}); err != nil {
		t.Errorf("a job's delete with a run in flight was refused rather than deferred: %v", err)
	}
	d := Deferred(p, RemovalFacts{InFlight: inFlight(jobName, jobAccount)})
	if len(d) != 1 || !strings.Contains(d[0], jobName) || !strings.Contains(d[0], "a later update removes it once that run has finished") {
		t.Fatalf("Deferred = %q, want one line naming %s and leaving it to a later update", d, jobName)
	}
	// The account those executions run as: the same fact, named by the job.
	sa := destroyed(managedKeptFixture["google_service_account"])
	sp := &Plan{FormatVersion: "1.2", ResourceChanges: []ResourceChange{sa}}
	if d := Deferred(sp, RemovalFacts{InFlight: inFlight(jobName, "fmgd-sa")}); len(d) != 1 || !strings.Contains(d[0], jobName) {
		t.Errorf("Deferred = %q, want the delete of the account a job runs as deferred and naming the job", d)
	}
	// And a job no execution reaches is admitted with nothing deferred.
	if d := Deferred(p, RemovalFacts{InFlight: inFlight("fmgd-other", "fmgd-other-sa")}); len(d) != 0 {
		t.Errorf("Deferred = %q, want a job another execution is on deferred for nothing", d)
	}
	// An irreplaceable removal is refused whatever the in-flight read says:
	// the class is read first.
	secret := &Plan{FormatVersion: "1.2", ResourceChanges: []ResourceChange{destroyed(managedKeptFixture["google_secret_manager_secret"])}}
	if err := Guard(secret, RemovalFacts{InFlight: inFlight(jobName, jobAccount)}); err == nil {
		t.Error("an in-flight fact admitted an irreplaceable removal")
	}
}

func TestGuardRefusesReplace(t *testing.T) {
	p := loadPlan(t, "plan_replace.json")
	err := Guard(p, RemovalFacts{})
	if err == nil {
		t.Fatal("the guard let a replace through")
	}
	// Both orders of a replace: delete first, and create_before_destroy.
	for _, want := range []string{
		"terraform_data.r (delete, create)",
		"terraform_data.c (create, delete)",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %q doesn't name %s", err, want)
		}
	}
	if strings.Contains(err.Error(), "terraform_data.a") {
		t.Errorf("the refusal %q names an unchanged resource", err)
	}
}

func TestGuardRefusesDelete(t *testing.T) {
	p := loadPlan(t, "plan_delete.json")
	err := Guard(p, RemovalFacts{})
	if err == nil || !strings.Contains(err.Error(), "terraform_data.d (delete)") {
		t.Fatalf("err = %v, want a refusal naming terraform_data.d (delete)", err)
	}
	if d := Deferred(p, RemovalFacts{}); len(d) != 0 {
		t.Errorf("Deferred = %q, want nothing: the fixture removes no job", d)
	}
}

func TestGuardAllowsForget(t *testing.T) {
	p := loadPlan(t, "plan_forget.json")
	if !hasAction(p, "forget") {
		t.Fatal("the fixture holds no forget")
	}
	if err := Guard(p, RemovalFacts{}); err != nil {
		t.Errorf("a removed block was refused: %v", err)
	}
}

func TestGuardAllowsImportsAndUpdates(t *testing.T) {
	for _, name := range []string{"plan_import.json", "plan_update.json"} {
		if err := Guard(loadPlan(t, name), RemovalFacts{}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestGuardRefusesUnknownActionsAndNoPlan(t *testing.T) {
	var p Plan
	if err := json.Unmarshal([]byte(`{"resource_changes":[{"address":"x.y","type":"x","change":{"actions":["obliterate"]}}]}`), &p); err != nil {
		t.Fatal(err)
	}
	if err := Guard(&p, RemovalFacts{}); err == nil || !strings.Contains(err.Error(), "x.y (obliterate)") {
		t.Errorf("err = %v, want a refusal of an unknown action", err)
	}
	if err := Guard(nil, RemovalFacts{}); err == nil {
		t.Error("the guard passed a nil plan")
	}

	// A change with no actions, as a renamed or moved field would decode,
	// is refused too.
	for _, change := range []string{`{"actions":[]}`, `{}`} {
		p, err := parsePlan([]byte(`{"format_version":"1.2","resource_changes":[{"address":"x.y","type":"x","change":` + change + `}]}`))
		if err != nil {
			t.Fatal(err)
		}
		if err := Guard(p, RemovalFacts{}); err == nil || !strings.Contains(err.Error(), "x.y (no actions)") {
			t.Errorf("change %s: err = %v, want a refusal", change, err)
		}
	}
}

func TestParsePlanRequiresFormatVersionOne(t *testing.T) {
	for _, v := range []string{`"format_version":"1.2",`, `"format_version":"1.0",`} {
		if _, err := parsePlan([]byte(`{` + v + `"resource_changes":[]}`)); err != nil {
			t.Errorf("%s: %v", v, err)
		}
	}
	for _, v := range []string{``, `"format_version":"",`, `"format_version":"2.0",`, `"format_version":"10.1",`, `"format_version":1.2,`} {
		if _, err := parsePlan([]byte(`{` + v + `"resource_changes":[]}`)); err == nil {
			t.Errorf("%q: parsed, want a refusal of the plan format", v)
		}
	}
}

func hasAction(p *Plan, action string) bool {
	for _, rc := range p.ResourceChanges {
		for _, a := range rc.Change.Actions {
			if a == action {
				return true
			}
		}
	}
	return false
}

// movedDeletePlanJSON is the plan terraform writes for
// `moved { from = google_storage_bucket.a, to = google_storage_bucket.b }`
// when b is in neither the state nor the configuration: the change is at b,
// its object — a's, in before — came from a, and the action is a delete with
// the reason delete_because_no_move_target. Decoded from JSON rather than
// built as a struct, so the fields' tags are what the test reads.
const movedDeletePlanJSON = `{"format_version":"1.2","resource_changes":[{
  "address":"google_storage_bucket.b","previous_address":"google_storage_bucket.a",
  "mode":"managed","type":"google_storage_bucket","name":"b",
  "provider_name":"registry.terraform.io/hashicorp/google",
  "action_reason":"delete_because_no_move_target",
  "change":{"actions":["delete"],"before":{"name":"fugaro-m-a"},"after":null,"after_unknown":{}}}]}`

// TestGuardManagedRefusesAMovedDeleteUnderAListedAddress: an approved address
// admits what may be removed at that address, and the plan above removes a's
// object under b's address — so the managed walk refuses it although b is
// named in the caller's own list. The rule lives where an approval does
// (GuardManaged and GuardEntries); the plain guard judges removals by class and
// has no list to be fooled by.
func TestGuardManagedRefusesAMovedDeleteUnderAListedAddress(t *testing.T) {
	p, err := parsePlan([]byte(movedDeletePlanJSON))
	if err != nil {
		t.Fatal(err)
	}
	rc := p.ResourceChanges[0]
	if rc.PreviousAddress != "google_storage_bucket.a" || rc.ActionReason != "delete_because_no_move_target" {
		t.Fatalf("the plan decodes previous_address %q and action_reason %q", rc.PreviousAddress, rc.ActionReason)
	}
	refused, _ := GuardManaged(p, RemovalFacts{}, []string{"google_storage_bucket.b"})
	if len(refused) != 1 || !strings.Contains(refused[0], "moved here from google_storage_bucket.a") {
		t.Fatalf("refused = %q, want the moved delete refused although its address is listed", refused)
	}
	// Each signal alone refuses it: the previous address without the reason
	// (a moved replace carries no delete_because_* reason), and the reason
	// without the previous address.
	for name, mut := range map[string]func(*ResourceChange){
		"previous_address alone, a replace": func(rc *ResourceChange) {
			rc.ActionReason = "replace_because_cannot_update"
			rc.Change.Actions = []string{"delete", "create"}
		},
		"previous_address alone, create first": func(rc *ResourceChange) {
			rc.ActionReason = ""
			rc.Change.Actions = []string{"create", "delete"}
		},
		"delete_because_no_move_target alone": func(rc *ResourceChange) { rc.PreviousAddress = "" },
	} {
		t.Run(name, func(t *testing.T) {
			q := &Plan{FormatVersion: "1.2", ResourceChanges: []ResourceChange{rc}}
			mut(&q.ResourceChanges[0])
			if refused, _ := GuardManaged(q, RemovalFacts{}, []string{rc.Address}); len(refused) == 0 {
				t.Errorf("a listed address admitted %+v", q.ResourceChanges[0])
			}
		})
	}
}

// TestGuardManagedAdmitsTheListedAddressOwnRemovals: what the moved rule must
// not refuse — a previous_address equal to the address, a deposed object of the
// listed address, and every delete_because_* reason that removes the address's
// own object.
func TestGuardManagedAdmitsTheListedAddressOwnRemovals(t *testing.T) {
	base := ResourceChange{Address: `google_storage_bucket.b["k"]`, Mode: "managed", Type: "google_storage_bucket",
		Change: Change{Actions: []string{"delete"}, Before: map[string]any{"name": "x"}}}
	cases := map[string]func(*ResourceChange){
		"previous_address is the address": func(rc *ResourceChange) { rc.PreviousAddress = rc.Address },
		"a deposed object":                func(rc *ResourceChange) { rc.Deposed = "00000001" },
	}
	for _, r := range []string{"delete_because_no_resource_config", "delete_because_wrong_repetition",
		"delete_because_count_index", "delete_because_each_key", "delete_because_no_module"} {
		cases[r] = func(rc *ResourceChange) { rc.ActionReason = r }
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			rc := base
			mut(&rc)
			p := &Plan{FormatVersion: "1.2", ResourceChanges: []ResourceChange{rc}}
			if refused, _ := GuardManaged(p, RemovalFacts{}, []string{rc.Address}); len(refused) != 0 {
				t.Errorf("a listed removal of the address's own object refused: %q", refused)
			}
		})
	}
}

// hostile are the untrusted values every refusal site is tested with: a C1
// CSI, a bidi override, a newline and a value far over any sane length.
func hostile() map[string]string {
	return map[string]string{
		"C1 CSI":        "google_storage_bucket.a" + string(rune(0x9b)) + "31m",
		"bidi override": "google_storage_bucket.a" + string(rune(0x202e)) + "gnp.exe",
		"newline":       "google_storage_bucket.a\n  forged.line (delete)",
		"10k":           "google_storage_bucket.a" + strings.Repeat("x", 10000),
	}
}

// assertBounded fails when s carries a C1 control, a bidi or format
// character, a line beyond want lines, or a run of 10k characters.
func assertBounded(t *testing.T, what, s string, lines int) {
	t.Helper()
	for _, r := range s {
		if (r >= 0x80 && r <= 0x9f) || r == 0x202e || (r < 0x20 && r != '\n') {
			t.Errorf("%s carries %U:\n%q", what, r, s)
		}
	}
	if n := strings.Count(s, "\n") + 1; n != lines {
		t.Errorf("%s is %d lines, want %d:\n%q", what, n, lines, s)
	}
	if strings.Contains(s, strings.Repeat("x", 600)) {
		t.Errorf("%s carries the 10k value unbounded (%d bytes)", what, len(s))
	}
}

// Every value of the plan's that a refusal prints — the address and the
// actions, and the moved object's previous address and its action_reason —
// is one bounded field (Task 3.2's review, finding 4): a plan is read out of a
// root someone else may have written, and its words reach the session the
// refusal stops.
func TestGuardBoundsEveryValueOfThePlansItPrints(t *testing.T) {
	for name, v := range hostile() {
		for site, rc := range map[string]ResourceChange{
			"address":    {Address: v, Change: Change{Actions: []string{"delete"}}},
			"action":     {Address: "a.b", Change: Change{Actions: []string{v}}},
			"no actions": {Address: v},
		} {
			err := Guard(&Plan{ResourceChanges: []ResourceChange{rc}}, RemovalFacts{})
			if err == nil {
				t.Fatalf("%s at %s: the guard admitted it", name, site)
			}
			assertBounded(t, name+" at "+site, err.Error(), 2)
		}
		// The moved rule's own words, which GuardManaged prints for a removal
		// named in the caller's list.
		for site, rc := range map[string]ResourceChange{
			"previous":        {Address: "a.b", PreviousAddress: v, Change: Change{Actions: []string{"delete"}}},
			"action_reason":   {Address: "a.b", ActionReason: v, PreviousAddress: "c.d", Change: Change{Actions: []string{"delete"}}},
			"moved's address": {Address: v, PreviousAddress: "c.d", Change: Change{Actions: []string{"delete"}}},
		} {
			refused, _ := GuardManaged(&Plan{ResourceChanges: []ResourceChange{rc}}, RemovalFacts{}, []string{rc.Address})
			if len(refused) != 1 {
				t.Fatalf("%s at %s: the managed walk refused %q, want the moved reason", name, site, refused)
			}
			assertBounded(t, name+" at "+site, refused[0], 1)
		}
	}
}

// The covers' refusals print the plan's addresses too — a resource change's
// and a configuration resource's — and each is one bounded field there as
// well (Task 3.2's review, finding 4).
func TestCoversBoundTheAddressesTheyPrint(t *testing.T) {
	for name, v := range hostile() {
		doc, err := json.Marshal(map[string]any{
			"format_version": "1.2",
			"resource_changes": []any{map[string]any{"address": v, "type": "google_compute_instance", "mode": "managed",
				"change": map[string]any{"actions": []string{"create"}, "before": nil, "after": map[string]any{}}}},
			"configuration": map[string]any{"root_module": map[string]any{"resources": []any{
				map[string]any{"address": v, "mode": "data", "type": "google_project"},
				map[string]any{"address": v + "2", "mode": "managed", "type": "null_resource", "provisioners": []any{map[string]any{"type": "local-exec"}}},
			}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		var p Plan
		if err := json.Unmarshal(doc, &p); err != nil {
			t.Fatal(err)
		}
		for cover, items := range map[string][]string{
			"Cover":        Cover{Projects: []string{"p"}}.NotCovered(&p, nil),
			"ManagedCover": ManagedCover{Cover: Cover{Projects: []string{"p"}}}.NotCovered(&p, nil),
		} {
			seen := 0
			for _, item := range items {
				if strings.Contains(item, "google_storage_bucket.a") {
					seen++
					assertBounded(t, name+" in "+cover, item, 1)
				}
			}
			if want := map[string]int{"Cover": 1, "ManagedCover": 3}[cover]; seen < want {
				t.Errorf("%s: %s printed the hostile address %d time(s), want at least %d: %q", name, cover, seen, want, items)
			}
		}
	}
}

// ActionsText tells a guard item's actions from a cover item's why: it is what
// internal/managed's refusals uses to find the "): " a guard item writes, since
// a why may end in ")" itself (the entries rule's does) and the item's last
// character therefore decides nothing. Everything terraform's actions can be —
// one, or several in the order the plan wrote them — is an actions text, and
// nothing else is.
func TestActionsTextIsTheGatesActionWords(t *testing.T) {
	for _, s := range []string{"delete", "create", "read", "update", "no-op", "forget", "delete, create", "no-op, read"} {
		if !ActionsText(s) {
			t.Errorf("ActionsText(%q) = false, want true", s)
		}
	}
	for _, s := range []string{"", "actions delete", "delete): ", "delete, ", ", delete", "delete, bogus", "DELETE", "delete, create, ", "the object it removes was moved here from another address"} {
		if ActionsText(s) {
			t.Errorf("ActionsText(%q) = true, want false", s)
		}
	}
}
