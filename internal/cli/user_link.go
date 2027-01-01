package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/shellword"
)

// newUserLinkCmd is `fugaro user link user:EMAIL [--github WHO] [--bitbucket WHO] [--ask]`.
func newUserLinkCmd() *cobra.Command {
	o := &cloudOptions{}
	cmd := &cobra.Command{
		Use:   "link user:EMAIL",
		Short: "Link a person to their GitHub or Bitbucket account",
		Long: `Link a person to their git accounts, so that a follow-up listens to their
pull request comments wherever they are an operator or admin.

Name an account by its ID, its handle (GitHub login, Bitbucket nickname) or its
display name, whole and in any case. Digits alone are read as a GitHub ID. A name
that fits no account or several links nobody and prints the candidates; --ask
shows a numbered list instead. fugaro user accounts prints the accounts.

Linking again replaces that host's account and keeps the other. A link gives no
role: fugaro user grant does. Only a project admin links people, at their own
terminal.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return userLink(cmd, o, args[0]) },
	}
	addCloudFlags(cmd, o)
	addAccountFlags(cmd)
	return cmd
}

// addAccountFlags registers the flags that name a person's git accounts. Each
// host's flag is its kind, which pickAccounts relies on.
func addAccountFlags(cmd *cobra.Command) {
	f := cmd.Flags()
	f.String(gitprov.KindGitHub, "", "the person's GitHub account: its ID (digits alone), login or display name")
	f.String(gitprov.KindBitbucket, "", "the person's Bitbucket account: its account_id, nickname or display name")
	f.String("repo", "", "the repository whose people a name is looked up among (default: the checkout's, else the project's only one on that host)")
	f.Bool("ask", false, "pick each account from a numbered list, at your own terminal")
}

// accountWords is the account flags cmd was given, for a line that repeats it.
func accountWords(cmd *cobra.Command) string {
	line := ""
	for _, name := range []string{gitprov.KindGitHub, gitprov.KindBitbucket, "repo"} {
		if f := cmd.Flags().Lookup(name); f != nil && f.Changed {
			line += " --" + name + " " + shellword.Quote(f.Value.String())
		}
	}
	if boolFlag(cmd, "ask") {
		line += " --ask"
	}
	return line
}

// hostID is where a keeps its account on one host.
func hostID(a *accesslib.Account, host string) *string {
	if host == gitprov.KindBitbucket {
		return &a.Bitbucket
	}
	return &a.GitHub
}

// newUserUnlinkCmd is `fugaro user unlink user:EMAIL`.
func newUserUnlinkCmd() *cobra.Command {
	o := &cloudOptions{}
	cmd := &cobra.Command{
		Use:   "unlink user:EMAIL",
		Short: "Unlink a person from their git accounts",
		Long: `Unlink a person from their GitHub and Bitbucket accounts. Their role stays:
fugaro user revoke takes it away. Only a project admin unlinks people, at their
own terminal.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return userUnlink(cmd, o, args[0]) },
	}
	addCloudFlags(cmd, o)
	return cmd
}

func userLink(cmd *cobra.Command, o *cloudOptions, arg string) error {
	if err := userLinkAgentRefusal(cmd, *o, "link "+shellword.Quote(arg)+accountWords(cmd)); err != nil {
		return err
	}
	if err := accountFlagsRefusal(cmd); err != nil {
		return err
	}
	member, err := userLinkMember(arg)
	if err != nil {
		return err
	}
	if !accountsNamed(cmd) {
		return userErr("nothing was written: pass --github or --bitbucket, or --ask to pick from a list")
	}
	lc, db, err := userLinkOpen(cmd, *o)
	if err != nil {
		return err
	}
	pick, err := pickAccounts(cmd, *o, lc, member)
	if err != nil {
		return err
	}
	if !pick.any() {
		fmt.Fprintln(cmd.OutOrStdout(), "Nobody was linked.")
		return nil
	}
	_, err = linkAccounts(cmd.Context(), cmd.OutOrStdout(), lc, db, pick)
	return err
}

// userLinkMember is the person these commands name, as the map stores them.
func userLinkMember(arg string) (string, error) {
	address, ok := strings.CutPrefix(arg, "user:")
	member, err := accesslib.Member(address)
	if !ok || err != nil {
		return "", userErr("nothing was written: %s is not a person: write user:EMAIL", cutRunes(safetext.Field(arg), 60))
	}
	return member, nil
}

