package cli

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// TestImageBuildServedNamesNoSecret: a repository whose root is applied with
// the credentials service serving its builds submits a request that names no
// secret, whatever this machine's own budget.mode says (B4.9, D2076, D2077).
// The switch a build is judged on is the plan's own answer written back by that
// apply (localcfg.Repo.CredentialsServiceOn), which carries the published
// node's mode with it: a build that re-derived the switch from a machine's
// budget.mode — absent here, which reads off — would submit availableSecrets
// for a build account that holds no accessor on them, and Cloud Build refuses
// such a build.
//
// Mutation (run, restore): read lc.BudgetMode() in buildServiceURL instead of
// the applied root's record, and this test fails on the git credential in
// availableSecrets.
func TestImageBuildServedNamesNoSecret(t *testing.T) {
	serveBuildClassCLI(t)
	fb, f := cloudBuildCheckout(t, false)
	// No budget block at all is the loudest form of "no local budget.mode":
	// the build is uncounted and still submitted
	// (TestImageBuildWithoutABudgetBackendBuildsUncounted).
	dropBudgetBackend(t, f)
	f.appendConfig(t, "credentials_service: { url: "+credentialsServiceURL+" }\n")

	_, stderr, err := executeBuild(t, "image", "build", "--base", "b:1")
	if err != nil {
		t.Fatalf("a served repository's build failed: %v\n%s", err, stderr)
	}
	if buildPosts(fb) != 1 {
		t.Fatalf("the build was submitted %d times, want one", buildPosts(fb))
	}
	last := fb.Last()
	if v, ok := last["availableSecrets"]; ok && v != nil {
		t.Errorf("a served repository's build named secrets: availableSecrets = %v", v)
	}
	subs, _ := last["substitutions"].(map[string]any)
	if subs["_CREDENTIALS_SERVICE_URL"] != credentialsServiceURL {
		t.Errorf("the credential step was handed %v, want the installation's service %s", subs["_CREDENTIALS_SERVICE_URL"], credentialsServiceURL)
	}
}

// serveBuildClassCLI fills the class list with the build's own class for one
// test: the shipped list withdrew it (no build account may mint the ID token
// the service asks for), and the mechanism stays tested for its return.
func serveBuildClassCLI(t *testing.T) {
	t.Helper()
	saved := config.BuildServedSecretClasses
	config.BuildServedSecretClasses = []string{config.BuildSecretClassGit, config.BuildSecretClassBuild}
	t.Cleanup(func() { config.BuildServedSecretClasses = saved })
}

// TestImageBuildMountsAgainAfterTheBuildClassLeft is an installation whose
// repository root was applied while the build class was served (its record
// says the service serves it): with the class withdrawn the build mounts the
// git credential again and hands the credential step no address, because the
// build account cannot mint the ID token a fetch needs.
func TestImageBuildMountsAgainAfterTheBuildClassLeft(t *testing.T) {
	if config.BuildServesClass(config.BuildSecretClassBuild) {
		t.Fatalf("config.BuildServedSecretClasses = %v serves the build class, which no build account can authenticate for", config.BuildServedSecretClasses)
	}
	fb, f := cloudBuildCheckout(t, false)
	f.appendConfig(t, "credentials_service: { url: "+credentialsServiceURL+" }\n")
	if url, err := buildServiceURL(&localcfg.Config{CredentialsService: &localcfg.CredentialsService{URL: credentialsServiceURL},
		Repos: map[string]localcfg.Repo{"acme/app": {}}}, "acme/app", true); err != nil || url != "" {
		t.Fatalf("buildServiceURL = %q, %v, want no address for a build that mounts its credential", url, err)
	}

	_, stderr, err := executeBuild(t, "image", "build", "--base", "b:1")
	if err != nil {
		t.Fatalf("the build failed: %v\n%s", err, stderr)
	}
	last := fb.Last()
	if v, _ := last["availableSecrets"].(map[string]any); v == nil {
		t.Errorf("the build names no secret: availableSecrets = %v", last["availableSecrets"])
	}
	subs, _ := last["substitutions"].(map[string]any)
	if v := subs["_CREDENTIALS_SERVICE_URL"]; v != "" {
		t.Errorf("the credential step was handed %v, want no address: it would fetch instead of reading its mount", v)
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

// TestImageBuildRefusesAServedBuildOnAnOldBase: the wiring of the gate, not
// the predicate (TestTheBuildRefusesAServedBuildOnABaseThatPredatesTheFetch).
// A served build on a base older than the release that learned to read the
// service's address fails at its credential step, so it is refused before
// anything is submitted: a build-minute and a wait are what the refusal saves,
// and the fix it names is the one command that rebuilds the base.
//
// Mutation (verified, run and restored): drop the refuseServedOnOldBase call
// from runImageBuildCloud and the build is submitted.
func TestImageBuildRefusesAServedBuildOnAnOldBase(t *testing.T) {
	serveBuildClassCLI(t)
	fb, _ := cloudBuildCheckout(t, false)
	_, _, err := executeBuild(t, "image", "build", "--base", "ghcr.io/dimipaun/fugaro-base:0.26.0")
	if err == nil {
		t.Fatal("a served build on a base that predates the fetch was submitted")
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit %d, want a user error: %v", ExitCode(err), err)
	}
	for _, want := range []string{"0.26.0", Version, "fugaro update --base " + config.BaseKind} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if n := buildPosts(fb); n != 0 {
		t.Errorf("%d build(s) were submitted, want none: the refusal comes before the submission", n)
	}
}
