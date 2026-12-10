package cli

//fugaro:labels settings

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agentenv"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/settings"
)

// TestSettingsSetWideningWithYesWritesAndShowsTheDiff: outside a coding agent's
// session --yes answers the widening's typed form, which is the owner's ruling
// D1107 of 2026-11-01 amending D846 for `settings set|unset` alone. The command
// still shows what it is about to do: the diff, and the sentence saying the
// edit raises a limit.
func TestSettingsSetWideningWithYesWritesAndShowsTheDiff(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML("budget:\n  per_run_usd: 10\n"))

	out, _, err := execute(t, "settings", "set", "budget.per_run_usd", "50", "--layer", "repo")
	if err != nil {
		t.Fatalf("--yes did not confirm a widening outside a coding agent's session: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "per_run_usd: 50") {
		t.Errorf("fugaro.yaml does not carry the raised cap:\n%s", got)
	}
	if !strings.Contains(out, "+   per_run_usd: 50") {
		t.Errorf("the write does not show the diff it made:\n%s", out)
	}
	if !strings.Contains(out, "raises a limit") {
		t.Errorf("the write does not say the edit raises a limit:\n%s", out)
	}
	// The sentence printed beside "confirmed by --yes" is the one the person
	// reads, so it may not go on denying the flag that answered it.
	if strings.Contains(out, "does not stand in") {
		t.Errorf("the widening's own sentence says --yes does not stand in, right beside the line saying it did:\n%s", out)
	}
}

// TestSettingsSetWideningWithoutYesWritesAndAsksNothing: --yes is not what
// confirms a widening — nothing is asked for it in either session (D1540,
// D1552) — so the same write lands with the flag, without it, and at a session
// with no terminal at all.
func TestSettingsSetWideningWithoutYesWritesAndAsksNothing(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML("budget:\n  per_run_usd: 10\n"))

	noTerminal(t)
	if out, _, err := execute(t, "settings", "set", "budget.per_run_usd", "50", "--layer", "repo"); err != nil {
		t.Fatalf("a widening with no terminal asked for an answer: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "per_run_usd: 50") {
		t.Errorf("fugaro.yaml does not carry the widened ceiling:\n%s", got)
	}
}

// TestSettingsSetAgentSessionWithYesIsRefused: the fence comes first and --yes
// never lifted it (D1107) — and for this key it is the fence AG3 keeps, because
// raising a budget is one of the two classes a session may not write (D3425 as
// amended). The sentence names the key and says what the write is; it prints no
// marker and no command, because the class is a rule about the write and not a
// session's mistake to undo. The loop is over agentenv.Markers itself rather
// than a copy, so a marker the tree adds is one this rule is held to, and
// nothing is written under any of them.
func TestSettingsSetAgentSessionWithYesIsRefused(t *testing.T) {
	for _, marker := range agentenv.Markers {
		t.Run(marker, func(t *testing.T) {
			noTerminal(t) // every one of the six is an agent's session with no terminal
			settingsWriteHome(t)
			path := settingsWriteCheckout(t, settingsRepoYAML("budget:\n  per_run_usd: 10\n"))
			before := readFileString(t, path)
			t.Setenv(marker, "1")

			out, _, err := execute(t, "settings", "set", "budget.per_run_usd", "50", "--layer", "repo")
			if err == nil {
				t.Fatal("a coding agent's session raised a budget")
			}
			if ExitCode(err) != ExitUserError {
				t.Errorf("exit %d, want a user error: %v", ExitCode(err), err)
			}
			if !strings.Contains(err.Error(), "budget.per_run_usd") || !strings.Contains(err.Error(), "raises a budget") {
				t.Errorf("the refusal does not say which budget it refuses to raise: %v", err)
			}
			if !strings.Contains(out, "+   per_run_usd: 50") {
				t.Errorf("the refusal does not print the diff:\n%s", out)
			}
			if readFileString(t, path) != before {
				t.Error("the file changed in a coding agent's session")
			}
		})
	}
}

// TestSettingsUnsetCeilingWithYesWrites: `unset` is the second door D1107 opens
// --yes at, and removing a ceiling is a widening exactly as raising one is.
func TestSettingsUnsetCeilingWithYesWrites(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML("budget:\n  per_run_usd: 10\n"))

	out, _, err := execute(t, "settings", "unset", "budget.per_run_usd", "--layer", "repo")
	if err != nil {
		t.Fatalf("--yes did not confirm the removal of a ceiling: %v\n%s", err, out)
	}
	if got := readFileString(t, path); strings.Contains(got, "per_run_usd") {
		t.Errorf("unset left the ceiling behind:\n%s", got)
	}
	if !strings.Contains(out, "-   per_run_usd: 10") {
		t.Errorf("the write does not show the diff it made:\n%s", out)
	}
}

