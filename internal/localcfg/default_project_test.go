package localcfg

import (
	"strings"
	"testing"
)

// defaultEnv is two project configs (borealis lists acme/api), the saved
// default (when set) and extra environment.
func defaultEnv(t *testing.T, def string, extra map[string]string) func(string) string {
	t.Helper()
	base := sharedEnv(t, "aurora", "borealis")
	writeFile(t, mustPath(t, base, "borealis"), projectYAML("borealis", "proj-1234")+"repos:\n  acme/api:\n    provider: github\n    workflows: [fix]\n")
	if def != "" {
		p, err := DefaultProjectPath(base)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, p, `{"project":"`+def+`"}`)
	}
	return func(k string) string {
		if v, ok := extra[k]; ok {
			return v
		}
		return base(k)
	}
}

func mustPath(t *testing.T, g func(string) string, name string) string {
	t.Helper()
	p, err := ProjectPath(g, name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func origin(repo string) func() (string, string) {
	return func() (string, string) { return "github.com", repo }
}

func TestSelectByOriginBeatsTheDefault(t *testing.T) {
	g := defaultEnv(t, "aurora", nil)
	sel, _, err := Select(SelectInput{Origin: origin("acme/api"), Getenv: g})
	if err != nil || sel.Name != "borealis" {
		t.Fatalf("%+v, %v", sel, err)
	}
}

func TestSelectDefaultProjectAfterFugaroConfig(t *testing.T) {
	g := defaultEnv(t, "aurora", nil)
	for name, in := range map[string]SelectInput{
		"--project":      {Project: "borealis"},
		"FUGARO_PROJECT": {EnvProject: "borealis"},
		"checkout":       {Checkout: &Checkout{Project: "borealis"}},
	} {
		in.Getenv = g
		if sel, _, err := Select(in); err != nil || sel.Name != "borealis" {
			t.Errorf("%s: %+v, %v", name, sel, err)
		}
	}
	p := mustPath(t, g, "borealis")
	if sel, _, err := Select(SelectInput{EnvConfig: p, Getenv: g}); err != nil || sel.Name != "borealis" || sel.From != "FUGARO_CONFIG" {
		t.Errorf("FUGARO_CONFIG: %+v, %v", sel, err)
	}
}

func TestSelectDefaultProjectInsteadOfTheRefusal(t *testing.T) {
	g := defaultEnv(t, "aurora", nil)
	sel, cfg, err := Select(SelectInput{Getenv: g})
	if err != nil || cfg == nil || sel.Name != "aurora" || sel.From != "default project" {
		t.Fatalf("%+v, %v", sel, err)
	}
}

func TestSelectIgnoresTheDefaultInAnAgentSession(t *testing.T) {
	for _, k := range []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "AI_AGENT"} {
		for _, term := range []bool{true, false} {
			g := defaultEnv(t, "aurora", map[string]string{k: "1"})
			_, _, err := Select(SelectInput{Getenv: g, Terminal: term})
			if err == nil || !strings.Contains(err.Error(), "--project <name>") || !strings.Contains(err.Error(), "FUGARO_PROJECT=<name>") {
				t.Errorf("%s terminal=%v: %v", k, term, err)
			}
		}
	}
}

func TestSelectReadsTheDefaultInAnIDETerminal(t *testing.T) {
	g := defaultEnv(t, "aurora", map[string]string{"CLAUDE_CODE_SSE_PORT": "1"})
	if sel, _, err := Select(SelectInput{Getenv: g, Terminal: true}); err != nil || sel.Name != "aurora" {
		t.Fatalf("%+v, %v", sel, err)
	}
}

func TestSelectIDEMarkerWithNoTerminalIsAnAgent(t *testing.T) {
	g := defaultEnv(t, "aurora", map[string]string{"CLAUDE_CODE_SSE_PORT": "1"})
	if _, _, err := Select(SelectInput{Getenv: g}); err == nil {
		t.Fatal("an IDE marker with no terminal read the default")
	}
}

func TestSelectNilGetenvIsAnAgent(t *testing.T) {
	if !(&selector{}).agentSession() {
		t.Fatal("a nil Getenv was not an agent session")
	}
}

func TestSelectDanglingDefaultLeavesANote(t *testing.T) {
	g := defaultEnv(t, "gone", nil)
	_, _, err := Select(SelectInput{Getenv: g})
	if err == nil || !strings.Contains(err.Error(), "saved default project gone has no config") {
		t.Fatalf("%v", err)
	}
}

func TestWriteDefaultProjectRefusesAnUnknownName(t *testing.T) {
	g := defaultEnv(t, "", nil)
	if err := WriteDefaultProject(g, "gone"); err == nil {
		t.Fatal("wrote a default with no config")
	}
	if d, _ := ReadDefaultProject(g); d != "" {
		t.Fatalf("a refused write left %q", d)
	}
}

func TestReadDefaultProjectRoundTrips(t *testing.T) {
	g := defaultEnv(t, "", nil)
	if d, err := ReadDefaultProject(g); d != "" || err != nil {
		t.Fatalf("%q, %v", d, err)
	}
	if err := WriteDefaultProject(g, "aurora"); err != nil {
		t.Fatal(err)
	}
	if d, err := ReadDefaultProject(g); d != "aurora" || err != nil {
		t.Fatalf("%q, %v", d, err)
	}
}
