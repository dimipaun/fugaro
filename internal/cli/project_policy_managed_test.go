package cli

//fugaro:labels project

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/routing"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	managed "github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// project_policy_managed_test.go is M3's half of the publisher's tests: the
// managed project's coding agent's session, and the gate that replaces the
// refusal it reads today (D1012, spec §4.2).
//
// What each world is. A managed project has BOTH marks — the creation fact in
// the runs bucket and the label on the project itself — and a project with
// only one of the two is not managed, which is why the fixture can seed them
// apart. Every world here is hermetic: internal/gcpfake's fakes, t.TempDir()
// for the one file a test writes, and the credentials read off a path in that
// directory, so a developer's own Application Default Credentials can never
// decide what the world says or what a record names.
//
// The tests come in three groups, and the reason each exists is the reason the
// task does:
//
//   - the refusals: --delete, --seed-repos and --remove-routing are never
//     admitted (spec §4.2), and the refusal is the GATE's own sentence with a
//     record behind it, not the marker's refusal — which writes nothing and
//     would be a refusal this design did not make (D1023, D1025);
//   - the admission: a node narrower than the one it replaces proceeds, the
//     session reads what it proceeds on, and the record names the exact bytes
//     that were written (D1022);
//   - the two properties every command in the set owes: the gate is read
//     BEFORE the first write (the plan's §5 wiring property, which is what
//     catches a command that keeps its own confirmation), and a person's own
//     session pays nothing for the gate at all — not a read, not a record, and
//     not a change in behaviour if a mark read would have failed.

// managedPolicyFixture is one installation the publisher reads: the init rig's
// fakes and its isolated home, the policy fixture's own config — the
// operator's providers, two repositories, this installation's budget database
// — and, on top, the marks a managed project carries.
type managedPolicyFixture struct {
	*initRig
	db *gcpfake.RTDB
	// endpoints is the config file's endpoints block as the rig wrote it, kept
	// so a test that rewrites the file (a second publish from a machine whose
	// file says something else) keeps the fakes the rig was built with.
	endpoints string
	// providers is the providers block the config file carries, held here for
	// the same reason endpoints is: a test whose second publish comes from a
	// file whose provider block says something else replaces it (a block is one
	// key of the file, so a second `providers:` line would be a duplicate).
	providers string
}

// newManagedPolicyFixture is a project that is managed: both marks are in
// place, so a coding agent's session reaches the gate.
func newManagedPolicyFixture(t *testing.T, extra string) *managedPolicyFixture {
	return newPolicyFixture(t, extra, true)
}

// newUnmanagedPolicyFixture is the same installation without them, which is
// every ordinary project: the marks are what a managed project has and this
// one does not.
func newUnmanagedPolicyFixture(t *testing.T, extra string) *managedPolicyFixture {
	return newPolicyFixture(t, extra, false)
}

func newPolicyFixture(t *testing.T, extra string, managedProject bool) *managedPolicyFixture {
	t.Helper()
	noAgentSession(t)
	noRunSession(t)
	r := newInitRig(t)
	db := gcpfake.NewRTDB(t)
	f := &managedPolicyFixture{initRig: r, db: db, endpoints: endpointsBlock(t, r, gcpfake.NewFirestore(t)), providers: projectProvidersYAML}
	if err := os.WriteFile(r.cfg, []byte(f.configText(t, extra)), 0o600); err != nil {
		t.Fatal(err)
	}
	db.Set("fugaro/project", "aurora")
	db.Set(budget.PathMark, auroraMark())
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	writeRunsMarker(t, filepath.Join(r.dir, "runs"), "aurora", initProject)
	if managedProject {
		markManagedProject(t, r)
	} else {
		// The rig's own default is a managed installation (newInitRig), so the
		// other side of the boundary is taken back out here: the project's own
		// half of the fact goes, and the read answers "not managed" from the
		// label alone (removeManagedInstallation).
		r.removeManagedInstallation(t)
	}
	// The account a record names, and the day it is written: both are read out
	// of the world at the write, so a test that wants to read the day's
	// records back has to pin them.
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(r.dir, "no-application-default-credentials.json"))
	t.Setenv("CLOUDSDK_CONFIG", filepath.Join(r.dir, "gcloud"))
	oldUser := authenticatedUser
	authenticatedUser = func(context.Context, *localcfg.Config) (string, error) { return managedGateUser, nil }
	t.Cleanup(func() { authenticatedUser = oldUser })
	oldNow := managedGateNow
	managedGateNow = func() time.Time { return managedGateTestNow }
	t.Cleanup(func() { managedGateNow = oldNow })
	return f
}

// markManagedProject puts BOTH halves of the mark on the rig: the creation fact
// in its runs bucket, which the read proves against the project number and the
// bucket's own label, and the label on the project itself. It is the world every
// read of the marks answers "managed" about — the gate's (accounts_managed.go)
// and D1541's fence's alike (managed_require.go), which is why a test whose
// subject is what a command does on a managed project starts here.
func markManagedProject(t *testing.T, r *initRig) {
	t.Helper()
	r.gcs.AddBucket(initRunsBucket, initProjectNumber, map[string]string{gcp.LabelManaged: gcp.ManagedValue})
	r.gcs.Put(initRunsBucket, managed.MarkerObject, policyMarker())
	labelled(r.crm, initProject)
}

// policyMarker is the creation fact this fixture's project holds: version 1,
// naming the GCP project the read is asked about.
func policyMarker() []byte {
	return []byte(`{"version":1,"gcp_project":"` + initProject + `"}`)
}

// endpointsBlock is the endpoints line the init rig's own config carries — the
// fakes for every endpoint this program names, plus the Firestore fake this
// fixture's budget block reaches its spend history through. Reading it off the
// file rather than writing a second copy of it is what keeps the two from
// drifting.
func endpointsBlock(t *testing.T, r *initRig, fs *gcpfake.Firestore) string {
	t.Helper()
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "endpoints: ") {
			return strings.Replace(line, "no_auth: true", "firestore: "+fs.URL+", no_auth: true", 1)
		}
	}
	t.Fatalf("%s carries no endpoints block", r.cfg)
	return ""
}

// configText is the fixture's whole config file: the policy fixture's own
// installation and providers, with this rig's endpoints (every one of them
// named, since a managed read builds the storage and Resource Manager
// clients) and this installation's own runs bucket, which is the bucket the
// creation fact is read from.
func (f *managedPolicyFixture) configText(t *testing.T, extra string) string {
	t.Helper()
	cfg := projectConfigText(f.dir, f.db.URL, f.providers, extra)
	cfg = strings.Replace(cfg, "endpoints: { no_auth: true }", f.endpoints, 1)
	return strings.Replace(cfg, "runs_bucket: unused-bucket", "runs_bucket: "+initRunsBucket, 1)
}

