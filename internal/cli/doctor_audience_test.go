package cli

//fugaro:labels doctor

import (
	"maps"
	"slices"
	"testing"
)

func TestDoctorAudienceCoversEveryCheck(t *testing.T) {
	ids, prefixes, _ := doctorCensus(t)
	// `project status` rows are not doctor's; rowCredentialsSvc is the id the
	// workspace's status passes to a doctor probe. claude-accounts-stored and
	// project-layer-copy are both, so they are not excluded.
	for _, id := range []string{reposStatusRowApp, reposStatusRowCredential, reposStatusRowImage,
		reposStatusRowAllowDataTo, reposStatusRowBroker, reposStatusRowJobGrant,
		reposStatusRowLastRun, reposStatusRowEnrolment, rowCredentialsSvc} {
		delete(ids, id)
	}
	all := slices.Concat(slices.Collect(maps.Keys(ids)), slices.Collect(maps.Keys(prefixes)), doctorFmtIDPrefixes)
	slices.Sort(all)
	for _, id := range slices.Compact(all) {
		if _, ok := doctorAudienceLookup(id); !ok {
			t.Errorf("%s: no audience in doctorAudiences", id)
		}
	}
}

func TestDoctorAudienceOf(t *testing.T) {
	for id, want := range map[string]string{
		"bitbucket-token-valid--x":   doctorAudienceEveryone,
		"bitbucket-project-unpinned": doctorAudienceRuns,
		"shared-config":              doctorAudienceEveryone,
		"shared-config-differs":      doctorAudienceAdmin,
		"routing-bundle-source":      doctorAudienceRuns,
		"routing-anything":           doctorAudienceAdmin,
		"terraform":                  doctorAudienceAdmin,
		"no-such-check":              doctorAudienceEveryone,
	} {
		if got := doctorAudienceOf(id); got != want {
			t.Errorf("doctorAudienceOf(%q) = %q, want %q", id, got, want)
		}
	}
}
