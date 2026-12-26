package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
)

// emptyPoolHold is why an empty pool may not reach the published policy yet, ""
// when it may: a reader of an older release refuses the whole policy (D5124),
// and the readers are the ones effortHold already asks about. A var for tests:
// a test binary is a development build, which always holds.
var emptyPoolHold = func(ctx context.Context, lc *localcfg.Config) string {
	return effortHold(ctx, &imagesStage{e: &initEngine{lc: lc, r: &initRun{o: &initOptions{}, w: io.Discard}}})
}

// decideEmptyPoolHold is decideEffortHold for an empty pool: every door but the
// update's policy stage asks. A config with no empty pool never reads the cloud.
func decideEmptyPoolHold(ctx context.Context, lc *localcfg.Config) {
	if _, decided := lc.EmptyPoolHold(); decided {
		return
	}
	why := ""
	if slices.ContainsFunc(lc.Pools, func(p config.Pool) bool { return len(p.Members) == 0 }) {
		why = emptyPoolHold(ctx, lc)
	}
	lc.SetEmptyPoolHold(why)
}

// emptyPoolWarnings are D5133's lines for the shared pools the edit from before
// to after empties: where each route's runs go now. The routes are after's, or
// the published node's where it states none.
func emptyPoolWarnings(before, after *localcfg.Config, node *projectpolicy.Policy) []string {
	table := after.ModelRouting
	if len(table) == 0 && node != nil && node.ModelRouting != nil {
		table = node.ModelRouting.Entries
	}
	// A pool of the config, else of the node, with the credentials that type it.
	find := func(name string) (config.Pool, []config.Credential, bool) {
		if p, ok := accountsPoolOf(after, name); ok {
			return p, after.Credentials, true
		}
		p, ok := accountsPoolOf(&localcfg.Config{Pools: craftPoolsOf(node)}, name)
		return p, craftCredentialsOf(node), ok
	}
	var lines []string
	for _, p := range after.Pools {
		had, ok := accountsPoolOf(before, p.Name)
		if len(p.Members) > 0 || !ok || len(had.Members) == 0 {
			continue
		}
		name := pluginwire.Printable(p.Name)
		for _, e := range table {
			model := pluginwire.Printable(e.Match)
			for i, s := range e.Chain {
				var line string
				switch {
				case s.Kind == routing.KindPool && s.Pool == p.Name:
					line = fmt.Sprintf("pool %s is empty: no source is left for %s", name, model)
					if next := nextSources(e.Chain, i, find); next != "" {
						line = fmt.Sprintf("pool %s is empty: %s now uses %s", name, model, next)
					}
				case s.Kind == routing.KindLauncherPool:
					line = fmt.Sprintf("runs served from %s by designation have no source left for %s", name, model)
					if next := nextSources(e.Chain, i, find); next != "" {
						line = fmt.Sprintf("runs served from %s by designation now use %s", name, next)
					}
				default:
					continue
				}
				if !slices.Contains(lines, line) {
					lines = append(lines, line)
				}
			}
		}
	}
	return lines
}

// nextSources names where a route goes without chain[i]: the sources after it,
// else those before it. It reads on past a launcher's pool, which a launcher may
// not have, so a move to a paid key is never left unsaid.
func nextSources(chain []routing.Source, i int, find func(string) (config.Pool, []config.Credential, bool)) string {
	for _, rest := range [][]routing.Source{chain[i+1:], chain[:i]} {
		var names []string
		for _, s := range rest {
			switch s.Kind {
			case routing.KindLauncherPool:
				names = append(names, "the launcher's pool")
				continue
			case routing.KindPool:
				p, creds, ok := find(s.Pool)
				if ok && len(p.Members) == 0 {
					continue
				}
				name := "pool " + pluginwire.Printable(s.Pool)
				// One member that is not a subscription makes the pool paid.
				if slices.ContainsFunc(config.PoolMembers(p, creds), func(m config.PoolMember) bool { return m.Type != config.CredentialTypeClaudeOAuth }) {
					name += " (paid)"
				}
				names = append(names, name)
			default:
				what := "Vertex"
				if s.Kind != routing.KindVertex {
					what = doctorRoutingCredentialName(s)
				}
				names = append(names, what+" (paid)")
			}
			break
		}
		if len(names) > 0 {
			return strings.Join(names, ", then ")
		}
	}
	return ""
}
