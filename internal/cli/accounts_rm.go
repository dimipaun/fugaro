package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"google.golang.org/api/googleapi"

	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// This file is `fugaro accounts rm`: the inverse of `accounts add` (spec §4).
// The declaration goes, the
// secret goes through the store's own Delete, and the same stages as add are
// converged, so the job the account owned is gone from the installation.
//
// The delete is the one step here no other command reaches (spec §4 step 2),
// and it is the step the whole file is written around: the secret's ID is named
// in the sentence the run prints before it goes, the command says plainly that deleting a
// secret does not revoke the token at the provider (D866), and a delete that
// fails puts the local config back behind a compare-and-swap rather than
// leaving a file whose declaration is gone while the credential is still there.
//
// The local config half is internal/yamledit's edit and the settings commands'
// shared write path, as add's is (D847); the converge is add's own runner,
// so the two commands invoke the same registered stages rather than a copy.

// accountsRmOptions are the flags `accounts rm` takes. There is no --json and
// no flag that carries a value: the whole output is the diff and the block a
// person reads (spec §4).
type accountsRmOptions struct {
	yes bool
	// noApply is --no-apply (D1565): the change is written — the declaration
	// goes and the secret with it — and the steps that make it live are saved
	// for `fugaro apply` instead of run here.
	noApply *bool
}

// accountsRmDoor is this command's own name, for the run its chain opens: the
// door the run is filed and printed under, so every line a person reads names
// the command they ran (modelsAddDoor's reason).
const accountsRmDoor = "accounts rm"

// accountsRmDocDryRun is a test seam over the project document's dry run.
var accountsRmDocDryRun = publishProjectConfig

