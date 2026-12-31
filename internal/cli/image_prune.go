package cli

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gocloud.dev/blob"
	"gocloud.dev/gcerrors"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/imagecheck"
)

// This file is clean-up (design docs/forge-authorship-images/shared-images.md
// §9, §10): the images the installation no longer needs.
//
// An entry of the lock is eligible when BOTH hold: no job points at it — its
// Jobs is empty, which is what a fork leaves behind for the old key, and what
// a repository dropped from the installation leaves behind — and no refresh
// has placed a repository on it for images.retention_days. A pinned image
// keeps the repository's job on it and is never eligible, whatever its age.
//
// §10's second clause is the same rule for the images the migration leaves
// behind: a repository that has moved onto a shared image stops building its
// own, and its per-(repository, workflow) image and build record stay where
// they are, pointed at by nothing. A record whose repository is on a shared
// image (its job is in the lock) and whose build is older than the retention
// is removed the same way, registry image first and record second, so a crash
// in between leaves a record whose image is already gone — which the next
// prune finishes, since a registry that answers "no such manifest" is the
// state the removal is for.
//
// The command asks nothing (the no-prompt policy, docs/no-prompt-policy/):
// the eligibility is a rule and no per-image judgement is asked of the
// operator, so `--dry-run` is how a person reads the list first, and a plain
// run removes it.
func newImagePruneCmd() *cobra.Command {
	var (
		o      cloudOptions
		dryRun bool
		asJSON bool
		verify bool
	)
	cmd := &cobra.Command{
		Use:   "prune",
		Short: "Remove the shared images no job points at and no repository has used for images.retention_days",
		Long: "Remove the installation's shared images nothing needs: an image no job points at\n" +
			"whose last use is older than images.retention_days (default 30), and the\n" +
			"per-repository image of a repository that has moved onto a shared one, whose\n" +
			"build is that old too.\n\n" +
			"An image a job still points at is never removed, whatever its age, so a pinned\n" +
			"image stays. --dry-run prints the list and removes nothing, and --json prints\n" +
			"the same list as one document instead of one line an image.\n\n" +
			"It also removes each mirror/ copy of a download that no catalog entry of the\n" +
			"published policy names, from a listing alone; --verify also reads every copy\n" +
			"and removes those whose bytes do not match their name. A policy that cannot\n" +
			"be read removes no copy.\n\n" +
			"Nothing is asked: the eligibility is a rule, so read the list with --dry-run and\n" +
			"then run it.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runImagePrune(cmd, o, dryRun, asJSON, verify) },
	}
	cmd.Flags().BoolVar(&verify, "verify", false, "also read each mirror/ copy and remove those whose bytes do not match their name")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print what would be removed and remove nothing")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print machine-readable output")
	addCloudFlags(cmd, &o)
	return cmd
}

// imagePruneOut is `fugaro image prune --json`: what the run removed — or,
// under --dry-run, would remove — the retention the ages were measured
// against, and the project the lock belongs to. Five fields are new here and
// nothing already printed changes shape: the human lines are unchanged.
type imagePruneOut struct {
	Version       int              `json:"version"`
	Project       string           `json:"project,omitempty"`
	RetentionDays int              `json:"retention_days"`
	DryRun        bool             `json:"dry_run"`
	Count         int              `json:"count"`
	Images        []prunedImageRow `json:"images"`
	// Mirror and MirrorSkipped are additive: the mirror/ copies removed (or,
	// under --dry-run, to remove), and why none was looked at.
	Mirror        []prunedMirrorRow `json:"mirror"`
	MirrorSkipped string            `json:"mirror_skipped,omitempty"`
}

// prunedMirrorRow is one mirror/ object: its key and why it goes.
type prunedMirrorRow struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

// prunedImageRow is one image of that document: the lock entry's key (empty
// for a repository's own image, which no key names), the build record's object
// key (empty for a lock entry), the image and the digest the removal names,
// and the date the entry's age is measured from.
type prunedImageRow struct {
	Key    string    `json:"key,omitempty"`
	Record string    `json:"record,omitempty"`
	Image  string    `json:"image"`
	Digest string    `json:"digest"`
	Since  time.Time `json:"since"`
}

// writeImagePruneJSON prints the run's document, which is stdout's whole
// content under --json: the human lines are what it replaces.
func writeImagePruneJSON(w io.Writer, out imagePruneOut) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// pruneRegistry is the registry prune deletes through. Production leaves it
// as it is; tests point it at a fake.
var pruneRegistry = func() *imagecheck.Registry { return &imagecheck.Registry{} }