// rewriteConfig replaces the fixture's file with one whose only difference is
// extra: the second publish of an installation, from a machine whose file says
// something else.
func (f *managedPolicyFixture) rewriteConfig(t *testing.T, extra string) {
	t.Helper()
	if err := os.WriteFile(f.cfg, []byte(f.configText(t, extra)), 0o600); err != nil {
		t.Fatal(err)
	}
}

// rewriteConfigWithProviders is rewriteConfig for the one member a test cannot
// add with extra: a providers block is a key of the file and a second one
// would be a duplicate, so a machine whose provider block says something else
// is written by replacing the block itself.
func (f *managedPolicyFixture) rewriteConfigWithProviders(t *testing.T, providers string) {
	t.Helper()
	f.providers = providers
	f.rewriteConfig(t, "")
}

// narrowingFixture is the world the admission is measured in: the installation
// publishes its own node, and the node is then left with a per-run ceiling
// where the project was before the config was tightened, so the publish a
// coding agent's session makes next is one that only narrows.
//
// The node has to be one this installation actually wrote, and not a small one
// built by hand for the test. The gate holds every member no rule of it reads
// to what the node carries, so a hand-built node — no providers, no profiles,
// no accounts — makes the publish that supplies them a change to members this
// test is not about, and the gate refuses it. A node the publisher wrote, with
// one member moved, is also what the narrowing is in the field: an operator
// tightens the cap in the file, and the next publish brings the node down to
// it.
func narrowingFixture(t *testing.T, f *managedPolicyFixture, usd float64) {
	t.Helper()
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("this installation's own publish was refused: %v\n%s", err, out)
	}
	node, ok := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	if !ok {
		t.Fatalf("the published node at %s is not a block", projectpolicy.PathShared())
	}
	budget, ok := node["budget"].(map[string]any)
	if !ok {
		t.Fatalf("the published node carries no budget block: %v", node)
	}
	budget["per_run_usd"] = usd
	f.db.Set(projectpolicy.PathShared(), node)
}

