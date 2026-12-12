package cli

//fugaro:labels update

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A history image the release behind copied into the registry is Fugaro's own:
// the one `fugaro update` is the whole upgrade, so it moves the tag to this
// release's image with no flag and no terminal answer (the owner's ruling of
// 2026-11-22: a refusal whose fix is a flag Fugaro could pass itself is a bug).
// An image the source never published is another matter and stays refused,
// with the fix printed.
const historyTag = initProject + "/fugaro-base/history:latest"

// ownEarlierRig is the installation one release behind with its registry
// holding the previous release's history image, found by the no-flag update
// that adopts the budget database (the one path of `update` that copies it),
// a run in flight and a policy node one version behind.
func ownEarlierRig(t *testing.T) *convergeRig {
	t.Helper()
	r := newConvergeRig(t, v7Node())
	// The project's config as a machine that never recorded the database
	// holds it: the address is what "known" means, so the no-flag update finds
	// the database and records it.
	file := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml")
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	cut := strings.Replace(string(b), "rtdb_url: "+r.db.URL+", ", "", 1)
	if cut == string(b) {
		t.Fatalf("no rtdb_url to take out of %s:\n%s", file, b)
	}
	if err := os.WriteFile(file, []byte(cut), 0o644); err != nil {
		t.Fatal(err)
	}
	mayCreate(t, r.fbRig)
	noDatabaseYet(t, r.fbRig)
	updating(t, r.initRig)
	r.src.publishLayer("dimipaun/fugaro-history", convergePrev, "history of "+convergePrev)
	return r
}

// putInRegistry makes the registry hold dst's tag as the amd64 image of the
// source tag, which is what an earlier `fugaro update` copy left there.
func (r *convergeRig) holdAsCopied(t *testing.T, srcTag string) string {
	t.Helper()
	return r.holdCopied(t, srcTag, nil)
}

// holdAsRewritten is holdAsCopied with the copied manifest's bytes rewritten
// (here re-encoded and given another media type), the way an earlier
// release's copy or a registry may have: the config and layers are the same,
// the digest is not.
func (r *convergeRig) holdAsRewritten(t *testing.T, srcTag string) string {
	t.Helper()
	return r.holdCopied(t, srcTag, func(raw []byte) ([]byte, string) {
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		m["mediaType"] = "application/vnd.docker.distribution.manifest.v2+json"
		out, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return out, "application/vnd.docker.distribution.manifest.v2+json"
	})
}

// holdCopied makes the registry hold history:latest as the amd64 image of the
// source tag, with its manifest optionally rewritten (rewrite returns the new
// bytes and media type).
func (r *convergeRig) holdCopied(t *testing.T, srcTag string, rewrite func([]byte) ([]byte, string)) string {
	t.Helper()
	ix := r.src.mans[r.src.tags["dimipaun/fugaro-history:"+srcTag]]
	var idx struct {
		Manifests []struct{ Digest string } `json:"manifests"`
	}
	if err := json.Unmarshal(ix, &idx); err != nil || len(idx.Manifests) != 1 {
		t.Fatalf("source index: %v %s", err, ix)
	}
	orig := idx.Manifests[0].Digest
	raw, mt := r.src.mans[orig], r.src.types[orig]
	if rewrite != nil {
		raw, mt = rewrite(raw)
	}
	d := cdg(raw)
	r.dst.mans[d], r.dst.types[d] = raw, mt
	var im struct {
		Config struct{ Digest string }
		Layers []struct{ Digest string }
	}
	if err := json.Unmarshal(r.src.mans[orig], &im); err != nil {
		t.Fatal(err)
	}
	r.dst.blobs[im.Config.Digest] = r.src.blobs[im.Config.Digest]
	for _, l := range im.Layers {
		r.dst.blobs[l.Digest] = r.src.blobs[l.Digest]
	}
	r.dst.tags[historyTag] = d
	r.historyImage()
	return d
}

