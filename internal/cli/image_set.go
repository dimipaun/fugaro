package cli

import (
	"fmt"
	"os"
	"slices"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

const imageSetDoor = "image set"

func newImageSetCmd() *cobra.Command {
	var (
		o              cloudOptions
		downloads      []string
		noDownloads    bool
		dryRun, asJSON bool
		noApply        *bool
	)
	cmd := &cobra.Command{
		Use:   "set <name>",
		Short: "Replace an image catalog entry's downloads",
		Long: "Replace the external files an existing catalog entry's Dockerfile reads, in\n" +
			"this machine's project config, and make the change live as fugaro image add\n" +
			"does: the image is rebuilt and the catalog published. --download\n" +
			"<url>=<sha256|sha512>:<hex> (repeatable) is the whole new list;\n" +
			"--no-downloads empties it. --no-apply saves the change and leaves those\n" +
			"steps to fugaro apply; --dry-run prints the plan and writes nothing.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runImageSet(cmd, o, args[0], downloads, noDownloads, *noApply, dryRun, asJSON)
		},
	}
	f := cmd.Flags()
	f.StringArrayVar(&downloads, "download", nil, "an external file the Dockerfile reads, as <url>=<sha256|sha512>:<hex>; repeatable")
	f.BoolVar(&noDownloads, "no-downloads", false, "empty the entry's list of downloads")
	f.BoolVar(&dryRun, "dry-run", false, "print what the change would do and write nothing")
	f.BoolVar(&asJSON, "json", false, "print the dry run's document (with --dry-run)")
	noApply = addNoApplyFlag(cmd)
	addCloudFlags(cmd, &o)
	return cmd
}

func runImageSet(cmd *cobra.Command, o cloudOptions, name string, downloads []string, noDownloads, noApply, dryRun, asJSON bool) error {
	ctx := cmd.Context()
	if err := imageAddDryRunFlags(dryRun, asJSON); err != nil {
		return err
	}
	if noDownloads == (len(downloads) > 0) {
		return userErr("pass --download <url>=<sha256|sha512>:<hex> (repeatable) or --no-downloads, one of the two")
	}
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return err
	}
	pins, err := parseDownloads(downloads)
	if err != nil {
		return err
	}
	path, onDisk, old, err := catalogConfig(ctx, o)
	if err != nil {
		return err
	}
	if err := accessGateProject(ctx, onDisk, nil, "nothing was written", "changing an image catalog entry"); err != nil {
		return err
	}
	// A file that names no catalog starts from the published one, so the entry
	// is changed in the project's catalog and not in a file that holds only it.
	cat, err := scanAllowCatalog(ctx, onDisk)
	if err != nil {
		return err
	}
	if onDisk.ImageCatalog == nil && !dryRun {
		fmt.Fprintln(cmd.ErrOrStderr(), "note: this config names no catalog, so the project's catalog is carried in with this change: it states the whole catalog from here on")
	}
	seeded := *onDisk
	seeded.ImageCatalog = &cat
	var e config.Entry
	next, err := catalogWith(&seeded, func(c *config.Catalog) error {
		i := slices.IndexFunc(c.Entries, func(x config.Entry) bool { return x.Name == name })
		if i < 0 {
			return userErr("this project's image catalog has no entry named %s: fugaro image ls lists the entries it has", pluginwire.Printable(name))
		}
		c.Entries[i].Downloads = pins
		e = c.Entries[i]
		return nil
	})
	if err != nil {
		return err
	}
	if dryRun {
		plan, err := imageAddPlanDocument(e, onDisk.Name, noApply)
		if err != nil {
			return err
		}
		plan.Command = imageSetDoor
		return writeImageAddPlanDoc(cmd.OutOrStdout(), plan, asJSON)
	}
	if err := userSave(cmd.OutOrStdout(), path, old, next); err != nil {
		return err
	}
	// What userSave just wrote.
	wrote, err := next.Marshal()
	if err != nil {
		return err
	}
	if err := chainApply(ctx, cmd, onDisk, localcfg.Selection{Path: path}, imageSetDoor,
		[]apply.Change{{Kind: apply.Resource, Key: apply.ResourceImage}}, old, wrote, noApply); err != nil {
		return err
	}
	if noApply {
		return nil
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Image %s updated and now available to your jobs.\n", pluginwire.Printable(name))
	return nil
}
