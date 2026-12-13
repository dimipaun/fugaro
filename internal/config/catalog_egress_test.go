package config

import (
	"strings"
	"testing"
)

// TestCatalogEgressValid pins the egress key (R1 of docs/fence-egress): a
// catalog entry declares the registry hosts a fenced command of a run on its
// image may reach, each `host` or `host:port`, and a well-formed list is one
// the catalog accepts. The key is a member of the CONFIG (`json:"-"`), so it
// decodes from the local file and never from the strict node block; decoding
// it here is the red step the task names.
func TestCatalogEgressValid(t *testing.T) {
	c := catalogOf(t, `
entries:
  - name: maven
    source: { kind: image, image: "example.invalid/maven:1" }
    egress:
      - registry.example.com
      - nexus.internal:8081
      - repo1.maven.org:443
`)
	if ps := ValidateCatalog("image_catalog", c); len(ps) > 0 {
		t.Fatalf("unexpected problems: %v", ps)
	}
	want := []string{"registry.example.com", "nexus.internal:8081", "repo1.maven.org:443"}
	if got := strings.Join(c.Entries[0].Egress, " "); got != strings.Join(want, " ") {
		t.Fatalf("egress = %q, want %q", got, strings.Join(want, " "))
	}
	// An entry with no egress list changes nothing, and a long one is accepted
	// up to the bound.
	if ps := ValidateCatalog("image_catalog", Catalog{Entries: []Entry{{Name: "plain", Source: Source{Kind: SourceImage, Image: "example.invalid/plain:1"}}}}); len(ps) > 0 {
		t.Fatalf("an entry with no egress was refused: %v", ps)
	}
	full := make([]string, maxCatalogEgress)
	for i := range full {
		full[i] = "r" + strings.Repeat("x", i%40) + ".example.com"
	}
	if ps := ValidateCatalog("image_catalog", Catalog{Entries: []Entry{{Name: "full", Source: Source{Kind: SourceImage, Image: "example.invalid/full:1"}, Egress: full}}}); len(ps) > 0 {
		t.Fatalf("a list of %d entries was refused: %v", maxCatalogEgress, ps)
	}
}

// TestCatalogEgressRefused pins R1's rules one case at a time: a wildcard, an
// IP literal, an upper-case name and a port outside 1-65535 are refused, and a
// list of more than maxCatalogEgress entries is. Each refusal is at the
// entry's own list and names the value it refused, so the owner reads which
// host they got wrong where they wrote it.
func TestCatalogEgressRefused(t *testing.T) {
	long := make([]string, maxCatalogEgress+1)
	for i := range long {
		long[i] = "r" + strings.Repeat("x", i%40) + ".example.com"
	}
	for _, tc := range []struct {
		name string
		val  string
		want string
	}{
		{"a wildcard", "*.example.com", "must be a lower-case DNS name"},
		{"a partial wildcard", "repo.*.example.com", "must be a lower-case DNS name"},
		{"an IP literal", "169.254.169.254", "must name a host, not an IP address"},
		{"an address with a leading zero", "010.1.1.1", "must name a host, not an IP address"},
		{"port 0", "registry.example.com:0", "must name a port of 1 to 65535"},
		{"a port over 65535", "registry.example.com:70000", "must name a port of 1 to 65535"},
		{"an empty port", "registry.example.com:", "must name a port of 1 to 65535"},
		{"upper case", "Registry.example.com", "must be a lower-case DNS name"},
		{"a space", "registry example.com", "must be a lower-case DNS name"},
		{"an empty value", "", "must name a host"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := Catalog{Entries: []Entry{{
				Name:   "maven",
				Source: Source{Kind: SourceImage, Image: "example.invalid/maven:1"},
				Egress: []string{tc.val},
			}}}
			ps := ValidateCatalog("image_catalog", c)
			if !hasProblem(ps, "image_catalog.entries[0].egress[0]", tc.want, 0) {
				t.Fatalf("problems = %v, want one at image_catalog.entries[0].egress[0]: %s", ps, tc.want)
			}
			if !strings.Contains(problemsText(ps), tc.val) {
				t.Errorf("problems = %v, want the refusal to name the value %q", ps, tc.val)
			}
		})
	}
	// The list is bounded: one entry over the bound is refused at the list
	// itself, and the bound's own size is accepted (TestCatalogEgressValid).
	c := Catalog{Entries: []Entry{{
		Name:   "maven",
		Source: Source{Kind: SourceImage, Image: "example.invalid/maven:1"},
		Egress: long,
	}}}
	if ps := ValidateCatalog("image_catalog", c); !hasProblem(ps, "image_catalog.entries[0].egress", "must have at most 64 entries", 0) {
		t.Fatalf("problems = %v, want the list refused at image_catalog.entries[0].egress for its size", ps)
	}
}
