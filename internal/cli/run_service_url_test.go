package cli

//fugaro:labels run

import (
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// TestEveryRunReachesTheService: whatever job a launch lands on, an installed
// service's address is on it (G11, R1); a deployed review-only job's comes from
// its deployment, a profile job's review is told like any run on one.
func TestEveryRunReachesTheService(t *testing.T) {
	url := envCredentialsServiceURL + "=" + launchCredsURL
	lc := &localcfg.Config{
		CredentialsService: &localcfg.CredentialsService{URL: launchCredsURL},
		Profiles:           map[string]config.JobProfile{"standard": {Provider: "github"}},
		Repos:              map[string]localcfg.Repo{"acme/app": {Provider: "github"}},
	}
	for name, profile := range map[string]string{"repository job": "", "shared job": "standard", "undeclared profile": "other"} {
		got := credentialsServiceLaunchEnv(lc, profile, "acme/app", "", false)
		if len(got) == 0 || got[0] != url {
			t.Errorf("%s: env = %v, want it to start with %s", name, got, url)
		}
	}
	for name, c := range map[string]struct {
		job  *launchProjectJob
		want bool
	}{
		"review on a profile job":         {&launchProjectJob{Profile: "standard", ProfileJob: true}, true},
		"review on a deployed review job": {&launchProjectJob{Profile: "standard"}, false},
		"review with no job":              {nil, false},
	} {
		deployed := reviewOnDeployedJob(true, c.job)
		got := credentialsServiceLaunchEnv(lc, "standard", "acme/app", "", deployed)
		if (len(got) == 0) != deployed || deployed == c.want {
			t.Errorf("%s: deployed = %v, env = %v; a profile job's review carries the address, a deployed review job's own deployment does", name, deployed, got)
		}
	}
	if got := credentialsServiceLaunchEnv(&localcfg.Config{}, "standard", "acme/app", "", false); slices.Contains(got, url) {
		t.Errorf("no installed service: env = %v", got)
	}
}