// prunedImage is one image `image prune` removes, from the lock or from a
// repository's own build record.
type prunedImage struct {
	// what is the row's own name: the image's key for a lock entry, or the
	// record's object for a repository's own image.
	what string
	// image and digest are the removal's reference, together: the lock entry's
	// image at the digest it promoted, or a build record's.
	image  string
	digest string
	// since is the date the row's age is measured from.
	since time.Time
	// record is the record's object key, empty for a lock entry.
	record string
}

// ref is the image@digest both views name the removal by.
func (r prunedImage) ref() string { return r.image + "@" + r.digest }

// row is this image's line of the --json document: the lock key names a lock
// entry, and a repository's own image is named by its build record's object
// instead, so exactly one of the two is set.
func (r prunedImage) row() prunedImageRow {
	out := prunedImageRow{Record: r.record, Image: r.image, Digest: r.digest, Since: r.since}
	if r.record == "" {
		out.Key = r.what
	}
	return out
}

func runImagePrune(cmd *cobra.Command, o cloudOptions, dryRun, asJSON, verify bool) error {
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
	// §9 puts images.retention_days in the project layer, beside base_images,
	// and never in a repository's fugaro.yaml: it is the layer the build path
	// reads those from, here the machine's own file or, on a machine with
	// none, the published config lc was loaded from.
	retention := env.lc.ImageRetentionDays()
	now := time.Now().UTC()
	lock, err := imagecheck.ReadLock(ctx, records)
	if err != nil {
		return remote(err)
	}
	out := cmd.OutOrStdout()
	doc := imagePruneOut{Version: 1, Project: env.lc.Name, RetentionDays: retention, DryRun: dryRun, Images: []prunedImageRow{}, Mirror: []prunedMirrorRow{}}
	mirror, skipped := planMirrorPrune(ctx, env, records, verify)
	if skipped != "" {
		doc.MirrorSkipped = skipped
		fmt.Fprintln(cmd.ErrOrStderr(), "mirror/ not pruned: "+skipped)
	}
	if mirror != nil {
		doc.Mirror = mirror
	}
	var rows []prunedImage
	if lock == nil {
		if len(mirror) == 0 {
			if asJSON {
				return writeImagePruneJSON(out, doc)
			}
			fmt.Fprintf(out, "nothing to prune: this installation has no shared images (no lock in %s), and a repository that never migrated keeps its own image\n", imagecheck.LockKey)
			return nil
		}
	} else {
		rows = prunableLockEntries(lock, now, retention)
		own, err := prunableOwnImages(ctx, records, lock, now, retention)
		if err != nil {
			return remote(err)
		}
		rows = append(rows, own...)
	}
	for _, r := range rows {
		doc.Images = append(doc.Images, r.row())
	}
	doc.Count = len(doc.Images)
	if !asJSON {
		if len(rows) == 0 && len(mirror) == 0 {
			fmt.Fprintf(out, "nothing to prune: every image is either pointed at by a job or used in the last %d days (images.retention_days)\n", retention)
			return nil
		}
		for _, r := range rows {
			fmt.Fprintf(out, "%s  %s  %s\n", oneLine(r.what), oneLine(r.ref()), r.since.UTC().Format("2006-01-02"))
		}
		for _, m := range mirror {
			fmt.Fprintf(out, "%s  %s\n", oneLine(m.Key), m.Reason)
		}
		if dryRun {
			fmt.Fprintf(out, "%d %s and %d mirror %s to remove (images.retention_days is %d); nothing was removed\n",
				len(rows), plural(len(rows), "image", "images"), len(mirror), plural(len(mirror), "copy", "copies"), retention)
			return nil
		}
	}
	if dryRun {
		// The document is the whole of what --json prints, and --dry-run
		// removes nothing whether or not it is asked with it.
		return writeImagePruneJSON(out, doc)
	}
	reg := pruneRegistry()
	reg.Project = env.lc.GCPProject
	removed := 0
	for _, r := range rows {
		// §9's order: the registry image first, the record of it second. A
		// registry that no longer has the manifest is the state a crash
		// between the two leaves, and the removal is finished rather than
		// repeated.
		if err := reg.DeleteManifest(ctx, r.ref()); err != nil && !errors.Is(err, imagecheck.ErrManifestUnknown) {
			return remote(err)
		}
		if r.record != "" {
			if err := deleteBucketObject(ctx, records, r.record); err != nil {
				return remote(err)
			}
		}
		removed++
	}
	if err := dropLockEntries(ctx, records, rows); err != nil {
		return remote(err)
	}
	for _, m := range mirror {
		// The key is under mirror/ by construction (planMirrorPrune). A copy a
		// build is reading only costs that build a refetch: every copy is
		// checksum-checked before use (R4, D4076).
		if err := records.Bucket.Delete(ctx, m.Key); err != nil && gcerrors.Code(err) != gcerrors.NotFound {
			return remote(err)
		}
	}
	if asJSON {
		return writeImagePruneJSON(out, doc)
	}
	fmt.Fprintf(out, "%d %s removed (images.retention_days is %d); a job on an image that is kept was never a candidate\n",
		removed, plural(removed, "image", "images"), retention)
	if len(mirror) > 0 {
		fmt.Fprintf(out, "%d mirror %s removed\n", len(mirror), plural(len(mirror), "copy", "copies"))
	}
	return nil
}