// audits is the day's records, read back through the reader a surface uses, so
// what a test asserts about is what doctor and report would print.
func (f *managedPolicyFixture) audits(t *testing.T) []managedmode.AuditRecord {
	t.Helper()
	got, err := managedmode.ListAuditRecords(context.Background(), managedStorage(t, f.gcs), initRunsBucket, managedmode.AuditDate(managedGateTestNow))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// policyOf is the node at config/policy/shared, decoded: the read the policy
// fixture's own helper does, on this fixture's database.
func (f *managedPolicyFixture) policyOf(t *testing.T) *projectpolicy.Policy {
	t.Helper()
	b, err := json.Marshal(f.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	p, found, err := projectpolicy.Decode(b)
	if err != nil || !found {
		t.Fatalf("the published node does not decode (found=%v): %v", found, err)
	}
	return p
}

// appliedNodeBytes is the document the publish put on the database's own wire,
// taken off the fake's record of the requests it received: the client marshals
// the node's bytes verbatim into the PUT body, so the body IS the document that
// was applied, and hashing it with the test's own sha256 is a question the code
// under test cannot answer for itself. An oracle that BUILT the expected bytes —
// by loading the config and calling readPolicyNode, publishedPolicyOf and
// policyNodeForPublish, as this one first did — moves with the pipeline it is
// supposed to check: a digest taken over the wrong document would satisfy it
// exactly as well as the right one.
func appliedNodeBytes(t *testing.T, f *managedPolicyFixture) []byte {
	t.Helper()
	want := "/" + projectpolicy.PathShared() + ".json"
	var applied []byte
	for _, r := range f.db.Requests() {
		if r.Method == http.MethodPut && r.Path == want {
			applied = r.Body
		}
	}
	if applied == nil {
		t.Fatalf("no PUT of %s reached the database, so nothing was applied for the record to name", projectpolicy.PathShared())
	}
	return applied
}

// gateRefusal fails the test unless err is the managed gate's own refusal
// naming rule: the two halves the tests below turn on are that the sentence is
// the gate's (not the marker's, which is not a refusal this design makes) and
// that it names the rule that fired (D1023).
func gateRefusal(t *testing.T, err error, rule string) {
	t.Helper()
	if !errors.Is(err, managedmode.ErrNotConverged) {
		t.Fatalf("the refusal is not the gate's (%v): %v", managedmode.ErrNotConverged, err)
	}
	if !strings.Contains(err.Error(), managedmode.NotConverged) {
		t.Errorf("the refusal does not carry the gate's own sentence: %v", err)
	}
	if !strings.Contains(err.Error(), rule) {
		t.Errorf("the refusal does not name the rule %q that refused: %v", rule, err)
	}
	if strings.Contains(err.Error(), initflow.AgentRefusal("CLAUDECODE")) {
		t.Errorf("the refusal is the coding agent's own, so the gate was never asked: %v", err)
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Errorf("exit %d, want %d: a gate refusal is the session's to read, not an outage", got, ExitUserError)
	}
}

// mentions reports whether any line carries want: a rule that fired names the
// rule and then what it saw, so the assertions are about the rule and never
// about its whole sentence.
func mentions(lines []string, want string) bool {
	return slices.ContainsFunc(lines, func(s string) bool { return strings.Contains(s, want) })
}

// refusalRecord fails the test unless exactly one record was written and it
// says a managed project's step was refused by rule: the record is half of
// what a refusal is (D1025 — an unattended run that refused every step and
// reported success leaves, without it, no trace of why nothing happened).
func refusalRecord(t *testing.T, f *managedPolicyFixture, rule string) managedmode.AuditRecord {
	t.Helper()
	got := f.audits(t)
	if len(got) != 1 {
		t.Fatalf("the refusal left %d audit records, want one (D1025)", len(got))
	}
	rec := got[0]
	if rec.Verdict != managedmode.AuditRefused {
		t.Errorf("the record's verdict is %q, want %q", rec.Verdict, managedmode.AuditRefused)
	}
	if !mentions(rec.Rules, rule) {
		t.Errorf("the record does not name the rule %q that refused: %v", rule, rec.Rules)
	}
	if rec.Command != selfCommand()+" project policy publish" {
		t.Errorf("the record names the command %q", rec.Command)
	}
	if rec.Project != "aurora" || rec.GCPProject != initProject {
		t.Errorf("the record names %q in %q, want this installation", rec.Project, rec.GCPProject)
	}
	if rec.AgentMarker != "CLAUDECODE" {
		t.Errorf("the record says the session was %q", rec.AgentMarker)
	}
	if rec.Identity != "user:"+managedGateUser {
		t.Errorf("the record names the identity %q, want the account the write ran as", rec.Identity)
	}
	if rec.MarkerVersion != 1 {
		t.Errorf("the record names creation fact version %d, want the one the marks answered with", rec.MarkerVersion)
	}
	if !rec.At.Equal(managedGateTestNow) {
		t.Errorf("the record is at %s, want the write's own clock", rec.At)
	}
	return rec
}

// The red step's first half: --delete is never admitted, so in a managed
// project a coding agent's session reaches the GATE and is refused by it —
// not by the marker, whose refusal is the one this design replaces. Nothing is
// removed, and the refusal leaves the record an owner reads to find out why
// nothing happened.
func TestPolicyPublishManagedRefusesDelete(t *testing.T) {
	f := newManagedPolicyFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	before := nodeOf(t, f.db)
	t.Setenv("CLAUDECODE", "1") // a coding agent's session

	out, _, err := execute(t, "project", "policy", "publish", "--delete")
	if err == nil {
		t.Fatalf("a coding agent's session deleted the policy of a managed project:\n%s", out)
	}
	gateRefusal(t, err, policyDeleteRule)
	if after := nodeOf(t, f.db); after != before {
		t.Errorf("the refused deletion wrote something:\nbefore %s\nafter  %s", before, after)
	}
	refusalRecord(t, f, policyDeleteRule)
}

// The red step's second half: --seed-repos re-seeds the allow-list from this
// machine's own config, which is a widening by construction, and a widening is
// refused for the same reason a deletion is — the node bounds runs that are
// already launching.
func TestPolicyPublishManagedRefusesSeedRepos(t *testing.T) {
	f := newManagedPolicyFixture(t, "")
	node := staleBudgetNode()
	node["allow_repos"] = []string{"github/acme/app"}
	f.db.Set(projectpolicy.PathShared(), node)
	before := nodeOf(t, f.db)
	t.Setenv("CLAUDECODE", "1")

	out, _, err := execute(t, "project", "policy", "publish", "--seed-repos")
	if err == nil {
		t.Fatalf("a coding agent's session re-seeded the allow-list:\n%s", out)
	}
	gateRefusal(t, err, policySeedReposRule)
	if after := nodeOf(t, f.db); after != before {
		t.Errorf("the refused publish wrote something:\nbefore %s\nafter  %s", before, after)
	}
	if got := f.policyOf(t).AllowRepos; len(got) != 1 || got[0] != "github/acme/app" {
		t.Errorf("allow_repos = %v, want the node's own list: a refused publish never re-seeds", got)
	}
	refusalRecord(t, f, policySeedReposRule)
}

// --remove-routing drops the published policy's routing block, which is the
// one member a publish writes that decides where a Claude call goes: it is
// never admitted either, and the refusal is the gate's.
func TestPolicyPublishManagedRefusesRemoveRouting(t *testing.T) {
	f := newManagedPolicyFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	before := nodeOf(t, f.db)
	t.Setenv("CLAUDECODE", "1")

	out, _, err := execute(t, "project", "policy", "publish", "--remove-routing")
	if err == nil {
		t.Fatalf("a coding agent's session dropped the routing block:\n%s", out)
	}
	gateRefusal(t, err, policyRoutingFlagRule)
	if after := nodeOf(t, f.db); after != before {
		t.Errorf("the refused publish wrote something:\nbefore %s\nafter  %s", before, after)
	}
	refusalRecord(t, f, policyRoutingFlagRule)
}

// The red step's third part: the one shape the gate admits. The node the
// publish writes is narrower than the one it replaces — its per-run ceiling
// drops from the node's own to the config's, and every allow list, the routing
// table and the credentials block are untouched — so the session proceeds, and
// what it was admitted for is the document the record names.
func TestPolicyPublishManagedAdmitsANarrowerNode(t *testing.T) {
	f := newManagedPolicyFixture(t, "")
	narrowingFixture(t, f, 9)
	t.Setenv("CLAUDECODE", "1")

	out, errOut, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("a managed project refused a node narrower than the one it replaces: %v\n%s%s", err, out, errOut)
	}
	if !strings.Contains(out, initflow.AgentProceeded("CLAUDECODE")) {
		t.Errorf("the session was not told what it proceeds on:\n%s", out)
	}
	p := f.policyOf(t)
	if p.Budget.Mode != "enforce" || p.Budget.PerRunUSD != 5 {
		t.Errorf("the published budget is %+v, want the config's: a publish tightens a cap and never raises one", p.Budget)
	}
	got := f.audits(t)
	if len(got) != 1 {
		t.Fatalf("the admitted publish left %d audit records, want one (D1014)", len(got))
	}
	rec := got[0]
	if rec.Verdict != managedmode.AuditAdmitted {
		t.Errorf("the record's verdict is %q, want %q", rec.Verdict, managedmode.AuditAdmitted)
	}
	// The record names the bytes that were APPLIED, read back off the wire and
	// hashed by the test rather than built by the pipeline under test (D1022:
	// the judged document and the applied document are provably one artifact).
	applied := appliedNodeBytes(t, f)
	if rec.PlanDigest != gateDigest(applied) {
		t.Errorf("the record's plan_digest is %s, and the document this publish put on the wire hashes to %s: the record has to name the bytes that were written (D1022)", rec.PlanDigest, gateDigest(applied))
	}
	// And those bytes are the node this publish built, not the one it replaced:
	// the published node held per_run_usd 9 and the config states 5, so a digest
	// taken over the document the command READ — or over the diff it printed, or
	// over its own arguments — is a different artifact, and the two assertions
	// together are what tell them apart.
	var doc struct {
		Budget struct {
			PerRunUSD float64 `json:"per_run_usd"`
		} `json:"budget"`
	}
	if err := json.Unmarshal(applied, &doc); err != nil {
		t.Fatalf("the applied document does not decode: %v\n%s", err, applied)
	}
	if doc.Budget.PerRunUSD != 5 {
		t.Errorf("the document the record names carries per_run_usd %v, want the config's 5: the document that was judged is the one that was written", doc.Budget.PerRunUSD)
	}
	if len(rec.Rules) == 0 {
		t.Error("the record names no rule, and it is written for a step whose rules ran")
	}
	// And among them the rule that closes the gate over the members no rule
	// reads: an admission is the record of what was judged, and this is the
	// rule that says the node held nothing else that moved.
	if !mentions(rec.Rules, policyUnjudgedRule) {
		t.Errorf("the record of an admitted publish does not name %q among the rules that passed: %v", policyUnjudgedRule, rec.Rules)
	}
}

// The declared allowlist is the one member of this command a session must not
// write, and the gate is not what stops it: the gate judges the policy node
// (policyUnjudgedRule reads the members of the node this command publishes),
// while the device node is what admits a phone to every run of the project. A
// managed session whose node is narrower than the one it replaces is therefore
// ADMITTED — and it seeds no device, and says so, because admitting a person is
// a person's write (`fugaro pair`).
func TestPolicyPublishManagedSeedsNoDeviceNode(t *testing.T) {
	f := newManagedPolicyFixture(t, "")
	narrowingFixture(t, f, 9)
	// The declaration is added to the file and the device node cleared AFTER
	// the gate's own publish: that publish was a person's, so it seeded the
	// node from a file that declared nothing yet, and what this test is about
	// is a session that finds the declaration and no node.
	f.rewriteConfig(t, declaredMobileAllow)
	f.db.Set(rules.PathDevices, nil)
	t.Setenv("CLAUDECODE", "1")

	out, errOut, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("a managed project refused a node narrower than the one it replaces: %v\n%s%s", err, out, errOut)
	}
	if v := f.db.Value(rules.PathDevices); v != nil {
		t.Errorf("a coding agent's session seeded the device node with %v: what admits a phone to every run of the project is a person's write", v)
	}
	if !strings.Contains(out, "a device is a person's write") {
		t.Errorf("the session was not told what it left unwritten:\n%s", out)
	}
	if got := f.audits(t); len(got) != 1 || got[0].Verdict != managedmode.AuditAdmitted {
		t.Errorf("the publish's record is %+v, want the one admission the narrower node earns", got)
	}
}

