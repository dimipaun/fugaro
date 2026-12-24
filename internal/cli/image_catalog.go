package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/catalog"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// catalogEntryRow is one entry of `fugaro image ls` (D1143): the name, the
// tags a repository's needs: is matched against, whether it is the entry a
// job that names nothing runs, what it is built from, and the digest the last
// build of it recorded ("" when nothing built it yet).
type catalogEntryRow struct {
	Name    string   `json:"name"`
	Tags    []string `json:"tags,omitempty"`
	Default bool     `json:"default,omitempty"`
	Source  string   `json:"source"`
	// Description is the operator's own, or catalogDescription's label.
	Description string `json:"description,omitempty"`
	Digest      string `json:"digest,omitempty"`
	// SourceCommit and ContextCommit are the commits the last build read; both
	// are left out for an entry nothing built, and by `image survey`.
	SourceCommit  string               `json:"source_commit,omitempty"`
	ContextCommit string               `json:"context_commit,omitempty"`
	Downloads     []catalogDownloadRow `json:"downloads,omitempty"`
}

// catalogDownloadRow is one download of an entry: its pin and whether a copy
// of it exists in the mirror (not that it is verified; builds verify it, R7).
type catalogDownloadRow struct {
	URL      string `json:"url"`
	SHA256   string `json:"sha256,omitempty"`
	SHA512   string `json:"sha512,omitempty"`
	Mirrored bool   `json:"mirrored"`
}

// catalogLsOut is fugaro image ls --json.
type catalogLsOut struct {
	Project string            `json:"project"`
	Entries []catalogEntryRow `json:"entries"`
}

func newImageLsCmd() *cobra.Command {
	var (
		o      cloudOptions
		shared bool
		asJSON bool
	)
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List the project's image catalog entries, or the shared-image lock's with --shared",
		Long: "List what this project's image catalog names: each entry's name, the tags it\n" +
			"provides, which one is the default, what it is built from and the digest the\n" +
			"last build of it recorded.\n\n" +
			"The catalog is the project's; the installation's shared images are a different\n" +
			"inventory, and --shared prints those instead: each image's key, reference and\n" +
			"digest, and the repositories and jobs on it. The two are one command with a\n" +
			"flag, never two ls commands, so there is no question of which one to run.\n\n" +
			"A project with no catalog of its own lists nothing: fugaro image add writes\n" +
			"an entry and makes it live — its image is built, the repository it is read\n" +
			"out of is redeployed and the catalog is published to the project's policy\n" +
			"node (image_catalog), which is what a job reads.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runImageLs(cmd, o, shared, asJSON) },
	}
	cmd.Flags().BoolVar(&shared, "shared", false, "list the installation's shared images instead of the catalog")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print machine-readable output")
	addCloudFlags(cmd, &o)
	return cmd
}

// runImageLs lists the catalog or the lock.
func runImageLs(cmd *cobra.Command, o cloudOptions, shared, asJSON bool) error {
	ctx := cmd.Context()
	env, err := openCloud(ctx, o)
	if err != nil {
		return err
	}
	defer env.Close()
	records, err := env.recordBucket(ctx)
	if err != nil {
		return remote(err)
	}
	if shared {
		return runImageLsShared(cmd, env, records, asJSON)
	}
	return runImageLsCatalog(cmd, env, records, asJSON)
}

func runImageLsCatalog(cmd *cobra.Command, env *cloudEnv, records *blobx.Bucket, asJSON bool) error {
	ctx := cmd.Context()
	// A node this machine cannot read is not a refusal for a listing: it shows
	// the catalog this machine's configuration holds, which is what it would
	// publish.
	cat, _ := effectiveCatalog(ctx, env)
	out := catalogLsOut{Project: env.lc.Name, Entries: []catalogEntryRow{}}
	if cat != nil {
		for _, e := range cat.Entries {
			digest, source, context := catalogEntryDigest(ctx, env, records, e.Name)
			out.Entries = append(out.Entries, catalogEntryRow{
				Name: e.Name, Tags: e.Tags, Default: e.Default,
				Source: catalogSourceLine(e.Source), Description: catalogDescription(env.lc, *cat, e),
				Digest: digest, SourceCommit: source, ContextCommit: context,
				Downloads: catalogDownloadRows(ctx, env, e.Downloads),
			})
		}
	}
	w := cmd.OutOrStdout()
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	if len(out.Entries) == 0 {
		fmt.Fprintln(w, "this project's image catalog is empty: fugaro image add <name> --tags <tags> --dockerfile <owner/name:path> adds an entry and makes it live, building its image and publishing the catalog")
		return nil
	}
	for _, r := range out.Entries {
		line := fmt.Sprintf("%s  %s  [%s]  %s",
			oneLine(r.Name), catalogDefaultWord(r.Default), oneLine(strings.Join(r.Tags, " ")), oneLine(r.Source))
		if r.Digest != "" {
			line += "  " + oneLine(r.Digest)
			if r.SourceCommit != "" {
				line += "  " + oneLine(r.SourceCommit[:min(7, len(r.SourceCommit))])
			}
		} else if !strings.HasPrefix(r.Source, "image ") { // a prebuilt image has no build to wait for
			line += "  (not built yet)"
		}
		if n := len(r.Downloads); n > 0 {
			m := 0
			for _, d := range r.Downloads {
				if d.Mirrored {
					m++
				}
			}
			line += fmt.Sprintf("  %d downloads, %d mirrored", n, m)
		}
		if r.Description != "" {
			line += "  " + oneLine(r.Description)
		}
		fmt.Fprintln(w, line)
	}
	return nil
}

// catalogDownloadRows is an entry's downloads with one stat of each copy; a
// mirror this machine cannot read is a copy not found, never an error.
func catalogDownloadRows(ctx context.Context, env *cloudEnv, ds []config.Download) []catalogDownloadRow {
	var rows []catalogDownloadRow
	for _, d := range ds {
		ok, err := env.bucket.Exists(ctx, d.Key())
		rows = append(rows, catalogDownloadRow{URL: d.URL, SHA256: d.SHA256, SHA512: d.SHA512, Mirrored: err == nil && ok})
	}
	return rows
}

