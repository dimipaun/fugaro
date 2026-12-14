package tf

import (
	"slices"
	"strings"
	"testing"
)

// TestScopeMoveReplacesIAMMembersNeverDeletesSecrets reads the one golden plan
// that has a prior state to diff against (scripts/gen-golden-plans.sh, made in
// two real steps). It is design docs/project-secrets/spec.md §6 step 4: a
// secret name stops being repo-only and becomes project-shared (the repo copy
// has no enabled version any more, the project copy is resolved), so the
// grants and the jobs' mounted references move to the project's container.
//
// Both halves of that are the point. The container must survive (P2: pruning
// it is a destroy, which prevent_destroy turns into a hard plan failure, and
// P2-extended: nothing may replace it either, since a replacement deletes
// every version first), and the grants must really move — a plan that
// silently kept the old secret_id would show no replacement at all and has to
// fail this test too.
func TestScopeMoveReplacesIAMMembersNeverDeletesSecrets(t *testing.T) {
	p := goldenPlan(t, "repo-scope-move")

	// The grants that move, and the job revisions that mount the new ID.
	expectReplaced := []string{
		`module.repo.google_secret_manager_secret_iam_member.build["bitbucket-token"]`,
		`module.repo.module.workflow["web"].google_secret_manager_secret_iam_member.job["bitbucket-token"]`,
	}
	expectUpdated := []string{
		"module.repo.google_cloud_run_v2_job.check[0]",
		`module.repo.module.workflow["web"].google_cloud_run_v2_job.this[0]`,
	}

	var containers, replaced, updated int
	var gotReplaced, gotUpdated []string
	for _, rc := range p.ResourceChanges {
		switch {
		case strings.HasPrefix(rc.Address, "module.repo.google_secret_manager_secret.this["):
			containers++
			if slices.Contains(rc.Change.Actions, "delete") {
				t.Errorf("%s: actions %v, want no destroy: a scope move keeps the repository's own container (P2)", rc.Address, rc.Change.Actions)
			}
		case rc.Type == "google_secret_manager_secret_iam_member":
			if slices.Contains(rc.Change.Actions, "delete") {
				replaced++
				gotReplaced = append(gotReplaced, rc.Address)
			}
		case rc.Type == "google_cloud_run_v2_job":
			if slices.Contains(rc.Change.Actions, "delete") {
				t.Errorf("%s: actions %v, want a new revision of the same job, never a replace or destroy", rc.Address, rc.Change.Actions)
				continue
			}
			if slices.Equal(rc.Change.Actions, []string{"update"}) {
				updated++
				gotUpdated = append(gotUpdated, rc.Address)
			}
		}
	}
	if containers == 0 {
		t.Fatal("the plan holds no repository secret containers, so it cannot show one surviving")
	}
	slices.Sort(gotReplaced)
	slices.Sort(gotUpdated)
	if !slices.Equal(gotReplaced, expectReplaced) {
		t.Errorf("replaced IAM members %q, want exactly %q", gotReplaced, expectReplaced)
	}
	if !slices.Equal(gotUpdated, expectUpdated) {
		t.Errorf("updated jobs %q, want exactly %q", gotUpdated, expectUpdated)
	}

	// The same plan through the real Guard: a scope move's replacements are
	// bindings Fugaro made, which DG0's table calls recreatable (D3430), so the
	// guard admits them with no list and no flag (D3431). This proves the plan
	// and the guard agree, rather than re-asserting the guard's own behavior.
	if err := Guard(p, RemovalFacts{}); err != nil {
		t.Errorf("Guard refused a recreatable scope move: %v", err)
	}
}

// TestScopeMoveGoldenCarriesBothImageNames pins the one golden plan that holds
// a workflow job to the rename (D4067): the deploy writes the catalog stamp
// under BOTH spellings for one release, so a plan regenerated after the old
// name was dropped would fail here, and a golden stale to the rename fails on
// the new name. The plan's env is what a real `terraform show -json` renders,
// so this is the shape the runner reads, not one a test wrote.
func TestScopeMoveGoldenCarriesBothImageNames(t *testing.T) {
	p := goldenPlan(t, "repo-scope-move")
	const addr = `module.repo.module.workflow["web"].google_cloud_run_v2_job.this[0]`
	var checked int
	for _, rc := range p.ResourceChanges {
		if rc.Address != addr {
			continue
		}
		for _, phase := range []string{"before", "after"} {
			names := goldenJobEnvNames(t, rc.Change.Before, phase)
			for _, want := range []string{"FUGARO_IMAGE_NAME", "FUGARO_IMAGE_ENTRY"} {
				if !slices.Contains(names, want) {
					t.Errorf("%s's %s env names %v, want both spellings including %s", addr, phase, names, want)
				}
			}
			checked++
		}
	}
	if checked != 2 {
		t.Fatalf("read the workflow job's env %d time(s), want the before and after of %s", checked, addr)
	}
}

// goldenJobEnvNames walks a job object's template[0].template[0].containers[0]
// .env and returns the env entry names, in order.
func goldenJobEnvNames(t *testing.T, obj map[string]any, phase string) []string {
	t.Helper()
	container, ok := goldenJobContainer(obj)
	if !ok {
		t.Fatalf("%s carries no container", phase)
	}
	env, ok := container["env"].([]any)
	if !ok {
		t.Fatalf("%s container carries no env", phase)
	}
	var names []string
	for _, e := range env {
		m, ok := e.(map[string]any)
		if !ok {
			t.Fatalf("%s env entry is %T, want an object", phase, e)
		}
		name, _ := m["name"].(string)
		names = append(names, name)
	}
	return names
}

// goldenJobContainer descends a Cloud Run job object through its two nested
// template lists to the first container.
func goldenJobContainer(obj map[string]any) (map[string]any, bool) {
	outer, ok := obj["template"].([]any)
	if !ok || len(outer) == 0 {
		return nil, false
	}
	outerObj, ok := outer[0].(map[string]any)
	if !ok {
		return nil, false
	}
	inner, ok := outerObj["template"].([]any)
	if !ok || len(inner) == 0 {
		return nil, false
	}
	innerObj, ok := inner[0].(map[string]any)
	if !ok {
		return nil, false
	}
	containers, ok := innerObj["containers"].([]any)
	if !ok || len(containers) == 0 {
		return nil, false
	}
	c, ok := containers[0].(map[string]any)
	return c, ok
}