// holdDerived makes the registry hold history:latest as an image a person
// built on top of the previous release's image: a fresh config the builder
// generated from it, carrying Fugaro's label and entrypoint but a layer more.
func (r *convergeRig) holdDerived(t *testing.T, srcTag string) string {
	t.Helper()
	release := []byte("history of " + srcTag)
	extra := []byte("a customer's layer on top of " + srcTag)
	cfg, _ := json.Marshal(map[string]any{
		"os": "linux", "architecture": "amd64",
		"rootfs": map[string]any{"type": "layers", "diff_ids": []string{cdg(release), cdg(extra)}},
		"config": map[string]any{
			"Labels":     map[string]string{"org.opencontainers.image.licenses": "MIT AND LicenseRef-Fugaro-Subscription"},
			"Entrypoint": []string{"/usr/local/bin/fugaro"},
		},
	})
	r.dst.blobs[cdg(cfg)], r.dst.blobs[cdg(release)], r.dst.blobs[cdg(extra)] = cfg, release, extra
	im, _ := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": "application/vnd.oci.image.manifest.v1+json",
		"config": map[string]any{"digest": cdg(cfg), "size": len(cfg)},
		"layers": []any{
			map[string]any{"digest": cdg(release), "size": len(release)},
			map[string]any{"digest": cdg(extra), "size": len(extra)},
		}})
	r.dst.mans[cdg(im)], r.dst.types[cdg(im)] = im, "application/vnd.oci.image.manifest.v1+json"
	r.dst.tags[historyTag] = cdg(im)
	r.historyImage()
	return cdg(im)
}

// holdForeign makes the registry hold history:latest as an image carrying no
// Fugaro label but the release's entrypoint and layer count: the shape alone
// must never make an image Fugaro's own.
func (r *convergeRig) holdForeign(t *testing.T) string {
	t.Helper()
	layer := []byte("a foreign history image")
	cfg, _ := json.Marshal(map[string]any{
		"os": "linux", "architecture": "amd64",
		"rootfs": map[string]any{"type": "layers", "diff_ids": []string{cdg(layer)}},
		"config": map[string]any{"Entrypoint": []string{"/usr/local/bin/fugaro"}},
	})
	r.dst.blobs[cdg(cfg)], r.dst.blobs[cdg(layer)] = cfg, layer
	im, _ := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": "application/vnd.oci.image.manifest.v1+json",
		"config": map[string]any{"digest": cdg(cfg), "size": len(cfg)},
		"layers": []any{map[string]any{"digest": cdg(layer), "size": len(layer)}}})
	r.dst.mans[cdg(im)], r.dst.types[cdg(im)] = im, "application/vnd.oci.image.manifest.v1+json"
	r.dst.tags[historyTag] = cdg(im)
	r.historyImage()
	return cdg(im)
}

func TestUpdateReplacesAnEarlierReleasesHistoryImageByItself(t *testing.T) {
	r := ownEarlierRig(t)
	prev := r.holdAsCopied(t, convergePrev)
	run := startRunInFlight(t, r)

	convergeOn(t, r, nil)

	now := r.dst.tags[historyTag]
	if now == prev || now == "" {
		t.Fatalf("history:latest is %q, still the previous release's image %s", now, prev)
	}
	run.laterWrites(t, r)
}

// An earlier release's copy may have rewritten the manifest (a re-pushed
// index, a single-platform manifest, a changed media type), so the registry
// holds the image with a digest that matches no published tag. The update
// still recognises it as Fugaro's own by what the copy preserves (the config
// and layer digests) and converges with no flag.
func TestUpdateReplacesAnEarlierReleasesRewrittenHistoryImage(t *testing.T) {
	r := ownEarlierRig(t)
	prev := r.holdAsRewritten(t, convergePrev)
	run := startRunInFlight(t, r)

	convergeOn(t, r, nil)

	now := r.dst.tags[historyTag]
	if now == prev || now == "" {
		t.Fatalf("history:latest is %q, still the rewritten image of the previous release %s", now, prev)
	}
	run.laterWrites(t, r)
}

// An installation more than any fixed number of releases behind is still
// recognised: the source's tags are paged, so an image copied 45 releases
// back is not beyond a horizon. 0.18.0 to 0.37.0 is 50 releases, the case
// the issue reports.
func TestUpdateRecognisesAHistoryImageMoreThanFortyReleasesBehind(t *testing.T) {
	r := ownEarlierRig(t)
	for i := 0; i < 45; i++ {
		r.src.publishLayer("dimipaun/fugaro-history", fmt.Sprintf("0.1.%d", i), fmt.Sprintf("history of 0.1.%d", i))
	}
	old := r.holdAsCopied(t, "0.1.0")
	run := startRunInFlight(t, r)

	convergeOn(t, r, nil)

	now := r.dst.tags[historyTag]
	if now == old || now == "" {
		t.Fatalf("history:latest is %q, still the 45-releases-back image %s", now, old)
	}
	run.laterWrites(t, r)
}

