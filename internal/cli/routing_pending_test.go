package cli

//fugaro:labels routing

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// These are the standing guards for the owner's report of 2026-12-06: a routing
// entry `fugaro routing set` wrote was gone by the next command, and the table
// is this machine's own key that a run reaches only through the published policy
// (RT4). The three facts a person needs are pinned here: the write survives the
// next command's config load, the command says the table is not live yet, and
// the one sync that writes the published node's values back into the file
// (D854's re-seed) hands the table back rather than discarding it.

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

// TestPolicyReseedLeavesTheRoutingTableAlone is the third fact: the one sync
// that writes the published node's own values back into the local file — the
// re-seed D854 offers when the recorded generation and the node disagree —
// splices only the members it has a shape for and hands every other member back
// to the caller. The table is not one of them, and this pins that: the re-seed
// cannot silently drop an entry the node does not carry.
func TestPolicyReseedLeavesTheRoutingTableAlone(t *testing.T) {
	old := []byte(`version: 1
name: aurora
gcp_project: aurora-gcp
base_branch: main
model_routing:
  - match: "deepseek/kimi-k3"
    chain:
      - {kind: provider, provider: openrouter-main}
`)
	out, written, hand := reseedPolicyKeys(old, nil, &projectpolicy.Policy{}, []string{"model_routing"})
	if len(written) != 0 {
		t.Errorf("the re-seed wrote %v, and the table is not a member it has a shape for", written)
	}
	if len(hand) != 1 || hand[0] != "model_routing" {
		t.Errorf("the re-seed hands back %v, and the table is the member it must not touch", hand)
	}
	if string(out) != string(old) {
		t.Errorf("the re-seed rewrote the file it cannot splice the table into:\n%s", out)
	}
	if !strings.Contains(string(out), routingSetPending) {
		t.Errorf("the entry is gone from the re-seed's result:\n%s", out)
	}
}
