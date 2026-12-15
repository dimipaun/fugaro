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
	_, _, err := execute(t, "settings", "set", "stages.review.claude_account", "acme-nope", "--layer", "local")
	if err == nil {
		t.Fatal("an undeclared account was admitted")
	}
	for _, bad := range removedAccountPhrases {
		if strings.Contains(err.Error(), bad) {
			t.Errorf("the refusal names %q: %v", bad, err)
		}
	}
	if !strings.Contains(err.Error(), "not defined here") || !strings.Contains(err.Error(), "nothing was written") {
		t.Errorf("the refusal lacks its cause or the no-write line: %v", err)
	}
	if n := len(err.Error()); n > 140 {
		t.Errorf("the refusal is %d characters", n)
	}
	if readFileString(t, localPath) != before {
		t.Error("a refused write changed the local config")
	}
	// A declared account serves every admitted repository, so its own list
	// (acme-narrow still carries one) is no reason to refuse it.
	if _, _, err := execute(t, "settings", "set", "stages.review.claude_account", "acme-narrow", "--layer", "local"); err != nil {
		t.Errorf("a declared account was refused for its list: %v", err)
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
