package cli

//fugaro:labels project,update

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// catalogEgressYAML is a project config whose catalog declares the hosts a
// fenced command of a run on the entry's image may reach (F6, R1): the entry
// carries them, and the publisher derives the node's image_egress block from
// them.
const catalogEgressYAML = "image_catalog:\n  entries:\n" +
	"    - name: app\n      tags: [node]\n" +
	"      egress: [registry.example.com, nexus.example.com:8443]\n" +
	"      source: { kind: image, image: ghcr.io/acme/app:1 }\n"

// TestPublishCarriesImageEgress is the round trip E2's publish half exists for:
// the catalog entry's egress list is published as the node's own image_egress
// member, and the node decodes it back through EgressFor — the runner reads it
// from there, since the node is the only layer a run can reach (F6). A project
// whose catalog declares no host publishes no member, so its node is what it
// was before the key existed.
func TestPublishCarriesImageEgress(t *testing.T) {
	f := newProjectFixture(t, catalogEgressYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	p := publishedPolicy(t, f)
	want := projectpolicy.ImageEgress{"app": {"registry.example.com", "nexus.example.com:8443"}}
	if !reflect.DeepEqual(p.ImageEgress, want) {
		t.Errorf("ImageEgress = %v, want %v", p.ImageEgress, want)
	}
	if got := strings.Join(p.EgressFor("app"), " "); got != "registry.example.com nexus.example.com:8443" {
		t.Errorf("EgressFor(app) = %q, want the entry's two hosts", got)
	}
	// The fact travels as the top-level key and NOT as an entry member: the
	// image_catalog block decodes strictly, so an entry member would make every
	// reader of the release behind refuse the whole policy (F6).
	raw := nodeJSON(t, f, projectpolicy.PathShared())
	if !strings.Contains(raw, `"image_egress"`) {
		t.Errorf("the node does not carry image_egress:\n%s", raw)
	}
	if strings.Contains(raw, `"egress"`) {
		t.Errorf("the node carries an entry member named egress, which a reader of the release behind refuses whole:\n%s", raw)
	}

	g := newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	if p := publishedPolicy(t, g); p.ImageEgress != nil {
		t.Errorf("a project whose catalog declares no egress published %v, want no member", p.ImageEgress)
	}
	if raw := nodeJSON(t, g, projectpolicy.PathShared()); strings.Contains(raw, "image_egress") {
		t.Errorf("a project whose catalog declares no egress published a member:\n%s", raw)
	}
}

// TestUpdateConvergesImageEgress: an installation whose local project config
// declares the hosts a fenced command of a catalog entry's image may reach — the
// fact this release adds (F6, R1) — reaches the published node with `fugaro
// update` alone (F16, the HARD RULE). The node the fixture carries is the
// previous release's, so no egress is on it, and the run's policy stage is what
// publishes it: no second command.
//
// Where it lands is the second half: as the top-level `image_egress` key and
// NOT as a member of the entry — the image_catalog block decodes strictly, so
// an entry member would make every reader of the release behind refuse the whole
// policy, and a published node is re-read while runs are in flight. The
// assertions are made on the raw node, because what an older reader meets is the
// bytes and not this binary's decoded view of them.
func TestUpdateConvergesImageEgress(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	r.appendConfig(t, catalogEgressYAML)
	registerInstallation(t, r.initRig)
	// The fixture is the release behind, or nothing here has to converge.
	if p := convergeNode(t, r); p.ImageEgress != nil {
		t.Fatalf("the fixture's node already carries image_egress = %v: it is not an installation whose policy predates the key", p.ImageEgress)
	}

	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	p := convergeNode(t, r)
	want := projectpolicy.ImageEgress{"app": {"registry.example.com", "nexus.example.com:8443"}}
	if !reflect.DeepEqual(p.ImageEgress, want) {
		t.Errorf("after one fugaro update, the published node's image_egress = %v, want %v: the hosts the catalog entry declares did not reach the node, so a fenced command would reach nothing",
			p.ImageEgress, want)
	}
	if got := strings.Join(p.EgressFor("app"), " "); got != "registry.example.com nexus.example.com:8443" {
		t.Errorf("the node's own reader answers EgressFor(app) = %q, want the entry's two hosts", got)
	}

	// And the entry itself carries no such member: that is what keeps the bytes
	// readable by a release that does not know the key at all.
	raw, err := json.Marshal(r.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"egress"`) {
		t.Errorf("the published node carries an entry member named egress, which a reader of the release behind refuses whole:\n%s", raw)
	}
	if !strings.Contains(string(raw), `"image_egress"`) {
		t.Errorf("the published node carries no image_egress key at all:\n%s", raw)
	}
}
