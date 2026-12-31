package cli

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// This file is the local-config half of `fugaro accounts add`: the name and
// the one sentence it prints. It writes the account's own entry, and nothing
// else — the secret and the converge
// are the second half. The edit is internal/yamledit's and the write is the
// settings commands' shared helper, so this command asks for the same kind of
// change in the same words (D847), and a file this Fugaro cannot read back is
// never written (spec §2.3).

// accountsAddOptions are the flags `accounts add` takes. There is no --json
// and no flag that carries a value: the whole output is a diff a person reads
// (spec §2.1).
type accountsAddOptions struct {
	// typ is --type: the credential type this command declares the name AS.
	// Left out, the name is declared in claude_accounts alone, which is what
	// this command has always written; given, the credentials entry is written
	// beside it, which is what makes the name a typed credential a pool may
	// list as a member (config.ValidatePools: a member names a credential of
	// the document that defines the pool, or the built-in vertex).
	typ string
	// pool is --pool: the pool the token is put in. A pool of one is what a
	// lone token is (PL2, D3176), so this is the flag that keeps a new
	// subscription token in one from the start, and it joins the pool it names
	// when the config already defines one.
	pool string
	// shared is --shared: the account is declared in the project's config, today's
	// behaviour. Without it the token is stored in the caller's OWN container
	// through the intake and joins a pool of theirs at the installation's
	// credentials service (D4761); no config is written.
	shared bool
	claude bool
	yes    bool
	// ask is --ask (the owner's rule of 2026-11-04, and --yes's symmetric
	// half): in a project whose marks say it is managed the declaration and
	// the converge below are written on the gate's verdict with no prompt, and
	// the flag asks the y/N this file has always asked instead. Unmanaged, it
	// says so and changes nothing; a session that could not answer refuses
	// (managed_ask.go). It is refused beside --yes.
	ask bool
	// project is --project: whose project gets the token, whatever the default.
	project string
}

