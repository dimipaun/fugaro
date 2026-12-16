package projectpolicy

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

var downloadsTestSum = strings.Repeat("a", 64)

func downloadsCatalog() *config.Catalog {
	return &config.Catalog{Entries: []config.Entry{
		{Name: "api", Downloads: []config.Download{{URL: "https://example.com/k.tgz", SHA256: downloadsTestSum}}},
		{Name: "static"},
	}}
}

func TestImageDownloadsFromCatalog(t *testing.T) {
	got := ImageDownloadsFromCatalog(downloadsCatalog())
	want := ImageDownloads{"api": {{URL: "https://example.com/k.tgz", SHA256: downloadsTestSum}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ImageDownloadsFromCatalog = %v, want %v", got, want)
	}
	if got := ImageDownloadsFromCatalog(&config.Catalog{Entries: []config.Entry{{Name: "static"}}}); got != nil {
		t.Errorf("no downloads derives %v, want nil", got)
	}
	if got := ImageDownloadsFromCatalog(nil); got != nil {
		t.Errorf("no catalog derives %v, want nil", got)
	}
}

func TestPolicyImageDownloadsIsTopLevel(t *testing.T) {
	node := `{"version": ` + strconv.Itoa(Version) + `, "image_downloads": {"api": [{"url": "https://example.com/k.tgz", "sha256": "` + downloadsTestSum + `"}]}}`
	p, found, err := Decode([]byte(node))
	if err != nil || !found {
		t.Fatalf("Decode = (%v, %v, %v)", p, found, err)
	}
	if len(p.UnknownKeys) != 0 {
		t.Errorf("image_downloads is listed unknown: %v", p.UnknownKeys)
	}
	if got := p.DownloadsFor("api"); len(got) != 1 || got[0].SHA256 != downloadsTestSum {
		t.Errorf("DownloadsFor(api) = %v", got)
	}
	if p.DownloadsFor("static") != nil || (*Policy)(nil).DownloadsFor("api") != nil {
		t.Error("an entry the node does not name, or a nil policy, must read as none")
	}
	// A reader one release behind lists the key and reads every other member.
	old := map[string]bool{}
	for k := range knownTopLevelKeys {
		if k != "image_downloads" {
			old[k] = true
		}
	}
	q, _, err := decodeWithKeys([]byte(node), old)
	if err != nil || len(q.UnknownKeys) != 1 || q.UnknownKeys[0] != "image_downloads" {
		t.Errorf("older reader: unknown = %v, err = %v", q.UnknownKeys, err)
	}
}

func TestPolicyImageDownloadsShapeOnly(t *testing.T) {
	// An item R8 would refuse (http, no checksum, a query) still decodes.
	p, _, err := Decode([]byte(`{"version": ` + strconv.Itoa(Version) + `, "image_downloads": {"api": [{"url": "http://x/y?q=1"}]}}`))
	if err != nil || len(p.DownloadsFor("api")) != 1 {
		t.Fatalf("a shape-valid item was refused: %v %v", p, err)
	}
	// A wrong shape is dropped with a warning and the node still reads.
	p, _, err = Decode([]byte(`{"version": ` + strconv.Itoa(Version) + `, "image_downloads": ["x"]}`))
	if err != nil {
		t.Fatalf("a wrong shape refused the node: %v", err)
	}
	if p.ImageDownloads != nil || len(p.Warnings) != 1 {
		t.Errorf("ImageDownloads = %v, Warnings = %v, want dropped with one warning", p.ImageDownloads, p.Warnings)
	}
	// A half-valid map is dropped whole, not kept in part.
	p, _, err = Decode([]byte(`{"version": ` + strconv.Itoa(Version) + `, "image_downloads": {"a": [{"url": "u"}], "b": "x"}}`))
	if err != nil || p.ImageDownloads != nil {
		t.Errorf("half-valid map: ImageDownloads = %v, err = %v, want dropped", p.ImageDownloads, err)
	}
}
