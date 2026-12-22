package cli

//fugaro:labels settings

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agentenv"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// ideTerminalWithADefault is two project configs, a saved default naming the
// second, and the owner's own IDE terminal: the extension's marker alone, at a
// real terminal.
func ideTerminalWithADefault(t *testing.T) {
	t.Helper()
	isolateProjects(t, t.TempDir())
	writeProject(t, "aurora", "aurora-gcp")
	writeProject(t, "borealis", "borealis-gcp")
	for _, k := range agentenv.Markers {
		t.Setenv(k, "")
	}
	t.Setenv(agentenv.IDEMarker, "1234")
	pinStdinTerminal(t, true)
	p, err := localcfg.DefaultProjectPath(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"project":"borealis"}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSelectFromAnIDETerminalReadsTheDefault(t *testing.T) {
	ideTerminalWithADefault(t)
	sel, _, err := selectProject(context.Background(), cloudOptions{})
	if err != nil || sel.Name != "borealis" {
		t.Fatalf("%+v, %v", sel, err)
	}
}

func TestSettingsFromAnIDETerminalReadsTheDefault(t *testing.T) {
	ideTerminalWithADefault(t)
	sel, _, err := settingsAimedSelection(settingsWriteOptions{})
	if err != nil || sel.Name != "borealis" {
		t.Fatalf("write side: %+v, %v", sel, err)
	}
	settingsBucketAt(t)
	r, err := readSettings(context.Background(), settingsOptions{offline: true}, time.Now())
	if err != nil || r.project != "borealis" {
		t.Fatalf("read side: %+v, %v", r, err)
	}
}
