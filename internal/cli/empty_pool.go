package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
)

// emptyPoolHold is why an empty pool may not reach the published policy yet, ""
// when it may: a reader of an older release refuses the whole policy (D5124),
// and the readers are the ones effortHold already asks about.
func emptyPoolHold(ctx context.Context, lc *localcfg.Config) string {
	return effortHold(ctx, &imagesStage{e: &initEngine{lc: lc, r: &initRun{o: &initOptions{}, w: io.Discard}}})
}

// emptyPoolWarnings are D5133's lines for the shared pools the edit from before
// to after empties: where each route's runs go now. The routes are after's, or
// the published node's where it states none.
func emptyPoolWarnings(before, after *localcfg.Config, node *projectpolicy.Policy) []string {
	table := after.ModelRouting
	if len(table) == 0 && node != nil && node.ModelRouting != nil {
		table = node.ModelRouting.Entries
	}
	empty := func(name string) bool {
		if p, ok := accountsPoolOf(after, name); ok {
			return len(p.Members) == 0
		}
		p, ok := accountsPoolOf(&localcfg.Config{Pools: craftPoolsOf(node)}, name)
		return ok && len(p.Members) == 0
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
					if next := nextSources(e.Chain, i, empty); next != "" {
						line = fmt.Sprintf("pool %s is empty: %s now uses %s", name, model, next)
					}
				case s.Kind == routing.KindLauncherPool:
					line = fmt.Sprintf("runs served from %s by designation have no source left for %s", name, model)
					if next := nextSources(e.Chain, i, empty); next != "" {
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
func nextSources(chain []routing.Source, i int, empty func(string) bool) string {
	for _, rest := range [][]routing.Source{chain[i+1:], chain[:i]} {
		var names []string
		for _, s := range rest {
			switch s.Kind {
			case routing.KindLauncherPool:
				names = append(names, "the launcher's pool")
				continue
			case routing.KindPool:
				if empty(s.Pool) {
					continue
				}
				names = append(names, "pool "+pluginwire.Printable(s.Pool))
			default:
				// A key source that admits no repository serves nobody.
				if len(s.Admit) == 0 {
					continue
				}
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
