package cli

import (
	"strings"
	"testing"
)

// The documents of keys-through-service KS18, held to what the owner's ruling
// D2975 and its plan changed: every model key is served by the credentials
// service, the gate D150 states is narrowed to a Claude model (D3000), and the
// two releases that carry the work say what their `fugaro update` will do.
//
// The claims these files carry are read by people and by agents before a
// release, so each is pinned to the sentence the ruling wrote rather than to a
// bare word: a document that still sends a provider key down the runner path is
// a document a reader plans an installation from, and nothing else in the tree
// reads these files.

// TestDocsModelCraftsMarksD1634AndD1670Reversed: D2975 reverses the two
// decisions that keep an OpenRouter key on the runner path, and the file that
// records them marks each in its own row — the shape D1636's reversal already
// uses there. A row left unmarked is a reader's answer to "which path serves
// which pool members?" that the tree no longer holds.
func TestDocsModelCraftsMarksD1634AndD1670Reversed(t *testing.T) {
	const path = "docs/model-crafts/reconciliation.md"
	doc := readDoc(t, path)
	const reversal = "Reversed 2026-11-19 by the owner's ruling D2975"
	for _, want := range []struct{ decision, question string }{
		{"D1634", "Which path serves which pool members?"},
		{"D1670", "Where does a key credential's value come from, and where does it go?"},
	} {
		row := ""
		for _, line := range strings.Split(doc, "\n") {
			if strings.HasPrefix(line, "| **"+want.decision+"** |") {
				row = line
				break
			}
		}
		if row == "" {
			t.Errorf("%s has no %s row: the question %q is where its answer is read", path, want.decision, want.question)
			continue
		}
		if !strings.Contains(row, reversal) {
			t.Errorf("%s's %s row does not say %q: D2975 reverses it, and a reader who finds the runner path there plans an installation on a path the tree does not have", path, want.decision, reversal)
		}
		if !strings.Contains(row, "keys-through-service") {
			t.Errorf("%s's %s row marks no reversal without naming the plan that carries it: the reversal is a ruling, and the work that makes it true is keys-through-service's", path, want.decision)
		}
	}
	// The block that lists what stands may not keep D1634 in the list: the one
	// sentence there that says which decisions the activation plan keeps is the
	// sentence the reversal has to move.
	if strings.Contains(flattenDoc(doc), "D1628, D1634, D1635") {
		t.Errorf("%s still lists D1634 among the decisions of this block that are kept: D2975 reverses it, and the list is where a reader checks which of the two applies", path)
	}
}

// TestDocsWorkspaceCredentialsNarrowsTheGate: the workspace-credentials spec
// answers "given D150, does an OpenRouter key move?" with the gate, and D3000
// narrows it to a Claude model through a provider key. The spec says the
// narrowed gate and no longer says that moving a provider key waits on Check 50
// at all — the one sentence O1 of keys-through-service names.
func TestDocsWorkspaceCredentialsNarrowsTheGate(t *testing.T) {
	const path = "docs/workspace-credentials/spec.md"
	doc := flattenDoc(readDoc(t, path))
	for _, want := range []string{
		"**D150's gate is narrowed**",
		"refuses a **Claude** model through a provider key until Check 50 has run and passed",
		"serves any other provider model without waiting",
		"D3000 of [keys-through-service](../keys-through-service/reconciliation.md)",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("%s does not say %q: O1 of keys-through-service amends this sentence to the narrowed gate, and a reader who reads the old width there waits for a check that no longer holds a non-Claude model back", path, want)
		}
	}
	if strings.Contains(doc, "**D150's gate stays**") {
		t.Errorf("%s still says D150's gate stays: D3000 narrows it — only a Claude model through a provider key waits for Check 50 — so the sentence O1 names is the one to amend, not to keep beside the narrowed one", path)
	}
}

