package cli

//fugaro:labels project

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

func projectUseHome(t *testing.T) {
	t.Helper()
	settingsWriteHome(t)
}

func TestProjectUseWritesTheDefault(t *testing.T) {
	projectUseHome(t)
	out, _, err := execute(t, "project", "use", "aurora")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := localcfg.ReadDefaultProject(os.Getenv); got != "aurora" {
		t.Errorf("default = %q, want aurora", got)
	}
	if !strings.Contains(out, "default project: aurora") {
		t.Errorf("out = %q", out)
	}
	out, _, err = execute(t, "project", "use", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct{ Project, Path string }
	if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.Project != "aurora" || doc.Path == "" {
		t.Errorf("json = %q, %v", out, err)
	}
}

func TestProjectUseWithNoNamePrintsTheSource(t *testing.T) {
	projectUseHome(t)
	out, _, err := execute(t, "project", "use")
	if err != nil || !strings.Contains(out, "no default project is set") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}

func TestProjectUseRefusedInAnAgentSession(t *testing.T) {
	projectUseHome(t)
	t.Setenv("CLAUDECODE", "1")
	_, _, err := execute(t, "project", "use", "aurora")
	if err == nil || !strings.Contains(err.Error(), "agent") {
		t.Fatalf("err = %v, want a refusal", err)
	}
	if got, _ := localcfg.ReadDefaultProject(os.Getenv); got != "" {
		t.Errorf("a refused write saved %q", got)
	}
	if _, _, err := execute(t, "project", "use"); err != nil {
		t.Errorf("reading is refused in a session: %v", err)
	}
}

func TestProjectUseRefusesAnUnknownProject(t *testing.T) {
	projectUseHome(t)
	_, _, err := execute(t, "project", "use", "nope")
	if err == nil || !strings.Contains(err.Error(), "no project config") {
		t.Fatalf("err = %v", err)
	}
}
