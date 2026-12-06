package infra

// CS11: the cloud side is planned from the table (docs/model-credentials-routing,
// implementation-plan.md). One test per clause of the task's acceptance:
//
//   - TestSpecFromTheTable — what a job mounts and whether it is told about the
//     credentials service come from the table and the pools and not from
//     agent.auth: no secret is mounted for a served source, the admission is
//     read per repository, and the release-1 bridge is what the same repository
//     plans without a table.
//   - TestTheServiceIsPlannedVertexWhereNamed — the installation plans Vertex
//     wherever a chain names it, which is the one fact the Vertex AI API and
//     the credentials service's own custom role are both gated on.
//   - TestNoJobAccountHoldsVertex — X8's release-2 clause: no job account and
//     no shared project job's account is planned the Vertex permission in any
//     budget mode, while the repository still reaches Vertex (the service calls
//     it on its own identity, CS11's own role).
//
// And two clauses of the key's retirement (docs/retire-agent-auth):
//
//   - TestServiceSwitchIsTheChainArm — the repository's switch is the table's
//     arm alone and its address is what a `vertex` repository gets (F5, D3326).
//   - TestVertexEnablementUnchanged — the retirement narrows nothing about
//     Vertex: reachesVertex keeps answering true (D3769(a)).
//
// The Terraform halves are deploy/terraform's own (TestTheServiceVertexRoleIsItsOwn,
// TestCredentialsServiceGrantsAreTheOneBundle, TestCredentialsServiceResourcesAreCounted)
// and the installation root's `credentials_service_vertex` run in
// installation.tftest.hcl.

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// chainAPIKeyAgent is the agent block of the fixtures the mounts are told
// apart by: `api-key` is the one auth whose own arm mounts the Anthropic key
// and the repository's provider key beside it, so a job that mounts nothing at
// all is the table's arm and no other.
const chainAPIKeyAgent = `agent: { auth: api-key }`

// chainVertexSource is the table whose Claude models go out on Vertex where the
// repository asking is admitted to it: the one source kind that is a single
// credential of the project and therefore carries an admission (D3182, R20).
const chainVertexSource = `model_routing:
  - match: "claude-*"
    chain:
      - { kind: vertex, admit: [acme/webapp] }
`

// chainTableLC is the fixture of TestSpecFromTheTable: repoRootAPIKeyLC — an
// api-key repository that mounts the Anthropic key and its own provider key —
// with a table over it: Vertex where this repository is admitted, the
// launcher's own pool otherwise (a source that admits every repository and
// reaches no Vertex, the project naming no pool at all).
const chainTableLC = repoRootAPIKeyLC + chainVertexSource + `      - { kind: launcher-pool }
`

// chainElsewhereLC is the same table with its only source admitted to another
// repository: what the plan answers for acme/webapp then is that this project's
// table serves it nothing at all, so the release-1 bridge is still its answer.
const chainElsewhereLC = repoRootAPIKeyLC + `model_routing:
  - match: "claude-*"
    chain:
      - { kind: anthropic, admit: [acme/other] }
`

// chainVertexPoolLC names Vertex through a pool rather than through the vertex
// kind: a pool's member may be the built-in vertex credential, which no
// installation defines (config.CredentialVertex, D1624).
const chainVertexPoolLC = repoRootLC + `pools:
  - { name: subscriptions, owner: owner@example.com, members: [vertex] }
model_routing:
  - match: "claude-*"
    chain:
      - { kind: pool, pool: subscriptions }
`

// chainLauncherPoolLC is a table whose only source is the launcher's own pool:
// a source that names NO pool in the table (which pool serves is decided per
// run, D3176), so the plan has no member list to read and answers the walk's
// own direction — the pool a launcher may designate is one that may hold the
// built-in Vertex credential.
const chainLauncherPoolLC = repoRootLC + `model_routing:
  - match: "claude-*"
    chain:
      - { kind: launcher-pool }
`

