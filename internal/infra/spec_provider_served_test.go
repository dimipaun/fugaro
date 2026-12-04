package infra

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// R12's two facts at the READER (KS19,
// docs/keys-through-service/reconciliation.md F31 and F32).
//
// The owner's `fugaro update --repo` is the only place either fact is judged —
// the bundle's entries, the release the deployed service is on, the published
// allow-list and the stage accounts a repository mixes are all things a plan
// build cannot see: internal/infra reads no cloud — so `update` records each
// fact on the repository's entry in the local config, beside the switch that
// was already there, and the plan hands it to a job from that record
// (internal/cli's TestTheFactIsRecordedWhenEveryProviderEntryIsThere). This is
// that last step, and it is the one a run meets: its job carries the fact as
// an environment entry (C1's names, internal/config/provider_served.go), and
// the run reads it out of its own job rather than judging it again.
//
// Both facts are hung off the SWITCH here and not merely written beside it: a
// fact is planned only where the same record's switch is on, which is the same
// value the job's model mounts and its invoker grant are planned from
// (CredentialsServiceServes). A record that says a fact is on for a repository
// this plan holds off is therefore inert rather than wrong — the job has no
// address to a service holding the key and no accessor to reach it — which is
// what lets the installation door's backfill write the switch alone
// (internal/cli's backfillCredentialsServiceReady) and the whole upgrade stay
// one command.

// servedFactsInputs is the fixture this test reads the fact off: the api-key
// repository the credentials fixture already has, with one provider its config
// allows and the switch ON — the installation's block in the outputs, the
// record the update read out of the bundle, and a published mode that serves
// an api-key repository (D2071, F30).
//
// The mode carries an allow-list as well, because that is what the update's own
// reading requires for the fact (R12's third condition, F32) — this plan never
// reads it, and the record is where the two agree.
func servedFactsInputs(t *testing.T, facts func(*localcfg.Repo)) Inputs {
	t.Helper()
	in := repoRootInputs(t, `agent: { auth: `+config.AuthAPIKey+` }`)
	in.LC = parseLC(t, repoRootAPIKeyLC)
	serviceReady(t, in.LC, in.Repo)
	entry := in.LC.Repos[in.Repo]
	if facts != nil {
		facts(&entry)
	}
	in.LC.Repos[in.Repo] = entry
	in.Policy = &projectpolicy.Policy{Budget: projectpolicy.Budget{
		Mode:          config.BudgetObserve,
		AllowedModels: []string{"deepseek/*"},
	}}
	return in
}

// servedFactsRig plans that fixture with the switch ON: the credentials service
// in the installation's outputs, which is what the plan's own first condition
// of the switch reads (and, for this repository, the rest of them: an api-key
// auth on a project publishing observe is served, CredentialsServiceServes).
func servedFactsRig(t *testing.T, facts func(*localcfg.Repo)) RepoSpec {
	t.Helper()
	in := servedFactsInputs(t, facts)
	in.Installation.CredentialsService = credentialsService()
	rs, err := Repo(in)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

// withFacts is the two facts recorded as the update leaves them: written, and
// each on or off as the test states — never absent, which is the state of an
// entry no update has judged yet and the one the test's own arm pins
// separately.
func withFacts(providerKeys, stageAccount bool) func(*localcfg.Repo) {
	return func(r *localcfg.Repo) {
		r.ProviderKeysServed = localcfg.RecordSwitch(providerKeys)
		r.StageAccountServed = localcfg.RecordSwitch(stageAccount)
	}
}

// servedFactsRigOff is servedFactsRig with the installation's block taken out
// of its outputs and the record left exactly as it was: the switch OFF, and
// both facts still recorded true. It is the state a machine whose local config
// is ahead of cloud reads — the service taken out, an installation re-applied
// without it — and the one the AND with the switch exists for.
func servedFactsRigOff(t *testing.T) RepoSpec {
	t.Helper()
	in := servedFactsInputs(t, withFacts(true, true))
	rs, err := Repo(in)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}
