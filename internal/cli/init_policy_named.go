package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"reflect"
	"slices"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// nameOwnEdit works out what the command's own edit is, for cutToNamed: what
// the config it wrote over would have published. Anything unreadable leaves
// the publish fail-closed (#5928).
func (s *policyMigrateStage) nameOwnEdit(ctx context.Context, m *policyMigration) {
	o := s.e.r.o
	terminal := stdinIsTerminal(s.e.r.cmd.InOrStdin())
	if o.wroteOver == nil || o.wrote == nil || terminal || agentMarker(os.Getenv, terminal) != "" || m.raw == nil || !m.writesNode() {
		return
	}
	m.named, m.pool = true, o.named
	node, err := m.releaseNode()
	if err != nil {
		return
	}
	// Both sides are built from the file's bytes, so nothing a stage of this
	// run wrote into the config reads as the command's.
	build := func(data []byte) []byte {
		lc, err := localcfg.ParseAt(os.Getenv, s.e.path, data)
		if err != nil {
			return nil
		}
		lc = s.e.r.routingForPublish(lc)
		lc.SetEffortHold(effortHeldInUpdate)
		if why, _ := m.lc.EmptyPoolHold(); why != "" {
			lc.SetEmptyPoolHold(why)
		}
		old, _, err := projectpolicy.DecodeStrict(node)
		if err != nil {
			return nil
		}
		// Waiting grades go in as engines on both sides.
		if m.gradeEngines != nil {
			layerPath, _ := localcfg.ReposFile(os.Getenv, lc.Name)
			lc, _, _ = migrateGradesForPublish(lc, s.e.path, layerPath, m.raw)
		}
		lc = carryHeldRepoImages(lc, old, s.heldRepos)
		lc, _ = givePoolsOfOneTheProject(lc, old)
		body, _, _, _, err := policyNodeForPublish(ctx, lc, old, node, true, false, false, m.identities)
		if err != nil {
			return nil
		}
		return body
	}
	if m.after = build(o.wrote); m.after != nil {
		m.before = build(o.wroteOver)
	}
}

// cutToNamed narrows the write to the release's migration plus what the
// command itself changed, and says what it left out. It reports false, leaving
// m as it was, where that node raises something a classifier reads or does not
// hold together.
func (m *policyMigration) cutToNamed(w io.Writer, cause, fix string, ownerHand bool) bool {
	if m.before == nil {
		return false
	}
	base, err := m.releaseNode()
	if err != nil {
		return false
	}
	old, err := decodedNode(base)
	if err != nil {
		return false
	}
	// A node an older release wrote spells an account's list allow_repos.
	if len(old.Accounts) > 0 {
		if base, err = patchPolicyJSON(base, accountsKey, old.Accounts); err != nil {
			return false
		}
	}
	body, rest, err := ownEdit(base, m.before, m.after, m.payload(), m.pool)
	if err != nil {
		return false
	}
	pol, _, err := projectpolicy.DecodeStrict(body)
	if err != nil || pol == nil {
		return false
	}
	if m.pub != nil && m.pub.pol != nil {
		pol.SecretRuleRepos, pol.SecretRulesUnread = m.pub.pol.SecretRuleRepos, m.pub.pol.SecretRulesUnread
	}
	// Grants pass (D1542, the named one only); the classifiers keep everything
	// else they read.
	if !ownerHand && len(policyAccountWidening(old, pol)) > 0 {
		return false
	}
	if len(policyLoosening(old, pol))+len(policyFollowupWidening(old, pol))+
		len(effortWidening(old, pol))+len(craftMaxOutputWidening(old, pol)) > 0 {
		return false
	}
	m.partial = rest
	// The cut node may keep an engine the whole write dropped.
	if slices.ContainsFunc(m.enginesDropped, func(name string) bool { _, held := pol.Engines[name]; return held }) {
		m.enginesDropped, m.removalLines = nil, nil
	}
	if m.pub != nil {
		pub := *m.pub
		pub.body, pub.pol = body, pol
		m.pub = &pub
	} else {
		m.moved = body
	}
	if rest {
		fmt.Fprintf(w, "warning: only this command's change is published: %s; %s for the rest\n", cause, fix)
	}
	return true
}

