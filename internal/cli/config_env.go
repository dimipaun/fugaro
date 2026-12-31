package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/settings"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// envApproval is one plain value a person typed: what this publish may change
// with no --executable-changes. Template "" is the project's; Value nil is a removal.
type envApproval struct {
	Template, Name string
	Value          *string
}

// approveEnv is prev as if the approved values were already published: what
// executableChanges still finds against next was not approved. prev may be nil.
func approveEnv(prev *config.ProjectRepos, approved []envApproval) *config.ProjectRepos {
	var out config.ProjectRepos
	if prev != nil {
		out = *prev
	}
	out.Env = maps.Clone(out.Env)
	out.Templates = maps.Clone(out.Templates)
	for name, p := range out.Templates {
		p.Env = maps.Clone(p.Env)
		out.Templates[name] = p
	}
	for _, a := range approved {
		env := out.Env
		if a.Template != "" {
			env = out.Templates[a.Template].Env
		}
		if a.Value == nil {
			delete(env, a.Name)
			continue
		}
		if env == nil {
			env = map[string]string{}
		}
		env[a.Name] = *a.Value
		if a.Template == "" {
			out.Env = env
			continue
		}
		if out.Templates == nil {
			out.Templates = map[string]config.Template{}
		}
		p := out.Templates[a.Template]
		p.Env = env
		out.Templates[a.Template] = p
	}
	return &out
}

// unapprovedChanges is what executableChanges finds between prev and next that
// approved does not cover. A default_template switch is judged on prev itself:
// an approved removal can empty the old default and hide the switch.
func unapprovedChanges(prev, next *config.ProjectRepos, approved []envApproval) ([]string, error) {
	left, err := executableChanges(approveEnv(prev, approved), next)
	if err != nil {
		return nil, err
	}
	if c := defaultTemplateChange(prev, next); c != "" && !slices.Contains(left, c) {
		left = append(left, c)
	}
	return left, nil
}

func init() {
	argv := []string{"config", "env", "set", settings.ValuePlaceholder}
	for pattern, argv := range map[string][]string{
		"layer.env":             argv,
		"layer.templates.*.env": append(slices.Clone(argv), "--template", "<1>"),
	} {
		if err := settings.RegisterWriter(pattern, settings.Writer{Command: "fugaro config env", Argv: argv, Store: settings.StoreProject}); err != nil {
			panic(err)
		}
	}
}

func newConfigEnvCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "env",
		Short: "List, add, set and remove the plain env values of the repo settings",
		Long: "env: in the repo settings gives jobs plain values, such as a registry URL,\n" +
			"for the whole project or for one template. Anyone who reads the settings\n" +
			"reads them, so a password goes in secrets: instead.",
	}
	cmd.AddCommand(newConfigEnvLsCmd(),
		newConfigEnvWriteCmd("add", "NAME=VALUE...", "Add plain env values and publish them",
			"Add one or more values and publish them. A name that is already there is\nrefused: use set."),
		newConfigEnvWriteCmd("set", "NAME=VALUE...", "Set plain env values and publish them",
			"Set one or more values, there already or not, and publish them."),
		newConfigEnvWriteCmd("rm", "NAME...", "Remove plain env values and publish the removal",
			"Remove one or more values and publish the removal."))
	return cmd
}

// envRow is one value of `ls`, and one entry of its --json.
type envRow struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	From     string `json:"from"`
	Template string `json:"template,omitempty"`
}

