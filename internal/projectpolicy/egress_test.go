package projectpolicy

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// TestImageEgressRoundTrip is E2's own red step: the hosts a fenced command may
// reach are derived from the catalog, published as the top-level image_egress
// key, and read back through EgressFor (F6, R1). The key is the entry's own
// list, keyed by the entry's name, exactly as image_services is.
func TestImageEgressRoundTrip(t *testing.T) {
	cat := &config.Catalog{Entries: []config.Entry{
		{Name: "api", Egress: []string{"registry.example.com", "nexus.example.com:8443"}},
		{Name: "static"},
		{Name: "web", Egress: []string{"pypi.example.com"}},
	}}
	got := ImageEgressFromCatalog(cat)
	want := ImageEgress{
		"api": {"registry.example.com", "nexus.example.com:8443"},
		"web": {"pypi.example.com"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ImageEgressFromCatalog = %v, want %v", got, want)
	}
	// A catalog that declares no egress, and no catalog at all, derive nil,
	// which omitempty drops: such a project's node is byte for byte what it was
	// before the key existed.
	if got := ImageEgressFromCatalog(&config.Catalog{Entries: []config.Entry{{Name: "static"}}}); got != nil {
		t.Errorf("a catalog declaring no egress derives %v, want nil", got)
	}
	if got := ImageEgressFromCatalog(nil); got != nil {
		t.Errorf("no catalog derives %v, want nil", got)
	}

	// The derivation is the node's own rule: what it writes decodes back, and
	// the node's own reader answers the entry's list.
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	p, found, err := Decode([]byte(`{"version": 16, "image_egress": ` + string(raw) + `}`))
	if err != nil || !found {
		t.Fatalf("Decode = (%v, %v, %v), want the node read", p, found, err)
	}
	if !reflect.DeepEqual(p.ImageEgress, want) {
		t.Errorf("ImageEgress = %v, want %v", p.ImageEgress, want)
	}
	if got := strings.Join(p.EgressFor("api"), " "); got != "registry.example.com nexus.example.com:8443" {
		t.Errorf("EgressFor(api) = %q, want the entry's two hosts", got)
	}
	// A policy with no block, and a nil one, answer the same thing: no entry
	// reaches anything this policy says.
	var none *Policy
	if got := none.EgressFor("api"); got != nil {
		t.Errorf("a nil policy's EgressFor(api) = %v, want nil", got)
	}
	if got := p.EgressFor("frontend"); got != nil {
		t.Errorf("EgressFor of an entry the block does not name = %v, want nil", got)
	}
	// An empty block is no block: a project that declares no host writes no
	// member, and the two spellings read the same way.
	q, found, err := Decode([]byte(`{"version": 16, "image_egress": {}}`))
	if err != nil || !found {
		t.Fatalf("Decode of a written empty block = (%v, %v, %v), want the node read", q, found, err)
	}
	if q.ImageEgress != nil {
		t.Errorf("ImageEgress of a written empty block = %v, want nil", q.ImageEgress)
	}

	for _, tc := range []struct{ name, node, want string }{
		{
			"a wildcard",
			`{"version": 16, "image_egress": {"api": ["*.example.com"]}}`,
			"every target must be a lower-case DNS name",
		},
		{
			"an IP literal",
			`{"version": 16, "image_egress": {"api": ["10.0.0.1"]}}`,
			"every target must be a lower-case DNS name",
		},
		{
			"a port of zero",
			`{"version": 16, "image_egress": {"api": ["registry.example.com:0"]}}`,
			"every target must be a lower-case DNS name",
		},
		{
			"an upper-case host",
			`{"version": 16, "image_egress": {"api": ["Registry.example.com"]}}`,
			"every target must be a lower-case DNS name",
		},
		{
			"an entry that names no host",
			`{"version": 16, "image_egress": {"api": []}}`,
			"names at least one host",
		},
		{
			"a key that is not a catalog entry name",
			`{"version": 16, "image_egress": {"API Image": ["registry.example.com"]}}`,
			"must be a catalog entry name",
		},
	} {
		if _, _, err := Decode([]byte(tc.node)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Decode(%s) = %v, want the refusal naming %q", tc.name, tc.node, err, tc.want)
		}
	}

	// The 65th target is one past the bound R1 sets, and it is refused on the
	// node the way the loader refuses it where the owner writes it.
	long := make([]string, 65)
	for i := range long {
		long[i] = "registry.example.com"
	}
	rawLong, err := json.Marshal(ImageEgress{"api": long})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Decode([]byte(`{"version": 16, "image_egress": ` + string(rawLong) + `}`)); err == nil {
		t.Errorf("Decode of an entry with 65 targets = %v, want the refusal: R1 bounds a list at 64", err)
	}
}

// TestImageEgressIsAnUnknownKeyToAnOlderReader is F6's answer and the HARD
// RULE's test: a reader of the release BEHIND reads a node that carries the
// egress lists. It has to, because the node is re-read while runs are in
// flight — the credentials service reads it per model call — so a member that
// made such a reader refuse the whole policy would stop runs `fugaro update`
// promised to leave alone.
//
// The lists therefore travel as a key of their own at the TOP level, where
// every unknown key is listed in UnknownKeys and tolerated (P8), and NOT as a
// member of an entry: an entry member is refused whole by the strict
// image_catalog decode, which the second half pins — the same fact written on
// an entry is an error, so the top-level key is the only shape that holds.
func TestImageEgressIsAnUnknownKeyToAnOlderReader(t *testing.T) {
	preKey := make(map[string]bool, len(KnownTopLevelKeys))
	for k, v := range KnownTopLevelKeys {
		preKey[k] = v
	}
	delete(preKey, "image_egress")
	q, found, err := decodeWithKeys([]byte(`{"version": 16, "base_branch": "main", `+
		`"image_egress": {"api": ["registry.example.com"]}}`), preKey)
	if err != nil || !found || q == nil {
		t.Fatalf("the reader of the release behind refused the node: (%v, %v, %v) — a run in flight would stop on it", q, found, err)
	}
	if q.BaseBranch != "main" {
		t.Errorf("BaseBranch = %q: the rest of the node must still be read", q.BaseBranch)
	}
	if want := []string{"image_egress"}; !slices.Equal(q.UnknownKeys, want) {
		t.Errorf("UnknownKeys = %v, want %v: that is the node a CLI of that age refuses and a runner of it logs", q.UnknownKeys, want)
	}

	// The member shape is the one that does not hold: an entry carrying
	// `egress` is refused by the strict decode of the whole policy, which is
	// what F6 is about and why the fact travels top-level.
	_, _, err = Decode([]byte(`{"version": 16, "image_catalog": {"entries": [` +
		`{"name": "api", "tags": ["node"], "source": {"kind": "inline", "inline": "FROM node:24\n"}, "egress": ["registry.example.com"]}]}}`))
	if err == nil || !strings.Contains(err.Error(), "egress") {
		t.Fatalf("Decode of an entry carrying egress = %v, want the unknown-member refusal: an entry member is what a reader of the release behind refuses whole", err)
	}
}