// A managed project with no node published at all has nothing for a list to be
// unchanged or narrower than, so every repository the publish names would be
// admitted where none was — a widening by the same reading --seed-repos is one
// (spec §4.1 rule 5). The first node is the owner's to write, and a session
// that could write it could choose the boundary every later run is admitted by.
func TestPolicyPublishManagedRefusesAFirstPublish(t *testing.T) {
	f := newManagedPolicyFixture(t, "")
	before := nodeOf(t, f.db)
	t.Setenv("CLAUDECODE", "1")

	out, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatalf("a coding agent's session wrote the first node of a managed project:\n%s", out)
	}
	gateRefusal(t, err, policyReposRule)
	if after := nodeOf(t, f.db); after != before {
		t.Errorf("the refused first publish wrote something:\nbefore %s\nafter  %s", before, after)
	}
	refusalRecord(t, f, policyReposRule)

	// And the same world from a person's own terminal: the first node lands,
	// which is what makes the refusal above a boundary and not a wall.
	noAgentSession(t)
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("the owner of the managed project could not write the first node: %v\n%s", err, out)
	}
	if got := f.policyOf(t).AllowRepos; len(got) == 0 {
		t.Error("the owner's first publish wrote no allow_repos")
	}
}

// The other half of the same rule: a publish that would RAISE a cap is
// refused, whichever command it is (spec §4.1 rule 6). The comparison is the
// one `settings set` already decides with, so a widening this door refuses is
// a widening that door refuses.
func TestPolicyPublishManagedRefusesARaisedCap(t *testing.T) {
	f := newManagedPolicyFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNodeAt(1))
	before := nodeOf(t, f.db)
	t.Setenv("CLAUDECODE", "1")

	out, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatalf("a coding agent's session raised the project's per-run ceiling:\n%s", out)
	}
	gateRefusal(t, err, policyCapRule)
	if !strings.Contains(err.Error(), "budget.per_run_usd") {
		t.Errorf("the refusal does not name the member it would have raised: %v", err)
	}
	if after := nodeOf(t, f.db); after != before {
		t.Errorf("the refused publish wrote something:\nbefore %s\nafter  %s", before, after)
	}
	refusalRecord(t, f, policyCapRule)
}

// The orchestrator's guardrails are caps of the same rule, and this is the
// shape the review of O4 found: the block's spawn rates, batch size, running
// cap and class models are what bounds how much work a project's orchestrator
// sets going at once (D1239), so a publish that raises one raises a cap — and
// the two doors have to read it as one. They did not: the explicit door refused
// every change to the block as a member no rule judged, while a `fugaro update`
// in an agent's session raised the same rate with nothing asked at all.
//
// The tightening direction is the other half, and the reason the member is
// judged rather than merely refused: a session may lower a guardrail, which the
// unjudged rule could never admit — any change to the block at all was "a
// different orchestrator".
func TestPolicyPublishManagedRefusesARaisedGuardrail(t *testing.T) {
	f := newManagedPolicyFixture(t, "orchestrator: {spawn_per_minute: 1, max_running: 4}\n")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("this installation's own publish was refused: %v\n%s", err, out)
	}
	if p := f.policyOf(t); p.Orchestrator == nil || p.Orchestrator.SpawnPerMinute != 1 {
		t.Fatalf("the published node carries %+v, want the guardrails the file states", p.Orchestrator)
	}
	f.rewriteConfig(t, "orchestrator: {spawn_per_minute: 60, max_running: 4}\n")
	before := nodeOf(t, f.db)
	t.Setenv("CLAUDECODE", "1")

	out, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatalf("a coding agent's session raised the project's spawn rate:\n%s", out)
	}
	gateRefusal(t, err, policyCapRule)
	for _, want := range []string{"orchestrator.spawn_per_minute", "1", "60"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if after := nodeOf(t, f.db); after != before {
		t.Errorf("the refused publish wrote something:\nbefore %s\nafter  %s", before, after)
	}
	refusalRecord(t, f, policyCapRule)

	// The same session lowers the running cap, which the rule admits: a
	// guardrail moves down and never up.
	f.rewriteConfig(t, "orchestrator: {spawn_per_minute: 1, max_running: 2}\n")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("a coding agent's session could not tighten the project's guardrails: %v\n%s", err, out)
	}
	if p := f.policyOf(t); p.Orchestrator == nil || p.Orchestrator.MaxRunning != 2 {
		t.Errorf("the published node carries %+v, want the lowered running cap", p.Orchestrator)
	}
}

