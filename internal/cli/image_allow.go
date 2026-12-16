package cli

import (
	"context"
	"fmt"
	"os"
	"slices"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// `fugaro image allow` is the leak-scan allowance list's own command (issue
// #5146): the project setting that excuses a finding the scan raises on a path
// a dependency ships as public sample material (a placeholder password in a
// maven settings.xml, say). The list is a member of the image catalog — it is
// published with it, as the top-level image_scan_allow key a build and the
// nightly rebuild both read — so it is written here, in this machine's project
// config, beside `fugaro image add` and `fugaro image map set`, and `fugaro
// update` publishes it.
//
// It can only EXCUSE: an allowance names one scan rule and one path, and both
// must match a finding for it to apply. There is no rule switch here and no
// pattern that covers every path — those are refused where they are written
// (config.ScanAllowance). The write is a person's: it widens what the scan lets
// through, so it is the owner's own terminal's act and not a coding agent's
// (AgentSessionRefusal), the fence the other security-path writes keep.

func newImageAllowCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "allow",
		Short: "Excuse a known leak-scan false positive (the project's image_scan_allow)",
	}
	cmd.AddCommand(newImageAllowAddCmd(), newImageAllowRmCmd(), newImageAllowLsCmd())
	return cmd
}

func newImageAllowAddCmd() *cobra.Command {
	var (
		o               cloudOptions
		entry, describe string
	)
	cmd := &cobra.Command{
		Use:   "add <rule> <path>",
		Short: "Excuse a scan rule's finding at a path, in this machine's project config",
		Long: "Excuse a finding the image leak scan raises at a path, in this machine's\n" +
			"project config: the copy fugaro update publishes to the project's policy\n" +
			"node (image_scan_allow). The allowance names one scan rule — a Trivy\n" +
			"built-in such as gcp-service-account or private-key, or one of Fugaro's\n" +
			"own such as fugaro-netrc — and one path, a regular expression over the\n" +
			"finding's path in the image. It applies only when both match, so it\n" +
			"excuses one rule's finding at one place and never turns a rule off.\n\n" +
			"Use it for a known false positive a dependency ships in its own source,\n" +
			"such as a placeholder password in a maven settings.xml, and not to hide a\n" +
			"real secret. A path that covers every path ('*', '**', '.*') is refused,\n" +
			"as is an empty one.\n\n" +
			"--entry limits the allowance to one catalog entry; without it the\n" +
			"allowance covers every entry of the project. --description is for a person\n" +
			"reading the catalog.\n\n" +
			"The write is your own terminal's and not a coding agent's: it widens what\n" +
			"the scan lets through. fugaro update publishes it, and the entry's next\n" +
			"build — manual or the nightly rebuild — scans with it.",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runImageAllowAdd(cmd, o, args[0], args[1], entry, describe)
		},
	}
	cmd.Flags().StringVar(&entry, "entry", "", "limit the allowance to this catalog entry (default: every entry)")
	cmd.Flags().StringVar(&describe, "description", "", "why the finding is excused, for a person reading the catalog")
	addCloudFlags(cmd, &o)
	return cmd
}

func newImageAllowRmCmd() *cobra.Command {
	var (
		o     cloudOptions
		entry string
	)
	cmd := &cobra.Command{
		Use:   "rm <rule> <path>",
		Short: "Remove a leak-scan allowance from this machine's project config",
		Long: "Remove an allowance from this machine's project config, naming the rule and\n" +
			"the path it was written with (--entry too, for one that named an entry).\n" +
			"fugaro image allow ls lists the allowances the project has. The removal\n" +
			"takes effect at the entry's next build, once this machine's copy is\n" +
			"published: a finding the allowance was hiding then refuses the build again.\n\n" +
			"The write is your own terminal's and not a coding agent's, as the add is.",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runImageAllowRm(cmd, o, args[0], args[1], entry)
		},
	}
	cmd.Flags().StringVar(&entry, "entry", "", "the catalog entry the allowance named (default: one that covered every entry)")
	addCloudFlags(cmd, &o)
	return cmd
}

