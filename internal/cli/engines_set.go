package cli

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/settings"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// enginesWrite is one change to the project layer's engine blocks. Every
// subcommand differs only in the bytes it builds, so the rest of the write —
// the file, the validation, the managed step, the one write path — is shared
// and is `rigor set`'s own.
type enginesWrite struct {
	project, config string
	ask             bool
	// rowKey is a registry row of the block the write lands in; keyPath is the
	// path the gate and the diff are told about.
	rowKey      string
	keyPath     []string
	subcommand  string
	command     string
	what        string
	edit        func(old []byte, prev *config.ProjectLayer) ([]byte, error)
	alreadyNote string
}

func runEnginesWrite(cmd *cobra.Command, w enginesWrite) error {
	row, ok := settings.Lookup(w.rowKey)
	if !ok {
		return fmt.Errorf("internal: the settings registry holds no %s row", w.rowKey)
	}
	sel, lc, err := settingsAimedSelection(settingsWriteOptions{project: w.project, config: w.config})
	if err != nil {
		return err
	}
	createdPath, createdShell, err := rigorCreateLayerFile(cmd.Context(), lc)
	if err != nil {
		return err
	}
	defer func() {
		if createdShell != nil {
			rigorDiscardCreatedLayer(createdPath, createdShell)
		}
	}()
	target, err := settingsResolveTarget(cmd.Context(), row, settingsWriteOptions{layer: settingsLayerProject, project: w.project, config: w.config}, lc, sel)
	if err != nil {
		return err
	}
	target.keyPath = w.keyPath
	old, err := settingsReadDocument(target)
	if err != nil {
		return err
	}
	prev, problems := config.ParseProjectLayer(old, target.anchor)
	if len(problems) > 0 {
		return userErr("%s: %s", target.path, problems[0].String())
	}
	next, err := w.edit(old, prev)
	if err != nil {
		return err
	}
	if !yamledit.Changed(old, next) {
		fmt.Fprintf(cmd.OutOrStdout(), "%s: %s already reads what was asked for\n", target.path, strings.Join(target.keyPath, "."))
		return nil
	}
	_, problems = config.ParseProjectLayer(next, target.anchor)
	if len(problems) > 0 {
		return userErr("%s; nothing was written", problems[0].String())
	}
	edit := settingsEdit{
		Path:       target.path,
		Old:        old,
		New:        next,
		What:       w.what + " in " + target.path,
		AgentWrite: true,
		AgentAimed: settingsAimedAtTheProject(sel, lc),
		Kind:       target.kind,
		Command:    w.command,
		Ask:        w.ask,
	}
	managed, gate, err := settingsManagedStep(cmd.Context(), lc, sel.Path, target, w.rowKey, "", false, old, next, w.subcommand, settingsGateReads(cmd, false, w.ask, false))
	if err != nil {
		return err
	}
	if err := settingsLayerGate(cmd, target, settingsWriteOptions{layer: settingsLayerProject}, w.rowKey, "", old, next); err != nil {
		return err
	}
	if err := askDecide(cmd.OutOrStdout(), askFlags{ask: w.ask}, managed.Managed, settingsEditConditions(cmd, edit)); err != nil {
		return err
	}
	edit.Managed = managed
	if err := applySettingsEdit(cmd, lc, edit); err != nil {
		return err
	}
	if err := gate.recorded(cmd.Context()); err != nil {
		return err
	}
	fmt.Fprintln(cmd.OutOrStdout(), "next: fugaro update")
	return nil
}

type enginesSetOptions struct {
	project, config string
	ask             bool
	extends         string
	description     string
	crafts          []string
}

