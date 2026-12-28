package cli

import (
	"context"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// settleVertex says so when this run takes Vertex away: it is on only where a
// `repos.*.vertex: true` or a route names it, never because the installation's
// state already holds it (#6967). The node is read first, since it may be the
// only place a route is written; a node that cannot be read removes nothing.
func (e *initEngine) settleVertex(ctx context.Context) {
	r := e.r
	if e.lc == nil || r.o.forget || r.o.configOnly || e.createsInstallation() || e.spec.EnableVertex || e.lc.UsesVertex() {
		return
	}
	held, err := infra.InstallationHoldsVertex(ctx, e.c, e.spec.StateBucket)
	if err != nil {
		r.warn("the state could not be read: Vertex AI stays on only with repos.*.vertex: true or a route to it")
		return
	}
	if !held {
		return
	}
	p, _, err := r.policyMemo().read(ctx, e.lc)
	if err != nil && !olderPolicyNode(err) {
		r.o.vertexUnknown = true
		r.warn("Vertex AI left on: the published policy could not be read, so its routes are unknown")
	} else if p != nil {
		r.o.publishedPolicy = p
	}
	next, err := installOptions(r.o, e.lc)
	if err != nil {
		return // the stage that builds the spec reports it
	}
	e.spec.EnableVertex, e.spec.ProfileJobs = next.EnableVertex, next.ProfileJobs
	if !next.EnableVertex {
		r.note("Vertex AI is turned off: set repos.<repo>.vertex: true or route a model to it to keep it")
	}
}

// publishedPolicyNamesVertex reports whether the published policy routes any
// model to Vertex, whatever repository a source admits. It is read where this
// machine's own file holds no table, so nothing else states the route (#7138).
//
// The pools are the node's whole set (RoutingPools) and not the key's own
// list: a chain through a pool reaches Vertex wherever the pool is declared,
// and `craft_pools` is where a reader resolves a pool source — the key's list
// alone is a route this reader would miss, which is the lost role all over
// again.
func publishedPolicyNamesVertex(node *projectpolicy.Policy) bool {
	if node == nil || node.ModelRouting == nil {
		return false
	}
	return infra.ChainsNameVertex(&localcfg.Config{
		ModelRouting: node.ModelRouting.Entries,
		Pools:        node.RoutingPools(),
		Credentials:  node.CraftCredentials,
	})
}

// createsInstallation is whether this run stands the installation up rather
// than converging one that is there: the first run of `fugaro setup`, which
// has no state bucket to read and no Vertex record to keep. It is the negation
// of convergesAnInstallation's subject and not that predicate itself: a run
// that converges an installation without being `fugaro update` — `fugaro
// apply`, `project repos add`, `accounts add` — plans the installation root
// too, and its plan drops the credentials service's Vertex role exactly as
// update's would (#7084).
func (e *initEngine) createsInstallation() bool {
	return e.r.o.createProject || e.r.o.setupCreates(e.firstRun())
}
