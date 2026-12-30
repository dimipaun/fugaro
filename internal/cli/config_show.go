package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// configShowDoc is fugaro config show --json: the hook a script uses to
// check a repository resolves as intended (docs/layered-config/spec.md
// §12). project_layer alone cannot tell "no layer applies" from "a layer
// may apply but could not be checked" (--offline with nothing cached:
// project_layer is null either way, and every value's source reads
// "default" either way) — LayerUnknown and CheckedAt are the fields a
// script reads to tell those apart instead of parsing Notes' free text.
type configShowDoc struct {
	ProjectLayer *validateLayer `json:"project_layer"` // null: none applies
	// LayerUnknown is true when whether a layer applies could not be told
	// (an offline command with nothing usable cached): project_layer is
	// then also null, but for a different reason than "none applies".
	LayerUnknown bool `json:"layer_unknown"`
	// CheckedAt is when ProjectLayer was read, nil when there is none to
	// read (no layer applies, or LayerUnknown) — the machine-readable form
	// of the text output's "read %s ago" (design §7).
	CheckedAt    *time.Time        `json:"checked_at,omitempty"`
	ConfigSHA256 string            `json:"config_sha256"`
	Values       []configShowValue `json:"values"`
	Notes        []string          `json:"notes,omitempty"`
}

// configShowValue is one resolved key, with its source: default, project,
// template <name> or repo.
type configShowValue struct {
	Path   string `json:"path"`
	Value  any    `json:"value"`
	Source string `json:"source"`
}

func newConfigShowCmd() *cobra.Command {
	var (
		workflow string
		asJSON   bool
		o        layerOptions
	)
	cmd := &cobra.Command{
		Use:   "show",
		Short: "Print the checkout's fugaro.yaml resolved over the repo settings, with where each value comes from",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, rf, err := loadCheckoutResolved(cmd.Context(), "", nil, o)
			if err != nil {
				return err
			}
			values, err := showValues(rf.Cfg, rf.Res, workflow)
			if err != nil {
				return userErr("%v", err)
			}
			doc := configShowDoc{ConfigSHA256: rf.Res.ConfigSHA256, Values: values, LayerUnknown: rf.Layer.Unknown}
			if l := rf.Layer.Layer; l != nil {
				doc.ProjectLayer = &validateLayer{Where: rf.Layer.Where, Generation: rf.Layer.Generation, SHA256: l.SHA256}
				if !rf.Layer.CheckedAt.IsZero() {
					checked := rf.Layer.CheckedAt
					doc.CheckedAt = &checked
				}
			}
			if rf.Layer.Note != "" {
				doc.Notes = append(doc.Notes, rf.Layer.Note)
			}
			return printConfigShow(cmd.OutOrStdout(), doc, rf.Layer.CheckedAt, asJSON)
		},
	}
	cmd.Flags().StringVar(&workflow, "workflow", "", "show only this workflow's keys besides the top-level ones")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print machine-readable output")
	cmd.Flags().StringVar(&o.File, "project-layer", "", "resolve against this repo settings file instead of the published one")
	cmd.Flags().BoolVar(&o.Offline, "offline", false, "never read the runs bucket: resolve against the cached repo settings, if any")
	return cmd
}

