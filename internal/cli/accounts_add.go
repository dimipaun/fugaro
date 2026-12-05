package cli

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// This file is the local-config half of `fugaro accounts add`: the name, the
// repositories, the profile, the subset rule and the one sentence it prints.
// writes the two keys that decide where a named account's token may be sent
// and which profile serves it, and nothing else — the secret and the converge
// are the second half. The edit is internal/yamledit's and the write is the
// settings commands' shared helper, so this command asks for the same kind of
// change in the same words (D847), and a file this Fugaro cannot read back is
// never written (spec §2.3).

// accountsAddOptions are the flags `accounts add` takes. There is no --json
// and no flag that carries a value: the whole output is a diff a person reads
// (spec §2.1).
type accountsAddOptions struct {
	repos   string
	profile string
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
	// personal is --personal (PL9): with --pool, the token is stored in the
	// caller's OWN container of this project through the intake and the pool is
	// one the caller keeps for themselves at the installation's credentials
	// service — no config is written and no credential is declared. It is
	// refused without --pool and beside every flag of the config half.
	personal bool
	claude   bool
	yes      bool
	// ask is --ask (the owner's rule of 2026-11-04, and --yes's symmetric
	// half): in a project whose marks say it is managed the declaration and
	// the converge below are written on the gate's verdict with no prompt, and
	// the flag asks the y/N this file has always asked instead. Unmanaged, it
	// says so and changes nothing; a session that could not answer refuses
	// (managed_ask.go). It is refused beside --yes.
	ask bool
}