// catalogDescription is e's description, or, for the stock Fugaro base that
// fugaro update writes as an entry, a label so it does not read as an image of
// the project's own.
func catalogDescription(lc *localcfg.Config, cat config.Catalog, e config.Entry) string {
	if e.Description != "" || e.Source.Kind != config.SourceImage {
		return e.Description
	}
	host, err := infra.RegistryHost(lc)
	if err != nil || !isManaged(e.Source.Image, host, config.BaseKind, baseOwner(lc)) {
		return ""
	}
	if len(cat.Entries) == 1 {
		return "Fugaro base (no project image yet)"
	}
	return "Fugaro base"
}

// catalogDefaultWord marks the entry a job that names nothing runs (D1146) in
// a listing, padded so the column holds whether or not an entry carries it.
func catalogDefaultWord(def bool) string {
	if def {
		return "default  "
	}
	return "         "
}

// catalogSourceLine is an entry's source as a person reads it in a listing.
func catalogSourceLine(s config.Source) string {
	switch s.Kind {
	case config.SourceDockerfile:
		at := s.Repo + ":" + s.Path
		if s.Branch != "" {
			at += "@" + s.Branch
		}
		return "dockerfile " + at
	case config.SourceInline:
		return "inline"
	case config.SourceImage:
		return "image " + s.Image
	}
	return string(s.Kind)
}

// effectiveCatalog is the catalog the project has: this machine's project
// config when it states one, the published node's otherwise (localcfg's keep
// rule, D1140), with the published node's read error. A node this machine
// cannot read is not a refusal — the catalog it answers with is what a
// listing shows, which is what this machine would publish — but a caller that
// has to choose between two different things says which one it got.
func effectiveCatalog(ctx context.Context, env *cloudEnv) (*config.Catalog, error) {
	published, err := publishedCatalog(ctx, env)
	return env.lc.ImageCatalogEffective(published), err
}

// publishedCatalog is the catalog in the project's published policy node, nil
// when nothing is published, with the error a node this machine cannot read
// is.
func publishedCatalog(ctx context.Context, env *cloudEnv) (*config.Catalog, error) {
	p, err := publishedNode(ctx, env)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, nil
	}
	cat := p.ImageCatalog
	if cat == nil {
		return nil, nil
	}
	// The leak-scan allowances live beside the catalog on the node (issue
	// #5146, F20) and not inside it, because the block is decoded strictly and
	// an older reader would refuse the whole node for one member it does not
	// know. A machine that reads the catalog from the node reads them with it,
	// so a manual build there scans with what the nightly rebuild scans with.
	out := *cat
	out.ScanAllow = slices.Clone(p.ImageScanAllow)
	// Downloads travel beside the catalog like the allowances (R1): an entry
	// read without them would be published without its pins.
	out.Entries = slices.Clone(cat.Entries)
	for i, e := range out.Entries {
		out.Entries[i].Downloads = p.DownloadsFor(e.Name)
	}
	return &out, nil
}

// publishedNode is the project's published policy node, nil when nothing is
// published, with the error a node this machine cannot read is. It is the one
// read of the node the catalog's and the map's effective readers share, so a
// command that asks both (doctor does) reads it once per question and not
// twice.
func publishedNode(ctx context.Context, env *cloudEnv) (*projectpolicy.Policy, error) {
	p, found, err := env.policy.read(ctx, env.lc)
	if err != nil {
		return nil, err
	}
	if !found || p == nil {
		return nil, nil
	}
	return p, nil
}

// imageMapping is the project's effective repository-to-image map, with the
// member it was read from (R2): repo_images, keyed by provider/owner/name
// (projectpolicy.Canonical), or the legacy image_map, keyed by bare repository
// name.
//
// It is the pair catalog.ImageRequest is filled from — exactly one of
// RepoImages and LegacyMap — so no reader decides for itself which member the
// project serves, and no lookup guesses a keyspace from the shape of a key
// (the resolver's own rule, R2).
type imageMapping struct {
	// images is the map itself, nil when the project maps nothing.
	images map[string]string
	// byProvider says which keyspace images is in: the provider-qualified keys
	// of repo_images when it is true, the bare names of the legacy map
	// otherwise. An empty provider-keyed map is a file that takes the node's
	// map away on purpose, and it is still RepoImages that is filled — the
	// resolver reads no legacy map then, which is what "the old member never
	// comes back" means.
	byProvider bool
}

// request is the question a job of repo at provider asks the resolver, with the
// map read the way the project serves it: repo_images under
// Canonical(provider, repo), the legacy map by bare name. A caller that cannot
// name a provider therefore reads no entry of a provider-keyed map — the
// refusal an empty answer leads to, and never a fallback to the other
// keyspace.
func (m imageMapping) request(cat *config.Catalog, repo, provider string, w config.Workflow, be catalog.Backend) catalog.ImageRequest {
	req := catalog.ImageRequest{Catalog: cat, Canonical: repo, Workflow: w, Backend: be}
	if m.byProvider {
		req.RepoImages, req.Provider = m.images, provider
		return req
	}
	req.LegacyMap = m.images
	return req
}

// effectiveImageMap is the repository-to-image map the project has, and which
// member it was read from (R2): this machine's config's repo_images first, then
// the published node's, then the legacy image_map, this file's before the
// node's (localcfg.RepoImagesEffective, which is R2 written once), with the
// published node's read error. It is effectiveCatalog's sibling, read the same
// way and for the same reason.
func effectiveImageMap(ctx context.Context, env *cloudEnv) (imageMapping, error) {
	node, err := publishedNode(ctx, env)
	if err != nil {
		return imageMapping{}, err
	}
	return configImageMap(env.lc, node), nil
}