// showValues flattens cfg into its keys, each with its value and source,
// sorted by path; workflow, when set, keeps only that workflow's keys
// besides the top-level ones. A list is one key.
func showValues(cfg *config.Config, res *config.Resolution, workflow string) ([]configShowValue, error) {
	if workflow != "" {
		if _, ok := cfg.Workflows[workflow]; !ok {
			return nil, fmt.Errorf("fugaro.yaml has no workflow %q", workflow)
		}
	}
	// The craft skill lists are put back where a person looks for them (F13):
	// R1's decode lifts them out of the crafts into Agent.CraftSkills, whose
	// yaml tag is "-", so the resolution would otherwise show no list at all.
	// The copy keeps the shared config untouched, and a config with no list
	// marshals byte for byte as it did.
	rendered := *cfg
	rendered.Agent.Crafts = cfg.Agent.Crafts.WithSkills(cfg.Agent.CraftSkills)
	data, err := yaml.Marshal(&rendered)
	if err != nil {
		return nil, err
	}
	var tree map[string]any
	if err := yaml.Unmarshal(data, &tree); err != nil {
		return nil, err
	}
	var out []configShowValue
	var walk func(path string, v any)
	walk = func(path string, v any) {
		if m, ok := v.(map[string]any); ok && len(m) > 0 {
			for k, e := range m {
				walk(strings.TrimPrefix(path+"."+k, "."), e)
			}
			return
		}
		if parts := strings.SplitN(path, ".", 3); workflow != "" && len(parts) >= 2 && parts[0] == "workflows" && parts[1] != workflow {
			return
		}
		out = append(out, configShowValue{Path: path, Value: v, Source: res.SourceOf(path)})
	}
	walk("", tree)
	// project, gcp_project, template and every workflow's template are
	// yaml:"...,omitempty" (config.go): the merge round-trip above leaves
	// them out of tree entirely when they resolve to "", the same way the
	// file itself would, so walk never visits their path. config show's
	// whole purpose is to say where a value came from even when that
	// value is empty (the hook a script uses to check a repository
	// resolves as intended, above) — a path missing here would read as
	// "doesn't exist" rather than "resolves to the default", so each one
	// not already present gets a row naming its real source.
	have := make(map[string]bool, len(out))
	for _, v := range out {
		have[v.Path] = true
	}
	ensure := func(path string) {
		if !have[path] {
			out = append(out, configShowValue{Path: path, Value: "", Source: res.SourceOf(path)})
		}
	}
	ensure("project")
	ensure("gcp_project")
	ensure("template")
	for name := range cfg.Workflows {
		if workflow == "" || name == workflow {
			ensure("workflows." + name + ".template")
		}
	}
	slices.SortFunc(out, func(a, b configShowValue) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

func printConfigShow(w io.Writer, doc configShowDoc, checked time.Time, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	if l := doc.ProjectLayer; l != nil {
		parts := []string{pluginwire.Printable(l.Where)}
		// Generation 0 and a zero checked time both mean "not from a
		// numbered bucket read" (--project-layer FILE, or a pinned
		// o.Data): printing them regardless would say "generation 0" for
		// a file that has none, and compute an age against time.Time's
		// zero value — "2562047h47m16.854775807s ago" — for a time that
		// was never read.
		if l.Generation != 0 {
			parts = append(parts, fmt.Sprintf("generation %d", l.Generation))
		}
		parts = append(parts, fmt.Sprintf("sha256 %s", l.SHA256))
		if !checked.IsZero() {
			parts = append(parts, fmt.Sprintf("read %s ago", time.Since(checked).Round(time.Second)))
		}
		fmt.Fprintf(w, "repo settings: %s\n", strings.Join(parts, ", "))
	} else {
		fmt.Fprintln(w, "repo settings: none applies")
	}
	for _, n := range doc.Notes {
		fmt.Fprintln(w, "note: "+pluginwire.Printable(n))
	}
	fmt.Fprintf(w, "resolved sha256: %s\n\n", doc.ConfigSHA256)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "KEY\tVALUE\tSOURCE")
	for _, v := range doc.Values {
		val, _ := json.Marshal(v.Value)
		fmt.Fprintf(tw, "%s\t%s\t%s\n", v.Path, pluginwire.Printable(string(val)), v.Source)
	}
	return tw.Flush()
}

// configLayerAnchor is what fugaro config repos anchors its read on: the
// working directory's own fugaro.yaml when it sits inside a checkout, else
// the project: and gcp_project: of the selected project config. The layer
// hangs off the installation, not off a working tree, so a machine that
// holds no checkout still learns which layer its project published;
// inCheckout says which of the two answered, for the messages.
func configLayerAnchor(ctx context.Context) (data []byte, inCheckout bool, err error) {
	root, err := gitRead(ctx, ".", "rev-parse", "--show-toplevel")
	if err == nil {
		data, err := requireFugaroYAML(filepath.Join(root, "fugaro.yaml"))
		if err != nil {
			return nil, true, userErr("%v", err)
		}
		return data, true, nil
	}
	lc, err := selectedProjectConfigErr(ctx)
	if err != nil {
		return nil, false, userErr("%v", err)
	}
	if lc == nil || lc.Name == "" || lc.GCPProject == "" {
		return nil, false, userErr("not inside a git checkout, and no project config is selected: run this from the repository's checkout, or set $FUGARO_PROJECT or $FUGARO_CONFIG to the installation whose published layer you want (fugaro config list names them)")
	}
	anchor, err := anchorOfProject(lc)
	if err != nil {
		return nil, false, err
	}
	return anchor, false, nil
}

// configLayerDoc is fugaro config repos --json's shape, pinned so a script
// can rely on its exact keys rather than an ad-hoc map.
type configLayerDoc struct {
	Where      string `json:"where"`
	Generation int64  `json:"generation"`
	SHA256     string `json:"sha256"`
	YAML       string `json:"yaml"`
}

func newConfigReposCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "repos",
		Short: "Print the repo settings published for this checkout's project",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			data, inCheckout, err := configLayerAnchor(cmd.Context())
			if err != nil {
				return err
			}
			fl, err := findLayer(cmd.Context(), getenvOS, data, selectedProjectConfig(cmd.Context()), layerOptions{}, time.Now())
			if err != nil {
				return err
			}
			l := fl.Layer
			if l == nil {
				subject, needs := "this checkout", "its fugaro.yaml needs gcp_project:"
				if !inCheckout {
					subject, needs = "this project", "the project config needs gcp_project:"
				}
				msg := fmt.Sprintf("no repo settings applies to %s (%s, and the project must publish one with fugaro config publish)", subject, needs)
				if fl.Note != "" {
					msg += "; " + fl.Note
				}
				return userErr("%s", msg)
			}
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(configLayerDoc{Where: fl.Where, Generation: fl.Generation, SHA256: l.SHA256, YAML: string(l.Raw)})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "# %s, generation %d, sha256 %s\n%s", pluginwire.Printable(fl.Where), fl.Generation, l.SHA256, printableLines(string(l.Raw)))
			// The one local repo settings file beside it (D830), and whether it is the
			// object just printed: the same comparison, and the same word, the
			// owner's doctor and `fugaro rigor show` make. The record that tells
			// the two causes of `unpublished` apart (D854) is read here too, so
			// this door and those two never disagree about why.
			st := localLayerState(selectedProjectConfig(cmd.Context()), l.Project, l, fl.Generation)
			if st.Path == "" {
				return nil
			}
			if st.Unreadable != "" {
				// The file is there but not one this CLI reads (a symlink, an
				// oversized one), so "does not exist" and its seed remedy would
				// both be false — and `fugaro update` would refuse the file
				// rather than replace it.
				fmt.Fprintf(cmd.OutOrStdout(), "local repo settings file: %s (not read: %s)\n", pluginwire.Printable(st.Path), pluginwire.Printable(st.Unreadable))
				return nil
			}
			if !st.Exists {
				// A published layer with no local file is a state with a
				// remedy, and this door is where the owner reads the state:
				// without the sentence they would have to know that
				// `fugaro update` is what writes one (D831). With nothing
				// published there is nothing to seed it from, and the line
				// stays the plain statement it was.
				if st.Published {
					fmt.Fprintf(cmd.OutOrStdout(), "local repo settings file: %s (does not exist; run %s, which seeds it from the published repo settings)\n", pluginwire.Printable(st.Path), selfCommand()+" update")
					return nil
				}
				fmt.Fprintf(cmd.OutOrStdout(), "local repo settings file: %s (does not exist)\n", pluginwire.Printable(st.Path))
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "local repo settings file: %s, sha256 %s\n", pluginwire.Printable(st.Path), st.SHA256)
			if t := st.unpublishedText(); t != "" {
				// The sentence is this CLI's own words plus a path and two
				// short sha256s: the bound is wide enough for all of them,
				// because a remedy cut off at 200 runes is no remedy, and it
				// still bounds a path a hostile config home could stretch.
				fmt.Fprintln(cmd.OutOrStdout(), pluginwire.PrintableN(t, 512))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print machine-readable output")
	return cmd
}