// TestDocsCredentialsServiceRulesNameNoRunnerPathForProviderKeys: the rules file
// that loads on every edit under internal/creds and internal/credsvc told an
// agent that a provider key stays mounted even on a switched repository, and
// that nothing served one yet. The first is false since KS11 and KS13. The
// second is half true and the rule keeps the half that is: no provider entry
// serves a SHARED project job, whose runner reads its mounted key — only a
// per-repository builder plans the served fact — so the rule has to name that
// job's own path and KS16 rather than ban the sentence that states it.
func TestDocsCredentialsServiceRulesNameNoRunnerPathForProviderKeys(t *testing.T) {
	const path = ".claude/rules/credentials-service.md"
	flat := flattenDoc(readDoc(t, path))
	for _, stale := range []string{
		"stays mounted even on a switched one",
		"nothing serves a provider's key yet",
	} {
		if strings.Contains(flat, stale) {
			t.Errorf("%s still says %q: D2975 reversed D1634 and D1670, so a switched repository's provider key is the service's and no model key reaches its mounts", path, stale)
		}
	}
	for _, want := range []string{
		"D1634 reversed by D2975",
		"D2975",
		"KS16",
		"the service serves a provider's key to a profile's shared job since keys-through-service's KS16",
		"so a shared job mounts no provider key either",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("%s does not say %q: the rule has to name what replaced the runner path — the service's entries for a repository it serves, and and KS16, which put the provider route through the shared job's service", path, want)
		}
	}
}

// TestDocsReleaseMdNamesNoRunnerPathForProviderKeys: docs/release.md's
// Before-you-tag list describes what each *Since constant judges. The
// keyCredentialSince bullet named `openrouter` as the runner-path type after
// KS2 stopped writing it into that family at all; the bullet keeps every fact a
// release verifies and stops calling the type a runner-path one.
func TestDocsReleaseMdNamesNoRunnerPathForProviderKeys(t *testing.T) {
	const path = "docs/release.md"
	var bullet string
	for _, line := range strings.Split(readDoc(t, path), "\n") {
		if strings.HasPrefix(line, "- **Verify `keyCredentialSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatalf("%s's Before-you-tag list has no keyCredentialSince bullet", path)
	}
	if strings.Contains(bullet, "runner-path") {
		t.Errorf("%s's keyCredentialSince bullet still calls a type the runner path's: D1670 is reversed by D2975, so no credential type is served from a job's own mounts", path)
	}
	for _, want := range []string{"D1670 reversed by D2975", "the release that ships the family", "must not raise it"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("%s's keyCredentialSince bullet does not say %q: the bullet's own facts are what a release verifies the constant against", path, want)
		}
	}
}

// TestDocsReleaseNotesCarryTheUpdateLines: the two releases that carry this
// work each say under `### For operators` what their `fugaro update` will do
// with the model keys — release A (0.30.0) the copy into the bundle, release B
// (0.31.0) the mounts it takes away, the repository that keeps them and the
// image it refuses. A release note is the only place an operator reads this
// before running the command.
func TestDocsReleaseNotesCarryTheUpdateLines(t *testing.T) {
	for _, c := range []struct {
		path  string
		wants []string
	}{
		{
			path: "docs/releases/v0.30.0.md",
			wants: []string{
				"**A project owner's update copies the model keys into the credentials service's bundle.**",
				"An operator's update skips that step and names the project owner who must run it",
			},
		},
		{
			path: "docs/releases/v0.31.0.md",
			wants: []string{
				"mounts no model key after this update, the provider's included",
				"one in budget mode off",
				"A launch on a job image built before 0.30.0 is refused before any execution exists, naming the release",
			},
		},
	} {
		doc := readDoc(t, c.path)
		operators := docSection(t, c.path, doc, "### For operators")
		flat := flattenDoc(operators)
		if !strings.Contains(flat, "fugaro update") {
			t.Errorf("%s's `### For operators` section does not name `fugaro update`: the section of a release is the whole upgrade and nothing more", c.path)
		}
		for _, want := range c.wants {
			if !strings.Contains(flat, want) {
				t.Errorf("%s's `### For operators` section does not say %q", c.path, want)
			}
		}
	}
}
