package infra

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/infra/tf"
)

// ErrNoOutputs means the installation's state has no outputs: nothing has
// been applied to it yet.
var ErrNoOutputs = errors.New("the installation's state has no outputs; run fugaro setup to apply it first")

// DecodeOutputs reads the installation root's `terraform output -json`
// values. A null output (the legacy registry when none is adopted, the log
// view without log isolation) leaves its field empty. No outputs at all
// means the state holds no installation, which is an error.
func DecodeOutputs(raw map[string]json.RawMessage) (InstallationOutputs, error) {
	var o InstallationOutputs
	if len(raw) == 0 {
		return o, ErrNoOutputs
	}
	typ := reflect.TypeFor[InstallationOutputs]()
	v := reflect.ValueOf(&o).Elem()
	for i := range typ.NumField() {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		val, ok := raw[name]
		if !ok || bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
			continue
		}
		if err := json.Unmarshal(val, v.Field(i).Addr().Interface()); err != nil {
			return InstallationOutputs{}, fmt.Errorf("the installation's output %s: %w", name, err)
		}
	}
	return o, nil
}

// PlanCounts are what a plan does, by kind of change. An import that also
// updates counts as both.
type PlanCounts struct {
	Imports  int `json:"imports"`
	Creates  int `json:"creates"`
	Updates  int `json:"updates"`
	Deletes  int `json:"deletes"`
	Replaces int `json:"replaces"`
}

// CountPlan counts p's changes as terraform's summary does: a replace is
// one create and one delete, and is also counted as a replace.
func CountPlan(p *tf.Plan) PlanCounts {
	imports, creates, updates, deletes, replaces := tf.Totals(p)
	return PlanCounts{Imports: imports, Creates: creates + replaces, Updates: updates, Deletes: deletes + replaces, Replaces: replaces}
}

// String is "N imports, M creates, K updates", with the deletes and
// replaces when there are any.
func (c PlanCounts) String() string {
	s := fmt.Sprintf("%d imports, %d creates, %d updates", c.Imports, c.Creates, c.Updates)
	if c.Deletes > 0 || c.Replaces > 0 {
		s += fmt.Sprintf(", %d deletes, %d replaces", c.Deletes, c.Replaces)
	}
	return s
}

// Brief is String without the counts that are zero: "3 updates", "1 create".
func (c PlanCounts) Brief() string {
	var parts []string
	for _, p := range []struct {
		n    int
		what string
	}{
		{c.Imports, "import"}, {c.Creates, "create"}, {c.Updates, "update"}, {c.Deletes, "delete"}, {c.Replaces, "replace"},
	} {
		switch {
		case p.n == 1:
			parts = append(parts, "1 "+p.what)
		case p.n > 1:
			parts = append(parts, fmt.Sprintf("%d %ss", p.n, p.what))
		}
	}
	if len(parts) == 0 {
		return "no resource changes"
	}
	return strings.Join(parts, ", ")
}

// AdoptsRunsBucket reports whether im imports the runs bucket: it exists,
// is in the project and carries our mark.
func (im Imports) AdoptsRunsBucket() bool {
	to := importTable[importRunsBucket].to
	return slices.ContainsFunc(im.List, func(i Import) bool { return i.To == to })
}

// flagHints are the resources of the installation only flags declare, by
// address prefix, and the flags that keep them. A run without those flags
// plans their deletion, which the guard refuses.
var flagHints = []struct {
	prefixes []string
	hint     string
}{
	{[]string{"module.installation.google_billing_budget."},
		"the budget is declared by --budget, --budget-currency and --billing-account, and an installation that holds one keeps it: a run that passes none carries the amount the project's creation fact records and the billing account the alert sits on (its state), so this delete is one no such record answers — pass the trio again with the values the alert should have"},
	{[]string{"module.installation.google_monitoring_notification_channel.", "module.installation.google_monitoring_alert_policy."},
		"the alert is declared by --alert-email (or terraform.alert_email in the local config): pass it again"},
	{[]string{"module.installation.google_project_iam_member.", "module.installation.google_storage_bucket_iam_member.",
		"module.installation.google_artifact_registry_repository_iam_member.", "module.installation.google_service_account_iam_member."},
		"operators' and admins' grants are declared by --operator and --admin, each a whole list: pass every member again"},
	{[]string{"module.firebase.google_project_iam_member.admin[", "module.firebase.google_project_iam_member.viewer[", "module.firebase.google_service_account_iam_member.minter["},
		"the Firebase project's grants follow the GCP project's owners and editors (read from its IAM policy when init runs) and the operators, admins and budget admins you pass: a removed grant is a removed owner or editor, or a member left out of --operator, --admin or --budget-admin (terraform.budget_admins); pass them again"},
	{[]string{"module.installation.google_service_account.history", "module.installation.google_cloud_run_v2_job.history", "module.installation.google_cloud_scheduler_job.history_sweep", "module.installation.google_project_iam_member.history_launcher",
		"module.installation.google_service_account.coordinator", "module.installation.google_cloud_run_v2_job.coordinator", "module.installation.google_cloud_scheduler_job.coordinator_sweep", "module.installation.google_cloud_run_v2_job_iam_member.coordinator_runner"},
		"the history account, job and sweep schedule are declared by fugaro update --firebase-project and by a project config that records budget.firebase_project, and the coordinator's account, job and schedule only once the owner has opted in (fugaro update --firebase-project <id> --coordinator, recorded as terraform.coordinator in the local config); run it that way"},
	{[]string{"module.project[", "module.project_review[", "module.profile_job["},
		"the installation's jobs are declared by the local config's job shapes and the project layer: a project job, its review-only variant and their accounts and grants one per job shape, provider and account, a job-shape job (module.profile_job) one per job shape and catalog entry. A removed job shape, or one whose provider or secrets changed, plans the old job's delete; `fugaro update` retires such a job before the plan, so a plan that still carries one is a run that did not retire it (an init, a --plan-only): run `fugaro update`, or restore the job shape as it was"},
	{[]string{"module.installation.google_project_service."},
		"an API is declared by what this run was given: the Vertex AI API by a repository the local config records as using it (repos.<repo>.vertex, which fugaro update writes), so run from a local config that records every Vertex repository; the Billing Budgets API by --budget, --budget-currency and --billing-account, or by the alert the installation already holds, which a run that passes none keeps with it. A deleted API is never disabled, but its management would be dropped"},
}

// DeleteHints says, for the deletes in p that allowDelete doesn't name,
// which flags would keep the resources a run left out. No command passes a
// list any more (D3431): the caller hands the plan it has already narrowed by
// its own removals and nil here, so every delete that is left is one the reader
// is told a flag of their own run would have kept.
func DeleteHints(p *tf.Plan, allowDelete []string) []string {
	seen := make([]bool, len(flagHints))
	for _, rc := range p.ResourceChanges {
		if !slices.Contains(rc.Change.Actions, "delete") || slices.Contains(allowDelete, rc.Address) {
			continue
		}
		for i, h := range flagHints {
			if slices.ContainsFunc(h.prefixes, func(pre string) bool { return strings.HasPrefix(rc.Address, pre) }) {
				seen[i] = true
			}
		}
	}
	var out []string
	for i, h := range flagHints {
		if seen[i] {
			out = append(out, h.hint)
		}
	}
	return out
}
