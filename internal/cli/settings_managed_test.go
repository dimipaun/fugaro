package cli

//fugaro:labels settings

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	storage "google.golang.org/api/storage/v1"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	managed "github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
)

// settings_managed.go's tests: the settings handoff row of the managed plan's
// §2, read the way the two commands run it — through the command, in a coding
// agent's session, against the fakes and one file:// bucket. Nothing here
// contacts a cloud, and the credentials are read off a path in the test's own
// directory, so a developer's own account can never decide what a record says.
//
// What these hold, and why each is a test rather than a comment. The row's
// whole content is a NEGATIVE: the registry-key write an agent's session may
// make, and the things it may not — a reserved key, the typed widening class,
// a layer file written from another machine's generation, and any member of the
// document no rule of the gate reads. Every one of those is a failure to act,
// so a build with the gate missing does exactly what it did before this row
// landed (it refuses at the fence, writing nothing), and a test that only
// asserted "the refusal is unchanged" would pass on that build. The red step is
// therefore the positive half: the key IS written and its admission IS recorded
// — which no build without this row can do.
//
// The rig is M2's own: the cloud fixture plus the two marks, the installation's
// GCP project carrying the label and its runs bucket holding the creation fact.

// settingsManagedLayerKey and settingsManagedLayerValue are the registry key
// these tests write: a project-layer row, owned by `settings set`, carrying no
// cap and no widening direction, so it is the ordinary confirmation — which is
// what makes it a key the gate may admit at all.
const (
	settingsManagedLayerKey   = "layer.defaults.agent.review_rounds"
	settingsManagedLayerValue = "6"
)

// settingsManagedMarks is which of the two marks a rig's project carries. The
// ordinary installation carries neither, and it is the world every refusal this
// row must NOT change is tested in.
type settingsManagedMarks int

const (
	settingsMarksNone       settingsManagedMarks = iota // neither mark: the ordinary installation
	settingsMarksManaged                                // both marks: the only world the gate admits in
	settingsMarksUnlabelled                             // the creation fact without the label: half of it
)

// settingsManagedRig is one installation for these tests: the cloud fixture's
// config (its own project, its own bucket_url), the fakes the two marks live in
// and the storage client the tests read audit records back with.
type settingsManagedRig struct {
	*cloudFixture
	gcs *gcpfake.GCS
	crm *gcpfake.CRM
	s   *storage.Service
}

