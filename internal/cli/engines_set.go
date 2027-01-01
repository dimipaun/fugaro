package cli

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// enginesWrite is one change to the engine blocks of this machine's project
// config, the one file the publish reads engines from (D5090). Every subcommand
// differs only in the bytes it builds.
type enginesWrite struct {
	project, config string
	keyPath         []string
	command         string
	what            string
	edit            func(old []byte, prev *localcfg.Config) ([]byte, error)
}

// enginesRefuseAgentSession is each writer's first step, before any read of a
// file or the cloud: a model choice in the owner's config is the owner's
// (D5091), also when the edit would change nothing.
func enginesRefuseAgentSession(cmd *cobra.Command, subcommand string) error {
	if settingsEditConditions(cmd, settingsEdit{}).Agent == "" {
		return nil
	}
	return userErr("fugaro engines %s is the owner's: run it at your own terminal, not in a coding agent's session; nothing was written", subcommand)
}

func runEnginesWrite(cmd *cobra.Command, w enginesWrite) error {
	sel, lc, err := settingsAimedLocalFile(settingsWriteOptions{project: w.project, config: w.config}, "fugaro engines set, rm and use")
	if err != nil {
		return err
	}
	if err := refuseSharedWrite(sel); err != nil {
		return err
	}
	target := settingsTarget{kind: settingsDocLocal, path: sel.Path}
	old, err := settingsReadDocument(target)
	if err != nil {
		return err
	}
	// The edit decides from the bytes the write compares against, never from
	// the selection's earlier read: a change between the two would be judged
	// on one and written over the other.
	// ParseJoined, as Load: a key a newer CLI wrote is set aside, not refused.
	prev, err := localcfg.ParseJoined(old)
	if err != nil {
		return userErr("%s: %v; nothing was written", sel.Path, err)
	}
	next, err := w.edit(old, prev)
	if err != nil {
		return err
	}
	if !yamledit.Changed(old, next) {
		fmt.Fprintf(cmd.OutOrStdout(), "%s: %s already reads what was asked for\n", sel.Path, strings.Join(w.keyPath, "."))
		return nil
	}
	if err := settingsReparse(target, next); err != nil {
		return userErr("%v; nothing was written", err)
	}
	if err := applySettingsEdit(cmd, lc, settingsEdit{
		Path: sel.Path, Kind: settingsDocLocal, Old: old, New: next,
		What: w.what + " in " + sel.Path, Command: w.command,
	}); err != nil {
		return err
	}
	fmt.Fprintln(cmd.OutOrStdout(), "next: fugaro update")
	return nil
}

type enginesSetOptions struct {
	project, config string
	extends         string
	description     string
	crafts          []string
	efforts         []string
	strength        int
}

