package testutil

import (
	"crypto/sha256"
	"encoding/hex"
)

// JobNamed returns a fixture job name for (slug, workflow).
//
// After job-model J5d a test names a fixture job rather than computing a real
// one: the backend's own name derivation is deleted, and the code under test
// reads a run's job from its record or the published policy. The name is opaque — a hash of the pair and nothing a reader could parse back —
// and stable, so two calls for one pair agree and two pairs differ. It is a
// valid Cloud Run job name (lowercase letters, digits and dashes, within 49
// characters), so it survives any check the code still makes of one.
//
// This package may not import internal/backend/gcp: that package's tests
// import this one, so the dependency would be a cycle.
func JobNamed(slug, workflow string) string {
	sum := sha256.Sum256([]byte(slug + "\x00" + workflow))
	return "job-" + hex.EncodeToString(sum[:6])
}
