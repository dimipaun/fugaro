package gcp

// legacy_names.go is the one place the job model's transition keeps the four
// names J5d deletes: JobName, ServiceAccountID and ProjectJobName's and
// ProjectServiceAccountID's (profile, provider, account) triple. Every caller
// left in the shipping tree reads a job an installation deployed before the
// profile-job switch — the per-repository and per-account jobs the deployment
// composes, the retirement finds, and the reporting names — and each one is
// the same name it has always been, so nothing here changes a name, a message
// or a job.
//
// It is the whole of the old surface (TestNoOldJobNames): a caller that needs
// an old name asks here, so J5d-b2 deletes the four in names.go and this file
// with its last caller, and no other file is touched by that.
//
// The four are wrappers and not the derivation itself: names.go still owns
// them until J5d-b2, and a second copy of derive's rule here would be a name
// the deployer and the retirement could spell apart.
func LegacyJobName(slug, workflow string) string {
	return JobName(slug, workflow)
}

// LegacyServiceAccountID is ServiceAccountID over the same (slug, workflow)
// axis: the per-repository job's account, which the reporting reads.
func LegacyServiceAccountID(slug, workflow string) string {
	return ServiceAccountID(slug, workflow)
}

// LegacyProjectJobName is ProjectJobName over the (profile, provider,
// account) triple of a per-account project job, the job model's predecessor.
func LegacyProjectJobName(profile, provider, account string) string {
	return ProjectJobName(profile, provider, account)
}

// LegacyProjectServiceAccountID is ProjectServiceAccountID over that same
// triple: the per-account job's account.
func LegacyProjectServiceAccountID(profile, provider, account string) string {
	return ProjectServiceAccountID(profile, provider, account)
}
