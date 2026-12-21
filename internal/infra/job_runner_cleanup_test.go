package infra

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/gcpfake"
)

const (
	cleanupRole = "projects/proj-1234/roles/fugaroJobRunner"
	cleanupOrch = "serviceAccount:fugaro-orch@proj-1234.iam.gserviceaccount.com"
	cleanupSvc  = "serviceAccount:fugaro-credentials@proj-1234.iam.gserviceaccount.com"
)

func cleanupFake(t *testing.T, jobs ...string) *gcpfake.Run {
	t.Helper()
	f := gcpfake.NewRun(t)
	for _, j := range jobs {
		f.SetJob(j, map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProfile: "standard", gcp.LabelEntry: "base"}, "image")
	}
	return f
}

func cleanup(t *testing.T, f *gcpfake.Run) (int, []string) {
	t.Helper()
	return RemoveOrchestratorJobGrant(context.Background(), runClients(t, f), "proj-1234", "us-east5", "")
}

func TestCleanupSendsTheEtagItRead(t *testing.T) {
	f := cleanupFake(t, "fugaro-p-standard-base")
	f.SetJobPolicy("fugaro-p-standard-base", gcpfake.Binding{Role: cleanupRole, Members: []string{cleanupOrch}})
	f.ConflictOnSet = map[string]int{"fugaro-p-standard-base": 1}
	n, warns := cleanup(t, f)
	if n != 1 || len(warns) != 0 {
		t.Fatalf("removed %d, warnings %v: a conflict is re-read once and then lands", n, warns)
	}
	if got := f.PolicySetOf("fugaro-p-standard-base"); len(got) != 0 {
		t.Fatalf("the policy set still holds %v", got)
	}
	f.ConflictOnSet = map[string]int{"fugaro-p-standard-base": 2}
	f.SetJobPolicy("fugaro-p-standard-base", gcpfake.Binding{Role: cleanupRole, Members: []string{cleanupOrch}})
	if n, warns = cleanup(t, f); n != 0 || len(warns) != 1 || !strings.Contains(warns[0], "fugaro-p-standard-base") {
		t.Fatalf("two conflicts: removed %d, warnings %v, want a warning naming the job", n, warns)
	}
}

func TestCleanupTouchesOnlyTheOrchestratorRow(t *testing.T) {
	f := cleanupFake(t, "fugaro-p-standard-base")
	f.SetJobPolicy("fugaro-p-standard-base",
		gcpfake.Binding{Role: cleanupRole, Members: []string{cleanupOrch, cleanupSvc}},
		gcpfake.Binding{Role: "roles/run.invoker", Members: []string{cleanupOrch}},
	)
	if n, _ := cleanup(t, f); n != 1 {
		t.Fatalf("removed %d, want 1", n)
	}
	got := f.PolicySetOf("fugaro-p-standard-base")
	if len(got) != 2 || got[0].Role != cleanupRole || len(got[0].Members) != 1 || got[0].Members[0] != cleanupSvc || got[1].Role != "roles/run.invoker" || got[1].Members[0] != cleanupOrch {
		t.Fatalf("the policy now is %+v: only the orchestrator's job-runner row goes", got)
	}
}

func TestCleanupIsQuietWhenThereIsNone(t *testing.T) {
	f := cleanupFake(t, "fugaro-p-standard-base")
	f.SetJobPolicy("fugaro-p-standard-base", gcpfake.Binding{Role: cleanupRole, Members: []string{cleanupSvc}})
	n, warns := cleanup(t, f)
	if n != 0 || len(warns) != 0 || f.PolicySetOf("fugaro-p-standard-base") != nil {
		t.Fatalf("removed %d, warnings %v: nothing to remove writes nothing", n, warns)
	}
}

func TestCleanupWarnsOnAnUnreadablePolicy(t *testing.T) {
	f := cleanupFake(t, "fugaro-p-standard-base", "fugaro-p-standard-web")
	f.FailPolicyOf = map[string]int{"fugaro-p-standard-base": 403}
	f.SetJobPolicy("fugaro-p-standard-web", gcpfake.Binding{Role: cleanupRole, Members: []string{cleanupOrch}})
	n, warns := cleanup(t, f)
	if n != 1 || len(warns) != 1 || !strings.Contains(warns[0], "fugaro-p-standard-base") {
		t.Fatalf("removed %d, warnings %v: one unreadable job warns and the others go on", n, warns)
	}
	long := strings.Repeat("a", 63)
	f2 := cleanupFake(t, long)
	f2.FailPolicyOf = map[string]int{long: 403}
	if _, w := cleanup(t, f2); len(w) != 1 || len(w[0]) > 140 {
		t.Fatalf("a long job name's warning is %v, want one line of at most 140 characters", w)
	}
	if _, w := RemoveOrchestratorJobGrant(context.Background(), &Clients{}, "proj-1234", "us-east5", ""); len(w) != 1 || !strings.Contains(w[0], "not removed") {
		t.Fatalf("an unlisted project warns %v, want one saying the removal was skipped", w)
	}
	if len(warns[0]) > 140 {
		t.Fatalf("the warning is %d characters", len(warns[0]))
	}
}

func TestCleanupHoldKeepsTheRowAndWarnsOnce(t *testing.T) {
	f := cleanupFake(t, "fugaro-p-standard-base", "fugaro-p-standard-web")
	for _, j := range []string{"fugaro-p-standard-base", "fugaro-p-standard-web"} {
		f.SetJobPolicy(j, gcpfake.Binding{Role: cleanupRole, Members: []string{cleanupOrch}})
	}
	n, warns := RemoveOrchestratorJobGrant(context.Background(), runClients(t, f), "proj-1234", "us-east5", "kept: not yet")
	if n != 0 || len(warns) != 1 || warns[0] != "kept: not yet" || f.PolicySetOf("fugaro-p-standard-base") != nil {
		t.Fatalf("removed %d, warnings %v, set %v: a hold writes nothing and warns once", n, warns, f.PolicySetOf("fugaro-p-standard-base"))
	}
	g := cleanupFake(t, "fugaro-p-standard-base")
	if _, w := RemoveOrchestratorJobGrant(context.Background(), runClients(t, g), "proj-1234", "us-east5", "kept: not yet"); len(w) != 0 {
		t.Fatalf("a hold with no row to keep says %v, want nothing", w)
	}
}