// TestSettingsSetAddOnCeilingWithYesWrites: a member added to a ceiling's list
// widens it, and --yes is the console's and a terminal user's word for that
// outside a coding agent's session (D1107).
func TestSettingsSetAddOnCeilingWithYesWrites(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML("budget:\n  allowed_models:\n    - claude-sonnet-5\n"))

	out, _, err := execute(t, "settings", "set", "budget.allowed_models", "--add", "claude-opus-5-5", "--layer", "repo")
	if err != nil {
		t.Fatalf("--yes did not confirm a member added to a ceiling: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "claude-opus-5-5") {
		t.Errorf("fugaro.yaml does not carry the added model:\n%s", got)
	}
	if !strings.Contains(out, "+     - claude-opus-5-5") {
		t.Errorf("the write does not show the added model as an added diff line:\n%s", out)
	}
}

// TestSettingsSetARowTypedKeyWithYesWrites: the typed direction does not only
// come from the code's own sentences. A row the registry marks TypedWhy carries
// its own, and D1107 reaches it the same way: --yes is the second answer to that
// form outside a coding agent's session.
func TestSettingsSetARowTypedKeyWithYesWrites(t *testing.T) {
	_, localPath := settingsWriteHome(t)
	row, ok := settings.Lookup("claude_account_auto")
	if !ok || row.TypedWhy == "" {
		t.Fatal("the registry no longer marks claude_account_auto as a typed key, so this test covers nothing")
	}

	out, _, err := execute(t, "settings", "set", "claude_account_auto", "true", "--layer", "local")
	if err != nil {
		t.Fatalf("--yes did not confirm a row-level typed key: %v\n%s", err, out)
	}
	if got := readFileString(t, localPath); !strings.Contains(got, "claude_account_auto: true") {
		t.Errorf("the local config does not carry the key:\n%s", got)
	}
	if !strings.Contains(out, row.TypedWhy) {
		t.Errorf("the write does not print the row's own sentence saying why the form is asked for:\n%s", out)
	}
	if strings.Contains(row.TypedWhy, "does not stand in") {
		t.Errorf("claude_account_auto's own sentence denies the --yes that just answered it: %s", row.TypedWhy)
	}
}

// TestSettingsSetAgentSessionAddsARowTypedKey: a list the registry marks
// widening (verifier_accounts, D2603) takes --add and nothing else, and the
// other tests here write scalars — so this is the surface a person's
// `settings set` reaches it through. A coding agent's session writes it
// (D3425 as amended, AG3): the list says who verifies a run's work, which is
// neither a budget nor where a credential may be sent.
//
// TestSettingsWriteARowTypedAddIsRefusedWhereTheGateStands is the other half,
// and it pins the write path's own fence for a caller that has NOT lifted its
// writes for a session — the shape every command but this family's still has.
func TestSettingsSetAgentSessionAddsARowTypedKey(t *testing.T) {
	for _, marker := range agentenv.Markers {
		t.Run(marker, func(t *testing.T) {
			noTerminal(t)
			_, localPath := settingsWriteHome(t)
			settingsWriteCheckout(t, settingsRepoYAML(""))
			t.Setenv(marker, "1")

			out, _, err := execute(t, "settings", "set", "verifier_accounts", "--add", settingsProbeItems["verifier_accounts"], "--layer", "local")
			if err != nil {
				t.Fatalf("a coding agent's session was refused a key AG3 hands it: %v\n%s", err, out)
			}
			if got := readFileString(t, localPath); !strings.Contains(got, settingsProbeItems["verifier_accounts"]) {
				t.Errorf("the local config does not carry the added item:\n%s", got)
			}
			if !strings.Contains(out, "+   - "+settingsProbeItems["verifier_accounts"]) {
				t.Errorf("the write does not print the diff it made:\n%s", out)
			}
		})
	}
}