func newSettingsManagedRig(t *testing.T, marks settingsManagedMarks) *settingsManagedRig {
	t.Helper()
	noAgentSession(t)
	dir := t.TempDir()
	// The credentials are isolated the way the home directory is: a file that
	// happened to be on the machine would otherwise name a real address in the
	// audit record and in this test's failure output.
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(dir, "no-application-default-credentials.json"))
	t.Setenv("HOME", dir)
	t.Setenv("CLOUDSDK_CONFIG", filepath.Join(dir, "gcloud"))
	oldUser := authenticatedUser
	authenticatedUser = func(context.Context, *localcfg.Config) (string, error) { return managedGateUser, nil }
	t.Cleanup(func() { authenticatedUser = oldUser })
	oldNow := managedGateNow
	managedGateNow = func() time.Time { return managedGateTestNow }
	t.Cleanup(func() { managedGateNow = oldNow })

	gcs := gcpfake.NewGCS(t)
	crm := gcpfake.NewCRM(t)
	crm.AddProject(managedPublishGCP, managedPublishNumber)
	if marks != settingsMarksNone {
		gcs.AddBucket(managedPublishBucket(), managedPublishNumber, map[string]string{gcp.LabelManaged: gcp.ManagedValue})
		gcs.Put(managedPublishBucket(), managed.MarkerObject, managedPublishMarker())
	}
	if marks == settingsMarksManaged {
		labelled(crm, managedPublishGCP)
	}
	f := newCloudFixture(t, "storage: "+gcs.URL+"/storage/v1/", "resource_manager: "+crm.URL+"/")
	// The fixture declares a github profile, which the apply that follows a write plans from only with an App ID recorded.
	cfgPath := os.Getenv("FUGARO_CONFIG")
	cfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte(strings.Replace(string(cfg), "acme/app: { provider: github,", `acme/app: { provider: github, github_app_id: "12345",`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	return &settingsManagedRig{cloudFixture: f, gcs: gcs, crm: crm, s: managedStorage(t, gcs)}
}

// managedRunsBucket gives the rig's installation the default runs bucket name
// (fugaro-runs-proj-1234), which the fixture's own config does not carry. The
// mark read looks in the bucket that name derives, while an audit record is
// written to the name the config carries — in an installation doctor accepts
// the two are one name, and this is the helper that makes the rig one of those.
// A test that does not read a record back does not need it.
func (r *settingsManagedRig) managedRunsBucket(t *testing.T) {
	t.Helper()
	projectRecipesFixture(t, r.cloudFixture, nil)
}

// audits is the day's records, read back through the reader a surface uses.
func (r *settingsManagedRig) audits(t *testing.T) []managedmode.AuditRecord {
	t.Helper()
	got, err := managedmode.ListAuditRecords(context.Background(), r.s, managedPublishBucket(), managedmode.AuditDate(managedGateTestNow))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// managedConfigPath is the selected project's own config file — the path the
// gate requires a gated write's selection to be (localcfg.ProjectPath). The
// rig's fixture writes it into the test's own config home, so the direct calls
// below pass the path the command itself resolves.
func (r *settingsManagedRig) managedConfigPath(t *testing.T) string {
	t.Helper()
	path, err := localcfg.ProjectPath(os.Getenv, "aurora")
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// managedLocal is the selected project's config as the command reads it: the
// rig's own file, whose GCP project is the one the marks are read about.
func (r *settingsManagedRig) managedLocal(t *testing.T) *localcfg.Config {
	t.Helper()
	lc, _, err := localcfg.LoadProject(os.Getenv, "aurora")
	if err != nil {
		t.Fatal(err)
	}
	return lc
}

// settingsManagedLayerFile writes this machine's own project layer file — the
// document `--layer project` edits — with text, and answers its path.
func settingsManagedLayerFile(t *testing.T, text string) string {
	t.Helper()
	path := localLayerPath(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// settingsManagedLayerTarget is the target settingsResolveTarget builds for the
// project layer file: what the direct calls below need, and no more (the
// command resolves its own).
func settingsManagedLayerTarget(path string) settingsTarget {
	return settingsTarget{
		layer: settingsLayerProject, kind: settingsDocLayer, path: path,
		keyPath: []string{"defaults", "agent", "review_rounds"}, project: "aurora",
	}
}

// The red step: in a managed project's coding agent session, a registry key is
// written into this machine's layer file and its admission is recorded, where
// every build before this row refused to write the file at all. The record
// names the document that was applied — the same bytes, provably — and the
// rules that were judged and passed.
func TestSettingsSetManagedAdmitsARegistryKeyInAnAgentSession(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	r.managedRunsBucket(t)
	path := settingsManagedLayerFile(t, minimalAnchored)
	agentSession(t)

	// --no-apply is what these tests need of the chain (composite AP5, D1565):
	// their subject is the write and the gate's record of it, and the step the
	// write owes is the layer stage's, which refuses a coding agent's session by
	// its own rule — so the write is saved and the step is owed either way, and
	// the flag is how this fixture observes the write without the stage's
	// refusal ending the command.
	out, _, err := execute(t, "settings", "set", settingsManagedLayerKey, settingsManagedLayerValue, "--layer", "project", "--no-apply")
	if err != nil {
		t.Fatalf("a registry key was refused in a managed project's coding agent session: %v\nstdout:\n%s", err, out)
	}
	after := readFileString(t, path)
	if !strings.Contains(after, "review_rounds: 6") {
		t.Fatalf("the layer file does not carry the write:\n%s", after)
	}

	recs := r.audits(t)
	if len(recs) != 1 {
		t.Fatalf("%d gate records, want the one admission of this write: %+v", len(recs), recs)
	}
	rec := recs[0]
	if !strings.HasSuffix(rec.Command, " settings set") {
		t.Errorf("the record names %q, want the command a person types", rec.Command)
	}
	if rec.Verdict != managedmode.AuditAdmitted {
		t.Errorf("the record's verdict is %q, want %q: the step was applied", rec.Verdict, managedmode.AuditAdmitted)
	}
	if want := gateDigest([]byte(after)); rec.PlanDigest != want {
		t.Errorf("the record's plan_digest is %q and the bytes written hash to %q: the record does not name the document that was applied", rec.PlanDigest, want)
	}
	if rec.AgentMarker != "CLAUDECODE" {
		t.Errorf("the record's agent_marker is %q, want the session's own marker", rec.AgentMarker)
	}
	if rec.Identity != "user:"+managedGateUser {
		t.Errorf("the record names identity %q, want the credentials in force", rec.Identity)
	}
	if rec.MarkerVersion != 1 {
		t.Errorf("the record names creation fact version %d, want the one in force", rec.MarkerVersion)
	}
	for _, want := range []string{"settings registry", "layer this write lands in", "no reserved key", "raises no budget and widens no allow_data_to", "written from the published layer's generation", "no rule of this gate judges is unchanged"} {
		if !slices.ContainsFunc(rec.Rules, func(rule string) bool { return strings.Contains(rule, want) }) {
			t.Errorf("the record's rules (%v) do not name the rule %q: the record is what an owner reads to see what was judged", rec.Rules, want)
		}
	}
}

// `settings unset` is the same write path and the same row, and AG3 lifted the
// removal with the rest of the registry (D3425 as amended): the round-count
// keys are no floor of this gate's any more, so a session may take its own
// number away. What this pins is that the removal reaches the gate at all — a
// session's write to this machine's layer file is judged and recorded, not
// lifted in silence.
func TestSettingsUnsetManagedAdmitsARemovedFloorKey(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	r.managedRunsBucket(t)
	path := settingsManagedLayerFile(t, minimalAnchored+"defaults:\n  agent: { review_rounds: 6 }\n")
	agentSession(t)

	out, _, err := execute(t, "settings", "unset", settingsManagedLayerKey, "--layer", "project", "--no-apply")
	if err != nil {
		t.Fatalf("a floor key was removed in a managed project's coding agent session: %v\n%s", err, out)
	}
	if after := readFileString(t, path); strings.Contains(after, "review_rounds") {
		t.Errorf("the removal did not land:\n%s", after)
	}
	recs := r.audits(t)
	if len(recs) != 1 || recs[0].Verdict != managedmode.AuditAdmitted {
		t.Fatalf("the removal left %+v, want exactly one admitted record", recs)
	}
}

// An unset of the layer's last key leaves the file `fugaro update` seeds the
// published layer over. From an older generation that would undo the unset and
// still report success, so it is refused; from the published one it lands.
func TestSettingsUnsetOfTheLastLayerKeyIsNotSeededOver(t *testing.T) {
	const layer = minimalAnchored + "defaults:\n  agent:\n    review_rounds: 6\n"
	for name, tc := range map[string]struct {
		generation string
		refused    bool
	}{
		"an older generation":      {`"7"`, true},
		"the published generation": {`"0"`, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newSettingsManagedRig(t, settingsMarksManaged)
			publishedLayer(t, r.cloudFixture, managedLayer)
			path := settingsManagedLayerFile(t, layer)
			setConfigScalar(t, "layer_generation", tc.generation)

			out, _, err := execute(t, "settings", "unset", settingsManagedLayerKey, "--layer", "project", "--no-apply")
			want := minimalAnchored
			if tc.refused {
				want = layer
				if err == nil || !strings.Contains(err.Error(), "fugaro config pull") {
					t.Errorf("err = %v, want a refusal naming config pull\n%s", err, out)
				}
			} else if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if got := readFileString(t, path); got != want {
				t.Errorf("the layer is\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// And the same command over a reserved key is refused by the gate before
// anything is written, exactly as `set` is: the two commands are one row and
// one rule, and a gate that held only the writing direction would be a gate a
// session steps around by removing the key instead.
//
// The key is `agent.oauth_token` — the one reserved run a command line reaches
// through this door, written where the registry allows it, in the checkout's
// own fugaro.yaml. `credentials.*` is a block no generic key names any more
// (D2613) and `clone_urls` is a block this path has no entry write for, so
// neither resolves to a row the gate could be asked about.
func TestSettingsUnsetManagedRefusesAReservedKeyByTheGate(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	r.managedRunsBucket(t)
	path := settingsWriteCheckout(t, settingsRepoYAML("agent:\n  oauth_token: acme-team\n"))
	before := readFileString(t, path)
	agentSession(t)

	out, _, err := execute(t, "settings", "unset", "agent.oauth_token", "--layer", "repo")
	if err == nil {
		t.Fatalf("a reserved key was removed in a coding agent's session:\n%s", out)
	}
	if !errors.Is(err, managedmode.ErrNotConverged) {
		t.Fatalf("the reserved key was not refused by the gate: %v", err)
	}
	if !strings.Contains(err.Error(), "agent.oauth_token") || strings.Contains(err.Error(), "refusing to write") {
		t.Errorf("the refusal is not the gate's over the reserved run: %v", err)
	}
	if readFileString(t, path) != before {
		t.Error("the file changed under a refused removal")
	}
	if recs := r.audits(t); len(recs) != 1 || recs[0].Verdict != managedmode.AuditRefused {
		t.Fatalf("the refusal left %+v, want exactly one refused record", recs)
	}
}

// The reserved keys: a key no coding agent's session writes whatever the
// registry says about it is refused BY THE GATE, before anything is written,
// and the refusal is recorded like every other (D1025). The session reads the
// rule that fired and not the marker's own sentence.
//
// The key is `agent.oauth_token`, for the reason the removal above states.
func TestSettingsSetManagedRefusesAReservedKeyByTheGate(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	r.managedRunsBucket(t)
	path := settingsWriteCheckout(t, settingsRepoYAML(""))
	before := readFileString(t, path)
	agentSession(t)

	out, _, err := execute(t, "settings", "set", "agent.oauth_token", "acme-team", "--layer", "repo")
	if err == nil {
		t.Fatalf("a reserved key was written in a coding agent's session:\n%s", out)
	}
	if !errors.Is(err, managedmode.ErrNotConverged) {
		t.Fatalf("the reserved key was not refused by the gate, so nothing says which control refused it: %v", err)
	}
	if !strings.Contains(err.Error(), "agent.oauth_token") || !strings.Contains(err.Error(), "reserved") {
		t.Errorf("the refusal does not name the reserved run that refused: %v", err)
	}
	if strings.Contains(err.Error(), "refusing to write") {
		t.Errorf("the marker's own refusal answered instead of the gate's: %v", err)
	}
	if readFileString(t, path) != before {
		t.Error("the file changed under a refused key")
	}
	recs := r.audits(t)
	if len(recs) != 1 || recs[0].Verdict != managedmode.AuditRefused {
		t.Fatalf("the refusal left %+v, want exactly one refused record", recs)
	}
	if !slices.ContainsFunc(recs[0].Rules, func(rule string) bool { return strings.Contains(rule, "agent.oauth_token") }) {
		t.Errorf("the refused record's rules (%v) do not name what refused", recs[0].Rules)
	}
}

// The keep class's first direction (D3425 as amended): a write that RAISES A
// BUDGET is never admitted by the plan gate, so a session that asks for one
// reads the rule it moved rather than "run this yourself". Raising a
// repository's own spend ceiling is such a direction, and it lands in the
// repository's file — the document a session may otherwise edit — which is what
// makes it the case only the gate can hold: every other class a session writes
// there reads no mark at all (TestSettingsSetRepoWriteInAManagedProjectReadsNoMark).
func TestSettingsSetManagedRefusesABudgetRaiseByTheGate(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	r.managedRunsBucket(t)
	path := settingsWriteCheckout(t, settingsRepoYAML("agent:\n  max_budget_usd: 10\n"))
	before := readFileString(t, path)
	agentSession(t)

	out, _, err := execute(t, "settings", "set", "agent.max_budget_usd", "500", "--layer", "repo")
	if err == nil {
		t.Fatalf("a budget raise was written in a coding agent's session:\n%s", out)
	}
	if !errors.Is(err, managedmode.ErrNotConverged) {
		t.Fatalf("the raise was not refused by the gate: %v", err)
	}
	if !strings.Contains(err.Error(), "raises a budget") || !strings.Contains(err.Error(), "agent.max_budget_usd") {
		t.Errorf("the refusal does not say which write raised a budget: %v", err)
	}
	if readFileString(t, path) != before {
		t.Error("the file changed under a refused raise")
	}
	if recs := r.audits(t); len(recs) != 1 || recs[0].Verdict != managedmode.AuditRefused {
		t.Fatalf("the refusal left %+v, want exactly one refused record", recs)
	}
}

// The entry operation (G1): adding a workflow's secret hands a run a credential
// it did not reach before, so it is the typed direction on that block — and AG3
// lifted every typed direction that is neither a budget raise nor a widening of
// allow_data_to (D3425 as amended). It enters a NAME and an ENV for a secret
// somebody else stored, which is not "entering any secret or token value", and
// the session already edits this very file by hand. What the write is, then, is
// an ordinary repository write: it lands, and no mark is read for it.
func TestSettingsSetManagedAdmitsASecretsEntryByTheGate(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	path := settingsWriteCheckout(t, settingsRepoWithEntries)
	agentSession(t)

	out, _, err := execute(t, "settings", "set", "workflows.web.secrets", "--add-entry", "name=ci-token", "--add-entry", "env=CI_TOKEN", "--layer", "repo")
	if err != nil {
		t.Fatalf("a secrets entry was refused in a coding agent's session: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "ci-token") {
		t.Errorf("the entry did not land:\n%s", got)
	}
	if reqs := r.gcs.Requests(); len(reqs) != 0 {
		t.Errorf("a repository write today's gate has no class for paid %d calls to read marks:\n%v", len(reqs), reqs)
	}
	if recs := r.audits(t); len(recs) != 0 {
		t.Errorf("a repository write filed %+v", recs)
	}
}

// The D854 generation guard: this machine's layer file was written from another
// machine's published layer, so writing it would replace a layer this machine
// cannot account for. The refusal is config publish's own sentence, so the two
// doors refuse a stale copy in the same words.
func TestSettingsSetManagedRefusesAStaleLayerByTheGate(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	publishedLayer(t, r.cloudFixture, minimalAnchored)
	path := settingsManagedLayerFile(t, managedLayer)
	setConfigScalar(t, "layer_generation", `"7"`)
	before := readFileString(t, path)
	agentSession(t)

	out, _, err := execute(t, "settings", "set", settingsManagedLayerKey, settingsManagedLayerValue, "--layer", "project")
	if err == nil {
		t.Fatalf("a stale layer file was written in a coding agent's session:\n%s", out)
	}
	if !strings.Contains(err.Error(), layerLocalStale) {
		t.Errorf("the refusal does not name the stale copy D854 is about: %v", err)
	}
	if readFileString(t, path) != before {
		t.Error("the stale layer file was written")
	}
	if recs := r.audits(t); len(recs) != 1 || recs[0].Verdict != managedmode.AuditRefused {
		t.Fatalf("the refusal left %+v, want exactly one refused record", recs)
	}
}

// The other half of D854: a layer file whose recorded generation IS the
// published object's is one this machine wrote from the published layer, and a
// local edit on top of it is exactly what a settings write is — so the write
// the test above refuses lands here. Without this one, a rule that refused
// every local layer file would pass the test above.
func TestSettingsSetManagedAdmitsALayerWrittenFromThePublishedGeneration(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	publishedLayer(t, r.cloudFixture, managedLayer)
	// The published object's own bytes: the three anchors plus the round count
	// this machine wrote from it. The bare minimalAnchored is the file `fugaro
	// update` writes when nothing is published, which a write here refuses once
	// a layer is (init_layer_stage.go's writeShell).
	path := settingsManagedLayerFile(t, managedLayer)
	// Off GCS every object's generation is the zero blobx documents, so a file
	// recorded from generation 0 is a file this machine wrote from the
	// published object — the state an owner's own edit starts from.
	setConfigScalar(t, "layer_generation", `"0"`)
	agentSession(t)

	// --no-apply is what these tests need of the chain (composite AP5, D1565):
	// their subject is the write and the gate's record of it, and the step the
	// write owes is the layer stage's, which refuses a coding agent's session by
	// its own rule — so the write is saved and the step is owed either way, and
	// the flag is how this fixture observes the write without the stage's
	// refusal ending the command.
	out, _, err := execute(t, "settings", "set", settingsManagedLayerKey, settingsManagedLayerValue, "--layer", "project", "--no-apply")
	if err != nil {
		t.Fatalf("this machine's own layer file was refused: %v\n%s", err, out)
	}
	if !strings.Contains(readFileString(t, path), "review_rounds: 6") {
		t.Errorf("the write did not land:\n%s", readFileString(t, path))
	}
	if recs := r.audits(t); len(recs) != 1 || recs[0].Verdict != managedmode.AuditAdmitted {
		t.Fatalf("the write left %+v, want exactly one admitted record", recs)
	}
}

// The generic fail-closed rule, and its mutation proof: a document whose OTHER
// members changed is refused, and the same document with only the judged key
// changed is admitted. The two differ in one member outside the key the rules
// read, which is exactly the change a gate that judged only what somebody
// remembered to look at would let through.
func TestSettingsManagedVerdictRefusesAnUnjudgedMember(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	g := &managedGate{env: managedGateEnv{lc: r.managedLocal(t)}}
	target := settingsManagedLayerTarget(settingsManagedLayerFile(t, minimalAnchored))
	old := []byte(minimalAnchored)
	judged := []byte(minimalAnchored + "defaults:\n  agent: { review_rounds: 6 }\n")
	elsewhere := []byte(minimalAnchored + "defaults:\n  agent: { review_rounds: 6, model: claude-sonnet-5-5 }\n")

	if err := settingsManagedVerdict(context.Background(), g, "claude-code", target, settingsManagedLayerKey, "", old, judged).Refuse(); err != nil {
		t.Fatalf("the judged key alone was refused: %v", err)
	}
	err := settingsManagedVerdict(context.Background(), g, "claude-code", target, settingsManagedLayerKey, "", old, elsewhere).Refuse()
	if err == nil {
		t.Fatal("a member no rule of this gate reads changed and the verdict admitted it")
	}
	if !strings.Contains(err.Error(), "no rule of this gate judges is unchanged") {
		t.Errorf("the refusal is not the fail-closed rule over the unjudged members: %v", err)
	}
}

// The allowlist (D1027) is the publish door's list now (D3425 as amended): the
// settings door orders no key by it any more, so the same document is admitted
// for a coding agent's session and for a person at a real terminal alike. What
// binds both hands is the rest of the verdict, and this test says so: a member
// no rule of the gate reads, changed alongside the write, is refused for either.
func TestSettingsManagedOrdersNoKeyOffTheAllowlist(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	g := &managedGate{env: managedGateEnv{lc: r.managedLocal(t)}}
	target := settingsManagedLayerTarget(settingsManagedLayerFile(t, minimalAnchored))
	old := []byte(minimalAnchored)
	judged := []byte(minimalAnchored + "defaults:\n  agent: { review_rounds: 6 }\n")
	const offList = "stages.review.claude_account"

	if err := settingsManagedVerdict(context.Background(), g, "claude-code", target, offList, "", old, judged).Refuse(); err != nil {
		t.Fatalf("a coding agent's session was refused a key off the publish door's allowlist: %v", err)
	}
	if err := settingsManagedVerdict(context.Background(), g, "", target, offList, "", old, judged).Refuse(); err != nil {
		t.Fatalf("a person at a terminal was refused a key off the allowlist: %v", err)
	}
	// Both writes are still held to the other rules: a member no rule reads
	// changed alongside is refused for a session and for a person.
	elsewhere := []byte(minimalAnchored + "defaults:\n  agent: { review_rounds: 6, model: claude-sonnet-5-5 }\n")
	if err := settingsManagedVerdict(context.Background(), g, "", target, offList, "", old, elsewhere).Refuse(); err == nil {
		t.Fatal("a person's write that changed an unjudged member was admitted")
	}
	if err := settingsManagedVerdict(context.Background(), g, "claude-code", target, offList, "", old, elsewhere).Refuse(); err == nil {
		t.Fatal("a session's write that changed an unjudged member was admitted")
	}
}

// The floors (review_rounds, adversarial_rounds) bound no hand: the same
// document that lowers one is admitted for a coding agent's session and for a
// person at a real terminal, which is the half of D3425's row that reads
// "every other refusal lifts" (the lowering was the typed direction before
// AG3, and the direction that stays is a budget's).
func TestSettingsManagedLoweringBindsNeitherHand(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	g := &managedGate{env: managedGateEnv{lc: r.managedLocal(t)}}
	target := settingsManagedLayerTarget(settingsManagedLayerFile(t, minimalAnchored))
	old := []byte(minimalAnchored + "defaults:\n  agent: { review_rounds: 6 }\n")
	lowered := []byte(minimalAnchored + "defaults:\n  agent: { review_rounds: 4 }\n")

	if err := settingsManagedVerdict(context.Background(), g, "claude-code", target, settingsManagedLayerKey, "", old, lowered).Refuse(); err != nil {
		t.Fatalf("a coding agent's session was refused lowering a floor: %v", err)
	}
	if err := settingsManagedVerdict(context.Background(), g, "", target, settingsManagedLayerKey, "", old, lowered).Refuse(); err != nil {
		t.Fatalf("a person at a terminal was refused lowering a floor: %v", err)
	}
}

// The record follows the write and never precedes it: the gate admits the
// document, files nothing at all while the command has written nothing, and
// files the one admission when — and only when — the command asks it to, after
// its own write (D1014, spec §6, M6's helper). One admission is one record
// however many times the caller asks.
func TestSettingsManagedFilesTheAdmissionOnlyAfterTheWrite(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	r.managedRunsBucket(t)
	agentSession(t)
	target := settingsManagedLayerTarget(settingsManagedLayerFile(t, minimalAnchored))
	old := []byte(minimalAnchored)
	doc := []byte(minimalAnchored + "defaults:\n  agent: { review_rounds: 6 }\n")

	m, gate, err := settingsManagedStep(context.Background(), r.managedLocal(t), r.managedConfigPath(t), target, settingsManagedLayerKey, "", false, old, doc, "settings set", false)
	if err != nil {
		t.Fatalf("a registry key was refused: %v", err)
	}
	if !m.Managed || !m.Admitted || m.Fallback {
		t.Fatalf("the gate answered %+v, want an admitted document in a managed project", m)
	}
	if recs := r.audits(t); len(recs) != 0 {
		t.Fatalf("the admission was filed before the command wrote anything: %+v", recs)
	}
	if err := gate.recorded(context.Background()); err != nil {
		t.Fatalf("recording the admission: %v", err)
	}
	recs := r.audits(t)
	if len(recs) != 1 {
		t.Fatalf("after the write the day holds %d records, want exactly one", len(recs))
	}
	if recs[0].PlanDigest != gateDigest(doc) {
		t.Errorf("the record's digest is %q, want the sha256 of the document the gate judged", recs[0].PlanDigest)
	}
	if err := gate.recorded(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(r.audits(t)); n != 1 {
		t.Errorf("the day holds %d records after the admission was recorded twice, want 1", n)
	}
}

// A command that applied nothing records nothing: the key already reads what
// was asked for, so the command returns before the gate is ever asked — and a
// record saying "admitted" about a write that never happened is worse than no
// record at all (D1014).
func TestSettingsSetManagedRecordsNothingWhenThereIsNoWrite(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	r.managedRunsBucket(t)
	path := settingsManagedLayerFile(t, minimalAnchored+"defaults:\n  agent: { review_rounds: 6 }\n")
	before := readFileString(t, path)
	agentSession(t)

	out, _, err := execute(t, "settings", "set", settingsManagedLayerKey, settingsManagedLayerValue, "--layer", "project")
	if err != nil {
		t.Fatalf("a no-op re-run failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "already reads what was asked for") {
		t.Errorf("the command did not report the no-op:\n%s", out)
	}
	if readFileString(t, path) != before {
		t.Error("the file changed on a run that had nothing to write")
	}
	if recs := r.audits(t); len(recs) != 0 {
		t.Errorf("the command filed %+v for a write it never made", recs)
	}
}

// An installation that is not managed is where AG3's lift is plainest: a
// registry key that raises no budget and widens no allow_data_to is a coding
// agent's session's own write (D3425 as amended), so the file is written and
// nothing is recorded — D1025 writes down nothing about a project that is not
// managed. The program says what it wrote and no more.
func TestSettingsSetUnmanagedWritesInAnAgentSession(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksNone)
	path := settingsManagedLayerFile(t, minimalAnchored)
	agentSession(t)

	out, _, err := execute(t, "settings", "set", settingsManagedLayerKey, settingsManagedLayerValue, "--layer", "project", "--no-apply")
	if err != nil {
		t.Fatalf("an unmanaged project refused a coding agent's session its own write: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "review_rounds: 6") {
		t.Errorf("the write did not land:\n%s", got)
	}
	if strings.Contains(out, "in a coding agent's session") {
		t.Errorf("the write says it was refused to the session that made it:\n%s", out)
	}
	if recs := r.audits(t); len(recs) != 0 {
		t.Errorf("an unmanaged project filed %+v", recs)
	}
}

// A mark read that does not answer is not a permission, and it is not a
// refusal either: the project is not one this program can prove is managed, so
// the gate leaves nothing of its own behind — and the write is a coding agent's
// session's own now (AG3), so it lands with no record filed. Failing closed
// here would refuse a write the same session makes in a project that is
// unmanaged, and a transient Storage or Resource Manager failure would be what
// decided it; the keep class is refused by the session's own fence whatever the
// marks say, which is where the fail-closed half of this rule lives.
func TestSettingsSetManagedUnreadMarksFileNothing(t *testing.T) {
	for name, rig := range map[string]func(t *testing.T) *settingsManagedRig{
		"the creation fact cannot be read": func(t *testing.T) *settingsManagedRig {
			r := newSettingsManagedRig(t, settingsMarksManaged)
			r.gcs.RefusePath(managed.MarkerObject, 500, "InternalServerError", "", "the creation fact did not answer")
			return r
		},
		"the project carries no label": func(t *testing.T) *settingsManagedRig {
			return newSettingsManagedRig(t, settingsMarksUnlabelled)
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := rig(t)
			path := settingsManagedLayerFile(t, minimalAnchored)
			agentSession(t)

			out, _, err := execute(t, "settings", "set", settingsManagedLayerKey, settingsManagedLayerValue, "--layer", "project", "--no-apply")
			if err != nil {
				t.Fatalf("a mark that did not answer refused the session its own write: %v\n%s", err, out)
			}
			if got := readFileString(t, path); !strings.Contains(got, "review_rounds: 6") {
				t.Errorf("the write did not land:\n%s", got)
			}
			if recs := r.audits(t); len(recs) != 0 {
				t.Errorf("a project that is not managed filed %+v", recs)
			}
		})
	}
}

// The other half of the same condition. --ask asks for the confirmations back,
// so the marks have to be read for it wherever no prompt can be answered as
// well — a pipe, --non-interactive, a coding agent's session — and the answer
// there is a refusal and never a silent proceed. A run that skipped the read
// would answer a managed project's --ask with the sentence for a project whose
// marks did not answer "managed", and then write.
//
// The mutation caught: settingsManagedStep called with settingsWriteOwnTerminal
// alone, which drops --ask from the gate's condition (accounts_managed.go's own
// call keeps the term, and the two have to agree).
func TestSettingsSetManagedAskWithoutATerminalReadsTheMarks(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	r.managedRunsBucket(t)
	path := settingsManagedLayerFile(t, minimalAnchored)
	before := readFileString(t, path)
	noAgentSession(t)
	noTerminal(t)

	out, _, err := execute(t, "settings", "set", settingsManagedLayerKey, settingsManagedLayerValue, "--layer", "project", "--ask")
	if err == nil {
		t.Fatalf("--ask with no terminal wrote instead of refusing:\n%s", out)
	}
	if want := initflow.AskRefusal(initflow.Conditions{}); !strings.Contains(err.Error(), want) {
		t.Errorf("--ask with no terminal was refused with %q, want the refusal the flag earns where nobody can answer it (%q)", err, want)
	}
	if strings.Contains(out, initflow.AskUnmanaged()) {
		t.Errorf("a managed project's --ask run was answered with the sentence for a project whose marks did not answer managed:\n%s", out)
	}
	if after := readFileString(t, path); after != before {
		t.Errorf("a refused --ask run rewrote the layer:\n%s", after)
	}
	if recs := r.audits(t); len(recs) != 0 {
		t.Errorf("a refused --ask run filed %+v", recs)
	}
}

// The other half of the same run: where a terminal CAN answer, the flag's
// question is the whole of what it restores, and a "no" is an answer rather
// than a shrug. announceSettingsWrite's refusal is the whole of that answer,
// and it is what stops the write at the point where the sentence naming the
// change has already been read. Nothing is written and nothing is left behind —
// not the edit, and not a backup of a document that did not change.
//
// The mutation caught: announceSettingsWrite's `if !ok`, whose false branch
// written anyway left the whole suite green.
func TestSettingsSetManagedAskDeclinedWritesNothing(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	r.managedRunsBucket(t)
	path := settingsManagedLayerFile(t, minimalAnchored)
	before := readFileString(t, path)
	noAgentSession(t)
	typed(t)

	out, _, err := executeStdin(t, "n\n", "settings", "set", settingsManagedLayerKey, settingsManagedLayerValue, "--layer", "project", "--ask")
	if err == nil {
		t.Fatalf("a declined --ask wrote the change instead of stopping:\n%s", out)
	}
	if want := "not confirmed; nothing was written"; !strings.Contains(err.Error(), want) {
		t.Errorf("a declined --ask was refused with %q, want %q", err, want)
	}
	if after := readFileString(t, path); after != before {
		t.Errorf("a declined --ask rewrote the layer:\n%s", after)
	}
	backups, err := filepath.Glob(path + ".bak-*")
	if err != nil {
		t.Fatal(err)
	}
	if len(backups) != 0 {
		t.Errorf("a declined --ask left %d backups beside the layer, want none", len(backups))
	}
}

// A run whose answer is already the gate's pays nothing for the read: the
// gate's own yes term (settingsGateReads) short-circuits the mark read, so the
// term is asked directly below — yes=true, at the owner's own terminal, the
// ordinary class — and it reads nothing and answers the zero value every fence
// reads exactly as it did before this row. T11 (docs/no-prompt-policy) took the
// --yes flag away, so no command reaches the term any more; the direct call is
// the only way to ask it, and it is what the mutation below still measures.
//
// The mutation caught: settingsGateReads written without its --yes term, which
// reads the marks for a step whose answer was already given — the direct call
// below would be handed a gate for a step no question was asked about, and the
// run would pay for the read.
//
// The command half is the flag's absence, at that same terminal: --yes is
// refused as an unknown flag, the layer is left as it was and no mark is read.
func TestSettingsSetGateYesTermReadsNoMark(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	path := settingsManagedLayerFile(t, minimalAnchored)
	target := settingsManagedLayerTarget(path)
	old := []byte(minimalAnchored)
	doc := []byte(minimalAnchored + "defaults:\n  agent: { review_rounds: 6 }\n")
	fakeTerminal(t)
	if f := newSettingsSetCmd().Flags().Lookup("yes"); f != nil {
		t.Fatalf("fugaro settings set still declares --yes: the flag is gone (T11)")
	}

	// The helper's own boundary, asked directly — a real terminal, yes=true, the
	// ordinary class, which is the combination the term is about — reads nothing
	// and answers the zero value.
	m, gate, err := settingsManagedStep(context.Background(), r.managedLocal(t), r.managedConfigPath(t), target, settingsManagedLayerKey, "", false, old, doc, "settings set", settingsGateReads(gateCmd(), true, false, false))
	if err != nil {
		t.Fatalf("a person's own terminal was refused by the gate: %v", err)
	}
	if m != (initflow.Managed{}) {
		t.Errorf("a person's own terminal was answered %+v, want the zero value every fence reads exactly as it did before this row", m)
	}
	if err := gate.recorded(context.Background()); err != nil {
		t.Fatalf("recording an admission nobody read: %v", err)
	}
	if reqs := r.gcs.Requests(); len(reqs) != 0 {
		t.Errorf("a run that answered with the flag paid %d calls to read marks it skips no confirmation by:\n%v", len(reqs), reqs)
	}
	if recs := r.audits(t); len(recs) != 0 {
		t.Errorf("a run that answered with the flag filed %+v", recs)
	}

	// And the command, at the same terminal with --yes: the flag is gone, so it
	// is refused before anything is read, and the layer is unchanged. The calls
	// counted here are the command's own — the reads above are this test's — so
	// the count is taken from where they are.
	before := readFileString(t, path)
	read := len(r.gcs.Requests())
	out, _, err := executeStdin(t, "", "settings", "set", settingsManagedLayerKey, settingsManagedLayerValue, "--layer", "project", "--yes")
	if err == nil || !strings.Contains(err.Error(), "unknown flag: --yes") {
		t.Fatalf("err = %v, want the unknown --yes refusal\n%s", err, out)
	}
	if after := readFileString(t, path); after != before {
		t.Errorf("the refused run wrote the layer:\n%s", after)
	}
	if reqs := r.gcs.Requests()[read:]; len(reqs) != 0 {
		t.Errorf("the refused run read %d marks:\n%v", len(reqs), reqs)
	}
	if recs := r.audits(t); len(recs) != 0 {
		t.Errorf("the refused run filed %+v", recs)
	}
}

// The owner's own terminal in a managed project takes no confirmation (the
// ruling of 2026-11-01: the gate manages the project on the owner's behalf,
// without the prompts), and neither does the same edit anywhere else: no
// settings write asks anything any more (D1540). What the two runs read apart
// is where the write's answer came from. The managed one reads GateProceeded's
// sentence: the marks ARE read because this is exactly the run the y/N would
// have been asked at, the gate judges the document the edit would write, and
// its verdict stands where the question stood — the diff above it is the whole
// of what the owner reads, and the admission is in their own bucket. The
// control reads the sentence naming the change and nothing about a verdict, and
// files no record, because no rule read this edit's document.
//
// The step the control's edit owes is one that project cannot run: the
// after-write fence refuses to publish a project layer for a project that is
// not managed (D1541, T7c), so the control's write lands and the command ends
// on the sentence that says so (D2614) — the write's own sentence, which claims
// no verdict either.
//
// The mutation caught: Managed.Removes answering true for every project, which
// hands the control the managed run's sentence and files it a record of a
// verdict that was never taken.
func TestSettingsSetManagedOwnerTerminalAsksNoConfirmation(t *testing.T) {
	for _, tc := range []struct {
		what    string
		marks   settingsManagedMarks
		managed bool
	}{
		{"the project is managed", settingsMarksManaged, true},
		{"the project is unproven", settingsMarksUnlabelled, false},
	} {
		t.Run(tc.what, func(t *testing.T) {
			r := newSettingsManagedRig(t, tc.marks)
			r.managedRunsBucket(t)
			path := settingsManagedLayerFile(t, minimalAnchored)
			noAgentSession(t)
			fakeTerminal(t)

			out, _, err := executeStdin(t, "", "settings", "set", settingsManagedLayerKey, settingsManagedLayerValue, "--layer", "project")
			after := readFileString(t, path)
			recs := r.audits(t)
			if !tc.managed {
				want := ErrorText(afterWriteNotLive(afterWriteChange{Key: settingsManagedLayerKey}))
				if err == nil {
					t.Fatalf("a project the marks do not prove is managed was left live:\n%s", out)
				}
				if got := ErrorText(err); got != want {
					t.Errorf("the unproven project's command ended on %q, want the one sentence %q", got, want)
				}
				assertNoPrompt(t, out)
				if !strings.Contains(after, "review_rounds: 6") {
					t.Errorf("the write did not land:\n%s", after)
				}
				for _, gate := range []string{initflow.GateProceeded(), initflow.GateOrdinary()} {
					if strings.Contains(out, gate) {
						t.Errorf("a project the marks do not prove is managed reads a verdict that was never taken:\n%s", out)
					}
				}
				if len(recs) != 0 {
					t.Errorf("a project that is not managed filed %+v", recs)
				}
				return
			}
			if err != nil {
				t.Fatalf("a managed project's own terminal was refused: %v\n%s", err, out)
			}
			if !strings.Contains(after, "review_rounds: 6") {
				t.Errorf("the write did not land:\n%s", after)
			}
			assertNoPrompt(t, out)
			// The owner's own terminal reads the diff the write printed and no
			// sentence at all: a step that needs no answer may not read as a
			// question, and the record above names the digest of the document
			// the gate judged (the owner's run of 2026-11-27/28).
			for _, gate := range []string{initflow.GateProceeded(), initflow.GateOrdinary()} {
				if strings.Contains(out, gate) {
					t.Errorf("a step that needs no answer read the sentence of a confirmation:\n%s", out)
				}
			}
			if len(recs) != 1 || recs[0].Verdict != managedmode.AuditAdmitted {
				t.Errorf("the day holds %+v, want the one admission of this write", recs)
			}
		})
	}
}

// The owner's own terminal is the one door a widening has, and in a managed
// project it is the whole of the door: the marker's fence refuses a coding
// agent's session whatever the run's own answer says, so the ceiling D1552,
// D1555 keep for the owner's own hand is reached by a person at a real terminal
// and by nobody else.
// The gate is read there like everywhere else — one read for every write of
// the command (settingsGateReads) — and it ADMITS: the keep rule is asked of a
// coding agent's session and of nobody else, so the one class the fence refuses
// is exactly the class a person at a terminal may write. Every run below
// therefore writes — raising the ceiling and taking it away, which are the two
// directions of that class and the two call sites of the read — and leaves the
// admission behind, which is what an owner reads months later (D1014).
//
// The mutation caught: judging the keep rule for a person too (the shape a
// verdict without its marker test has), which hands the owner ErrNotConverged
// for the one edit only the owner may make and leaves every ceiling in a
// managed project unwidenable.
func TestSettingsSetManagedOwnerTerminalWidensACeiling(t *testing.T) {
	for _, tc := range []struct {
		what string
		args []string
		want string
		says string
	}{
		{"set", []string{"set", "layer.defaults.agent.max_budget_usd", "500"}, "max_budget_usd: 500", "this raises a limit"},
		{"unset", []string{"unset", "layer.defaults.agent.max_budget_usd"}, "", "removing a ceiling hands the decision back to a looser layer"},
	} {
		t.Run(tc.what, func(t *testing.T) {
			r := newSettingsManagedRig(t, settingsMarksManaged)
			r.managedRunsBucket(t)
			// The block carries a second key, so withdrawing the ceiling leaves
			// a file that still reads back: an emptied block is not a layer.
			path := settingsManagedLayerFile(t, minimalAnchored+"defaults:\n  agent:\n    max_budget_usd: 10\n    review_rounds: 4\n")
			noAgentSession(t)
			fakeTerminal(t)

			args := append(append([]string{"settings"}, tc.args...), "--layer", "project")
			out, _, err := executeStdin(t, "", args...)
			if err != nil {
				t.Fatalf("the owner's own terminal was refused the one widening it is the door to: %v\n%s", err, out)
			}
			got := readFileString(t, path)
			if tc.want == "" {
				// The ceiling taken away: the key is what the run withdraws.
				if strings.Contains(got, "max_budget_usd") {
					t.Errorf("the withdrawn ceiling is still in the layer file:\n%s", got)
				}
			} else if !strings.Contains(got, tc.want) {
				t.Errorf("the layer file does not carry %q:\n%s", tc.want, got)
			}
			if !strings.Contains(out, tc.says) {
				t.Errorf("the write does not say what it widens (%q):\n%s", tc.says, out)
			}
			assertNoPrompt(t, out)
			recs := r.audits(t)
			if len(recs) != 1 || recs[0].Verdict != managedmode.AuditAdmitted {
				t.Errorf("the owner's own widening left %+v, want exactly one admitted record", recs)
			}
		})
	}
}

// And the sentence a step prints where its confirmation would have been is the
// session's own: the same admitted edit in a coding agent's session reads
// AgentProceeded, which names the marker the step proceeds under, and never the
// line addressed to the person at the terminal — GateProceeded's, which says a
// verdict was read where this reader has no terminal, or GateOrdinary's, which
// says a step was announced and no rule read anything.
//
// The control is the same session and a project the marks do not prove is
// managed: there is no verdict to read, so the write proceeds on the sentence
// saying what it writes and on nothing else — and it too reads neither of the
// lines meant for a person at a terminal.
//
// The mutation caught: one sentence printed for every session (the arm reading
// GateOrdinary or GateProceeded with no look at conds.Agent), which hands a
// coding agent's session the owner's own line.
func TestSettingsSetManagedAgentSessionReadsTheAgentsOwnSentence(t *testing.T) {
	for _, tc := range []struct {
		what    string
		marks   settingsManagedMarks
		managed bool
	}{
		{"the project is managed", settingsMarksManaged, true},
		{"the project is unproven", settingsMarksUnlabelled, false},
	} {
		t.Run(tc.what, func(t *testing.T) {
			r := newSettingsManagedRig(t, tc.marks)
			r.managedRunsBucket(t)
			path := settingsManagedLayerFile(t, minimalAnchored)
			agentSession(t)

			out, _, err := executeStdin(t, "", "settings", "set", settingsManagedLayerKey, settingsManagedLayerValue, "--layer", "project", "--no-apply")
			after := readFileString(t, path)
			if err != nil {
				t.Fatalf("a coding agent's session was refused a write AG3 made its own: %v\n%s", err, out)
			}
			if !strings.Contains(after, "review_rounds: 6") {
				t.Errorf("the write did not land:\n%s", after)
			}
			if !tc.managed {
				for _, owner := range []string{initflow.GateProceeded(), initflow.GateOrdinary(), initflow.AgentProceeded("CLAUDECODE")} {
					if strings.Contains(out, owner) {
						t.Errorf("a session in a project with no verdict reads a line about a verdict:\n%s", out)
					}
				}
				return
			}
			if !strings.Contains(out, initflow.AgentProceeded("CLAUDECODE")) {
				t.Errorf("the session does not read the sentence for its own case:\n%s", out)
			}
			for _, owner := range []string{initflow.GateProceeded(), initflow.GateOrdinary()} {
				if strings.Contains(out, owner) {
					t.Errorf("a coding agent's session reads the line meant for the owner at a terminal:\n%s", out)
				}
			}
		})
	}
}

// And the boundary itself: a repository-scoped ordinary write in a managed
// project reads no mark either, because today's refusal does not apply to it —
// a session may edit a file it could edit anyway. The gate is consulted only
// where the refusal it stands in for would have fired, so a transient Storage
// or Resource Manager failure cannot turn a write that lands today into a
// refusal (M6's review of 2026-11-03, item 2).
func TestSettingsSetRepoWriteInAManagedProjectReadsNoMark(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	path := settingsWriteCheckout(t, settingsRepoYAML(""))
	agentSession(t)

	out, _, err := execute(t, "settings", "set", "git.base_branch", "develop", "--layer", "repo")
	if err != nil {
		t.Fatalf("a repository-scoped write was refused: %v\n%s", err, out)
	}
	if !strings.Contains(readFileString(t, path), "base_branch: develop") {
		t.Error("the write did not land")
	}
	if reqs := r.gcs.Requests(); len(reqs) != 0 {
		t.Errorf("a write today's refusal does not apply to paid %d calls to read marks:\n%v", len(reqs), reqs)
	}
	if recs := r.audits(t); len(recs) != 0 {
		t.Errorf("a repository-scoped write filed %+v", recs)
	}
}

// The project layer's templates block carries the keys that run as shell — a
// build script, an apt package, a setup command — and a session reaches them
// through this command at `--layer project`. The key below is a template's build
// command, and the refusal is the executable-key rule's: it names the block
// rather than the one key, so the template's next member is refused by the same
// rule the day a release adds it.
func TestSettingsSetManagedRefusesATemplateKeyByTheGate(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	r.managedRunsBucket(t)
	path := settingsManagedLayerFile(t, minimalAnchored)
	before := readFileString(t, path)
	agentSession(t)

	out, _, err := execute(t, "settings", "set", "layer.templates.web.commands.build", "make all", "--layer", "project")
	if err == nil {
		t.Fatalf("a template's build command was written in a coding agent's session:\n%s", out)
	}
	if !errors.Is(err, managedmode.ErrNotConverged) {
		t.Fatalf("the template key was not refused by the gate, so nothing says which control refused it: %v", err)
	}
	if !strings.Contains(err.Error(), "carry the keys that run as shell") {
		t.Errorf("the refusal is not the executable-key rule over the templates block: %v", err)
	}
	if strings.Contains(err.Error(), "refusing to write") {
		t.Errorf("the marker's own refusal answered instead of the gate's: %v", err)
	}
	if readFileString(t, path) != before {
		t.Error("the template key was written under a refused write")
	}
	recs := r.audits(t)
	if len(recs) != 1 || recs[0].Verdict != managedmode.AuditRefused {
		t.Fatalf("the refusal left %+v, want exactly one refused record", recs)
	}
	if !slices.ContainsFunc(recs[0].Rules, func(rule string) bool { return strings.Contains(rule, "carry the keys that run as shell") }) {
		t.Errorf("the refused record's rules (%v) do not name the rule that refused", recs[0].Rules)
	}
}

// Raising `max_parallel` is the reach AG3's lift is widest at and the one
// easiest to forget: the key is an ordinary registry row the local layer may
// hold, nothing reserves it, and it is neither a budget cap nor allow_data_to —
// so a coding agent's session may raise it, and the write is judged and
// recorded like every other write into this machine's own config (D3425 as
// amended).
func TestSettingsSetManagedAdmitsARaisedMaxParallel(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	r.managedRunsBucket(t)
	configPath := r.managedConfigPath(t)
	agentSession(t)

	out, _, err := execute(t, "settings", "set", "max_parallel", "50", "--layer", "local", "--no-apply")
	if err != nil {
		t.Fatalf("a session was refused a key no keep rule covers: %v\n%s", err, out)
	}
	if got := readFileString(t, configPath); !strings.Contains(got, "max_parallel: 50") {
		t.Errorf("the write did not land:\n%s", got)
	}
	if recs := r.audits(t); len(recs) != 1 || recs[0].Verdict != managedmode.AuditAdmitted {
		t.Fatalf("the write left %+v, want exactly one admitted record", recs)
	}
}

// Turning a review level off replaces the senior review with nothing, and it
// is a registry key of the project layer: `levels.l2.none` is the write. No keep
// rule covers it — it raises no budget and widens no allow_data_to — so the
// session makes it, and what the owner reads afterwards is the record.
func TestSettingsSetManagedAdmitsATurnedOffReviewLevel(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	r.managedRunsBucket(t)
	path := settingsManagedLayerFile(t, minimalAnchored)
	agentSession(t)

	out, _, err := execute(t, "settings", "set", "layer.defaults.agent.levels.l2.none", "true", "--layer", "project", "--no-apply")
	if err != nil {
		t.Fatalf("a session was refused turning a review level off: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "none: true") {
		t.Errorf("the write did not land:\n%s", got)
	}
	if recs := r.audits(t); len(recs) != 1 || recs[0].Verdict != managedmode.AuditAdmitted {
		t.Fatalf("the write left %+v, want exactly one admitted record", recs)
	}
}

// A review round turned down is the writing half of the lowering AG3 lifted
// (D3425 as amended), and it is the shape a session writes most often: fewer
// rounds is less spend than the layer asks for. The two halves are one test
// each because they are two rows of the registry and two different steps of a
// run: the senior review's rounds and the adversarial pass's.
func TestSettingsSetManagedAdmitsALoweredReviewRounds(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	r.managedRunsBucket(t)
	path := settingsManagedLayerFile(t, minimalAnchored+"defaults:\n  agent: { review_rounds: 6 }\n")
	agentSession(t)

	out, _, err := execute(t, "settings", "set", settingsManagedLayerKey, "2", "--layer", "project", "--no-apply")
	if err != nil {
		t.Fatalf("a session was refused lowering the review rounds: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "review_rounds: 2") {
		t.Errorf("the lowering did not land:\n%s", got)
	}
	if recs := r.audits(t); len(recs) != 1 || recs[0].Verdict != managedmode.AuditAdmitted {
		t.Fatalf("the lowering left %+v, want exactly one admitted record", recs)
	}
}

// The adversarial pass's own row of the same write: a layer that carries the
// key and a session that lowers it. What the record says an owner reads is that
// the session moved the number, which is why the schedule the write lands in is
// the one thing still worth judging here.
func TestSettingsSetManagedAdmitsALoweredAdversarialRounds(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	r.managedRunsBucket(t)
	path := settingsManagedLayerFile(t, minimalAnchored+"defaults:\n  agent: { adversarial_rounds: 4 }\n")
	agentSession(t)

	out, _, err := execute(t, "settings", "set", "layer.defaults.agent.adversarial_rounds", "1", "--layer", "project", "--no-apply")
	if err != nil {
		t.Fatalf("a session was refused lowering the adversarial rounds: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "adversarial_rounds: 1") {
		t.Errorf("the lowering did not land:\n%s", got)
	}
	if recs := r.audits(t); len(recs) != 1 || recs[0].Verdict != managedmode.AuditAdmitted {
		t.Fatalf("the lowering left %+v, want exactly one admitted record", recs)
	}
}

// And the registry-wide half AG3 is: a key of the project layer that no rule of
// this gate was ever written for — nothing reserves it, nothing types it, no cap
// guards it — is the session's write too. `git.pr.early_draft` is such a key:
// the registry knows it, the generic path writes it, the layer may hold it. The
// answer for it is the answer for a key a later release adds, which is what
// makes the lift a rule about the registry rather than a list of the keys this
// release happened to think of.
func TestSettingsSetManagedAdmitsAKeyNoRuleWasWrittenFor(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	r.managedRunsBucket(t)
	path := settingsManagedLayerFile(t, minimalAnchored)
	agentSession(t)

	out, _, err := execute(t, "settings", "set", "layer.defaults.git.pr.early_draft", "false", "--layer", "project", "--no-apply")
	if err != nil {
		t.Fatalf("a session was refused an ordinary key of the layer: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "early_draft: false") {
		t.Errorf("the write did not land:\n%s", got)
	}
	if recs := r.audits(t); len(recs) != 1 || recs[0].Verdict != managedmode.AuditAdmitted {
		t.Fatalf("the write left %+v, want exactly one admitted record", recs)
	}
}

// Which installation the marks are read about is part of the boundary, and the
// selected config is where that installation comes from. The session copies
// this machine's config into a file it can write — same project name, same GCP
// project, same endpoints — and aims `--config` at it: everything the marks are
// read about would be right, and the answer is still no, because a gcpProject a
// mark read is asked about may not come from a path the session chose. The
// refusal is this command's own, and nothing is recorded.
func TestSettingsSetManagedRefusesAConfigAimedOutsideTheProject(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	r.managedRunsBucket(t)
	path := settingsManagedLayerFile(t, minimalAnchored)
	before := readFileString(t, path)
	elsewhere := filepath.Join(t.TempDir(), "aurora.yaml")
	if err := os.WriteFile(elsewhere, []byte(readFileString(t, r.managedConfigPath(t))), 0o600); err != nil {
		t.Fatal(err)
	}
	agentSession(t)

	out, _, err := execute(t, "settings", "set", settingsManagedLayerKey, settingsManagedLayerValue, "--layer", "project", "--config", elsewhere)
	if err == nil {
		t.Fatalf("a session-chosen config was treated as the installation's own:\n%s", out)
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit %d, want a user error: %v", ExitCode(err), err)
	}
	if !strings.Contains(err.Error(), "refusing to write") || !strings.Contains(err.Error(), "nothing was written") {
		t.Errorf("the refusal is not this command's own over a config aimed elsewhere: %v", err)
	}
	if readFileString(t, path) != before {
		t.Error("the layer file changed under a config the session chose")
	}
	if recs := r.audits(t); len(recs) != 0 {
		t.Errorf("a config the session chose filed %+v", recs)
	}
}

// And the same guard is not allowed to refuse the project's own file because of
// how it was spelled: `--config` with a redundant segment names one file, and
// the gate compares the two paths made absolute. Without this the fix above
// would refuse a person's spelling of the right file, which is the direction
// this gate must not fail in.
func TestSettingsSetManagedAdmitsAConfigSpelledTheProjectsWay(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	r.managedRunsBucket(t)
	path := settingsManagedLayerFile(t, minimalAnchored)
	cfg := r.managedConfigPath(t)
	spelled := filepath.Dir(cfg) + "/./" + filepath.Base(cfg)
	agentSession(t)

	out, _, err := execute(t, "settings", "set", settingsManagedLayerKey, settingsManagedLayerValue, "--layer", "project", "--config", spelled, "--no-apply")
	if err != nil {
		t.Fatalf("the project's own config, spelled with a redundant segment, was refused: %v\n%s", err, out)
	}
	if !strings.Contains(readFileString(t, path), "review_rounds: 6") {
		t.Errorf("the write did not land:\n%s", readFileString(t, path))
	}
	if recs := r.audits(t); len(recs) != 1 || recs[0].Verdict != managedmode.AuditAdmitted {
		t.Fatalf("the write left %+v, want exactly one admitted record", recs)
	}
}

// A layer that carries the zero of a round count carries no count at all: the
// loader treats 0 as unset and lets the mode's row decide, so the write of 1
// raises a count nobody could see rather than lowering one. It is admitted with
// the rest — no keep rule reads a round count — and the layer's own bytes are
// what the record's digest names, the 0 included.
func TestSettingsSetManagedAdmitsRaisingARoundCountOffZero(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	r.managedRunsBucket(t)
	path := settingsManagedLayerFile(t, minimalAnchored+"defaults:\n  agent: { review_rounds: 0 }\n")
	agentSession(t)

	out, _, err := execute(t, "settings", "set", settingsManagedLayerKey, "1", "--layer", "project", "--no-apply")
	if err != nil {
		t.Fatalf("a session was refused a round count the layer's zero does not decide: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "review_rounds: 1") {
		t.Errorf("the write did not land:\n%s", got)
	}
	if recs := r.audits(t); len(recs) != 1 || recs[0].Verdict != managedmode.AuditAdmitted {
		t.Fatalf("the write left %+v, want exactly one admitted record", recs)
	}
}

// An empty layer and a round count written into it: the layer's own file gains
// the key, and the base the old floor rule read — the strictest mode's row — is
// not a fact of this door any more (the publish door's layerRigorRules is where
// the mode's rows are still read). Both rows of the block are here because both
// are steps of a run.
func TestSettingsSetManagedAdmitsARoundCountIntoAnEmptyLayer(t *testing.T) {
	for _, key := range []string{settingsManagedLayerKey, "layer.defaults.agent.adversarial_rounds"} {
		t.Run(key, func(t *testing.T) {
			r := newSettingsManagedRig(t, settingsMarksManaged)
			r.managedRunsBucket(t)
			path := settingsManagedLayerFile(t, minimalAnchored)
			agentSession(t)

			out, _, err := execute(t, "settings", "set", key, "3", "--layer", "project", "--no-apply")
			if err != nil {
				t.Fatalf("a session was refused a round count in a layer that sets none: %v\n%s", err, out)
			}
			got := readFileString(t, path)
			if !strings.Contains(got, strings.TrimPrefix(key, "layer.defaults.agent.")+": 3") {
				t.Errorf("the write did not land:\n%s", got)
			}
			if recs := r.audits(t); len(recs) != 1 || recs[0].Verdict != managedmode.AuditAdmitted {
				t.Fatalf("the write left %+v, want exactly one admitted record", recs)
			}
		})
	}
}