func newEnginesSetCmd() *cobra.Command {
	var o enginesSetOptions
	cmd := &cobra.Command{
		Use:   "set NAME --craft CRAFT=MODEL... [--extends ENGINE] [--description TEXT] [--strength N]",
		Short: "Write or replace one engine in this machine's project config",
		Long: `Write one engine into this machine's project config: ` + "`engines.NAME`" + `,
replaced whole, efforts included, when --craft or --extends is given. --craft
CRAFT=MODEL gives a craft its model and may repeat; CRAFT=A,B gives it a list,
and each run takes the cheapest. Crafts left out come from --extends, one level
only. --strength N ranks the engine for when the orchestrator needs a stronger
one; given alone, it sets only the strength of an engine the file holds.
--effort given alone sets only that effort. On an engine only the published
policy holds, either flag copies the engine whole first, less an effort on a
craft whose model this machine's providers serve.

The catalog is checked before a byte is written. The write ends with
` + "`next: fugaro update`" + `, which publishes it; it asks nothing. In a coding agent's
session it is refused: an engine is the owner's to write.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runEnginesSet(cmd, args[0], o) },
	}
	f := cmd.Flags()
	settingsAimFlags(cmd, &o.project, &o.config)
	f.StringArrayVar(&o.crafts, "craft", nil, "a craft and its model, as CRAFT=MODEL, or CRAFT=A,B for the cheapest of a list; repeat for each craft the engine sets")
	f.StringArrayVar(&o.efforts, "effort", nil, "a craft and its effort, as CRAFT=EFFORT; repeat for each craft")
	f.StringVar(&o.extends, "extends", "", "the engine whose crafts this one inherits when it leaves them out")
	f.StringVar(&o.description, "description", "", "what the engine is for, as `engines list` prints it")
	f.IntVar(&o.strength, "strength", 0, "the engine's rank when the orchestrator needs a stronger one: a whole number from 1 up, unique in the catalog")
	return cmd
}

func runEnginesSet(cmd *cobra.Command, name string, o enginesSetOptions) error {
	if err := enginesRefuseAgentSession(cmd, "set"); err != nil {
		return err
	}
	if name == config.EngineNone {
		return userErr("`none` is reserved: it is the word that clears a pick, so name the engine otherwise; nothing was written")
	}
	parts := []string{"fugaro", "engines", "set", quoteWord(name)}
	want := config.Engine{Description: o.description, Extends: o.extends, Crafts: map[string]config.Craft{}}
	for _, c := range o.crafts {
		craft, model, ok := strings.Cut(c, "=")
		if !ok || craft == "" || model == "" {
			return userErr("--craft %s is not CRAFT=MODEL; nothing was written", safetext.Field(c))
		}
		cr := config.Craft{Model: model}
		if ids := strings.Split(model, ","); len(ids) > 1 {
			cr = config.Craft{Model: ids[0], Models: config.NewModelList(ids...)}
		}
		want.Crafts[craft] = cr
		parts = append(parts, "--craft", quoteWord(c))
	}
	efforts := map[string]string{}
	for _, e := range o.efforts {
		craft, effort, ok := strings.Cut(e, "=")
		if !ok || !craftEffortKey("engines."+name+".crafts."+craft+".effort") || !config.ValidEffort(effort) {
			return userErr("--effort %s is not CRAFT=EFFORT, a craft and one of %s; nothing was written", safetext.Field(e), strings.Join(config.Efforts, ", "))
		}
		efforts[craft] = effort
		parts = append(parts, "--effort", quoteWord(e))
	}
	strengthSet := cmd.Flags().Changed("strength")
	if strengthSet && o.strength < 1 {
		return userErr("--strength %d: a strength is a whole number from 1 up; nothing was written", o.strength)
	}
	if o.extends != "" {
		parts = append(parts, "--extends", quoteWord(o.extends))
	}
	if o.description != "" {
		parts = append(parts, "--description", quoteWord(o.description))
	}
	if strengthSet {
		parts = append(parts, "--strength", strconv.Itoa(o.strength))
	}
	whole := len(o.crafts) > 0 || o.extends != ""
	bareStrength := strengthSet && !whole && o.description == ""
	what := "set the engine"
	switch {
	case whole:
	case bareStrength:
		what = "set the strength of engine"
	case o.description != "" || len(efforts) == 0:
		return userErr("engine %s sets no model: give --craft CRAFT=MODEL or --extends ENGINE; nothing was written", safetext.Field(name))
	default:
		what = "set the efforts of engine"
	}
	path := []string{"engines", name}
	return runEnginesWrite(cmd, enginesWrite{
		project: o.project, config: o.config,
		keyPath: path,
		command: strings.Join(parts, " "),
		what:    what + " " + safetext.Field(name),
		edit: func(old []byte, prev *localcfg.Config) ([]byte, error) {
			next := old
			var err error
			set := func(v string, sub ...string) {
				if err == nil && v != "" {
					next, err = yamledit.SetScalar(next, append(slices.Clone(path), sub...), v)
				}
			}
			_, had := prev.Engines[name]
			e := want
			if _, listed := prev.EnginesRemoved[name]; listed {
				// The last name leaves the mapping stated empty: a deleted key
				// conflicts whole with a name a teammate adds before the merge.
				// A flow mapping is refused there, and RemoveKey leaves it `{}`.
				emptied, emptyErr := yamledit.SetEmptyMapping(next, []string{"engines_removed"})
				if len(prev.EnginesRemoved) == 1 && emptyErr == nil {
					next = emptied
				} else {
					next, err = yamledit.RemoveKey(next, []string{"engines_removed", name})
				}
			}
			switch {
			case err != nil:
			case whole && had:
				next, err = yamledit.RemoveKey(next, path)
			case !whole && !had:
				// A file entry replaces the node's by name, so a bare strength
				// or effort would leave an engine with no crafts: the node's is
				// copied whole (D5161).
				catalog, cerr := enginesNodeCatalog(cmd, prev)
				if cerr != nil {
					return nil, cerr
				}
				held, ok := catalog[name]
				if !ok && bareStrength {
					return nil, userErr("engine %s is in neither this file nor the published policy: give --craft CRAFT=MODEL or --extends ENGINE too; nothing was written", safetext.Field(name))
				}
				if _, stated := prev.Engines[held.Extends]; held.Extends != "" && !stated {
					// The loader's own refusal would name a key this file does not hold.
					return nil, userErr("engine %s extends %s: set that one first; nothing was written", safetext.Field(name), safetext.Field(held.Extends))
				}
				// A name the node does not hold keeps e: efforts alone are a legal engine (D4633).
				if ok {
					e = held
				}
				e = withoutRefusedEfforts(name, e, prev.Providers)
			}
			set(e.Description, "description")
			set(e.Extends, "extends")
			switch {
			case strengthSet:
				set(strconv.Itoa(o.strength), "strength")
			case e.Strength != nil:
				set(strconv.Itoa(*e.Strength), "strength")
			}
			for _, craft := range slices.Sorted(maps.Keys(e.Crafts)) {
				if ids := e.Crafts[craft].Models.IDs(); len(ids) == 0 {
					set(e.Crafts[craft].Model, "crafts", craft, "model")
				} else if err == nil {
					next, err = setCraftModels(next, append(slices.Clone(path), "crafts", craft), ids)
				}
				set(e.Crafts[craft].Effort, "crafts", craft, "effort")
			}
			for _, craft := range slices.Sorted(maps.Keys(efforts)) {
				set(efforts[craft], "crafts", craft, "effort")
			}
			if err != nil {
				return nil, userErr("%s: %v", strings.Join(path, "."), err)
			}
			return next, nil
		},
	})
}

// withoutRefusedEfforts is the node's engine as this machine's file can hold
// it: the loader refuses an effort on a craft whose model one of providers
// serves, and a run drops that effort anyway (D5101).
func withoutRefusedEfforts(name string, e config.Engine, providers map[string]config.ModelProvider) config.Engine {
	crafts := maps.Clone(e.Crafts)
	for craft, c := range crafts {
		served := config.Engines{name: {Crafts: map[string]config.Craft{craft: c}}}
		if errs, _ := config.CraftEffortProblems(config.Crafts{}, served, providers); len(errs) > 0 {
			c.Effort = ""
			crafts[craft] = c
		}
	}
	e.Crafts = crafts
	return e
}

// enginesNodeCatalog is the engines of the node lc's own database publishes.
// lc is the parse of the file being written: selecting a project again here
// could land on another one, a checkout's, and copy its engine into this file.
func enginesNodeCatalog(cmd *cobra.Command, lc *localcfg.Config) (config.Engines, error) {
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return nil, err
	}
	node, found, err := projectPolicyRead(cmd.Context(), lc)
	if err != nil {
		return nil, remote(policyReadErr(err))
	}
	return engineNodeCatalog(node, found), nil
}

func newEnginesRmCmd() *cobra.Command {
	var o enginesSetOptions
	cmd := &cobra.Command{
		Use:   "rm NAME",
		Short: "Remove one engine from this machine's project config, unless something still points at it",
		Long: `Remove ` + "`engines.NAME`" + ` from this machine's project config and record the
name in ` + "`engines_removed`" + `, so the next ` + "`fugaro update`" + ` takes the engine off
the published policy too; an engine only the published policy holds is
recorded the same way. ` + "`fugaro engines set NAME`" + ` takes the name back. It
refuses, naming them, while the default, a repository, an area or another
engine's --extends points at it, and writes nothing. It asks nothing, and is
refused in a coding agent's session.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runEnginesRm(cmd, args[0], o) },
	}
	settingsAimFlags(cmd, &o.project, &o.config)
	return cmd
}

