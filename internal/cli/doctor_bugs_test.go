package cli

//fugaro:labels doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/orchestrator/service"
)

func doctorAllWithOutput(t *testing.T, o doctorOutput) string {
	t.Helper()
	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)
	_ = emitDoctor(cmd, o, false, doctorView{all: true})
	return buf.String()
}

func TestDoctorVerdictCountsWhatItLists(t *testing.T) {
	checks := []doctorCheck{
		{ID: "base-image", Severity: "warning", Problem: "no base image", Fix: "fugaro update"},
		{ID: "policy-rules-skew", Severity: "warning", Problem: "rules old", Fix: "fugaro update"},
		{ID: "profile-account-covered", Severity: "warning", Problem: "a", Fix: "`fugaro accounts allow ci --repos acme/a`"},
		{ID: "profile-account-covered", Severity: "warning", Problem: "b", Fix: "`fugaro accounts allow ci --repos acme/b`"},
		{ID: "profile-account-covered", Severity: "warning", Problem: "c", Fix: "`fugaro accounts allow ci --repos acme/c`"},
		{ID: "orchestrator-state-size", Severity: "info", Problem: "the orchestrator state node is 95% of its cap", Fix: "run `fugaro orchestrator state --sizes`"},
	}
	lines := strings.Split(strings.TrimRight(doctorDefaultOutput(t, checks), "\n"), "\n")
	if want := "fugaro doctor: ! 3 warnings"; lines[0] != want {
		t.Errorf("verdict %q, want %q (update block, series, info = 3 lines)", lines[0], want)
	}

	// An error inside a folded series makes that one line an error.
	checks = []doctorCheck{
		{ID: "profile-account-covered", Severity: "warning", Problem: "a", Fix: "`x`"},
		{ID: "profile-account-covered", Problem: "b", Fix: "`y`"},
		{ID: "base-image", Problem: "no base image", Fix: "fugaro update"},
	}
	lines = strings.Split(strings.TrimRight(doctorDefaultOutput(t, checks), "\n"), "\n")
	if want := "fugaro doctor: ✖ 2 errors"; lines[0] != want {
		t.Errorf("verdict %q, want %q", lines[0], want)
	}
}

func TestDoctorDaemonStateIsItsOwnFinding(t *testing.T) {
	unitHome(t)
	u := currentUnit(t)
	unitFileAt(t, u.Text, time.Now())
	f := fakeUnitService(t)

	f.status = func() (service.Status, error) {
		return service.Status{Loaded: true, LastExit: 1, ExitKnown: true}, nil
	}
	c := doctorOrchestratorUnit(t.Context())
	if c.ID != "orchestrator-daemon" || !c.ownFix || c.OK {
		t.Fatalf("daemon not running: %+v, want a warning under orchestrator-daemon", c)
	}
	if doctorClassOf(c) == doctorClassUpdate {
		t.Errorf("orchestrator-daemon is classed update: it has to list under Needs you")
	}
	out := doctorDefaultOutput(t, []doctorCheck{c})
	if !strings.Contains(out, "==> Needs you") || strings.Contains(out, "older template") {
		t.Errorf("the screen:\n%s", out)
	}
	if s, ok := doctorShorts["orchestrator-daemon"]; !ok || strings.Contains(s.problem, "template") {
		t.Errorf("short %+v", s)
	}

	f.status = func() (service.Status, error) { return service.Status{}, errUnitStatus }
	if c := doctorOrchestratorUnit(t.Context()); c.ID != "orchestrator-daemon" || !c.unread {
		t.Errorf("unreadable manager: %+v, want an unread orchestrator-daemon", c)
	}

	// A running daemon leaves the unit's own ID, which keeps the template meaning.
	f.status = func() (service.Status, error) { return service.Status{Loaded: true, Running: true}, nil }
	if c := doctorOrchestratorUnit(t.Context()); c.ID != "orchestrator-unit" || !c.OK {
		t.Errorf("running daemon: %+v", c)
	}
	if s := doctorShorts["orchestrator-unit"]; !strings.Contains(s.problem, "older template") {
		t.Errorf("orchestrator-unit lost its template meaning: %+v", s)
	}
}