func userUnlink(cmd *cobra.Command, o *cloudOptions, arg string) error {
	if err := userLinkAgentRefusal(cmd, *o, "unlink "+shellword.Quote(arg)); err != nil {
		return err
	}
	member, err := userLinkMember(arg)
	if err != nil {
		return err
	}
	lc, db, err := userLinkOpen(cmd, *o)
	if err != nil {
		return err
	}
	wrote, err := changeAccounts(cmd.Context(), lc, db, func(_ []accesslib.Grant, list []accesslib.Account) ([]accesslib.Account, error) {
		return withoutPerson(list, member), nil
	})
	switch {
	case err != nil:
		return err
	case !wrote:
		fmt.Fprintf(cmd.OutOrStdout(), "%s is not linked: nothing was written\n", safetext.Field(member))
	default:
		fmt.Fprintf(cmd.OutOrStdout(), "Unlinked %s.\n", safetext.Field(member))
	}
	return nil
}

// userLinkAgentRefusal is `user grant`'s fence: who a follow-up listens to is
// changed by a person. line is the command after `user`.
func userLinkAgentRefusal(cmd *cobra.Command, o cloudOptions, line string) error {
	m := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin()))
	if m == "" {
		return nil
	}
	if o.project != "" {
		line += " --project " + shellword.Quote(o.project)
	}
	return userErr("nothing was written: a person links accounts, at their own terminal. Run: %s user %s. %s", selfCommand(), line, initflow.AgentRefusal(m))
}

// userLinkOpen opens the project's database with userPair's checks. It leaves
// out installationMemberRefusal: a workspace keeps its projects' roles, and not
// their people's accounts.
func userLinkOpen(cmd *cobra.Command, o cloudOptions) (*localcfg.Config, *rtdb.Client, error) {
	ctx := cmd.Context()
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return nil, nil, err
	}
	sel, lc, err := selectProject(ctx, o)
	if err != nil {
		return nil, nil, err
	}
	// The budget admins are read from it (changeAccounts).
	if err := userLocalConfig(sel, lc); err != nil {
		return nil, nil, err
	}
	_, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return nil, nil, err
	}
	if err := checkDBProject(ctx, db, lc); err != nil {
		return nil, nil, err
	}
	return lc, db, requireOwnBudgetDB(ctx, lc, db, "nothing was written")
}

// linkAccounts links p.User to the accounts p names, prints what is now linked
// and returns it. An empty ID keeps that host's account.
func linkAccounts(ctx context.Context, out io.Writer, lc *localcfg.Config, db *rtdb.Client, p accountPick) (accesslib.Account, error) {
	var now accesslib.Account
	counts := false
	_, err := changeAccounts(ctx, lc, db, func(grants []accesslib.Grant, list []accesslib.Account) (next []accesslib.Account, err error) {
		now, counts, next, err = linkRows(grants, list, p.Account)
		return next, err
	})
	if err != nil {
		return now, err
	}
	fmt.Fprintln(out, accountLine(now, p.shown))
	if counts {
		fmt.Fprintln(out, "Linked.")
		return now, nil
	}
	grant := selfCommand() + " user grant"
	// The link has landed, so an unreadable member list costs only this hint.
	if member, err := installationMemberLinked(ctx, lc); err == nil && member {
		grant = installationMemberDoor("grant")
	}
	fmt.Fprintf(out, "Linked. It counts once they are an operator or admin: %s\n", grant)
	return now, nil
}

// checkLink refuses what linkAccounts would, and writes nothing.
func checkLink(ctx context.Context, lc *localcfg.Config, db *rtdb.Client, a accesslib.Account) error {
	_, _, err := judgeAccounts(ctx, lc, db, func(grants []accesslib.Grant, list []accesslib.Account) ([]accesslib.Account, error) {
		_, _, next, err := linkRows(grants, list, a)
		return next, err
	})
	return err
}