// The same rule over the accounts block, which is the other list a layer change
// can grow: an account's reach is which repositories may hold that token. Every
// account serves every admitted repository (D4206), so a reach the node's own
// allow_repos admits is no widening; one it does not admit is. The published
// node is narrowed to one repository here, so the second publish's reach (every
// enrolled repository) is wider than the node's allow_repos, which a publish
// without --seed-repos keeps, and the accounts rule is the one that fires.
func TestPolicyPublishManagedRefusesAWidenedAccountScope(t *testing.T) {
	one := "claude_accounts:\n  ops: { allow_data_to: [acme/app] }\n" +
		"job_shapes:\n  standard: { cpu: 1, memory: 512Mi }\n"
	f := newManagedPolicyFixture(t, one)
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("a person's own publish was refused: %v\n%s", err, out)
	}
	node, ok := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	if !ok {
		t.Fatalf("the published node is not an object")
	}
	node["allow_repos"] = []any{"github/acme/app"}
	node["accounts"].(map[string]any)["ops"] = map[string]any{"allow_data_to": []any{"github/acme/app"}}
	f.db.Set(projectpolicy.PathShared(), node)
	before := nodeOf(t, f.db)
	t.Setenv("CLAUDECODE", "1")

	out, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatalf("a coding agent's session widened an account's scope:\n%s", out)
	}
	gateRefusal(t, err, policyAccountsRule)
	if !strings.Contains(err.Error(), "accounts.ops") {
		t.Errorf("the refusal does not name the block that grew: %v", err)
	}
	if after := nodeOf(t, f.db); after != before {
		t.Errorf("the refused publish wrote something:\nbefore %s\nafter  %s", before, after)
	}
	refusalRecord(t, f, policyAccountsRule)
}

// And the third list: project_secrets.bitbucket-token's allow_data_to, which
// the node's bitbucket_token block is derived from. The block is a proxied
// per-repository job's whole admission (D493), so an entry that grew is a
// credential that reaches one more repository, and the block is derived with
// no profile mounting it — the derivation is not a statement about a mount.
func TestPolicyPublishManagedRefusesAWidenedBitbucketToken(t *testing.T) {
	one := "project_secrets:\n  bitbucket-token: { allow_data_to: [workspace-a/repo-a] }\n"
	two := strings.Replace(one, "allow_data_to: [workspace-a/repo-a]", "allow_data_to: [workspace-a/repo-a, workspace-a/repo-b]", 1)
	f := newManagedPolicyFixture(t, one)
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("a person's own publish was refused: %v\n%s", err, out)
	}
	token := f.policyOf(t).BitbucketToken
	if token == nil || len(token.AllowRepos) != 1 {
		t.Fatalf("the first publish wrote bitbucket_token = %+v, want the block the file's one entry derives", token)
	}
	f.rewriteConfig(t, two)
	before := nodeOf(t, f.db)
	t.Setenv("CLAUDECODE", "1")

	out, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatalf("a coding agent's session widened the Bitbucket token's reach:\n%s", out)
	}
	gateRefusal(t, err, policyBitbucketRule)
	if !strings.Contains(err.Error(), "bitbucket/workspace-a/repo-b") {
		t.Errorf("the refusal does not name the repository the block would newly admit: %v", err)
	}
	if after := nodeOf(t, f.db); after != before {
		t.Errorf("the refused publish wrote something:\nbefore %s\nafter  %s", before, after)
	}
	refusalRecord(t, f, policyBitbucketRule)
}

// The rule that closes the gate over everything the rules above do not read.
// The node carries sixteen members and the rules above judge seven of them, so
// the shapes below were each admitted in a gated session before this rule
// existed — a session could write the node's review floor away, point a
// provider at a host of its own, or hand itself an image catalog, and the only
// thing that answered was the marker's refusal in a project that is not
// managed. Each of the tests below is one member of the list.
//
// refusedMemberChange is the world they share: the installation publishes its
// own node, the file changes in one member no rule reads, and a coding agent's
// session publishes again. The refusal has to be the gate's, has to name the
// member that changed, and must leave the node exactly as it was.
func refusedMemberChange(t *testing.T, member, extra string, rewrite func(t *testing.T, f *managedPolicyFixture)) {
	t.Helper()
	f := newManagedPolicyFixture(t, extra)
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("this installation's own publish was refused: %v\n%s", err, out)
	}
	rewrite(t, f)
	before := nodeOf(t, f.db)
	t.Setenv("CLAUDECODE", "1")

	out, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatalf("a coding agent's session changed %s, which no rule of this gate reads:\n%s", member, out)
	}
	gateRefusal(t, err, policyUnjudgedRule)
	if want := "a different " + member; !strings.Contains(err.Error(), want) {
		t.Errorf("the refusal does not name the member that changed (%q): %v", want, err)
	}
	if after := nodeOf(t, f.db); after != before {
		t.Errorf("the refused publish wrote something:\nbefore %s\nafter  %s", before, after)
	}
	refusalRecord(t, f, policyUnjudgedRule)
}

// rewriteWith is the second publish of a machine whose file differs from the
// first's by extra only.
func rewriteWith(extra string) func(t *testing.T, f *managedPolicyFixture) {
	return func(t *testing.T, f *managedPolicyFixture) { f.rewriteConfig(t, extra) }
}

// review_floor: the owner's floor is the member that binds the operator's own
// runs, and the file takes it away with one written-empty key. The node then
// reviews to whatever each layer asks, which is the state the floor exists to
// make unreachable — and an agent that could write it away could turn review
// off for every run of the project without changing a single repository.
//
// The shape is the one D722 makes dangerous rather than a lowered rank: a
// floor member written empty is no floor at all, and the member is kept by the
// publisher only when the file says nothing about it.
func TestPolicyPublishManagedRefusesARemovedReviewFloor(t *testing.T) {
	refusedMemberChange(t, "review_floor", "review_floor:\n  pro: [l2]\n", rewriteWith("review_floor: {}\n"))
}

// verifier_accounts: the identities that may ask the credentials service
// whether a verdict's signature is the service's. One address more is one more
// identity the session can name to a route that answers questions about the
// project's signed verdicts.
func TestPolicyPublishManagedRefusesAWidenedVerifierList(t *testing.T) {
	refusedMemberChange(t, "verifier_accounts",
		"verifier_accounts: [ops@example.invalid]\n",
		rewriteWith("verifier_accounts: [ops@example.invalid, ops-alt@example.invalid]\n"))
}

// A provider's base_url: the worst of the members no rule reads, because
// routing still compares equal. The block says where a model call goes and
// which secret is sent with it, so a base_url the session chose is every
// routed call of the project — and the provider's secret — sent to a host of
// the session's, with the routing rule reporting the route as untouched.
func TestPolicyPublishManagedRefusesAChangedProviderBaseURL(t *testing.T) {
	refusedMemberChange(t, "providers", "", func(t *testing.T, f *managedPolicyFixture) {
		f.rewriteConfigWithProviders(t, strings.Replace(projectProvidersYAML,
			"base_url: https://openrouter.ai/api/v1", "base_url: https://models.example.invalid/api/v1", 1))
	})
}

