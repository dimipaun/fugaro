package cli

//fugaro:labels config,sharedcfg,unplaced

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestDocsProjectConfigPublishing pins the sentences that describe the merging
// publish, the config commands and the history metadata.
func TestDocsProjectConfigPublishing(t *testing.T) {
	pins := map[string][]string{
		"docs/project-layer.md": {
			"merging it key by key with what another publisher has published since this machine last read it",
			"A key changed here and in the bucket is a conflict: nothing is written until `--ours` or `--theirs` settles it.",
			"if another publisher wrote in between, it reads and merges again, up to three times",
			"A removed key stays removed unless the bucket changed it.",
			"`fugaro update` at its plan, which then applies exactly the generations it read, whatever is published after",
			"It is never published from a coding agent's session",
			"a failed mirror never fails the publish and is retried by `fugaro apply`",
			"`fugaro-user`, `fugaro-host`, `fugaro-version` and, from `--message`, `fugaro-message`",
			"Publishing and pulling never add or drop one",
		},
		"docs/shared-config/spec.md": {
			"supersedes the local-wins rule",
			"Superseded by the project document (R13",
		},
		"plugin/skills/working/reference/status.md": {
			"`fugaro config status` says whether this machine has unpublished changes or the bucket moved",
			"`fugaro config pull` merges the published documents into this machine's files",
		},
	}
	for path, sentences := range pins {
		doc := flattenDoc(readDoc(t, path))
		for _, s := range sentences {
			if !strings.Contains(doc, s) {
				t.Errorf("%s lost the sentence %q", path, s)
			}
		}
	}
}

// TestConfigListUnchangedByPublishing: a publish and a pull change the
// documents and the recorded generations, never which installations this
// machine lists.
func TestConfigListUnchangedByPublishing(t *testing.T) {
	a, b := newCfgMachines(t)
	for _, m := range []*cfgMachine{a, b} {
		m.use()
		writeProject(t, "aurora", "aurora-gcp")
		writeProject(t, "bramble", "bramble-gcp")
	}
	list := func(m *cfgMachine) string {
		t.Helper()
		out, err := m.run("config", "list", "--json")
		if err != nil {
			t.Fatalf("config list: %v\n%s", err, out)
		}
		var doc configListDoc
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		names := make([]string, 0, len(doc.Installations))
		for _, i := range doc.Installations {
			names = append(names, i.Name)
		}
		return strings.Join(names, ",")
	}
	before := list(b)
	a.edit("scheduler_region: us-east5", "scheduler_region: europe-west1")
	a.mustPublish()
	if got := list(a); got == "" {
		t.Fatal("the publisher lists no installation")
	}
	if out, err := b.run("config", "pull"); err != nil {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	if after := list(b); after != before {
		t.Errorf("config list = %q after a publish and a pull, was %q", after, before)
	}
}
