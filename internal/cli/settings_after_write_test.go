package cli

//fugaro:labels settings

import (
	"strings"
	"testing"
)

// The details are the log's and not the screen's: a write that forgets to hand
// them to the hook loses its path, diff and backup line without any error.
func TestSettingsSetHandsItsDetailsToTheHook(t *testing.T) {
	settingsWriteHome(t)
	screen, handed, err := accountsAfterWriteRun(t, "settings", "set", "orchestrator.max_running", "3")
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	if len(handed) != 1 || handed[0].Key != "orchestrator.max_running" {
		t.Fatalf("handed = %+v, want one change for the key", handed)
	}
	for _, want := range []string{"+   max_running: 3", "backup at"} {
		if !strings.Contains(handed[0].Details, want) {
			t.Errorf("the details handed to the hook lack %q:\n%s", want, handed[0].Details)
		}
	}
	if strings.Contains(screen, "backup at") {
		t.Errorf("the screen carries the details:\n%s", screen)
	}
}

func TestModelsUseHandsItsDetailsToTheHook(t *testing.T) {
	modelsUseProjectHome(t, modelsUseLayerCommented)
	screen, handed, err := accountsAfterWriteRun(t, "models", "use", "coder", "deepseek/deepseek-v4-pro")
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	if len(handed) != 1 {
		t.Fatalf("the hook ran %d time(s), want once", len(handed))
	}
	for _, want := range []string{"+ ", "backup at"} {
		if !strings.Contains(handed[0].Details, want) {
			t.Errorf("the details handed to the hook lack %q:\n%s", want, handed[0].Details)
		}
	}
	if strings.Contains(screen, "backup at") {
		t.Errorf("the screen carries the details:\n%s", screen)
	}
}

func TestSettingsSetListEditShowsTheItemNotTheCutList(t *testing.T) {
	settingsWriteHome(t)
	settingsWriteCheckout(t, settingsRepoYAML(""))
	long := strings.Repeat("label-", 6)
	for _, item := range []string{long + "a", long + "b", long + "c"} {
		if out, _, err := execute(t, "settings", "set", "git.pr.labels", "--add", item, "--layer", "repo"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	out, _, err := execute(t, "settings", "set", "git.pr.labels", "--add", "fresh", "--layer", "repo")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !screenHasLine(out, "git.pr.labels → add fresh") || strings.Contains(out, "…") {
		t.Errorf("the add is not shown as the item:\n%s", out)
	}
	out, _, err = execute(t, "settings", "set", "git.pr.labels", "--remove", long+"a", "--layer", "repo")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !screenHasLine(out, "git.pr.labels → remove "+long+"a") || strings.Contains(out, "…") {
		t.Errorf("the remove is not shown as the item:\n%s", out)
	}
}