func newConfigEnvLsCmd() *cobra.Command {
	var template string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List the plain env values of the repo settings",
		Long: "List the project's values and every template's, from this machine's repo\n" +
			"settings file.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, lc, err := settingsReadSelection(settingsWriteOptions{})
			if err != nil {
				return err
			}
			path, _, l, err := localLayer(lc)
			if err != nil {
				return err
			}
			if l == nil {
				return userErr("no repo settings file at %s: run fugaro update", path)
			}
			if err := envTemplateKnown(l, template); err != nil {
				return err
			}
			rows := []envRow{}
			add := func(from, name string, env map[string]string) {
				for _, k := range slices.Sorted(maps.Keys(env)) {
					rows = append(rows, envRow{Name: k, Value: env[k], From: from, Template: name})
				}
			}
			if template == "" {
				add("project", "", l.Env)
			}
			for _, name := range slices.Sorted(maps.Keys(l.Templates)) {
				if template == "" || template == name {
					add("template", name, l.Templates[name].Env)
				}
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, struct {
					Version int      `json:"version"`
					Project string   `json:"project"`
					Env     []envRow `json:"env"`
				}{1, lc.Name, rows})
			}
			if len(rows) == 0 {
				fmt.Fprintln(out, "no plain env values are set")
				return nil
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tVALUE\tFROM")
			for _, r := range rows {
				from := r.From
				if r.Template != "" {
					from += " " + r.Template
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\n", r.Name, cellOneLine(r.Value), from)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().StringVar(&template, "template", "", "list this template's values only")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the versioned document")
	return cmd
}

func newConfigEnvWriteCmd(verb, args, short, long string) *cobra.Command {
	var template string
	cmd := &cobra.Command{
		Use:   verb + " " + args,
		Short: short,
		Long: long + "\nSeveral names are one change.\n\n" +
			"The command prints each old and new value, writes this machine's repo\n" +
			"settings file and publishes it. Typing it is the approval, for these values\n" +
			"only; a coding agent's session is refused it.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runConfigEnvWrite(cmd, verb, template, args)
		},
	}
	cmd.Flags().StringVar(&template, "template", "", "write this template's env, not the project's")
	return cmd
}

func runConfigEnvWrite(cmd *cobra.Command, verb, template string, args []string) error {
	if agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())) != "" {
		return userErr("nothing was written: an agent's session cannot change env; run it yourself: %s", envCommandShown(verb, template, args))
	}
	approved, err := envApprovals(verb, template, args)
	if err != nil {
		return err
	}
	sel, lc, err := settingsAimedSelection(settingsWriteOptions{})
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	if err := requireManaged(ctx, cmd, lc); err != nil {
		return err
	}
	opts := settingsWriteOptions{layer: settingsLayerProject}
	row, _ := settings.Lookup("layer.env")
	target, err := settingsResolveTarget(ctx, row, opts, lc, sel)
	if err != nil {
		return err
	}
	key := "layer.env"
	if template != "" {
		key = "layer.templates." + template + ".env"
	}
	target.keyPath = strings.Split(strings.TrimPrefix(key, "layer."), ".")
	old, err := settingsReadDocument(target)
	if err != nil {
		return err
	}
	have, err := envLayer(old, target)
	if err != nil {
		return err
	}
	if err := envTemplateKnown(have, template); err != nil {
		return err
	}
	if err := settingsAccessWrite(ctx, lc, opts, target, "fugaro config env"); err != nil {
		return err
	}
	base, head, err := envPublished(ctx, lc)
	if err != nil {
		return err
	}
	// A command repeated after a failed publish finds its own edit in the file,
	// so what exists is judged on the published settings too.
	published := true
	for _, a := range approved {
		local, live := a.in(have), a.in(head)
		pending := sameText(local, a.Value) && !sameText(live, a.Value)
		switch {
		case verb == "add" && (live != nil || local != nil) && !(pending && live == nil):
			return userErr("nothing was written: env already has %s: use fugaro config env set", a.Name)
		case verb == "rm" && local == nil && live == nil:
			return userErr("nothing was written: env has no %s: see fugaro config env ls", a.Name)
		case !sameText(live, a.in(base)) && !sameText(live, a.Value):
			// Merged later it would conflict, or the publish would keep theirs.
			return userErr("nothing was written: another publisher changed %s: run fugaro config pull, then this again", a.Name)
		}
		published = published && sameText(live, a.Value)
	}
	next, err := envEdit(old, target.keyPath, have, approved)
	if err != nil {
		return userErr("nothing was written: cannot edit env here (%s): edit the file, then fugaro config publish --executable-changes", yamledit.ReasonOf(err))
	}
	want, err := envLayer(next, target)
	if err != nil {
		return err
	}
	left, err := unapprovedChanges(base, want, approved)
	if err != nil {
		return userErr("nothing was written: this fugaro cannot compare executable key %s: upgrade it or file a bug", err)
	}
	if len(left) > 0 {
		fmt.Fprintln(cmd.ErrOrStderr(), envChangeLines(left))
		return userErr("nothing was written: the file holds the unpublished changes above; publish them first: fugaro config publish --executable-changes")
	}
	if !yamledit.Changed(old, next) && published {
		fmt.Fprintln(cmd.OutOrStdout(), "already published: nothing to change")
		return nil
	}
	changes, err := envChangesShown(base, have, want)
	if err != nil {
		return userErr("nothing was written: this fugaro cannot compare executable key %s: upgrade it or file a bug", err)
	}
	var details []string
	if yamledit.Changed(old, next) {
		if err := applySettingsEdit(cmd, lc, settingsEdit{
			Path: target.path, Old: old, New: next, Kind: target.kind,
			What:    envChangeLines(changes),
			Command: envCommandShown(verb, template, args),
			Collect: &details,
		}); err != nil {
			return err
		}
	} else {
		// The file holds the values already: what this publishes is still shown.
		fmt.Fprintln(cmd.OutOrStdout(), envChangeLines(changes))
	}
	if err := runAfterWrite(ctx, cmd, afterWriteChange{Key: key, Store: settings.StoreProject, Details: strings.Join(details, ""), Env: approved}); err != nil {
		return err
	}
	if layerHoldsSecretsOrEnv(want) {
		fmt.Fprintln(cmd.ErrOrStderr(), layerSecretsOrEnvSkew)
	}
	return nil
}

