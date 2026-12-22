package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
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

// readReposCopy reads the repository's copy of the project layer for a
// Cloud Build render, as the build account.
func readReposCopy(ctx context.Context, bucketURL, slug string) ([]byte, error) {
	b, err := blobx.Open(ctx, bucketURL)
	if err != nil {
		return nil, remote(err)
	}
	defer b.Close()
	key := config.ReposCopyKey(slug)
	data, _, err := b.ReadMax(ctx, key, config.ReposMaxBytes)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
		return nil, userErr("the project layer copy %s is missing: run fugaro config publish, then the build again", key)
	case err != nil:
		return nil, remote(fmt.Errorf("reading the project layer copy %s: %w", key, err))
	}
	return data, nil
}