// TestSettingsWriteARowTypedAddIsRefusedWhereTheGateStands: the classification
// a row's own TypedWhy decides is what the fence refuses the edit FOR, and this
// is the test that pins that. The edit is the one `settings set
// verifier_accounts --add X --layer local` builds — the row, its sentence, and
// the typed flag settingsTypedWrite answers — and the gate's answer is handed in
// as a standing one, which is a fixture no command line can build: a typed edit
// is never admitted by a real gate (D1026, settingsOwnerOnlyRefusal), so no
// session reaches the fence with Typed true on a project whose gate stands.
//
// The pair is what makes the flag load-bearing for a caller that has not lifted
// its writes: the same edit with the classification cleared writes the file,
// because the gate's standing answer is the one fact that lifts the session's
// refusal. The family that writes through `settings set` passes AgentWrite and
// is judged by AgentRefusal instead (D3425 as amended, AG3), so what this
// fixture pins is the shape every other kind of write still has, not the
// command the sentence above names.
func TestSettingsWriteARowTypedAddIsRefusedWhereTheGateStands(t *testing.T) {
	row, ok := settings.Lookup("verifier_accounts")
	if !ok || row.TypedWhy == "" {
		t.Fatal("verifier_accounts carries no TypedWhy, so this test covers nothing")
	}
	item := settingsProbeItems["verifier_accounts"]
	typed, why := settingsTypedWrite(row, "", item, "add")
	if !typed || why != row.TypedWhy {
		t.Fatalf("settingsTypedWrite(%s, add) = %v %q, want true and the row's own sentence", row.Key, typed, why)
	}
	command := "fugaro settings set verifier_accounts --add " + item + " --layer local"
	// The gate's verdict for an edit it admitted: a managed project whose gate
	// stands (initflow.Managed.Removes).
	standing := initflow.Managed{Managed: true, Admitted: true}
	path, lc := settingsEditFixture(t)
	t.Setenv("CLAUDECODE", "1")
	edit := func(typed bool) settingsEdit {
		return settingsEdit{
			Path: path, Old: []byte("a: 1\n"), New: []byte("a: 2\n"),
			What:  "add " + item + " to verifier_accounts",
			Typed: typed, TypedWhy: why, Managed: standing, Command: command,
		}
	}
	cmd := NewRootCmd()
	var out strings.Builder
	cmd.SetOut(&out)
	err := applySettingsEdit(cmd, lc, edit(typed))
	if err == nil {
		t.Fatal("a row-typed --add ran in a coding agent's session with the gate standing")
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit %d, want a user error: %v", ExitCode(err), err)
	}
	if !strings.Contains(err.Error(), "CLAUDECODE") || !strings.Contains(err.Error(), command) {
		t.Errorf("the refusal does not name the marker and the command to run at a terminal: %v", err)
	}
	if !strings.Contains(out.String(), "+ a: 2") {
		t.Errorf("the refusal does not print the diff:\n%s", out.String())
	}
	if got := readFileString(t, path); got != "a: 1\n" {
		t.Errorf("the refused write changed the file:\n%s", got)
	}

	// The same edit with the classification cleared: the gate stands, so the
	// fence stands down and the write lands. It is this half that says the
	// refusal above came from the flag and not from the session's own rule.
	cmd = NewRootCmd()
	out.Reset()
	cmd.SetOut(&out)
	if err := applySettingsEdit(cmd, lc, edit(false)); err != nil {
		t.Fatalf("an untyped edit under a standing gate was refused: %v\n%s", err, out.String())
	}
	if got := readFileString(t, path); got != "a: 2\n" {
		t.Errorf("the untyped edit did not land (%q), and a standing gate is what lets one through:\n%s", got, out.String())
	}
}

// TestSettingsUnsetAgentSessionWithYesIsRefused: the fence is the write path's
// and not `set`'s — `unset` meets the same refusal — and the removal of a
// ceiling is the class AG3 keeps, because it hands the decision back to a looser
// layer exactly as raising the cap does (D3425 as amended). The loop is over
// agentenv.Markers itself, and nothing is written under any of them.
func TestSettingsUnsetAgentSessionWithYesIsRefused(t *testing.T) {
	for _, marker := range agentenv.Markers {
		t.Run(marker, func(t *testing.T) {
			noTerminal(t) // every one of the six is an agent's session with no terminal
			settingsWriteHome(t)
			path := settingsWriteCheckout(t, settingsRepoYAML("budget:\n  per_run_usd: 10\n"))
			before := readFileString(t, path)
			t.Setenv(marker, "1")

			out, _, err := execute(t, "settings", "unset", "budget.per_run_usd", "--layer", "repo")
			if err == nil {
				t.Fatal("a coding agent's session removed a ceiling")
			}
			if ExitCode(err) != ExitUserError {
				t.Errorf("exit %d, want a user error: %v", ExitCode(err), err)
			}
			if !strings.Contains(err.Error(), "budget.per_run_usd") || !strings.Contains(err.Error(), "hands the decision back") {
				t.Errorf("the refusal does not say which ceiling it refuses to remove: %v", err)
			}
			if !strings.Contains(out, "-   per_run_usd: 10") {
				t.Errorf("the refusal does not print the diff:\n%s", out)
			}
			if readFileString(t, path) != before {
				t.Error("the file changed in a coding agent's session")
			}
		})
	}
}
