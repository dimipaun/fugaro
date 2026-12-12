package cli

import (
	"context"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// nodePolicy is the project's published node for a caller that resolves a
// secret ID rather than converging: this run's own memoized read
// (policyReadOnce), mapped as the specs map it (repoPolicyInput). Nil is
// every state in which this machine read no node -- the install has no budget
// backend to hold one, or the read failed -- which is what a caller must fall
// back to the local config on, and never "the project published nothing".
func nodePolicy(ctx context.Context, p *policyReadOnce, lc *localcfg.Config) *projectpolicy.Policy {
	node, found, err := p.read(ctx, lc)
	return repoPolicyInput(lc, node, found, err)
}
