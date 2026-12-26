package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

type enginesUseOptions struct {
	project, config  string
	repo, area, name string
	none             bool
}

func newEnginesUseCmd() *cobra.Command {
	var o enginesUseOptions
	cmd := &cobra.Command{
		Use:   "use NAME|--none [--repo REPO] [--area GLOB --name NAME]",
		Short: "Make an engine the project's default, one repository's, or one area's",
		Long: `Write which engine runs into this machine's project config. With no flag it
sets ` + "`engine.default`" + `, the engine every repository starts from.
--repo owner/name sets ` + "`engine.repos`" + ` for that repository.
--area GLOB --name RULE sets the engine of one path rule; with --repo it
writes the member of that rule for the repository, as ` + "`rigor set`" + ` does.

--none takes no NAME and clears a pick: it writes ` + "`none`" + ` as the default, or
with --repo as that repository's engine; with --area GLOB --name RULE it removes
that rule, and with --name RULE alone the rule of that name that has no match.

The engine must be in the catalog. The write ends with ` + "`next: fugaro update`" + `
and asks nothing. In a coding agent's session it is refused.`,
		// The count is judged in runEnginesUse, after the agent-session refusal,
		// so a bare `use --none` is refused there like every other write.
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runEnginesUse(cmd, strings.Join(args, ""), o)
		},
	}
	f := cmd.Flags()
	settingsAimFlags(cmd, &o.project, &o.config)
	f.StringVar(&o.repo, "repo", "", "the repository the engine is for, as owner/name or a path to its checkout")
	f.StringVar(&o.area, "area", "", "the glob of the path rule; with --repo, the paths of that repository the member is about")
	f.StringVar(&o.name, "name", "", "the area rule's name, required with --area")
	f.BoolVar(&o.none, "none", false, "clear the pick instead of naming an engine")
	return cmd
}

func runEnginesUse(cmd *cobra.Command, engineName string, o enginesUseOptions) error {
	if err := enginesRefuseAgentSession(cmd, "use"); err != nil {
		return err
	}
	if o.area != "" && o.name == "" {
		return userErr("--area needs --name: a rule is addressed by its name; nothing was written")
	}
	switch {
	case o.none && engineName != "":
		return userErr("--none takes no engine name: drop one of the two; nothing was written")
	case !o.none && engineName == "":
		return userErr("name the engine to use, or pass --none to clear the pick; nothing was written")
	case o.none && o.repo != "" && (o.area != "" || o.name != ""):
		return userErr("--none removes an area rule whole, never one repository's member: drop --repo; nothing was written")
	}
	if o.area == "" && o.name != "" && !o.none {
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
	if o.none {
		return runEnginesUseNone(cmd, o, repo)
	}
	parts := []string{"fugaro", "engines", "use", quoteWord(engineName)}
	if o.area != "" {
		parts = append(parts, "--area", quoteWord(o.area), "--name", quoteWord(o.name))
	}
	if o.repo != "" {
		parts = append(parts, "--repo", quoteWord(o.repo))
	}
	path, what := []string{"engine", "default"}, "make the engine "+safetext.Field(engineName)+" the default"
	switch {
	case o.area != "":
		path = []string{"engine", "areas"}
		what = fmt.Sprintf("make the engine %s run the area %s", safetext.Field(engineName), safetext.Field(o.name))
	case repo != "":
		path = []string{"engine", "repos", repo}
		what = fmt.Sprintf("make the engine %s run %s", safetext.Field(engineName), safetext.Field(repo))
	}
	return runEnginesWrite(cmd, enginesWrite{
		project: o.project, config: o.config,
		keyPath: path,
		command: strings.Join(parts, " "), what: what,
		edit: func(old []byte, prev *localcfg.Config) ([]byte, error) {
			var next []byte
			var err error
			// The list `use --none` leaves stated empty is flow style, which no
			// edit splices into, so the first rule written takes its place.
			if o.area != "" && len(prev.Engine.Areas) == 0 {
				if old, err = yamledit.RemoveKey(old, path); err != nil {
					return nil, userErr("%s: %v", strings.Join(path, "."), err)
				}
			}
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

// runEnginesUseNone clears one pick. The default and a repository's entry are
// written as config.EngineNone, because the publish only overrides a pick the
// file states; an area has no such word, so its rule is removed and the list
// is left stated, empty when that was its last rule (D5166, D5177).
func runEnginesUseNone(cmd *cobra.Command, o enginesUseOptions, repo string) error {
	parts := []string{"fugaro", "engines", "use", "--none"}
	path, what := []string{"engine", "default"}, "clear the default engine"
	keyField, keyValue := "", ""
	switch {
	case o.area != "":
		parts = append(parts, "--area", quoteWord(o.area), "--name", quoteWord(o.name))
		path, what = []string{"engine", "areas"}, "remove the engine area "+safetext.Field(o.name)
		keyField, keyValue = "match", o.area
	case o.name != "":
		parts = append(parts, "--name", quoteWord(o.name))
		path, what = []string{"engine", "areas"}, "remove the engine area "+safetext.Field(o.name)
		keyField, keyValue = "name", o.name
	case repo != "":
		parts = append(parts, "--repo", quoteWord(o.repo))
		path, what = []string{"engine", "repos", repo}, "clear the engine of "+safetext.Field(repo)
	}
	return runEnginesWrite(cmd, enginesWrite{
		project: o.project, config: o.config,
		keyPath: path,
		command: strings.Join(parts, " "), what: what,
		edit: func(old []byte, prev *localcfg.Config) ([]byte, error) {
			var next []byte
			var err error
			if keyField == "" {
				// Beside an engine of that name the word would pick it, not clear.
				if _, ok := prev.Engines[config.EngineNone]; ok {
					return nil, userErr("engines.none exists, so `none` would pick it: rename that engine first; nothing was written")
				}
				next, err = yamledit.SetScalar(old, path, config.EngineNone)
			} else {
				// The edit removes the first item the key finds, so that item is
				// the one held to the other half of what the command named.
				at := slices.IndexFunc(prev.Engine.Areas, func(a config.EngineArea) bool {
					return keyField == "match" && a.Match == o.area || keyField == "name" && a.Name == o.name
				})
				switch {
				case at < 0:
					return old, nil
				case keyField == "match" && prev.Engine.Areas[at].Name != o.name:
					return nil, userErr("the rule with that --area has another name: give its own as --name; nothing was written")
				case keyField == "name" && prev.Engine.Areas[at].Match != "":
					return nil, userErr("the rule of that --name has a match: pass it as --area to remove the rule; nothing was written")
				// A key left with no value reads as a list never written, and the
				// publish must be able to tell the last rule's removal from that.
				case len(prev.Engine.Areas) == 1:
					next, err = yamledit.SetEmptySequence(old, path)
				default:
					next, err = yamledit.RemoveSeqItemByKey(old, path, keyField, keyValue)
				}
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
func enginesMemberEdit(old []byte, prev *localcfg.Config, path []string, engineName, rule, glob, repo string) ([]byte, error) {
	var area rigor.Area
	for _, a := range prev.Engine.Areas {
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