// configImageMap is the map a project config serves on its own: its repo_images
// when the file writes one, the legacy image_map otherwise — and the node's
// otherwise still, when the file is silent about both (R2). The node is nil for
// a caller holding a file the node cannot change the answer of, which is a
// command about to write the map itself: a written map wins over the published
// one under the keep rule.
func configImageMap(lc *localcfg.Config, node *projectpolicy.Policy) imageMapping {
	images, byProvider := lc.RepoImagesEffective(node)
	return imageMapping{images: images, byProvider: byProvider}
}

// mapName is a repository as the map being read spells it, for a sentence that
// names it: the canonical provider/owner/name a provider-keyed map is keyed by
// (repo_images), the bare name the legacy map is keyed by (R2). The sentence
// names the key because that is where the person's fix is. A repository whose
// provider this machine cannot name keeps the name it has, because no key of a
// provider-keyed map is it.
func mapName(repo, provider string, byProvider bool) string {
	if !byProvider {
		return repo
	}
	canonical, err := projectpolicy.Canonical(provider, repo)
	if err != nil {
		return repo
	}
	return canonical
}

// mapClaim is what a removal says about a repository the project's map gives
// the entry it is removing: the sentence names the map, which is where the
// person's fix is, under the name every command of this release writes it by
// whatever member the project still holds (R11).
func mapClaim(repo string) string {
	return fmt.Sprintf("the job of %s (this project's repository-to-image map (`repo_images`) gives it that entry)", pluginwire.Printable(repo))
}

// catalogEntryDigest is the digest of the image the last build of entry
// recorded, with the source and context commits it read, all "" when nothing
// built it. The record is the project's
// (gcp.CatalogRecordKey), and the read falls back to the per-repository key a
// release behind wrote for each repository of the local config
// (gcp.CatalogRecordReadKeys): the first key that holds a record answers. A
// record that does not parse is treated as absent, the way the daily check
// treats one.
func catalogEntryDigest(ctx context.Context, env *cloudEnv, records *blobx.Bucket, entry string) (digest, sourceCommit, contextCommit string) {
	var slugs []string
	for _, repo := range slices.Sorted(maps.Keys(env.lc.Repos)) {
		slug, err := env.repoSlug(repo, func() *config.Config { return checkoutConfig(ctx, repo) })
		if err != nil {
			continue
		}
		slugs = append(slugs, slug)
	}
	keys, err := gcp.CatalogRecordReadKeys(slugs, entry)
	if err != nil {
		return "", "", ""
	}
	for _, key := range keys {
		data, _, err := records.Read(ctx, key)
		if err != nil {
			continue
		}
		var st imagecheck.CatalogRecordState
		if json.Unmarshal(data, &st) != nil || st.ImageDigest == "" {
			continue
		}
		return st.ImageDigest, st.SourceCommit, st.ContextCommit
	}
	return "", "", ""
}

// imageAddDoor and imageRmDoor are the two commands of this family that run
// their own chain, in the words the command has rather than in the shape its
// path takes: the door is what the run is filed and printed under (D1351), and
// the log's name is that word with dashes for the spaces (doorLogName).
const (
	imageAddDoor = "image add"
	imageRmDoor  = "image rm"
)

func newImageAddCmd() *cobra.Command {
	var (
		o                          cloudOptions
		tags                       []string
		dockerfile, branch         string
		inline, image, description string
		downloads                  []string
		def                        bool
		dryRun, asJSON             bool
		// noApply is the flag addNoApplyFlag registers, read by the run: the
		// helper both declares the flag and hands back the value it holds, and
		// that happens after the command is built (D1565).
		noApply *bool
	)
	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "Add an image catalog entry to this machine's project config",
		Long: "Add a named image to the project's image catalog, in this machine's project\n" +
			"config: the copy the project's policy node serves (image_catalog). The entry's\n" +
			"source is a Dockerfile in one of the project's repositories (--dockerfile\n" +
			"owner/name:path, with --branch), a Dockerfile written out here (--inline\n" +
			"<file>), or an image that already exists (--image <ref>), and its tags are\n" +
			"what a repository's needs: is matched against. The three are one entry's\n" +
			"alternatives and are refused together rather than resolved.\n\n" +
			"The entry is added and made live by this one command: its image is built,\n" +
			"the repository it is read out of is redeployed and the catalog is published,\n" +
			"so no further command is needed. --no-apply saves the entry and leaves those\n" +
			"steps to fugaro apply. --default marks the entry a job whose repositories\n" +
			"name no needs runs; a catalog marks one entry, or none.\n\n" +
			"An entry's source decides where the project's jobs are built from, and a\n" +
			"coding agent's session may write one like any other (D3425): --inline,\n" +
			"--image, --default and --branch are all admitted, as --dockerfile is.\n\n" +
			"--download <url>=<sha256|sha512>:<hex> (repeatable) names an external file the\n" +
			"Dockerfile reads, kept in the project's bucket; fugaro image set changes the\n" +
			"list of an entry that exists.\n\n" +
			"--dry-run prints what the add would do and writes nothing: no catalog entry,\n" +
			"no build, and no step recorded for fugaro apply. --json prints that document,\n" +
			"in the shape schemas/image-add-plan.schema.json describes, and is accepted\n" +
			"only with --dry-run.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runImageAdd(cmd, o, args[0], tags, dockerfile, branch, inline, image, description, def, *noApply, dryRun, asJSON, downloads)
		},
	}
	f := cmd.Flags()
	f.StringSliceVar(&tags, "tags", nil, "the tags the image provides (node, postgres, redis, firebase-emulator, docker); comma-separated or repeated")
	f.StringVar(&dockerfile, "dockerfile", "", "a Dockerfile in one of the project's repositories, as owner/name:path")
	f.StringVar(&branch, "branch", "", "the branch --dockerfile reads (default: the repository's base branch)")
	f.StringVar(&inline, "inline", "", "a file whose contents are the entry's Dockerfile")
	f.StringVar(&image, "image", "", "a prebuilt image reference, such as ghcr.io/owner/image:1.2: nothing is built and the image is used as it is")
	f.StringVar(&description, "description", "", "what the entry is for, printed by fugaro image ls")
	f.StringArrayVar(&downloads, "download", nil, "an external file the Dockerfile reads, as <url>=<sha256|sha512>:<hex>; repeatable")
	f.BoolVar(&def, "default", false, "the entry a job whose repositories name no needs runs (one entry, or none)")
	f.BoolVar(&dryRun, "dry-run", false, "print what the add would do and write nothing")
	f.BoolVar(&asJSON, "json", false, "print the dry run's document (with --dry-run)")
	noApply = addNoApplyFlag(cmd)
	addCloudFlags(cmd, &o)
	return cmd
}