// ownEdit is base with what differs between before and after: the command's
// own edit, entry by entry. A list is the node's, plus what the command adds,
// minus what it removes. What was already waiting stays out. The image members
// always follow after (D4850). rest says after holds more than body.
func ownEdit(base, before, after, whole []byte, named []*namedPool) (body []byte, rest bool, err error) {
	var docs [4]map[string]any
	for i, raw := range [][]byte{base, before, after, whole} {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if err := d.Decode(&docs[i]); err != nil {
			return nil, false, err
		}
	}
	b, was, now, all := docs[0], docs[1], docs[2], docs[3]
	// The accounts are derived: a waiting one is not the command's because the
	// command moved the repositories it would reach.
	held, _ := jsonMap(b[accountsKey])
	waiting, _ := jsonMap(was[accountsKey])
	if next, ok := now[accountsKey].(map[string]any); ok {
		for name := range waiting {
			if _, ok := held[name]; !ok {
				delete(next, name)
				delete(waiting, name)
			}
		}
	}
	var merge func(b, was, now any, depth int) any
	// list merges two or three lists as entries under their own names, so an
	// entry is one the way a map's is.
	list := func(b, was, now []any, depth int) []any {
		bids, bv := listEntries(b)
		wids, wv := listEntries(was)
		nids, nv := listEntries(now)
		vals := map[string]any{}
		for _, id := range slices.Concat(bids, wids, nids) {
			if v := merge(bv[id], wv[id], nv[id], depth+1); v != nil {
				vals[id] = v
			}
		}
		kept := func(id string) bool { _, ok := vals[id]; return ok }
		in := func(m map[string]any) func(string) bool {
			return func(id string) bool { _, ok := m[id]; return !ok }
		}
		var ids []string
		if !slices.Equal(slices.DeleteFunc(slices.Clone(wids), in(nv)), slices.DeleteFunc(slices.Clone(nids), in(wv))) {
			// The command reordered it: its order, then what only the node has.
			ids = slices.Concat(nids, slices.DeleteFunc(slices.Clone(bids), func(id string) bool { _, ok := nv[id]; return ok }))
			ids = slices.DeleteFunc(ids, func(id string) bool { return !kept(id) })
		} else {
			ids = slices.DeleteFunc(slices.Clone(bids), func(id string) bool { return !kept(id) })
			// What is new goes after its neighbour in the command's own list.
			at := 0
			for _, id := range nids {
				if i := slices.Index(ids, id); i >= 0 {
					at = i + 1
				} else if kept(id) {
					ids = slices.Insert(ids, at, id)
					at++
				} else {
					at = len(ids) // after something left out: at the end
				}
			}
		}
		out := make([]any, 0, len(ids))
		for _, id := range slices.Compact(ids) {
			out = append(out, vals[id])
		}
		return out
	}
	merge = func(b, was, now any, depth int) any {
		if reflect.DeepEqual(was, now) {
			return b
		}
		bl, ok1 := jsonList(b)
		wl, ok2 := jsonList(was)
		nl, ok3 := jsonList(now)
		if ok1 && ok2 && ok3 {
			if out := list(bl, wl, nl, depth); len(out) > 0 || b != nil {
				return out
			}
			return nil
		}
		bm, ok1 := jsonMap(b)
		wm, ok2 := jsonMap(was)
		nm, ok3 := jsonMap(now)
		if !ok1 || !ok2 || !ok3 || now == nil && depth > 1 {
			return now
		}
		out := maps.Clone(bm)
		if out == nil {
			out = map[string]any{}
		}
		keys := slices.Concat(slices.Collect(maps.Keys(wm)), slices.Collect(maps.Keys(nm)))
		for _, k := range keys {
			if v := merge(bm[k], wm[k], nm[k], depth+1); v != nil {
				out[k] = v
			} else {
				delete(out, k)
			}
		}
		if (b == nil || now == nil) && len(out) == 0 {
			return nil
		}
		return out
	}
	merged, _ := merge(b, was, now, 0).(map[string]any)
	// A provider with no allow_data_to admits every repository: a new one
	// keeps its list, the waiting entries too.
	held, _ = jsonMap(b["providers"])
	added, _ := jsonMap(merged["providers"])
	stated, _ := jsonMap(now["providers"])
	for name, v := range added {
		p, ok := v.(map[string]any)
		q, _ := stated[name].(map[string]any)
		if _, old := held[name]; ok && !old && q["allow_data_to"] != nil {
			p["allow_data_to"] = q["allow_data_to"]
		}
	}
	for _, n := range named {
		if err := n.into(b, merged, now); err != nil {
			return nil, false, err
		}
	}
	for _, k := range []string{"image_catalog", "image_map", "repo_images", "workflow_images"} {
		if v, ok := all[k]; ok {
			merged[k] = v
		} else {
			delete(merged, k)
		}
	}
	body, err = json.Marshal(merged)
	return body, !reflect.DeepEqual(merged, all), err
}

