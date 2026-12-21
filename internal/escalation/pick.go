package escalation

import (
	"cmp"
	"slices"
	"sort"
)

// Pick is how rung 2 chooses its engine from the catalog's strengths
// (docs/grade-engines, D4572): the next strength above the run's own engine,
// or the highest. It names no engine itself, so the answer is a pure function
// of the catalog, the run's engine and the pick (D4578).
type Pick string

const (
	// Next is the next strength above the run's own engine: poc, startup and
	// pro.
	Next Pick = "next"
	// Highest is the catalog's highest strength: critical, hotfix and a
	// critical-path item.
	Highest Pick = "highest"
)

// Picks is the whole vocabulary. It is closed, the way Rungs is.
var Picks = []Pick{Next, Highest}

// KnownPick reports whether p is one of Picks. The zero Pick is not.
func KnownPick(p Pick) bool { return slices.Contains(Picks, p) }

// PickEngine answers the engine rung 2 runs on (D4572, D4573). strengths holds
// only the engines that have one; current is the run's own engine, "" for
// none. A run with no engine, or one with no strength, starts below the
// lowest: Next takes the lowest and Highest the highest. Nothing above the
// current engine, or no strength at all, answers false: the rung refuses and
// asks a person.
func PickEngine(strengths map[string]int, current string, p Pick) (string, bool) {
	if !KnownPick(p) || len(strengths) == 0 {
		return "", false
	}
	names := make([]string, 0, len(strengths))
	for n := range strengths {
		names = append(names, n)
	}
	// Ties are broken by name so the same catalog always answers the same engine.
	sort.Slice(names, func(i, j int) bool {
		if a, b := strengths[names[i]], strengths[names[j]]; a != b {
			return a < b
		}
		return names[i] < names[j]
	})
	base, has := strengths[current]
	if p == Highest {
		top := strengths[names[len(names)-1]]
		if has && top <= base {
			return "", false
		}
		i, _ := slices.BinarySearchFunc(names, top, func(n string, s int) int { return cmp.Compare(strengths[n], s) })
		return names[i], true
	}
	for _, n := range names {
		if !has || strengths[n] > base {
			return n, true
		}
	}
	return "", false
}