// chainAnthropicLC is a table that names no Vertex anywhere: the project's own
// Anthropic key, admitted to this repository, and nothing else.
const chainAnthropicLC = repoRootLC + `model_routing:
  - match: "claude-*"
    chain:
      - { kind: anthropic, admit: [acme/webapp] }
`

// repoLineRE is the repository line of the fixtures below, read to be written
// with the Vertex record on it.
var repoLineRE = regexp.MustCompile(`(?m)^(  acme/webapp: .*github_app_id: "[0-9]+")( \})$`)

// vertexRecordOf is a fixture with the fact `fugaro update` records for a
// repository whose runs reach Vertex (localcfg.Repo.Vertex, written out of
// RepoSpec.UsesVertex): what the installation's own plan reads the Vertex AI
// API from when neither the repository's file nor the project's table names
// Vertex where this reader can see it.
func vertexRecordOf(lc string) string {
	out := repoLineRE.ReplaceAllString(lc, `$1, vertex: true$2`)
	if out == lc {
		panic("the fixture's repos block moved: vertexRecordOf no longer records the Vertex repository")
	}
	return out
}

// enforceBudgetLC is the budget block an enforcing project records. It is the
// installation's own copy of the mode: the repository root's plan reads the
// published node instead (Inputs.Policy), and an installation that has
// converged holds the same fact in both.
const enforceBudgetLC = "budget: { mode: enforce, per_run_usd: 20 }\n"

// observeBudgetLC is the same block with the mode release 1 leaves alone.
const observeBudgetLC = "budget: { mode: observe }\n"

