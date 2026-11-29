package gcp

import "fmt"

// This file is C-JOBNAME's half of the job name contract: the seam a profile
// job's name is asked through, and the body that answers until J2b deploys the
// jobs whose names it computes. C-JOBNAME ships the contract and the name;
// what it decides is the name alone, and the name is the whole of the contract
// (docs/job-model/contract-job-name.md, F1 and F13).
//
// It exists at all because the name has to answer before the jobs carrying it
// do: J1's runner places a run by matching CLOUD_RUN_JOB against this name, J3's
// launcher targets it, and both are written before J2b's module deploys
// anything. A name invented beside them, or a stand-in answering a shape of its
// own, would be a second rule: the launcher, the runner and the installer must
// compute the same bytes, and this file is those bytes until names.go holds
// them.
//
// The same shape as internal/credsvc/provider_wire_stub.go and for the same
// reason: a side written against a contract runs its own tests against a real
// signature rather than against one invented beside it. The difference is that
// the name IS the behaviour here — a derivation, not a decision read from a
// bundle or a policy — so the stub is the complete rule and J2b moves it rather
// than replacing it.

// ProfileJobName is the Cloud Run job of (profile, catalog entry) (spec item 2,
// F1 and F13): fugaro-p-<profile>-<entry>, sanitized and truncated to Cloud
// Run's 49 characters, plus a 12-hex hash of the pair — the same derive every
// other name in this package goes through.
//
// The entry is part of every name, the catalog's default entry included (F13):
// the name before it was fugaro-p-<profile>, which is a shape this function
// refuses rather than computes, because a job that carries no entry cannot be
// told from a job whose entry is the default one.
//
// The name is written, never read back, for projectStem's reason (above): the
// profile and the entry both hold hyphens, derive truncates the readable part,
// and "fugaro-p-" is also the legacy stem of an owner named "p", so a reader
// that must know which (profile, entry) a run landed on computes these names
// from the policy and the project layer's mapping and compares (J1's runner,
// J3's launcher). A parse would be a second, weaker rule.
//
// The hash input is the pair under its own domain — "profile\0"+profile and
// entry — so no other name kind of this file can equal it. ProjectJobName, whose
// triple hashes <profile>\0<provider>\0<account>, stays for the per-account jobs
// until J5 and for the Batch backend (F11); the two are separate namespaces even
// where a caller's bytes could be read either way.
var ProfileJobName func(profile, entry string) string

// profileJobStem is the readable part of a profile job's name:
// fugaro-p-<profile>-<entry>, sanitized like every other name, so a value
// outside Cloud Run's charset becomes a name it accepts rather than a refused
// plan.
func profileJobStem(profile, entry string) string {
	return sanitize("fugaro-p-" + profile + "-" + entry)
}

// profileJobKey is derive's hash input for a profile job's name. The domain
// prefix and the NUL (which no profile or entry name may hold) are what keep
// the pair from hashing the same as any other name's input: the readable part
// above is lossy on purpose (sanitizing, truncation, and names that hold
// hyphens merge distinct pairs), so the hash over the raw pair is what keeps
// distinct (profile, entry) pairs apart.
func profileJobKey(profile, entry string) (slug, second string) {
	return "profile\x00" + profile, entry
}

// stubProfileJobName is the derivation itself until J2b lands it in names.go:
// the readable fugaro-p-<profile>-<entry> plus the hash of the pair.
//
// It panics on an empty entry rather than compute fugaro-p-<profile>, which is
// the shape of the name before every job carried an entry (F13) and would read
// as a job of the default entry: the caller passes the catalog's default entry
// — the one `fugaro update` writes on the pinned base image (D2305) and the
// image of every workflow that names none — and a caller that passes nothing is
// a bug, not a name to invent.
func stubProfileJobName(profile, entry string) string {
	if entry == "" {
		panic(fmt.Sprintf("gcp.ProfileJobName: empty entry for profile %q: every job name carries a catalog entry (F13), and fugaro-p-%s is the shape of the name before it did — pass the catalog's default entry", profile, profile))
	}
	slug, second := profileJobKey(profile, entry)
	return derive(profileJobStem(profile, entry), slug, second, maxJobName, jobHashHex)
}

// The assignment stands only while nothing else has made one.
//
// The guard is what lets J2b land the real derivation in a file of its own:
// names.go sorts before jobname_stub.go, so the toolchain presents it first and
// an unguarded init here would run last and put the stub back over the real
// derivation. Asking whether the seam is still nil makes this file the answer
// that stands until a real one exists, whatever the other file is called.
// I-JOBNAME deletes this file once names.go holds the only answer, at which
// point the seam's assignment goes with it and ProfileJobName becomes the plain
// function its callers already call.
func init() {
	if ProfileJobName == nil {
		ProfileJobName = stubProfileJobName
	}
}
