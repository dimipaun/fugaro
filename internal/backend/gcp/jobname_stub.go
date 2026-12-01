package gcp

// This file is C-JOBNAME's half of the job name contract: the seam a profile
// job's name is asked through (docs/job-model/contract-job-name.md, F1 and
// F13). The derivation itself is names.go's, beside every other name this
// package computes (J2b); what stands here is the declaration alone.
//
// It exists at all because the name has to answer before the jobs carrying it
// do: J1's runner places a run by matching CLOUD_RUN_JOB against this name, J3's
// launcher targets it, and both are written before J2b's module deploys
// anything. A name invented beside them, or a stand-in answering a shape of its
// own, would be a second rule: the launcher, the runner and the installer must
// compute the same bytes.
//
// The same shape as internal/credsvc/runscope_stub.go and for the same
// reason: a side written against a contract runs its own tests against a real
// signature rather than against one invented beside it. Here the seam is a
// function value so that the contract could be written against a name before
// the real one landed; names.go assigns it now, and I-JOBNAME deletes this file,
// at which point ProfileJobName becomes the plain function its callers already
// call.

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
// The name is written, never read back, for projectStem's reason (names.go): the
// profile and the entry both hold hyphens, derive truncates the readable part,
// and "fugaro-p-" is also the legacy stem of an owner named "p", so a reader
// that must know which (profile, entry) a run landed on computes these names
// from the policy and the project layer's mapping and compares (J1's runner,
// J3's launcher). A parse would be a second, weaker rule.
//
// The hash input is the pair under its own domain — "profile\0"+profile and
// entry — so no other name kind of this package can equal it. ProjectJobName,
// whose triple hashes <profile>\0<provider>\0<account>, stays for the per-account
// jobs until J5 and for the Batch backend (F11); the two are separate namespaces
// even where a caller's bytes could be read either way.
var ProfileJobName func(profile, entry string) string
