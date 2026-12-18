package cli

//fugaro:labels image

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/imagecheck"
)

func TestImageRefCarriesOneDigest(t *testing.T) {
	const pinned = "europe-docker.pkg.dev/p/r/base@sha256:aaaa"
	for _, c := range []struct{ image, digest, want string }{
		{"r/base:latest", "sha256:bbbb", "r/base:latest@sha256:bbbb"},
		{pinned, "sha256:bbbb", pinned},
	} {
		if got := refAtDigest(c.image, c.digest); got != c.want {
			t.Errorf("refAtDigest(%q) = %q, want %q", c.image, got, c.want)
		}
		if got := digestRef(imagecheck.LockedImage{Image: c.image, Digest: c.digest}); got != c.want {
			t.Errorf("digestRef(%q) = %q, want %q", c.image, got, c.want)
		}
	}
}
