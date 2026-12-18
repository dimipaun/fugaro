package cli

//fugaro:labels project,update

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func egressNode(hosts ...string) map[string]any {
	n := staleBudgetNodeAt(5)
	if hosts != nil {
		n["image_egress"] = map[string]any{"app": hosts}
	}
	return n
}

// TestEgressMembersAreLoosening: a host the publish adds to image_egress widens
// what a fenced command reaches, so it is the owner's; a host or entry it
// removes only narrows the fence.
func TestEgressMembersAreLoosening(t *testing.T) {
	eg := func(m projectpolicy.ImageEgress) *projectpolicy.Policy { return &projectpolicy.Policy{ImageEgress: m} }
	for _, tc := range []struct {
		name     string
		old, new *projectpolicy.Policy
		want     string
	}{
		{"a host added", eg(projectpolicy.ImageEgress{"app": {"a.example.com"}}), eg(projectpolicy.ImageEgress{"app": {"a.example.com", "b.example.com"}}), "image_egress app"},
		{"an entry added", eg(nil), eg(projectpolicy.ImageEgress{"app": {"a.example.com"}}), "image_egress app"},
		{"a host removed", eg(projectpolicy.ImageEgress{"app": {"a.example.com", "b.example.com"}}), eg(projectpolicy.ImageEgress{"app": {"a.example.com"}}), ""},
		{"an entry removed", eg(projectpolicy.ImageEgress{"app": {"a.example.com"}}), eg(nil), ""},
		{"no change", eg(projectpolicy.ImageEgress{"app": {"a.example.com"}}), eg(projectpolicy.ImageEgress{"app": {"a.example.com"}}), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &policyMigration{node: tc.old, pub: &policyPublish{pol: tc.new}}
			got := ""
			for _, c := range m.loosening() {
				got += c.Member
			}
			if got != tc.want {
				t.Errorf("loosening() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestUpdateManagedPolicyStageRefusesAnAddedEgressHost: an agent session that
// edits the catalog to add a host and runs `fugaro update` on a managed project
// is refused like any other loosening, and the node keeps its hosts.
func TestUpdateManagedPolicyStageRefusesAnAddedEgressHost(t *testing.T) {
	r, db := updateBudgetRig(t)
	r.managedRuns(t, initProjectName, initProject)
	t.Setenv("CLAUDECODE", "1")
	isolateGateCredentials(t)
	r.appendConfig(t, catalogEgressYAML)
	r.save(t)
	updating(t, r)
	r.setPlan(t, change("module.installation.google_service_account.scheduler", "create"))
	db.Set(projectpolicy.PathShared(), egressNode("registry.example.com"))

	got, err := updateRun(t, r, "update")
	if err == nil {
		t.Fatalf("a managed project's agent session widened image_egress:\n%s", got)
	}
	line := reachedLeftStep(t, got, initflow.Policy)
	if !strings.Contains(line, managedmode.NotConverged) || !strings.Contains(line, "(D1026)") {
		t.Errorf("the policy step is not the gate's class refusal: %s", line)
	}
	if hosts := publishedEgress(t, db.Value(projectpolicy.PathShared())); !reflect.DeepEqual(hosts, []string{"registry.example.com"}) {
		t.Errorf("the refused step wrote image_egress = %v", hosts)
	}
}

// TestEgressPublishAtTheOwnersTerminal: the owner's own terminal publishes the
// widening with nothing typed; --yes with no terminal does not.
func TestEgressPublishAtTheOwnersTerminal(t *testing.T) {
	f := newProjectFixture(t, catalogEgressYAML)
	f.db.Set(projectpolicy.PathShared(), egressNode("registry.example.com"))
	noTerminal(t)
	if out, err := newMigrationRig(t, f, &initOptions{}).apply(t, true); err != nil {
		t.Fatalf("a widening with no terminal stopped the run: %v\n%s", err, out)
	}
	if hosts := publishedEgress(t, f.db.Value(projectpolicy.PathShared())); !reflect.DeepEqual(hosts, []string{"registry.example.com"}) {
		t.Fatalf("--yes alone widened image_egress to %v", hosts)
	}
	typed(t)
	if out, err := newMigrationRig(t, f, &initOptions{}).apply(t, false); err != nil {
		t.Fatalf("the publish at a terminal was refused: %v\n%s", err, out)
	}
	want := []string{"registry.example.com", "nexus.example.com:8443"}
	if got := publishedPolicy(t, f).EgressFor("app"); !reflect.DeepEqual(got, want) {
		t.Errorf("image_egress = %v, want %v", got, want)
	}
}

func publishedEgress(t *testing.T, node any) []string {
	t.Helper()
	m, _ := node.(map[string]any)
	eg, _ := m["image_egress"].(map[string]any)
	var out []string
	for _, h := range eg["app"].([]any) {
		out = append(out, h.(string))
	}
	return out
}
