package cli

//fugaro:labels catalog

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// e2eDownload is the one download the tests below pin an entry to.
var e2eDownload = config.Download{URL: "https://archive.example.org/dist/tool-1.0.tgz", SHA256: strings.Repeat("a", 64)}

// e2eDownloadsYAML is the downloads member of a catalog entry, indented for
// an entry under image_catalog.entries.
const e2eDownloadsYAML = "      downloads:\n        - url: https://archive.example.org/dist/tool-1.0.tgz\n          sha256: \"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\"\n"

// stepEnv is the env of a request step, as the Cloud Build fake decoded it.
func stepEnv(st map[string]any) []string {
	var env []string
	list, _ := st["env"].([]any)
	for _, v := range list {
		s, _ := v.(string)
		env = append(env, s)
	}
	return env
}

// TestCatalogSubmitCarriesDownloads: `fugaro image build` (the path image add,
// image set and update reach) submits the entry's downloads, so the request
// has its downloads step; an entry with none gets no step.
func TestCatalogSubmitCarriesDownloads(t *testing.T) {
	catalog := strings.Replace(catalogBuildYAML, "      source: { kind: inline, inline: \"FROM example.invalid/base\\nRUN true\\n\" }\n",
		"      source: { kind: inline, inline: \"FROM example.invalid/base\\nRUN true\\n\" }\n"+e2eDownloadsYAML, 1)
	if catalog == catalogBuildYAML {
		t.Fatal("the fixture's tools entry was not found")
	}
	fb, _, f := catalogBuildCheckout(t, bitbucketYAML, catalog)
	stubCatalogProvider(t, map[string]string{".fugaro/base.Dockerfile": catalogBuildFetched})
	f.sm.AllowAccess()
	putSecretID(t, f.sm, mustSlug(gitprov.KindBitbucket, "acme/app"), config.BitbucketSecret, []byte(catalogTokenPlaceholder))

	if _, stderr, err := executeBuild(t, "image", "build", "tools", "--base", "b:1"); err != nil {
		t.Fatalf("%v (%s)", err, stderr)
	}
	st := catalogBuildStep(t, fb, "downloads")
	if st == nil {
		t.Fatalf("the request has no downloads step: %v", catalogBuildStepIDs(t, fb))
	}
	if env := stepEnv(st); !slices.Contains(env, "DL_0_URL="+e2eDownload.URL) {
		t.Errorf("the downloads step's env = %v, want the entry's URL", env)
	}
	if env := stepEnv(catalogBuildStep(t, fb, "catalog-record")); !slices.Contains(env, "DOWNLOADS_SHA256="+gcp.DownloadsSHA256([]config.Download{e2eDownload})) {
		t.Errorf("the record step's env = %v, want the entry's downloads digest", env)
	}

	if _, stderr, err := executeBuild(t, "image", "build", "base", "--base", "b:1"); err != nil {
		t.Fatalf("%v (%s)", err, stderr)
	}
	if catalogBuildStep(t, fb, "downloads") != nil {
		t.Errorf("an entry with no downloads got a downloads step: %v", catalogBuildStepIDs(t, fb))
	}
}

// TestCatalogCheckCarriesDownloads: the nightly check reads an entry's
// downloads from the spec's image_downloads, rebuilds an entry whose record
// predates them for that reason alone, and submits them.
func TestCatalogCheckCarriesDownloads(t *testing.T) {
	cat := catalogCheckCatalog("tools")
	cat.Entries[0].Downloads = []config.Download{e2eDownload}
	spec := catalogCheckSpecFor(t, cat)
	spec.ImageDownloads = projectpolicy.ImageDownloadsFromCatalog(cat)
	f := newCatalogCheckJob(t, spec)
	f.seed(t, "tools", "acme/app", catalogCheckAppDef, imagecheck.BaseEpoch)

	if _, err := runCatalogCheck(t); err != nil {
		t.Fatal(err)
	}
	if got := buildPosts(f.fb); got != 1 {
		t.Fatalf("builds submitted = %d, want 1", got)
	}
	if catalogBuildStep(t, f.fb, "downloads") == nil {
		t.Fatal("the rebuild has no downloads step")
	}
	digest := gcp.DownloadsSHA256([]config.Download{e2eDownload})
	st := f.state(t, "tools", "acme/app")
	if st == nil || st.BuildInputs == nil || st.BuildInputs.DownloadsSHA256 != digest || !slices.Equal(st.Reasons, []string{imagecheck.ReasonDownloads}) {
		t.Fatalf("tools check.json = %+v, want a rebuild for its downloads with digest %s", st, digest)
	}
}

// TestCatalogResubmitCarriesDownloads: a rebuild `fugaro update` submits
// carries the entry's downloads.
func TestCatalogResubmitCarriesDownloads(t *testing.T) {
	local := catalogResubmitLocal + e2eDownloadsYAML
	lc, cat, entry, fb, _, _, _ := seedCatalogResubmit(t, local)
	if len(entry.Downloads) != 1 {
		t.Fatalf("the fixture's entry = %+v, want one download", entry)
	}
	if _, _, err := newCatalogResubmitter(lc, cat).Resubmit(context.Background(), entry); err != nil {
		t.Fatalf("Resubmit: %v", err)
	}
	if catalogBuildStep(t, fb, "downloads") == nil {
		t.Fatal("the rebuild has no downloads step")
	}
}
