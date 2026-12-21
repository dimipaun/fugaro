package cli

//fugaro:labels credentials

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/runner"
)

// The service builds the execution's env under names it cannot import, so the
// names the run's image reads are held here.
func TestLaunchEnvNamesAreTheRunnersOwn(t *testing.T) {
	env := credsvc.LaunchEnvFor(
		identitywire.LaunchRequest{Slip: "s", PersonSlip: "p", Services: []string{"redis"}},
		credsvc.Launched{Ticket: "t", URL: "https://svc.example.invalid", Review: true, KeysServed: true})
	got := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		got[k] = v
	}
	want := map[string]string{
		providers.EnvCredentialsServiceURL: "https://svc.example.invalid",
		config.ProviderKeysServedEnv:       config.ServedValue,
		runner.SlipEnv:                     "s",
		creds.PersonSlipEnv:                "p",
		backend.ServicesEnv:                "redis",
		runner.EnvReviewJob:                "1",
		identitywire.TicketEnv:             "t",
	}
	if len(got) != len(want) {
		t.Errorf("env %v, want exactly %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}
