package cli

//fugaro:labels settings,project,workspace

import (
	"os"
	"strings"
	"testing"
)

var removedAccountPhrases = []string{"accounts allow", "accounts deny", "allow_data_to", "allow-list"}

func TestCLIMessagesNameNoRemovedCommand(t *testing.T) {
	for _, f := range []string{"workspace.go", "settings_set.go", "project_job.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{"accounts allow", "accounts deny"} {
			if strings.Contains(string(b), bad) {
				t.Errorf("%s still names %q", f, bad)
			}
		}
	}

}