// runImageAdd writes the entry into this machine's project config, backing
// the file up first (userSave, the rule every writer of this file follows),
// and then runs the steps that make it live (spec rule 1, D1561): the catalog
// image's build, the redeploy of the checkout's repository — which pins the
// digest that build produced — and the publication of the catalog every run of
// the project is admitted by.
//
// Under --dry-run the same path is walked — the entry built from the flags and
// every refusal asked in the order above — and the run stops before the write,
// printing the plan document instead of writing, building or queueing anything
// (O4).
func runImageAdd(cmd *cobra.Command, o cloudOptions, name string, tags []string, dockerfile, branch, inline, image, description string, def, noApply, dryRun, asJSON bool, downloads []string) error {
	ctx := cmd.Context()
	if err := imageAddDryRunFlags(dryRun, asJSON); err != nil {
		return err
	}
	// The read of the project config is the operator's own and may fetch the
	// shared one, so the GODEBUG that prints requests with their credentials
	// is refused before anything is read (the rule every such command keeps).
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return err
	}
	pins, err := parseDownloads(downloads)
	if err != nil {
		return err
	}
	e, err := catalogEntryFromFlags(name, tags, dockerfile, branch, inline, image, description, def, pins)
	if err != nil {
		return err
	}
	path, onDisk, old, err := catalogConfig(ctx, o)
	if err != nil {
		return err
	}
	// The catalog is the project's (F19, and D1584 for the entries), so an
	// admin of every enrolled repository holds none of it: the entry is
	// written by a project admin or by nobody.
	if err := accessGateProject(ctx, onDisk, nil, "nothing was written", "adding an image catalog entry"); err != nil {
		return err
	}
	// Refused before the entry is written, and with the sentence the build
	// itself would give: the operator hears it here rather than at `fugaro
	// image build`, which is after the typed confirmation for a billable
	// build.
	if err := catalogUnfetchable(onDisk, e); err != nil {
		return err
	}
	// A file that names no catalog states the whole catalog when it is
	// written: under the keep rule (D1140) the publisher takes this file's
	// catalog over the published one, so the first entry written here
	// replaces a catalog the node holds rather than adding to it. The note
	// is printed before the write, because that is when the operator can
	// still change their mind.
	if onDisk.ImageCatalog == nil {
		fmt.Fprintln(cmd.ErrOrStderr(), "note: this machine's project config names no image catalog, so this entry is written as the project's whole catalog: if the project already has one published, it is replaced by this file's rather than added to. fugaro image ls prints the entries the project has")
	}
	next, err := catalogWith(onDisk, func(c *config.Catalog) error {
		if slices.ContainsFunc(c.Entries, func(x config.Entry) bool { return x.Name == e.Name }) {
			return userErr("this project's image catalog already has an entry named %s: fugaro image ls lists it, and fugaro image rm %s removes it",
				pluginwire.Printable(e.Name), pluginwire.Printable(e.Name))
		}
		c.Entries = append(c.Entries, e)
		return nil
	})
	if err != nil {
		return err
	}
	// The dry run stops here, once every refusal the real command would give
	// has been asked: the entry the flags describe and the steps the change
	// owes, in one document, with the file, the build and the record all
	// untouched (O4). It is deliberately after the gates and not before them —
	// a caller that sees a document reads it as "this add would land", and one
	// printed for an add the gates refuse would say exactly the opposite.
	if dryRun {
		plan, err := imageAddPlanDocument(e, onDisk.Name, noApply)
		if err != nil {
			return err
		}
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
	// The change is written and this command runs what makes it live: the
	// entry's image, the redeploy that pins its digest (D1574) and the catalog
	// publication (D1561, D1577). The sentence below is printed only for a run
	// that ran and answered every step: a step left owed is an error out of the
	// chain (chainSettle, applyRunRecord), said there in D1563's words with the
	// command that finishes it, and --no-apply has already said the entry is
	// saved and not live yet (chainSavedLine) — so what a person reads is never
	// both "live" and "still owed".
	if err := chainApply(ctx, cmd, onDisk, localcfg.Selection{Path: path}, imageAddDoor,
		[]apply.Change{{Kind: apply.Resource, Key: apply.ResourceImage}}, old, wrote, noApply); err != nil {
		return err
	}
	if noApply {
		return nil
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Image %s added and now available to your jobs.\n", pluginwire.Printable(e.Name))
	return nil
}

// imageAddDryRunFlags refuses the flag combination a dry run does not take:
// --json is the dry run's own shape, and a caller that asked for a document
// must not silently get a table instead (settingsDryRunFlags' rule, one command
// family over).
func imageAddDryRunFlags(dryRun, asJSON bool) error {
	if !dryRun && asJSON {
		return userErr("--json is the dry run's document: pass --dry-run with it, or read the catalog with `fugaro image ls --json`")
	}
	return nil
}

// imageAddPlanVersion is the dry run's document version (D848: members are only
// ever added within a version, and removing or retyping one bumps this number).
// schemas/image-add-plan.schema.json is the contract.
const imageAddPlanVersion = 1

// imageAddPlanEntry is the catalog entry the dry run would add: the members
// `fugaro image ls` prints, with the definition's source in the same one-line
// form it prints (catalogSourceLine). An inline definition's Dockerfile text is
// deliberately not carried: the document names the entry, and it is printed to
// a terminal and shown in a window rather than being a second copy of a file
// that is not this program's.
type imageAddPlanEntry struct {
	Name        string   `json:"name"`
	Tags        []string `json:"tags"`
	Description string   `json:"description"`
	Default     bool     `json:"default"`
	Source      string   `json:"source"`
	// Downloads is left out for an entry with none, so a document for an
	// entry without them is the one it was before the member existed.
	Downloads []imageAddPlanDownload `json:"downloads,omitempty"`
}

// imageAddPlanDownload is one pinned file of the entry, as the config holds it.
type imageAddPlanDownload struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256,omitempty"`
	SHA512 string `json:"sha512,omitempty"`
}