func runEnginesRm(cmd *cobra.Command, name string, o enginesSetOptions) error {
	if err := enginesRefuseAgentSession(cmd, "rm"); err != nil {
		return err
	}
	path := []string{"engines", name}
	return runEnginesWrite(cmd, enginesWrite{
		project: o.project, config: o.config,
		keyPath: path,
		command: "fugaro engines rm " + quoteWord(name),
		what:    fmt.Sprintf("remove the engine %s", safetext.Field(name)),
		edit: func(old []byte, prev *localcfg.Config) ([]byte, error) {
			if used := enginePointers(prev, name); len(used) > 0 {
				tail := ": move them first; nothing was removed"
				if used[0] == "the default" {
					tail = ": clear it with `fugaro engines use --none`; nothing was removed"
					if len(used) > 1 {
						tail = ": `fugaro engines use --none`, move the rest; nothing was removed"
					}
				}
				return nil, userErr("%s", withheldLine(fmt.Sprintf("engine %s is used by ", safetext.Field(name)), used, tail))
			}
			next, err := old, error(nil)
			if _, ok := prev.Engines[name]; ok {
				next, err = yamledit.RemoveKeyWithOptions(old, path, yamledit.RemoveOptions{DropEmptyParents: true})
			} else {
				// runEnginesWrite holds this slice: a node-only name's one key is the record.
				path[0] = "engines_removed"
				if !prev.EnginesRemoved[name] {
					var catalog config.Engines
					if catalog, err = enginesNodeCatalog(cmd, prev); err != nil {
						return nil, err
					}
					if _, ok := catalog[name]; !ok {
						return nil, userErr("no engine named %s here or in the published policy; nothing was removed", safetext.Field(name))
					}
				}
			}
			if err == nil {
				next, err = yamledit.SetScalar(next, []string{"engines_removed", name}, "true")
			}
			if err != nil {
				return nil, userErr("%s: %v", strings.Join(path, "."), err)
			}
			return next, nil
		},
	})
}

func enginePointers(l *localcfg.Config, name string) []string {
	var used []string
	e := l.Engine
	if e.Default == name {
		used = append(used, "the default")
	}
	for _, repo := range slices.Sorted(maps.Keys(e.Repos)) {
		if e.Repos[repo] == name {
			used = append(used, "repo "+safetext.Field(repo))
		}
	}
	for _, a := range e.Areas {
		if a.Engine == name {
			used = append(used, "area "+safetext.Field(a.Name))
		}
	}
	for _, other := range slices.Sorted(maps.Keys(l.Engines)) {
		if l.Engines[other].Extends == name {
			used = append(used, "engine "+safetext.Field(other))
		}
	}
	return used
}