func newEnginesSetCmd() *cobra.Command {
	var o enginesSetOptions
	cmd := &cobra.Command{
		Use:   "set NAME --craft CRAFT=MODEL... [--extends ENGINE] [--description TEXT]",
		Short: "Write or replace one engine in the project layer",
		Long: `Write one engine into this machine's project layer file: ` + "`defaults.engines.NAME`" + `,
replaced whole when it exists. --craft CRAFT=MODEL gives a craft its model and
may repeat; crafts left out come from --extends, one level only.

The catalog is checked before a byte is written. The write ends with
` + "`next: fugaro update`" + `, which publishes it; it asks nothing.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runEnginesSet(cmd, args[0], o) },
	}
	f := cmd.Flags()
	settingsAimFlags(cmd, &o.project, &o.config)
	f.StringArrayVar(&o.crafts, "craft", nil, "a craft and its model, as CRAFT=MODEL; repeat for each craft the engine sets")
	f.StringVar(&o.extends, "extends", "", "the engine whose crafts this one inherits when it leaves them out")
	f.StringVar(&o.description, "description", "", "what the engine is for, as `engines list` prints it")
	f.BoolVar(&o.ask, "ask", false, enginesAskHelp)
	return cmd
}

const enginesAskHelp = "in a managed project, ask the confirmation a write would otherwise get instead of writing on the gate's verdict; refused where nobody can answer"

func runEnginesSet(cmd *cobra.Command, name string, o enginesSetOptions) error {
	if len(o.crafts) == 0 && o.extends == "" {
		return userErr("engine %s sets no model: give --craft CRAFT=MODEL or --extends ENGINE; nothing was written", safetext.Field(name))
	}
	models := map[string]string{}
	for _, c := range o.crafts {
		craft, model, ok := strings.Cut(c, "=")
		if !ok || craft == "" || model == "" {
			return userErr("--craft %s is not CRAFT=MODEL; nothing was written", safetext.Field(c))
		}
		models[craft] = model
	}
	parts := []string{"fugaro", "engines", "set", quoteWord(name)}
	for _, c := range o.crafts {
		parts = append(parts, "--craft", quoteWord(c))
	}
	if o.extends != "" {
		parts = append(parts, "--extends", quoteWord(o.extends))
	}
	if o.description != "" {
		parts = append(parts, "--description", quoteWord(o.description))
	}
	path := []string{"defaults", "engines", name}
	return runEnginesWrite(cmd, enginesWrite{
		project: o.project, config: o.config, ask: o.ask,
		rowKey:     "layer.defaults.engines.*.description",
		keyPath:    path,
		subcommand: "engines set",
		command:    strings.Join(parts, " "),
		what:       fmt.Sprintf("set the engine %s", safetext.Field(name)),
		edit: func(old []byte, prev *config.ProjectLayer) ([]byte, error) {
			next := old
			var err error
			if _, had := prev.Defaults.Engines[name]; had {
				if next, err = yamledit.RemoveKey(next, path); err != nil {
					return nil, userErr("%s: %v", strings.Join(path, "."), err)
				}
			}
			set := func(sub []string, v string) {
				if err == nil && v != "" {
					next, err = yamledit.SetScalar(next, append(slices.Clone(path), sub...), v)
				}
			}
			set([]string{"description"}, o.description)
			set([]string{"extends"}, o.extends)
			for _, craft := range slices.Sorted(maps.Keys(models)) {
				set([]string{"crafts", craft, "model"}, models[craft])
			}
			if err != nil {
				return nil, userErr("%s: %v", strings.Join(path, "."), err)
			}
			return next, nil
		},
	})
}

func newEnginesRmCmd() *cobra.Command {
	var o enginesSetOptions
	cmd := &cobra.Command{
		Use:   "rm NAME",
		Short: "Remove one engine from the project layer, unless something still points at it",
		Long: `Remove ` + "`defaults.engines.NAME`" + ` from this machine's project layer file. It refuses,
naming them, while the default, a repository, an area or another engine's
--extends points at it, and writes nothing. It asks nothing.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runEnginesRm(cmd, args[0], o) },
	}
	settingsAimFlags(cmd, &o.project, &o.config)
	cmd.Flags().BoolVar(&o.ask, "ask", false, enginesAskHelp)
	return cmd
}

func runEnginesRm(cmd *cobra.Command, name string, o enginesSetOptions) error {
	path := []string{"defaults", "engines", name}
	return runEnginesWrite(cmd, enginesWrite{
		project: o.project, config: o.config, ask: o.ask,
		rowKey:     "layer.defaults.engines.*.description",
		keyPath:    path,
		subcommand: "engines rm",
		command:    "fugaro engines rm " + quoteWord(name),
		what:       fmt.Sprintf("remove the engine %s", safetext.Field(name)),
		edit: func(old []byte, prev *config.ProjectLayer) ([]byte, error) {
			if _, ok := prev.Defaults.Engines[name]; !ok {
				return nil, userErr("no engine named %s in the project layer; nothing was removed", safetext.Field(name))
			}
			if used := enginePointers(prev, name); len(used) > 0 {
				return nil, userErr("engine %s is still used by %s: move them first; nothing was removed", safetext.Field(name), strings.Join(used, ", "))
			}
			next, err := yamledit.RemoveKeyWithOptions(old, path, yamledit.RemoveOptions{DropEmptyParents: true})
			if err != nil {
				return nil, userErr("%s: %v", strings.Join(path, "."), err)
			}
			return next, nil
		},
	})
}

func enginePointers(l *config.ProjectLayer, name string) []string {
	var used []string
	e := l.Defaults.Engine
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
	for _, other := range slices.Sorted(maps.Keys(l.Defaults.Engines)) {
		if l.Defaults.Engines[other].Extends == name {
			used = append(used, "engine "+safetext.Field(other)+" (extends)")
		}
	}
	return used
}
