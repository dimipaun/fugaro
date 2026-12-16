package cli

//fugaro:labels image

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// downloadsNode publishes a node with two entries, each with a download, and
// no local catalog on the machine; extra is spliced in after the entries.
func downloadsNode(t *testing.T, f *cloudFixture, downloads string) {
	t.Helper()
	f.budget.DB.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	f.budget.DB.Set(projectpolicy.PathShared(), json.RawMessage(`{"version":11,
		"image_catalog":{"entries":[
			{"name":"tools","tags":["node"],"source":{"kind":"inline","inline":"FROM scratch\n"}},
			{"name":"data","tags":["pg"],"source":{"kind":"inline","inline":"FROM scratch\n"}}]},
		"image_downloads":`+downloads+`}`))
}

var twoDownloads = `{"tools":[{"url":"` + dlKafka + `","sha512":"` + dlHex512 + `"}],
	"data":[{"url":"` + dlMock + `","sha256":"` + dlHex256 + `"}]}`

func TestPublishedCatalogReattachesDownloads(t *testing.T) {
	f := newCloudFixture(t)
	downloadsNode(t, f, twoDownloads)
	env, err := openCloud(t.Context(), cloudOptions{stderr: discard})
	if err != nil {
		t.Fatal(err)
	}
	defer env.Close()
	cat, err := publishedCatalog(t.Context(), env)
	if err != nil || cat == nil || len(cat.Entries) != 2 {
		t.Fatalf("catalog = %+v, err = %v", cat, err)
	}
	if got := cat.Entries[0].Downloads; len(got) != 1 || got[0].URL != dlKafka || got[0].SHA512 != dlHex512 {
		t.Errorf("tools downloads = %+v", got)
	}
	if got := cat.Entries[1].Downloads; len(got) != 1 || got[0].SHA256 != dlHex256 {
		t.Errorf("data downloads = %+v", got)
	}
}

func TestImageAllowKeepsDownloads(t *testing.T) {
	f := newCloudFixture(t)
	downloadsNode(t, f, twoDownloads)
	if out, _, err := execute(t, "image", "allow", "add", "gcp-service-account", `^home/fugaro/x$`); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	assertSeededDownloads(t, allowFile(t).ImageCatalog)
}

func TestImageSetKeepsOtherEntriesDownloads(t *testing.T) {
	f := newCloudFixture(t)
	downloadsNode(t, f, twoDownloads)
	if out, _, err := execute(t, "image", "set", "tools", "--no-downloads", "--no-apply"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	cat := allowFile(t).ImageCatalog
	if len(cat.Entries[0].Downloads) != 0 {
		t.Errorf("tools kept %+v", cat.Entries[0].Downloads)
	}
	if got := cat.Entries[1].Downloads; len(got) != 1 || got[0].URL != dlMock {
		t.Errorf("data lost its downloads: %+v", got)
	}
}

func TestImageSeedRefusesADroppedDownloadsBlock(t *testing.T) {
	f := newCloudFixture(t)
	downloadsNode(t, f, `"nonsense"`)
	for _, args := range [][]string{
		{"image", "set", "tools", "--no-downloads", "--no-apply"},
		{"image", "allow", "add", "gcp-service-account", `^home/fugaro/x$`},
	} {
		_, errOut, err := execute(t, args...)
		if err == nil || !strings.Contains(err.Error()+errOut, "nothing was written") || len(err.Error()) > 140 {
			t.Errorf("%v: err = %v, stderr = %q", args, err, errOut)
		}
	}
	if lc := allowFile(t); lc.ImageCatalog != nil {
		t.Errorf("a catalog was written over the dropped block: %+v", lc.ImageCatalog)
	}
}

func assertSeededDownloads(t *testing.T, cat *config.Catalog) {
	t.Helper()
	if cat == nil || len(cat.Entries) != 2 || len(cat.Entries[0].Downloads) != 1 || len(cat.Entries[1].Downloads) != 1 {
		t.Fatalf("the seeded catalog dropped downloads: %+v", cat)
	}
}
