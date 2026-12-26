package cli

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/engine"
)

const enginesListDocVersion = 1

func newEnginesCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "engines",
		Short: "Show and edit the project's engines: named lineups of craft models a run is started with",
	}
	cmd.AddCommand(newEnginesListCmd(), newEnginesSetCmd(), newEnginesRmCmd(), newEnginesUseCmd())
	return cmd
}

type enginesListOptions struct {
	cloud cloudOptions
	json  bool
}

func newEnginesListCmd() *cobra.Command {
	var o enginesListOptions
	cmd := &cobra.Command{
		Use:   "list",
		Short: "Show the published engines, the default and area picks, and the engine this checkout's repository runs",
		Long: `Show the engines the project published: each one's name, the engine it extends
and each craft's model after inheritance, then the default, the repository
entries and the areas in the order the first match wins, then the engine a run
of this checkout's repository starts from and the rank that chose it.

It reads the published policy node, the only place a run reads engines from,
and asks nothing.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runEnginesList(cmd, &o) },
	}
	cmd.Flags().BoolVar(&o.json, "json", false, "print the versioned document")
	addCloudFlags(cmd, &o.cloud)
	return cmd
}

type enginesListDoc struct {
	Version int                 `json:"version"`
	Engines []enginesListRow    `json:"engines"`
	Default string              `json:"default,omitempty"`
	Repos   map[string]string   `json:"repos,omitempty"`
	Areas   []config.EngineArea `json:"areas,omitempty"`
	// Repo is the checkout's repository, absent outside a checkout.
	Repo      string                `json:"repo,omitempty"`
	Effective *enginesListEffective `json:"effective,omitempty"`
}

type enginesListRow struct {
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Extends     string            `json:"extends,omitempty"`
	Crafts      map[string]string `json:"crafts"`
	// CraftModels is the list of each craft that has one; Crafts holds its first.
	CraftModels map[string][]string `json:"craft_models,omitempty"`
	Strength    *int                `json:"strength,omitempty"`
}

type enginesListEffective struct {
	Name string `json:"name"`
	From string `json:"from"`
	Area string `json:"area,omitempty"`
}

func runEnginesList(cmd *cobra.Command, o *enginesListOptions) error {
	ctx := cmd.Context()
	env, err := openCloud(ctx, o.cloud)
	if err != nil {
		return err
	}
	defer env.Close()
	node, err := publishedNode(ctx, env)
	if err != nil {
		return remote(err)
	}
	repo, _ := checkoutRepoOrEmpty(ctx)
	doc := enginesListDoc{Version: enginesListDocVersion, Engines: []enginesListRow{}, Repo: repo}
	cfg := engine.Config{Catalog: engineNodeCatalog(node, node != nil)}
	if node != nil && node.Engine != nil {
		doc.Default, doc.Repos, doc.Areas = node.Engine.Default, node.Engine.Repos, node.Engine.Areas
		cfg.Project, cfg.ProjectRepos, cfg.ProjectAreas = doc.Default, doc.Repos, doc.Areas
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Catalog)) {
		_, lineup := engine.Resolve(cfg, engine.Request{Engine: name})
		row := enginesListRow{Name: name, Description: cfg.Catalog[name].Description, Extends: cfg.Catalog[name].Extends, Crafts: map[string]string{}, Strength: cfg.Catalog[name].Strength}
		for _, c := range config.CraftNames {
			if m := lineup.Of(c).Model; m != "" {
				row.Crafts[c] = m
			}
			if ids := lineup.Of(c).Models.IDs(); len(ids) > 0 {
				if row.CraftModels == nil {
					row.CraftModels = map[string][]string{}
				}
				row.CraftModels[c] = ids
			}
		}
		doc.Engines = append(doc.Engines, row)
	}
	if repo != "" {
		if res, _ := engine.Resolve(cfg, engine.Request{Repo: repo}); res.Name != "" {
			doc.Effective = &enginesListEffective{Name: res.Name, From: string(res.From), Area: res.Area}
		}
	}
	if o.json {
		return writeJSON(cmd.OutOrStdout(), doc)
	}
	writeEnginesList(cmd, doc)
	return nil
}

func writeEnginesList(cmd *cobra.Command, doc enginesListDoc) {
	w := cmd.OutOrStdout()
	if len(doc.Engines) == 0 {
		fmt.Fprintln(w, "no engines are defined: add one with `fugaro engines set`")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ENGINE\tSTRENGTH\tEXTENDS\tCRAFTS")
	for _, r := range doc.Engines {
		var crafts []string
		for _, c := range config.CraftNames {
			if m, ok := r.Crafts[c]; ok {
				crafts = append(crafts, c+"="+craftModelText(m, r.CraftModels[c]))
			}
		}
		ext := r.Extends
		if ext == "" {
			ext = "—"
		}
		strength := "—"
		if r.Strength != nil {
			strength = strconv.Itoa(*r.Strength)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", cellOneLine(r.Name), strength, cellOneLine(ext), cellOneLine(strings.Join(crafts, " ")))
	}
	_ = tw.Flush()
	fmt.Fprintln(w)
	def := doc.Default
	if def == "" {
		def = "none"
	}
	fmt.Fprintf(w, "default: %s\n", oneLine(def))
	for _, repo := range slices.Sorted(maps.Keys(doc.Repos)) {
		fmt.Fprintf(w, "repo %s: %s\n", oneLine(repo), oneLine(doc.Repos[repo]))
	}
	for _, a := range doc.Areas {
		fmt.Fprintf(w, "area %s: %s\n", oneLine(a.Name), oneLine(a.Engine))
	}
	switch {
	case doc.Repo == "":
		fmt.Fprintln(w, "effective: no repository in this directory")
	case doc.Effective == nil:
		fmt.Fprintf(w, "effective for %s: none\n", oneLine(doc.Repo))
	default:
		from := doc.Effective.From
		if doc.Effective.Area != "" {
			from += " " + doc.Effective.Area
		}
		fmt.Fprintf(w, "effective for %s: %s (%s)\n", oneLine(doc.Repo), oneLine(doc.Effective.Name), oneLine(from))
	}
}