// linkRows is the map with a's accounts in it, the person's row in it, and
// whether a role of theirs makes the link count.
func linkRows(grants []accesslib.Grant, list []accesslib.Account, a accesslib.Account) (now accesslib.Account, counts bool, next []accesslib.Account, err error) {
	now = a
	// The implicit admins are left out: only a stored grant counts.
	in := accesslib.Input{Grants: grants}
	found, err := accesslib.FindMember(in, a.User)
	if err != nil {
		return now, false, nil, userErr("nothing was written: %w", err)
	}
	now.User = cmp.Or(found, a.User)
	role, _ := accesslib.Self(in, now.User)
	for _, row := range list {
		if accesslib.SameAddress(row.User, a.User) {
			now.GitHub, now.Bitbucket = cmp.Or(now.GitHub, row.GitHub), cmp.Or(now.Bitbucket, row.Bitbucket)
		}
	}
	// Every row, and not Holder, which answers nobody for an ID two people hold.
	for _, row := range list {
		if accesslib.SameAddress(row.User, a.User) {
			continue
		}
		for _, ids := range [][2]string{{now.GitHub, row.GitHub}, {now.Bitbucket, row.Bitbucket}} {
			if ids[0] != "" && ids[0] == ids[1] {
				return now, false, nil, userErr("nothing was written: %s is already linked to %s", ids[0], safetext.Field(row.User))
			}
		}
	}
	return now, role.AtLeast(accesslib.RoleOperator), append(withoutPerson(list, a.User), now), nil
}

// withoutPerson drops every row of one person, whatever the case of the
// address: a row left behind would keep an old account live.
func withoutPerson(list []accesslib.Account, member string) []accesslib.Account {
	return slices.DeleteFunc(slices.Clone(list), func(a accesslib.Account) bool {
		return accesslib.SameAddress(a.User, member)
	})
}

// changeAccounts writes what change makes of the map, for a project admin, and
// reports whether it wrote. A lost race is read and judged again.
func changeAccounts(ctx context.Context, lc *localcfg.Config, db *rtdb.Client, change func([]accesslib.Grant, []accesslib.Account) ([]accesslib.Account, error)) (bool, error) {
	for range userPairAttempts {
		accounts, next, err := judgeAccounts(ctx, lc, db, change)
		if err != nil {
			return false, err
		}
		if slices.Equal(next, accounts.List) {
			return false, nil
		}
		err = accesslib.WriteAccounts(ctx, db, next, accounts.ETag)
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, rtdb.ErrPermission):
			return false, userErr("no link was changed: only a project admin with roles/firebasedatabase.admin can link people")
		case !errors.Is(err, rtdb.ErrPrecondition):
			return false, dbErr(lc, err, true)
		}
	}
	return false, userErr("nothing was written: another admin changed the links on each of %d attempts; run this again", userPairAttempts)
}

// judgeAccounts reads the map and answers what change makes of it, for a
// project admin. It writes nothing.
func judgeAccounts(ctx context.Context, lc *localcfg.Config, db *rtdb.Client, change func([]accesslib.Grant, []accesslib.Account) ([]accesslib.Account, error)) (accesslib.Accounts, []accesslib.Account, error) {
	signedIn, err := callerOf(ctx, lc, userCallerLookup)
	if err != nil {
		return accesslib.Accounts{}, nil, userErr("nothing was written: who is signed in could not be read: %v", err)
	}
	accounts, err := accesslib.ReadAccounts(ctx, db)
	if err != nil {
		return accounts, nil, dbErr(lc, err, false)
	}
	node, err := accesslib.Read(ctx, db)
	if err != nil {
		return accounts, nil, dbErr(lc, err, false)
	}
	caller, err := rosterMember(node.Grants, signedIn)
	if err != nil {
		return accounts, nil, err
	}
	// A caller neither the roster nor this machine places is answered by the
	// database, as in userPairJudge.
	held := userGrantsOf(node.Grants, caller)
	implicit := slices.ContainsFunc(userImplicitAdmins(lc), func(m string) bool { return accesslib.SameAddress(m, caller) })
	if len(held) > 0 && !userMayAdmin(held, implicit, accesslib.Scope{Kind: accesslib.ScopeProject}) {
		return accounts, nil, userErr("nothing was written: only a project admin links accounts, and you hold %s", userHeldText(held))
	}
	next, err := change(node.Grants, accounts.List)
	return accounts, next, err
}

// accountLine is one person's accounts, as `user link` and `user ls` print them.
// shown is what a host calls an ID, where it was picked from a list.
func accountLine(a accesslib.Account, shown map[string]string) string {
	var ids []string
	for _, host := range gitprov.Kinds {
		if id := *hostID(&a, host); id != "" {
			ids = append(ids, host+" "+id+shown[id])
		}
	}
	return a.User + ": " + cmp.Or(strings.Join(ids, ", "), "not linked")
}
