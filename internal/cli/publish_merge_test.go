package cli

//fugaro:labels project,update

import (
	"maps"
	"testing"
)

func TestMergeEntriesKeepsOtherMachinesAndRemovesOwn(t *testing.T) {
	m := func(kv ...string) map[string]string {
		out := map[string]string{}
		for i := 0; i < len(kv); i += 2 {
			out[kv[i]] = kv[i+1]
		}
		return out
	}
	for _, c := range []struct {
		name                 string
		own, node, base, now map[string]string
		behind, nodeWins     bool
		listed               bool
		want                 map[string]string
		kept                 int
	}{
		{"another machine's entry stays", m("a", "1"), m("b", "2"), nil, m("b", "2"), false, false, false, m("a", "1", "b", "2"), 1},
		{"not in the project config", m("a", "1"), m("b", "2"), nil, nil, false, false, false, m("a", "1", "b", "2"), 1},
		{"listed, not in the project config", m("a", "1"), m("b", "2"), nil, nil, false, false, true, m("a", "1"), 0},
		{"removed here", m("a", "1"), m("a", "1", "b", "2"), m("a", "1", "b", "2"), m("a", "1", "b", "2"), false, false, false, m("a", "1"), 0},
		{"removed here, config published by an earlier run", m("a", "1"), m("a", "1", "b", "2"), m("a", "1"), m("a", "1"), false, false, false, m("a", "1", "b", "2"), 1},
		{"changed here", m("a", "3"), m("a", "1"), m("a", "1"), m("a", "1"), false, false, false, m("a", "3"), 0},
		{"behind, untouched", m("a", "1"), m("a", "2"), m("a", "1"), m("a", "2"), true, false, false, m("a", "2"), 0},
		{"behind, node wins", m("a", "3"), m("a", "2"), m("a", "1"), m("a", "2"), true, true, false, m("a", "2"), 0},
		{"behind, removed elsewhere", m("a", "1", "c", "1"), nil, m("a", "1"), nil, true, true, false, m("c", "1"), 0},
		{"written empty", m(), m("a", "1", "b", "2"), m("a", "1"), m("a", "1", "b", "2"), false, false, false, m("b", "2"), 1},
	} {
		got, n := mergeEntries(c.own, c.node, c.base, c.now, c.behind, c.nodeWins, c.listed)
		if !maps.Equal(got, c.want) || n != c.kept {
			t.Errorf("%s: got %v (%d unnamed), want %v (%d)", c.name, got, n, c.want, c.kept)
		}
	}
}
