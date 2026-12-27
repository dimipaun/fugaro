package cli

import (
	"encoding/json"
	"reflect"
	"slices"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

const issueSyncKey = "issue_sync"

func newProjectIssueSyncCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "issue-sync",
		Short: "Feed the project's backlog from its repositories' GitHub issues",
		Args:  cobra.NoArgs,
	}
	var onOpts, offOpts cloudOptions
	var mirror bool
	on := &cobra.Command{
		Use:   "on <owner/name>...",
		Short: "Publish issue_sync: the open issues of these GitHub repositories become backlog items",
		Long: "Publish issue_sync: the open issues of the GitHub repositories named\nbecome backlog items.\n\n" +
			"The list and --mirror replace what was published. A running daemon follows on its\n" +
			"next cycle.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runProjectIssueSyncOn(cmd, onOpts, args, mirror)
		},
	}
	addCloudFlags(on, &onOpts)
	on.Flags().BoolVar(&mirror, "mirror", false, "also open an issue for an unapproved backlog item that has none")
	off := &cobra.Command{
		Use:   "off",
		Short: "Clear issue_sync; no issue is read or opened",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return runProjectIssueSync(cmd, offOpts, nil) },
	}
	addCloudFlags(off, &offOpts)
	cmd.AddCommand(on, off)
	return cmd
}

func runProjectIssueSyncOn(cmd *cobra.Command, o cloudOptions, args []string, mirror bool) error {
	repos := make([]string, 0, len(args))
	for _, a := range args {
		repo, err := task.CanonicalRepo(a)
		if err != nil {
			return userErr("%v", err)
		}
		repos = append(repos, repo)
	}
	slices.Sort(repos)
	return runProjectIssueSync(cmd, o, &projectpolicy.IssueSync{
		GitHub: &projectpolicy.IssueSyncGitHub{Repos: slices.Compact(repos), Mirror: mirror},
	})
}

// runProjectIssueSync publishes want, or clears the key where want is nil.
func runProjectIssueSync(cmd *cobra.Command, o cloudOptions, want *projectpolicy.IssueSync) error {
	said := "issue sync off"
	if want != nil {
		said = "issue sync on: " + issueSyncText(want)
	}
	return runPolicyNodeEdit(cmd, o, "fugaro project issue-sync", said,
		func(old *projectpolicy.Policy, doc map[string]json.RawMessage) (string, error) {
			if reflect.DeepEqual(old.IssueSync, want) {
				return "already " + said, nil
			}
			if want == nil {
				delete(doc, issueSyncKey)
				return "", nil
			}
			b, err := json.Marshal(want)
			doc[issueSyncKey] = b
			return "", err
		})
}
