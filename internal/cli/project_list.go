package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// projectList reads one of the project's lists from its two homes. stated is
// false for a file that is silent, which keeps the published list.
type projectList struct {
	published func(*projectpolicy.Policy) []string
	file      func(*localcfg.Config) (items []string, stated bool)
}

var (
	projectListBinaries = projectList{
		published: func(p *projectpolicy.Policy) []string {
			if p.Binaries == nil {
				return nil
			}
			return p.Binaries.Allow
		},
		file: func(lc *localcfg.Config) ([]string, bool) {
			if lc.Binaries == nil {
				return nil, false
			}
			return lc.Binaries.Allow, true
		},
	}
	projectListTrusted = projectList{
		published: func(p *projectpolicy.Policy) []string {
			if p.Followup == nil {
				return nil
			}
			return p.Followup.Trusted
		},
		file: func(lc *localcfg.Config) ([]string, bool) {
			if lc.Followup == nil {
				return nil, false
			}
			return lc.Followup.Trusted, true
		},
	}
	projectListVerifiers = projectList{
		published: func(p *projectpolicy.Policy) []string { return p.VerifierAccounts },
		file: func(lc *localcfg.Config) ([]string, bool) {
			if lc.VerifierAccounts == nil {
				return nil, false
			}
			return *lc.VerifierAccounts, true
		},
	}
)

const projectListDocVersion = 1

// projectListDoc is `ls --json`. File is null where the file is silent.
type projectListDoc struct {
	Version   int       `json:"version"`
	Project   string    `json:"project"`
	Key       string    `json:"key"`
	Published []string  `json:"published"`
	File      *[]string `json:"file"`
}

func newProjectListLsCmd(key, short string, list projectList) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "ls",
		Short: short,
		Long: short + `: the published list, which is the one a run reads.

An item this machine's config adds or leaves out is marked: the next publish makes that change.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runProjectListLs(cmd, key, list, asJSON) },
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print machine-readable output")
	return cmd
}

func runProjectListLs(cmd *cobra.Command, key string, list projectList, asJSON bool) error {
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return err
	}
	_, lc, err := settingsReadSelection(settingsWriteOptions{})
	if err != nil {
		return err
	}
	node, _, err := projectPolicyRead(cmd.Context(), lc)
	if err != nil {
		return remote(policyReadErr(err))
	}
	published := []string{}
	if node != nil {
		published = append(published, list.published(node)...)
	}
	file, stated := list.file(lc)
	w := cmd.OutOrStdout()
	if asJSON {
		doc := projectListDoc{Version: projectListDocVersion, Project: lc.Name, Key: key, Published: published}
		if stated {
			items := append([]string{}, file...)
			doc.File = &items
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	if len(published) == 0 && len(file) == 0 {
		fmt.Fprintf(w, "%s is empty\n", key)
		return nil
	}
	for _, item := range published {
		mark := ""
		if stated && !slices.Contains(file, item) {
			mark = "  (not in this machine's config: the next publish removes it)"
		}
		fmt.Fprintf(w, "%s%s\n", oneLine(item), mark)
	}
	for _, item := range file {
		if !slices.Contains(published, item) {
			fmt.Fprintf(w, "%s  (not published yet)\n", oneLine(item))
		}
	}
	return nil
}

// newProjectTrustedCmd is `fugaro project trusted`.
func newProjectTrustedCmd() *cobra.Command {
	return newProjectListCmd(projectListGroup{
		use: "trusted", key: "followup.trusted", item: "ACCOUNT", list: projectListTrusted,
		short: "The extra accounts whose pull request comments a follow-up acts on",
		long: `GitHub writers, Bitbucket default reviewers, and operators and admins linked with fugaro user link count without being listed. This list is for anyone else.

An ACCOUNT is the ID that survives a rename: the numeric user ID on GitHub, the account_id on Bitbucket.