// imageAddPlanStep is one step the add owes (D1561): the step table's own name
// (internal/apply) and whether --no-apply left it to `fugaro apply` instead of
// running it here. The build, the repository's redeploy and the policy
// publication are the catalog's three, in the order they run.
type imageAddPlanStep struct {
	Name  string `json:"name"`
	Saved bool   `json:"saved"`
}

// imageAddPlanDoc is what `fugaro image add --dry-run` prints: the entry the
// add would write and the steps it owes, with nothing written (O4). It is the
// document the console's confirmation window is drawn from, so every member is
// one this CLI produced and a consumer computes nothing — the steps are named
// here rather than re-derived, and the entry is the one catalogEntryFromFlags
// built and every gate above has passed.
//
// Every string goes through safetext.Field, the way the settings dry run's
// document does: a name, a description and a source are the command line's and
// the config's, and a document a terminal prints and a window draws carries
// none of the characters this program drops from what it prints.
type imageAddPlanDoc struct {
	Version int                `json:"version"`
	Command string             `json:"command"`
	Project string             `json:"project"`
	Entry   imageAddPlanEntry  `json:"entry"`
	Steps   []imageAddPlanStep `json:"steps"`
}

// imageAddPlanDocument is the dry run's document for the entry it would add.
// project is the config's own name and saved is --no-apply's answer: the
// document says the add is saved and not run, which is what --no-apply makes of
// it, rather than claiming a run a dry run never performs.
func imageAddPlanDocument(e config.Entry, project string, saved bool) (imageAddPlanDoc, error) {
	names, err := chainSteps([]apply.Change{{Kind: apply.Resource, Key: apply.ResourceImage}})
	if err != nil {
		return imageAddPlanDoc{}, err
	}
	steps := make([]imageAddPlanStep, 0, len(names))
	for _, name := range names {
		steps = append(steps, imageAddPlanStep{Name: safetext.Field(name), Saved: saved})
	}
	var pins []imageAddPlanDownload
	for _, d := range e.Downloads {
		pins = append(pins, imageAddPlanDownload{URL: safetext.Field(d.URL), SHA256: safetext.Field(d.SHA256), SHA512: safetext.Field(d.SHA512)})
	}
	return imageAddPlanDoc{
		Version: imageAddPlanVersion,
		Command: imageAddDoor,
		Project: safetext.Field(project),
		Entry: imageAddPlanEntry{
			Name:        safetext.Field(e.Name),
			Tags:        nonNil(e.Tags),
			Description: safetext.Field(e.Description),
			Default:     e.Default,
			Source:      safetext.Field(catalogSourceLine(e.Source)),
			Downloads:   pins,
		},
		Steps: steps,
	}, nil
}

// writeImageAddPlanDoc prints the dry run's document: the versioned document
// with --json, and the same facts as a table without it — one shape's facts or
// the table is a second contract, and a second contract is the one that drifts
// (writeSettingsWriteDoc's rule).
func writeImageAddPlanDoc(w io.Writer, doc imageAddPlanDoc, jsonOut bool) error {
	if jsonOut {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "FIELD\tVALUE")
	for _, row := range [][2]string{
		{"version", strconv.Itoa(doc.Version)},
		{"command", doc.Command},
		{"project", doc.Project},
		{"name", doc.Entry.Name},
		{"tags", strings.Join(doc.Entry.Tags, ", ")},
		{"description", doc.Entry.Description},
		{"default", strconv.FormatBool(doc.Entry.Default)},
		{"source", doc.Entry.Source},
		{"downloads", strconv.Itoa(len(doc.Entry.Downloads))},
		{"steps", imageAddPlanStepsString(doc.Steps)},
	} {
		fmt.Fprintf(tw, "%s\t%s\n", row[0], row[1])
	}
	return tw.Flush()
}

// imageAddPlanStepsString renders the steps as the one cell a table carries
// them in: each step's name and whether it is saved, comma-separated.
func imageAddPlanStepsString(steps []imageAddPlanStep) string {
	pairs := make([]string, 0, len(steps))
	for _, s := range steps {
		word := "run"
		if s.Saved {
			word = "saved"
		}
		pairs = append(pairs, s.Name+"="+word)
	}
	return strings.Join(pairs, ", ")
}