// repoRootWithoutService plans the same repository fixture on the installation
// as it is when the switch was never turned on: no credentials service in the
// installation's outputs and no readiness record for the repository, which is
// the pair repoRootServed turns on.
func repoRootWithoutService(t *testing.T, agent, lc, mode string) RepoSpec {
	t.Helper()
	in := repoRootInputs(t, agent)
	in.LC = parseLC(t, lc)
	in.Policy = &projectpolicy.Policy{Budget: projectpolicy.Budget{Mode: mode}}
	rs, err := Repo(in)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

// providerMountOf reports whether a model-mount list holds a provider's key,
// which is the one model credential the release-1 bridge's `anthropic` arm
// deliberately leaves mounted (R6, D1634).
func providerMountOf(mounts []string) bool {
	return slices.ContainsFunc(mounts, func(m string) bool {
		env, _, _ := strings.Cut(m, "=")
		return config.IsProviderKeyEnv(env)
	})
}

// mountKindsOf is a model-mount list as the three names a reader can check it
// by: the two Claude credentials, the provider keys, and anything else.
func mountKindsOf(mounts []string) (claude, provider, other []string) {
	for _, m := range mounts {
		env, _, _ := strings.Cut(m, "=")
		switch {
		case slices.Contains(config.ModelSecretEnvs, env):
			claude = append(claude, m)
		case config.IsProviderKeyEnv(env):
			provider = append(provider, m)
		default:
			other = append(other, m)
		}
	}
	return claude, provider, other
}

// TestSpecFromTheTable is CS11's first clause: the infra spec derives what a job
// mounts and whether it is told about the service from the table and the pools,
// not from agent.auth.
//
// The facts it pins, in order: a repository the table serves mounts no model
// credential at all and is told about the service, whatever its agent.auth says
// (the fixture's is `api-key`, whose own arm mounts the Anthropic key and the
// provider's key); a repository the table's sources are not admitted to is
// served the same as the bridge — nothing about the job is planned from a chain
// that does not reach it; and the control, the same repository with no table at
// all, is the release-1 bridge, which since KS13 serves an auth in the list too
// (R10): the two arms agree on the mounts, and the table is what
// puts a repository on the service for the chains its file does not name.
func TestSpecFromTheTable(t *testing.T) {
	served := repoRootServed(t, chainAPIKeyAgent, chainTableLC, config.BudgetObserve)
	if !served.CredentialsServiceServed() {
		t.Error("the table serves this repository and the spec does not say so: a served source is the service's, so none of the job's model credentials is the run's to mount")
	}
	if served.Installation.CredentialsService == nil {
		t.Error("the spec does not tell the job about the service although a chain of the table has a source this repository is admitted to: the run then reaches no credential its chain names")
	}
	for _, name := range slices.Sorted(maps.Keys(served.Workflows)) {
		if mounts := modelMountsOf(served.Workflows[name]); len(mounts) > 0 {
			t.Errorf("the %s job still mounts %v: no secret is mounted for a served source", name, mounts)
		}
	}

	// A table whose sources are admitted to another repository serves this one
	// nothing: the plan is the bridge's, every mount the bridge keeps stays, and
	// the two repositories of one table plan differently — which is the
	// per-repository admission D3182 is about.
	off := repoRootServed(t, chainAPIKeyAgent, chainElsewhereLC, config.BudgetObserve)
	bridge := repoRootServed(t, chainAPIKeyAgent, repoRootAPIKeyLC, config.BudgetObserve)
	if off.CredentialsServiceServed() != bridge.CredentialsServiceServed() {
		t.Errorf("a table that admits this repository nowhere is served %t, and the same repository with no table at all %t: the bridge is what is left for a repository the table does not place", off.CredentialsServiceServed(), bridge.CredentialsServiceServed())
	}
	if got, want := modelMountsOf(off.Workflows["web"]), modelMountsOf(bridge.Workflows["web"]); !slices.Equal(got, want) {
		t.Errorf("a table that admits this repository nowhere leaves it mounting %v, and the same repository with no table mounts %v: nothing about the job is planned from a chain that does not reach it", got, want)
	}

	// A `vertex` repository is the case agent.auth cannot answer at all: the
	// service is not a credential Vertex is held in — the service calls Vertex
	// on its own identity (D3174) — so CredentialsServiceServes answers false
	// for that auth. The address still reaches such a repository, and it reads
	// the installation's own block alone, with no table and no switch's vouch
	// (D3326, IS9): it is what the run fetches its workflow secrets through and
	// what its git path reads. Its model path does not move with it, which is
	// the half the assertion below keeps.
	vertex := repoRootServed(t, repoRootVertexAgent, chainTableLC, config.BudgetObserve)
	if vertex.Installation.CredentialsService == nil {
		t.Error("a table that names Vertex does not tell the job about the service: nothing else can reach Vertex for it, so the run has no way to make the call its chain names")
	}
	vertexBridge := repoRootServed(t, repoRootVertexAgent, repoRootLC, config.BudgetObserve)
	if vertexBridge.Installation.CredentialsService == nil {
		t.Error("a vertex repository with no table is told about no service, want the installation's own block: the vertex arm of the address reads that block and no table at all (D3326, IS9), so the release-1 bridge and a table that names Vertex plan the same address for it")
	}
	if vertexBridge.CredentialsServiceServed() {
		t.Error("a vertex repository with no table is served: the address moves its git path and the workflow secrets it fetches, and no model credential of its own — its calls go out on the job's own account (D3174, F17)")
	}

	// And the gate the table does not escape: a table is no service. On an
	// installation that never opted in — or one whose root has not recorded this
	// repository ready — nothing can hand the run a credential, so the table's
	// answer is not read at all and the job keeps every mount it would have had.
	// The drop and the address are one decision: taking the mounts while
	// CredentialsService stays nil is a run that reaches no model credential and
	// has no way to ask for one, which is the state the gate exists to prevent.
	unserved := repoRootWithoutService(t, chainAPIKeyAgent, chainTableLC, config.BudgetObserve)
	if unserved.CredentialsServiceServed() {
		t.Error("a table-served repository on an installation with no credentials service is served: nothing serves it, so its own mounts must stay")
	}
	if unserved.Installation.CredentialsService != nil {
		t.Error("the spec tells a job about a credentials service the installation does not have")
	}
}

// TestTheServiceIsPlannedVertexWhereNamed is CS11's second clause: the
// credentials service's own account is planned the Vertex permission wherever a
// chain names Vertex, which is what the installation's one Vertex fact is for.
//
// What the installation plans is InstallationSpec.EnableVertex — the root's
// var.enable_vertex — and two things hang off it: modules/installation/apis.tf
// enables aiplatform.googleapis.com from it, and credentials.tf's own local
// gates the service's custom Vertex role and its binding on it. So this test is
// that fact, read for the three shapes a chain names Vertex in and for one that
// names it nowhere; the role itself, its one permission and its being a custom
// role rather than a predefined one are deploy/terraform's half
// (TestTheServiceVertexRoleIsItsOwn, and the installation root's
// credentials_service_vertex run).
func TestTheServiceIsPlannedVertexWhereNamed(t *testing.T) {
	// named is what the TABLE says — ChainsNameVertex and this repository's own
	// plan, which are false for a repository whose file records Vertex and whose
	// project names it nowhere. enabled is what the installation plans, which is
	// the record and the table together: the record is what `fugaro update`
	// wrote out of a previous plan, so an installation that has not converged on
	// a table naming Vertex still gets the API from it.
	for _, tc := range []struct {
		name    string
		lc      string
		named   bool
		enabled bool
	}{
		{"the vertex kind", repoRootLC + chainVertexSource, true, true},
		{"a pool whose members hold the built-in vertex credential", chainVertexPoolLC, true, true},
		{"a launcher-pool source, which names no pool in the table", chainLauncherPoolLC, true, true},
		{"the recorded per-repository fact", vertexRecordOf(repoRootLC), false, true},
		{"the project's own Anthropic key and no Vertex anywhere", chainAnthropicLC, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lc := parseLC(t, tc.lc)
			if got := ChainsNameVertex(lc); got != tc.named {
				t.Errorf("ChainsNameVertex = %v, want %v: it reads the table's chains and no repository's own record", got, tc.named)
			}
			if got := ChainPlanFor(lc, "acme/webapp").Vertex; got != tc.named {
				t.Errorf("the repository's own plan says Vertex = %v, want %v", got, tc.named)
			}
			s, err := Installation(lc, InstallOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if s.EnableVertex != tc.enabled {
				t.Errorf("var.enable_vertex = %v, want %v: the Vertex AI API and the credentials service's own permission are both planned from this one fact, so a chain that names Vertex and leaves it false is a run whose call is denied", s.EnableVertex, tc.enabled)
			}
		})
	}
}

// TestNoJobAccountHoldsVertex is X8's release-2 clause: no job's account and no
// shared project job's account is planned roles/aiplatform.user, in any budget
// mode. Only the credentials service's account holds it, through its custom
// role (CS11), and the repository still reaches Vertex — the API stays enabled
// and the service keeps its own permission.
//
// Release 1 (CS11) took the grant away under `budget.mode: enforce` alone,
// where a Vertex run is refused at bootstrap anyway, and left it on `observe`,
// where an in-flight run really did authenticate to Vertex with its own job
// account. Release 2 takes it away there too, which is safe only because no
// image that calls Vertex on the job's identity may still launch: X1's
// image-age gate refuses such an image before it starts.
func TestNoJobAccountHoldsVertex(t *testing.T) {
	// The repository job, read through the served chain (the table, not the
	// repository's own record), in each budget mode.
	for _, mode := range []string{config.BudgetObserve, config.BudgetEnforce} {
		t.Run(mode, func(t *testing.T) {
			budget := observeBudgetLC
			if mode == config.BudgetEnforce {
				budget = enforceBudgetLC
			}
			rs := repoRootServed(t, repoRootVertexAgent, vertexRecordOf(repoRootLC)+budget, mode)
			if len(rs.Workflows) == 0 {
				t.Fatal("the fixture plans no job: the assertions below would be vacuous")
			}
			for _, name := range slices.Sorted(maps.Keys(rs.Workflows)) {
				if got := rs.Workflows[name].Vertex; got {
					t.Errorf("the %s job's account is still planned the Vertex permission on a %s project: module.repo.module.workflow's google_project_iam_member.vertex is the grant release 2 removes, and an image that calls Vertex on that identity is already refused by X1's image-age gate", name, mode)
				}
			}
			// The service's half is the other half of the same fact: if the
			// spec stopped saying the repository reaches Vertex, the API would
			// be disabled and the service planned no permission at all, and a
			// table-served repository's calls could not be made (D3174).
			if !rs.UsesVertex() {
				t.Errorf("the spec stops saying the repository reaches Vertex on a %s project: the installation would disable the API and plan the service no permission", mode)
			}
			// The module's address set is the other half of the removed grant:
			// an address left behind is a root whose apply fails.
			if got := rs.Addresses(); slices.ContainsFunc(got, func(a string) bool { return strings.HasSuffix(a, "google_project_iam_member.vertex[0]") }) {
				t.Errorf("the root's addresses still hold google_project_iam_member.vertex[0]: %v", got)
			}
		})
	}

	// The installation's own plan, which is where the shared project jobs are:
	// the same mode, read from the config the installation holds rather than
	// from a published node. No shared job holds the permission either, and the
	// API stays enabled so the service can.
	for _, mode := range []string{config.BudgetObserve, config.BudgetEnforce} {
		t.Run("shared jobs/"+mode, func(t *testing.T) {
			budget := observeBudgetLC
			if mode == config.BudgetEnforce {
				budget = enforceBudgetLC
			}
			s, err := Installation(parseLC(t, chainProjectLC(budget)), InstallOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if !s.EnableVertex {
				t.Fatal("the fixture plans var.enable_vertex false: the assertions below would be vacuous")
			}
			if len(s.ProjectJobs) == 0 {
				t.Fatal("the fixture plans no shared project job")
			}
			for _, name := range slices.Sorted(maps.Keys(s.ProjectJobs)) {
				if got := s.ProjectJobs[name].Vertex; got {
					t.Errorf("the shared %s job's account is still planned the Vertex permission on a %s project: module.project's google_project_iam_member.vertex is the grant release 2 removes", name, mode)
				}
			}
		})
	}
}

// chainProjectLC is the shared-job fixture: the project profile fixtures a
// shared job is built from (projectjobs_test.go's own), with the Vertex fact
// recorded on the repository and the budget block given — the two facts the
// installation's own plan reads its Vertex answer from.
func chainProjectLC(budget string) string {
	repo := vertexRecordOf(projectJobRepoLC)
	if repo == projectJobRepoLC {
		panic("projectJobRepoLC moved: chainProjectLC no longer records the Vertex repository")
	}
	return m4LocalConfig + repo + m5Additions + budget + credentialsServiceLCBlock + projectProfilesLCBlock
}

// TestServiceSwitchIsTheChainArm is F5's clause and RA12's red step: the
// repository's switch is the table's arm alone — CredentialsServiceServesChains
// — and its address is what a `vertex` repository gets, the installation's own
// block handed to every repository of it (CredentialsServiceAddress(installed,
// "vertex"), D3326/F17).
//
// The premise is A2: a repository's file can no longer set agent.auth, so
// config.Resolve drops the key and every Config a file resolves to reads
// `vertex` — the release-1 bridge that read the auth answered false for every
// run on main. The fixtures below therefore set the auth on the resolved Config,
// which is the only way a Config still carries one (a hand-built spec, or a
// reader of the raw document), and the switch is what must not read it: a
// repository the table serves is served whatever its Config says, and one the
// table places nowhere is not served even when its Config names `api-key`, the
// one auth the old bridge answered true for.
//
// That last fixture is the red step: before this change the bridge's arm alone
// served it, so the assertion below fails while the switch still reads the auth
// its Config carries.
func TestServiceSwitchIsTheChainArm(t *testing.T) {
	// spec plans the fixture with the auth set on the Config after the file was
	// resolved, which is what an auth in a Config means now.
	spec := func(auth, lc string) RepoSpec {
		t.Helper()
		in := repoRootInputs(t, "")
		in.LC = parseLC(t, lc)
		in.Installation.CredentialsService = credentialsService()
		in.Policy = &projectpolicy.Policy{Budget: projectpolicy.Budget{Mode: config.BudgetObserve}}
		in.Cfg.Agent.Auth = auth
		rs, err := Repo(in)
		if err != nil {
			t.Fatal(err)
		}
		return rs
	}

	// The table's own arm.
	if served := spec("", chainTableLC); !served.CredentialsServiceServed() {
		t.Error("the table serves this repository and the spec does not say so")
	}
	// The bridge's arm is gone: a repository the table places nowhere is not
	// served, although its Config names `api-key`.
	if spec(config.AuthAPIKey, chainElsewhereLC).CredentialsServiceServed() {
		t.Error("a repository the table places nowhere is served: the switch still reads the auth its Config carries")
	}
	// The address is not the switch: the installation's block reaches a
	// repository the service serves no credential of, and the fact travelling
	// beside it is false (D3326, F17).
	if spec(config.AuthAPIKey, chainElsewhereLC).Installation.CredentialsService == nil {
		t.Error("a repository the table places nowhere is handed no service block: the address is the installation's, and a run fetches its workflow secrets through it")
	}
	// And the auth is read nowhere in either answer: Configs that differ only in
	// the auth they carry get the same switch and the same address.
	for _, tc := range []struct{ auth, lc string }{
		{config.AuthAPIKey, chainElsewhereLC},
		{"vertex", chainElsewhereLC},
		{"", chainElsewhereLC},
		{config.AuthCascade, chainTableLC},
		{"", chainTableLC},
	} {
		got := spec(tc.auth, tc.lc)
		want := spec("vertex", tc.lc)
		if got.CredentialsServiceServed() != want.CredentialsServiceServed() {
			t.Errorf("auth %q: the switch answers %v, and the same repository with auth `vertex` answers %v: it still reads the auth", tc.auth, got.CredentialsServiceServed(), want.CredentialsServiceServed())
		}
		if (got.Installation.CredentialsService == nil) != (want.Installation.CredentialsService == nil) {
			t.Errorf("auth %q: the address answers %v, and the same repository with auth `vertex` answers %v: it still reads the auth", tc.auth, got.Installation.CredentialsService != nil, want.Installation.CredentialsService != nil)
		}
	}
}

// TestVertexEnablementUnchanged is D3769(a): removing the auth narrows nothing
// about Vertex. repoCtx.reachesVertex keeps the answer every repository had on
// main — true, because agent.auth resolved to `vertex` for every file (A2) — so
// RepoSpec.UsesVertex stays true, and everything planned from it stays where it
// is: the localcfg.Repo.Vertex record `fugaro update` writes out of that answer,
// the installation's var.enable_vertex (apis.tf's aiplatform API and
// credentials.tf's own Vertex role and binding) and local.credentials_vertex_on,
// which is var.enable_vertex and the switch together.
//
// The fixtures are the shapes that would narrow if the term went: a file that
// names no auth, and a table that names Vertex nowhere.
func TestVertexEnablementUnchanged(t *testing.T) {
	for _, tc := range []struct{ name, agent, lc string }{
		{"a file that names no auth and no table", "", repoRootLC},
		{"a table that names only the project's own Anthropic key", "", chainAnthropicLC},
		{"a file that names vertex and a table that names it nowhere", repoRootVertexAgent, chainAnthropicLC},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rs := repoRootWithoutService(t, tc.agent, tc.lc, config.BudgetObserve)
			if !rs.ReachesVertex {
				t.Error("the repository stops reaching Vertex: the installation would disable the API and plan the credentials service no Vertex role, and a run whose chain calls Vertex could not be served (D3174)")
			}
			if !rs.UsesVertex() {
				t.Error("RepoSpec.UsesVertex stops answering true: `fugaro update` writes that answer as localcfg.Repo.Vertex, which is what the installation's own plan reads var.enable_vertex from")
			}
		})
	}
	// The installation's half: the record written from that answer keeps the API
	// and the service's Vertex role planned, with no chain naming Vertex.
	s, err := Installation(parseLC(t, vertexRecordOf(repoRootLC)), InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !s.EnableVertex {
		t.Error("var.enable_vertex is false for an installation whose recorded repository reaches Vertex: local.credentials_vertex_on hangs off it, so the credentials service loses its own Vertex role")
	}
}