func newAccountsAddCmd() *cobra.Command {
	var o accountsAddOptions
	cmd := &cobra.Command{
		Use:   "add NAME",
		Short: "Declare a named Claude account",
		Long: `Store a Claude token of your own and put it in your pool (--pool, default mine,
created if missing). It is served to the runs you launch and to nobody else, and
writes no config. Run it at your own terminal: an agent's session is refused.

With --shared, declare a named Claude OAuth account in this project instead, and
converge the installation on it.

It declares claude_accounts.<name>. The account serves every repository the
project admits (allow_repos), through the credentials service.

--type declares the name as a typed credential as well, in this prefix's
credentials block: the entry that lets a pool list the name as a member
(fugaro accounts pool add --shared NAME MEMBER...). claude-oauth is the type this command's token step
serves; openrouter and anthropic are the two key types, and a key is read the
same way the token is — from stdin, or at the hidden prompt on your terminal —
and served by the credentials service. An openrouter key is served by the credentials
service through providers.<name>, which must already be declared: the key is
entered once for the project under provider-key--<provider>, and providers.<name>
carries the address and auth a routed call is served with. An OpenRouter model
gets its route with fugaro models add <model id>. An anthropic key is stored
under the credential's own derived secret name (credential-<name>-key). vertex
is built in and is never defined, and the two types the spec lists as future
work are refused in words that say so. Without the flag a name no credential
holds is declared claude-oauth.

--pool NAME puts the token in the named pool: the pool is declared with this
account's credential as its one member where the config defines no pool of that
name, and the credential joins the members the pool already has where it does.
A pool declared here is the project's (principal project, no owner), so every
run is served from it; a pool joined is left as it was.
A subscription token lives in a pool (a single token is a pool of one), and a
pool is what a craft's access, a launcher's designation and a run's --pool name,
so this is the flag that makes a new account usable by them. Without it a
subscription token is put in a pool of one named after the account, and a key
credential is put in none. It is refused for a key credential — a key
credential is not a subscription token, and no pool walks one — and it is
refused for a name a credential of this config already holds, because a craft's
access names a credential or a pool and does not say which: the two may share a
name only where the pool is that credential's own pool of one, and any other
pool of that name must be called something else.

Then it converges, in one command and behind the one sentence it prints: the
value is stored project-wide as a new version of the secret the name derives
(the account's own Claude OAuth token, or, with --type, the credential's own
key), the account's broken mark is cleared, and the publisher, the job set and
this checkout's repository root are converged — the same stages fugaro update
runs, invoked here rather than forked. It ends on the line that says what is
left: a fugaro run, or fugaro update where converging the installation would
remove something, which this command never does.

--claude runs Anthropic's own claude setup-token on your own terminal first,
so the login is the one you would have run yourself: it gets your stdin, stdout
and stderr, and fugaro reads none of what it prints. The token is then read at
the hidden prompt below, exactly as it is without the flag — that prompt is the
only source of the value, so a login you cancelled or that failed costs one
paste rather than the command. A login that failed stores nothing and still
leaves you the prompt.

Run it at your own terminal. This command stores the token itself, so in a
project whose marks say it is managed the token is written for YOU and nobody
else: before the token prompt it says that a job on any admitted repository can
read it. Nothing is asked — the terminal is what makes a run yours, and no flag
stands in for one — so a pipe and a run with no terminal are refused before a
byte is written. A coding agent's session is refused on a managed project.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return inProject(cmd, runAccountsAdd(cmd, args[0], o))
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.project, "project", "", "the Fugaro project that gets the token (default: as `fugaro run` selects it; with --shared, as other settings writes do)")
	f.BoolVar(&o.claude, "claude", false, "run Anthropic's own claude setup-token login on this terminal first, then paste the token at the hidden prompt")
	f.StringVar(&o.typ, "type", "", "declare the name as a typed credential too, so a craft or a pool may spend it: claude-oauth (this command's OAuth token step), or a key type (openrouter or anthropic), whose value is read the same way and stored under the credential's own derived secret name (without it, a name no credential holds is declared claude-oauth)")
	f.StringVar(&o.pool, "pool", "", "put the token in the named pool (your own, default mine; with --shared, the project's): declare the pool, the project's, with this account's credential as its one member, or join the members it already has. Refused for a key credential; without the flag a subscription token goes in a pool of one named after the account, and a key credential in none. The name may not be one a credential of this config holds, unless the pool walks that credential alone")
	f.BoolVar(&o.shared, "shared", false, "declare the account in the project's config, served to every admitted run, instead of keeping the token in a pool of your own. --type, --ask and --yes need it")
	f.BoolVar(&o.ask, "ask", false, "in a project whose marks say it is managed, ask the confirmation this declaration would otherwise get instead of writing on the gate's verdict: a managed project asks nothing by default, and this is the flag that puts the question back. Refused where nobody can answer it (a coding agent's session, a pipe); a no-op with a sentence in a project that is not managed")
	return cmd
}

// runAccountsAdd is the order spec §2.2 forces: everything that can refuse
// does, before the file is read for the write at all.
func runAccountsAdd(cmd *cobra.Command, name string, o accountsAddOptions) error {
	// The name is a DEFINITION and not a reference: the definition's rule is
	// ValidateClaudeAccounts', whose sentences are the ones the loader prints
	// for the same name in the file, so the two cannot part company. It is the
	// definition's and not ValidClaudeAccountRef's because that one answers ""
	// for "default", which is a legal reference and an illegal thing to define.
	if ps := config.ValidateClaudeAccounts(map[string]config.ClaudeAccount{name: {}}); len(ps) > 0 {
		return userErr("%s", ps[0].Message)
	}
	// --type is a DEFINITION's type, so the block's own rule judges it
	// (config.ValidateCredentials): the sentence for a type that does not ship,
	// for the built-in vertex and for an empty or unknown type is the one the
	// loader prints for the same entry in the file, so the two cannot part
	// company. The three types it admits are the three this command can store a
	// value for: the Claude OAuth token of the account below, and the key of
	// the two types whose value lands under the credential's own derived name
	// (accountsAddSecretName, MC22).
	if o.typ != "" {
		if ps := config.ValidateCredentials([]config.Credential{{Name: name, Type: o.typ}}); len(ps) > 0 {
			return userErr("%s", ps[0].Message)
		}
	}

	if o.shared {
		poolOf := o.pool
		if poolOf == "" {
			poolOf = name
		}
		if err := poolMineRefusal(poolOf); err != nil {
			return err
		}
	} else if err := accountsAddSharedOnly(o); err != nil {
		return err
	}
	// A pool of one's own is the other document entirely (PL9): nothing below is
	// written for it — no config, no credential, no admission — so it is answered
	// here, before the selection of a local config to write and the gate that
	// guards a project-wide declaration, because it is exactly the act a
	// NON-admin member makes.
	if !o.shared {
		return runAccountsAddPersonal(cmd, name, o)
	}
	// --project skips the selection's checkout check, and this stores a token.
	// An unreadable fugaro.yaml names no project: carry on.
	if o.project != "" {
		if co, err := resolveCheckout(cmd.Context(), ""); err == nil && co != nil && co.Project != "" && co.Project != o.project {
			return userErr("this checkout belongs to project %s; --project says %s",
				pluginwire.Printable(co.Project), pluginwire.Printable(o.project))
		}
	}
	sel, lc, err := settingsAimedSelection(settingsWriteOptions{project: o.project})
	if err != nil {
		return err
	}
	// Declaring the old name would silently move every key that still means
	// the alias's target.
	if lc.AliasTarget(name) != name {
		return userErr("%s is a retired account alias: run fugaro update first, then add it; nothing was written", pluginwire.Printable(name))
	}
	// An account is the project's — what it may be mounted for is a
	// project-wide list (F19) — so it is declared by a project admin and by
	// nobody else, an admin of every enrolled repository included.
	if err := accessGateProject(cmd.Context(), lc, nil, "nothing was written", "declaring a model account"); err != nil {
		return err
	}
	// --type DECLARES an entry; it never retypes one. A name the config already
	// defines with another type is the owner's own definition — what this
	// command adds beside it is the account, and the entry is not its to
	// rewrite. Retyping through this command is not one edit either: every pool
	// that lists the name would be served on the other tier (for claude-oauth,
	// into the subscription switch of D1622), the sentence above would read as
	// a plain declaration, and `accounts rm` would afterwards read the entry as
	// the account's own (accountsRmTyped) and remove a definition this command
	// never wrote. The owner retypes it in the file, where a type is a decision.
	if o.typ != "" {
		if cur := accountsAddCredentialType(lc, name); cur != "" && cur != o.typ {
			return userErr("credentials.%s is already defined as %s; nothing was written — this command declares a credential, and retyping one here would serve every pool that lists the name on the new type; change its type in the file",
				pluginwire.Printable(name), pluginwire.Printable(cur))
		}
	}
	// An untyped add of a name no credential holds is a claude-oauth add
	// (D4468): the token this command stores is a Claude OAuth token, and a
	// token in no credential and no pool is one no routed call is served by.
	declType, newCredential := o.typ, accountsAddCredentialType(lc, name) == ""
	if declType == "" && newCredential {
		declType = config.CredentialTypeClaudeOAuth
	}
	typ := accountsAddSecretType(lc, name, declType)
	// --pool, decided here with the type because the two go together: a pool
	// walks a subscription token, so a name that is not a claude-oauth
	// credential is one no pool may hold, and the member the pool is written
	// with is the credential entry this run declares (or the config already
	// declares) under the account's own name. A pool and a credential share one
	// namespace — a craft's access names one of them and does not say which —
	// and the one collision the loader admits is the pool of one named after its
	// only member (D3176), which is why the DEFAULT below can be the account's
	// own name and why every other collision is still refused. A name is what a
	// person typed, so the refusal quotes it.
	poolName := ""
	if o.pool != "" {
		if typ != config.CredentialTypeClaudeOAuth {
			return userErr("--pool %s: a pool walks subscription tokens, and %s is a %s credential, whose value a run sends as a provider key: pass --type claude-oauth, or drop --pool; nothing was written",
				pluginwire.Printable(o.pool), pluginwire.Printable(name), pluginwire.Printable(typ))
		}
		poolName = o.pool
		if held := accountsAddPoolNameHeld(lc, name, declType, poolName); held != "" {
			return userErr("--pool %s: a credential of this config holds that name, and this pool would walk more than that credential alone — a craft's access names a credential or a pool and does not say which, so the two may share a name only where the pool is that credential's own pool of one. Name the pool with --pool and a name no credential holds, or list it alone; nothing was written",
				pluginwire.Printable(held))
		}
	} else if _, rotating := lc.ClaudeAccounts[name]; typ == config.CredentialTypeClaudeOAuth && (!rotating || newCredential) {
		// The default PL2 gives every NEW subscription token: a pool of one named
		// after the account (D3176). A rotation writes none and clears no pending
		// removal (the owner's ruling of 2026-11-25): a pool the owner removed on
		// purpose must not come back with a token replace; an account declared
		// with no credential gets its first one here, and its pool with it. A pool is what a craft's access, a
		// launcher's designation and a run's --pool name, so a token left out
		// of one is a token no launcher can name. The name is the account's own
		// because that is what a person types, and the loader admits the
		// collision: the pool's only member is the credential of its own name.
		poolName = name
	}
	// --claude is refused for a key credential, and it is refused for the VALUE
	// and not for the terminal: the login is Anthropic's, run so that the token
	// pasted at the hidden prompt below is the one it just printed
	// (accounts_add_login.go). Against a key credential that token is not the
	// credential's — the value here is the key its provider issued — so the run
	// would store a Claude OAuth token under credential-<name>-key as if it were
	// that key, and neither the container nor the credential's own reader could
	// tell the two apart afterwards. The type is the resolved one and not the
	// flag's (accountsAddSecretType): a re-run of an account an earlier run
	// declared a key credential carries no --type and is refused here too.
	if o.claude && config.KeyCredentialType(typ) {
		return userErr("--claude runs Anthropic's own claude setup-token login and then stores the token it printed, and %s is a key credential (%s): the value this command stores for it is the key its provider issued, which would be replaced by the login's Claude token under %s, and nothing could tell the two apart afterwards. Run this again without --claude, and paste the key its provider issued at the same hidden prompt; nothing was written",
			pluginwire.Printable(name), pluginwire.Printable(typ), config.CredentialSecret(name))
	}
	old, err := settingsReadDocument(settingsTarget{kind: settingsDocLocal, path: sel.Path})
	if err != nil {
		return err
	}

	// A name the file already declares is left as it is.
	next := old
	if _, declared := lc.ClaudeAccounts[name]; !declared {
		if next, err = yamledit.SetEmptyMapping(next, []string{"claude_accounts", name}); err != nil {
			return userErr("claude_accounts.%s: %v", name, err)
		}
	}
	// The typed entry, on the same bytes: the name becomes a credential a
	// pool's members may list (D1621, D1631). With no --type it is written
	// only for a name no credential holds yet.
	if declType != "" {
		if next, err = yamledit.UpsertSeqItemByKey(next, []string{"credentials"}, "name", name,
			map[string]string{"type": declType}); err != nil {
			return userErr("credentials.%s: %v", pluginwire.Printable(name), err)
		}
	}
	// The pool of one, on the same bytes (PL2, D3176): a subscription token
	// lives in a pool, and a pool is what a craft's access and a launcher's
	// designation name. The pool a config already defines is joined rather than
	// rewritten — its own members and their order are the owner's — and a name
	// no pool holds is declared with this credential as its one member.
	if poolName != "" {
		members := []string{name}
		listed, exists := false, false
		for _, p := range lc.Pools {
			if p.Name != poolName {
				continue
			}
			exists = true
			listed = slices.Contains(p.Members, name)
			if !listed {
				members = append(slices.Clone(p.Members), name)
			}
			break
		}
		if !listed {
			if next, err = yamledit.UpsertSeqItemListByKey(next, []string{"pools"}, "name", poolName, "members", members); err != nil {
				return userErr("pools.%s.members: %v", pluginwire.Printable(poolName), err)
			}
		}
		// A new pool is the project's: its principal serves every run, and with
		// no owner it publishes as legacy-open. A pool that exists is the owner's.
		if !exists {
			if next, err = yamledit.UpsertSeqItemMapByKey(next, []string{"pools"}, "name", poolName, "principal",
				map[string]string{"kind": config.PrincipalProject, "id": lc.Name}); err != nil {
				return userErr("pools.%s.principal: %v", pluginwire.Printable(poolName), err)
			}
		}
		// A pool declared here is not a removed one, the same clearing
		// `accounts pool add` writes (F22): the record of an earlier removal has
		// the last word over the pools block when the node is published, so a
		// name left in it would take the pool this run declares off the node.
		// Nothing is removed where the record does not name the pool.
		if next, err = yamledit.RemoveListItemWithOptions(next, []string{"node_removals", "pools"}, poolName,
			yamledit.RemoveOptions{DropEmptyParents: true}); err != nil {
			return userErr("node_removals.pools: %v", err)
		}
	}
	// Read the edit back strictly before it is written: a file this Fugaro
	// cannot read is a file the next command of the owner's would refuse, and
	// the refusal belongs here, with nothing written.
	after, err := localcfg.Parse(next)
	if err != nil {
		return userErr("the local config this would write does not read back: %v", err)
	}
	// Unfilled, a repository whose provider only the project layer says would
	// drop out of the converge, taking the catalog check with it.
	after.FillLike(lc)

	// A name this file already defines is a rotation (spec §2.2 step 1): the
	// token written for it replaces the one in use, and the sentence says so. It is read from the config as it was, before the edit above.
	_, rotation := lc.ClaudeAccounts[name]
	what := accountsAddWhat(after, name, rotation, declType, poolName)
	command := accountsAddCommand(name, o.claude, o.typ, poolName) + projectArg(cmd)
	changed := yamledit.Changed(old, next)

	// D2217's fence, and it is asked here rather than left to the two gates
	// around this line. The access gate above answers before it opens anything
	// on an installation whose config names no budget database — it has no
	// roster to read there (accessJudge's own return) — and the managed gate
	// below reads its marks through a budget client whose failure it swallows,
	// being the managed gate and not the fence: a project that is not managed
	// is not the question it asks. Neither leaves a refusal here, so an
	// installation with no budget.rtdb_url would write this declaration and
	// meet the fence only at the cloud client the converge opens, with the file
	// already on disk.
	if err := requireManaged(cmd.Context(), cmd, lc); err != nil {
		return err
	}

	// The managed gate, before anything is screened or written
	// (accounts_managed.go; the managed plan's §2 accounts row): in a managed
	// project's coding agent's session it decides whether this declaration is a
	// step the session may write, and it refuses a widening and a token entry
	// here — before the login is screened and before the diff is shown — so a
	// refusal leaves the file exactly as it was. Everywhere else it answers the
	// zero Managed, which is every fence below unchanged.
	m, gate, err := accountsAddGate(cmd.Context(), cmd, lc, o, name, next)
	if err != nil {
		return err
	}
	// --ask, after the gate's own decision and before anything is screened,
	// run or written: the line it prints, or the refusal that stops this
	// command where nobody could answer the question it restores
	// (managed_ask.go). A gate refusal above is still the gate's own sentence.
	if err := askDecide(cmd.OutOrStdout(), askFlags{ask: o.ask}, m.Managed, askConditions(cmd, false, false)); err != nil {
		return err
	}

	// §3's act one is screened here and run below, and the split is the owner's
	// ruling of 2026-11-02: everything that can refuse the login — a coding
	// agent's session, a terminal that is not there, an exported credential, a
	// claude fugaro will not run — happens before the diff and before the
	// sentence, so the run never announces a login that cannot happen and every
	// refusal leaves the file exactly as it was.
	var claudeBin string
	if o.claude {
		if claudeBin, err = accountsAddClaudePrepare(cmd, sel.Path, what, command); err != nil {
			return err
		}
		// The block a person answers names the program it is about to run, at
		// the path it resolved to, so the answer is for the login itself and not
		// for a sentence about it (spec §3.1 step 1).
		what += fmt.Sprintf("; run %s setup-token on this terminal", pluginwire.Printable(claudeBin))
	}

	// Managed is the gate's answer above, passed into the one write path: its
	// zero value is what every other caller of that helper passes, and it is the
	// refusal this file has always made, byte for byte.
	if err := applySettingsEdit(cmd, lc, settingsEdit{
		Path:    sel.Path,
		Old:     old,
		New:     next,
		What:    what,
		Kind:    settingsDocLocal,
		Managed: m,
		Command: command,
		Yes:     o.yes,
		Ask:     o.ask,
	}); err != nil {
		return err
	}
	// The record of the admission, written AFTER the write it was admitted for
	// and never before it (D1014, spec §6): a step the gate admitted that never
	// reached its write leaves no record at all, which is why this is here and
	// not beside the admit above.
	if changed {
		if err := gate.recorded(cmd.Context()); err != nil {
			return err
		}
	}
	// A file that was already what this command would write — a rotation
	// re-run, the account already declared — returns from
	// applySettingsEdit before its refusal and before its own sentence, and
	// both are still owed here: the converge below reads the token from stdin,
	// stores a new version of it project-wide and clears the account's mark,
	// which is the write the refusal is about and the change the sentence names.
	// A session writes nothing, --yes included (spec §2.4), and the marker fence
	// comes first, as it does in applySettingsEdit — the same rule, lifted by
	// the same answer and for the same step, so a session the gate admitted to
	// the declaration is not refused the step it declared.
	if !changed {
		if marker := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())); marker != "" && !m.Removes() {
			return userErr("refusing to write %s in a coding agent's session (%s is set): %s; run this yourself at your own terminal: %s; nothing was written",
				sel.Path, marker, what, command)
		}
		if err := announceSettingsWrite(cmd, m.Managed, what); err != nil {
			return err
		}
	}
	// §3's act one itself, after the one sentence and before the token is stored
	// below: the login runs on the owner's own terminal, and what it prints is
	// still not the value that is kept —
	// the hidden prompt below remains the only token path.
	if o.claude {
		if err := accountsAddClaudeRun(cmd, claudeBin); err != nil {
			return err
		}
	}
	// The token, which is the one step of this command no gate admits: the value
	// is a secret entering the project, and a secret is the class a plan gate
	// never judges (D1026). It is refused here — before the converge reads it,
	// stores it and converges on it — so a coding agent's session is left with
	// the declaration and nothing else, and with the sentence naming the command
	// its owner runs at their own terminal (spec §4.2).
	if marker := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())); marker != "" {
		return accountsAddTokenStep(name, typ)
	}
	// The converge (spec §2.2 steps 5–8). It runs on the file the edit above
	// wrote — the stages read it, and the account is in it — and on its bytes,
	// which the engines take for the same reason `fugaro update` does.
	err = accountsAddConverge(cmd.Context(), cmd, after, sel.Path, next, old, name, declType)
	// The login's print stays on screen whatever the converge did (D862).
	if o.claude {
		fmt.Fprintln(cmd.OutOrStdout(), "The login printed the token: clear your terminal's scrollback.")
	}
	return err
}

// projectArg is " --project NAME" for a printed command, when cmd was given one.
func projectArg(cmd *cobra.Command) string {
	p, err := cmd.Flags().GetString("project")
	if err != nil || p == "" {
		return ""
	}
	return " --project " + quoteWord(p)
}

// inProject adds the given --project to the `fugaro update` an error names, so
// the retry does not act on the default project.
func inProject(cmd *cobra.Command, err error) error {
	arg := projectArg(cmd)
	if err == nil || arg == "" {
		return err
	}
	said := err.Error()
	for _, bare := range []string{"`fugaro update`", "run fugaro update first"} {
		said = strings.ReplaceAll(said, bare, strings.Replace(bare, "fugaro update", "fugaro update"+arg, 1))
	}
	return &reworded{said: said, err: err}
}

// reworded keeps the cause, and so its exit code, under another sentence.
type reworded struct {
	said string
	err  error
}

func (e *reworded) Error() string { return e.said }
func (e *reworded) Unwrap() error { return e.err }

// accountsAddPoolNameHeld is the credential of the config this run would write
// that holds the pool's name, or "" when none does — or when the collision is
// the one the loader admits (config.ValidatePools): a pool whose only member is
// the credential of its own name, which is the pool of one D3176 writes.
//
// It is asked of the credentials as they will be and not as they were: --type
// claude-oauth declares the entry this run is about to write, so the account's
// own name is held the moment it is typed. That is what makes `--pool <name>`
// the account's own pool of one, and what refuses any pool that would walk a
// name holding a credential beside another member.
func accountsAddPoolNameHeld(lc *localcfg.Config, name, typ, pool string) string {
	held := ""
	if typ != "" && name == pool {
		held = name
	} else if c, ok := config.CredentialNamed(lc.Credentials, pool); ok {
		held = c.Name
	}
	if held == "" {
		return ""
	}
	// The members this run would write: the pool's own where the config
	// already defines one, this account's appended where it does not.
	members := []string{name}
	for _, p := range lc.Pools {
		if p.Name != pool {
			continue
		}
		members = slices.Clone(p.Members)
		if !slices.Contains(members, name) {
			members = append(members, name)
		}
		break
	}
	if len(members) == 1 && members[0] == pool {
		return ""
	}
	return held
}

// accountsAddCredentialType is the type this config's credentials block defines
// under the name, or "" when the name is not a credential in it. It is read
// from the config as it is, before the edit: what the command may write is
// decided by what is already there.
func accountsAddCredentialType(lc *localcfg.Config, name string) string {
	for _, c := range lc.Credentials {
		if c.Name == name {
			return c.Type
		}
	}
	return ""
}

// accountsAddSecretType is the type whose value this run stores: the --type the
// command was given, or, when it was given none, the type the config already
// declares the name with (accountsAddCredentialType). The second half is not a
// convenience. A re-run carries no --type for the ordinary reasons — a
// rotation, and the fix line `fugaro doctor` prints (doctorAccountsAdd), which
// names no type — and what such a run meets is a name a previous run already
// declared a key credential: deciding from the empty flag alone would store
// that credential's key under the account's own claude-oauth-token-<name>,
// which is the container the account's job mounts as CLAUDE_CODE_OAUTH_TOKEN.
// The container belongs to the credential, whatever this run's flag said.
func accountsAddSecretType(lc *localcfg.Config, name, typ string) string {
	if typ != "" {
		return typ
	}
	return accountsAddCredentialType(lc, name)
}

// accountsAddSecretName is the secret that type's value is stored under: the
// account's own derived Claude OAuth token name for claude-oauth — and for a
// name no credential claims, which is the default account this command has
// always written — or the credential's own derived key name for the two key
// types (MC22). The two are different credentials under one name: a key
// credential is not the account's token, and a value stored under the account's
// name would be handed to every job that already mounts it. Which derivation
// each type's own reader uses is the one config keeps (config.CredentialSecret
// beside config.ClaudeAccountSecret), so the store here and a later read of the
// same value cannot name two secrets.
func accountsAddSecretName(name, typ string) string {
	if config.KeyCredentialType(typ) {
		return config.CredentialSecret(name)
	}
	return config.ClaudeAccountSecret(name)
}

// accountsAddWhat is the one sentence's text (D868, spec §2.6): every
// change the command makes — the entry it writes, the secret it stores
// project-wide, the policy node it publishes, the job it deploys. The block is
// printed either way, so what a person reads is never one bare line.
//
// It is one sentence for the whole command and not two: the converge is what
// --yes covers here, and a person who read this block has read what the stages
// below are for too (spec §2.5).
func accountsAddWhat(lc *localcfg.Config, name string, rotation bool, typ, pool string) string {
	what := fmt.Sprintf("declare claude_accounts.%s", pluginwire.Printable(name))
	if typ != "" {
		// The typed entry is named first because it is what the name becomes:
		// the credential a pool may list (D1621, D1631).
		what = fmt.Sprintf("declare credentials.%s.type = %s; %s", pluginwire.Printable(name), pluginwire.Printable(typ), what)
	}
	if pool != "" {
		// The members are read back from the config this would write: a pool the
		// file already defines keeps its own list and the order of it, and the
		// sentence names what the file will hold rather than what was passed.
		members := []string{name}
		for _, p := range lc.Pools {
			if p.Name == pool {
				members = p.Members
				break
			}
		}
		what += fmt.Sprintf("; declare pools.%s.members = [%s], the pool this token is served from", pluginwire.Printable(pool), strings.Join(members, ", "))
	}
	if rotation {
		what += " (a rotation: the account already exists, and the token written for it replaces the one in use)"
	}
	keyType := config.KeyCredentialType(accountsAddSecretType(lc, name, typ))
	// A provider key has no container of its own since KS2 (R2, D1670 reversed):
	// the value goes into the credentials service's bundle, once for the whole
	// project (D3671), and the sentence naming a version of
	// `credential-<name>-key` would describe a container this command no longer
	// writes.
	if keyType && config.ProviderKeyCredentialType(accountsAddSecretType(lc, name, typ)) {
		what += fmt.Sprintf("; enter %s's key in the credentials service's bundle, once for the whole project under provider-key--<provider>, and write no container of the credential's own", pluginwire.Printable(name))
	} else {
		what += fmt.Sprintf("; secret a new version of %s (project-wide)", accountsAddSecretName(name, accountsAddSecretType(lc, name, typ)))
	}
	what += "; publish the policy node from the config this writes"
	return what
}

// accountsAddCommand is the command a refusal in a coding agent's session
// prints for the person to run at their own terminal: this same edit, spelled
// whole, because nothing they type here is remembered. It carries --claude when
// the run that was refused asked for it: the login is half of what that run
// would have done, and a command without the flag would send the person to a
// different one.
func accountsAddCommand(name string, claude bool, typ, pool string) string {
	parts := []string{"fugaro", "accounts", "add", quoteWord(name), "--shared"}
	if typ != "" {
		parts = append(parts, "--type", quoteWord(typ))
	}
	if pool != "" {
		parts = append(parts, "--pool", quoteWord(pool))
	}
	if claude {
		parts = append(parts, "--claude")
	}
	return strings.Join(parts, " ")
}
