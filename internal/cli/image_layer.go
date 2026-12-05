package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// layerSHAOf is the sum of the project layer cfg was resolved over, "" for
// none: what a build of it is submitted with.
func layerSHAOf(cfg *config.Config) string {
	if cfg == nil || cfg.Layer == nil {
		return ""
	}
	return cfg.Layer.SHA256
}

// resolveForBuild re-resolves the checkout's fugaro.yaml at root strictly,
// against lc (decision L16: a billable Cloud Build submission, same as
// fugaro image build's own), for the converge's first builds and fugaro
// image refresh's rebuilds. Both lead here from an earlier, lenient,
// flag-blind read (loadCheckoutConfigAt, read with lc==nil before lc
// itself was even loaded): reusing that cfg could silently send the build
// with no layer (an unreadable bucket) or a stale one (lc==nil forces
// findLayer's offline, cache-only mode even when the bucket is reachable),
// which prepareLayerCopy would then write over the repository's copy,
// undoing fugaro config publish.
func resolveForBuild(ctx context.Context, root string, lc *localcfg.Config) (*config.Config, error) {
	rf, err := resolveForBuildFile(ctx, root, lc)
	return rf.Cfg, err
}

// resolveForBuildFile is resolveForBuild with the resolution beside the
// config: the repository's spec is computed from it, and the spec's base
// branch needs the file's own answer for git.base_branch, which a resolved
// config does not carry (infra.Inputs.FileSetsBaseBranch).
func resolveForBuildFile(ctx context.Context, root string, lc *localcfg.Config) (resolvedFile, error) {
	_, rf, err := loadCheckoutResolved(ctx, root, lc, layerOptions{})
	return rf, err
}

// baseImagePredatesLayer reports whether base is a release reference
// (one of config.Bases, baseRefReleaseRE) older than layeredSince (0.6.0):
// its own fugaro renders with no project layer at all, so it does not
// recognize the render step's hidden --layer-bucket/--layer-slug/
// --layer-sha256 flags (an old fugaro would refuse them as unknown). A
// custom or dev base (no match) is assumed current. release is the
// matched release ("" when base doesn't match at all), for a refusal
// message.
func baseImagePredatesLayer(base string) (release string, predates bool) {
	return baseImagePredates(base, layeredSince)
}

// baseImagePredates reports whether base is a release reference (one of
// config.Bases, baseRefReleaseRE) older than since. release is the matched
// release ("" when base doesn't match at all), for a refusal message; a
// custom or dev base, an unreadable version and an empty one are all assumed
// current (CLAUDE.md, "Unknown is not older").
func baseImagePredates(base, since string) (release string, predates bool) {
	m := baseRefReleaseRE.FindStringSubmatch(base)
	if m == nil {
		return "", false
	}
	return m[2], imagePredates(m[2], since)
}

// buildServedSince is the first fugaro release whose credential step reads
// FUGARO_CREDENTIALS_SERVICE_URL and fetches the build's git credential and
// the workflow's build secrets from the installation's credentials service
// (B4.5, D2076/D2077, docs/releases/v0.27.0.md). The binary that runs that
// step is the BASE image's own fugaro — images/derived/cloudbuild.yaml runs
// it inside the base image — so a served build on an older base fails at that
// step: that binary ignores the address, and the served request mounts no
// secret for it to fall back to (internal/backend/gcp's BuildSpec.served
// leaves availableSecrets and secretEnv empty).
//
// It names 0.27.0, the release that carries the fetch; docs/release.md's
// Before-you-tag list verifies the *Since constants against the release cut.
const buildServedSince = "0.27.0"

// refuseServedOnOldBase refuses a build the credentials service serves whose
// base image's fugaro predates buildServedSince, before anything is
// submitted: the failure would be at the build's credential step, minutes and
// a build-minute after the submission. A build the service does not serve,
// and a base whose release cannot be read, are not judged.
func refuseServedOnOldBase(base, serviceURL string) error {
	if !gcp.ServedByCredentialsService(serviceURL) {
		return nil
	}
	release, predates := baseImagePredates(base, buildServedSince)
	if !predates {
		return nil
	}
	return userErr("this fugaro %s serves the build's credentials from the installation's service, and the base image %s (release %s) predates that fetch (fugaro %s or later): the build would fail at its credential step. Rebuild the base image with fugaro update --base %s",
		Version, pluginwire.Printable(base), release, buildServedSince, config.BaseKind)
}

// prepareLayerCopy makes the repository's copy hold the layer a build is
// about to resolve against (decision L6) and returns its sum for the
// build. A layer needs a base whose fugaro renders with it (layeredSince):
// an older release base is refused before anything is written. Callers
// call it only with a layer; a build without one never touches a copy
// (to retire a layer, publish one with no defaults and no profiles).
func prepareLayerCopy(ctx context.Context, b *blobx.Bucket, slug string, l *config.ProjectLayer, base string) (string, error) {
	if release, predates := baseImagePredatesLayer(base); predates {
		return "", userErr("the project layer needs a base image whose fugaro reads it (fugaro %s or later), but this build starts from %s, release %s: run fugaro image refresh in the checkout, in your own terminal window",
			layeredSince, pluginwire.Printable(base), release)
	}
	if err := writeLayerCopy(ctx, b, slug, l.Raw); err != nil {
		return "", remote(fmt.Errorf("writing the project layer copy %s: %w", config.LayerCopyKey(slug), err))
	}
	return l.SHA256, nil
}

// readLayerCopy reads the repository's copy of the project layer for a
// Cloud Build render, as the build account, and refuses one whose sum is
// not the one the build was submitted with.
func readLayerCopy(ctx context.Context, bucketURL, slug, sha string) ([]byte, error) {
	b, err := blobx.Open(ctx, bucketURL)
	if err != nil {
		return nil, remote(err)
	}
	defer b.Close()
	key := config.LayerCopyKey(slug)
	data, _, err := b.ReadMax(ctx, key, config.LayerMaxBytes)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
		return nil, userErr("the project layer copy %s is missing: run fugaro config publish, then the build again", key)
	case err != nil:
		return nil, remote(fmt.Errorf("reading the project layer copy %s: %w", key, err))
	}
	if got := config.LayerSum(data); got != sha {
		return nil, userErr("the project layer changed while the build was queued (its copy %s has sha256 %s, the build was submitted with %s): run the build again, or run fugaro config publish if it is stale", key, got, pluginwire.Printable(sha))
	}
	return data, nil
}