// catalogEntryFromFlags builds the entry the flags describe, refusing what is
// not exactly one definition: an entry holding two sources would leave which
// one a build reads unstated (validateCatalogSource's rule).
func catalogEntryFromFlags(name string, tags []string, dockerfile, branch, inline, image, description string, def bool, downloads []config.Download) (config.Entry, error) {
	e := config.Entry{Name: name, Tags: tags, Description: description, Default: def, Downloads: downloads}
	switch {
	case dockerfile != "" && inline != "":
		return config.Entry{}, userErr("--dockerfile and --inline are two definitions for one entry: set one of them")
	case dockerfile != "" && image != "":
		return config.Entry{}, userErr("--dockerfile and --image are two definitions for one entry: --dockerfile is a Dockerfile in one of the project's repositories and --image names an image that already exists, so set one of them")
	case inline != "" && image != "":
		return config.Entry{}, userErr("--inline and --image are two definitions for one entry: --inline is a Dockerfile written out here and --image names an image that already exists, so set one of them")
	case dockerfile != "":
		repo, path, ok := strings.Cut(dockerfile, ":")
		if !ok || repo == "" || path == "" {
			return config.Entry{}, userErr("--dockerfile takes a Dockerfile in one of the project's repositories, as owner/name:path, not %s", pluginwire.Printable(dockerfile))
		}
		e.Source = config.Source{Kind: config.SourceDockerfile, Repo: repo, Path: path, Branch: branch}
	case inline != "":
		if branch != "" {
			return config.Entry{}, userErr("--branch applies to --dockerfile; an inline definition is read from the file you name")
		}
		data, err := os.ReadFile(inline)
		if err != nil {
			return config.Entry{}, userErr("reading %s: %v", pluginwire.Printable(inline), err)
		}
		e.Source = config.Source{Kind: config.SourceInline, Inline: string(data)}
	case image != "":
		// A prebuilt image has no repository, no path and no branch to read a
		// definition from: --branch beside it is the pointer of a source this
		// entry is not, and a value silently dropped would be a flag a person
		// set believing it did something.
		if branch != "" {
			return config.Entry{}, userErr("--branch applies to --dockerfile; --image names a prebuilt image, and nothing is read for it")
		}
		e.Source = config.Source{Kind: config.SourceImage, Image: image}
	default:
		return config.Entry{}, userErr("the entry needs a definition: --dockerfile <owner/name:path> for a Dockerfile in one of the project's repositories, --inline <file> for one written out here, or --image <ref> for an image that already exists")
	}
	if problems := config.ValidateCatalog("image_catalog", config.Catalog{Entries: []config.Entry{e}}); len(problems) > 0 {
		return config.Entry{}, userErr("the entry %s: %s: %s", pluginwire.Printable(e.Name), problems[0].Path, problems[0].Message)
	}
	return e, nil
}

func newImageRmCmd() *cobra.Command {
	var (
		o cloudOptions
		// noApply is the flag addNoApplyFlag registers, read by the run (D1565).
		noApply *bool
	)
	cmd := &cobra.Command{
		Use:   "rm <name>",
		Short: "Remove an image catalog entry from this machine's project config",
		Long: "Remove a named image from the project's image catalog, in this machine's\n" +
			"project config. The removal is refused while a repository's job still runs\n" +
			"the entry — because a workflow names it (image_name:), because the\n" +
			"project's repository-to-image map (`repo_images`) gives it to the\n" +
			"repository, or because the tag-cover rule picks it for the tags the\n" +
			"workflow needs — since that job would then be on an image no catalog\n" +
			"describes. Point the repository at another entry first (image_name: in its\n" +
			"fugaro.yaml, or fugaro image map set), then remove the entry.\n\n" +
			"The removal is made live by this one command: the repository whose job ran\n" +
			"the entry is redeployed and the catalog is published without it, so no\n" +
			"further command is needed. --no-apply saves the removal and leaves those\n" +
			"steps to fugaro apply.\n\n" +
			"Nothing is deleted from the registry: the entry's built image stays where\n" +
			"it is.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runImageRm(cmd, o, args[0], *noApply) },
	}
	noApply = addNoApplyFlag(cmd)
	addCloudFlags(cmd, &o)
	return cmd
}

// runImageRm removes the entry, refusing while a repository's job runs it, and
// then runs the steps that make the removal live: the repository stage, which
// redeploys the checkout's own jobs without the entry, and the policy stage,
// which publishes the catalog the removal leaves. It owes no build — the
// entry's image is built and stays in the registry, and the removal changes
// nothing another entry's build reads (internal/apply's ResourceImageRemoval),
// where the add it used to share its steps with is the change that has an image
// to build.
//
// The redeploy is the checkout's repository's, exactly as it is after an add
// (D1574).
func runImageRm(cmd *cobra.Command, o cloudOptions, name string, noApply bool) error {
	ctx := cmd.Context()
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return err
	}
	path, onDisk, old, err := catalogConfig(ctx, o)
	if err != nil {
		return err
	}
	if err := accessGateProject(ctx, onDisk, nil, "nothing was removed", "removing an image catalog entry"); err != nil {
		return err
	}
	cat := onDisk.ImageCatalog
	if cat == nil || !slices.ContainsFunc(cat.Entries, func(e config.Entry) bool { return e.Name == name }) {
		return userErr("this project's image catalog has no entry named %s: fugaro image ls lists the entries it has", pluginwire.Printable(name))
	}
	// The map that decides a job's image is the project's *effective* one, and
	// on a machine whose config does not state one it is the published node's:
	// the map is a node member, published from whichever machine the owner
	// wrote it on (D1906), so this file is normally silent about it. Read as
	// the file alone the guard would see no mapping, fall back to the catalog's
	// default and remove an entry a job runs; a node this machine cannot read
	// is refused rather than read as an empty map, because failing open here
	// deletes something a job may be running.
	mapping, err := effectiveImageMap(ctx, &cloudEnv{lc: onDisk})
	if err != nil {
		return remote(policyReadErr(err))
	}
	who, unasked, err := catalogPointedAt(ctx, onDisk, cat, mapping, name)
	if err != nil {
		return err
	}
	if who != "" {
		return userErr("the catalog entry %s is still what %s runs, so removing it would leave that job on an image no catalog describes: point it at another entry (image_name:) or change its needs: first, run fugaro update, then remove the entry",
			pluginwire.Printable(name), who)
	}
	if len(unasked) > 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "note: cannot tell whether %s still runs %s: this machine has no checkout of them, so the image_name: and needs: of their fugaro.yaml are not read here\n",
			pluginwire.Printable(strings.Join(unasked, ", ")), pluginwire.Printable(name))
	}
	next, err := catalogWith(onDisk, func(c *config.Catalog) error {
		c.Entries = slices.DeleteFunc(c.Entries, func(e config.Entry) bool { return e.Name == name })
		return nil
	})
	if err != nil {
		return err
	}
	if err := userSave(cmd.OutOrStdout(), path, old, next); err != nil {
		return err
	}
	// What userSave just wrote.
	wrote, err := next.Marshal()
	if err != nil {
		return err
	}
	// The removal owes the two stages that make it live and no build, through
	// the same chain, and the sentence below is gated the same way: a step left
	// owed is an error out of the chain, and --no-apply has said the removal is
	// saved and not live yet, so this never says a job that still runs the
	// entry no longer does.
	if err := chainApply(ctx, cmd, onDisk, localcfg.Selection{Path: path}, imageRmDoor,
		[]apply.Change{{Kind: apply.Resource, Key: apply.ResourceImageRemoval}}, old, wrote, noApply); err != nil {
		return err
	}
	if noApply {
		return nil
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Image %s removed and no longer available to your jobs: its built image stays in the registry.\n", pluginwire.Printable(name))
	return nil
}