// envChangesShown is what want publishes over base, then what it changes in this
// machine's file alone: a typed value the file held already is still going live.
func envChangesShown(base, have, want *config.ProjectRepos) ([]string, error) {
	changes, err := executableChanges(base, want)
	if err != nil {
		return nil, err
	}
	local, err := executableChanges(have, want)
	if err != nil {
		return nil, err
	}
	// "<owner>: <key>: " is the same in both lists; only the old value differs.
	label := func(c string) string { return strings.Join(strings.SplitN(c, ": ", 3)[:2], ": ") }
	for _, c := range local {
		if !slices.ContainsFunc(changes, func(d string) bool { return label(d) == label(c) }) {
			changes = append(changes, c)
		}
	}
	return changes, nil
}

func envChangeLines(changes []string) string {
	var out []string
	for _, c := range changes {
		out = append(out, "  "+pluginwire.Printable(c))
	}
	return strings.Join(out, "\n")
}

// envCommandShown is the command for a person to run, with no value in it.
func envCommandShown(verb, template string, args []string) string {
	words := []string{"fugaro config env " + verb}
	for _, arg := range args {
		name, _, hasValue := strings.Cut(arg, "=")
		// A word with no = may be a value typed without its name.
		if !config.EnvNameRE.MatchString(name) || verb != "rm" && !hasValue {
			name = "NAME"
		}
		if hasValue || verb != "rm" {
			name += "=..."
		}
		words = append(words, name)
	}
	if config.ProjectNameRE.MatchString(template) {
		words = append(words, "--template "+template)
	}
	return strings.Join(words, " ")
}

