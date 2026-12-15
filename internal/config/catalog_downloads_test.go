package config

import (
	"fmt"
	"strings"
	"testing"
)

// downloadsTestSHA256 and downloadsTestSHA512 are well-formed pins, long enough
// to be the real shapes: a test that used a short one would pass the length
// rule by accident and hide a rule that had stopped working.
var (
	downloadsTestSHA256 = strings.Repeat("a", 64)
	downloadsTestSHA512 = strings.Repeat("b", 128)
)

// TestCatalogDownloadsValid pins R8's well-formed half: a dockerfile or inline
// entry declares downloads, each pinned by exactly one checksum, and the
// catalog accepts the list. Decoding the key here is the red step — the local
// file is read strictly, so before Entry.Downloads existed the member was an
// unknown key and the decode failed.
func TestCatalogDownloadsValid(t *testing.T) {
	c := catalogOf(t, `
entries:
  - name: backend
    source: { kind: dockerfile, repo: acme/api, path: image/Dockerfile }
    downloads:
      - url: https://archive.apache.org/dist/kafka/3.8.0/kafka_2.13-3.8.0.tgz
        sha512: `+downloadsTestSHA512+`
      - url: https://repo1.maven.org/maven2/org/mock-server/mockserver-netty-no-dependencies/5.15.0/mockserver-netty-no-dependencies-5.15.0.jar
        sha256: `+downloadsTestSHA256+`
  - name: inline
    source: { kind: inline, inline: "FROM scratch\n" }
    downloads:
      - url: https://example.com/tool-1.0.tar.gz
        sha256: `+downloadsTestSHA256+`
`)
	if ps := ValidateCatalog("image_catalog", c); len(ps) > 0 {
		t.Fatalf("unexpected problems: %v", ps)
	}
	if got := len(c.Entries[0].Downloads); got != 2 {
		t.Fatalf("entry backend has %d downloads, want 2", got)
	}
	// An entry with no downloads is what it always was: the list is optional
	// and its absence changes nothing (R6).
	plain := Catalog{Entries: []Entry{{
		Name:   "plain",
		Source: Source{Kind: SourceDockerfile, Repo: "acme/api", Path: "image/Dockerfile"},
	}}}
	if ps := ValidateCatalog("image_catalog", plain); len(ps) > 0 {
		t.Fatalf("an entry with no downloads was refused: %v", ps)
	}
	// The list is bounded, and the bound's own size is accepted (R8).
	full := make([]Download, maxCatalogDownloads)
	for i := range full {
		full[i] = Download{URL: fmt.Sprintf("https://example.com/f%d.tgz", i), SHA256: downloadsTestSHA256}
	}
	bounded := Catalog{Entries: []Entry{{
		Name:      "full",
		Source:    Source{Kind: SourceInline, Inline: "FROM scratch\n"},
		Downloads: full,
	}}}
	if ps := ValidateCatalog("image_catalog", bounded); len(ps) > 0 {
		t.Fatalf("a list of %d downloads was refused: %v", maxCatalogDownloads, ps)
	}
}

// TestCatalogDownloadsKeys pins what a download answers for: Key is the
// content address under MirrorPrefix (R2, D4072), and FileName is the URL's
// last path segment (R8), the name the build places the file under in the
// fugaro-downloads image.
func TestCatalogDownloadsKeys(t *testing.T) {
	for _, tc := range []struct {
		name string
		d    Download
		key  string
		file string
	}{
		{
			name: "sha256",
			d:    Download{URL: "https://example.com/dir/tool-1.0.tar.gz", SHA256: downloadsTestSHA256},
			key:  "mirror/sha256/" + downloadsTestSHA256,
			file: "tool-1.0.tar.gz",
		},
		{
			name: "sha512",
			d:    Download{URL: "https://archive.apache.org/dist/kafka/3.8.0/kafka_2.13-3.8.0.tgz", SHA512: downloadsTestSHA512},
			key:  "mirror/sha512/" + downloadsTestSHA512,
			file: "kafka_2.13-3.8.0.tgz",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.d.Key(); got != tc.key {
				t.Errorf("Key() = %q, want %q", got, tc.key)
			}
			if got := tc.d.FileName(); got != tc.file {
				t.Errorf("FileName() = %q, want %q", got, tc.file)
			}
		})
	}
}

// TestCatalogDownloadsOnImageEntryRefused is the red step R8's first rule
// names: a kind: image entry builds nothing, so a downloads list on it means
// nothing and is refused at the entry's own list. The refusal is the list's and
// not each download's, because the whole list is the mistake.
func TestCatalogDownloadsOnImageEntryRefused(t *testing.T) {
	c := catalogOf(t, `
entries:
  - name: maven
    source: { kind: image, image: "example.invalid/maven:1" }
    downloads:
      - url: https://example.com/tool-1.0.tar.gz
        sha256: `+downloadsTestSHA256+`
`)
	ps := ValidateCatalog("image_catalog", c)
	if !hasProblem(ps, "image_catalog.entries[0].downloads", "belongs to a dockerfile or inline entry", 0) {
		t.Fatalf("problems = %v, want the downloads list refused on an image-kind entry", ps)
	}
	// The other two kinds accept it (TestCatalogDownloadsValid), and an
	// image-kind entry with no downloads is untouched.
	if ps := ValidateCatalog("image_catalog", Catalog{Entries: []Entry{{
		Name:   "plain",
		Source: Source{Kind: SourceImage, Image: "example.invalid/plain:1"},
	}}}); len(ps) > 0 {
		t.Fatalf("an image-kind entry with no downloads was refused: %v", ps)
	}
}

