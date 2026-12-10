package cli

//fugaro:labels run

import (
	"context"
	"testing"

	"github.com/dimipaun/fugaro/internal/credsvc"
)

// poolEveryModelTableYAML is a table that routes every model a run can call —
// the wildcard entry is what lets these tests say nothing about which models
// the fixture's rungs happen to name — with a chain that names the launcher's
// pool beside a project pool: the chain `--pool` needs, since a name resolves
// only where a chain of the run's models names that source (D3176).
const poolEveryModelTableYAML = `model_routing:
    - match: "*"
      chain:
        - kind: pool
          pool: team
        - kind: launcher-pool
`

// poolWithoutLauncherTableYAML is the same table with the launcher's pool left
// out of the chain: a run launched against it from a named pool has nowhere for
// the name to resolve, which is the state the launch has to refuse with the
// fix rather than start a run nothing serves from that pool.
const poolWithoutLauncherTableYAML = `model_routing:
    - match: "*"
      chain:
        - kind: pool
          pool: team
`

// poolModelRepoYAML is the cascade checkout with the run's model written down:
// the launcher prices and judges a run by the models the file resolves to
// (launchRunModels), so a fixture that leaves the model to the installation's
// default names one this test cannot spell, and every arm below would read an
// empty model set.
//
// agent.model is a lifted key (R1, D3237), and the arms therefore move the
// fixture's base image to liftRefusalSince, past both releases that judge it:
// l8Since stops reading the key, and release B refuses a repository that still
// writes it (XB1, XB4), so either release's own image gate would answer with
// L8's refusal rather than the one these tests read. The model is the project
// layer's (S1, D3237), so poolFixture publishes it there and keeps the key in
// the file.
const poolModelRepoYAML = `version: 1
project: aurora
git:
  provider: github
  base_branch: main
agent:
  model: claude-sonnet-5-5
workflows:
  web:
    checkout: clone
    commands:
      build: sh build.sh
      test: sh test.sh
    timeouts: { total: 5m, stage: 2m, verify: 1m, finalize_reserve: 30s }
`

// poolFixture is the switched-on installation these arms launch on: the cascade
// fixture whose repository names its model, the model-bearing image, the
// table and the credentials service's address. Every `--pool` arm reads the
// same two facts from it, and a refusal that is not the flag's own — an image
// too old for agent.model, a service the launch cannot reach — would be a test
// of something else.
func poolFixture(t *testing.T, table string) *projectJobFixture {
	t.Helper()
	f := newCascadeProjectJobFixture(t, poolModelRepoYAML)
	projectJobCheckoutYAML(t, publishFilePins(t, f.cloudFixture, poolModelRepoYAML))
	f.rewriteConfig(t, "fugaro-base/fugaro-base:"+nodeRelease, "fugaro-base/fugaro-base:"+shiftRelease(t, nodeRelease, 1))
	f.appendConfig(t, table)
	f.appendConfig(t, "credentials_service:\n  url: "+credentialsServiceFixtureURL+"\n")
	return f
}

// stubSlipGrant replaces the grant call for the rest of the test and answers
// every request the fixture's service would have answered, so the request the
// launcher really makes is the one asserted (the seam run_slip_test.go's rig
// uses). It returns a reader of the requests in order and a counter.
func stubSlipGrant(t *testing.T) (func() []credsvc.SlipGrantRequest, func() int) {
	t.Helper()
	var asked []credsvc.SlipGrantRequest
	prev := slipGrant
	slipGrant = func(_ context.Context, _ string, req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		asked = append(asked, req)
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	}
	t.Cleanup(func() { slipGrant = prev })
	return func() []credsvc.SlipGrantRequest { return asked }, func() int { return len(asked) }
}
