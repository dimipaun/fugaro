package cli

//fugaro:labels run

import (
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// TestEveryRunReachesTheService: whatever job a launch lands on, an installed
// service's address is on it (G11, R1); a review's comes from its deployment.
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
	if got := credentialsServiceLaunchEnv(lc, "standard", "acme/app", "", true); got != nil {
		t.Errorf("review: env = %v, want none (its deployment carries the address)", got)
	}
	if got := credentialsServiceLaunchEnv(&localcfg.Config{}, "standard", "acme/app", "", false); slices.Contains(got, url) {
		t.Errorf("no installed service: env = %v", got)
	}
}