// image_catalog: the named images a repository's runs execute in, each a
// Dockerfile this installation fetches and builds or a prebuilt image it
// pulls. A catalog the session wrote is code of the session's choosing running
// in every job that names an entry — and the sources a Dockerfile entry names
// are repositories and paths of its own.
func TestPolicyPublishManagedRefusesAChangedImageCatalog(t *testing.T) {
	refusedMemberChange(t, "image_catalog", "", rewriteWith(
		"image_catalog:\n  entries:\n    - name: tools\n      tags: [node]\n      source: { kind: image, image: ghcr.io/acme/tools:1 }\n"))
}

// bitbucket_api_roots: the roots the runner accepts FUGARO_BITBUCKET_API_URL
// for, matched exactly. One root more is one more host a run of the project
// may be told to reach for a token-bearing call.
func TestPolicyPublishManagedRefusesAWidenedBitbucketAPIRoot(t *testing.T) {
	refusedMemberChange(t, "bitbucket_api_roots",
		"bitbucket_api_roots: [https://api.bitbucket.example/2.0]\n",
		rewriteWith("bitbucket_api_roots: [https://api.bitbucket.example/2.0, https://api.bitbucket-alt.example/2.0]\n"))
}

// base_branch: what a repository of this project runs against when neither its
// committed fugaro.yaml nor its local entry names one. Moving it moves the
// branch every run of the project is made on — and the runs that follow are
// the ones a review then reads.
func TestPolicyPublishManagedRefusesAChangedBaseBranch(t *testing.T) {
	refusedMemberChange(t, "base_branch", "", rewriteWith("base_branch: develop\n"))
}

// profiles: a job shape's size is what every run of it is given, so a raised
// cpu is more compute spent in the project's name, and no rule reads it.
func TestPolicyPublishManagedRefusesAChangedProfile(t *testing.T) {
	refusedMemberChange(t, "job_shapes", "job_shapes:\n  standard: { cpu: 1, memory: 512Mi }\n",
		rewriteWith("job_shapes:\n  standard: { cpu: 2, memory: 512Mi }\n"))
}

// model_prices: the owner's price overrides, which are the figures a run is
// metered and charged by. A price the session wrote is the one the project's
// own ceiling is measured with and the one its reports carry, so a lie in
// either direction is a lie about what the project spent: a cheapened model
// keeps runs going that the owner's own figure would have stopped.
func TestPolicyPublishManagedRefusesChangedModelPrices(t *testing.T) {
	refusedMemberChange(t, "model_prices", "", rewriteWith(
		"model_prices:\n  deepseek/deepseek-v4-flash: { input_per_m: 0.02, output_per_m: 0.08 }\n"))
}

// binaries: the owner's grant of the paths a run may add a binary at and of the
// cap a run is held to (D981–D983, AR1). No rule of this gate reads the block,
// and the decider is where the member stays: a rule for it would be a rule
// whose subject is the thing the gate exists to hold back — the run's own
// agent, which reads this grant — and a rule narrow enough to be safe would
// have to special-case the coder admitting its own payload (D986). What the
// gate answers instead is the rule that closes over every member the others do
// not read: the block is compared by the member map of the two nodes, so any
// move a session makes with it is a change no rule judged and is refused by
// name. The widened list below is one such move; the other direction — the
// written empty block that takes the grant away — is refused by the same
// comparison, because what is held to equality is the member and not the
// direction it moved in.
func TestAnAgentsPublishMayNotMoveTheBinariesBlock(t *testing.T) {
	refusedMemberChange(t, "binaries", "binaries:\n  allow: [\"brand/*.png\"]\n  max_bytes: 1048576\n",
		rewriteWith("binaries:\n  allow: [\"brand/*.png\", \"website/public/**\"]\n  max_bytes: 1048576\n"))
}

// reports_commit: the repository every report of the project is committed into
// (D2750, D2751; periodic-reviews R14). No rule of this gate reads the member,
// and that is the right answer here rather than a rule: the decider is the
// owner, who states the designation in the local project config, and an agent's
// publish may not move it at all — a session that could would be choosing the
// repository a commit run opens a pull request in, under the user's own
// identity, which is the one decision D2751 keeps to the owner. What answers
// is the rule that closes over every member the others do not read: the block
// is compared by the member map of the two nodes, so any move a session makes
// with it is a change no rule judged and is refused by name. The move below is
// one such; the other direction — the written empty block that takes the
// designation away — is refused by the same comparison, because what is held to
// equality is the member and not the direction it moved in.
func TestAnAgentsPublishRefusesAReportsCommitMember(t *testing.T) {
	refusedMemberChange(t, "reports_commit", "reports_commit: { repo: acme/reports }\n",
		rewriteWith("reports_commit: { repo: acme/elsewhere }\n"))
}

// orchestrator_deadlines: no rule reads them, so a session cannot move them.
func TestAnAgentsPublishRefusesAChangedOrchestratorDeadline(t *testing.T) {
	refusedMemberChange(t, "orchestrator_deadlines", "orchestrator_deadlines: { review: 30m }\n",
		rewriteWith("orchestrator_deadlines: { review: 1d }\n"))
}

// The plan's §5 wiring property for this command: the gate is read BEFORE the
// first write. The world that says so is one where the mark read fails — a
// project this program cannot prove is managed is a project whose
// confirmations it must not skip — so the session is refused, and the node and
// the per-repository children are exactly as they were. A command that read
// the gate after its write, or that wrote the children before judging the
// node, would have left one of the two changed.
func TestPolicyPublishReadsTheGateBeforeAnyWrite(t *testing.T) {
	f := newManagedPolicyFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	f.db.Set(projectpolicy.PathRepos(), map[string]any{"github-acme-app": map[string]any{"accounts": []string{"default"}}})
	f.gcs.RefusePath(managed.MarkerObject, http.StatusInternalServerError, "INTERNAL", "", "backend error")
	before := nodeOf(t, f.db)
	t.Setenv("CLAUDECODE", "1")

	out, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatalf("a creation fact that could not be read was read as a permission:\n%s", out)
	}
	if !strings.Contains(err.Error(), "creation fact") {
		t.Errorf("the refusal does not say what could not be read: %v", err)
	}
	if after := nodeOf(t, f.db); after != before {
		t.Errorf("the publish wrote before it read the gate:\nbefore %s\nafter  %s", before, after)
	}
	if got := f.audits(t); len(got) != 0 {
		t.Errorf("a record was written for a project whose marks could not be read: %v", got)
	}
}

