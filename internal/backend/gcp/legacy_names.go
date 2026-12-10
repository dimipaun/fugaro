package gcp

// legacy_names.go is the job model's transition: the four names J5d deletes —
// JobName, ServiceAccountID and ProjectJobName's and ProjectServiceAccountID's
// (profile, provider, account) triple — kept alive for the callers that still
// have to name a job or an account an installation deployed before the
// profile-job switch.
//
// The four functions below are not wrappers over names.go's: each computes its
// name itself, from the same derive the rest of the package uses, with its own
// copy of the per-account stem and key (names.go's projectStem and projectKey
// go with the two functions that are their only readers). That is the point.
// TestNoOldJobNames allows a call of the four in names.go alone, so a green run
// means the four have no caller left and J5d-b2 deletes them — while this file
// goes on working, because the rule it holds is its own.
//
// What each old name was for, and what replaces it under the profile-job model:
//
//   - JobName and ServiceAccountID named a per-repository job and its dedicated
//     account, over (slug, workflow). A run goes on a profile job now — the
//     name internal/cli's launcher resolves from the published policy's mapping
//     (gcp.ProfileJobName) — and every run of a profile shares one account
//     (identitywire.ProfileJobAccountID). Both are the shape of an installation
//     J5c's switch has not reached.
//   - ProjectJobName and ProjectServiceAccountID named a per-account job and
//     its account, over (profile, provider, account). Same replacement: the
//     profile job's name, and the one shared account in place of one account
//     per triple.
//
// The callers that still read one are the path J5a keeps for an installation
// whose mapping is not whole (F30), and each is named by a plan task that takes
// it away: internal/infra's deployer and tfvars writer plan the jobs a switched
// installation no longer has (J5c, J5d-b2), internal/credsvc admits the
// accounts those jobs call as (J5b, JX9, J5d-a), internal/runner places a run
// an old job launched (JX9), and internal/cli's reporting — doctor, project
// status, tell and the sweeper — reports a job still deployed (J5d-a). Moving
// one of them to the profile-job name IS that deletion and not a rename: each
// reads the name of a job or an account that exists only before the switch, so
// the profile-job name would answer a different question. Each returns the
// string it has always returned, so nothing here changes a name, a message or a
// job.
//
// It is a frozen copy and not the derivation: the old names are never written
// again, so the rule can no longer move under a reader, which is the one thing
// a second copy of a live rule could not promise.
//
// It lives in this package because it is the only one every caller can reach:
// the callers span internal/backend, internal/infra, internal/credsvc,
// internal/runner and internal/cli, and internal/cli's retirement file cannot
// be imported by the other four.

// LegacyJobName is JobName's derivation for a per-repository job: the same
// string JobName returns, spelled here so the function can go.
func LegacyJobName(slug, workflow string) string {
	return derive(stem(slug, workflow), slug, workflow, maxJobName, jobHashHex)
}

// LegacyServiceAccountID is ServiceAccountID's derivation over the same (slug,
// workflow) axis: the per-repository job's account, which the reporting reads.
func LegacyServiceAccountID(slug, workflow string) string {
	return derive(stem(slug, workflow), slug, workflow, maxSAID, saHashHex)
}

// legacyProjectStem and legacyProjectKey are names.go's projectStem and
// projectKey, copied here: the two functions that read them (ProjectJobName and
// ProjectServiceAccountID) are the ones J5d-b2 deletes, and this file must not
// go with them.
func legacyProjectStem(profile, provider, account string) string {
	s := "fugaro-p-" + profile + "-" + provider
	if account != "" {
		s += "-" + account
	}
	return sanitize(s)
}

func legacyProjectKey(profile, provider, account string) (slug, second string) {
	return profile + "\x00" + provider, account
}

// LegacyProjectJobName is ProjectJobName's derivation over the (profile,
// provider, account) triple of a per-account project job, the job model's
// predecessor.
func LegacyProjectJobName(profile, provider, account string) string {
	slug, second := legacyProjectKey(profile, provider, account)
	return derive(legacyProjectStem(profile, provider, account), slug, second, maxJobName, jobHashHex)
}

// LegacyProjectServiceAccountID is ProjectServiceAccountID's derivation over
// that same triple: the per-account job's account.
func LegacyProjectServiceAccountID(profile, provider, account string) string {
	slug, second := legacyProjectKey(profile, provider, account)
	return derive(legacyProjectStem(profile, provider, account), slug, second, maxSAID, saHashHex)
}
