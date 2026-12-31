package cli

import (
	"fmt"
	"os"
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
		Long: "Save the project installed in GCP_PROJECT on this machine, so commands like\n" +
			"fugaro run and fugaro watch work in it from any directory, with no local config\n" +
			"and no checkout. It needs access to the project, and changes nothing in it.\n\n" +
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
			if err := checkGoogleLogin(ctx, &localcfg.Config{}); err != nil {
				return err
			}
			name, err := readMarkerName(ctx, gcp)
			if err == nil {
				// A cached copy is no proof of access.
				_, _, err = sharedFetch(withoutFreshCache(ctx), os.Getenv, time.Now(), name, gcp)
			}
			if isAccessDenied(err) {
				return userErr("no access to GCP project %s: ask an admin to run `fugaro update`", gcp)
			}
			if err != nil {
				return err
			}
			def, err := saveJoin(name, gcp)
			if err != nil {
				return userErr("%w", err)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "joined %s (GCP %s)\n", name, gcp)
			if def != "" {
				fmt.Fprintf(out, "default project: %s\n", def)
			}
			return nil
		},
	}
}

// saveJoin records the join, and returns the default project it saved, "" for
// none. The project that was alone here is saved as the default before the
// join, so a failure in between never leaves two projects and no default.
func saveJoin(name, gcp string) (string, error) {
	known, err := localcfg.KnownProjects(os.Getenv)
	if err != nil {
		return "", err
	}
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
