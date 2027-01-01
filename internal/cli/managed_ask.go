package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// managed_ask.go is `--ask`, the symmetric half of `--yes` (the owner's rule of
// 2026-11-04): --yes is the flag of a project that is NOT managed, where the
// default is a prompt and the flag answers it, and --ask is the flag of one
// that IS managed, where the default is no prompt and the flag puts the prompts
// back. It is the whole of the flag's behaviour, in one place, because the same
// three answers are given by every command in the managed set and a second copy
// of them per command is a second thing to keep in step.
//
// The two things this file does NOT decide, and why:
//
//   - What the gate admits. --ask never reaches the gate's own read, admit or
//     record: those are made exactly where they were before (M6's helper,
//     update_managed.go, image_refresh_managed.go, settings_managed.go,
//     accounts_managed.go), and the flag is read after the admit and answers
//     only a question about prompts. A step the gate refuses is refused before
//     any of this runs, in the gate's own sentence.
//   - What the confirmation is. The flag's only effect on a step is through
//     initflow.Conditions.Ask, which GateStandsIn answers false to: the step
//     falls back to the confirmation the run would have had if the project were
//     not managed, which is that step's own prompt and its own words (the
//     project's name typed, a per-build confirmation, a y/N).
//
// The refusal is a refusal and not a fallback (initflow.AskRefusal): a managed
// project's --ask where nobody can answer refuses the run, and it does NOT let
// the gate's verdict stand in instead. Falling back would be the flag's own
// contradiction — the owner asked to be asked — and it would be the one path in
// this program where a flag silently proceeds.

// askFlags is one command's --ask as it reaches the gate. It is a struct rather
// than a bool because the callers take the same shape, and because a second
// word beside it — the --yes T11 removed — would be read with it.
type askFlags struct {
	ask bool
	// values is whether this run's --ask also turns on value entry: `fugaro
	// update`'s door alone (D3347, R18), where the flag asks for the
	// repositories' missing secret values at the owner's own terminal even in a
	// project the marks did not answer "managed" for. Every other command
	// leaves it false, so the flag keeps AskUnmanaged's no-op there.
	values bool
}

// askDecide is the whole of what --ask does once the marks have been read: the
// line the run prints, or the refusal (initflow.AskDecision is the rule; this
// is its printing). managed is what the read answered — the gate helper's own
// value in each command, false for a project that is not managed, for a mark
// that could not be read and for a command that read nothing at all, which are
// one answer to every caller.
//
// A run that did not pass the flag prints nothing and decides nothing, so a
// command can call this on every path without asking whether the flag is set.
func askDecide(out io.Writer, f askFlags, managed bool, c initflow.Conditions) error {
	if !f.ask {
		return nil
	}
	line, refusal := initflow.AskDecision(c, managed, f.values)
	if refusal != "" {
		return userErr("%s", refusal)
	}
	// An empty line is a real answer on the one row that has one: the update
	// door's --ask at a session with no terminal to ask a value at, where the
	// stage leaves its own lines instead of a word from the flag.
	if line == "" {
		return nil
	}
	fmt.Fprintln(out, line)
	return nil
}

// askConfirm is the one confirmation a command may still ask, and the flag is
// the whole of it: without --ask nothing is read and nothing is printed, and
// the step proceeds — that is the policy's own answer to a step that used to
// ask, and the budgets, the gate and the refusals that stay are what bound it.
// The caller therefore calls this on every path and does not look the flag up
// itself, so no path can quietly keep its own prompt.
//
// Where the flag IS passed and nobody can answer it — a coding agent's session,
// --json, --non-interactive, or no terminal on the input — it refuses in
// initflow.AskRefusal's own sentence, which is the same one the run gives for
// the same session: a confirmation nobody can answer is a refusal and never a
// silent proceed, and it is reached without touching stdin, which is what keeps
// a prompt nobody can answer from becoming a wait nobody can end.
//
// A "no" is an answer and not an error: the caller gets false and owns the
// sentence that follows it. The question is printed as it is given, so it ends
// in its own "?" and carries no "[y/N]" of the caller's.
func askConfirm(cmd *cobra.Command, question string) (bool, error) {
	f := askFlags{ask: boolFlag(cmd, "ask")}
	if !f.ask {
		return true, nil
	}
	return askAtTerminal(cmd, question, initflow.AskRefusal)
}

// askAtTerminal is the package's one read of a y/N confirmation: the session
// check that refuses before stdin is touched, the question, and the yes. It is
// what askConfirm is built on rather than a body of its own, so the flag's
// helper and `fugaro issue submit --ask` share one read (T1: the --ask logic is
// extended, not duplicated) and the policy's single exemption is a single site.
//
// refusal is the caller's own sentence for a session that cannot answer it, and
// it is a parameter because the two callers' sessions are different questions:
// the managed confirmations pass initflow.AskRefusal, which is about the gate
// that stood in for them, and `issue submit` passes its own line (F24) because
// it has no gate and refuses on what the filing needs instead. The rule the
// sentence is read by is initflow's in both cases — a prompt nobody can answer
// is a refusal and never a silent proceed — and the read stays here either way.
func askAtTerminal(cmd *cobra.Command, question string, refusal func(initflow.Conditions) string) (bool, error) {
	if err := askAllowed(cmd, refusal); err != nil {
		return false, err
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "%s [y/N]: ", question)
	line, err := readConfirmLine(cmd.InOrStdin())
	if err != nil && !errors.Is(err, io.EOF) {
		return false, userErr("reading the confirmation: %v", err)
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		noteIDETerminalCmd(cmd, out)
		return true, nil
	}
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[answeredNo] = "true"
	return false, nil
}

// askAllowed refuses a session nobody can answer a question in, without reading
// stdin.
func askAllowed(cmd *cobra.Command, refusal func(initflow.Conditions) string) error {
	c := askConditions(cmd, boolFlag(cmd, "json"), boolFlag(cmd, "non-interactive"))
	if c.Agent != "" || c.NonInteractive || c.JSON || !c.Terminal {
		return userErr("%s", refusal(c))
	}
	return nil
}

// askNumber is --ask's read of one row of a list of n: 0 is an empty answer.
// A number off the list is refused and not asked again.
func askNumber(cmd *cobra.Command, question string, n int, refusal func(initflow.Conditions) string) (int, error) {
	if err := askAllowed(cmd, refusal); err != nil {
		return 0, err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s: ", question)
	line, err := readConfirmLine(cmd.InOrStdin())
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, userErr("reading the number: %v", err)
	}
	if line = strings.TrimSpace(line); line == "" {
		return 0, nil
	}
	i, err := strconv.Atoi(line)
	if err != nil || i < 1 || i > n {
		return 0, userErr("nothing was written: %s is not a number on the list", cutRunes(safetext.Field(line), 40))
	}
	return i, nil
}

// answeredNo marks a command one of whose --ask questions was answered no.
const answeredNo = "fugaro.answered-no"

// askConditions is the session a command's --ask is decided under, for a
// command that does not hold an initRun: its own stdin, its own --json and
// --non-interactive, and the marker of the session it runs in. It is the same
// set of facts initflow.Conditions holds for the converge
// (initRun.conditions), read from the command the caller already has so the two
// cannot disagree.
func askConditions(cmd *cobra.Command, json, nonInteractive bool) initflow.Conditions {
	return initflow.Conditions{
		Terminal:       stdinIsTerminal(cmd.InOrStdin()),
		JSON:           json,
		NonInteractive: nonInteractive,
		Agent:          agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())),
	}
}