func newAccountsRmCmd() *cobra.Command {
	var o accountsRmOptions
	cmd := &cobra.Command{
		Use:   "rm NAME",
		Short: "Remove a named Claude account, its secret and the job that served it",
		Long: `Remove a named Claude OAuth account from this project and converge the
installation on its absence.

Its first write removes the account's entry from the credentials
bundle, and it refuses, writing nothing, while a live run is served by the
account or when the policy without it could not be published. A key credential's provider-key--<provider> entry stays: the provider
is still declared.

The account leaves every shared pool that lists it. A pool with other members
keeps them, in their order; a pool it was the only member of stays, empty.

Removing the declaration also deletes the secret claude-oauth-token-<name>
through Secret Manager's own delete. That delete cannot be undone — Secret
Manager keeps no grace period for a secret — and the copy of the credential
left behind is the token at the provider. The secret's ID is named in the
sentence this run prints before it goes, and the command says plainly that deleting the
secret does not revoke the token at the provider: it stays valid until it
expires or you revoke it in Anthropic's own console, which no command here
reaches.

Then it converges, in the same command and after that one sentence: the
policy node the account was published in, the job set and this checkout's
repository root, through the stages fugaro update runs. With --no-apply the
removal is saved and that converge is owed, and fugaro apply runs it later.

If the delete fails after the config was written, the config is put back the
way it was and the command stops: an account whose declaration is gone while
its secret is still there is the one state this command may not leave behind.

The command is the owner's: it deletes a credential and rewrites the
credentials bundle, so a coding agent's session is refused before anything is
read, and a caller who is not a project admin is refused before anything is
written.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAccountsRm(cmd, args[0], o)
		},
	}
	o.noApply = addNoApplyFlag(cmd)
	return cmd
}

// accountsRmPlan is what one run removes, resolved from the config before
// anything is written. Resolving it first is what lets every refusal fire before
// the file is touched, and what lets the sentence this run prints name the
// secret's ID.
type accountsRmPlan struct {
	name string
	// typed is the account's own entry in the credentials block: the one
	// `accounts add --type` declares beside the account, whatever type this
	// release can define, which is what lets a craft or a pool spend the name.
	// It goes with the account — an entry left behind is a credential no
	// service holds that a pool of this very file is still allowed to list,
	// which is the state add's own --type refusal exists to keep out of the
	// file (accounts_add.go).
	typed bool
	// secretName is the secret this removal deletes, and secretID its full ID:
	// the account's own claude-oauth-token-<name> for an account whose value is
	// a Claude token, and the credential's derived credential-<name>-key for a
	// key credential (config.CredentialValueSecret, D1670). The block names the
	// one it really deleted.
	secretName string
	secretID   string
	// crafts is the crafts whose access names the typed entry this removal
	// takes away. They are cleared with it rather than refused over, which is
	// the order the pair was written in and the one a removal keeps: the access
	// is cleared and the removal reported in the sentence, where a refusal would
	// make one command's removal another command's precondition. The key is
	// written by `fugaro accounts craft set` (and by `fugaro update`'s own
	// conversion, init_craft_migrate.go), so the sentence can name the command
	// that puts it back. Empty for a run that removes no typed entry.
	crafts []string
	// craftsGone is the subset of crafts whose block this removal takes away
	// whole: the crafts whose only leaf was the access that named the entry. They
	// are recorded in node_removals.crafts beside the credential's own record
	// (F22, D2607) — the node fills the access of a craft the file still states
	// from its own copy, and a craft the file no longer states at all would
	// otherwise be served from the node with the credential this run removed.
	// Empty for a run that removes no typed entry, and for one whose crafts keep
	// a model of their own.
	craftsGone []string
	// emptied is the pools this entry was the whole of, and kept the pools that
	// keep another member, each with what it keeps (D5113). Both stay declared,
	// so neither is in a record and a craft whose access names one is left
	// alone.
	emptied []string
	kept    []config.Pool
}

// runAccountsRm is the order spec §4 forces: everything that can refuse does,
// before the file is written and before anything is deleted.
func runAccountsRm(cmd *cobra.Command, name string, o accountsRmOptions) error {
	// A name here is a REFERENCE and never a definition: what is removed is a
	// key of this file's claude_accounts block, and the rule for a reference is
	// ValidClaudeAccountRef's — the one the loader applies to a profile's list.
	// It is not ValidateClaudeAccounts' because "default" is a legal thing for
	// a profile to list and an illegal thing to define, and a name that is not
	// there is refused below rather than by the definition's rule.
	if msg := config.ValidClaudeAccountRef(name); msg != "" {
		return userErr("%s", msg)
	}
	// Before any read: the removal rewrites the credentials bundle, and writing
	// it means reading every credential it holds.
	if m := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())); m != "" {
		return userErr("agent session (%s): refused, nothing read or written; run `fugaro accounts rm %s` yourself",
			m, quoteWord(name))
	}
	if err := credsOwnerOnly(os.Getenv, "removed"); err != nil {
		return err
	}

	sel, lc, err := settingsSelection()
	if err != nil {
		return err
	}
	if err := accessGateProject(cmd.Context(), lc, nil, "nothing was written", "removing a model account"); err != nil {
		return err
	}
	// The same check the policy stage asks, so the publish this removal
	// converges through is not refused after the bundle entry is gone.
	if err := settingsAccessGate(cmd.Context(), lc, "removing a model account"); err != nil {
		return err
	}
	// An undeclared name may still own review-signing keys an earlier removal
	// left: with its token gone they are all that is left of it, so only they go.
	if _, ok := lc.ClaudeAccounts[name]; !ok {
		// The default account's key signs every profile job's review even with
		// no default token: it is live, never an orphan.
		if name == config.DefaultClaudeAccount {
			return accountsRmUndeclared(name, sel.Path)
		}
		// The published policy may still use the name another machine declares;
		// its key then signs live reviews, so an unread node refuses too.
		if err := accountsRmPublishedUse(cmd.Context(), lc, name); err != nil {
			return err
		}
		err := accountsRmBundle(cmd.Context(), cmd, lc, name, config.ClaudeAccountSecret(name), true)
		if errors.Is(err, errAccountsRmNoOrphan) {
			return accountsRmUndeclared(name, sel.Path)
		}
		return err
	}
	old, err := settingsReadDocument(settingsTarget{kind: settingsDocLocal, path: sel.Path})
	if err != nil {
		return err
	}
	plan, next, after, err := accountsRmResolve(sel.Path, lc, name, old)
	if err != nil {
		return err
	}
	command := accountsRmCommand(plan)

	marker := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin()))

	// D2217's fence, asked here for the reason the add half asks it
	// (accounts_add.go): the access gate above answers before it opens anything
	// on an installation whose config names no budget database, and the gate
	// below swallows the failure of the budget client it reads its marks
	// through. Left to them, such an installation writes this removal and meets
	// the fence at the delete below, which puts the file back and reports the
	// fence's own refusal as a failed delete (accountsRmDelete) — the wrong
	// sentence and the wrong exit code.
	if err := requireManaged(cmd.Context(), cmd, lc); err != nil {
		return err
	}

	// The managed gate, before anything is screened and written
	// (accounts_managed.go, add's own file, and the helper below): in a managed
	// project's coding agent's session it refuses this removal outright
	// (accountsRmRules), before the diff is shown, so a refusal leaves the file
	// and the secret exactly as they were. Everywhere else it answers the zero
	// Managed, which is the fence below unchanged: the refusal this command makes
	// itself.
	m, gate, err := accountsRmGate(cmd.Context(), cmd, lc, plan, next)
	if err != nil {
		return err
	}

	// The refusal a session with no admission keeps, in this command's own
	// words. It comes before the diff rather than after it, and --yes does not
	// answer it.
	if marker != "" && !m.Removes() {
		return accountsRmSession(marker, plan, command)
	}

	warnings, err := accountsRmPublishable(cmd.Context(), cmd, lc, after, sel.Path, old, next, plan)
	if err != nil {
		return err
	}
	// Asked last, since a run that starts after this read is not seen.
	if err := accountsRmInFlight(cmd.Context(), lc, plan.name); err != nil {
		return err
	}
	for _, w := range warnings {
		fmt.Fprintf(cmd.OutOrStdout(), "warning: %s\n", w)
	}
	// The bundle entry goes first: while the config still lists the account a
	// failed run is safe to repeat, and the other order can orphan the entry.
	if err := accountsRmBundle(cmd.Context(), cmd, lc, plan.name, plan.secretName, false); err != nil {
		return err
	}

	if err := applySettingsEdit(cmd, lc, settingsEdit{
		Path:    sel.Path,
		Old:     old,
		New:     next,
		What:    accountsRmWhat(plan),
		Kind:    settingsDocLocal,
		Managed: m,
		Command: command,
		Yes:     o.yes,
	}); err != nil {
		return err
	}
	// The record of the admission, written after the write it was admitted for
	// and never before it (D1014, spec §6): a step the gate admitted that never
	// reached its write leaves no record at all.
	if yamledit.Changed(old, next) {
		if err := gate.recorded(cmd.Context()); err != nil {
			return err
		}
	}

	// The secret, which is the step the sentence above named the ID for.
	// It runs before the converge and after the write, in spec §4's own order
	// (step 2 removes, step 3 converges): a run launched in the window between
	// them finds the published policy still naming an account whose secret is
	// gone, which is a failed run, while the other order would leave a deleted
	// job's credential live for the length of the converge.
	secret, err := accountsRmDelete(cmd, lc, sel.Path, next, old, plan)
	if err != nil {
		return err
	}
	// The change's own follow-up (AP6), recorded after the delete and before the
	// converge: what the record remembers is the steps that make the removal
	// live, so it is written once nothing can roll the removal back — a delete
	// that failed puts the config the way it was (accountsRmDelete) and leaves
	// nothing owed — and before a converge that is minutes of Terraform.
	names, err := chainSteps(accountsRmChanges())
	if err != nil {
		return err
	}
	queued, err := chainSave(lc, accountsRmChanges(), names)
	if err != nil {
		return err
	}
	if *o.noApply {
		chainSavedLine(cmd.OutOrStdout(), names)
		return nil
	}
	return accountsRmConverge(cmd.Context(), cmd, after, next, old, sel.Path, plan, secret, queued, names)
}

// accountsRmUndeclared is the refusal for a name the config does not declare
// and the bundle holds no orphan review-signing key of.
func accountsRmUndeclared(name, path string) error {
	return userErr("claude_accounts.%s is not declared in %s, so there is nothing to remove; `fugaro accounts ls` lists the accounts this project's repositories may use", pluginwire.Printable(name), path)
}

// accountsRmResolve reads the config as it is and answers what this run
// removes, or refuses. Nothing is written here.
func accountsRmResolve(path string, lc *localcfg.Config, name string, old []byte) (accountsRmPlan, []byte, *localcfg.Config, error) {
	if _, ok := lc.ClaudeAccounts[name]; !ok {
		return accountsRmPlan{}, nil, nil, accountsRmUndeclared(name, path)
	}
	// The container the account's value is really in, named by the one function
	// that decides it (config.CredentialValueSecret): a key credential's value
	// is the key its provider issued, under the credential's own derived secret
	// name, and asking Secret Manager for the account's token container instead
	// would leave that key where it is while this command reported the account
	// gone — the one state its own contract may not leave behind.
	valueSecret := config.CredentialValueSecret(lc.Credentials, name)
	plan := accountsRmPlan{
		name:       name,
		typed:      accountsRmTyped(lc, name),
		secretName: valueSecret,
		secretID:   gcp.ProjectSecretID(lc.Name, valueSecret),
	}
	// An access naming a pool of this name means the pool, which stays.
	if _, pooled := accountsPoolOf(lc, name); plan.typed && !pooled {
		plan.crafts = craftsNaming(lc, name)
	}

	next := old
	n, err := yamledit.RemoveKeyWithOptions(next, []string{"claude_accounts", name}, yamledit.RemoveOptions{DropEmptyParents: true})
	if err != nil {
		return accountsRmPlan{}, nil, nil, userErr("claude_accounts.%s: %v", pluginwire.Printable(name), err)
	}
	next = n
	// The typed half goes with the declaration, on the same bytes: the entry the
	// account was declared as is the account's, and a name left in the
	// credentials block by this removal is a credential whose secret and job are
	// gone that a pool would still be admitted to list.
	if plan.typed {
		plan.emptied, plan.kept = accountsRmPoolMember(lc, name)
		n, err := yamledit.RemoveSeqItemByKeyWithOptions(next, []string{"credentials"}, "name", name,
			yamledit.RemoveOptions{DropEmptyParents: true})
		if err != nil {
			return accountsRmPlan{}, nil, nil, userErr("credentials.%s: %v", pluginwire.Printable(name), err)
		}
		next = n
		for _, p := range plan.kept {
			n, err := yamledit.UpsertSeqItemListByKey(next, []string{"pools"}, "name", p.Name, "members", p.Members)
			if err != nil {
				return accountsRmPlan{}, nil, nil, userErr("nothing was written: pools.%s.members: %v", pluginwire.Printable(p.Name), err)
			}
			next = n
		}
		// An empty pool has no members key (D5134).
		for _, pool := range plan.emptied {
			n, err := yamledit.RemoveSeqItemFieldByKey(next, []string{"pools"}, "name", pool, []string{"members"})
			if err != nil {
				return accountsRmPlan{}, nil, nil, userErr("nothing was written: pools.%s.members: %v", pluginwire.Printable(pool), err)
			}
			next = n
		}
		// A craft's access that named the entry goes on the same bytes: the
		// entry it named is gone, so an access left behind resolves to no
		// credential at all (accountsRmPlan.crafts). The sentence this run
		// prints names every key it clears, and `fugaro accounts craft set` is
		// what puts one back.
		for _, craft := range plan.crafts {
			n, err := yamledit.RemoveKeyWithOptions(next, []string{"crafts", craft, "access"},
				yamledit.RemoveOptions{DropEmptyParents: true})
			if err != nil {
				return accountsRmPlan{}, nil, nil, userErr("crafts.%s.access: %v", craft, err)
			}
			next = n
		}
		// The explicit unset, on the same bytes (D2607, F22): silence in this file
		// keeps the node's own blocks, so a credential taken away here without the
		// record would go on being served by the node and spent by every craft
		// that named it. The record is the only statement that the credential was
		// removed rather than never declared, and the publish this write's own
		// hook runs is what acts on it.
		if next, err = yamledit.AddListItem(next, []string{"node_removals", "craft_credentials"}, name); err != nil {
			return accountsRmPlan{}, nil, nil, userErr("node_removals.craft_credentials: %v", err)
		}
		// A craft whose access was the whole of what this file stated goes with
		// the entry — the block had the one leaf — and it is recorded too: the
		// node would fill the access of a craft the file no longer states from
		// its own copy, which is the removed credential (publishedCrafts). A
		// craft that keeps a model is not removed and is not recorded here: half
		// of it is still the owner's, and the node's access for it is the
		// publish's own question (F24, reported rather than decided here).
		for _, craft := range plan.crafts {
			if lc.Crafts.Of(craft).Model != "" {
				continue
			}
			plan.craftsGone = append(plan.craftsGone, craft)
			if next, err = yamledit.AddListItem(next, []string{"node_removals", "crafts"}, craft); err != nil {
				return accountsRmPlan{}, nil, nil, userErr("node_removals.crafts: %v", err)
			}
		}
	}
	// The edit is read back strictly before it is written, as add's is: a file
	// this Fugaro cannot load is a file the owner's very next command refuses,
	// and this command is the one that can leave one.
	after, err := localcfg.ParseJoined(next)
	if err != nil {
		return accountsRmPlan{}, nil, nil, userErr("the local config this would write does not read back: %v", err)
	}
	after.FillLike(lc)
	return plan, next, after, nil
}

// accountsRmTyped is whether this account carries a typed half: the entry in
// the credentials block that names it as the credential a craft or a pool may
// spend. Every type this release can define is one `accounts add --type` wrote
// — the loader refuses the others (config.ValidateCredentials) — so an entry
// that parses is this pair's own and goes with the account, which is what makes
// the removal symmetric with the write for a key credential too: leaving
// credentials.<name> behind beside a deleted credential-<name>-key is exactly
// the entry-without-a-value state add's own --type refusal keeps out of the
// file.
func accountsRmTyped(lc *localcfg.Config, name string) bool {
	c, ok := config.CredentialNamed(lc.Credentials, name)
	return ok && slices.Contains(config.SupportedCredentialTypes(), c.Type)
}

// accountsRmPoolMember answers what this account's typed entry going away does
// to the pools that list it: each loses every occurrence of it and keeps the
// order of the rest (D5113), and one it was the whole of stays, empty (D5131).
// A pool left listing a member no block defines is the file this config's own
// loader refuses.
func accountsRmPoolMember(lc *localcfg.Config, name string) (emptied []string, kept []config.Pool) {
	for _, p := range lc.Pools {
		if !slices.Contains(p.Members, name) {
			continue
		}
		p.Members = slices.DeleteFunc(slices.Clone(p.Members), func(m string) bool { return m == name })
		if len(p.Members) == 0 {
			emptied = append(emptied, p.Name)
			continue
		}
		kept = append(kept, p)
	}
	return emptied, kept
}

// accountsRmPublishable refuses a removal whose publish would be refused, while
// the bundle entry, the config and the secret are all still there: the delete
// cannot be undone, so everything that could refuse after it is asked first
// (D5112, D5131). A node newer than the file is refused too, since that publish
// re-seeds the file instead of publishing the removal. It answers what to warn
// of the pools the removal empties.
//
// The pools only the node holds are asked about even where the publish passes:
// an account with no credentials entry keeps its entry on the node, so the
// publish would leave such a pool listing it.
func accountsRmPublishable(ctx context.Context, cmd *cobra.Command, lc, after *localcfg.Config, path string, old, next []byte, plan accountsRmPlan) ([]string, error) {
	stage, m, err := publishPlan(ctx, cmd, path, next)
	node, unread := ownPublishedPolicy(ctx, lc)
	why := cmp.Or(nodeOnlyPoolRefusal(node, lc, plan.name), publishedCraftRefusal(node, after, plan.name))
	switch {
	case why != "":
		return nil, userErr("nothing was written: %s", why)
	case nodeOnlyCredential(node, lc, plan.name):
		// Only the node types it, and `pool add` takes no member this config
		// does not type.
		return nil, userErr("nothing was written: this config has no credentials entry for %s: run this from the config that does", pluginwire.Printable(plan.name))
	case err != nil:
		return nil, err
	case unread != nil:
		return nil, unwrittenErr(unread)
	case m != nil && m.generations != nil:
		return nil, userErr("nothing was written: the published policy is newer than this config: run `fugaro update` first")
	}
	// A pool the file already holds empty is published with its account while
	// the hold stands.
	stillListed := func(p config.Pool) bool {
		q, ok := accountsPoolOf(after, p.Name)
		return ok && len(q.Members) == 0 && slices.Contains(p.Members, plan.name)
	}
	// The file's pools are not the whole of it: with no terminal the publish
	// carries the removal alone (D5129), so a member waiting in the file is
	// left out of the node and a pool the removal empties there is empty to an
	// older release though the file keeps a member (#6949).
	emptied := plan.emptied
	if len(emptied) == 0 && slices.ContainsFunc(craftPoolsOf(node), func(p config.Pool) bool { return slices.Contains(p.Members, plan.name) }) {
		if emptied, err = cutEmptiedPools(ctx, cmd, path, old, next, nil); err != nil {
			return nil, err
		}
	}
	if len(emptied) > 0 || slices.ContainsFunc(craftPoolsOf(node), stillListed) {
		if held := emptyPoolHold(ctx, lc); held != "" {
			return nil, userErr("nothing was written: an older release cannot read an empty pool (%s): run `fugaro update` first", held)
		}
	}
	doc, err := accountsRmDocDryRun(ctx, after, projectPublishOptions{DryRun: true})
	switch {
	case err != nil:
		return nil, unwrittenErr(err)
	case doc.Refused != nil:
		return nil, unwrittenErr(doc.Refused)
	case doc.Conflict != nil:
		return nil, userErr("nothing was written: %v, with fugaro update", doc.Conflict)
	}
	r := newInitRun(cmd, &initOptions{door: accountsRmDoor, asJSON: true})
	r.setProject(after)
	r.settlePublishedCatalog(ctx, after)
	spec, err := installOptions(r.o, after)
	if err == nil {
		err = schedulesReadable(spec, after)
	}
	if err != nil {
		return nil, unwrittenErr(err)
	}
	if m != nil && m.writesNode() {
		if m.firstPublish && admitsNoRepository(m.pub) {
			// The converge passes --json's posture, so this one refuses at a
			// terminal too.
			return nil, userErr("nothing was written: the first policy would admit no repository: run `fugaro repos add` first")
		}
		if !m.firstPublish && !stdinIsTerminal(cmd.InOrStdin()) && accountsRmHeldBack(ctx, stage, m, old, next, plan.name) {
			return nil, userErr("nothing was written: publishing this needs a terminal: run `%s` at one", accountsRmCommand(plan))
		}
	}
	return emptyPoolWarnings(lc, after, node), nil
}

// accountsRmHeldBack is whether a publish with no terminal would leave the
// removal out, as policyMigrationConfirm decides it: the node would keep the
// account whose secret is gone. It narrows m, which is this check's own. The
// cut is the whole of what goes out, so a craft the cut node still names the
// account with is the same hole read from the other side: the file states
// another access, the cut keeps the node's own, and the removal goes out alone.
func accountsRmHeldBack(ctx context.Context, s *policyMigrateStage, m *policyMigration, old, next []byte, name string) bool {
	s.e.r.o.wroteOver, s.e.r.o.wrote = old, next
	s.nameOwnEdit(ctx, m)
	loosening := m.loosening()
	switch {
	case len(loosening) == 0:
		return false
	case m.named:
		if !m.cutToNamed(io.Discard, "", "", false) {
			return true
		}
		return cutCraftNaming(m.payload(), name)
	}
	return !m.grantOnly(loosening)
}

// cutCraftNaming is whether a policy a no-terminal publish would write still
// names name with a craft: the cut keeps the node's own access where the file
// states another edit, so the access would name the credential whose secret is
// gone. A name a pool of the same policy carries is the pool, which stays; a
// node that will not read fails closed.
func cutCraftNaming(raw []byte, name string) bool {
	pol, err := decodedNode(raw)
	if err != nil || pol == nil {
		return true
	}
	if slices.ContainsFunc(craftPoolsOf(pol), func(p config.Pool) bool { return p.Name == name }) {
		return false
	}
	crafts := policyCraftsOf(pol)
	if crafts == nil {
		return false
	}
	return slices.ContainsFunc(config.CraftNames, func(craft string) bool { return crafts.Of(craft).Access == name })
}

// craftsNaming is the crafts whose access names this credential or pool, in
// config.CraftNames' order: the keys a removal of that name clears with it
// (`accounts rm` for a typed entry, `accounts pool rm` for a pool).
func craftsNaming(lc *localcfg.Config, name string) []string {
	var out []string
	for _, craft := range config.CraftNames {
		if lc.Crafts.Of(craft).Access == name {
			out = append(out, craft)
		}
	}
	return out
}

// craftAccessKeys spells those crafts' keys for a sentence: the whole of what a
// write clears, named one by one so the owner can read which crafts it moved.
func craftAccessKeys(crafts []string) string {
	keys := make([]string, 0, len(crafts))
	for _, craft := range crafts {
		keys = append(keys, "crafts."+craft+".access")
	}
	return strings.Join(keys, " and ")
}

// accountsRmSession is this command's own refusal in a coding agent's session
// (spec §4's last line, D1181's rule): what a session reads when no gate spoke
// at all — a project this program could not read as managed, or a mark read that
// did not answer, the two cases a mark that cannot be read is not a permission
// for. A managed project's gate refuses a session's `accounts rm` as a class
// (accountsRmRules), and that refusal reaches the session in the gate's own
// words instead of this one (accountsRmGate).
func accountsRmSession(marker string, plan accountsRmPlan, command string) error {
	return userErr("refusing to remove %s in a coding agent's session (%s is set): nothing written, the secret %s stays; run this at your own terminal: %s",
		pluginwire.Printable(plan.name), marker, plan.secretID, command)
}

// accountsRmGate is the whole of this command's call of the gate, add's shape
// (accounts_managed.go): read, judge, admit. It answers the value the write
// below is decided under (the zero value is "not managed", which keeps today's
// refusal), the gate itself — whose recorded call the caller makes after its
// write — and the gate's own refusal, in the gate's own words, when the gate
// refused the document.
//
// doc is the file as this command would write it, and it is the same bytes the
// rules were read from and the same bytes the caller applies.
func accountsRmGate(ctx context.Context, cmd *cobra.Command, lc *localcfg.Config, plan accountsRmPlan, doc []byte) (initflow.Managed, managedGate, error) {
	marker := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin()))
	if marker == "" {
		return initflow.Managed{}, managedGate{}, nil
	}
	clients, err := newInitClients(ctx, lc)
	if err != nil {
		return initflow.Managed{}, managedGate{}, nil
	}
	_, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return initflow.Managed{}, managedGate{}, nil
	}
	gate, err := readManagedGate(ctx, managedGateEnv{lc: lc, s: clients.Storage, crm: clients.CRM, db: db}, managedGateFacts{
		Subcommand: "accounts rm",
		Argv:       os.Args[1:],
		// What this command would have written, for the ownership question
		// D1017 asks with the database it is about to write.
		Declined:    "nothing was removed",
		AgentMarker: marker,
		// The whole-project inventory (D59) is `fugaro managed apply`'s read and
		// is not consulted on this path: a command that has none passes false.
		InventoryFallback: false,
	})
	if err != nil {
		// No installation to read, a mark that did not answer, or the ownership
		// question's own refusal: the project is not one this program can prove
		// is managed, so the session keeps this command's refusal and nothing is
		// recorded.
		return initflow.Managed{}, managedGate{}, nil
	}
	conv := managedmode.ConvergeRefused(doc, accountsRmRules(plan))
	// This step is the ordinary edit the diff describes and not the loosened
	// ceiling D846 reserves: the declaration's own rules refuse that one here.
	m, err := gate.admit(ctx, conv)
	if err == nil {
		return m, gate, nil
	}
	if errors.Is(err, managedmode.ErrNotConverged) {
		return m, gate, &ExitError{Code: ExitUserError, Err: err}
	}
	// The second read did not answer, immediately before the write: a mark that
	// cannot be read is not a permission.
	return initflow.Managed{}, managedGate{}, nil
}

// accountsRmRules is why the gate refuses a coding agent's session, the only
// caller it judges: the removal deletes a credential, which is the owner's. No
// repository is read for a reference: every fugaro.yaml key that named an
// account is retired and dropped (config.Scopes).
func accountsRmRules(plan accountsRmPlan) []string {
	return []string{"a coding agent's session removes no credential: run `" + accountsRmCommand(plan) + "` in your own terminal window"}
}

// accountsRmWhat is the sentence the run prints before it makes any of them
// (spec §4 step 2): every change
// this command makes — the declaration, the secret it
// deletes, the publish and the deploy behind them — and, because a deleted
// secret is the change the provider knows nothing about, the sentence that says
// what deleting it does NOT do (D866). The secret's ID is here for the same
// reason: it is named before it goes, so whoever reads the run knows which
// credential this is.
func accountsRmWhat(plan accountsRmPlan) string {
	parts := []string{}
	parts = append(parts, fmt.Sprintf("remove claude_accounts.%s",
		pluginwire.Printable(plan.name)))
	if plan.typed {
		parts = append(parts, fmt.Sprintf("remove credentials.%s (the typed entry the account was declared with)",
			pluginwire.Printable(plan.name)))
		if len(plan.crafts) > 0 {
			parts = append(parts, fmt.Sprintf("clear %s, which named that entry and would have nothing to spend without it",
				craftAccessKeys(plan.crafts)))
		}
		for _, p := range plan.kept {
			parts = append(parts, fmt.Sprintf("remove %s from pools.%s.members (keeps %s)",
				pluginwire.Printable(plan.name), pluginwire.Printable(p.Name), strings.Join(p.Members, ", ")))
		}
		for _, p := range plan.emptied {
			parts = append(parts, fmt.Sprintf("remove %s from pools.%s.members (the pool stays, empty)",
				pluginwire.Printable(plan.name), pluginwire.Printable(p)))
		}
		parts = append(parts, "record the removal in node_removals, so this run's own publish takes the typed entry off the node instead of leaving it served")
		if len(plan.craftsGone) > 0 {
			parts = append(parts, fmt.Sprintf("record crafts %s as removed with it, which had nothing but that access and would otherwise be served from the node",
				strings.Join(plan.craftsGone, ", ")))
		}
	}
	parts = append(parts,
		fmt.Sprintf("delete the secret %s (Secret Manager's own delete, which cannot be undone here)", plan.secretID),
		fmt.Sprintf("deleting the secret does not revoke the token at the provider: %s's token stays valid until it expires or you revoke it in Anthropic's own console, which no command here reaches",
			pluginwire.Printable(plan.name)),
		"publish and deploy, so the job the account owned is gone")
	return strings.Join(parts, "; ")
}

// accountsRmCommand is the command a refusal in a coding agent's session prints
// for the person to run at their own terminal: this same removal, spelled
// whole, because nothing they type here is remembered.
func accountsRmCommand(plan accountsRmPlan) string {
	return "fugaro accounts rm " + quoteWord(plan.name)
}

// accountsRmInFlight refuses while a live run is served by the account: model
// credentials are re-read on every call, so removing the entry fails its next
// one. Stated limits: a run records its credential only after its first
// answered call, so one not yet answered reads "" and is not seen, and a run
// that starts between this read and the write below is not seen either.
func accountsRmInFlight(ctx context.Context, lc *localcfg.Config, name string) error {
	_, db, err := budgetDBFor(ctx, lc)
	if err == nil {
		var agents map[string]map[string]budget.AgentEntry
		if agents, err = inFlightRegistry(ctx, db, lc); err == nil {
			return accountsRmServed(agents, name)
		}
	}
	return userErr("nothing was written: live runs unreadable: %s", safetext.Clip(oneLine(err.Error()), 96))
}

// accountsRmServed refuses when a registry entry is served by name.
func accountsRmServed(agents map[string]map[string]budget.AgentEntry, name string) error {
	var refs []task.Ref
	for slug, runs := range agents {
		for id, e := range runs {
			if e.Credential == name {
				refs = append(refs, task.Ref{Slug: slug, RunID: id})
			}
		}
	}
	if len(refs) == 0 {
		return nil
	}
	shown := task.DisplayRuns(refs)
	ids := make([]string, 0, len(refs))
	for _, r := range refs {
		ids = append(ids, shown[r])
	}
	slices.Sort(ids)
	runs := "run"
	if len(ids) > 1 {
		runs = "runs"
	}
	return userErr("nothing was written: %s serves live %s %s; remove it once they end (fugaro runs ls)",
		pluginwire.Printable(name), runs, strings.Join(ids, ", "))
}

// errAccountsRmNoOrphan is an orphan-only removal that found no orphan: the
// token is still there, or no review-signing key is.
var errAccountsRmNoOrphan = errors.New("no orphan review-signing key")

// accountsRmBundle removes entry and the account's two review-signing keys from
// the credentials bundle in one verified version. An absent entry, container or
// version is not an error. With orphan set it removes only the keys, and only
// while entry is gone, answering errAccountsRmNoOrphan otherwise.
func accountsRmBundle(ctx context.Context, cmd *cobra.Command, lc *localcfg.Config, name, entry string, orphan bool) error {
	noEntry := error(nil)
	if orphan {
		noEntry = errAccountsRmNoOrphan
	}
	store, err := openBundleStore(ctx, lc)
	if err != nil {
		return err
	}
	// No container holds no entry: Terraform creates it only for a config
	// with a repository job (bundleNextStep).
	if _, err := store.svc.Projects.Secrets.Get(store.parent()).Context(ctx).Do(); err != nil {
		var ge *googleapi.Error
		if errors.As(err, &ge) && ge.Code == http.StatusNotFound {
			return noEntry
		}
		return remoteErr(store.apiErr("read", err), nil)
	}
	before, err := store.access(ctx, "latest")
	switch {
	case errors.Is(err, errNoBundleVersion):
		return noEntry
	case errors.Is(err, errBundleDisabled):
		return credsDisabledRefusal(store.id, "written")
	case err != nil:
		return remoteErr(err, nil)
	}
	if _, err := credsvc.ParseBundle(before.raw); err != nil {
		return credsDocRefusal(store.id, err)
	}
	root, rootMap, err := bundleNodes(before.raw)
	if err != nil {
		return err
	}
	keys := []string{config.ReviewSigningKeySecret(name), config.ReviewSigningKeyPreviousSecret(name)}
	entries := append([]string{entry}, keys...)
	if orphan {
		// A key credential of the name is a live token too.
		if bundleHasKey(rootMap, entry) || bundleHasKey(rootMap, config.CredentialSecret(name)) {
			return noEntry
		}
		entries = keys
	}
	var removed []string
	keyGone := false
	for _, e := range entries {
		if bundleHasKey(rootMap, e) {
			deleteBundleNode(rootMap, e)
			removed = append(removed, safetext.Field(e))
			keyGone = keyGone || e != entry
		}
	}
	if len(removed) == 0 {
		return noEntry
	}
	if len(rootMap.Content) == 0 {
		if orphan {
			return userErr("nothing was written: the bundle holds only %s's signing keys; set another with fugaro creds set first", pluginwire.Printable(name))
		}
		if !keyGone {
			return userErr("nothing was written: %s is the bundle's last credential; set another with fugaro creds set first", pluginwire.Printable(name))
		}
		return userErr("nothing was written: the bundle holds only %s and its signing keys; set another with fugaro creds set first", pluginwire.Printable(name))
	}
	doc, err := marshalBundle(root)
	if err != nil {
		return err
	}
	if _, err := credsvc.ParseBundle(doc); err != nil {
		return credsDocRefusal(store.id, err)
	}
	st := report.New(report.Options{}).Step("Removing " + strings.Join(removed, ", "))
	res, err := bundleAddVerified(ctx, cmd, st, store, before, doc, nil)
	var ee *ExitError
	if errors.As(err, &ee) {
		// The lost-update refusals end on the retry a set makes. A removal's is
		// this command again, after the lost entry is set back when another
		// writer's version was dropped (credsLostUpdateBefore).
		if msg, ok := strings.CutSuffix(ee.Err.Error(), "set the credential again"); ok {
			retry := "run `fugaro accounts rm " + quoteWord(name) + "` again"
			if strings.Contains(msg, "the entry it lost is not") {
				retry = "set the lost credential again with fugaro creds set, then " + retry
			}
			return userErr("%s%s", msg, retry)
		}
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "removed %s from %s (version %s)\n", strings.Join(removed, ", "), safetext.Field(store.id), safetext.Field(res.version))
	return nil
}

// accountsRmDelete deletes the account's secret through the store's own Delete
// — the first caller of it in this tree — and answers the line the block prints
// for the secret. A secret the store does not have is not a failure: a delete
// that 404s has reached the state this step exists for, and reporting it as an
// error would send the owner back to a declaration this command already
// removed.
//
// Every other failure leaves the config written and the credential still there,
// which is the state this file may not leave behind, so the file is put back
// first (accountsRmRestore) and the command stops before the converge.
func accountsRmDelete(cmd *cobra.Command, lc *localcfg.Config, path string, wrote, back []byte, plan accountsRmPlan) (string, error) {
	deleted, err := accountsRmDeleteSecret(cmd.Context(), lc, plan.secretID)
	switch {
	case err == nil && deleted:
		return "deleted: " + plan.secretID, nil
	case err == nil:
		return "already gone: " + plan.secretID, nil
	}
	if rerr := accountsRmRestore(cmd, path, wrote, back, plan.name); rerr != nil {
		return "", rerr
	}
	return "", remote(fmt.Errorf("deleting the secret %s: %w; %s was put back the way it was, so claude_accounts.%s is declared again and nothing was converged — run this again once the delete works",
		plan.secretID, err, path, pluginwire.Printable(plan.name)))
}

// accountsRmDeleteSecret makes the call. ok is false for a secret the store
// does not have.
func accountsRmDeleteSecret(ctx context.Context, lc *localcfg.Config, id string) (ok bool, err error) {
	// openCloudFor is what every cloud-writing command opens through, and here
	// it is also the fence a delete needs before it runs: it reads the project
	// marker out of the runs bucket and refuses a project whose marker names
	// another one, so a config pointed at the wrong installation cannot delete
	// a credential in it.
	env, err := openCloudFor(ctx, lc)
	if err != nil {
		return false, err
	}
	defer env.Close()
	sm, err := gcp.NewSecrets(ctx, env.gcp)
	if err != nil {
		return false, remote(err)
	}
	if err := sm.Delete(ctx, id); err != nil {
		if accountsRmAbsent(err) {
			return false, nil
		}
		return false, remote(err)
	}
	return true, nil
}

// accountsRmAbsent reports whether a refused delete is Secret Manager saying
// the secret is not there: the one failure whose goal state is already reached.
func accountsRmAbsent(err error) bool {
	var ae *googleapi.Error
	return errors.As(err, &ae) && ae.Code == http.StatusNotFound
}

// accountsRmRestore puts the local config back the way this command found it,
// after a step that failed behind the write. It is the same compare-and-swap
// the write path itself makes, through the same reader
// (readSettingsCurrent, which is the reader the write used): the file is put
// back only while it still holds what this command wrote, because a file that
// moved belongs to a later edit and writing the older bytes over it would
// discard that edit. That case, and a file the restore cannot read or write,
// are reported with what the file is left holding — the account declared
// nowhere while its secret is still there — and never smoothed over.
func accountsRmRestore(cmd *cobra.Command, path string, wrote, back []byte, name string) error {
	current, err := readSettingsCurrent(settingsEdit{Path: path, Kind: settingsDocLocal})
	switch {
	case err != nil:
		return remote(fmt.Errorf("%s was not read back to put it back: %v — claude_accounts.%s is gone from it and the secret is still there: put the entry back by hand before anything else runs", path, err, pluginwire.Printable(name)))
	case !sameConfig(path, current, wrote):
		return remote(fmt.Errorf("%s changed while this ran, so it was not put back: it does not declare claude_accounts.%s and the secret is still there — read it and put back what belongs there by hand before anything else runs", path, pluginwire.Printable(name)))
	}
	if err := localcfg.WriteConfigFile(path, back); err != nil {
		return remote(fmt.Errorf("putting %s back failed: %v — claude_accounts.%s is gone from it and the secret is still there: put the entry back by hand before anything else runs", path, err, pluginwire.Printable(name)))
	}
	fmt.Fprintf(cmd.OutOrStdout(), "put %s back the way it was: claude_accounts.%s is declared again and nothing was converged\n",
		path, pluginwire.Printable(name))
	return nil
}

// sameConfig reports whether current, a joined read of path, is the document
// the write of wrote left there: a write then a read reorders keys.
func sameConfig(path string, current, wrote []byte) bool {
	canon, err := localcfg.CanonicalConfig(path, wrote)
	return err == nil && bytes.Equal(current, canon)
}

// accountsRmConverge is spec §4 step 3: the same publish and deploy as add,
// through add's own runner over the registered stages, so the job the account
// owned is gone from the installation and the node no longer names it.
//
// It is also where the removal's own chain is settled (AP6). The record was
// written before this run, with the steps the change owes (runAccountsRm's own
// chainSave), and what this returns is the command's answer about them: the
// steps the stages answered are cleared, and a step the run did not finish
// keeps its entry, prints D1563's sentence and makes the command exit non-zero.
// A stage that FAILED ends the run here instead, with the record holding every
// step: the change is saved and nothing about it is live, which is what the
// sentence beside the stage's own error says.
func accountsRmConverge(ctx context.Context, cmd *cobra.Command, lc *localcfg.Config, wrote, before []byte, path string, plan accountsRmPlan, secret string, queued *apply.Pending, names []string) error {
	// The removal's own account (CL7a), filed under the removal's own name: the
	// block below is stdout, so the run's steps go to stderr, which is where
	// this command's converge already accounted for itself.
	run := stepRunFor(cmd, "accounts-rm", cmd.ErrOrStderr())
	defer run.close()
	stages, held, err := accountsAddRunStages(ctx, cmd, run, lc, path, wrote, before, accountsRmDoor)
	if err != nil {
		// The steps this command wrote to the record are still owed, every one
		// of them, and the sentence that finishes them goes beside the stage's
		// own error: a person who reads only the error line would re-run this
		// command, and the record would read as a removal nobody remembers.
		applyKeptLine(cmd.OutOrStdout(), names)
		return err
	}
	// The publish line is read off the node and never off the derivation the
	// write announced: the derivation is what the publish would write, and a
	// block that claimed the node had dropped the account without reading it
	// would be the one sentence this command may not print.
	carried, why := accountsRmNode(ctx, lc, plan.name)
	accountsRmReport(cmd, stages, plan, secret, carried, why, held)
	return chainSettle(cmd, lc, path, queued, names, stages, held)
}

// accountsRmChanges is the change `accounts rm` makes, as apply's table is
// keyed: a model account of this project. One row, whichever half of the
// removal a run makes — the entry, the declaration, its secret and its job are
// one change to the installation, and the steps that make it live are the
// policy node, the deployed job set and this checkout's repository root
// (ResourceAccount's own comment).
func accountsRmChanges() []apply.Change {
	return []apply.Change{{Kind: apply.Resource, Key: apply.ResourceAccount}}
}

// accountsRmNode reads accounts.<name> back off the published node. It is
// add's reader's twin and not add's own (accountsAddNodeAccount): a removal
// needs the fact that the node no longer carries the account. why says why the
// node could not be read, and is "" when it was.
func accountsRmNode(ctx context.Context, lc *localcfg.Config, name string) (carried bool, why string) {
	_, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return false, oneLine(err.Error())
	}
	_, found, raw, err := readPolicyNode(ctx, db, lc)
	switch {
	case err != nil:
		return false, oneLine(err.Error())
	case !found:
		return false, "nothing is published at " + projectpolicy.PathShared()
	}
	p, err := publishedPolicyOf(raw, found)
	if err != nil {
		return false, oneLine(err.Error())
	}
	_, ok := p.Accounts[name]
	return ok, ""
}

// accountsRmPublishedUse refuses an orphan-key removal of a name the published
// policy uses, or when the node cannot be read.
func accountsRmPublishedUse(ctx context.Context, lc *localcfg.Config, name string) error {
	used, read := publishedPolicyUses(ctx, lc, name)
	if !read {
		return userErr("nothing was written: the published policy was not read to check %s is unused; run this again once it reads", pluginwire.Printable(name))
	}
	if used {
		return userErr("nothing was written: the published policy uses %s, so its review-signing keys are live and stay", pluginwire.Printable(name))
	}
	return nil
}

// publishedPolicyUses reports whether the published policy uses name as its
// default, an account or a stage's account; read is false where the node could
// not be read. Nothing published uses no name.
func publishedPolicyUses(ctx context.Context, lc *localcfg.Config, name string) (used, read bool) {
	_, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return false, false
	}
	_, found, raw, err := readPolicyNode(ctx, db, lc)
	if err != nil {
		return false, false
	}
	if !found {
		return false, true
	}
	p, err := publishedPolicyOf(raw, found)
	if err != nil {
		return false, false
	}
	_, account := p.Accounts[name]
	return account || p.DefaultClaudeAccount == name || slices.Contains(slices.Collect(maps.Values(p.ClaudeAccountStages)), name), true
}

// accountsReportRow is one line of the accounts commands' closing block. The
// space before rest is outside the column, so a long name never runs into it.
func accountsReportRow(w io.Writer, label, value, rest string) {
	fmt.Fprintf(w, "%-10s%-17s %s\n", label, pluginwire.Printable(value), rest)
}

// accountsRmReport is the command's answer: one block naming what each step
// did, read off what happened, and then the one line that says what is left.
//
// A step that was skipped or that could not be read says so in the stage's own
// words or in the reader's, so a project with no budget backend is a sentence
// rather than a silent "gone" — and the two states that would mean the removal
// did not reach the installation (a node that still carries the account, a node
// the reader could not reach) are named as what they are.
func accountsRmReport(cmd *cobra.Command, stages map[string]initflow.StageResult, plan accountsRmPlan, secret string, carried bool, why string, held bool) {
	w := cmd.OutOrStdout()
	row := func(label, value, rest string) { accountsReportRow(w, label, value, rest) }
	gone := "claude_accounts." + pluginwire.Printable(plan.name) + " removed"
	if plan.typed {
		gone += ", and credentials." + pluginwire.Printable(plan.name) + " with it"
	}
	row("account", plan.name, gone)
	// The account's name is the value column and the secret's ID opens the
	// rest, as add's report has it: the ID is longer than that column, so
	// naming it there would run into the sentence that says what happened to
	// it ("credential-team-a-keydeleted: …").
	row("secret", plan.name, plan.secretName+" "+secret)
	row("publish", "policy node", accountsRmPublishLine(plan, stages[initflow.Policy], carried, why))
	if held {
		fmt.Fprintln(w, accountsUpdateLeftLine)
		return
	}
	fmt.Fprintln(w, accountsRmLastLine(plan))
}

// accountsRmPublishLine is what the published node now carries for this
// account, read back from the node: gone, still carried (which no publish of
// the config this command wrote should have left), or unread in the reader's
// own words.
func accountsRmPublishLine(plan accountsRmPlan, st initflow.StageResult, carried bool, why string) string {
	if st.State == initflow.Skipped {
		return "skipped: " + oneLine(st.Detail)
	}
	switch {
	case why != "":
		return "not read: " + why
	case carried:
		return "the node still carries accounts." + pluginwire.Printable(plan.name) + ", and a publish of the config this wrote should have dropped it: run `fugaro update`"
	}
	return "accounts." + pluginwire.Printable(plan.name) + " is gone from " + projectpolicy.PathShared()
}

// accountsRmLastLine is the command's last line: the thing the owner does next,
// which is nothing. It is a run and never an update, as add's is, and what it
// says about the token is the half of D866 the owner needs after the fact:
// the installation no longer names the account, and the provider still does
// until the token expires or they revoke it there.
func accountsRmLastLine(plan accountsRmPlan) string {
	return fmt.Sprintf("Nothing else to run: %s is gone from this installation (the token is not revoked at the provider).\n",
		pluginwire.Printable(plan.name))
}
