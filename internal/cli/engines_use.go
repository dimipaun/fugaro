package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

type enginesUseOptions struct {
	project, config  string
	ask              bool
	repo, area, name string
}

func newEnginesUseCmd() *cobra.Command {
	var o enginesUseOptions
	cmd := &cobra.Command{
		Use:   "use NAME [--repo REPO] [--area GLOB --name NAME]",
		Short: "Make an engine the project's default, one repository's, or one area's",
		Long: `Write which engine runs into this machine's project layer file. With no flag it
sets ` + "`defaults.engine.default`" + `, the engine every repository starts from.
--repo owner/name sets ` + "`defaults.engine.repos`" + ` for that repository.
--area GLOB --name RULE sets the engine of one path rule; with --repo it
writes the member of that rule for the repository, as ` + "`rigor set`" + ` does.

The engine must be in the catalog. The write ends with ` + "`next: fugaro update`" + `
and asks nothing.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runEnginesUse(cmd, args[0], o) },
	}
	f := cmd.Flags()
	settingsAimFlags(cmd, &o.project, &o.config)
	f.StringVar(&o.repo, "repo", "", "the repository the engine is for, as owner/name or a path to its checkout")
	f.StringVar(&o.area, "area", "", "the glob of the path rule; with --repo, the paths of that repository the member is about")
	f.StringVar(&o.name, "name", "", "the area rule's name, required with --area")
	f.BoolVar(&o.ask, "ask", false, enginesAskHelp)
	return cmd
}

func runEnginesUse(cmd *cobra.Command, engineName string, o enginesUseOptions) error {
	if o.area != "" && o.name == "" {
		return userErr("--area needs --name: a rule is addressed by its name; nothing was written")
	}
	if o.area == "" && o.name != "" {
		return userErr("--name names an area rule, so it takes --area; nothing was written")
	}
	repo := ""
	if o.repo != "" {
		resolved, err := repoArg(cmd.Context(), settingsAim(o.project, o.config), o.repo)
		if err != nil {
			return err
		}
		if repo, err = task.CanonicalRepo(resolved); err != nil {
			return userErr("--repo %s: %v; nothing was written", safetext.Field(o.repo), err)
		}
	}
	parts := []string{"fugaro", "engines", "use", quoteWord(engineName)}
	if o.area != "" {
		parts = append(parts, "--area", quoteWord(o.area), "--name", quoteWord(o.name))
	}
	if o.repo != "" {
		parts = append(parts, "--repo", quoteWord(o.repo))
	}
	path, rowKey, what := []string{"defaults", "engine", "default"}, "layer.defaults.engine.default", "make the engine "+safetext.Field(engineName)+" the default"
	switch {
	case o.area != "":
		path, rowKey = []string{"defaults", "engine", "areas"}, "layer.defaults.engine.areas.*.engine"
		what = fmt.Sprintf("make the engine %s run the area %s", safetext.Field(engineName), safetext.Field(o.name))
	case repo != "":
		path, rowKey = []string{"defaults", "engine", "repos", repo}, "layer.defaults.engine.repos"
		what = fmt.Sprintf("make the engine %s run %s", safetext.Field(engineName), safetext.Field(repo))
	}
	return runEnginesWrite(cmd, enginesWrite{
		project: o.project, config: o.config, ask: o.ask,
		rowKey: rowKey, keyPath: path, subcommand: "engines use",
		command: strings.Join(parts, " "), what: what,
		edit: func(old []byte, prev *config.ProjectLayer) ([]byte, error) {
			var next []byte
			var err error
			switch {
			case o.area != "" && repo == "":
				next, err = yamledit.UpsertSeqItemByKey(old, path, "match", o.area, map[string]string{"name": o.name, "engine": engineName})
			case o.area != "":
				next, err = enginesMemberEdit(old, prev, path, engineName, o.name, o.area, repo)
			default:
				next, err = yamledit.SetScalar(old, path, engineName)
			}
			if err != nil {
				return nil, userErr("%s: %v", strings.Join(path, "."), err)
			}
			return next, nil
		},
	})
}

// enginesMemberEdit writes the member the way rigorMemberEdit does, with the
// glob unioned into the paths of a member the rule already has for the repo.
func enginesMemberEdit(old []byte, prev *config.ProjectLayer, path []string, engineName, rule, glob, repo string) ([]byte, error) {
	var area rigor.Area
	for _, a := range prev.Defaults.Engine.Areas {
		if a.Name == rule {
			area.Members = a.Members
		}
	}
	area = rigorMemberAdd(area, repo, glob)
	next, err := yamledit.UpsertSeqItemByKey(old, path, "name", rule, map[string]string{"engine": engineName})
	if err != nil {
		return nil, err
	}
	return yamledit.UpsertSeqItemItemsByKey(next, path, "name", rule, "members", rigorMemberItems(area.Members))
}