Adding one is refused in a coding agent's session. With --repo, a write goes to that repository's fugaro.yaml instead.`,
		repo: true,
	})
}

// newProjectVerifiersCmd is `fugaro project verifiers`.
func newProjectVerifiersCmd() *cobra.Command {
	return newProjectListCmd(projectListGroup{
		use: "verifiers", key: "verifier_accounts", item: "EMAIL", list: projectListVerifiers,
		short: "The accounts that may ask the credentials service to verify a signature",
		long:  `An EMAIL is a bare address, with no user: or serviceAccount: before it.`,
	})
}

type projectListGroup struct {
	use, key, item, short, long string
	list                        projectList
	repo                        bool
}

func newProjectListCmd(g projectListGroup) *cobra.Command {
	cmd := &cobra.Command{
		Use:   g.use,
		Short: g.short,
		Long: g.short + ` (` + "`" + g.key + "`" + `).

` + g.long + `

add and rm change one item, set replaces the list, ls prints it. Each write publishes the change.`,
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(newProjectListLsCmd(g.key, g.short, g.list),
		newSettingsListCmd(settingsListCmd{verb: "add", key: g.key, item: g.item, repo: g.repo}),
		newSettingsListCmd(settingsListCmd{verb: "rm", key: g.key, item: g.item, repo: g.repo}),
		newSettingsListCmd(settingsListCmd{verb: "set", key: g.key, item: g.item, repo: g.repo}))
	return cmd
}

// settingsListCmd is one write of a list through `settings set`'s own path. An
// empty key is the generic command, which takes the key as an argument.
type settingsListCmd struct {
	verb, key, item string
	repo            bool
}

func newSettingsListCmd(c settingsListCmd) *cobra.Command {
	var o settingsWriteOptions
	var noApply *bool
	generic := c.key == ""
	use, args := c.verb+" "+c.item, cobra.ExactArgs(1)
	switch {
	case generic:
		use, args = c.verb+" KEY VALUE", cobra.ExactArgs(2)
	case c.verb == "set":
		use, args = use+"...", cobra.MinimumNArgs(1)
	}
	name := c.key
	if generic {
		name = "a string-list setting"
	}
	short := map[string]string{
		"add": "Add one item to " + name,
		"rm":  "Remove one item from " + name,
		"set": "Replace the whole of " + name,
	}[c.verb]
	long := map[string]string{
		"add": "An item already there writes nothing.",
		"rm":  "Every other item stays. An item that is not there writes nothing.",
		"set": "An item not named is removed.",
	}[c.verb]
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Long: short + `. ` + long + `

--dry-run says what the edit would do and writes nothing; --no-apply saves it and leaves the publish to ` + "`fugaro apply`" + `.`,
		Args: args,
		RunE: func(cmd *cobra.Command, args []string) error {
			o.noApply = *noApply
			key, items := c.key, args
			if generic {
				key, items = args[0], args[1:]
				if !settingsListKey(key) {
					if _, err := settingsWriteListRow(key); err != nil {
						return err
					}
					return userErr("%s is not a list: use fugaro settings set", key)
				}
			} else if !c.repo || o.repo == "" {
				o.layer = settingsLayerLocal
			} else {
				o.layer = settingsLayerRepo
			}
			if slices.Contains(items, "") {
				return userErr("an empty item names nothing")
			}
			switch c.verb {
			case "add":
				o.add = items[0]
			case "rm":
				o.remove = items[0]
			default:
				return runSettingsSet(cmd, append([]string{key}, items...), o)
			}
			return runSettingsSet(cmd, []string{key}, o)
		},
	}
	noApply = addNoApplyFlag(cmd)
	f := cmd.Flags()
	settingsAimFlags(cmd, &o.project, &o.config)
	if generic {
		f.StringVar(&o.layer, "layer", "", "the layer to write (local, project, repo)")
	}
	if generic || c.repo {
		f.StringVar(&o.repo, "repo", "", "the repository whose fugaro.yaml to edit (owner/name, or a path inside its checkout)")
	}
	f.BoolVar(&o.dryRun, "dry-run", false, "print what the edit would do and write nothing")
	f.BoolVar(&o.jsonOut, "json", false, "print the dry run's document (with --dry-run)")
	return cmd
}

// settingsWords is a command line with items after it.
func settingsWords(command string, items []string) string {
	for _, item := range items {
		command += " " + quoteWord(item)
	}
	return command
}