// namedPool is a pool the command line states, which of its fields, and the
// members a `pool add` names.
type namedPool struct {
	name string
	keys []string
	adds []string
}

// into takes the stated fields as written, so that one already waiting in the
// file goes too. Added members join the list of node, the document before the
// merge: the file's own list may hold others that wait, and lack one only the
// node has (D5114). A written pool the merge could not carry (the node does not
// hold it, the file already did) is an error: publishing the rest would read
// as success.
func (n *namedPool) into(node, merged, now map[string]any) error {
	if n == nil {
		return nil
	}
	find := func(doc map[string]any, path []string) map[string]any {
		var v any = doc
		for _, k := range path {
			m, _ := v.(map[string]any)
			v = m[k]
		}
		l, _ := v.([]any)
		for _, e := range l {
			if m, ok := e.(map[string]any); ok && m["name"] == n.name {
				return m
			}
		}
		return nil
	}
	for _, path := range [][]string{{"craft_pools"}, {"model_routing", "pools"}} {
		have, want := find(merged, path), find(now, path)
		if want == nil {
			continue
		}
		if have == nil {
			return fmt.Errorf("the published policy does not hold pool %s yet", n.name)
		}
		if l, ok := have["members"].([]any); ok && len(l) == 0 {
			delete(have, "members") // an empty pool has no key (D5134)
		}
		for _, k := range n.keys {
			if v, ok := want[k]; ok {
				have[k] = v
			} else if k == "members" {
				delete(have, k) // an empty pool has no key (D5134)
			}
		}
		if len(n.adds) > 0 {
			held := find(node, path)
			members, _ := jsonList(held["members"])
			members = slices.Clone(members)
			for _, m := range n.adds {
				if !slices.Contains(members, any(m)) {
					members = append(members, m)
				}
			}
			have["members"] = members
			// The file may be new to the pool and state no strategy, which the
			// merge reads as one taken away.
			if s, ok := held["strategy"]; ok && !slices.Contains(n.keys, "strategy") {
				have["strategy"] = s
			}
		}
	}
	return nil
}

// jsonList reads v as a list, an absent one as empty.
func jsonList(v any) ([]any, bool) {
	if v == nil {
		return nil, true
	}
	l, ok := v.([]any)
	return l, ok
}

// listEntries names each entry of a list: a routing entry by its match, a
// named one by its name, anything else by its value, a chain source without
// its admit list, so that an edited one is not a new one.
func listEntries(l []any) (ids []string, vals map[string]any) {
	vals = map[string]any{}
	for _, v := range l {
		id := jsonText(v)
		if m, ok := v.(map[string]any); ok {
			source := maps.Clone(m)
			delete(source, "admit")
			id = jsonText(source)
			for _, k := range []string{"match", "name"} {
				if n, ok := m[k].(string); ok {
					id = k + "=" + n
					break
				}
			}
		}
		if _, ok := vals[id]; !ok {
			ids = append(ids, id)
		}
		vals[id] = v
	}
	return ids, vals
}

// jsonMap reads v as a JSON object, an absent one as empty.
func jsonMap(v any) (map[string]any, bool) {
	if v == nil {
		return map[string]any{}, true
	}
	m, ok := v.(map[string]any)
	return m, ok
}