func TestDoctorStateSizeUnderThresholdIsAPass(t *testing.T) {
	path, err := orchestrator.PathState(orchestratorTestID)
	if err != nil {
		t.Fatal(err)
	}
	roomy := orchestratorSizeNode(t, orchestrator.MaxStateBytes*10/100)
	store := &fakeOrchestratorStore{docs: map[string]string{path: mustJSON(t, roomy)}, at: time.Now()}
	c := doctorOrchestratorSize(context.Background(), store, orchestratorTestID)
	if !c.OK || c.Severity != "" || c.Problem != "" {
		t.Fatalf("under the threshold: %+v, want a plain pass", c)
	}
	if out := doctorAllWithOutput(t, doctorOutput{OK: true, Checks: []doctorCheck{c}}); strings.Contains(out, "orchestrator-state-size") {
		t.Errorf("--all prints the pass:\n%s", out)
	}
}

func TestDoctorAllKeepsOnlyTheProjectLine(t *testing.T) {
	withRelease(t, "0.2.0", testCommit)
	o := doctorOutput{
		OK:      true,
		Checks:  []doctorCheck{{ID: "runs-bucket-iam", OK: true}},
		Project: &doctorProject{Name: "aurora", GCPProject: "gcp-1", Region: "us-east5"},
		Secrets: []secretEntry{{Name: "deploy-key"}},
	}
	out := doctorAllWithOutput(t, o)
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if last := lines[len(lines)-1]; last != "project: aurora (GCP gcp-1, us-east5)" {
		t.Errorf("last line %q:\n%s", last, out)
	}
	if strings.HasPrefix(lines[0], "this fugaro is") {
		t.Errorf("the release line still opens --all:\n%s", out)
	}
	for _, l := range lines {
		if strings.HasPrefix(l, "secrets:") {
			t.Errorf("secrets footer survives: %q", l)
		}
	}
	// The other view prints no project line.
	if strings.Contains(doctorDefaultOutput(t, o.Checks), "project:") {
		t.Error("the default view prints the project line")
	}
}

func TestDoctorReleaseAndSecretsKeepCleanOneLine(t *testing.T) {
	withRelease(t, "0.2.0", testCommit)
	o := doctorOutput{OK: true, Checks: []doctorCheck{{ID: "runs-bucket-iam", OK: true}}, Secrets: []secretEntry{{Name: "deploy-key"}}, Release: release()}
	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)
	_ = emitDoctor(cmd, o, false, doctorView{})
	if got := buf.String(); got != "fugaro doctor: ok — everything checked is ok\n" {
		t.Errorf("a clean run is not one line:\n%s", got)
	}

	all := doctorAllWithOutput(t, o)
	for _, want := range []string{"release  this fugaro is v0.2.0", "secrets  repository secrets: deploy-key"} {
		if !strings.Contains(all, want) {
			t.Errorf("--all lacks %q:\n%s", want, all)
		}
	}
	o.Secrets = []secretEntry{}
	if all := doctorAllWithOutput(t, o); !strings.Contains(all, "secrets  no repository secrets stored") {
		t.Errorf("an empty list is not named:\n%s", all)
	}
	o.Secrets = nil
	if all := doctorAllWithOutput(t, o); strings.Contains(all, "secrets  ") {
		t.Errorf("secrets never listed, yet a finding:\n%s", all)
	}

	var js bytes.Buffer
	cmd = &cobra.Command{}
	cmd.SetOut(&js)
	o.Secrets = []secretEntry{{Name: "deploy-key"}}
	_ = emitDoctor(cmd, o, true, doctorView{})
	var got struct {
		Release *releaseInfo  `json:"release"`
		Secrets []secretEntry `json:"secrets"`
		Checks  []doctorCheck `json:"checks"`
	}
	if err := json.Unmarshal(js.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Release == nil || len(got.Secrets) != 1 {
		t.Errorf("--json lost its top-level release or secrets: %s", js.String())
	}
	ids := map[string]bool{}
	for _, c := range got.Checks {
		ids[c.ID] = true
	}
	if !ids["release"] || !ids["secrets"] {
		t.Errorf("--json checks lack release/secrets: %v", ids)
	}
}

func TestDoctorExtraAccessorsAdviceIsProjectWide(t *testing.T) {
	s, ok := doctorShorts["project-secret-extra-accessors"]
	if !ok {
		t.Fatal("no short for project-secret-extra-accessors")
	}
	if s.fix != "run `fugaro update`" {
		t.Errorf("fix %q, want the project-wide `fugaro update` with no checkout", s.fix)
	}
}
