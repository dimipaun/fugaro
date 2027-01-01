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
	"github.com/dimipaun/fugaro/internal/followup"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/shellword"
)

type userLinkOptions struct {
	cloudOptions
	github, bitbucket string
}

// newUserLinkCmd is `fugaro user link user:EMAIL [--github ID] [--bitbucket ID]`.
func newUserLinkCmd() *cobra.Command {
	o := &userLinkOptions{}
	cmd := &cobra.Command{
		Use:   "link user:EMAIL",
		Short: "Link a person to their GitHub or Bitbucket account",
		Long: `Link a person to their git accounts, so that a follow-up listens to their
pull request comments wherever they are an operator or admin.

Pass an account ID, not a login: GitHub's numeric user ID
(gh api users/LOGIN --jq .id) or Bitbucket's account_id. Linking again replaces
that host's account and keeps the other.

A link gives no role: fugaro user grant does. Only a project admin links people,
at their own terminal.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return userLink(cmd, o, args[0]) },
	}
	addCloudFlags(cmd, &o.cloudOptions)
	cmd.Flags().StringVar(&o.github, "github", "", "the person's GitHub account ID (a number)")
	cmd.Flags().StringVar(&o.bitbucket, "bitbucket", "", "the person's Bitbucket account_id")
	return cmd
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

func userLink(cmd *cobra.Command, o *userLinkOptions, arg string) error {
	line := "link " + shellword.Quote(arg)
	for _, name := range []string{"github", "bitbucket"} {
		if f := cmd.Flags().Lookup(name); f.Changed {
			line += " --" + name + " " + shellword.Quote(f.Value.String())
		}
	}
	if err := userLinkAgentRefusal(cmd, o.cloudOptions, line); err != nil {
		return err
	}
	member, err := userPairMember(arg)
	if err != nil {
		return err
	}
	github, bitbucket := cmd.Flags().Changed("github"), cmd.Flags().Changed("bitbucket")
	switch {
	case !github && !bitbucket:
		return userErr("nothing was written: pass --github or --bitbucket, with the person's account ID")
	case github && len(followup.ForProvider([]string{o.github}, gitprov.KindGitHub)) == 0:
		return userErr("nothing was written: %q is not a GitHub account ID; find it with gh api users/LOGIN --jq .id", safetext.Field(o.github))
	case bitbucket && len(followup.ForProvider([]string{o.bitbucket}, gitprov.KindBitbucket)) == 0:
		return userErr("nothing was written: %q is not a Bitbucket account_id, such as 557058:00000000-0000-0000-0000-000000000001", safetext.Field(o.bitbucket))
	}
	lc, db, err := userLinkOpen(cmd, o.cloudOptions)
	if err != nil {
		return err
	}
	return linkAccounts(cmd.Context(), cmd.OutOrStdout(), lc, db, accesslib.Account{User: member, GitHub: o.github, Bitbucket: o.bitbucket})
}

func userUnlink(cmd *cobra.Command, o *cloudOptions, arg string) error {
	if err := userLinkAgentRefusal(cmd, *o, "unlink "+shellword.Quote(arg)); err != nil {
		return err
	}
	member, err := userPairMember(arg)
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

// linkAccounts links a.User to the accounts a names, each in its host's ID
// form, and prints what is now linked. An empty ID keeps that host's account.
func linkAccounts(ctx context.Context, out io.Writer, lc *localcfg.Config, db *rtdb.Client, a accesslib.Account) error {
	var now accesslib.Account
	counts := false
	_, err := changeAccounts(ctx, lc, db, func(grants []accesslib.Grant, list []accesslib.Account) ([]accesslib.Account, error) {
		now = a
		// The implicit admins are left out: only a stored grant counts.
		in := accesslib.Input{Grants: grants}
		found, err := accesslib.FindMember(in, a.User)
		if err != nil {
			return nil, userErr("nothing was written: %w", err)
		}
		now.User = cmp.Or(found, a.User)
		role, _ := accesslib.Self(in, now.User)
		counts = role.AtLeast(accesslib.RoleOperator)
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
					return nil, userErr("nothing was written: %s is already linked to %s", ids[0], safetext.Field(row.User))
				}
			}
		}
		return append(withoutPerson(list, a.User), now), nil
	})
	if err != nil {
		return err
	}
	fmt.Fprintln(out, accountLine(now))
	if counts {
		fmt.Fprintln(out, "Linked.")
		return nil
	}
	grant := selfCommand() + " user grant"
	// The link has landed, so an unreadable member list costs only this hint.
	if member, err := installationMemberLinked(ctx, lc); err == nil && member {
		grant = installationMemberDoor("grant")
	}
	fmt.Fprintf(out, "Linked. It counts once they are an operator or admin: %s\n", grant)
	return nil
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
	signedIn, err := callerOf(ctx, lc, userCallerLookup)
	if err != nil {
		return false, userErr("nothing was written: who is signed in could not be read: %v", err)
	}
	for range userPairAttempts {
		accounts, err := accesslib.ReadAccounts(ctx, db)
		if err != nil {
			return false, dbErr(lc, err, false)
		}
		node, err := accesslib.Read(ctx, db)
		if err != nil {
			return false, dbErr(lc, err, false)
		}
		caller, err := rosterMember(node.Grants, signedIn)
		if err != nil {
			return false, err
		}
		// A caller neither the roster nor this machine places is answered by the
		// database, as in userPairJudge.
		held := userGrantsOf(node.Grants, caller)
		in := accesslib.Input{Grants: node.Grants, Implicit: userImplicitAdmins(lc)}
		if len(held) > 0 && accesslib.EffectiveAtProject(in, caller) != accesslib.RoleAdmin {
			return false, userErr("nothing was written: only a project admin links accounts, and you hold %s", userHeldText(held))
		}
		next, err := change(node.Grants, accounts.List)
		if err != nil {
			return false, err
		}
		if slices.Equal(next, accounts.List) {
			return false, nil
		}
		err = accesslib.WriteAccounts(ctx, db, next, accounts.ETag)
		if errors.Is(err, rtdb.ErrPrecondition) {
			continue
		}
		if err != nil {
			return false, dbErr(lc, err, true)
		}
		return true, nil
	}
	return false, userErr("nothing was written: another admin changed the links on each of %d attempts; run this again", userPairAttempts)
}

// accountLine is one person's accounts, as `user link` and `user ls` print them.
func accountLine(a accesslib.Account) string {
	var ids []string
	if a.GitHub != "" {
		ids = append(ids, "github "+a.GitHub)
	}
	if a.Bitbucket != "" {
		ids = append(ids, "bitbucket "+a.Bitbucket)
	}
	return a.User + ": " + cmp.Or(strings.Join(ids, ", "), "not linked")
}