// TestCatalogDownloadsRefused pins R8's rules one case at a time: the URL is
// https with no userinfo, no query and no shell-significant character; exactly
// one checksum is set, at its own length; the URL's last path segment is a file
// name the build may place and is not Dockerfile; two downloads of an entry do
// not share a file name; and the list is bounded. Each refusal is filed at the
// entry's own download, so the owner reads which one they got wrong.
func TestCatalogDownloadsRefused(t *testing.T) {
	good := "https://example.com/tool-1.0.tar.gz"
	long := make([]Download, maxCatalogDownloads+1)
	for i := range long {
		long[i] = Download{URL: fmt.Sprintf("https://example.com/f%d.tgz", i), SHA256: downloadsTestSHA256}
	}
	for _, tc := range []struct {
		name string
		ds   []Download
		path string
		want string
	}{
		{
			"an empty url",
			[]Download{{SHA256: downloadsTestSHA256}},
			"image_catalog.entries[0].downloads[0].url",
			"must name the https URL",
		},
		{
			"a plain-http url",
			[]Download{{URL: "http://example.com/tool.tgz", SHA256: downloadsTestSHA256}},
			"image_catalog.entries[0].downloads[0].url",
			"must be an https URL",
		},
		{
			"a url with userinfo",
			[]Download{{URL: "https://user:pass@example.com/tool.tgz", SHA256: downloadsTestSHA256}},
			"image_catalog.entries[0].downloads[0].url",
			"must not carry userinfo",
		},
		{
			"a url with a query",
			[]Download{{URL: good + "?x=1", SHA256: downloadsTestSHA256}},
			"image_catalog.entries[0].downloads[0].url",
			"must not carry a query",
		},
		{
			"a url with a space",
			[]Download{{URL: "https://example.com/tool 1.0.tgz", SHA256: downloadsTestSHA256}},
			"image_catalog.entries[0].downloads[0].url",
			"must hold no whitespace, quote or '$'",
		},
		{
			"a url with a dollar sign",
			[]Download{{URL: "https://example.com/$tool.tgz", SHA256: downloadsTestSHA256}},
			"image_catalog.entries[0].downloads[0].url",
			"must hold no whitespace, quote or '$'",
		},
		{
			"no checksum",
			[]Download{{URL: good}},
			"image_catalog.entries[0].downloads[0]",
			"must pin the file with exactly one of sha256 or sha512",
		},
		{
			"both checksums",
			[]Download{{URL: good, SHA256: downloadsTestSHA256, SHA512: downloadsTestSHA512}},
			"image_catalog.entries[0].downloads[0]",
			"not both",
		},
		{
			"a short sha256",
			[]Download{{URL: good, SHA256: "abc"}},
			"image_catalog.entries[0].downloads[0].sha256",
			"must be 64 hex characters",
		},
		{
			"an upper-case sha256",
			[]Download{{URL: good, SHA256: strings.Repeat("A", 64)}},
			"image_catalog.entries[0].downloads[0].sha256",
			"must be 64 hex characters",
		},
		{
			"a short sha512",
			[]Download{{URL: good, SHA512: strings.Repeat("b", 64)}},
			"image_catalog.entries[0].downloads[0].sha512",
			"must be 128 hex characters",
		},
		{
			"a .. file name",
			[]Download{{URL: "https://example.com/a/..", SHA256: downloadsTestSHA256}},
			"image_catalog.entries[0].downloads[0].url",
			"the URL's last path segment must be a file name",
		},
		{
			"a hidden file name",
			[]Download{{URL: "https://example.com/.hidden", SHA256: downloadsTestSHA256}},
			"image_catalog.entries[0].downloads[0].url",
			"the URL's last path segment must be a file name",
		},
		{
			"a URL that ends in a slash",
			[]Download{{URL: "https://example.com/", SHA256: downloadsTestSHA256}},
			"image_catalog.entries[0].downloads[0].url",
			"the URL's last path segment must be a file name",
		},
		{
			"the file name Dockerfile",
			[]Download{{URL: "https://example.com/Dockerfile", SHA256: downloadsTestSHA256}},
			"image_catalog.entries[0].downloads[0].url",
			"not Dockerfile",
		},
		{
			"two downloads of one file name",
			[]Download{
				{URL: good, SHA256: downloadsTestSHA256},
				{URL: "https://other.example.com/tool-1.0.tar.gz", SHA512: downloadsTestSHA512},
			},
			"image_catalog.entries[0].downloads[1]",
			"duplicates downloads[0]",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := Catalog{Entries: []Entry{{
				Name:      "backend",
				Source:    Source{Kind: SourceDockerfile, Repo: "acme/api", Path: "image/Dockerfile"},
				Downloads: tc.ds,
			}}}
			ps := ValidateCatalog("image_catalog", c)
			if !hasProblem(ps, tc.path, tc.want, 0) {
				t.Fatalf("problems = %v, want one at %s: %s", ps, tc.path, tc.want)
			}
		})
	}
	// The list is bounded: one download over the bound is refused at the list
	// itself, and the bound's own size is accepted (TestCatalogDownloadsValid).
	c := Catalog{Entries: []Entry{{
		Name:      "backend",
		Source:    Source{Kind: SourceDockerfile, Repo: "acme/api", Path: "image/Dockerfile"},
		Downloads: long,
	}}}
	if ps := ValidateCatalog("image_catalog", c); !hasProblem(ps, "image_catalog.entries[0].downloads", "must have at most 32 entries", 0) {
		t.Fatalf("problems = %v, want the list refused at image_catalog.entries[0].downloads for its size", ps)
	}
}
