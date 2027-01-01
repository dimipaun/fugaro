package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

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
		Short: "Print the setup steps to send to a new operator or admin",
		Long: `Print the steps a new operator or admin follows on their own machine, ready to
paste into a message: the installs, the Google sign-in, fugaro project join and,
where runs use each person's own pool, their Claude token. MEMBER is an address,
with or without user: in front.

Only the message goes to stdout; notes for you go to stderr. It refuses a person
whose role gives no cloud access, because the steps would fail for them, and says
when fugaro update has to run first.

It only reads and sends nothing, so an agent's session may run it. It needs this
machine's own project config, as fugaro user grant does.`,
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
	held, wide, err := onboardingRole(ctx, lc, member)
	if err != nil {
		return err
	}
	same := selectionArg(cmd, o)
	group := ""
	if !held && policyNodeUnreachable(lc) {
		group = listedGroup(lc)
		held, wide = group != "", group != ""
	}
	if !held && policyNodeUnreachable(lc) {
		// With no roster, `user grant` refuses.
		return userErr("%s has no role in %s: run fugaro user add %s --role operator%s", address, lc.Name, shellword.Quote(member), same)
	}
	if !held {
		return userErr("%s has no role in %s: run fugaro user grant %s --role operator --scope project%s", address, lc.Name, shellword.Quote(member), same)
	}
	if !wide {
		return userErr("%s's role gives no cloud access yet, so these steps would fail: only a project-wide operator or admin has it", address)
	}
	ready, unread := runsBucketHolds(ctx, lc, member)
	token, known := routingNamesLauncherPool(ctx, lc)
	notes := cmd.ErrOrStderr()
	switch {
	case group != "":
		fmt.Fprintf(notes, "%s is on neither list: the steps work only for a member of %s\n", address, safetext.Field(group))
	case unread != nil:
		fmt.Fprintf(notes, "could not check whether %s has access yet: run fugaro update%s first if you just granted the role\n", address, same)
	case !ready:
		fmt.Fprintf(notes, "%s has no access yet: run fugaro update%s before you send this\n", address, same)
	}
	if !known {
		fmt.Fprintf(notes, "%s's model routing is not known: drop the Claude token step if runs do not use each person's own pool\n", lc.Name)
	}
	fmt.Fprintf(notes, "Send these instructions to %s:\n\n", address)
	_, err = fmt.Fprint(cmd.OutOrStdout(), OnboardingText(address, lc.Name, lc.GCPProject, token || !known, !policyNodeUnreachable(lc)))
	return err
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

// OnboardingText is the message a new operator follows on a machine with no
// Fugaro. token is whether it asks for their Claude token, queue whether the
// project has the database an orchestrator keeps its queue in.
func OnboardingText(address, project, gcp string, token, queue bool) string {
	installs := "the Claude Code plugin"
	if queue {
		installs += " and your orchestrator"
	}
	steps := []string{
		"Install the Fugaro CLI:\n   " + userInstallLine + "\n   If Homebrew isn't installed: https://brew.sh",
		"Check that you have the gcloud CLI:\n   gcloud version\n   If it isn't installed: https://cloud.google.com/sdk/docs/install",
		"Check that you have Claude Code:\n   claude --version\n   If it isn't installed: https://code.claude.com/docs/en/setup",
		"Sign in to Google as " + address + ":\n   gcloud auth application-default login",
		"Join the project. This also installs " + installs + ":\n   fugaro project join " + shellword.Quote(gcp),
		"Load the plugin in Claude Code sessions that are already open:\n   /reload-plugins",
	}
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

// onboardingRole is whether member holds any role, and whether one of them is
// project-wide operator or admin, the two that fugaro update turns into cloud
// access.
func onboardingRole(ctx context.Context, lc *localcfg.Config, member string) (held, wide bool, err error) {
	if policyNodeUnreachable(lc) {
		listed := slices.ContainsFunc(slices.Concat(lc.Terraform.Operators, lc.Terraform.Admins), func(m string) bool {
			return coversPerson(m, member)
		})
		return listed, listed, nil
	}
	_, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return false, false, err
	}
	if err := checkDBProject(ctx, db, lc); err != nil {
		return false, false, err
	}
	node, err := accesslib.Read(ctx, db)
	if err != nil {
		return false, false, dbErr(lc, err, false)
	}
	for _, g := range node.Grants {
		if sameUserMemberFold(g.User, member) {
			held = true
			wide = wide || g.Scope.Kind == accesslib.ScopeProject && g.Role.AtLeast(accesslib.RoleOperator)
		}
	}
	return held, wide, nil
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

// listedGroup is the first group on the config's two lists, "" for none: who is
// in it cannot be read here.
func listedGroup(lc *localcfg.Config) string {
	for _, m := range slices.Concat(lc.Terraform.Operators, lc.Terraform.Admins) {
		if strings.HasPrefix(m, "group:") {
			return m
		}
	}
	return ""
}

// runsBucketHolds is whether the runs bucket's IAM policy names member, which
// the fugaro update after a grant sees to.
func runsBucketHolds(ctx context.Context, lc *localcfg.Config, member string) (bool, error) {
	if lc.Endpoints.NoAuth && lc.Endpoints.Storage == "" {
		return false, errors.New("no storage endpoint") // never a real bucket from a test configuration
	}
	svc, err := storage.NewService(ctx, doctorAPIOpts(lc, lc.Endpoints.Storage)...)
	if err != nil {
		return false, err
	}
	p, err := svc.Buckets.GetIamPolicy(lc.RunsBucketName()).OptionsRequestedPolicyVersion(3).Context(ctx).Do()
	if err != nil {
		return false, err
	}
	for _, b := range p.Bindings {
		if slices.ContainsFunc(b.Members, func(m string) bool { return coversPerson(m, member) }) {
			return true, nil
		}
	}
	return false, nil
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
