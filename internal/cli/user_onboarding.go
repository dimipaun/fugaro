package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	storage "google.golang.org/api/storage/v1"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/shellword"
)

func newUserOnboardingCmd() *cobra.Command {
	var o cloudOptions
	cmd := &cobra.Command{
		Use:   "onboarding-instructions MEMBER",
		Short: "Print the setup steps to send to a new person",
		Long: `Print the steps a new person follows on their own machine, ready to paste into a
message: the installs, the sign-in and, where runs use each person's own pool,
their Claude token. MEMBER is an address, with or without user: in front.

A project-wide operator or viewer signs in with fugaro login where it works. The
message then carries a new link, issued as fugaro invite does: it is shown only
now, an earlier link of theirs stops working, and an agent's session is refused.

Anyone else signs in with gcloud and runs fugaro project join. Nothing is written
then. It refuses a person with no project-wide role, because other roles give no
cloud access, and says when fugaro update has to run first.

Only the message goes to stdout; notes for you go to stderr. It sends nothing. It
needs this machine's own project config, as fugaro user grant does.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return userOnboarding(cmd, o, args[0]) },
	}
	addCloudFlags(cmd, &o)
	return cmd
}

func userOnboarding(cmd *cobra.Command, o cloudOptions, arg string) error {
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return err
	}
	if !strings.Contains(arg, ":") {
		arg = "user:" + arg
	}
	member, err := userPairMember(arg)
	if err != nil {
		return err
	}
	address := strings.TrimPrefix(member, "user:")
	// Only the mark that keeps a read from remembering the checkout.
	ctx := withConsoleRead(cmd.Context())
	sel, lc, err := selectProject(ctx, o)
	if err != nil {
		return err
	}
	if err := userLocalConfig(sel, lc); err != nil {
		return err
	}
	// `project join` finds the published config by this name alone.
	if want := "fugaro-runs-" + lc.GCPProject; lc.RunsBucketName() != want {
		return userErr("teammates cannot join %s: its runs bucket is %s, not %s", lc.Name, lc.RunsBucketName(), want)
	}
	held, role, err := onboardingRole(ctx, lc, member)
	if err != nil {
		return err
	}
	same := selectionArg(cmd, o)
	var groups []string
	if !held && policyNodeUnreachable(lc) {
		if groups = listedGroups(lc); len(groups) > 0 {
			held, role = true, accesslib.RoleOperator
		}
	}
	if !held && policyNodeUnreachable(lc) {
		// With no roster, `user grant` refuses.
		return userErr("%s has no role in %s: run fugaro user add %s --role operator%s", address, lc.Name, shellword.Quote(member), same)
	}
	if !held {
		return userErr("%s has no role in %s: run fugaro user grant %s --role operator --scope project%s", address, lc.Name, shellword.Quote(member), same)
	}
	var signIn bool
	var signInErr error
	if (role == accesslib.RoleOperator || role == accesslib.RoleViewer) && !policyNodeUnreachable(lc) {
		signIn, signInErr = signInWorks(ctx, lc)
	}
	if signIn {
		return signInOnboarding(cmd, o, lc, address, role)
	}
	if role == accesslib.RoleViewer && signInErr != nil {
		return remote(fmt.Errorf("could not check whether %s can use fugaro login: %w", address, signInErr))
	}
	if role == accesslib.RoleNone {
		return userErr("%s's role gives no cloud access: only a project-wide role does", address)
	}
	holders, unread := runsBucketMembers(ctx, lc)
	// Their own role is granted to them by name, whatever their domain holds.
	names := sameUserMemberFold
	if policyNodeUnreachable(lc) {
		names = coversPerson
	}
	ready := slices.ContainsFunc(holders, func(m string) bool { return names(m, member) })
	if len(groups) > 0 {
		ready = !slices.ContainsFunc(groups, func(g string) bool {
			return !slices.ContainsFunc(holders, func(m string) bool { return strings.EqualFold(m, g) })
		})
	}
	notes := cmd.ErrOrStderr()
	if signInErr != nil {
		fmt.Fprintf(notes, "these are the gcloud steps: whether fugaro login works could not be read: %s\n", oneLineCLI(signInErr.Error()))
	}
	if len(groups) > 0 {
		fmt.Fprintf(notes, "%s is on neither list: the steps work only for a member of %s\n", address, safetext.FieldListLine(groups))
	}
	switch {
	case unread != nil:
		fmt.Fprintf(notes, "could not check whether %s has access yet: run fugaro update%s first if you just granted the role\n", address, same)
	case !ready:
		fmt.Fprintf(notes, "%s has no access yet: run fugaro update%s before you send this\n", address, same)
	}
	// A viewer launches nothing and runs no queue.
	launches := role.AtLeast(accesslib.RoleOperator)
	token := launches && tokenStep(ctx, notes, lc)
	fmt.Fprintf(notes, "Send these instructions to %s:\n\n", address)
	_, err = fmt.Fprint(cmd.OutOrStdout(), OnboardingText(address, lc.Name, lc.GCPProject, token, launches && !policyNodeUnreachable(lc)))
	return err
}

// signInOnboarding prints the steps of a person who signs in with `fugaro login`. A
// stored invitation holds only a hash of its link, so it issues a new one.
func signInOnboarding(cmd *cobra.Command, o cloudOptions, lc *localcfg.Config, address string, role accesslib.Role) error {
	invite := &inviteOptions{cloudOptions: o}
	if err := inviteAgentRefusal(cmd, invite, "user onboarding-instructions", address); err != nil {
		return err
	}
	notes := cmd.ErrOrStderr()
	// A viewer launches nothing, so no token of theirs is used.
	token := role == accesslib.RoleOperator && tokenStep(cmd.Context(), notes, lc)
	made, admits, err := makeInvite(cmd, invite, address, nil)
	if err != nil {
		return err
	}
	if made.Replaced {
		fmt.Fprintln(notes, inviteReplacedText)
	}
	fmt.Fprintf(notes, "Send these instructions to %s:\n\n", made.Email)
	_, err = fmt.Fprint(cmd.OutOrStdout(), SignInText(made.Email, lc.Name, made.Link, made.ExpiresAt, token, admits == inviteAdmitsBoth))
	return err
}

// tokenStep is whether the steps ask for the person's Claude token: also where the
// routing is not known, which notes says.
func tokenStep(ctx context.Context, notes io.Writer, lc *localcfg.Config) bool {
	named, known := routingNamesLauncherPool(ctx, lc)
	if !known {
		fmt.Fprintf(notes, "%s's model routing is not known: drop the Claude token step if runs do not use each person's own pool\n", lc.Name)
	}
	return named || !known
}

// selectionArg is the --project or --config this command was given, for the
// commands it names.
func selectionArg(cmd *cobra.Command, o cloudOptions) string {
	if o.config != "" {
		return " --config " + shellword.Quote(o.config)
	}
	return projectArg(cmd)
}

// printOnboardingNext follows a role that gives cloud access: member gets it at
// the update, and the instructions are what to send them.
func printOnboardingNext(w io.Writer, member, role, project, words string) {
	address := strings.TrimPrefix(member, "user:")
	fmt.Fprintf(w, "%s is now %s of %s.\nNext:\n  %s update%s\n  %s user onboarding-instructions %s%s\n",
		safetext.Field(address), userRole(role).phrase(), safetext.Field(project),
		selfCommand(), words, selfCommand(), shellword.Quote(address), words)
	fmt.Fprintln(w, "Only a project owner, or an admin an earlier update gave access, can run the update.")
}

// printSignInNext follows a role whose person signs in with `fugaro login`, which
// waits for no update. invited is a caller that prints their link itself.
func printSignInNext(w io.Writer, member, role, project, words string, invited bool) {
	address := strings.TrimPrefix(member, "user:")
	fmt.Fprintf(w, "%s is now %s of %s.\n", safetext.Field(address), userRole(role).phrase(), safetext.Field(project))
	if !invited {
		fmt.Fprintf(w, "Next:\n  %s user onboarding-instructions %s%s\n", selfCommand(), shellword.Quote(address), words)
	}
}

const (
	stepInstall = "Install the Fugaro CLI:\n   " + userInstallLine + "\n   If Homebrew isn't installed: https://brew.sh"
	stepClaude  = "Check that you have Claude Code:\n   claude --version\n   If it isn't installed: https://code.claude.com/docs/en/setup"
	stepReload  = "Load the plugin in Claude Code sessions that are already open:\n   /reload-plugins"
)

// SignInText is OnboardingText for a person who signs in with link, which lasts
// until expires. phone is whether the link pairs a phone too.
func SignInText(address, project, link string, expires time.Time, token, phone bool) string {
	on := "one computer"
	if phone {
		on = inviteAdmitsBoth
	}
	return onboardingSteps(project, token,
		stepInstall,
		stepClaude,
		"Sign in with Google as "+address+". This also installs the Claude Code plugin.\n   The link works on "+on+", until "+
			expires.UTC().Format("2 January 2006")+":\n   fugaro login "+shellword.Quote(link),
		stepReload,
	)
}

// OnboardingText is the message a new person with a gcloud login follows on a machine
// with no Fugaro. token is whether it asks for their Claude token, queue whether they
// run an orchestrator.
func OnboardingText(address, project, gcp string, token, queue bool) string {
	installs := "the Claude Code plugin"
	if queue {
		installs += " and your orchestrator"
	}
	return onboardingSteps(project, token,
		stepInstall,
		"Check that you have the gcloud CLI:\n   gcloud version\n   If it isn't installed: https://cloud.google.com/sdk/docs/install",
		stepClaude,
		"Sign in to Google as "+address+":\n   gcloud auth application-default login",
		"Join the project. This also installs "+installs+":\n   fugaro project join "+shellword.Quote(gcp),
		stepReload,
	)
}

// onboardingSteps numbers the steps and adds the two that end every message.
func onboardingSteps(project string, token bool, steps ...string) string {
	if token {
		steps = append(steps, "Store your Claude token:\n   fugaro accounts add my-claude-token --claude --project "+shellword.Quote(project))
	}
	steps = append(steps, "Check that it works:\n   fugaro watch --project "+shellword.Quote(project))
	var b strings.Builder
	b.WriteString("Fugaro setup\n\n")
	for i, step := range steps {
		fmt.Fprintf(&b, "%d. %s\n", i+1, step)
	}
	return b.String()
}

// onboardingRole is whether member holds any role, and the highest one they hold
// project-wide, RoleNone for a person with repositories' roles alone.
func onboardingRole(ctx context.Context, lc *localcfg.Config, member string) (held bool, role accesslib.Role, err error) {
	if policyNodeUnreachable(lc) {
		if slices.ContainsFunc(slices.Concat(lc.Terraform.Operators, lc.Terraform.Admins), func(m string) bool {
			return coversPerson(m, member)
		}) {
			return true, accesslib.RoleOperator, nil
		}
		return false, accesslib.RoleNone, nil
	}
	_, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return false, accesslib.RoleNone, err
	}
	if err := checkDBProject(ctx, db, lc); err != nil {
		return false, accesslib.RoleNone, err
	}
	node, err := accesslib.Read(ctx, db)
	if err != nil {
		return false, accesslib.RoleNone, dbErr(lc, err, false)
	}
	for _, g := range node.Grants {
		if sameUserMemberFold(g.User, member) {
			held = true
			if g.Scope.Kind == accesslib.ScopeProject && g.Role.Rank() > role.Rank() {
				role = g.Role
			}
		}
	}
	return held, role, nil
}

// coversPerson is whether an IAM member is the person member, or a domain with
// their address in it.
func coversPerson(m, member string) bool {
	if domain, ok := strings.CutPrefix(m, "domain:"); ok {
		_, at, _ := strings.Cut(member, "@")
		return strings.EqualFold(at, domain)
	}
	return sameUserMemberFold(m, member)
}

// listedGroups are the groups on the config's two lists: who is in one cannot be
// read here.
func listedGroups(lc *localcfg.Config) []string {
	groups := slices.DeleteFunc(slices.Concat(lc.Terraform.Operators, lc.Terraform.Admins), func(m string) bool {
		return !strings.HasPrefix(m, "group:")
	})
	slices.Sort(groups)
	return slices.Compact(groups)
}

// runsBucketMembers are the members the runs bucket's IAM policy names, which the
// fugaro update after a grant sees to.
func runsBucketMembers(ctx context.Context, lc *localcfg.Config) ([]string, error) {
	if lc.Endpoints.NoAuth && lc.Endpoints.Storage == "" {
		return nil, errors.New("no storage endpoint") // never a real bucket from a test configuration
	}
	svc, err := storage.NewService(ctx, doctorAPIOpts(lc, lc.Endpoints.Storage)...)
	if err != nil {
		return nil, err
	}
	p, err := svc.Buckets.GetIamPolicy(lc.RunsBucketName()).OptionsRequestedPolicyVersion(3).Context(ctx).Do()
	if err != nil {
		return nil, err
	}
	var members []string
	for _, b := range p.Bindings {
		members = append(members, b.Members...)
	}
	return members, nil
}

// routingNamesLauncherPool is whether a chain of the project's routing is
// served from the launcher's own pool. known is false where no table was read.
func routingNamesLauncherPool(ctx context.Context, lc *localcfg.Config) (named, known bool) {
	node, err := ownPublishedPolicy(ctx, lc)
	if err != nil {
		return false, false
	}
	table := lc.ModelRouting
	if node != nil && node.ModelRouting != nil && len(node.ModelRouting.Entries) > 0 {
		table = node.ModelRouting.Entries
	}
	named = slices.ContainsFunc(table, func(e routing.Entry) bool {
		return slices.ContainsFunc(e.Chain, func(s routing.Source) bool { return s.Kind == routing.KindLauncherPool })
	})
	return named, len(table) > 0
}
