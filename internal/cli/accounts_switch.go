package cli

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// This file is `fugaro accounts switch FROM TO`: the one command that moves
// every key of this machine's config that NAMES one account as a choice to
// another. The owner's own switch took nine hand edits —
// crafts.<craft>.access (four), default_claude_account and
// stages.<stage>.claude_account (two) — followed by `fugaro update`, and an
// update after an edit is the second step the HARD RULE forbids. The rewrite and
// the converge are one command here.

// accountsSwitchOptions are the flags `accounts switch` takes. There is no
// --json and no flag that carries a value: the whole output is the diff, the
// keys and the block a person reads.
type accountsSwitchOptions struct {
	dryRun bool
}

func newAccountsSwitchCmd() *cobra.Command {
	var o accountsSwitchOptions
	cmd := &cobra.Command{
		Use:   "switch FROM TO",
		Short: "Move every key of this machine's config that names FROM as an account choice to TO",
		Long: `Move every key of this machine's local project config that names FROM as an
account choice to TO, and converge this installation on the config it writes.

The keys are the whole of what may name an account as a choice:

  default_claude_account
  stages.<stage>.claude_account

A craft's access is not one of them: which credential a craft's calls go out on
is the project's routing table now, so a switch leaves that key where it is and
names the command that moves it — ` + "`fugaro routing set`" + `, with a subscription
account in a pool first (` + "`fugaro accounts pool add --shared`" + `).

Nothing else in the file is touched: the claude_accounts block keeps both names
and the credentials block keeps both credentials, so both accounts stay declared
and a switch takes no token away.

TO must already be declared here — an account of the claude_accounts block,
never a pool.

FROM may be a declared account or the default account (the unsuffixed
claude-oauth-token secret). It may not be a pool or one of a pool's members:
a pool is walked inside a run, at the stage boundary, and a switch may not
re-resolve what a run spends mid-stage.

Then it converges, in the same command and after the write: the policy node, the job set and this checkout's
repository root, through the stages fugaro update runs.

A run already in flight keeps the account its launch resolved: nothing here
rewrites a record, a ledger or a counter (docs/design/update-in-flight.md), and
a stage already going spends the credential it started with.

--dry-run prints the keys the switch would rewrite, and the diff of the file it
would write, and writes nothing.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAccountsSwitch(cmd, args[0], args[1], o)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&o.dryRun, "dry-run", false, "print the keys the switch would rewrite and write nothing")
	return cmd
}

func runAccountsSwitch(cmd *cobra.Command, from, to string, o accountsSwitchOptions) error {
	command := accountsSwitchCommand(from, to)
	sel, lc, err := settingsSelection()
	if err != nil {
		return err
	}
	// A switch decides which account this project's stages spend, which is the
	// project's business — so it is declared by
	// a project admin and by nobody else, exactly as `accounts add` declares an
	// account.
	if err := accessGateProject(cmd.Context(), lc, nil, "nothing was written", "switching a model account"); err != nil {
		return err
	}
	if err := accountsSwitchRefusals(lc, from, to); err != nil {
		return err
	}
	keys := accountsSwitchPlan(lc, from)
	if len(keys) == 0 {
		accountsSwitchRetiredLines(cmd, lc, from)
		fmt.Fprintf(cmd.OutOrStdout(), "no change: no key of this config names %s as an account choice\n", pluginwire.Printable(from))
		return nil
	}
	old, err := settingsReadDocument(settingsTarget{kind: settingsDocLocal, path: sel.Path})
	if err != nil {
		return err
	}
	next, err := accountsSwitchEdit(old, keys, from, to)
	if err != nil {
		return err
	}
	after, err := localcfg.Parse(next)
	if err != nil {
		return userErr("the local config this would write does not read back: %v", err)
	}
	after.FillLike(lc)
	accountsSwitchLines(cmd, keys, from, to)
	accountsSwitchRetiredLines(cmd, lc, from)
	if o.dryRun {
		fmt.Fprintf(cmd.OutOrStdout(), "%s\n%s\ndry run: nothing was written; run `%s` to write %s and converge\n",
			sel.Path, settingsEditDiff(old, next), command, sel.Path)
		return nil
	}
	// A switch is a pick an agent's session makes now (D3425 as amended, AG3):
	// it names which declared account the keys point at, and both accounts stay
	// declared with their credentials, so nothing is entered and nothing is
	// spent that the project did not already hold.
	if err := applySettingsEdit(cmd, lc, settingsEdit{
		Path:       sel.Path,
		Old:        old,
		New:        next,
		What:       accountsSwitchWhat(keys, from, to),
		Kind:       settingsDocLocal,
		Command:    command,
		AgentWrite: true,
		AgentAimed: accountsAimedAtTheInstallation,
	}); err != nil {
		return err
	}
	return accountsSwitchConverge(cmd.Context(), cmd, after, next, old, sel.Path, from, to, len(keys))
}

// accountsSwitchKey is one key the switch rewrites: the path the editor is given,
// and the spelling a person reads. A repository names no account of its own any
// more (D3806), and a profile none either (job-model P5), so neither is a key of
// this plan.
type accountsSwitchKey struct {
	key  string
	path []string
}

// accountsSwitchPlan is every key of the config that names from as an account
// choice, in the order the file writes its blocks: the default, then the stages.
//
// A craft's access is not a key of this plan (MG4 of
// docs/model-credentials-routing/implementation-plan.md): the project's routing
// table says which credential a craft's calls go out on, so this command may not
// rewrite the key, and accountsSwitchRetiredCrafts is what names it for the
// person instead.
func accountsSwitchPlan(lc *localcfg.Config, from string) []accountsSwitchKey {
	var out []accountsSwitchKey
	if lc.DefaultClaudeAccount == from {
		out = append(out, accountsSwitchKey{key: "default_claude_account", path: []string{"default_claude_account"}})
	}
	for _, stage := range slices.Sorted(maps.Keys(lc.ClaudeAccountStages)) {
		if lc.ClaudeAccountStages[stage].ClaudeAccount != from {
			continue
		}
		out = append(out, accountsSwitchKey{key: "stages." + stage + ".claude_account", path: []string{"stages", stage, "claude_account"}})
	}
	return out
}

// accountsSwitchEdit is the file this run would write: each key taken over, one
// at a time, through yamledit.SetScalar, which is what every scalar writer here
// uses.
func accountsSwitchEdit(old []byte, keys []accountsSwitchKey, from, to string) ([]byte, error) {
	next := old
	for _, k := range keys {
		var err error
		if next, err = yamledit.SetScalar(next, k.path, to); err != nil {
			return nil, userErr("%s: %v", pluginwire.Printable(k.key), err)
		}
	}
	return next, nil
}

// accountsSwitchRefusals is the rule each of the two names breaks, asked before
// anything is read off the file, so that the refusals a person meets name the
// command that settles them.
//
// The refusals on FROM are one rule: this command moves the keys that
// NAME an account, and each names something else. A pool and a pool's
// member are walked inside a run, at the stage boundary: the members are chosen
// there, and a switch of a craft that names a pool would re-resolve what a run
// spends while the run is going, which is the one thing D2094's in-flight rule
// says nothing here may do.
func accountsSwitchRefusals(lc *localcfg.Config, from, to string) error {
	// Asked first: a pool named after its one account is left by the command
	// below, and an empty pool then stands in nobody's way (F18).
	if pool := accountsSwitchPoolNaming(lc, from); pool != "" {
		return userErr("pools.%s.members lists %s: run `fugaro accounts pool rm %s %s --shared`, then this switch again; nothing was written",
			pluginwire.Printable(pool), pluginwire.Printable(from), quoteWord(pool), quoteWord(from))
	}
	if slices.ContainsFunc(lc.Pools, func(p config.Pool) bool { return p.Name == from && len(p.Members) > 0 }) {
		return userErr("pools.%s is a pool, and a pool is a list of credentials whose members are chosen inside a run, at the stage boundary: pointing the craft that names it at one account would change which credential this project spends without changing the pool's own answer, and a run already going resolves its member from the node — point the craft at the account itself, or change the pool with `fugaro accounts pool add --shared` and `fugaro accounts pool rm --shared`; nothing was written",
			pluginwire.Printable(from))
	}
	// TO is a declaration this file already holds, never "default": the default
	// account is the unsuffixed secret, which no claude_accounts entry declares
	// and which therefore has no entry for the rule below to read.
	if _, declared := lc.ClaudeAccounts[to]; !declared {
		return userErr("%s is not a declared account: run `fugaro accounts add %s --shared`, then this switch again; nothing was written",
			pluginwire.Printable(to), pluginwire.Printable(to))
	}
	return nil
}

// accountsSwitchPoolNaming is the first pool, in the file's order, whose members
// name the account.
func accountsSwitchPoolNaming(lc *localcfg.Config, from string) string {
	for _, p := range lc.Pools {
		if slices.Contains(p.Members, from) {
			return p.Name
		}
	}
	return ""
}

// accountsSwitchLines is the one line per key the command prints before it
// converges: the key as the file spells it and the move it takes. It is what the
// owner's nine hand edits are replaced by, and --dry-run prints it and stops.
func accountsSwitchLines(cmd *cobra.Command, keys []accountsSwitchKey, from, to string) {
	w := cmd.OutOrStdout()
	for _, k := range keys {
		fmt.Fprintf(w, "%s: %s -> %s\n", k.key, pluginwire.Printable(from), pluginwire.Printable(to))
	}
}

// accountsSwitchRetiredLines is one line per craft whose access names FROM: the
// key this command may not move, and the two commands that move it (MG4).
//
// It is printed beside the plan rather than kept out of it, and in the plan's
// dry run as well: a switch whose config still holds the key would otherwise
// answer "no change" or "nothing else to run" over a craft that keeps spending
// the account the person asked to move off. The key is not inert — a run reads
// which credential a craft's calls go out on out of the routing table, and the
// key is what the update migrated that entry from — so the line says what
// governs now and names the write that changes it.
func accountsSwitchRetiredLines(cmd *cobra.Command, lc *localcfg.Config, from string) {
	for _, craft := range accountsSwitchRetiredCrafts(lc, from) {
		fmt.Fprintf(cmd.OutOrStdout(), "crafts.%s.access names %s and stays where it is: which credential a craft's calls go out on is the project's routing table now, so `fugaro routing set` writes it, and a subscription account goes in a pool first (`fugaro accounts pool add --shared`)\n",
			craft, pluginwire.Printable(from))
	}
}

// accountsSwitchRetiredCrafts is the crafts whose access names the account, in
// the config's own craft order.
func accountsSwitchRetiredCrafts(lc *localcfg.Config, from string) []string {
	var out []string
	for _, craft := range config.CraftNames {
		if lc.Crafts.Of(craft).Access == from {
			out = append(out, craft)
		}
	}
	return out
}

// accountsSwitchCommand is the command a refusal prints for the person to run at
// their own terminal: the same edit, spelled whole, because nothing they type
// inside a session is remembered.
func accountsSwitchCommand(from, to string) string {
	return "fugaro accounts switch " + quoteWord(from) + " " + quoteWord(to)
}

// accountsSwitchWhat is the sentence this run prints before the write: which
// keys move and what a launch after it resolves, so whoever reads the run knows
// what changes and what does not.
func accountsSwitchWhat(keys []accountsSwitchKey, from, to string) string {
	names := make([]string, 0, len(keys))
	for _, k := range keys {
		names = append(names, k.key)
	}
	return fmt.Sprintf("switch %d %s of this machine's config from %s to %s (%s); the claude_accounts block and the credentials block are left alone, so both accounts stay declared; publish the policy node and deploy the job set from the config this writes (new launches only: a run in flight keeps the account its launch resolved)",
		len(keys), accountsSwitchKeyWord(len(keys)),
		pluginwire.Printable(from), pluginwire.Printable(to), strings.Join(quoteKeys(names), ", "))
}

// accountsSwitchKeyWord keeps that sentence's grammar right for the one-key and
// the several-key case alike.
func accountsSwitchKeyWord(n int) string {
	if n == 1 {
		return "key"
	}
	return "keys"
}

// accountsSwitchDoor is the verb this command's own converge runs under: the
// door accountsAddRunStages names on every line it prints, and one of the two
// facts initOptions.ownerHand reads to tell a run that IS the owner's hand at
// their terminal from one that is not (D2097).
const accountsSwitchDoor = "accounts switch"

// accountsSwitchConverge is the publish and the deploy, through `accounts add`'s
// own runner over the registered stages (accountsAddRunStages), : the node has to carry the account the keys now name,
// and the job set has to mount that account's token, whichever command moved
// them.
func accountsSwitchConverge(ctx context.Context, cmd *cobra.Command, after *localcfg.Config, wrote, before []byte, path, from, to string, keys int) error {
	run := stepRunFor(cmd, "accounts-switch", cmd.ErrOrStderr())
	defer run.close()
	stages, held, err := accountsAddRunStages(ctx, cmd, run, after, path, wrote, before, accountsSwitchDoor)
	if err != nil {
		return err
	}
	// The block the node carries is read back off the node, as `accounts add`'s
	// is: this command's last line says there is nothing left to run, and a line
	// claiming a member the node does not carry would be the one sentence it may
	// not print.
	members, why := accountsChoiceNode(ctx, after)
	accountsSwitchReport(cmd, stages, from, to, keys, members, why, held)
	return nil
}

// accountsSwitchReport is the command's answer: the move and its size, the
// members the node now carries, and the one line that says what is left — which
// is nothing, or `fugaro update` where the fence held.
func accountsSwitchReport(cmd *cobra.Command, stages map[string]initflow.StageResult, from, to string, keys int, members map[string]string, why string, held bool) {
	w := cmd.OutOrStdout()
	row := func(label, value, rest string) {
		fmt.Fprintf(w, "%-10s%-18s%s\n", label, pluginwire.Printable(value), rest)
	}
	row("switch", from, fmt.Sprintf("-> %s in %d %s", pluginwire.Printable(to), keys, accountsSwitchKeyWord(keys)))
	row("publish", "policy node", accountsChoicePublishLine(stages[initflow.Policy], members, why))
	if held {
		fmt.Fprintln(w, accountsUpdateLeftLine)
		return
	}
	fmt.Fprintln(w, accountsSwitchLastLine(from, to))
}

// accountsSwitchLastLine is the command's last line: the thing the owner does
// next, which is nothing. What it says about a run already going is the half of
// D2094 the owner needs — a switch moves NEW launches, and a run in flight keeps
// the account its launch resolved — and it is the same rule the help states.
//
// It claims the account-choice keys and never "every key": a craft's access
// names the account too, this command may not move it (MG4), and the line above
// this one is where a person is told which crafts those are.
func accountsSwitchLastLine(from, to string) string {
	return fmt.Sprintf("Nothing else to run: every account-choice key that named %s now names %s, so new launches choose it; a run already going keeps the account its launch resolved.\n",
		pluginwire.Printable(from), pluginwire.Printable(to))
}

// accountsChoiceNode reads the published node's account-choice members back: what
// each of them resolves to now, which is what a new launch reads. why says why
// the node could not be read, and is "" when it was.
func accountsChoiceNode(ctx context.Context, lc *localcfg.Config) (map[string]string, string) {
	_, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return nil, oneLine(err.Error())
	}
	_, found, raw, err := readPolicyNode(ctx, db, lc)
	switch {
	case err != nil:
		return nil, oneLine(err.Error())
	case !found:
		return nil, "nothing is published at " + projectpolicy.PathShared()
	}
	p, err := publishedPolicyOf(raw, found)
	if err != nil {
		return nil, oneLine(err.Error())
	}
	return policyAccountValues(p), ""
}

// accountsChoicePublishLine is what the published node's account-choice members
// now resolve to, read back from the node. A stage that was skipped prints its
// own reason, and a node that could not be read prints the reader's.
func accountsChoicePublishLine(st initflow.StageResult, members map[string]string, why string) string {
	switch {
	case st.State == initflow.Skipped:
		return "skipped: " + oneLine(st.Detail)
	case why != "":
		return "not read: " + why
	case len(members) == 0:
		return "no account-choice member: no key of this config names an account, so the node carries none"
	}
	keys := slices.Sorted(maps.Keys(members))
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+" = "+pluginwire.Printable(members[k]))
	}
	return strings.Join(parts, "; ")
}

// accountsAimedAtTheInstallation is settingsEdit.AgentAimed for the accounts
// doors, which are the ones this fact is true of by construction: they take
// neither --config nor --project (settingsSelection), so the file they write is
// the config the installation resolved rather than one a session named, and the
// lift AG3 gives them is the project's own (settingsWrite.go's AgentAimed).
// settingsAimedAtTheProject is the answer for the doors that CAN aim (settings,
// rigor), where a session-chosen path is a session-chosen project.
const accountsAimedAtTheInstallation = true

// ownerHand is whether this run's own command already IS the hand that made the
// account choice its publish carries: `fugaro accounts switch`. The command typed is that
// confirmation, and the typed name the publish asks of every other door would
// be a second one for the same decision — which the no-prompt policy does not
// have (D1540, F10).
//
// D2097 read that hand as the owner's at their own terminal, because the
// command refused a coding agent's session before they read anything. It does
// not refuse it any more (D3425 as amended, AG3): picking which declared account
// spends is a session's decision now, and a typed name a session cannot type
// would refuse the publish of the very write AG3 lifted. Its scope is the
// account-choice widening (policyMigration.accountChoiceOnly, and cutToNamed
// with no terminal), and a ceiling raised in the same publish keeps the
// owner's own name (D846).
func (o *initOptions) ownerHand() bool {
	return o.door == accountsSwitchDoor
}

// leavesRemovals is whether this run leaves every removal of the installation
// root to `fugaro update`: an accounts command never destroys (D5030).
func (o *initOptions) leavesRemovals() bool {
	switch o.door {
	case accountsAddDoor, accountsRmDoor, accountsSwitchDoor:
		return true
	}
	return false
}

// quoteKeys backticks each key of a refusal, so the sentence a person reads
// separates the keys it is about from the prose around them.
func quoteKeys(keys []string) []string {
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, "`"+k+"`")
	}
	return out
}
