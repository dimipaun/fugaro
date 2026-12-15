package cli

//fugaro:labels unplaced

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// agent_settings_test.go is AG3's own file (D3425 as amended,
// docs/ground-rules/reconciliation.md §A): the four facts the plan names, each
// in the place a reader looks for it. What the commands' own files hold is the
// finer half — which sentence a refusal prints, which document a write lands
// in, which control refused it — and what is here is the reach itself: a coding
// agent's session makes the writes AG3 hands it, and does not make the ones it
// keeps.

// TestAgentMaySet is AG3's red step and its whole claim: a coding agent's
// session makes `settings set`/`unset` for a key that is neither a budget raise
// nor an allow_data_to widening, lowers a rigor mode, lowers a floor and removes
// a security path. Every one of them is the write the owner's own terminal
// makes, through the one write path the two doors share, and none of them prints
// a prompt or a flag standing in for one (Fugaro asks for nothing).
//
// Each arm reads its document back: the claim is that the write LANDED, and a
// command that answered 0 without writing is the failure a test that only read
// the error would miss.
func TestAgentMaySet(t *testing.T) {
	t.Run("settings set and unset an ordinary key", func(t *testing.T) {
		settingsWriteHome(t)
		agentSession(t)
		noAgentView(t)
		noTerminal(t)
		local := os.Getenv("FUGARO_CONFIG")

		out, _, err := execute(t, "settings", "set", "commit_name", "Aurora Bot", "--layer", "local")
		if err != nil {
			t.Fatalf("a coding agent's session was refused an ordinary settings write: %v\n%s", err, out)
		}
		assertNoPrompt(t, out)
		if got := readFileString(t, local); !strings.Contains(got, "Aurora Bot") {
			t.Errorf("the write did not land:\n%s", got)
		}

		out, _, err = execute(t, "settings", "unset", "commit_name", "--layer", "local")
		if err != nil {
			t.Fatalf("a coding agent's session was refused an ordinary settings removal: %v\n%s", err, out)
		}
		assertNoPrompt(t, out)
		if got := readFileString(t, local); strings.Contains(got, "commit_name") {
			t.Errorf("the removal did not land:\n%s", got)
		}
	})

	t.Run("a rigor mode lowered", func(t *testing.T) {
		settingsWriteHome(t)
		path := rigorModeSet(t, rigorAnchors, "critical")
		agentSession(t)
		noTerminal(t)

		out, _, err := execute(t, "rigor", "set", "startup")
		if err != nil {
			t.Fatalf("a coding agent's session was refused a mode lowering: %v\n%s", err, out)
		}
		assertNoPrompt(t, out)
		if got := readFileString(t, path); !strings.Contains(got, "default: startup") {
			t.Errorf("the lowering did not land:\n%s", got)
		}
	})

	t.Run("a rigor floor lowered", func(t *testing.T) {
		path := rigorFloorHome(t, "review_floor:\n  pro: [l2, l3]\n")
		agentSession(t)
		noTerminal(t)

		out, _, err := execute(t, "rigor", "floor", "set", "pro", "l2")
		if err != nil {
			t.Fatalf("a coding agent's session was refused a floor lowering: %v\n%s", err, out)
		}
		assertNoPrompt(t, out)
		if floor := rigorFloorIn(t, path)["pro"]; !slices.Equal(floor, []string{"l2"}) {
			t.Errorf("the lowered floor did not land: pro = %v", floor)
		}
	})

	t.Run("a security path removed", func(t *testing.T) {
		settingsWriteHome(t)
		path := securityLayerFile(t)
		agentSession(t)
		noTerminal(t)

		out, _, err := execute(t, "rigor", "security", "rm", "--name", "billing")
		if err != nil {
			t.Fatalf("a coding agent's session was refused a security removal: %v\n%s", err, out)
		}
		assertNoPrompt(t, out)
		if row := securityRowOf(securityLayerBlock(t, path).Patterns, "billing"); row != nil {
			t.Errorf("the removal did not land: billing is still in the security list")
		}
	})
}

