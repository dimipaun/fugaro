package cli

//fugaro:labels unplaced

import (
	"strings"
	"testing"
)

// The page a first-time user follows is docs/gcp-setup.md, and the refuses it
// answers are named in the CLI: the project stage answers a refused creation
// with `See docs/gcp-setup.md#not-an-owner.` (refusedCreate,
// internal/cli/init_project.go), and a refused billing link sends the reader to
// the same anchor. The page keeps that anchor and the roles a reader asks for,
// named as their administrators name them: those are the words the reader
// repeats.
const gcpSetupDoc = "docs/gcp-setup.md"

// internal/preflight prints a POSIX `unset` as the fix for the environment
// checks (windows-cli finding F6), so the page states each shell's own form
// and names every variable the project check reads, in its words.
func TestDocsGCPSetupNamesEachShellsUnset(t *testing.T) {
	sec := docSection(t, gcpSetupDoc, readDoc(t, gcpSetupDoc), "## If it fails")
	for _, want := range []string{
		"GOOGLE_IMPERSONATE_SERVICE_ACCOUNT is set",
		"`GOOGLE_PROJECT`", "`GOOGLE_CLOUD_PROJECT`", "`CLOUDSDK_CORE_PROJECT`",
		"`unset <NAME>`", "`Remove-Item Env:<NAME>`", "`set <NAME>=`",
		"PowerShell", "`cmd.exe`",
		"gcloud auth application-default login",
		"windows-cli/wsl.md",
	} {
		if !strings.Contains(sec, want) {
			t.Errorf("%s's \"If it fails\" section lacks %q", gcpSetupDoc, want)
		}
	}
}

func TestDocsGCPSetupNotAnOwnerSaysWhatCreatingAndLinkingNeed(t *testing.T) {
	doc := readDoc(t, gcpSetupDoc)
	sec := docSection(t, gcpSetupDoc, doc, "## If it fails")
	for _, want := range []string{
		"roles/resourcemanager.projectCreator",
		"roles/billing.user",
		"gcloud billing projects link",
	} {
		if !strings.Contains(sec, want) {
			t.Errorf("%s's \"If it fails\" section lacks %q: refusedCreate sends a reader with no project here for the roles to ask for", gcpSetupDoc, want)
		}
	}
	if !strings.Contains(doc, `<a id="not-an-owner"></a>`) {
		t.Errorf("%s has no not-an-owner anchor: refusedCreate names it in the line it prints", gcpSetupDoc)
	}
}

// The page is the short one the owner asked for: prerequisites, the command,
// the check and the refusals, and nothing else. A section of the old page
// reappearing here is how the page grew to 688 lines before.
func TestDocsGCPSetupStaysShort(t *testing.T) {
	lines := strings.Count(readDoc(t, gcpSetupDoc), "\n")
	if lines > 60 {
		t.Errorf("%s is %d lines: the page is meant to be one short page", gcpSetupDoc, lines)
	}
}