func newImageAllowLsCmd() *cobra.Command {
	var o cloudOptions
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List the project's leak-scan allowances (image_scan_allow)",
		Long: "List the allowances the project has for its image leak scan: this machine's\n" +
			"project config when it states a catalog, the project's published policy\n" +
			"node otherwise (the catalog's keep rule). Each row is one rule excused at\n" +
			"one path, with the entry it is limited to (a dash for one that covers\n" +
			"every entry) and the description a person wrote.\n\n" +
			"This is a read and prints the effective list; a coding agent's session may\n" +
			"run it.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runImageAllowLs(cmd, o) },
	}
	addCloudFlags(cmd, &o)
	return cmd
}

// scanAllowRefusal is the fence every write of the allowance list keeps: the
// list widens what the leak scan lets through, so it is the owner's own
// terminal's act and not a coding agent's — the same fence the other
// security-path writes keep (AgentSessionRefusal).
func scanAllowRefusal(what string) error {
	return AgentSessionRefusal(os.Getenv, "nothing was written: "+what+" widens what the image leak scan lets through, so it is your own terminal's act and not an agent's")
}

func runImageAllowAdd(cmd *cobra.Command, o cloudOptions, rule, pattern, entry, describe string) error {
	ctx := cmd.Context()
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return err
	}
	if err := scanAllowRefusal("allowing a leak-scan finding"); err != nil {
		return err
	}
	path, onDisk, old, err := catalogConfig(ctx, o)
	if err != nil {
		return err
	}
	// The allowance is published with the catalog and read by every build of
	// the project, so it is the project admin's to write (F19).
	if err := accessGateProject(ctx, onDisk, nil, "nothing was written", "allowing a leak-scan finding"); err != nil {
		return err
	}
	a := config.ScanAllowance{Rule: rule, Path: pattern, Entry: entry, Description: describe}
	// The allowance is held to the rule the catalog's own list is before it is
	// added: a pattern that covers every path, an empty one, a rule that names
	// none — each is refused here with the fix, at the write rather than at a
	// build.
	if ps := config.ValidateScanAllow("scan_allow", []config.ScanAllowance{a}); len(ps) > 0 {
		return userErr("the scan allowance: %s: %s", ps[0].Path, ps[0].Message)
	}
	cat, err := scanAllowCatalog(ctx, onDisk)
	if err != nil {
		return err
	}
	if len(cat.Entries) == 0 {
		return userErr("this project has no image catalog, and a scan allowance is published with it: fugaro image add writes the catalog first")
	}
	if slices.ContainsFunc(cat.ScanAllow, func(x config.ScanAllowance) bool {
		return x.Rule == a.Rule && x.Path == a.Path && x.Entry == a.Entry
	}) {
		return userErr("the scan allowance %s at %s is already written: fugaro image allow ls lists the project's allowances",
			pluginwire.Printable(a.Rule), pluginwire.Printable(a.Path))
	}
	cat.ScanAllow = append(cat.ScanAllow, a)
	if problems := config.ValidateCatalog("image_catalog", cat); len(problems) > 0 {
		return userErr("the image catalog: %s: %s", problems[0].Path, problems[0].Message)
	}
	next := *onDisk
	next.ImageCatalog = &cat
	if onDisk.ImageCatalog == nil {
		fmt.Fprintln(cmd.ErrOrStderr(), "note: this config names no catalog, so the project's catalog is carried in with this allowance: it states the whole catalog from here on")
	}
	if err := userSave(cmd.OutOrStdout(), path, old, &next); err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "the leak scan excuses %s at %s: the allowance is in this machine's project config, and fugaro update publishes it (image_scan_allow)\n",
		pluginwire.Printable(a.Rule), pluginwire.Printable(a.Path))
	return nil
}