// TestProjectPolicyRefusesUnmanaged: the same refusal at the owner's own
// terminal (T7b, D2217). The published node is what every run of the project is
// admitted by, so a project that is not managed is refused before anything is
// written — at the budget database this command opens first, which is the fence
// — and nothing of it is recorded. What refuses
// is the project and not the session: TestPolicyPublishUnmanagedProject
// KeepsTheAgentRefusal below is the same world in a coding agent's session.
func TestProjectPolicyRefusesUnmanaged(t *testing.T) {
	f := newUnmanagedPolicyFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	before := nodeOf(t, f.db)

	out, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatalf("the policy of a project that is not managed was published:\n%s", out)
	}
	checkFenceRefusal(t, err, "project policy publish")
	if got := ExitCode(err); got != ExitUserError {
		t.Errorf("exit %d, want %d", got, ExitUserError)
	}
	if after := nodeOf(t, f.db); after != before {
		t.Errorf("the refused publish wrote something:\nbefore %s\nafter  %s", before, after)
	}
	if got := f.audits(t); len(got) != 0 {
		t.Errorf("an unmanaged project left %d audit records, want none (D1025)", len(got))
	}
}

// The other side of the same boundary: a project that is NOT managed is
// refused by D2217's fence, before anything is read or written, in the same
// sentence a person at their own terminal reads there — the marks are what make
// a managed project, and a project without them is every ordinary project.
// What refuses it is the project and not the session, which is why the fence's
// clause is what this asserts and not an agent refusal.
func TestPolicyPublishUnmanagedProjectKeepsTheAgentRefusal(t *testing.T) {
	f := newUnmanagedPolicyFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	before := nodeOf(t, f.db)
	t.Setenv("CLAUDECODE", "1")

	out, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatalf("a coding agent's session published the policy of a project that is not managed:\n%s", out)
	}
	checkFenceRefusal(t, err, "project policy publish")
	if got := ExitCode(err); got != ExitUserError {
		t.Errorf("exit %d, want %d", got, ExitUserError)
	}
	if strings.Contains(err.Error(), managedmode.NotConverged) {
		t.Errorf("a project that is not managed was refused by the gate's sentence: %v", err)
	}
	if after := nodeOf(t, f.db); after != before {
		t.Errorf("the refused publish wrote something:\nbefore %s\nafter  %s", before, after)
	}
	if got := f.audits(t); len(got) != 0 {
		t.Errorf("a project that is not managed left %d audit records, want none (D1025)", len(got))
	}
}

// Half a mark is not a managed project, and this is the half that is easy to
// write and hard to notice: the creation fact is in the runs bucket, with the
// label the read proves the bucket by, and the project itself carries no
// fugaro_managed label. The read requires BOTH — it answers "not managed" from
// the label alone, without looking in the bucket — so D2217's fence refuses the
// publish and nothing is recorded: an implementation that accepted the object
// alone would admit a publish in a project its owner never put into managed
// mode.
func TestPolicyPublishOneMarkIsNotManaged(t *testing.T) {
	f := newUnmanagedPolicyFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	f.gcs.AddBucket(initRunsBucket, initProjectNumber, map[string]string{gcp.LabelManaged: gcp.ManagedValue})
	f.gcs.Put(initRunsBucket, managed.MarkerObject, policyMarker())
	before := nodeOf(t, f.db)
	t.Setenv("CLAUDECODE", "1")

	out, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatalf("half a mark admitted a coding agent's publish:\n%s", out)
	}
	checkFenceRefusal(t, err, "project policy publish")
	if got := ExitCode(err); got != ExitUserError {
		t.Errorf("exit %d, want %d", got, ExitUserError)
	}
	if after := nodeOf(t, f.db); after != before {
		t.Errorf("the refused publish wrote something:\nbefore %s\nafter  %s", before, after)
	}
	if got := f.audits(t); len(got) != 0 {
		t.Errorf("a project with half a mark left %d audit records, want none", len(got))
	}
}

// A project whose cloud half this installation cannot even build the clients
// of — the config names no endpoint for GCS or Resource Manager, which is what
// an installation that predates them reads as — is a project the gate cannot
// ask about, and one it has therefore not proved is managed. The read that
// cannot be made is not a permission and it is not a refusal either (D2218): a
// person's own publish goes on as an unmanaged project's, and so does a coding
// agent's, whose refusal D3425 lifted. Nothing is recorded — the record family
// is a managed project's (D1025) — and no sentence about the installation's
// endpoints reaches the session.
func TestPolicyPublishUnbuildableGateAdmitsTheAgent(t *testing.T) {
	f := newManagedPolicyFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	// The storage and Resource Manager endpoints go, so the gate's own client
	// set cannot be built while every other endpoint — the budget database's
	// and Firestore's — is the fixture's own.
	cfg := f.configText(t, "")
	cfg = strings.Replace(cfg, "storage: "+f.gcs.URL+"/storage/v1/, ", "", 1)
	cfg = strings.Replace(cfg, "resource_manager: "+f.crm.URL+"/, ", "", 1)
	if err := os.WriteFile(f.cfg, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDECODE", "1")

	out, errOut, err := execute(t, "project", "policy", "publish")
	if err == nil || !strings.Contains(err.Error(), "your own terminal") || len(err.Error()) > 140 {
		t.Fatalf("a session with no storage endpoint was not refused in one line naming the owner's terminal: %v\n%s%s", err, out, errOut)
	}
	if got := f.audits(t); len(got) != 0 {
		t.Errorf("a refused session left %d audit records, want none", len(got))
	}
}

// And a person's own session on a MANAGED project pays nothing for the gate:
// not a record, and not even a read — the creation fact is refused at the API
// here, and the publish still lands, because the gate is the coding agent's
// session's business and a person's own confirmation is already the record.
func TestPolicyPublishOwnerOfAManagedProjectPaysNothingForTheGate(t *testing.T) {
	f := newManagedPolicyFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	f.gcs.RefusePath(managed.MarkerObject, http.StatusInternalServerError, "INTERNAL", "", "backend error")

	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("a person's own publish of a managed project stopped on the gate: %v\n%s", err, out)
	}
	if got := f.policyOf(t).Budget.PerRunUSD; got != 5 {
		t.Errorf("the published per-run ceiling is %v, want the config's", got)
	}
	if got := f.audits(t); len(got) != 0 {
		t.Errorf("a person's own publish left %d audit records, want none: the record family is the gate's", len(got))
	}
}

