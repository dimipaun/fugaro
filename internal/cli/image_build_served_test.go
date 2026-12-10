package cli

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// serveBuildClassCLI fills the class list with the build's own class for one
// test: the shipped list withdrew it (no build account may mint the ID token
// the service asks for), and the mechanism stays tested for its return.
func serveBuildClassCLI(t *testing.T) {
	t.Helper()
	saved := config.BuildServedSecretClasses
	config.BuildServedSecretClasses = []string{config.BuildSecretClassGit, config.BuildSecretClassBuild}
	t.Cleanup(func() { config.BuildServedSecretClasses = saved })
}

// TestBuildServiceURLForAWithdrawnBuildClass: the class the shipped list
// withdrew is no address at all, whatever the root records — the build mounts
// its own credential again, and a request handed the service's address would
// ask its credential step for a fetch the root's accessors no longer allow.
//
// Mutation (run, restore): move the BuildServesClass check in buildServiceURL
// below the appliedBuildMountsServed one, and this test fails on the address.
func TestBuildServiceURLForAWithdrawnBuildClass(t *testing.T) {
	if config.BuildServesClass(config.BuildSecretClassBuild) {
		t.Fatalf("config.BuildServedSecretClasses = %v serves the build class, which no build account can authenticate for", config.BuildServedSecretClasses)
	}
	url, err := buildServiceURL(&localcfg.Config{CredentialsService: &localcfg.CredentialsService{URL: credentialsServiceURL},
		Repos: map[string]localcfg.Repo{"acme/app": {}}}, "acme/app", true)
	if err != nil || url != "" {
		t.Fatalf("buildServiceURL = %q, %v, want no address for a build that mounts its credential", url, err)
	}
}

// TestBuildServiceURLReadsThePlanAndTheAppliedRoot: the switch a build is
// submitted with is this run's plan where it has one, and the repository's
// applied root otherwise, and a served repository this config records no
// address for is refused rather than submitted without one (B4.9).
func TestBuildServiceURLReadsThePlanAndTheAppliedRoot(t *testing.T) {
	serveBuildClassCLI(t)
	cases := []struct {
		name    string
		lc      *localcfg.Config
		plan    bool
		wantURL string
		wantErr string
	}{
		{
			name: "an installation with no service has nothing to switch to",
			lc:   &localcfg.Config{Repos: map[string]localcfg.Repo{"acme/app": {}}},
		},
		{
			name: "a repository this config holds no entry for",
			lc:   &localcfg.Config{CredentialsService: &localcfg.CredentialsService{URL: "https://c.example.invalid"}},
		},
		{
			name: "the applied root answers for a build with no plan of its own",
			lc: &localcfg.Config{CredentialsService: &localcfg.CredentialsService{URL: "https://c.example.invalid"},
				Repos: map[string]localcfg.Repo{"acme/app": {}}},
			wantURL: "https://c.example.invalid",
		},
		{
			name: "the entry is matched the way the plan matches it",
			lc: &localcfg.Config{CredentialsService: &localcfg.CredentialsService{URL: "https://c.example.invalid"},
				Repos: map[string]localcfg.Repo{"ACME/App": {}}},
			wantURL: "https://c.example.invalid",
		},
		{
			name: "this run's plan is what the converge's own build reads",
			lc: &localcfg.Config{CredentialsService: &localcfg.CredentialsService{URL: "https://c.example.invalid"},
				Repos: map[string]localcfg.Repo{"acme/app": {}}},
			plan:    true,
			wantURL: "https://c.example.invalid",
		},
		{
			name:    "a served repository this config has no address for",
			lc:      &localcfg.Config{Repos: map[string]localcfg.Repo{"acme/app": {}}},
			plan:    true,
			wantErr: "records no address for it",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			url, err := buildServiceURL(tc.lc, "acme/app", tc.plan)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("url %q, err %v, want a refusal naming %q", url, err, tc.wantErr)
				}
				if ExitCode(err) != ExitUserError {
					t.Errorf("exit %d, want a user error", ExitCode(err))
				}
				return
			}
			if err != nil || url != tc.wantURL {
				t.Fatalf("url %q, err %v, want %q", url, err, tc.wantURL)
			}
		})
	}
}