// TestAgentBudgetRaiseRefused is the first of the two directions D3425 keeps the
// owner's (D3425 as amended): a session does not raise a budget, and it does not
// hand one back to a looser layer either. Both halves are read over the
// repository's own file, which is the document a session edits by hand anyway —
// the raise is refused because of what it is and not because of where it lands.
//
// The refusal names the class and not the session (settingsKeptWriteIsRefused):
// `--yes` does not lift it, and neither does the tightening beside it, which is
// the half that discriminates — a fence that refused the key ran whole would
// pass a test that only ever wrote a raise.
func TestAgentBudgetRaiseRefused(t *testing.T) {
	for _, tc := range []struct {
		name string
		seed string
		argv []string
		want string
	}{
		{
			"raised over the built-in default",
			"",
			[]string{"settings", "set", "agent.max_budget_usd", "1000", "--layer", "repo"},
			"raises a budget",
		},
		{
			"raised over a figure the file states",
			"agent:\n  max_budget_usd: 10\n",
			[]string{"settings", "set", "agent.max_budget_usd", "500", "--layer", "repo"},
			"raises a budget",
		},
		{
			"removed, which hands it to a looser layer",
			"agent:\n  max_budget_usd: 10\n",
			[]string{"settings", "unset", "agent.max_budget_usd", "--layer", "repo"},
			"removing a budget",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settingsWriteHome(t)
			path := settingsWriteCheckout(t, settingsRepoYAML(tc.seed))
			before := readFileString(t, path)
			agentSession(t)
			noTerminal(t)

			out, _, err := execute(t, tc.argv...)
			settingsKeptWriteIsRefused(t, err, out, "agent.max_budget_usd", tc.want)
			if readFileString(t, path) != before {
				t.Error("the kept write changed the repository's file")
			}
		})
	}
}

// TestAgentExecutableChangesSettingRefused is D3455's half of the keep class: a
// coding agent's session writes a repository's file like any other checkout, and
// `--executable-changes` is what it may not pass — the owner's word for a change
// that runs as shell. It is the flag and not the key, so it is refused before
// the document is read, and it is refused at both spellings the flag has: a
// session that could pass it at one layer would reach the class the other
// layer's profiles rule refuses.
func TestAgentExecutableChangesSettingRefused(t *testing.T) {
	settingsWriteHome(t)
	repoPath := settingsWriteCheckout(t, settingsRepoYAML(""))
	before := readFileString(t, repoPath)
	agentSession(t)
	noTerminal(t)

	out, _, err := execute(t, "settings", "set", "workflows.web.commands.test", "go test -race ./...", "--layer", "repo", "--executable-changes")
	if err == nil {
		t.Fatalf("a session passed the owner's own flag for an executable change:\n%s", out)
	}
	if !strings.Contains(err.Error(), "--executable-changes") || !strings.Contains(err.Error(), "coding agent's session") {
		t.Errorf("the refusal does not name the flag and the session it was refused in: %v", err)
	}
	if readFileString(t, repoPath) != before {
		t.Error("the refused write changed the checkout")
	}

	layerPath := settingsWriteLayerFile(t, "profiles:\n  web:\n    commands:\n      build: sh build.sh\n")
	beforeLayer := readFileString(t, layerPath)
	out, _, err = execute(t, "settings", "set", "layer.profiles.web.commands.build", "sh release.sh", "--layer", "project", "--executable-changes")
	if err == nil {
		t.Fatalf("a session passed the owner's own flag at the project layer:\n%s", out)
	}
	if !strings.Contains(err.Error(), "--executable-changes") {
		t.Errorf("the project-layer refusal does not name the flag: %v", err)
	}
	if readFileString(t, layerPath) != beforeLayer {
		t.Error("the refused write changed the layer file")
	}
}

// TestAccountsHaveNoYes: D3429 takes `--yes` off the two account picks, and
// nothing puts it back (D3425 as amended). The flag answered a confirmation
// these commands no longer ask — Fugaro asks for nothing — and a pick that kept
// one would be a flag a session reads as consent. Both halves are checked: the
// argv a caller builds is refused as an unknown flag, and the help a person (or
// a session) reads names no such flag.
func TestAccountsHaveNoYes(t *testing.T) {
	noAgentSession(t)
	noTerminal(t)

	for _, argv := range [][]string{
		{"accounts", "alias", "set", "reviewer", "team-a", "--yes"},
		{"accounts", "alias", "rm", "reviewer", "--yes"},
		{"accounts", "switch", "team-a", "--yes"},
	} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			out, _, err := execute(t, argv...)
			if err == nil {
				t.Fatalf("%v was accepted, and no confirmation stands for a flag:\n%s", argv, out)
			}
			if !strings.Contains(err.Error(), "--yes") {
				t.Errorf("the refusal does not name the flag: %v", err)
			}
		})
	}

	for _, argv := range [][]string{
		{"accounts", "alias", "--help"},
		{"accounts", "switch", "--help"},
	} {
		out, _, err := execute(t, argv...)
		if err != nil {
			t.Fatalf("%v: %v", argv, err)
		}
		if strings.Contains(out, "--yes") {
			t.Errorf("%v still prints --yes, and a session reads the help:\n%s", argv, out)
		}
	}
}
