package cli

//fugaro:labels update

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/infra"
)

// baseBesideADefaultRig is an installation at 0.41.x: the profile's `base`
// job is deployed and the catalog now marks a team entry default, so the
// document this run applies declares the team entry's job and no `base`.
func baseBesideADefaultRig(t *testing.T) (r *convergeRig, base, team string) {
	t.Helper()
	r, _, kept := retireJobsRig(t)
	declaring(t, r, "team-a", "team-b")
	r.appendConfig(t, "image_catalog:\n  entries:\n    - name: team\n      default: true\n      tags: [node]\n      source: { kind: inline, inline: \"FROM scratch\\n\" }\n")
	registerInstallation(t, r.initRig)
	base = gcp.ProfileJobName("standard", "base")
	team = gcp.ProfileJobName("standard", "team")
	r.script["show -json@installation"] = map[string]any{"stdout": projectJobStateDoc(t,
		projectJobState{Name: kept, Labels: projectJobStateLabels("standard", "github", "team-b")},
		projectJobState{Name: base, Profile: true, Labels: profileJobStateLabels("standard", "base")})}
	r.run.AddJob(base, "2", "8Gi")
	r.run.SetJob(base, profileJobStateLabels("standard", "base"), "image")
	return r, base, team
}

func TestUpdateRetiresBaseBesideADefault(t *testing.T) {
	r, base, _ := baseBesideADefaultRig(t)
	r.save(t)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if d := r.run.JobDeletes(); !slices.Contains(d, base) {
		t.Errorf("deleted jobs = %v; want %s: a team entry is the default now\n%s", d, base, out)
	}
}

func TestUpdateKeepsBaseWithARunInFlight(t *testing.T) {
	r, base, _ := baseBesideADefaultRig(t)
	// The release behind's record, which the carry puts back for a kept job.
	writePrevVars(t, r, map[string]any{infra.ProfileJobsKey: map[string]any{
		base: map[string]any{"profile": "standard", "entry": "base", "job": base},
	}})
	r.save(t)
	r.run.Start(base)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if d := r.run.JobDeletes(); slices.Contains(d, base) {
		t.Errorf("deleted jobs = %v; want not %s: a run is on it", d, base)
	}
	if !r.run.HasJob(base) {
		t.Errorf("the %s job is gone; want it kept while a run is on it", base)
	}
	if !strings.Contains(out, "left for a later update") {
		t.Errorf("the run did not say the job stays:\n%s", out)
	}
}
