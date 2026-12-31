package cli

import (
	"context"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// resolveForBuildFile re-resolves the checkout's fugaro.yaml at root strictly,
// against lc (decision L16: a billable Cloud Build submission, same as
// fugaro image build's own), for the converge's first builds and fugaro
// image refresh's rebuilds. Both lead here from an earlier, lenient,
// flag-blind read (loadCheckoutConfigAt, read with lc==nil before lc
// itself was even loaded): reusing that cfg could silently send the build
// with no layer (an unreadable bucket) or a stale one (lc==nil forces
// findLayer's offline, cache-only mode even when the bucket is reachable).
//
// It returns the resolution beside the config: the repository's spec is
// computed from it, and the spec's base branch needs the file's own answer for
// git.base_branch, which a resolved config does not carry
// (infra.Inputs.FileSetsBaseBranch).
func resolveForBuildFile(ctx context.Context, root string, lc *localcfg.Config) (resolvedFile, error) {
	_, rf, err := loadCheckoutResolved(ctx, root, lc, layerOptions{})
	return rf, err
}
