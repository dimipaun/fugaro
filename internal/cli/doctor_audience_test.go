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
		"batch-block":                doctorAudienceRuns,
		"batch-apis":                 doctorAudienceRuns,
		"batch-opt-in":               doctorAudienceRuns,
		"batch-link-grant":           doctorAudienceRuns,
		"batch-budget-seal":          doctorAudienceRuns,
		"batch-job-definition":       doctorAudienceRuns,
		"batch-image-family":         doctorAudienceRuns,
		"batch-network":              doctorAudienceRuns,
		"batch-subnetwork":           doctorAudienceRuns,
		"batch-job-image":            doctorAudienceRuns,
		"batch-launcher-iam":         doctorAudienceRuns,
		"batch-run-accounts":         doctorAudienceRuns,
		"batch-run-account-roles":    doctorAudienceRuns,
		"workspace-service":          doctorAudienceRuns,
		"workspace-node":             doctorAudienceRuns,
		"workspace-pool":             doctorAudienceRuns,
		"workspace-route":            doctorAudienceRuns,
		"workspace-firebase":         doctorAudienceRuns,
		"bundle-bitbucket-token":     doctorAudienceRuns,
		"bitbucket-token-valid":      doctorAudienceRuns,
		"bitbucket-token-valid--x":   doctorAudienceRuns,
		"routing-table":              doctorAudienceRuns,
		"project-secret-scope-stale": doctorAudienceRuns,
		"batch-cost":                 doctorAudienceAdmin,
		"batch-log-sink":             doctorAudienceAdmin,
		"batch-reaper-job":           doctorAudienceAdmin,
		"workspace-pin":              doctorAudienceAdmin,
		"workspace-personal-token":   doctorAudienceAdmin,
		"secret-rotation-age":        doctorAudienceEveryone,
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
