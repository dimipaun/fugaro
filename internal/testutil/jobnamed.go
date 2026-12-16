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
	return "fugaro-job-" + hex.EncodeToString(sum[:6])
}

// ServiceAccountNamed is JobNamed's counterpart for a fixture job's service
// account ID: opaque, stable, a valid ID (6 to 30 characters) and never equal
// to the job's own name.
func ServiceAccountNamed(slug, workflow string) string {
	sum := sha256.Sum256([]byte("sa\x00" + slug + "\x00" + workflow))
	return "fugaro-sa-" + hex.EncodeToString(sum[:4])
}

// ProjectJobNamed names a fixture shared job of (profile, provider, account).
func ProjectJobNamed(profile, provider, account string) string {
	return JobNamed(profile+"\x00"+provider, account)
}

// ProjectServiceAccountNamed is ProjectJobNamed's service account ID.
func ProjectServiceAccountNamed(profile, provider, account string) string {
	return ServiceAccountNamed(profile+"\x00"+provider, account)
}