func TestUpdateStillRefusesAHistoryImageFugaroNeverPublished(t *testing.T) {
	r := ownEarlierRig(t)
	other := cdg([]byte("hand pushed history"))
	r.dst.mans[other], r.dst.types[other] = []byte("x"), "application/vnd.oci.image.manifest.v1+json"
	r.dst.tags[historyTag] = other
	currentRelease(t)
	fakeTerminal(t)

	out, errOut, err := executeStdin(t, "aurora\n", "update")
	if err == nil {
		t.Fatalf("update replaced an image Fugaro never published:\n%s", out)
	}
	msg := ErrorText(err) + out + errOut
	if !strings.Contains(msg, other) || !strings.Contains(msg, "--replace-image history") {
		t.Errorf("the refusal does not print the digest and the fix:\n%s", msg)
	}
	if r.dst.tags[historyTag] != other {
		t.Error("the foreign image was replaced")
	}
}

// An image a person built on top of a release's history image inherits
// Fugaro's licence label, so it is treated as Fugaro's own and the update
// converges with no flag: the label is the whole of the test.
func TestUpdateReplacesALabelledHistoryImageBuiltOnTopOfOne(t *testing.T) {
	r := ownEarlierRig(t)
	derived := r.holdDerived(t, convergePrev)
	run := startRunInFlight(t, r)

	convergeOn(t, r, nil)

	now := r.dst.tags[historyTag]
	if now == derived || now == "" {
		t.Fatalf("history:latest is %q, still the customised image %s", now, derived)
	}
	run.laterWrites(t, r)
}

// A foreign image that happens to share the release's entrypoint and layer
// count carries no Fugaro label, so it is refused with no flag: the shape
// never makes an image Fugaro's own.
func TestUpdateStillRefusesAForeignHistoryImageOfTheReleaseShape(t *testing.T) {
	r := ownEarlierRig(t)
	foreign := r.holdForeign(t)
	currentRelease(t)
	fakeTerminal(t)

	out, errOut, err := executeStdin(t, "aurora\n", "update")
	if err == nil {
		t.Fatalf("update replaced a foreign history image:\n%s", out)
	}
	msg := ErrorText(err) + out + errOut
	if !strings.Contains(msg, foreign) || !strings.Contains(msg, "--replace-image history") {
		t.Errorf("the refusal does not print the digest and the fix:\n%s", msg)
	}
	if r.dst.tags[historyTag] != foreign {
		t.Error("the foreign image was replaced")
	}
}

// `update --repo` takes a checkout's path, and a person passes owner/name: the
// refusal says the fix in one line instead of only that no checkout is there.
func TestUpdateRepoWithOwnerNameSaysTheFix(t *testing.T) {
	t.Chdir(t.TempDir())
	_, _, err := executeStdin(t, "", "update", "--repo", "dimipaun/fugaro")
	if err == nil {
		t.Fatal("update --repo owner/name succeeded outside a checkout")
	}
	for _, want := range []string{"not inside a git checkout", "PATH, not owner/name", "--repo alone"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in: %v", want, err)
		}
	}
}

// An installation that already records its database reaches no stage that
// adopts or creates one, yet its coordinator runs the history image: a plain
// update moves the tag to this release's image, so a coordinator never runs a
// release behind the root that deploys it.
func TestUpdateMovesTheHistoryImageOfAConvergedInstallation(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	r.src.publishLayer("dimipaun/fugaro-history", convergePrev, "history of "+convergePrev)
	prev := r.holdAsCopied(t, convergePrev)
	run := startRunInFlight(t, r)

	convergeOn(t, r, nil)

	now := r.dst.tags[historyTag]
	if now == prev || now == "" {
		t.Fatalf("history:latest is %q, still the previous release's image %s", now, prev)
	}
	run.laterWrites(t, r)
}
