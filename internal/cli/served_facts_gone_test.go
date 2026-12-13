package cli

//fugaro:labels update

import (
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// D3932: provider_keys_served and stage_account_served feed nothing deployed
// (F3). The repository door still creates the repository's entry — the spec is
// built from it — but it writes neither fact, so the local config carries
// neither key, and internal/infra plans neither into a job.
//
// The profile launch is the one road the fact still travels: a shared job has
// no repository to record it on, so its launch reads the profile's own answer
// (credentialsServiceLaunchEnv) and carries config.ProviderKeysServedEnv from
// there. That road is unchanged by D3932 and pinned here so a later change
// cannot take it with the record.

// TestUpdateWritesNoServedFacts pins that the repository door writes neither
// fact. The rig is a served repository whose bundle holds this repository's
// provider entry and whose project publishes an allow-list — the state every
// condition of the first fact is met in — so the record wrote it true before
// D3932 and writes nothing now.
func TestUpdateWritesNoServedFacts(t *testing.T) {
	theLoaderReadsProviderEntries(t)
	cfg, problems := config.Parse([]byte(checkoutYAML(providerServedDoc, "api-key", "aurora", "")))
	if cfg == nil {
		t.Fatalf("the fixture's fugaro.yaml does not parse: %v", problems)
	}
	r := providerServedRig(t, "", providerServedProviders,
		providerServedBundle(t, providerEntry(t, providerServedProvider)))
	e := rigEngine(t, r.initRig, &initOptions{yes: true})
	got := providerServedDoor(t, e, cfg, providerServedPolicy(), config.BudgetObserve)
	if got.ProviderKeysServed != nil {
		t.Errorf("the record wrote provider_keys_served=%v, want no record: the fact feeds no job (D3932)", *got.ProviderKeysServed)
	}
	if got.StageAccountServed != nil {
		t.Errorf("the record wrote stage_account_served=%v, want no record: the fact feeds no job (D3932)", *got.StageAccountServed)
	}
}

// TestProfileLaunchStillCarriesServedEnv pins the road D3932 leaves alone: a
// launch on a profile the service serves still carries the fact in its plain
// environment, because a shared job has no repository entry to read it from.
func TestProfileLaunchStillCarriesServedEnv(t *testing.T) {
	lc := &localcfg.Config{
		CredentialsService: &localcfg.CredentialsService{URL: launchCredsURL},
		Repos:              map[string]localcfg.Repo{"acme/app": {Provider: "github"}},
		Profiles:           map[string]config.JobProfile{"standard": {Provider: "github"}},
	}
	got := credentialsServiceLaunchEnv(lc, "standard", "acme/app", "", false)
	want := []string{
		envCredentialsServiceURL + "=" + launchCredsURL,
		config.ProviderKeysServedEnv + "=" + config.ServedValue,
	}
	if !slices.Equal(got, want) {
		t.Errorf("a launch on a served profile put %v, want %v: the profile launch still reads the fact from the profile (credentialsServiceLaunchEnv, D3932)", got, want)
	}
}
