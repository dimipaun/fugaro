package cli

//fugaro:labels settings,project,workspace

import (
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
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

	p := &projectpolicy.Policy{Version: projectpolicy.Version, Accounts: map[string]projectpolicy.Account{
		"personal": {AllowDataTo: []string{"github/acme/other"}},
	}}
	err := checkProjectJobAccountCovers(p, "standard", "github", "personal", "dimipaun/fugaro")
	if err == nil {
		t.Fatal("a repository off the account's reach was admitted")
	}
	for _, want := range []string{"dimipaun/fugaro", "repos add", "allow_repos"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the covers refusal lacks %q: %v", want, err)
		}
	}
	for _, bad := range removedAccountPhrases {
		if strings.Contains(err.Error(), bad) {
			t.Errorf("the covers refusal names %q: %v", bad, err)
		}
	}
	if n := len(err.Error()); n > 140 {
		t.Errorf("the covers refusal is %d characters", n)
	}
}

func TestStageAccountNeedsNoList(t *testing.T) {
	_, localPath := settingsStageHome(t)
	before := readFileString(t, localPath)
	for _, tc := range []struct{ value, want string }{
		{"acme-narrow", "name another account"},
		{"acme-nope", "not defined here"},
	} {
		_, _, err := execute(t, "settings", "set", "stages.review.claude_account", tc.value, "--layer", "local")
		if err == nil {
			t.Fatalf("%s: the write was admitted", tc.value)
		}
		for _, bad := range removedAccountPhrases {
			if strings.Contains(err.Error(), bad) {
				t.Errorf("%s: the refusal names %q: %v", tc.value, bad, err)
			}
		}
		if !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "nothing was written") {
			t.Errorf("%s: the refusal lacks %q or the no-write line: %v", tc.value, tc.want, err)
		}
		if n := len(err.Error()); n > 140 {
			t.Errorf("%s: the refusal is %d characters", tc.value, n)
		}
	}
	if readFileString(t, localPath) != before {
		t.Error("a refused write changed the local config")
	}
	out, _, err := execute(t, "settings", "set", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "allow_data_to does not cover") {
		t.Error("settings set help still describes an account's list")
	}
}

func TestUnpublishedAccountMessageIsShort(t *testing.T) {
	p := &projectpolicy.Policy{Version: projectpolicy.Version}
	err := checkProjectJobAccountCovers(p, "standard", "github", "personal", "dimipaun/fugaro")
	if err == nil {
		t.Fatal("an account the policy lacks was admitted")
	}
	if n := len(err.Error()); n > 140 {
		t.Errorf("the refusal is %d characters: %v", n, err)
	}
}