// catalogConfig selects this machine's project config and reads the file
// itself. The document the write is built from is the file's, not the
// selection's copy: the selection has this invocation's --region and
// --gcp-project applied to it, so a config marshalled from it would make an
// ephemeral flag the installation's own on disk (the rule user.go's writer
// states at length).
func catalogConfig(ctx context.Context, o cloudOptions) (string, *localcfg.Config, []byte, error) {
	sel, lc, err := selectProject(ctx, o)
	if err != nil {
		return "", nil, nil, err
	}
	if sel.Path == "" {
		return "", nil, nil, userErr("this machine has no project config of its own: project %s was selected from the shared config, which is published to the runs bucket and has no file here, and the image catalog is written to your own (fugaro setup writes one)", pluginwire.Printable(sel.Name))
	}
	if lc == nil {
		return "", nil, nil, userErr("no project config was read")
	}
	old, err := localcfg.ReadConfigFile(sel.Path)
	if err != nil {
		return "", nil, nil, userErr("reading %s: %v", pluginwire.Printable(sel.Path), err)
	}
	onDisk, err := localcfg.ParseJoined(old)
	if err != nil {
		return "", nil, nil, userErr("the project config %s: %v", pluginwire.Printable(sel.Path), err)
	}
	// Re-read unfilled, it would write back the provider and base branch the
	// project already says.
	onDisk.FillLike(lc)
	return sel.Path, onDisk, old, nil
}

// catalogPointedAt names the first job that still runs entry, and the
// repositories whose checkout this machine does not have, whose workflows it
// therefore cannot judge. It asks the one resolver every other caller asks
// (catalog.JobImage), so it sees the mapping the deploy sees: a workflow that
// names an entry pins it, the project's map gives one to a repository it names
// (D1906), and a workflow that says nothing runs the catalog's default — each
// of them a pointer at the entry, and each refused. imap is that mapping, and
// it is the project's effective one and not this file's: the map is a node
// member a machine other than this one publishes.
//
// A repository with no checkout here is asked about the map alone, and never
// left unasked: the map is the project's own claim about that repository's job,
// written and published from whichever machine the owner wrote it on, so a
// removal that deletes the entry it names leaves the node pointing the
// repository at an entry that is gone — which refuses that repository's next
// `fugaro update` and every `fugaro run` of it, whether or not this machine can
// read its fugaro.yaml. What the missing checkout costs is the rest of the
// resolution: a repository that names nothing and is not mapped runs the
// catalog's default only through a workflow this machine cannot read, and
// asking the default's arm on the zero workflow would refuse every removal for
// every repository it has no checkout of. That is why the map claim is asked
// through Selection.Reference, which the map (and a pin) sets and the default's
// arm does not.
//
// The repositories this machine's config does not list are asked last, and the
// map alone is what can be asked about them: the published node names the
// repositories the project has, and one of them can be missing here — a
// teammate's, or one whose repos: entry a person removed on this machine —
// while its mapping stays in the node, which `fugaro update` publishes and never
// cross-checks against this file. A value of the map that is the entry is
// therefore read as the claim it is, whatever key carries it, for a repository
// that is not listed here: the removal would leave that repository's deploy and
// every launch of it refusing with catalog.UnknownMappedEntryError, and nothing
// on this machine would repair it. A repository this config lists is not read
// that way, because the resolver above already answered about it, and its
// answer is what its job is; and "lists" is the config's own question
// (localcfg.Config.RepoFor), because the node's keys are canonical and a
// repos: key is the operator's spelling, so the two name the same repository in
// two ways (D1906).
//
// A provider-keyed map spells a repository as provider/owner/name, so "this
// config lists it" is two questions and not one (R2): the repository the key
// names, at the provider the key names. Two repositories of one name are two
// keys there, and the config lists at most one of them — the other is still the
// node's claim about a job the resolver above could not answer for, and it is
// named as its key spells it.
//
// A job the resolver gives no entry to is not one of them: it runs no catalog
// image at all, and a removal cannot leave it on an entry it never had.
func catalogPointedAt(ctx context.Context, lc *localcfg.Config, cat *config.Catalog, mapping imageMapping, entry string) (string, []string, error) {
	var unasked []string
	for _, repo := range slices.Sorted(maps.Keys(lc.Repos)) {
		cfg := checkoutConfig(ctx, repo)
		// The repository's provider is what a provider-keyed map is looked up
		// under (R1's order): this machine's config first, the checkout's own
		// git.provider the entry names none — the provider a job of it is
		// slugged with anyway (task.Slug).
		provider := lc.Repos[repo].Provider
		if provider == "" && cfg != nil {
			provider = cfg.Git.Provider
		}
		name := mapName(repo, provider, mapping.byProvider)
		if cfg == nil {
			sel, err := catalog.JobImage(mapping.request(cat, repo, provider, config.Workflow{}, catalog.Backend(lc.Backend())))
			if err == nil && sel.Source == catalog.SourceCatalog && sel.Reference && sel.Entry.Name == entry {
				return mapClaim(name), nil, nil
			}
			unasked = append(unasked, repo)
			continue
		}
		// The workflows are the checkout's, not the local config's list of
		// names: the image_name: and needs: this asks about live in the
		// checkout's fugaro.yaml, which is the file the deploy-time job spec
		// is built from, so a stale list in the local config could not answer
		// the question anyway.
		for _, n := range slices.Sorted(maps.Keys(cfg.Workflows)) {
			sel, err := catalog.JobImage(mapping.request(cat, repo, provider, cfg.Workflows[n], catalog.Backend(lc.Backend())))
			if err != nil || sel.Source != catalog.SourceCatalog || sel.Entry.Name != entry {
				continue
			}
			return fmt.Sprintf("the workflow %s of %s", pluginwire.Printable(n), pluginwire.Printable(name)), unasked, nil
		}
	}
	// The map names repositories this config need not: the node is the
	// project's and this file is one machine's, so a mapping whose repository
	// is not listed above is still a claim about that repository's job, and the
	// workflow that would say otherwise is not here to read. The values are
	// swept whatever their keys are, and in key order so the refusal names the
	// same repository every time, and the repositories this config DOES list
	// are skipped: the resolver answered about those above, and its answer is
	// the job's — a workflow that names an entry beats the map (T1 b), and a
	// clone or shared job runs the installation's own image and no entry at
	// all. The skip asks RepoFor, not the map, because the key here is the
	// node's canonical one and the repos: key is the operator's spelling:
	// reading the map directly would call a listed repository unlisted over a
	// capital letter.
	for _, repo := range slices.Sorted(maps.Keys(mapping.images)) {
		if mapping.images[repo] != entry {
			continue
		}
		if mapping.byProvider {
			if listedAtProvider(lc, repo) {
				continue
			}
		} else if _, listed := lc.RepoFor(repo); listed {
			continue
		}
		return mapClaim(repo), nil, nil
	}
	return "", unasked, nil
}

