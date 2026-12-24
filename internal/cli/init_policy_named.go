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
	if o.wroteOver == nil || terminal || agentMarker(os.Getenv, terminal) != "" || m.raw == nil || !m.writesNode() {
		return
	}
	lc, err := localcfg.ParseAt(os.Getenv, s.e.path, o.wroteOver)
	if err != nil {
		return
	}
	// An address this run wrote into the config itself is not the command's.
	if s.e.r.verifierDerived {
		lc.VerifierAccounts = s.e.lc.VerifierAccounts
	}
	lc = s.e.r.routingForPublish(lc)
	lc.SetEffortHold(effortHeldInUpdate)
	// Built whether or not that config stated anything new, so that what it
	// derives never reads as the command's.
	node, err := m.releaseNode()
	if err != nil {
		return
	}
	old, _, err := projectpolicy.DecodeStrict(node)
	if err != nil {
		return
	}
	// Grades that were already waiting go in as engines on both sides.
	if m.gradeEngines != nil {
		layerPath, _ := localcfg.ReposFile(os.Getenv, lc.Name)
		lc, _, _ = migrateGradesForPublish(lc, s.e.path, layerPath, m.raw)
	}
	lc = carryHeldRepoImages(lc, old, s.heldRepos)
	lc, _ = givePoolsOfOneTheProject(lc, old)
	body, _, _, _, err := policyNodeForPublish(ctx, lc, old, node, true, false, false, m.identities)
	if err != nil {
		return
	}
	m.before = body
}

// cutToNamed narrows the write to the release's migration plus what the
// command itself changed, and says what it left out. It reports false, leaving
// m as it was, where that node raises something a classifier reads or does not
// hold together.
func (m *policyMigration) cutToNamed(w io.Writer, cause, fix string) bool {
	if m.before == nil {
		return false
	}
	base, err := m.releaseNode()
	if err != nil {
		return false
	}
	body, rest, err := ownEdit(base, m.before, m.payload())
	if err != nil {
		return false
	}
	old, err := decodedNode(base)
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
	if len(policyLoosening(old, pol))+len(policyAccountWidening(old, pol))+len(policyFollowupWidening(old, pol))+
		len(effortWidening(old, pol))+len(craftMaxOutputWidening(old, pol)) > 0 {
		return false
	}
	m.partial = rest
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
func ownEdit(base, before, after []byte) (body []byte, rest bool, err error) {
	var docs [3]map[string]any
	for i, raw := range [][]byte{base, before, after} {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if err := d.Decode(&docs[i]); err != nil {
			return nil, false, err
		}
	}
	b, was, now := docs[0], docs[1], docs[2]
	var merge func(b, was, now any, depth int, whole bool) any
	// list merges two or three lists as entries under their own names, so an
	// entry is one the way a map's is.
	list := func(b, was, now []any, depth int) []any {
		bids, bv := listEntries(b)
		wids, wv := listEntries(was)
		nids, nv := listEntries(now)
		vals := map[string]any{}
		for _, id := range slices.Concat(bids, wids, nids) {
			if v := merge(bv[id], wv[id], nv[id], depth+1, false); v != nil {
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
	merge = func(b, was, now any, depth int, whole bool) any {
		if reflect.DeepEqual(was, now) {
			// In a new entry, what was waiting comes along, but never a list:
			// its items are grants nobody named.
			if _, l := now.([]any); whole && !l {
				if m, ok := now.(map[string]any); !ok {
					return now
				} else if len(m) == 0 {
					return m
				}
			} else {
				return b
			}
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
		if !ok1 || !ok2 || !ok3 || now == nil && depth > 0 {
			return now
		}
		// An entry the node does not hold yet goes whole: half of one does
		// not hold together. Its lists the command edited are still merged.
		whole = whole || b == nil && depth > 1
		out := maps.Clone(bm)
		if out == nil {
			out = map[string]any{}
		}
		keys := slices.Concat(slices.Collect(maps.Keys(wm)), slices.Collect(maps.Keys(nm)))
		for _, k := range keys {
			if v := merge(bm[k], wm[k], nm[k], depth+1, whole); v != nil {
				out[k] = v
			} else {
				delete(out, k)
			}
		}
		if b == nil && len(out) == 0 {
			return nil
		}
		return out
	}
	merged, _ := merge(b, was, now, 0, false).(map[string]any)
	for _, k := range []string{"image_catalog", "image_map", "repo_images", "workflow_images"} {
		if v, ok := now[k]; ok {
			merged[k] = v
		} else {
			delete(merged, k)
		}
	}
	body, err = json.Marshal(merged)
	return body, !reflect.DeepEqual(merged, now), err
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
// named one by its name, anything else by its value.
func listEntries(l []any) (ids []string, vals map[string]any) {
	vals = map[string]any{}
	for _, v := range l {
		id := jsonText(v)
		if m, ok := v.(map[string]any); ok {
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