func newAccountsAddCmd() *cobra.Command {
	var o accountsAddOptions
	cmd := &cobra.Command{
		Use:   "add NAME",
		Short: "Declare a named Claude account and the repositories its token may be used by",
		Long: `Declare a named Claude OAuth account in this project, and converge the
installation on it.

It writes claude_accounts.<name>.allow_data_to — the repositories the account's
token may be used by, and the field every other rule is built on — and adds the
name to one profile's claude_accounts, so the profile's jobs may serve it. A key
credential (--type openrouter or anthropic) is added to no profile's list and
gets no job of its own: that list is what serves an account's Claude OAuth
token, and the credentials service serves a key credential's value, so no job
of the account's own carries it.

--repos defaults to this checkout's origin repository. A profile that lists
accounts must write its own allow_repos, and every account it lists must cover
every repository on it: an account that covers less is refused before the file
is touched, naming the repositories it is missing, because widening the account
silently is what that rule exists to prevent.

--type declares the name as a typed credential as well, in this prefix's
credentials block: the entry that lets a pool list the name as a member
(fugaro accounts pool add). claude-oauth is the type this command's token step
serves; openrouter and anthropic are the two key types, and a key is read the
same way the token is — from stdin, or at the hidden prompt on your terminal —
and served by the credentials service rather than by a job of the account's
own, so --profile is refused with them, and so is a name a profile already
lists: a profile's list is what deploys the job mounting the account's token,
and that job would read a container nothing writes. Take the name off that list
first (fugaro accounts rm <name> --profile <profile>) or declare the key
credential under another name. An openrouter key is served by the credentials
service through providers.<name>, which must already be declared: the key is
entered once for the project under provider-key--<provider>, and providers.<name>
carries the address and auth a routed call is served with. An OpenRouter model
gets its route with fugaro models add <model id>. An anthropic key is stored
under the credential's own derived secret name (credential-<name>-key). vertex
is built in and is never defined, and the two types the spec lists as future
work are refused in words that say so. Without the flag nothing but
claude_accounts and the profile is written, which is what this command has
always done.

--pool NAME puts the token in the named pool: the pool is declared with this
account's credential as its one member where the config defines no pool of that
name, and the credential joins the members the pool already has where it does.
A subscription token lives in a pool (a single token is a pool of one), and a
pool is what a craft's access, a launcher's designation and a run's --pool name,
so this is the flag that makes a new account usable by them. Without it a
subscription token is put in a pool of one named after the account, and a key
credential is put in none. It is refused without --type claude-oauth — a key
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
left, which is a fugaro run and never an update.

--claude runs Anthropic's own claude setup-token on your own terminal first,
so the login is the one you would have run yourself: it gets your stdin, stdout
and stderr, and fugaro reads none of what it prints. The token is then read at
the hidden prompt below, exactly as it is without the flag — that prompt is the
only source of the value, so a login you cancelled or that failed costs one
paste rather than the command. A login that failed stores nothing and still
leaves you the prompt.

Run it at your own terminal. This file decides where a credential may be sent
and this command then stores the token itself, so in a project whose marks say
it is managed the token is written for YOU and nobody else: before the token
prompt it prints the repositories the token may be used by and says that a job
on those repositories can read it. Nothing is asked — the terminal is what makes
a run yours, and no flag stands in for one — so a pipe and a run with no
terminal are refused before a byte is written.

A coding agent's session may still declare a bounded account: the repositories
it names are the only ones the token may be used by, and none of them is beyond
this checkout. The token is not written for it, because a secret is the one
step no plan admits.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAccountsAdd(cmd, args[0], o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.repos, "repos", "", "the repositories the token may be used by, as owner/name,owner/name (default: this checkout's origin)")
	f.StringVar(&o.profile, "profile", "", "the profile whose claude_accounts gains the name (default: the only profile, when there is exactly one); refused for a key credential, which is added to no profile's list")
	f.BoolVar(&o.claude, "claude", false, "run Anthropic's own claude setup-token login on this terminal first, then paste the token at the hidden prompt")
	f.StringVar(&o.typ, "type", "", "declare the name as a typed credential too, so a craft or a pool may spend it: claude-oauth (this command's OAuth token step), or a key type (openrouter or anthropic), whose value is read the same way and stored under the credential's own derived secret name (without it, the name is declared in claude_accounts alone, as it always was)")
	f.StringVar(&o.pool, "pool", "", "put the token in the named pool: declare the pool with this account's credential as its one member, or join the members it already has. Requires --type claude-oauth; without the flag a subscription token goes in a pool of one named after the account, and a key credential in none. The name may not be one a credential of this config holds, unless the pool walks that credential alone")
	f.BoolVar(&o.personal, "personal", false, "with --pool: keep the token in a pool of YOUR OWN, stored in your own container of this project through the intake rather than declared in the config (fugaro accounts pool add --personal declares the pool). Refuses --repos, --profile, --type, --ask and --yes")
	f.BoolVar(&o.ask, "ask", false, "in a project whose marks say it is managed, ask the confirmation this declaration would otherwise get instead of writing on the gate's verdict: a managed project asks nothing by default, and this is the flag that puts the question back. Refused where nobody can answer it (a coding agent's session, a pipe); a no-op with a sentence in a project that is not managed")
	return cmd
}

// runAccountsAdd is the order spec §2.2 forces: everything that can refuse
// does, and the subset rule is applied to the bytes this would write, before
// the file is read for the write at all.
func runAccountsAdd(cmd *cobra.Command, name string, o accountsAddOptions) error {
	// The name is a DEFINITION and not a reference: the definition's rule is
	// ValidateClaudeAccounts', whose sentences are the ones the loader prints
	// for the same name in the file, so the two cannot part company. It is the
	// definition's and not ValidClaudeAccountRef's because that one answers ""
	// for "default", which is a legal thing for a profile to list and an
	// illegal thing to define.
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

	sel, lc, err := settingsSelection()
	if err != nil {
		return err
	}
	// --personal is the other document entirely (PL9): nothing below is written
	// for it — no config, no credential, no admission — so it is answered here,
	// before the gate that guards a project-wide declaration, because a pool of
	// one's own is exactly the act a NON-admin member makes.
	if o.personal {
		return runAccountsAddPersonal(cmd, name, o, lc)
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
	repos, err := accountsAddRepos(cmd.Context(), o.repos, name)
	if err != nil {
		return err
	}
	// A key credential's name is NOT a Claude account token, and the profile's
	// list is the list that serves one: profiles.<p>.claude_accounts is what
	// deploys the per-account job whose environment carries
	// CLAUDE_CODE_OAUTH_TOKEN, and what publishes accounts.<name>.allow_repos at
	// all (projectpolicy.DeriveAccounts derives that block from these lists).
	// The container such a job mounts — claude-oauth-token-<name> — is never
	// written for a key credential (accountsAddSecretName: its value lives under
	// the credential's own derived name), so listing the name here would deploy a
	// job that reads an empty token, advertise the name in `fugaro accounts ls`
	// and in the node as a run's account, and leave doctor's own
	// claude-accounts-stored check with a fix line no run of it could ever clear.
	// claude_accounts.<name>.allow_data_to, which the edit below writes, is the
	// whole of the bound for an Anthropic key. A provider's key is served once
	// for the project instead, bounded by providers.<name>.allow_data_to and the
	// published allow-list (D3670), so a project-wide write is refused while that
	// list is wider than the credential's. What carries a key's value to a call
	// is the serving half of its type (D1670, MC23) — never a job of the
	// account's own.
	typ := accountsAddSecretType(lc, name, o.typ)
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
		// No type resolved at all is the other state a pool may not hold: the
		// account declares no credential, so there is nothing for the pool to
		// walk. It is a state of its own rather than a type to quote, and the
		// refusal names the flag that leaves it behind.
		if typ == "" {
			return userErr("--pool %s: a pool walks subscription tokens, and %s declares none: pass --type claude-oauth to declare the account's token as this pool's member, or drop --pool; nothing was written",
				pluginwire.Printable(o.pool), pluginwire.Printable(name))
		}
		if typ != config.CredentialTypeClaudeOAuth {
			return userErr("--pool %s: a pool walks subscription tokens, and %s is a %s credential, whose value a run sends as a provider key: pass --type claude-oauth, or drop --pool; nothing was written",
				pluginwire.Printable(o.pool), pluginwire.Printable(name), pluginwire.Printable(typ))
		}
		poolName = o.pool
		if held := accountsAddPoolNameHeld(lc, name, o.typ, poolName); held != "" {
			return userErr("--pool %s: a credential of this config holds that name, and this pool would walk more than that credential alone — a craft's access names a credential or a pool and does not say which, so the two may share a name only where the pool is that credential's own pool of one. Name the pool with --pool and a name no credential holds, or list it alone; nothing was written",
				pluginwire.Printable(held))
		}
	} else if _, rotating := lc.ClaudeAccounts[name]; typ == config.CredentialTypeClaudeOAuth && !rotating {
		// The default PL2 gives every NEW subscription token: a pool of one named
		// after the account (D3176). A rotation writes none and clears no pending
		// removal (the owner's ruling of 2026-11-25): a pool the owner removed on
		// purpose must not come back with a token replace. A pool is what a craft's access, a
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
	profile := ""
	if config.KeyCredentialType(typ) {
		if o.profile != "" {
			// The bound is not the same for the two key types: a provider's key is
			// entered once for the project and bounded by the provider's own list
			// (D3670), while an Anthropic key is bounded by the credential's list,
			// which the edit below writes.
			bound := "claude_accounts." + pluginwire.Printable(name) + ".allow_data_to"
			if config.ProviderKeyCredentialType(typ) {
				bound = "providers." + pluginwire.Printable(name) + ".allow_data_to"
			}
			return userErr("--profile %s: a key credential is served by the credentials service, bound by %s, not by a profile; drop --profile",
				pluginwire.Printable(o.profile), bound)
		}
		// The other half of that state, and the one no flag of this run shows: a
		// name a profile ALREADY lists is the file's, not this run's, so refusing
		// --profile alone would leave the very job the paragraph above is about
		// deployable. The edit below writes claude_accounts.<name>.allow_data_to
		// and nothing else, so the entry lands beside a list that still serves the
		// name: the node keeps accounts.<name>, the job set keeps the variant, and
		// where the name was an OAuth account before — the ordinary conversion
		// this path exists for — claude-oauth-token-<name> still holds a version,
		// so a run launched onto that job authenticates as a token the owner has
		// just declared to be a provider's key. A refusal printed with the fix
		// asks nothing (no-prompt spec rule 1), and the fix is the one command
		// that edits that list alone (`accounts rm --profile`, which the list's
		// owner runs at their own terminal): `settings set` has no key for a
		// profile's claude_accounts — the registry lists the name and the command
		// refuses it — so naming one would be a remedy nobody can carry out.
		if serving := config.ClaudeAccountProfile(lc.Profiles, name); serving != "" {
			return userErr("profiles.%s.claude_accounts already lists %s, and that list is what serves a Claude account TOKEN to a run: %s is a key credential, whose value is the key its provider issued under %s, so the job it deploys would mount claude-oauth-token-%s — a container nothing writes for it — and a run launched on that job would authenticate as whatever that container still holds. Take the name out of that profile's list first (`fugaro accounts rm %s --profile %s`), or declare the key credential under another name; nothing was written",
				pluginwire.Printable(serving), pluginwire.Printable(name), pluginwire.Printable(name), config.CredentialSecret(name), pluginwire.Printable(name), pluginwire.Printable(name), pluginwire.Printable(serving))
		}
	} else if profile, err = accountsAddProfile(o.profile, lc); err != nil {
		return err
	}
	old, err := settingsReadDocument(settingsTarget{kind: settingsDocLocal, path: sel.Path})
	if err != nil {
		return err
	}

	// The order is spec §2.3's: the account's own field, then the profile's
	// list, both on the same bytes so the second edit lands beside the first.
	next := old
	for _, repo := range repos {
		if next, err = yamledit.AddListItem(next, []string{"claude_accounts", name, "allow_data_to"}, repo); err != nil {
			return userErr("claude_accounts.%s.allow_data_to: %v", name, err)
		}
	}
	if profile != "" {
		if next, err = yamledit.AddListItem(next, []string{"profiles", profile, "claude_accounts"}, name); err != nil {
			return userErr("profiles.%s.claude_accounts: %v", profile, err)
		}
	}
	// The typed entry, on the same bytes: the name becomes a credential a
	// pool's members may list (D1621, D1631). It is written only when --type
	// was given, so a run of this command without the flag leaves the file
	// byte-identical to what it has always written.
	if o.typ != "" {
		if next, err = yamledit.UpsertSeqItemByKey(next, []string{"credentials"}, "name", name,
			map[string]string{"type": o.typ}); err != nil {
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
		listed := false
		for _, p := range lc.Pools {
			if p.Name != poolName {
				continue
			}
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
	if err := accountsAddSubsetRule(after, name, profile); err != nil {
		return err
	}

	// A name this file already defines is a rotation (spec §2.2 step 1): the
	// token written for it replaces the one in use, and the sentence says so. It is read from the config as it was, before the edit above.
	_, rotation := lc.ClaudeAccounts[name]
	beyond := accountsAddBeyond(cmd.Context(), repos)
	what := accountsAddWhat(after, name, profile, beyond, rotation, o.typ, poolName)
	command := accountsAddCommand(name, repos, profile, o.claude, o.typ, poolName)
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
	// allow is the document's OWN list, read back from the parse above rather
	// than the --repos that was passed: re-declaring an account adds to the list
	// it already carries, so the repositories the owner is asked about are the
	// ones the file will hold (accounts_managed.go).
	m, gate, err := accountsAddGate(cmd.Context(), cmd, lc, o, name, profile, beyond, after.ClaudeAccounts[name].AllowDataTo, next)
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

	// The project's ONE provider entry (D3671) serves the provider's whole
	// allow_data_to, so a credential this edit leaves narrower is refused on the
	// config it WOULD write, here, before that config reaches disk and before
	// the token is asked for: the guard the store makes too
	// (providerKeyProjectBoundRefusal), asked ahead of it so a first-time
	// declaration leaves the file exactly as it was.
	if config.ProviderKeyCredentialType(typ) {
		if err := providerKeyProjectBoundRefusal(after, name); err != nil {
			return err
		}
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
	// re-run, the account declared and the profile serving it — returns from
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
	if profile == "" {
		if config.KeyCredentialType(typ) {
			serves := "the credentials service, which reads the value from the bundle"
			if config.ProviderKeyCredentialType(typ) {
				// A provider's key is named by the provider's own reach rather
				// than by a mount or by the credential: no job carries it any
				// more (KS11, D1634 reversed by D2975), and one project-wide
				// entry serves every repository the provider's allow_data_to
				// names (D3670, D3671). A line that named a container would send
				// the owner to one no run reads.
				serves = "the credentials service, which serves the provider's address and auth out of the project's one bundle entry (provider-key--<provider>)"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "no job is deployed for %s: a key credential is not a run's Claude account token, so no profile lists it — what carries its key to a call is %s\n", pluginwire.Printable(name), serves)
		} else {
			fmt.Fprintf(cmd.OutOrStdout(), "no profile serves %s yet: this project's jobs do not select it until one does\n", name)
		}
	}
	// The converge (spec §2.2 steps 5–8). It runs on the file the edit above
	// wrote — the stages read it, and the account is in it — and on its bytes,
	// which the engines take for the same reason `fugaro update` does.
	return accountsAddConverge(cmd.Context(), cmd, after, sel.Path, next, name, o.typ, profile, repos)
}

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

// accountsAddRepos is the repository list: the flag, or the checkout the
// command runs in. With neither there is no default, and the command refuses
// rather than declaring an account no policy can bound (spec §2.1).
func accountsAddRepos(ctx context.Context, flag, name string) ([]string, error) {
	if flag == "" {
		repo, err := originRepo(ctx)
		if err != nil {
			return nil, userErr("--repos: this checkout has no origin remote to take the repositories from, and claude_accounts.%s.allow_data_to decides where its token may be sent, so an account with none is one no policy can bound: pass --repos owner/name[,owner/name...]", name)
		}
		return []string{repo}, nil
	}
	var out []string
	for _, r := range strings.Split(flag, ",") {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		c, err := task.CanonicalRepo(r)
		if err != nil {
			return nil, userErr("--repos: %v", err)
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return nil, userErr("--repos: name at least one repository, as owner/name")
	}
	return out, nil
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

// accountsAddProfile is the profile whose claude_accounts gains the name: the
// flag, or the only profile there is. Two or more without the flag is a
// refusal that lists them, because picking one would be this command choosing
// which jobs may serve a credential. None is not a refusal: the account is
// declared and the command says no job serves it yet (spec §2.1).
func accountsAddProfile(want string, lc *localcfg.Config) (string, error) {
	names := slices.Sorted(maps.Keys(lc.Profiles))
	if want != "" {
		if !slices.Contains(names, want) {
			return "", userErr("--profile %s: this project's config defines %s", pluginwire.Printable(want), accountsAddProfiles(names))
		}
		return want, nil
	}
	switch len(names) {
	case 0:
		return "", nil
	case 1:
		return names[0], nil
	default:
		return "", userErr("this project's config has %d profiles, so name the one whose claude_accounts gains the account: --profile with one of %s", len(names), accountsAddProfiles(names))
	}
}

// accountsAddProfiles names a list of profiles for a refusal, bounded and
// quoted, because a profile's name comes from a file and this text goes to a
// terminal.
func accountsAddProfiles(names []string) string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		out = append(out, pluginwire.Printable(n))
	}
	if len(out) == 0 {
		return "no profiles"
	}
	return strings.Join(out, ", ")
}

// accountsAddSubsetRule is D3's rule over the config this command would write
// (spec §2.2 step 2): every account a profile lists must cover every
// repository in that profile's own allow_repos. The profile's repositories are
// the intersection of the two and never their union, so an account that covers
// less than the profile admits is refused here, before the file is touched,
// naming what it is missing — silently widening the account is the one thing
// this rule exists to prevent.
func accountsAddSubsetRule(after *localcfg.Config, name, profile string) error {
	if profile == "" {
		return nil
	}
	allow := after.Profiles[profile].AllowRepos
	// The rule's own precondition, and the reason it is checked here rather
	// than left to the publish: a profile that lists accounts writes its own
	// list, exactly. An absent one means the project's enrollment, which no
	// account is required to cover, so which repositories the profile admits
	// would be undecidable against the accounts it serves; and a wildcard
	// makes the same question undecidable repository by repository. Both are
	// states `project policy publish` refuses (projectpolicy.validProfileAccounts),
	// and this command would otherwise write a config the owner's very next
	// publish refuses.
	if len(allow) == 0 {
		return userErr("profiles.%s.claude_accounts: a profile that lists accounts must write its own allow_repos, and this one writes none: an absent list means the project's enrollment, which no account is required to cover, so which repositories the profile admits is undecidable — add allow_repos to profiles.%s, naming the repositories it admits, then run this again; nothing was written",
			pluginwire.Printable(profile), pluginwire.Printable(profile))
	}
	for _, pattern := range allow {
		if strings.Contains(pattern, "*") {
			return userErr("profiles.%s.allow_repos carries the wildcard %s, and a profile that lists accounts must name exact repositories: whether an account covers this profile is decided repository by repository, and a wildcard makes that undecidable — write the repositories themselves, then run this again; nothing was written",
				pluginwire.Printable(profile), pluginwire.Printable(pattern))
		}
	}
	for _, listed := range after.Profiles[profile].ClaudeAccounts {
		covered := after.ClaudeAccounts[listed].AllowDataTo
		missing := []string{}
		for _, r := range allow {
			if !accountsAddCovers(covered, after.Profiles[profile].Provider, r) {
				missing = append(missing, r)
			}
		}
		if len(missing) == 0 {
			continue
		}
		head := fmt.Sprintf("profiles.%s.allow_repos lists %s and claude_accounts.%s.allow_data_to does not cover %s: an account a profile lists covers every repository that profile admits, and the profile's repositories are the intersection of the two and never their union — ",
			pluginwire.Printable(profile), strings.Join(missing, ", "), pluginwire.Printable(listed), strings.Join(missing, ", "))
		// The remedy is the failing account's own: --repos writes the
		// allow_data_to of the account named on the command line, so a
		// profile's pre-existing account is not this command's to widen, and
		// offering the flag for it would send the person to the wrong
		// account's list — the one thing this rule exists to prevent.
		if listed != name {
			return userErr("%sclaude_accounts.%s is not the account this command is adding: widen claude_accounts.%s.allow_data_to with the repositories above, narrow profiles.%s.allow_repos, or drop %s from the profile; nothing was written",
				head, pluginwire.Printable(listed), pluginwire.Printable(listed), pluginwire.Printable(profile), pluginwire.Printable(listed))
		}
		return userErr("%spass --repos %s to include %s, or drop %s from the profile; nothing was written",
			head, strings.Join(append(slices.Clone(covered), missing...), ","), pluginwire.Printable(name), pluginwire.Printable(listed))
	}
	return nil
}

// accountsAddCovers reports whether an account's allow_data_to covers one
// entry of the profile's own allow_repos.
//
// The two lists spell a repository differently, and the difference is the whole
// reason this is a function: allow_data_to holds `owner/name` slugs — that is
// the shape config.ValidateClaudeAccounts holds it to, and the shape --repos
// writes — while a profile's allow_repos holds the canonical
// `provider/owner/name`, which is what the published node carries and what
// projectpolicy.ValidPattern validates. So the question "does this account
// cover this repository" is asked through projectpolicy.Canonical, the one
// function publish derives accounts.<name>.allow_repos with, and an entry that
// is already canonical matches literally too. Comparing the two lists
// string-against-string is what refused a real project config: its profile
// admits github/owner/repo-a, the account's allow_data_to says owner/repo-a,
// and the string comparison reads that as "not covered".
func accountsAddCovers(covered []string, provider, pattern string) bool {
	for _, slug := range covered {
		if slug == pattern {
			return true
		}
		if canonical, err := projectpolicy.Canonical(provider, slug); err == nil && canonical == pattern {
			return true
		}
	}
	return false
}

// accountsAddBeyond is the repositories --repos names beyond the checkout the
// command runs in: the widening the sentence says out loud. With no
// checkout there is no default to be measured against, so every named
// repository is one the token may reach from here.
func accountsAddBeyond(ctx context.Context, repos []string) []string {
	here, err := originRepo(ctx)
	if err != nil {
		return slices.Clone(repos)
	}
	out := []string{}
	for _, r := range repos {
		if r != here {
			out = append(out, r)
		}
	}
	return out
}

// accountsAddWhat is the one sentence's text (D868, spec §2.6): every
// change the command makes — the two keys it writes, the secret it stores
// project-wide, the policy node it publishes, the job it deploys — and, only
// when the token may reach a repository beyond this checkout, the sentence
// saying what that widening means. The rest of the block is printed either way,
// so what a person reads is never one bare line.
//
// It is one sentence for the whole command and not two: the converge is what
// --yes covers here, and a person who read this block has read what the stages
// below are for too (spec §2.5).
//
// The list is the one the account ends up with, read back from the config this
// would write, and not the --repos it was given: re-declaring an account adds
// to the list it already has, and a sentence built from the flag would print a
// shorter list than the file it describes. The published list is
// the derivation's — the account's repositories qualified with the provider of
// the profile that serves it — so what the node will carry is stated, not
// guessed.
func accountsAddWhat(lc *localcfg.Config, name, profile string, beyond []string, rotation bool, typ, pool string) string {
	allow := lc.ClaudeAccounts[name].AllowDataTo
	what := fmt.Sprintf("declare claude_accounts.%s.allow_data_to = [%s]", pluginwire.Printable(name), strings.Join(allow, ", "))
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
	if profile != "" {
		what += fmt.Sprintf("; profile profiles.%s.claude_accounts += %s", pluginwire.Printable(profile), pluginwire.Printable(name))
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
	// A key credential (MC22) is in none of the three clauses below the way an
	// account's token is: no profile lists it, so the node carries no
	// accounts.<name> entry for it, no job of its own exists, and what a run
	// beyond this checkout may reach is the credential's reach — its key sent to
	// a call, not a token printed by a run. The sentence says each of those in
	// the word that belongs to it rather than the account's word (D1670).
	if repos, ok := accountsAddPublishedRepos(lc, name); ok && !keyType {
		what += fmt.Sprintf("; publish accounts.%s.allow_repos = [%s] into the policy node", pluginwire.Printable(name), strings.Join(repos, ", "))
	} else if keyType {
		what += "; publish the policy node from the config this writes, which carries no accounts entry for it"
	} else {
		what += "; publish the policy node from the config this writes"
	}
	switch {
	case profile != "":
		what += fmt.Sprintf("; deploy %s (and its service account)",
			pluginwire.Printable(gcp.ProjectJobName(profile, lc.Profiles[profile].Provider, name)))
	case keyType:
		what += "; deploy no job: a key credential rides no job of its own"
	default:
		what += "; deploy no job: no profile serves it yet"
	}
	if len(beyond) > 0 {
		if keyType {
			what += fmt.Sprintf("; a launcher that may start a run on %s can have that run use %s's key", strings.Join(beyond, ", "), pluginwire.Printable(name))
		} else {
			what += fmt.Sprintf("; a launcher that may start a run on %s can have that run print %s's token", strings.Join(beyond, ", "), pluginwire.Printable(name))
		}
	}
	return what
}

// accountsAddPublishedRepos is the list accounts.<name>.allow_repos will carry,
// through the derivation the Policy stage itself publishes with
// (projectPublishMembers): ok is false for an account no profile names, which
// has no entry in the block at all.
func accountsAddPublishedRepos(lc *localcfg.Config, name string) ([]string, bool) {
	members, err := projectPublishMembers(lc)
	if err != nil {
		return nil, false
	}
	acc, ok := members[name]
	return acc.AllowRepos, ok
}

// accountsAddCommand is the command a refusal in a coding agent's session
// prints for the person to run at their own terminal: this same edit, spelled
// whole, because nothing they type here is remembered. It carries --claude when
// the run that was refused asked for it: the login is half of what that run
// would have done, and a command without the flag would send the person to a
// different one.
func accountsAddCommand(name string, repos []string, profile string, claude bool, typ, pool string) string {
	parts := []string{"fugaro", "accounts", "add", quoteWord(name), "--repos", quoteWord(strings.Join(repos, ","))}
	if typ != "" {
		parts = append(parts, "--type", quoteWord(typ))
	}
	if pool != "" {
		parts = append(parts, "--pool", quoteWord(pool))
	}
	if claude {
		parts = append(parts, "--claude")
	}
	if profile != "" {
		parts = append(parts, "--profile", quoteWord(profile))
	}
	return strings.Join(parts, " ")
}
