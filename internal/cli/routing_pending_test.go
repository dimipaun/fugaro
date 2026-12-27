package cli

//fugaro:labels routing

import (
	"strings"
	"testing"

	yaml "gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
)

// These are the standing guards for the owner's report of 2026-12-06: a routing
// entry `fugaro routing set` wrote was gone by the next command, and the table
// is this machine's own key that a run reaches only through the published policy
// (RT4). The three facts a person needs are pinned here: the write survives the
// next command's config load, the command says the table is not live yet, and
// the one sync that writes the published node's values back into the file
// (D854's re-seed) splices the table (#6950).

// routingSetPending writes the entry the next-command cases start from: a
// pattern the fixture's own provider can reach, so the table's checks admit it,
// and one the published node does not carry (there is no published node in this
// world at all), which is what makes it a pending change.
const routingSetPending = "deepseek/kimi-k3"

func routingSetPendingEntry(t *testing.T, path string) {
	t.Helper()
	out, _, err := execute(t, "routing", "set", routingSetPending, "provider:openrouter-main")
	if err != nil {
		t.Fatalf("routing set: %v\n%s", err, out)
	}
	if !strings.Contains(readFileString(t, path), routingSetPending) {
		t.Fatalf("the write did not land in %s:\n%s", path, readFileString(t, path))
	}
}

// TestRoutingSetSurvivesTheNextCommand runs the edit the family's own code
// makes, then the config load the next command makes at its start — `models
// use`'s, `settings set`'s, the read of `routing ls` — and asserts the entry is
// still in the file the write landed in and is still what `fugaro routing ls`
// prints. A next command that refuses for its own reason still owes the file
// left as it found it, which is why its error is logged and not fatal here: the
// subject is the entry, not the command.
func TestRoutingSetSurvivesTheNextCommand(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
	}{
		{name: "models use", args: []string{"models", "use", "coder", "deepseek/deepseek-v4.1-flash"}},
		{name: "settings set", args: []string{"settings", "set", "base_branch", "release"}},
		{name: "routing ls", args: []string{"routing", "ls"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			path, _ := routingFixture(t)
			routingSetPendingEntry(t, path)
			out, errOut, err := execute(t, c.args...)
			if err != nil {
				t.Logf("the next command answered its own refusal (the file is still the subject): %v\n%s", err, errOut)
			}
			if !strings.Contains(readFileString(t, path), routingSetPending) {
				t.Errorf("the next command dropped the routing entry from %s\n%s\n%s", path, out, errOut)
			}
			lsOut, _, err := execute(t, "routing", "ls")
			if err != nil {
				t.Fatalf("routing ls: %v", err)
			}
			if !strings.Contains(lsOut, routingSetPending) {
				t.Errorf("the entry is in the file and not in the read:\n%s", lsOut)
			}
		})
	}
}

// notLiveLine matches the one line a write of the table ends with by its words,
// not by the program name: the line names the invoked program (selfCommand),
// which is the test binary here and not `fugaro`.
func notLiveLine(out string) bool {
	return strings.Contains(out, "saved and is not live yet") && strings.Contains(out, "update` to publish it")
}

// TestRoutingSetSaysTheChangeIsNotLive is the second half of the report: the
// write told the owner it had written a file and nothing about the table not
// being in force, which read as a change already live. Both commands that write
// the table end with the one line saying it (routingNotLive), and a write that
// changes nothing — the same entry set twice — says nothing about being live,
// because nothing was written.
func TestRoutingSetSaysTheChangeIsNotLive(t *testing.T) {
	path, _ := routingFixture(t)
	out, _, err := execute(t, "routing", "set", routingSetPending, "provider:openrouter-main")
	if err != nil {
		t.Fatalf("routing set: %v\n%s", err, out)
	}
	if !notLiveLine(out) {
		t.Errorf("routing set does not say the change is not live yet:\n%s", out)
	}

	// The same entry again writes nothing, and a command that wrote nothing
	// says nothing about a table it did not change.
	again, _, err := execute(t, "routing", "set", routingSetPending, "provider:openrouter-main")
	if err != nil {
		t.Fatalf("routing set again: %v\n%s", err, again)
	}
	if strings.Contains(again, "not live yet") {
		t.Errorf("a write that changed nothing says the table is not live:\n%s", again)
	}

	rm, _, err := execute(t, "routing", "rm", routingSetPending)
	if err != nil {
		t.Fatalf("routing rm: %v\n%s", err, rm)
	}
	if !notLiveLine(rm) {
		t.Errorf("routing rm does not say the change is not live yet:\n%s", rm)
	}
	if strings.Contains(readFileString(t, path), routingSetPending) {
		t.Errorf("routing rm left the entry in the file:\n%s", readFileString(t, path))
	}
}

// TestReseedPolicyKeysModelRouting is the third fact, with the fix of #6950:
// the one sync that writes the published node's own values back into the local
// file — the re-seed D854 offers when the recorded generation and the node
// disagree — now writes the table entry by entry, as it writes model_prices.
// Before the member had no case, so a machine whose file was behind ended in
// "cannot be re-seeded ... by one edit"; now the node's own entries are in the
// file — the pattern it carries is the node's, and the route only this machine
// added stays beside it, because the node states nothing of its own there.
func TestReseedPolicyKeysModelRouting(t *testing.T) {
	old := []byte(`version: 1
name: aurora
gcp_project: aurora-gcp
base_branch: main
model_routing:
  - match: "` + routingSetPending + `"
    chain:
      - {kind: provider, provider: openrouter-main}
`)
	lc := &localcfg.Config{ModelRouting: routing.Table{{
		Match: routingSetPending,
		Chain: []routing.Source{{Kind: routing.KindProvider, Provider: "openrouter-main"}},
	}}}
	p := &projectpolicy.Policy{ModelRouting: &projectpolicy.ModelRouting{Entries: routing.Table{{
		Match: "claude-*",
		Chain: []routing.Source{{Kind: routing.KindAnthropic}},
	}}}}
	out, written, hand := reseedPolicyKeys(old, lc, p, []string{"model_routing"})
	if len(hand) != 0 {
		t.Fatalf("the re-seed could not write model_routing: %v", hand)
	}
	if len(written) != 1 || written[0] != "model_routing" {
		t.Errorf("written = %v, want the one model_routing row", written)
	}
	var doc struct {
		ModelRouting routing.Table `yaml:"model_routing"`
	}
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("the re-seeded file does not read: %v\n%s", err, out)
	}
	if len(doc.ModelRouting) != 2 || doc.ModelRouting[0].Match != routingSetPending || doc.ModelRouting[1].Match != "claude-*" {
		t.Errorf("the file's table = %+v, want the file's own entry beside the node's claude-*:\n%s", doc.ModelRouting, out)
	}
	if got := doc.ModelRouting[1].Chain; len(got) != 1 || got[0].Kind != routing.KindAnthropic {
		t.Errorf("the node's entry came in as %+v, want its own chain", got)
	}
	if len(lc.ModelRouting) != 2 || lc.ModelRouting[1].Match != "claude-*" {
		t.Errorf("the config learned %+v, want the node's entry beside the file's own", lc.ModelRouting)
	}
}
