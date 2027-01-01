package cli

import (
	"context"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// newProjectJoinCmd is `fugaro project join`: the published config stays the
// project's, so all this machine saves is its name and GCP project.
func newProjectJoinCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "join GCP_PROJECT",
		Short: "Work in a project from any directory, with no local config",
		Long: "For a person with a gcloud login and access to the project; anyone else runs\n" +
			"fugaro login with the link an admin sends.\n\n" +
			"Save the project installed in GCP_PROJECT on this machine, so commands like\n" +
			"fugaro run and fugaro watch work in it from any directory, with no local config\n" +
			"and no checkout. It needs access to the project, and changes nothing in it.\n" +
			"It then sets this machine up as fugaro update does: the Claude Code plugin and,\n" +
			"for an operator or an admin, the login unit of your orchestrator.\n\n" +
			"It becomes the default project if it is the only one here. If another one was\n" +
			"the only one, that one becomes the default. Joining again repairs what is missing.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			gcp := args[0]
			if m := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())); m != "" {
				return userErr("refusing to join a project in an agent's session (%s is set); run it in your own terminal", m)
			}
			if !config.GCPProjectRE.MatchString(gcp) {
				return userErr("%q is not a GCP project ID", gcp)
			}
			ctx := cmd.Context()
			if err := googleLoginCheck(ctx, &localcfg.Config{}, func() string {
				return noGoogleLogin() + "; with no gcloud, ask an admin for a sign-in link"
			}); err != nil {
				return err
			}
			var lc *localcfg.Config
			name, err := readMarkerName(ctx, gcp)
			if err == nil {
				// A cached copy is no proof of access.
				lc, _, err = sharedFetch(withoutFreshCache(ctx), os.Getenv, time.Now(), name, gcp)
			}
			if isAccessDenied(err) {
				return userErr("no access to GCP project %s: ask an admin for a sign-in link, or to run `fugaro update`", gcp)
			}
			if err != nil {
				return err
			}
			known, err := localcfg.KnownProjects(os.Getenv)
			if err != nil {
				return userErr("%w", err)
			}
			def, err := saveJoin(known, name, gcp)
			if err != nil {
				return userErr("%w", err)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "joined %s (GCP %s)\n", name, gcp)
			if def != "" {
				fmt.Fprintf(out, "default project: %s\n", def)
			}
			if len(known) > 0 && !slices.Contains(known, name) {
				fmt.Fprintln(out, "agent sessions outside a checkout now need --project")
			}
			update := updateLineFor(name)
			if err := setUpForJoin(ctx, cmd, lc, update); err != nil {
				return userErr("%s is joined, but this machine's setup failed; `%s` finishes it: %s", name, update, oneLine(err.Error()))
			}
			return nil
		},
	}
}

// updateLineFor is the update of project name: a bare one is the default project's.
func updateLineFor(name string) string {
	if def, err := localcfg.ReadDefaultProject(os.Getenv); err == nil && def == name {
		return "fugaro update"
	}
	if known, err := localcfg.KnownProjects(os.Getenv); err == nil && len(known) == 1 {
		return "fugaro update"
	}
	return "fugaro update --project " + name
}

// machineEngine is the engine of the machine's half of an update. The steps go to
// stderr: stdout is the command's own answer.
func machineEngine(cmd *cobra.Command, lc *localcfg.Config) *initEngine {
	r := newInitRun(cmd, &initOptions{door: updateDoor.name, machineOnly: true})
	r.w = runWriter{r: r, out: cmd.ErrOrStderr()}
	r.projectName = lc.Name
	return &initEngine{r: r, lc: lc}
}

// installPluginFor is the part of setUpForJoin a sign-in to project name needs. It
// adds no login unit: a signed-in person's daemon is not set up here.
func installPluginFor(ctx context.Context, cmd *cobra.Command, name string) error {
	lc, _, err := localcfg.LoadProject(os.Getenv, name)
	if err != nil {
		return err
	}
	return updatePlugin(ctx, machineEngine(cmd, lc))
}

// setUpForJoin sets this machine up for lc, the published config of the project
// it just joined; update is the command that finishes it.
func setUpForJoin(ctx context.Context, cmd *cobra.Command, lc *localcfg.Config, update string) error {
	lc.MarkPublished()
	noteSharedAddress(lc, cmd.ErrOrStderr)
	e := machineEngine(cmd, lc)
	who := callerRole(ctx, lc)
	err := setUpThisMachine(ctx, e, "", who.runsAQueue())
	// An owner with no grant reads "none", and converges.
	if !who.runsAQueue() && who.Converges {
		fmt.Fprintf(e.r.w, "unit: your role on %s is not known, so none was added; `%s` settles it\n", lc.Name, update)
	}
	return err
}

// keepDefault saves the one project this machine knew as the default, where none is
// saved and name is about to be a second.
func keepDefault(known []string, name string) error {
	if len(known) != 1 || known[0] == name {
		return nil
	}
	if def, err := localcfg.ReadDefaultProject(os.Getenv); err != nil || def != "" {
		return err
	}
	return localcfg.WriteDefaultProject(os.Getenv, known[0])
}

// saveJoin records the join, and returns the default project it saved, "" for
// none. known are the projects this machine knew before: one alone is saved as
// the default before the join, so a failure in between never leaves two
// projects and no default. One that is only a join that cannot be read is never
// the default: every command with no --project would fail on it.
func saveJoin(known []string, name, gcp string) (string, error) {
	local, err := localcfg.Projects(os.Getenv)
	if err != nil {
		return "", err
	}
	_, bad, err := localcfg.ReadJoined(os.Getenv)
	if err != nil {
		return "", err
	}
	if err := bad[name]; err != nil {
		return "", err // SaveJoined refuses it, after the default is written
	}
	known = slices.DeleteFunc(slices.Clone(known), func(n string) bool {
		return bad[n] != nil && !slices.Contains(local, n)
	})
	def, err := localcfg.ReadDefaultProject(os.Getenv)
	if err != nil {
		return "", err
	}
	set := ""
	switch {
	case def != "":
	case len(known) == 0:
		set = name
	case len(known) == 1:
		set = known[0]
	}
	if set != "" && set != name {
		if err := localcfg.WriteDefaultProject(os.Getenv, set); err != nil {
			return "", err
		}
	}
	if err := localcfg.SaveJoined(os.Getenv, name, gcp); err != nil {
		return "", err
	}
	if err := localcfg.TrustTokenProject(os.Getenv, gcp); err != nil {
		return "", err
	}
	if set == name {
		return set, localcfg.WriteDefaultProject(os.Getenv, set)
	}
	return set, nil
}
