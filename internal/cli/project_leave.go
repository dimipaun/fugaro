package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// newProjectLeaveCmd is `fugaro project leave`: the undo of join, on this
// machine only, so it needs no sign-in.
func newProjectLeaveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "leave NAME",
		Short: "Undo a join on this machine",
		Long: "Forget project NAME, joined with fugaro project join: the join, the default\n" +
			"project if it is this one, its caches and its entry among the projects this\n" +
			"machine sends your Google login to. Your role and stored token stay in the\n" +
			"project. A project with a local config here is refused.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if m := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())); m != "" {
				return userErr("refusing to leave a project in an agent's session (%s is set); run it in your own terminal", m)
			}
			path, err := localcfg.ProjectPath(os.Getenv, name)
			if err != nil {
				return userErr("%w", err)
			}
			// A config here means the project is set up, not only joined:
			// anything in its place counts, readable or not.
			if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
				return userErr("refusing to leave %s: it is set up here, and leave only undoes a join: %s", name, path)
			}
			joined, bad, err := localcfg.ReadJoined(os.Getenv)
			if err == nil {
				err = bad[name]
			}
			if err != nil {
				return userErr("%w", err)
			}
			out := cmd.OutOrStdout()
			gcp, ok := joined[name]
			if !ok {
				fmt.Fprintf(out, "%s is not joined here\n", name)
				return nil
			}
			// Before ForgetJoin: the join, which names gcp for a retry,
			// goes last.
			if err := forgetTrust(name, gcp, joined); err != nil {
				return userErr("%w", err)
			}
			if err := localcfg.ForgetJoin(os.Getenv, name); err != nil {
				return userErr("%w", err)
			}
			fmt.Fprintf(out, "left %s on this machine; your role and stored token stay in the project\n", name)
			return nil
		},
	}
}

// forgetTrust drops the record that sends a login to gcp, unless a project
// other than name, joined or set up here, is that GCP project.
func forgetTrust(name, gcp string, joined map[string]string) error {
	for other, g := range joined {
		if other != name && g == gcp {
			return nil
		}
	}
	names, err := localcfg.Projects(os.Getenv)
	if err != nil {
		return err
	}
	for _, other := range names {
		// A config that does not load names no GCP project to any command.
		if c, _, err := localcfg.LoadProject(os.Getenv, other); err == nil && c.GCPProject == gcp {
			return nil
		}
	}
	return localcfg.ForgetTokenProject(os.Getenv, gcp)
}
