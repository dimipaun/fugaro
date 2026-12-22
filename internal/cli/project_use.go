package cli

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// newProjectUseCmd is `fugaro project use`. The write is the owner's alone: an
// agent session names its project with --project and never reads the default
// either (localcfg.Select).
func newProjectUseCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "use [NAME]",
		Short: "Set, or print, the default project for commands outside a checkout",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := localcfg.DefaultProjectPath(os.Getenv)
			if err != nil {
				return userErr("%w", err)
			}
			if len(args) == 1 {
				if m := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())); m != "" {
					return userErr("refusing to set the default project in an agent's session (%s is set); pass --project instead", m)
				}
				if err := localcfg.WriteDefaultProject(os.Getenv, args[0]); err != nil {
					return userErr("%w", err)
				}
			}
			name, err := localcfg.ReadDefaultProject(os.Getenv)
			if err != nil {
				return userErr("%w", err)
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return json.NewEncoder(out).Encode(struct {
					Project string `json:"project"`
					Path    string `json:"path"`
				}{name, path})
			}
			if name == "" {
				_, err = fmt.Fprintln(out, "no default project is set: run `fugaro project use <name>`")
			} else {
				_, err = fmt.Fprintf(out, "default project: %s (%s)\n", name, path)
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}
