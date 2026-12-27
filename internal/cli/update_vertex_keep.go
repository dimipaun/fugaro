package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// keepVertex records Vertex for a project that relied on the default this
// release drops (#6672): no routing table and no record, while the
// installation's own state holds Vertex. The state cannot say whether anyone
// chose it, so it stays on. It runs before any plan, because a plan made
// without the record destroys the credentials service's Vertex role.
//
// A state that has ALREADY lost the role is restored the same way where the
// published policy still routes a model to Vertex (#7138): the node is what the
// runs and the credentials service are served by, so it is a record that the
// installation needs the API and the role, and update reads it already
// (settlePublishedCatalog). Nothing else here records the need, so where no
// table, no record and no policy names Vertex, nothing is turned back on.
//
// Only a run that CREATES the installation is skipped (createsInstallation):
// it has no state to read and nothing to keep. Every other run here converges
// an installation that is already there and plans its root, `fugaro apply` and
// `project repos add` included, so each of them must keep the Vertex the state
// holds before its plan can drop it (#7084).
func (e *initEngine) keepVertex(ctx context.Context) error {
	r := e.r
	if e.lc == nil || r.o.forget || r.o.configOnly || e.createsInstallation() ||
		len(e.lc.ModelRouting) > 0 || e.spec.EnableVertex {
		return nil
	}
	held, err := infra.InstallationHoldsVertex(ctx, e.c, e.spec.StateBucket)
	if err != nil {
		return remote(fmt.Errorf("nothing was changed: the state bucket could not be read, so whether this installation uses Vertex AI is unknown: %w", err))
	}
	if !held && !publishedPolicyNamesVertex(r.o.publishedPolicy) {
		return nil
	}
	if !r.o.planOnly && len(e.lc.Repos) > 0 {
		if err := e.recordVertex(); err != nil {
			return err
		}
	}
	e.lc.Repos = withVertex(e.lc.Repos)
	r.o.keepVertex = true
	next, err := installOptions(r.o, e.lc)
	if err != nil {
		return err
	}
	e.spec.EnableVertex, e.spec.ProfileJobs = true, next.ProfileJobs
	if held {
		r.note("Vertex AI stays on: this installation already has it")
	} else {
		r.note("Vertex AI is back on: the published policy still routes to it")
	}
	return nil
}

// publishedPolicyNamesVertex reports whether the published policy routes any
// model to Vertex, the installation-wide question the node's own table answers
// whatever repository a source admits (ChainSourceServes admits every one). It
// is read where this machine's own file holds no table — the run is not
// migrated, so the file records no route and nothing else states the need — and
// it is what tells a run that has lost the Vertex role to restore it (#7138).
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

// recordVertex writes the record into the file now: a later stage builds on the
// file's bytes and would drop one held only in memory.
func (e *initEngine) recordVertex() error {
	if e.path == "" {
		return nil
	}
	old, err := localcfg.ReadConfigFile(e.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // a new machine: the installation stage writes the file whole
	}
	if err != nil {
		return userErr("reading %s: %v", e.path, err)
	}
	next, err := localcfg.ParseJoined(old)
	if err != nil {
		return userErr("reading %s: %v", e.path, err)
	}
	next.Repos = withVertex(next.Repos)
	if err := e.r.writeLocalConfig(next, e.path, old, true); err != nil {
		return err
	}
	if e.old, err = localcfg.ReadConfigFile(e.path); err != nil {
		return userErr("reading %s: %v", e.path, err)
	}
	return nil
}

func withVertex(repos map[string]localcfg.Repo) map[string]localcfg.Repo {
	out := maps.Clone(repos)
	for name, repo := range out {
		repo.Vertex = true
		out[name] = repo
	}
	return out
}
