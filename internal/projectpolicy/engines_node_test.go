package projectpolicy

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// enginesNode is a node at this version carrying the project's engines: a
// catalog of `small` and `large` — the second extending the first — and the
// project's own picks from it, a default, a repository entry and an area rule.
func enginesNode() []byte {
	return []byte(`{"version": ` + itoa(Version) + `, "budget": {"mode": "observe"},` +
		`"engines": {` +
		`"small": {"description": "cheap", "crafts": {"coder": {"model": "vendor/model-a"}, "senior-review": {"model": "vendor/model-b"}}},` +
		`"large": {"extends": "small", "crafts": {"coder": {"model": "vendor/model-c"}}}},` +
		`"engine": {"default": "small", "repos": {"acme/app": "large"},` +
		`"areas": [{"name": "payments", "match": "payments/**", "engine": "large"}]}}`)
}

// TestPolicyNodeCarriesEngines: the two members task T2 publishes and tasks T4
// and T5 read decode whole — the catalog by name, each engine's description,
// its extends and its craft models, and the project's picks: the default, the
// repository entries and the area rules in file order.
func TestPolicyNodeCarriesEngines(t *testing.T) {
	p, found, err := Decode(enginesNode())
	if err != nil || !found || p == nil {
		t.Fatalf("Decode = (%v, %v, %v), want the node read", p, found, err)
	}
	if len(p.UnknownKeys) != 0 {
		t.Errorf("UnknownKeys = %v, want none: engines and engine are keys this Fugaro reads", p.UnknownKeys)
	}
	if len(p.Engines) != 2 {
		t.Fatalf("Engines = %+v, want the catalog's two engines", p.Engines)
	}
	if got := p.Engines["small"].Description; got != "cheap" {
		t.Errorf("engines.small.description = %q, want cheap", got)
	}
	if got := p.Engines["small"].Crafts["coder"].Model; got != "vendor/model-a" {
		t.Errorf("engines.small.crafts.coder.model = %q, want vendor/model-a", got)
	}
	if got := p.Engines["large"].Extends; got != "small" {
		t.Errorf("engines.large.extends = %q, want small", got)
	}
	if p.Engine == nil {
		t.Fatal("Engine = nil, want the project's picks")
	}
	if got := p.Engine.Default; got != "small" {
		t.Errorf("engine.default = %q, want small", got)
	}
	if got := p.Engine.Repos["acme/app"]; got != "large" {
		t.Errorf("engine.repos[acme/app] = %q, want large", got)
	}
	if len(p.Engine.Areas) != 1 || p.Engine.Areas[0].Name != "payments" || p.Engine.Areas[0].Match != "payments/**" || p.Engine.Areas[0].Engine != "large" {
		t.Errorf("engine.areas = %+v, want the payments rule on large", p.Engine.Areas)
	}

	// The member a publisher writes is the member a reader reads back.
	out, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"engines"`) || !strings.Contains(string(out), `"engine"`) {
		t.Errorf("the written node names no engines member:\n%s", out)
	}
	// The node's members are spelled the way the layer's schema spells them,
	// never with the Go field name the decoder would otherwise write.
	for _, key := range []string{`"description"`, `"extends"`, `"crafts"`, `"default"`, `"repos"`, `"areas"`, `"match"`} {
		if !strings.Contains(string(out), key) {
			t.Errorf("the written node does not spell %s:\n%s", key, out)
		}
	}
	back, _, err := Decode(out)
	if err != nil || back == nil {
		t.Fatalf("the node this reader writes does not decode again: %v\n%s", err, out)
	}
	if got := back.Engines["small"].Crafts["senior-review"].Model; got != "vendor/model-b" {
		t.Errorf("the round trip lost a craft model: %q\n%s", got, out)
	}
	if !reflect.DeepEqual(back.Engine.Areas, p.Engine.Areas) {
		t.Errorf("the round trip lost an area: %+v, want %+v", back.Engine.Areas, p.Engine.Areas)
	}
}

// TestPolicyNodeWithoutEnginesReads: a node that names no engine — every node a
// project published before the key existed — reads exactly as it did and writes
// no member for it, an empty block is the same answer as no member, and a reader
// of the release behind skips both keys and keeps the rest of the policy in
// force (P8, D4133: no policy Version moves for them).
func TestPolicyNodeWithoutEnginesReads(t *testing.T) {
	p, found, err := Decode([]byte(`{"version": ` + itoa(Version) + `, "budget": {"mode": "observe"}}`))
	if err != nil || !found || p == nil {
		t.Fatalf("Decode = (%v, %v, %v), want the node read", p, found, err)
	}
	if p.Engines != nil || p.Engine != nil {
		t.Errorf("a node that names no engine carries one: %+v %+v", p.Engines, p.Engine)
	}
	if len(p.UnknownKeys) != 0 {
		t.Errorf("UnknownKeys = %v, want none", p.UnknownKeys)
	}
	out, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "engine") {
		t.Errorf("a node that names no engine writes one:\n%s", out)
	}

	blank, _, err := Decode([]byte(`{"version": ` + itoa(Version) + `, "engines": {}, "engine": {}}`))
	if err != nil {
		t.Fatal(err)
	}
	if blank.Engines != nil || blank.Engine != nil {
		t.Errorf("an empty block is not no block: %+v %+v", blank.Engines, blank.Engine)
	}

	preKey := make(map[string]bool, len(knownTopLevelKeys))
	for k, v := range knownTopLevelKeys {
		preKey[k] = v
	}
	delete(preKey, "engines")
	delete(preKey, "engine")
	q, found, err := decodeWithKeys(enginesNode(), preKey)
	if err != nil || !found || q == nil {
		t.Fatalf("the reader that predates the keys refused the node: (%v, %v, %v)", q, found, err)
	}
	if want := []string{"engine", "engines"}; !slices.Equal(q.UnknownKeys, want) {
		t.Errorf("the reader that predates the keys lists UnknownKeys = %v, want %v", q.UnknownKeys, want)
	}
	if q.Budget.Mode != "observe" {
		t.Errorf("Budget.Mode = %q, want observe: the rest of the policy stays in force beside keys the reader does not know", q.Budget.Mode)
	}
}

// TestPolicyNodeEnginesStrictOnlyForTheWriter: a member inside engines or
// engine that this release does not model is refused by the writer's read
// (DecodeStrict) and tolerated by every other reader, so a run in flight
// survives a node a later release published.
func TestPolicyNodeEnginesStrictOnlyForTheWriter(t *testing.T) {
	for name, body := range map[string]string{
		"engines": `"engines": {"small": {"crafts": {"coder": {"model": "vendor/model-a"}}, "later": 1}}`,
		"engine":  `"engine": {"default": "small", "later": 1}`,
	} {
		raw := []byte(`{"version": ` + itoa(Version) + `, ` + body + `}`)
		if _, _, err := Decode(raw); err != nil {
			t.Errorf("%s: Decode = %v, want the unknown member tolerated", name, err)
		}
		if _, _, err := DecodeStrict(raw); err == nil {
			t.Errorf("%s: DecodeStrict = nil, want the unknown member refused", name)
		}
	}
}
