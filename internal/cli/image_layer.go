package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// resolveForBuildFile re-resolves the checkout's fugaro.yaml at root strictly,
// against lc (decision L16: a billable Cloud Build submission, same as
// fugaro image build's own), for the converge's first builds and fugaro
// image refresh's rebuilds. Both lead here from an earlier, lenient,
// flag-blind read (loadCheckoutConfigAt, read with lc==nil before lc
// itself was even loaded): reusing that cfg could silently send the build
// with no layer (an unreadable bucket) or a stale one (lc==nil forces
// findLayer's offline, cache-only mode even when the bucket is reachable),
// which the layer copy would then write over the repository's copy,
// undoing fugaro config publish.
//
// It returns the resolution beside the config: the repository's spec is
// computed from it, and the spec's base branch needs the file's own answer for
// git.base_branch, which a resolved config does not carry
// (infra.Inputs.FileSetsBaseBranch).
func resolveForBuildFile(ctx context.Context, root string, lc *localcfg.Config) (resolvedFile, error) {
	_, rf, err := loadCheckoutResolved(ctx, root, lc, layerOptions{})
	return rf, err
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