// planMirrorPrune lists what to delete under mirror/ (D4073, D4074): every
// object no download of the published node names, and with verify every named
// one whose bytes do not hash to its name. It deletes nothing and fails
// closed: any doubt about the node or the bucket answers no rows and why.
func planMirrorPrune(ctx context.Context, env *cloudEnv, records *blobx.Bucket, verify bool) ([]prunedMirrorRow, string) {
	// The listing comes first: a copy exists only after its download was
	// published, so a node read after the listing names every copy in it.
	keys, err := pruneMirrorList(ctx, records)
	if err != nil {
		return nil, "listing mirror/ failed"
	}
	for _, k := range keys {
		if !strings.HasPrefix(k, config.MirrorPrefix) {
			return nil, "the listing returned a key outside mirror/"
		}
	}
	p, err := publishedNode(ctx, env)
	switch {
	case err != nil:
		return nil, "the published policy cannot be read"
	case p == nil:
		return nil, "no policy is published"
	case len(p.Warnings) > 0:
		// A dropped image_downloads block makes every copy look unreferenced.
		return nil, "the published policy has a member this release dropped"
	}
	named := map[string]bool{}
	for _, ds := range p.ImageDownloads {
		for _, d := range ds {
			// A later release's pin field reads here as no pin at all, and its
			// Key() would name the wrong copy.
			if (d.SHA256 == "") == (d.SHA512 == "") {
				return nil, "the published policy has a download this release cannot name"
			}
			named[d.Key()] = true
		}
	}
	slices.Sort(keys)
	var out []prunedMirrorRow
	for _, k := range keys {
		switch {
		case !strings.HasPrefix(k, config.MirrorPrefix+"sha256/") && !strings.HasPrefix(k, config.MirrorPrefix+"sha512/"):
			// A later release's algorithm: not this release's to judge.
		case !named[k]:
			out = append(out, prunedMirrorRow{Key: k, Reason: "unreferenced"})
		case verify:
			ok, err := mirrorCopyMatches(ctx, records, k)
			if err != nil {
				return nil, fmt.Sprintf("reading a mirror/ copy failed: %v", gcerrors.Code(err))
			}
			if !ok {
				out = append(out, prunedMirrorRow{Key: k, Reason: "bytes do not match the name"})
			}
		}
	}
	return out, ""
}

// pruneMirrorList lists the keys under the exact mirror/ prefix; tests point
// it at a failing listing, which a file:// bucket cannot produce.
var pruneMirrorList = func(ctx context.Context, records *blobx.Bucket) ([]string, error) {
	it := records.Bucket.List(&blob.ListOptions{Prefix: config.MirrorPrefix})
	var keys []string
	for {
		obj, err := it.Next(ctx)
		if errors.Is(err, io.EOF) {
			return keys, nil
		}
		if err != nil {
			return nil, err
		}
		keys = append(keys, obj.Key)
	}
}

// mirrorReadTimeout bounds one --verify read; a timeout is a failed read, which
// stops the mirror part of the prune.
const mirrorReadTimeout = 15 * time.Minute

// mirrorCopyMatches streams the object and compares its digest with the one
// its name carries.
func mirrorCopyMatches(ctx context.Context, records *blobx.Bucket, key string) (bool, error) {
	alg, want, _ := strings.Cut(strings.TrimPrefix(key, config.MirrorPrefix), "/")
	var h hash.Hash
	switch alg {
	case "sha256":
		h = sha256.New()
	case "sha512":
		h = sha512.New()
	default:
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, mirrorReadTimeout)
	defer cancel()
	r, err := records.Bucket.NewReader(ctx, key, nil)
	if err != nil {
		return false, err
	}
	defer r.Close()
	if _, err := io.Copy(h, r); err != nil {
		return false, err
	}
	return hex.EncodeToString(h.Sum(nil)) == want, nil
}