// envApprovals reads the command's words. No refusal holds a value: a name that
// is none may be one, so it is told by its position.
func envApprovals(verb, template string, args []string) ([]envApproval, error) {
	var out []envApproval
	for i, arg := range args {
		a := envApproval{Template: template, Name: arg}
		if verb != "rm" {
			name, value, ok := strings.Cut(arg, "=")
			if !ok {
				return nil, userErr("nothing was written: entry %d is not NAME=VALUE", i+1)
			}
			a.Name, a.Value = name, &value
		}
		if !config.EnvNameRE.MatchString(a.Name) {
			return nil, userErr("nothing was written: entry %d has no upper-case environment variable name", i+1)
		}
		if slices.ContainsFunc(out, func(b envApproval) bool { return b.Name == a.Name }) {
			return nil, userErr("nothing was written: %s is named twice", a.Name)
		}
		if a.Value != nil {
			if ps := config.PlainEnvProblems("env", map[string]string{a.Name: *a.Value}); len(ps) > 0 {
				return nil, userErr("nothing was written: %s", ps[0].String())
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// in is the value l holds under a's name at a's level, nil for none.
func (a envApproval) in(l *config.ProjectRepos) *string {
	if l == nil {
		return nil
	}
	env := l.Env
	if a.Template != "" {
		env = l.Templates[a.Template].Env
	}
	if v, ok := env[a.Name]; ok {
		return &v
	}
	return nil
}

func sameText(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

func envLayer(data []byte, target settingsTarget) (*config.ProjectRepos, error) {
	l, ps := config.ParseProjectRepos(data, target.anchor)
	if len(ps) > 0 {
		return nil, userErr("nothing was written: invalid repo settings: %s", ps[0].String())
	}
	return l, nil
}

func envTemplateKnown(l *config.ProjectRepos, template string) error {
	if _, ok := l.Templates[template]; ok || template == "" {
		return nil
	}
	if len(l.Templates) == 0 {
		return userErr("no template %s: the repo settings have none", oneLine(template))
	}
	return userErr("no template %s: the repo settings have %s", oneLine(template), strings.Join(slices.Sorted(maps.Keys(l.Templates)), ", "))
}

// envPublished is the settings this machine's file was written from and the
// ones published now. An invalid one is nil, so all it held counts as changed.
func envPublished(ctx context.Context, lc *localcfg.Config) (base, head *config.ProjectRepos, err error) {
	url := recordReadURL(lc)
	data, gen, exists, err := layerPublishedRead(ctx, lc, url)
	if err != nil {
		return nil, nil, remote(fmt.Errorf("nothing was written: reading the published repo settings: %w", err))
	}
	parse := func(data []byte) *config.ProjectRepos {
		l, ps := config.ParseProjectRepos(data, config.ReposAnchor{})
		if len(ps) > 0 {
			return nil
		}
		return l
	}
	if exists {
		head = parse(data)
	}
	recorded, perr := strconv.ParseInt(lc.LayerGeneration, 10, 64)
	if !exists || perr != nil || recorded == gen {
		return head, head, nil
	}
	b, err := openRecordBucket(ctx, url)
	if err != nil {
		return nil, nil, remote(fmt.Errorf("nothing was written: opening the runs bucket: %w", err))
	}
	defer b.Close()
	data, err = readBaseGeneration(ctx, b, config.ReposKey, recorded)
	switch {
	case errors.Is(err, blobx.ErrNoGenerations), errors.Is(err, blobx.ErrNotExist):
		return head, head, nil
	case err != nil:
		return nil, nil, remote(fmt.Errorf("nothing was written: reading generation %d of the repo settings: %w", recorded, err))
	}
	return parse(data), head, nil
}

// envEdit is src with the approved values in the env: map at path. One left
// empty is removed, and a template it was all of stays; any other the editor
// cannot splice into is an error.
func envEdit(src []byte, path []string, have *config.ProjectRepos, approved []envApproval) ([]byte, error) {
	env := maps.Clone(have.Env)
	if t := approved[0].Template; t != "" {
		env = maps.Clone(have.Templates[t].Env)
	}
	if env == nil {
		env = map[string]string{}
	}
	next, err := src, error(nil)
	for _, a := range approved {
		at := append(slices.Clone(path), a.Name)
		if a.Value == nil {
			delete(env, a.Name)
		} else {
			env[a.Name] = *a.Value
		}
		switch {
		case err != nil || sameText(a.in(have), a.Value):
		case a.Value == nil:
			next, err = yamledit.RemoveKey(next, at)
		default:
			next, err = setEnvText(next, at, *a.Value)
		}
	}
	if len(env) > 0 {
		return next, err
	}
	if err != nil && yamledit.ReasonOf(err) != yamledit.ReasonFlowCollection {
		return nil, err
	}
	parent, _ := settingsNodeIn(src, path[:len(path)-1]).(map[string]any)
	if _, only := parent["env"]; only && len(parent) == 1 {
		return yamledit.SetEmptyMapping(src, path[:len(path)-1])
	}
	return yamledit.RemoveKey(src, path)
}

// setEnvText is SetScalar for a value that is text whatever it spells.
func setEnvText(src []byte, path []string, value string) ([]byte, error) {
	switch value {
	case "~", "null", "Null", "NULL":
		// SetScalar writes these as YAML's null. It keeps the quotes that are
		// there, so a text that needs them goes in first.
		var err error
		if src, err = yamledit.SetScalar(src, path, "a: b"); err != nil {
			return nil, err
		}
	}
	return yamledit.SetScalar(src, path, value)
}
