package cli

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// This file takes accounts out of a pool and moves one to another: `pool rm
// NAME ACCOUNT...` and `pool move` (docs/pool-management, D5120).

func newAccountsPoolMoveCmd() *cobra.Command {
	var from, to string
	var shared bool
	cmd := &cobra.Command{
		Use:   "move ACCOUNT --to POOL [--from POOL]",
		Short: "Move one account from a pool to another, in one edit",
		Long: `Move ACCOUNT out of one pool and into --to, which must exist. --from may be
left out when one pool lists the account. An account --to already lists only
leaves the other pool. The pool left may end empty, and stays.

Without --shared the pools are your own, edited at the credentials service, and
a coding agent's session is refused. With --shared both are pools of this
project's config, written in one edit and published once.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if to == "" {
				return userErr("accounts pool move needs --to POOL: nothing was written")
			}
			if !shared {
				return personalPoolEdit(cmd, credsvc.PersonalPoolEditRequest{Op: "move", Pool: from, To: to, Members: args})
			}
			return runAccountsPoolMove(cmd, args[0], from, to)
		},
	}
	cmd.Flags().StringVar(&from, "from", "", "the pool to take the account from; needed when several list it")
	cmd.Flags().StringVar(&to, "to", "", "the pool the account joins")
	cmd.Flags().BoolVar(&shared, "shared", false, "move between pools of this project's config instead of your own")
	return cmd
}

// sharedPoolEdit is the selected project's config and the target a shared pool
// write lands in.
func sharedPoolEdit(cmd *cobra.Command, what string) (*localcfg.Config, localcfg.Selection, error) {
	sel, lc, err := settingsSelection()
	if err != nil {
		return nil, sel, err
	}
	return lc, sel, accessGateProject(cmd.Context(), lc, nil, "nothing was written", what)
}

// unstatedPoolRefusal is why a pool the config does not define cannot be edited.
func unstatedPoolRefusal(cmd *cobra.Command, lc *localcfg.Config, pool, account string) error {
	why, err := nodeOnlyWayOut(cmd.Context(), lc, account)
	if err != nil {
		return unwrittenErr(err)
	}
	if why != "" {
		return userErr("%s; nothing was written", why)
	}
	return userErr("pools.%s is not defined here: nothing was written", pluginwire.Printable(pool))
}

// nodeOnlyWayOut is nodeOnlyPoolRefusal over the policy as it is published now.
func nodeOnlyWayOut(ctx context.Context, lc *localcfg.Config, account string) (string, error) {
	node, err := ownPublishedPolicy(ctx, lc)
	return nodeOnlyPoolRefusal(node, lc, account), err
}

// poolWithout is the edit that takes accounts out of pool, and the members left.
func poolWithout(old []byte, pool config.Pool, accounts []string) (next []byte, rest []string, err error) {
	rest = slices.DeleteFunc(slices.Clone(pool.Members), func(m string) bool { return slices.Contains(accounts, m) })
	if len(rest) == 0 {
		next, err = yamledit.RemoveSeqItemFieldByKey(old, []string{"pools"}, "name", pool.Name, []string{"members"})
	} else {
		next, err = yamledit.UpsertSeqItemListByKey(old, []string{"pools"}, "name", pool.Name, "members", rest)
	}
	if err != nil {
		return nil, nil, userErr("pools.%s.members: %v", pluginwire.Printable(pool.Name), err)
	}
	return next, rest, nil
}

func runAccountsPoolTakeOut(cmd *cobra.Command, name string, accounts []string, o accountsPoolWriteOptions) error {
	if err := poolMembersRefusal(name, accounts, o); err != nil {
		return err
	}
	lc, sel, err := sharedPoolEdit(cmd, "removing a model pool's account")
	if err != nil {
		return err
	}
	pool, ok := accountsPoolOf(lc, name)
	if !ok {
		return unstatedPoolRefusal(cmd, lc, name, accounts[0])
	}
	for _, a := range accounts {
		if !slices.Contains(pool.Members, a) {
			return userErr("pools.%s does not list %s: nothing was written", pluginwire.Printable(name), pluginwire.Printable(a))
		}
	}
	command := "fugaro accounts pool rm " + quoteWord(name)
	for _, a := range accounts {
		command += " " + quoteWord(a)
	}
	return writePoolMembers(cmd, lc, sel, o.layer, name, func(old []byte) ([]byte, []*namedPool, string, error) {
		next, rest, err := poolWithout(old, pool, accounts)
		what := fmt.Sprintf("take %s out of pools.%s, leaving [%s]", strings.Join(accounts, ", "), pluginwire.Printable(name), strings.Join(rest, ", "))
		return next, []*namedPool{{name: name}}, what, err
	}, command+" --shared")
}

func runAccountsPoolMove(cmd *cobra.Command, account, from, to string) error {
	lc, sel, err := sharedPoolEdit(cmd, "moving a model pool's account")
	if err != nil {
		return err
	}
	dest, ok := accountsPoolOf(lc, to)
	if !ok {
		return userErr("no pool %s is defined here: create it with `fugaro accounts pool add %s %s --shared --owner EMAIL`; nothing was written",
			pluginwire.Printable(to), quoteWord(to), quoteWord(account))
	}
	if from == "" {
		var listing []string
		for _, p := range lc.Pools {
			if slices.Contains(p.Members, account) {
				listing = append(listing, p.Name)
			}
		}
		switch len(listing) {
		case 0:
			why, err := nodeOnlyWayOut(cmd.Context(), lc, account)
			if err != nil {
				return unwrittenErr(err)
			}
			if why != "" {
				return userErr("%s; nothing was written", why)
			}
			return userErr("no pool lists %s: nothing was written", pluginwire.Printable(account))
		case 1:
			from = listing[0]
		default:
			return userErr("%s is in pools %s: say which with --from; nothing was written",
				pluginwire.Printable(account), pluginwire.Printable(strings.Join(listing, ", ")))
		}
	}
	if from == to {
		return userErr("%s is already in pool %s: nothing was written", pluginwire.Printable(account), pluginwire.Printable(to))
	}
	source, ok := accountsPoolOf(lc, from)
	if !ok {
		return unstatedPoolRefusal(cmd, lc, from, account)
	}
	if !slices.Contains(source.Members, account) {
		return userErr("pools.%s does not list %s: nothing was written", pluginwire.Printable(from), pluginwire.Printable(account))
	}
	command := "fugaro accounts pool move " + quoteWord(account) + " --from " + quoteWord(from) + " --to " + quoteWord(to) + " --shared"
	return writePoolMembers(cmd, lc, sel, "", from, func(old []byte) ([]byte, []*namedPool, string, error) {
		next, rest, err := poolWithout(old, source, []string{account})
		if err != nil {
			return nil, nil, "", err
		}
		var list []string
		if added := poolMembersToAdd(dest.Members, []string{account}); len(added) > 0 {
			list = slices.Concat(dest.Members, added)
			dest.Members = list
		}
		source.Members = rest
		moved := &localcfg.Config{Pools: accountsPoolNext(lc, source)}
		if ps := config.ValidatePools(accountsPoolNext(moved, dest), lc.Credentials); len(ps) > 0 {
			return nil, nil, "", userErr("%s", ps[0].Message)
		}
		if ps := config.ValidatePoolPaths(poolsWithNewMembers(dest, list), lc.Credentials); len(ps) > 0 {
			return nil, nil, "", userErr("%s", ps[0].Message)
		}
		if next, err = accountsPoolAddEdit(next, to, list, accountsPoolWriteOptions{}); err != nil {
			return nil, nil, "", err
		}
		if err := unpublishedDestination(cmd.Context(), lc, next, account, from, to); err != nil {
			return nil, nil, "", err
		}
		what := fmt.Sprintf("move %s from pools.%s to pools.%s", pluginwire.Printable(account), pluginwire.Printable(from), pluginwire.Printable(to))
		return next, []*namedPool{{name: from}, {name: to, adds: []string{account}}}, what, nil
	}, command)
}

// unpublishedDestination refuses a move whose publish would take account out of
// from and leave to out, so that no published pool listed it.
func unpublishedDestination(ctx context.Context, lc *localcfg.Config, next []byte, account, from, to string) error {
	node, err := ownPublishedPolicy(ctx, lc)
	if err != nil {
		return unwrittenErr(err)
	}
	if left, ok := craftPoolNamed(node, from); !ok || !slices.Contains(left.Members, account) {
		return nil
	}
	after, err := localcfg.Parse(next)
	if err != nil {
		return userErr("the local config this would write does not read back: %v", err)
	}
	after.FillLike(lc)
	after, _ = givePoolsOfOneTheProject(after, node)
	pools, lines := publishedCraftPools(after, node, publishedCraftCredentials(after, node))
	if slices.ContainsFunc(pools, func(p config.Pool) bool { return p.Name == to }) {
		return nil
	}
	if p, _ := accountsPoolOf(after, to); p.Owner == "" {
		return userErr("pools.%s has no owner and is not published: set one with `fugaro accounts pool add %s --shared --owner EMAIL`; nothing was written",
			pluginwire.Printable(to), quoteWord(to))
	}
	return userErr("%s; nothing was written", strings.TrimSpace(strings.Join(lines, "; ")))
}

// cutPublish is whether a publish from here carries only this command's own
// change: its own gate (nameOwnEdit), so the check below reads the node the
// publish will.
func cutPublish(cmd *cobra.Command) bool {
	terminal := stdinIsTerminal(cmd.InOrStdin())
	return !terminal && agentMarker(os.Getenv, terminal) == ""
}

// cutEmptiedPools is after with the named pools a no-terminal publish would
// leave empty held empty too, and the last of their names: the publish carries
// only the command's own change (D5129), so a member still waiting in the file
// is left out and a pool the file keeps can reach the node with none.
func cutEmptiedPools(lc, after *localcfg.Config, node *projectpolicy.Policy, named []*namedPool) (*localcfg.Config, string) {
	pools, emptied := slices.Clone(after.Pools), ""
	for _, n := range named {
		if n == nil {
			continue
		}
		published, held := craftPoolNamed(node, n.name)
		had, stated := accountsPoolOf(lc, n.name)
		now, kept := accountsPoolOf(after, n.name)
		if !held || len(published.Members) == 0 || !stated || !kept {
			continue
		}
		// A published member the file keeps is left on the node; one the file
		// drops, or never listed, is not.
		if slices.ContainsFunc(published.Members, func(m string) bool {
			return !slices.Contains(had.Members, m) || slices.Contains(now.Members, m)
		}) {
			continue
		}
		for i := range pools {
			if pools[i].Name == n.name && len(pools[i].Members) > 0 {
				pools[i].Members, emptied = nil, n.name
			}
		}
	}
	if emptied == "" {
		return after, ""
	}
	out := *after
	out.Pools = pools
	return &out, emptied
}

// writePoolMembers writes an edit that takes members out of pools. A pool left
// empty waits for the update, and the routes it served are named once written.
func writePoolMembers(cmd *cobra.Command, lc *localcfg.Config, sel localcfg.Selection, layer, pool string,
	edit func(old []byte) (next []byte, named []*namedPool, what string, err error), command string,
) error {
	key := accountsPoolKey(pool, "members")
	row, ok := accountsPoolRow(key)
	if !ok {
		return userErr("%s: this fugaro has no registry row for a pool's members; upgrade it or file a bug", key)
	}
	wo := settingsWriteOptions{layer: layer}
	target, err := settingsResolveTarget(cmd.Context(), row, wo, lc, sel)
	if err != nil {
		return err
	}
	old, err := settingsReadDocument(target)
	if err != nil {
		return err
	}
	next, named, what, err := edit(old)
	if err != nil {
		return err
	}
	after, err := localcfg.Parse(next)
	if err != nil {
		return userErr("the local config this would write does not read back: %v", err)
	}
	after.FillLike(lc)
	emptied := ""
	for _, p := range after.Pools {
		if had, ok := accountsPoolOf(lc, p.Name); ok && len(had.Members) > 0 && len(p.Members) == 0 {
			emptied = p.Name
		}
	}
	var node *projectpolicy.Policy
	// With no terminal the publish carries only this command's own change
	// (D5129), so a member still waiting in the file is left out and a pool the
	// file keeps can reach the node with none: judge the pools as the node will
	// hold them, not as the file does.
	if emptied == "" && cutPublish(cmd) {
		node, _ = ownPublishedPolicy(cmd.Context(), lc)
		if node != nil {
			after, emptied = cutEmptiedPools(lc, after, node, named)
		}
	}
	var warnings []string
	if emptied != "" {
		if why := emptyPoolHold(cmd.Context(), lc); why != "" {
			return userErr("pools.%s would be empty: %s: run `fugaro update` first; nothing was written", pluginwire.Printable(emptied), why)
		}
		if node == nil {
			node, err = ownPublishedPolicy(cmd.Context(), lc)
			if err != nil {
				warnings = append(warnings, "the published policy was not read: routes only it holds are not listed")
			}
		}
		warnings = append(warnings, emptyPoolWarnings(lc, after, node)...)
	}
	if err := settingsLayerGate(cmd, target, wo, key, "", old, next); err != nil {
		return err
	}
	err = accountsPoolWrite(cmd, lc, settingsEdit{
		Path:    target.path,
		Old:     old,
		New:     next,
		What:    what,
		Kind:    target.kind,
		Command: command,
	}, key, named...)
	// A publish that fails leaves the file written, and the pool empty in it.
	if now, readErr := settingsReadDocument(target); readErr == nil && string(now) != string(old) {
		for _, w := range warnings {
			fmt.Fprintln(cmd.ErrOrStderr(), "warning: "+w)
		}
	}
	return err
}