// prunableLockEntries are the lock's eligible entries (§9), in key order.
func prunableLockEntries(lock *imagecheck.Lock, now time.Time, retention int) []prunedImage {
	var out []prunedImage
	for _, key := range slices.Sorted(maps.Keys(lock.Images)) {
		img := lock.Images[key]
		if img.Digest == "" || !imagecheck.PruneEligible(img, now, retention) {
			continue
		}
		out = append(out, prunedImage{
			what: key, image: img.Image, digest: img.Digest, since: img.LastUsedAt,
		})
	}
	return out
}

// prunableOwnImages are the per-repository images the migration left behind
// (§10's second clause): a build record whose repository is on a shared image
// — its job is in the lock, so the repository stops building its own — and
// whose build is older than the retention. A record with no digest names no
// image and is left alone.
func prunableOwnImages(ctx context.Context, records *blobx.Bucket, lock *imagecheck.Lock, now time.Time, retention int) ([]prunedImage, error) {
	migrated := map[string]bool{}
	for _, img := range lock.Images {
		for repo := range img.Jobs {
			migrated[repo] = true
		}
	}
	if len(migrated) == 0 {
		return nil, nil
	}
	var out []prunedImage
	keys, err := recordKeys(ctx, records)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		rec, err := readStoredBuildRecord(ctx, records, key)
		if err != nil {
			return nil, err
		}
		if rec == nil || rec.Image == "" || rec.ImageDigest == "" || !migrated[rec.Repo] {
			continue
		}
		if now.Sub(rec.BuiltAt) <= time.Duration(retention)*24*time.Hour {
			continue
		}
		out = append(out, prunedImage{
			what: key, image: rec.Image, digest: rec.ImageDigest, since: rec.BuiltAt, record: key,
		})
	}
	return out, nil
}

// recordKeys are the build records of every repository's image in the runs
// bucket, sorted: builds/<slug>/<workflow>/image.json and nothing else under
// builds/ (the lock and the catalog's Dockerfiles live there too).
func recordKeys(ctx context.Context, records *blobx.Bucket) ([]string, error) {
	it := records.Bucket.List(&blob.ListOptions{Prefix: "builds/"})
	var out []string
	for {
		obj, err := it.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("listing builds/ in the runs bucket: %w", err)
		}
		if !strings.HasSuffix(obj.Key, "/image.json") {
			continue
		}
		out = append(out, obj.Key)
	}
	slices.Sort(out)
	return out, nil
}

// readStoredBuildRecord reads one build record out of the runs bucket: nil
// when it is not there or does not parse, since a record this release cannot
// read is nothing prune acts on.
func readStoredBuildRecord(ctx context.Context, records *blobx.Bucket, key string) (*imagecheck.Record, error) {
	data, _, err := records.ReadStrict(ctx, key)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("reading %s: %w", key, err)
	}
	rec, err := imagecheck.ParseRecord(data)
	if err != nil {
		return nil, nil
	}
	return rec, nil
}

// deleteBucketObject removes one object, generation-matched so that a writer
// that changed it since is not overwritten (§3.4's rule, blobx.DeleteIf).
func deleteBucketObject(ctx context.Context, records *blobx.Bucket, key string) error {
	data, gen, err := records.ReadStrict(ctx, key)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("reading %s: %w", key, err)
	}
	return records.DeleteIf(ctx, key, gen, data)
}

// dropLockEntries removes the pruned keys from the lock in one write, by
// §3.4's create-or-replace rule (imagecheck.Update). The plan re-checks each
// key's eligibility against the lock as it is re-read, so a repository a
// refresh has just placed on one keeps its image: nothing is removed from a
// job that has moved onto it in the meantime.
func dropLockEntries(ctx context.Context, records *blobx.Bucket, rows []prunedImage) error {
	keys := map[string]bool{}
	for _, r := range rows {
		if r.record == "" {
			keys[r.what] = true
		}
	}
	if len(keys) == 0 {
		return nil
	}
	return imagecheck.Update(ctx, records, func(l *imagecheck.Lock) (*imagecheck.Lock, error) {
		for key := range keys {
			if img, ok := l.Images[key]; ok && len(img.Jobs) > 0 {
				continue
			}
			delete(l.Images, key)
		}
		return l, nil
	})
}
