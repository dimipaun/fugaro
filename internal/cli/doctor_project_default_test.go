package cli

//fugaro:labels doctor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func defaultProjectEnv(t *testing.T, def string, projects ...string) func(string) string {
	t.Helper()
	xdg := t.TempDir()
	write := func(p, body string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range projects {
		write(filepath.Join(xdg, "fugaro", "projects", p+".yaml"), "name: "+p+"\n")
	}
	if def != "" {
		write(filepath.Join(xdg, "fugaro", "state", "default-project.json"), `{"project":"`+def+`"}`)
	}
	return func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return xdg
		}
		return ""
	}
}

func TestDoctorNamesTheDefaultProject(t *testing.T) {
	c := doctorProjectDefaultCheck(defaultProjectEnv(t, "aurora", "aurora", "borealis"), true)
	if c == nil || !c.OK || !strings.Contains(c.Problem, "aurora") {
		t.Fatalf("check = %+v", c)
	}
	if c := doctorProjectDefaultCheck(defaultProjectEnv(t, "", "aurora"), true); c != nil {
		t.Fatalf("no default set, got %+v", c)
	}
}

func TestDoctorWarnsOnADanglingDefault(t *testing.T) {
	c := doctorProjectDefaultCheck(defaultProjectEnv(t, "gone", "aurora"), true)
	if c == nil || c.OK || c.Severity != "warning" || !strings.Contains(c.Fix, "fugaro project use") {
		t.Fatalf("check = %+v", c)
	}
}

func TestDoctorIgnoresTheDefaultInAnAgentSession(t *testing.T) {
	g := defaultProjectEnv(t, "aurora", "aurora")
	agent := func(k string) string {
		if k == "CLAUDECODE" {
			return "1"
		}
		return g(k)
	}
	if c := doctorProjectDefaultCheck(agent, true); c != nil {
		t.Fatalf("agent session, got %+v", c)
	}
}