// The other half of the same property: a person's session skips readManagedGate
// even when the marks ARE there and readable — no verdict, no record, and no
// refusal the gate would have made. What the publish reads is the fence's own
// question instead (D2217): a fenced command asks whether the project is managed
// before it opens a client, for a person at their own terminal exactly as for a
// session, because what refuses an unmanaged project is the project and not the
// session. It is asked at each cloud seam this command opens — the with-open and
// the budget one — so what the run adds is the fence's read, twice, and nothing
// else: the creation fact and the bucket it lives in, and the project's own
// labels. A publish that reached the gate, or any third thing, shows up here.
func TestPolicyPublishOwnersOwnSessionReadsNoMark(t *testing.T) {
	f := newManagedPolicyFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	// The fixture has just written the marks, which is itself a call to each
	// fake: what this test counts is the calls THIS publish adds.
	gcsBefore, crmBefore := len(f.gcs.Requests()), len(f.crm.Requests())

	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("a person's own publish of a managed project was refused: %v\n%s", err, out)
	}
	if got := f.policyOf(t).Budget.PerRunUSD; got != 5 {
		t.Errorf("the published per-run ceiling is %v, want the config's", got)
	}
	for _, r := range f.gcs.Requests()[gcsBefore:] {
		if r.Method != http.MethodGet || (!strings.HasSuffix(r.Path, "/b/"+initRunsBucket) && !strings.Contains(r.Path, "/o/"+managed.MarkerObject)) {
			t.Errorf("a person's own publish asked storage for %s %s, want the fence's read of the creation fact and of the bucket it lives in and nothing else", r.Method, r.Path)
		}
	}
	for _, r := range f.crm.Requests()[crmBefore:] {
		if r.Method != http.MethodGet || !strings.HasSuffix(r.Path, "/projects/"+initProject) {
			t.Errorf("a person's own publish asked Resource Manager for %s %s, want the fence's read of the project's own labels and nothing else", r.Method, r.Path)
		}
	}
	if got := f.audits(t); len(got) != 0 {
		t.Errorf("a person's own publish left %d audit records, want none: a write nothing was admitted for has nothing to file", len(got))
	}
}

func routingTableNode(kind routing.Kind, memberType string) *projectpolicy.Policy {
	pool := config.Pool{Name: "shared", Members: []string{"bmb"}, LegacyOpen: true}
	return &projectpolicy.Policy{
		CraftCredentials: []config.Credential{{Name: "bmb", Type: memberType}},
		CraftPools:       []config.Pool{pool},
		ModelRouting: &projectpolicy.ModelRouting{
			Entries: routing.Table{{Match: "claude-opus-5-5", Chain: []routing.Source{{Kind: routing.KindPool, Pool: "shared"}, {Kind: kind, Admit: []string{"acme/app"}}}}},
			Pools:   []config.Pool{pool},
		},
	}
}

// TestPolicyRoutingTableRuleAdmitsOnlyAFirstTableThatStaysWithAnthropic: a
// session may publish the first routing table of a project when it sends calls
// to Anthropic and the project's own Claude accounts only, and nothing else.
func TestPolicyRoutingTableRuleAdmitsOnlyAFirstTableThatStaysWithAnthropic(t *testing.T) {
	good := routingTableNode(routing.KindAnthropic, config.CredentialTypeClaudeOAuth)
	if got := policyRoutingTableRefusal(&projectpolicy.Policy{}, good); got != "" {
		t.Errorf("a first Anthropic-only table was refused: %s", got)
	}
	if got := policyRoutingTableRefusal(good, good); got != "" {
		t.Errorf("an unchanged table was refused: %s", got)
	}
	if got := policyRoutingTableRefusal(nil, routingTableNode(routing.KindProvider, config.CredentialTypeClaudeOAuth)); got == "" {
		t.Error("a table routing to a provider was admitted")
	}
	if got := policyRoutingTableRefusal(nil, routingTableNode(routing.KindAnthropic, config.CredentialTypeOpenRouter)); got == "" {
		t.Error("a pool holding an OpenRouter key was admitted")
	}
	changed := routingTableNode(routing.KindAnthropic, config.CredentialTypeClaudeOAuth)
	changed.ModelRouting.Entries[0].Match = "claude-sonnet-5-5"
	if got := policyRoutingTableRefusal(good, changed); got == "" {
		t.Error("a change to a published table was admitted")
	}
}

func TestAnAgentsPublishRefusesAConfigMirrorMember(t *testing.T) {
	refusedMemberChange(t, "config_mirror", "config_mirror: { repo: acme/config }\n",
		rewriteWith("config_mirror: { repo: acme/elsewhere }\n"))
}

// orchestratorSwitchNode sets the published node's orchestrator_enabled to a
// JSON literal, or removes it when member is empty.
func orchestratorSwitchNode(t *testing.T, f *managedPolicyFixture, member string) {
	t.Helper()
	doc, ok := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	if !ok {
		t.Fatal("no published node")
	}
	delete(doc, "orchestrator_enabled")
	if member != "" {
		var v any
		if err := json.Unmarshal([]byte(member), &v); err != nil {
			t.Fatal(err)
		}
		doc["orchestrator_enabled"] = v
	}
	f.db.Set(projectpolicy.PathShared(), doc)
}

func TestManagedGateAdmitsOrchestratorOff(t *testing.T) {
	f := newManagedPolicyFixture(t, "")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Setenv("CLAUDECODE", "1")
	if out, _, err := execute(t, "project", "orchestrator", "off"); err != nil {
		t.Fatalf("a session's orchestrator off was refused: %v\n%s", err, out)
	}
	if p := f.policyOf(t); p.OrchestratorEnabled == nil || *p.OrchestratorEnabled {
		t.Errorf("orchestrator_enabled = %v, want false", p.OrchestratorEnabled)
	}
}

func TestManagedGateAdmitsOrchestratorOn(t *testing.T) {
	f := newManagedPolicyFixture(t, "")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	orchestratorSwitchNode(t, f, "false")
	t.Setenv("CLAUDECODE", "1")
	if out, _, err := execute(t, "project", "orchestrator", "on"); err != nil {
		t.Fatalf("a session's orchestrator on was refused: %v\n%s", err, out)
	}
	if p := f.policyOf(t); p.OrchestratorEnabled != nil {
		t.Errorf("orchestrator_enabled = %v, want cleared", *p.OrchestratorEnabled)
	}
}

func TestManagedGateStillRefusesAnUnjudgedMemberBesideIt(t *testing.T) {
	f := newManagedPolicyFixture(t, "review_floor:\n  pro: [l2]\n")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	orchestratorSwitchNode(t, f, "false")
	f.rewriteConfig(t, "review_floor: {}\n")
	t.Setenv("CLAUDECODE", "1")
	_, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatal("a publish that changes an unjudged member beside the switch was admitted")
	}
	gateRefusal(t, err, policyUnjudgedRule)
}