// listedAtProvider reports whether this machine's config lists the repository a
// provider-keyed key names, at that key's provider: the two halves of "a
// repository this config lists is answered about above and not read as a
// claim". A repository the config lists at another provider, or with no
// provider recorded, is not the repository this key names — the key is the
// node's own claim about a job this machine could not resolve — so it stays in
// the sweep.
func listedAtProvider(lc *localcfg.Config, key string) bool {
	provider, repo, ok := strings.Cut(key, "/")
	if !ok {
		return false
	}
	r, listed := lc.RepoFor(repo)
	return listed && r.Provider == provider
}

// catalogUnfetchable refuses a dockerfile source whose repository is on a
// provider this installation cannot read a file out of (catalog.Readable),
// with the sentence the build gives (catalog.UnreadableRefusal). It is
// asked where a dockerfile source is accepted -- `fugaro image add` writes
// one, and `fugaro validate` reports one already in the catalog -- so the
// limit is met while the operator is still writing the entry instead of at
// the build, after the confirmation for a billable one.
//
// Only a provider this machine's config names is judged: a repository the
// config does not list has no kind here (the build takes one from that
// repository's own checkout), and nothing is refused on a guess.
func catalogUnfetchable(lc *localcfg.Config, e config.Entry) error {
	if lc == nil || e.Source.Kind != config.SourceDockerfile {
		return nil
	}
	r, ok := lc.RepoFor(e.Source.Repo)
	if !ok || r.Provider == "" || catalog.Readable(r.Provider) {
		return nil
	}
	return catalog.UnreadableRefusal(e, r.Provider)
}

// catalogWith applies edit to a copy of the catalog the config has and
// returns the config that writes it. The copy is what makes a refused edit
// leave the file it came from alone, and the validation is what keeps the
// catalog the file is about to hold one this CLI reads back.
func catalogWith(lc *localcfg.Config, edit func(*config.Catalog) error) (*localcfg.Config, error) {
	cat := config.Catalog{}
	if lc.ImageCatalog != nil {
		cat = *lc.ImageCatalog
	}
	cat.Entries = slices.Clone(cat.Entries)
	if err := edit(&cat); err != nil {
		return nil, err
	}
	if problems := config.ValidateCatalog("image_catalog", cat); len(problems) > 0 {
		return nil, userErr("the image catalog: %s: %s", problems[0].Path, problems[0].Message)
	}
	next := *lc
	next.ImageCatalog = &cat
	return &next, nil
}

// downloadShape names the flag's form and never the value: a value can carry
// userinfo the user typed, and a sha512 pin alone is over the message limit.
const downloadShape = "--download wants URL=sha256:HEX or URL=sha512:HEX"

// parseDownloads reads each --download as <url>=<sha256|sha512>:<hex>. Only
// the shape is judged here; the URL, the checksum's length and the rest are
// config.ValidateCatalog's, so the refusal is the one a config file gets.
func parseDownloads(vals []string) ([]config.Download, error) {
	var out []config.Download
	for _, v := range vals {
		i := strings.LastIndex(v, "=")
		if i < 0 {
			return nil, userErr(downloadShape)
		}
		u, pin := v[:i], v[i+1:]
		alg, hex, ok := strings.Cut(pin, ":")
		if !ok || u == "" || hex == "" || (alg != "sha256" && alg != "sha512") {
			return nil, userErr(downloadShape)
		}
		if hex != strings.ToLower(hex) {
			return nil, userErr("--download wants lower-case hex")
		}
		d := config.Download{URL: u}
		if alg == "sha256" {
			d.SHA256 = hex
		} else {
			d.SHA512 = hex
		}
		out = append(out, d)
	}
	return out, nil
}