func runImageAllowRm(cmd *cobra.Command, o cloudOptions, rule, pattern, entry string) error {
	ctx := cmd.Context()
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return err
	}
	if err := scanAllowRefusal("removing a leak-scan allowance"); err != nil {
		return err
	}
	path, onDisk, old, err := catalogConfig(ctx, o)
	if err != nil {
		return err
	}
	if err := accessGateProject(ctx, onDisk, nil, "nothing was removed", "removing a leak-scan allowance"); err != nil {
		return err
	}
	cat, err := scanAllowCatalog(ctx, onDisk)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(cat.ScanAllow, func(x config.ScanAllowance) bool {
		return x.Rule == rule && x.Path == pattern && x.Entry == entry
	})
	if i < 0 {
		return userErr("this project has no scan allowance for %s at %s: fugaro image allow ls lists the allowances it has",
			pluginwire.Printable(rule), pluginwire.Printable(pattern))
	}
	cat.ScanAllow = slices.Delete(cat.ScanAllow, i, i+1)
	next := *onDisk
	next.ImageCatalog = &cat
	if onDisk.ImageCatalog == nil {
		fmt.Fprintln(cmd.ErrOrStderr(), "note: this config names no catalog, so the project's catalog is carried in without this allowance: it states the whole catalog from here on")
	}
	if err := userSave(cmd.OutOrStdout(), path, old, &next); err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "the leak scan no longer excuses %s at %s: fugaro update publishes the removal (image_scan_allow)\n",
		pluginwire.Printable(rule), pluginwire.Printable(pattern))
	return nil
}

func runImageAllowLs(cmd *cobra.Command, o cloudOptions) error {
	ctx := cmd.Context()
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return err
	}
	_, onDisk, _, err := catalogConfig(ctx, o)
	if err != nil {
		return err
	}
	cat, catErr := effectiveCatalog(ctx, &cloudEnv{lc: onDisk})
	if catErr != nil {
		return remote(policyReadErr(catErr))
	}
	if cat == nil || len(cat.ScanAllow) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), "this project has no image leak-scan allowances")
		return nil
	}
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "RULE\tPATH\tENTRY\tDESCRIPTION")
	for _, a := range cat.ScanAllow {
		entry := a.Entry
		if entry == "" {
			entry = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", a.Rule, a.Path, entry, a.Description)
	}
	return w.Flush()
}

// scanAllowCatalog is the catalog an allowance write starts from: the file's
// own when it states one, the project's published one otherwise. An allowance
// added on a machine with no catalog of its own is added to the project's
// entries rather than replacing them with a file that holds none — the file
// states the whole catalog once it states any (the keep rule, D1140).
//
// The node's entries cannot carry their services (the image_catalog block
// decodes strictly, F20) or their egress (F6): they travel as the top-level
// image_services and image_egress keys, so they are read back from there and
// the carried catalog states them the way a file is read. A node this machine
// cannot read is an error and never read as an empty catalog, because failing
// open here would drop the project's entries.
func scanAllowCatalog(ctx context.Context, lc *localcfg.Config) (config.Catalog, error) {
	if lc.ImageCatalog != nil {
		cat := *lc.ImageCatalog
		cat.Entries = slices.Clone(cat.Entries)
		cat.ScanAllow = slices.Clone(cat.ScanAllow)
		return cat, nil
	}
	node, _, err := projectPolicyRead(ctx, lc)
	if err != nil {
		return config.Catalog{}, remote(policyReadErr(err))
	}
	if node == nil || node.ImageCatalog == nil {
		return config.Catalog{}, nil
	}
	// The node's downloads were dropped for a wrong shape: a seed would publish
	// over them, so it refuses.
	if len(node.Warnings) > 0 {
		return config.Catalog{}, userErr("the published downloads of the image catalog cannot be read: nothing was written")
	}
	cat := *node.ImageCatalog
	cat.Entries = slices.Clone(cat.Entries)
	for i, e := range cat.Entries {
		cat.Entries[i].Services = node.ServicesFor(e.Name)
		cat.Entries[i].Egress = node.EgressFor(e.Name)
		cat.Entries[i].Downloads = node.DownloadsFor(e.Name)
	}
	cat.ScanAllow = slices.Clone(node.ImageScanAllow)
	return cat, nil
}
