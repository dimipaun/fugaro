package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	crm "google.golang.org/api/cloudresourcemanager/v1"
	storage "google.golang.org/api/storage/v1"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/infra"
	managed "github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
)

// image_build_managed.go's tests: a person at their own terminal in a managed
// project builds a CATALOG ENTRY without typing the project's name (NP3, the
// owner's ruling of 2026-11-06), under the row D1206 writes for this command —
// the entry exists in the effective catalog and the build account is the
// project's own for that entry's source repository, with the project's kill
// switch read before every build.
//
// What is pinned here, and why each one is a test rather than a comment. The
// typed prompt this door stands in for used to be the only thing between a
// person and a billable Cloud Build, so "the person was asked nothing" is a
// claim about an ABSENCE — and a command that asked and a command that did not
// both submit one build in a test that only watched the fake's request count.
// Three things say it instead: the reader the person's own stdin is handed to is
// never reached (unreadStdin fails the test when anything reads it), the
// sentence the prompt prints is nowhere in what the person read, and what the
// person read is the gate's own line.
//
// T4 removed the prompt from the other arms too, so what is left here is the
// gate and not the absence beside it. The prompt is gone from EVERY session —
// a pipe, --json, a coding agent's — and what takes its place is the lease the
// command takes before it submits (image_build_lease.go): the billable build is
// bounded by the project's caps rather than by a count in its marker (D1543).
// So a project that is not managed records nothing and builds anyway, a mark
// that cannot be read is not a permission and not a refusal either — the door
// answers nil and the build goes out under its lease — and an agent's session
// builds under exactly the same lease, because the one fence the policy adds
// around agents is raising a cap (D1542) and a build that cannot raise its own
// cap is bounded by it. What still stops a build is the row's own rules: an
// entry the catalog does not hold, an account that is another project's, and
// the kill switch, which is re-read before each build (D1013).
//
// Every world below is hermetic: internal/gcpfake's Cloud Build, Secret
// Manager, GCS, Resource Manager and RTDB fakes, t.TempDir() for every file,
// and the credentials read off a path in that directory (isolateGateCredentials)
// so a developer's own Application Default Credentials can never decide what a
// record says. No test here contacts a cloud.

// buildWorld is one installation's marks and clients, over the fixture whose
// config the command reads: where a record is written and read back. The
// fixture's own runs bucket and this world's GCS fake are the same bucket by
// name — the one the installation's GCP project derives — which is what a record
// written through the gate and read back through a surface have in common.
type buildWorld struct {
	gcs *gcpfake.GCS
	crm *crm.Service
	// crmFake is the project's label as the owner changes it: the marks are
	// re-read immediately before every write (D1024), so a test that revokes
	// one has to be able to take the label away between two reads -- and the
	// service crm is a client of the fake, not the fake itself.
	crmFake *gcpfake.CRM
	db      *gcpfake.RTDB
	s       *storage.Service
}

// managedBuildMarker is the creation fact of a managed installation: the
// version-3 object M5 writes, carrying the project it names and the count of
// image builds one invocation may start. The count is no longer read by this
// command (T4, D1543 removed the bound and replaced it with the lease), so its
// value is a fact about the marker's own shape here; the marker has to be there
// and readable for the gate to answer "managed" at all.
func managedBuildMarker(bound int64) []byte {
	return []byte(fmt.Sprintf(`{"version":3,"gcp_project":%q,"budget":{"amount":5000,"currency":"USD"},"max_image_builds":%d}`, initProject, bound))
}

// managedBuildWorld makes the fixture f an installation the marks call managed:
// the runs bucket's own label and creation fact, the project's label, the
// budget database the ownership question is asked with (D1017), and the three
// endpoints a gate reads and records through.
//
// Why the runs bucket is rewritten to the project's own name. The record goes
// into the runs bucket (managedGate.record) and the marks are read out of the
// bucket the installation's GCP project derives, so both halves of this world
// have to be the one bucket the fixture would have named after `fugaro update`.
func managedBuildWorld(t *testing.T, f *cloudFixture, marker []byte) *buildWorld {
	t.Helper()
	isolateGateCredentials(t)
	gcs, c := gcpfake.NewGCS(t), gcpfake.NewCRM(t)
	db := buildBudgetWorld(t, f)
	// Every endpoint infra.NewClients insists on with no_auth (fakes) has to be
	// here: one left empty would send a call to Google itself.
	iam, ar, sch := gcpfake.NewIAM(t), gcpfake.NewArtifactRegistry(t), gcpfake.NewScheduler(t)
	gcs.AddBucket(initRunsBucket, initProjectNumber, map[string]string{gcp.LabelManaged: gcp.ManagedValue})
	gcs.Put(initRunsBucket, managed.MarkerObject, marker)
	c.AddProject(initProject, initProjectNumber)
	labelled(c, initProject)
	setConfigScalar(t, "runs_bucket", initRunsBucket)
	rewriteConfig(t, "no_auth: true }",
		"storage: "+gcs.URL+"/storage/v1/, resource_manager: "+c.URL+"/, iam: "+iam.URL+
			"/, artifact_registry: "+ar.URL+"/, cloud_scheduler: "+sch.URL+"/, no_auth: true }")
	return &buildWorld{gcs: gcs, crm: managedCRM(t, c), crmFake: c, db: db, s: managedStorage(t, gcs)}
}

// unmanagedBuildWorld is the ordinary installation: the runs bucket and the
// project exist and carry no mark of any kind, so the marks answer "not
// managed" rather than failing to be read.
func unmanagedBuildWorld(t *testing.T, f *cloudFixture) *buildWorld {
	t.Helper()
	isolateGateCredentials(t)
	gcs, c := gcpfake.NewGCS(t), gcpfake.NewCRM(t)
	db := buildBudgetWorld(t, f)
	// Every endpoint infra.NewClients insists on with no_auth (fakes) has to be
	// here: one left empty would send a call to Google itself.
	iam, ar, sch := gcpfake.NewIAM(t), gcpfake.NewArtifactRegistry(t), gcpfake.NewScheduler(t)
	gcs.AddBucket(initRunsBucket, initProjectNumber, nil)
	c.AddProject(initProject, initProjectNumber)
	setConfigScalar(t, "runs_bucket", initRunsBucket)
	rewriteConfig(t, "no_auth: true }",
		"storage: "+gcs.URL+"/storage/v1/, resource_manager: "+c.URL+"/, iam: "+iam.URL+
			"/, artifact_registry: "+ar.URL+"/, cloud_scheduler: "+sch.URL+"/, no_auth: true }")
	return &buildWorld{gcs: gcs, crm: managedCRM(t, c), crmFake: c, db: db, s: managedStorage(t, gcs)}
}

// rewriteConfig replaces old with new in the fixture's config, and fails when
// old is not there: every one of these rewrites is stated over the fixture's own
// text, so one that silently did nothing would leave a test asserting about a
// world it never built.
func rewriteConfig(t *testing.T, old, new string) {
	t.Helper()
	path := os.Getenv("FUGARO_CONFIG")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := strings.Replace(string(data), old, new, 1)
	if out == string(data) {
		t.Fatalf("this fixture's config has no %q to rewrite:\n%s", old, data)
	}
	if err := os.WriteFile(path, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
}

// audits is the day's records of this world's installation, read back through
// the reader a surface uses: what these tests assert about is what doctor and
// report would print.
func (w *buildWorld) audits(t *testing.T) []managedmode.AuditRecord {
	t.Helper()
	got, err := managedmode.ListAuditRecords(context.Background(), w.s, initRunsBucket, managedmode.AuditDate(managedGateTestNow))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// fixtureConfig is the fixture's own config as the command loads it: the machine
// type, the region and the registry host every plan value and every rule is
// stated over come from here, so a test that spells a document out reads the
// same ones the command does instead of guessing them.
func fixtureConfig(t *testing.T) *localcfg.Config {
	t.Helper()
	lc, err := localcfg.Load(os.Getenv("FUGARO_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	return lc
}

// buildHostAndAccount are the two values the catalog arm states its build with:
// the installation's own registry host, and the project's build identity, which
// is the account a catalog build runs as (B6, D2301) — not the account
// infra.Repo derives for the fixture's repository (acme/app on Bitbucket).
func buildHostAndAccount(t *testing.T, lc *localcfg.Config) (host, account string) {
	t.Helper()
	host, err := infra.RegistryHost(lc)
	if err != nil {
		t.Fatal(err)
	}
	return host, gcp.BuildIdentityEmail(initProject)
}

// catalogBuildPlan is the document the catalog arm judges and records for one
// entry: the entries the invocation builds, the entry this admission is about,
// and the installation's one shared registry a catalog image is pushed into
// (D1152), with the facts D1013 re-reads before each build.
//
// The billable builds one invocation may start are no longer among them: the
// count went with the lease (T4, D1543), and what bounds a build now is the
// reservation the caller takes immediately after this judgement.
func catalogBuildPlan(t *testing.T, lc *localcfg.Config, entries []string, entry string) buildPlan {
	t.Helper()
	host, account := buildHostAndAccount(t, lc)
	registry := host + "/" + gcp.SharedRegistryRepoID()
	named := make([]config.Entry, len(entries))
	for i, e := range entries {
		named[i] = config.Entry{Name: e}
	}
	return buildPlan{
		Repo: "acme/app", Slug: mustSlug("bitbucket", "acme/app"), Origin: "acme/app", Entry: entry, Entries: entries,
		Kind: config.BaseKind, Base: "b:1",
		Account: account, Registry: registry, Machine: lc.Build.MachineType,
		What: catalogBuildBanner(named, lc.Build.MachineType, account, registry),
	}
}

// catalogPrebuiltPlan is catalogBuildPlan for the prebuilt entry the catalog
// fixture holds: what the document says the invocation submits is drawn from
// each entry's own source, so the entry arrives with its kind and its
// reference rather than with a bare name.
func catalogPrebuiltPlan(t *testing.T, lc *localcfg.Config) buildPlan {
	t.Helper()
	p := catalogBuildPlan(t, lc, []string{"prebuilt"}, "prebuilt")
	p.What = catalogBuildBanner([]config.Entry{
		{Name: "prebuilt", Source: config.Source{Kind: config.SourceImage, Image: "docker.io/library/node:22"}},
	}, lc.Build.MachineType, p.Account, p.Registry)
	return p
}

// planDigest is the digest the record of p must carry: the sha256 of the
// document's own bytes, computed here rather than by the code under test
// (gateDigest is the oracle internal/managed's own audit tests use).
func planDigest(t *testing.T, p buildPlan) string {
	t.Helper()
	doc, err := p.bytes()
	if err != nil {
		t.Fatal(err)
	}
	return gateDigest(doc)
}

// unreadStdin is the person's own stdin in the worlds where nothing may read
// it: the test's own assertion fails when a question was asked, because the only
// reader of a command's stdin is the confirmation.
type unreadStdin struct{ read bool }

func (r *unreadStdin) Read([]byte) (int, error) { r.read = true; return 0, io.EOF }

// assertNotAsked is what every managed world below asserts about what the
// person read: the sentence the typed prompt prints is nowhere, the gate's own
// line is where the prompt would have been, and the plan the verdict is about is
// the one printed. It answers the day's records, which each test goes on to say
// about.
func assertNotAsked(t *testing.T, errOut string, want string) {
	t.Helper()
	if strings.Contains(errOut, "Type "+initProjectName+" to submit the build: ") {
		t.Errorf("a managed project's own terminal was asked to type the project's name:\n%s", errOut)
	}
	if strings.Contains(errOut, initflow.GateProceeded()) {
		t.Errorf("a step that needs no answer read the sentence of a confirmation:\n%s", errOut)
	}
	if !strings.Contains(errOut, want) {
		t.Errorf("the plan the verdict is about is not what was printed:\n%s", errOut)
	}
}

// oneRecord is the day's single record, which every admitted build below leaves:
// a command that judged a document and never called gate.recorded leaves none.
func oneRecord(t *testing.T, w *buildWorld, verdict managedmode.AuditVerdict) managedmode.AuditRecord {
	t.Helper()
	got := w.audits(t)
	if len(got) != 1 {
		t.Fatalf("the day holds %d records, want exactly one (%+v)", len(got), got)
	}
	if got[0].Verdict != verdict {
		t.Errorf("the record's verdict is %q, want %q", got[0].Verdict, verdict)
	}
	return got[0]
}

// catalogBuildGate opens the gate over a world the way the door does, for the
// tests that judge an entry directly: the refusal paths are about what a rule
// does with a document, and driving them through the command would need a
// catalog the fixture cannot declare.
func catalogBuildGate(t *testing.T, w *buildWorld, lc *localcfg.Config) *buildManaged {
	t.Helper()
	_, db, err := budgetDBFor(t.Context(), lc)
	if err != nil {
		t.Fatal(err)
	}
	gate, err := readManagedGate(t.Context(), managedGateEnv{lc: lc, s: w.s, crm: w.crm, db: db}, buildGateFacts())
	if err != nil || !gate.managed {
		t.Fatalf("both marks are in place and the gate did not open: %v (managed %v)", err, gate.managed)
	}
	return &buildManaged{lc: lc, gate: &gate, db: db}
}

// catalogBuildCredential gives the fixture the project's own Bitbucket
// credential. The copy of a repository-sourced entry reads it before it opens
// the provider (catalogProviderEnv, #1871), so a world whose entries are all
// inline -- which needs no provider at all -- is the only one that can leave
// it out, and a fake that is not told about the secret fails the read.
func catalogBuildCredential(t *testing.T, f *cloudFixture) {
	t.Helper()
	f.sm.AllowAccess()
	putSecretID(t, f.sm, mustSlug(gitprov.KindBitbucket, "acme/app"), config.BitbucketSecret, []byte(catalogTokenPlaceholder))
}

// stubCatalogProviderHook is stubCatalogProvider with a hook that runs the first
// time the copy's provider is opened: for the one property that needs the
// project changed WHILE the command runs — D1013's kill switch is re-read
// before each build rather than once per command. The copy is opened once per
// entry, between that entry's admission and its submission, so a hook here
// changes the marks between two builds and nowhere inside one.
func stubCatalogProviderHook(t *testing.T, files map[string]string, hook func()) {
	t.Helper()
	p := &fake.Provider{Repo: "acme/app", State: fake.State{Files: files}}
	var once sync.Once
	was := openCatalogProvider
	openCatalogProvider = func([]string, func(string)) (string, gitprov.Opener, error) {
		return "", func(context.Context, string, string) (gitprov.Provider, []string, error) {
			once.Do(hook)
			return p, nil, nil
		}, nil
	}
	t.Cleanup(func() { openCatalogProvider = was })
}

// The red step of this task. A person at their own real terminal, in a managed
// project, runs `fugaro image build <entry>`: nothing is typed, the sentence the
// typed prompt prints is not printed, the verdict's own line is, one build is
// submitted and the project's audit holds one admission of the document the
// person read — the document that carries the entry and the kill switch this
// build was judged under.
//
// It failed before this task for the reason the task exists: every arm of this
// command asked for the project's name typed at a terminal (confirmBuild), and
// in a managed project that is the one thing the ruling says never happens.
//
// The mutations this catches are the tempting ones: a confirm that ignores the
// gate (the prompt returns, the reader is reached, the first assertion fails), a
// recorded that is never called (no record), and a plan whose digest is computed
// over anything but the document the person was shown.
func TestImageBuildManagedCatalogAsksNothingAtTheTerminal(t *testing.T) {
	fb, gcs, f := catalogBuildCheckout(t, bitbucketYAML, catalogBuildThreeYAML)
	w := managedBuildWorld(t, f, managedBuildMarker(1))
	stubCatalogProvider(t, map[string]string{".fugaro/base.Dockerfile": catalogBuildFetched})
	noAgentSession(t)
	fakeTerminal(t)
	lc := fixtureConfig(t)
	stdin := &unreadStdin{}

	out, errOut, err := executeStdinReader(t, stdin, "image", "build", "alpha", "--base", "b:1")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if stdin.read {
		t.Errorf("a managed project's own terminal was read, so a question was asked:\n%s", errOut)
	}
	if buildPosts(fb) != 1 {
		t.Fatalf("the managed project's entry build was submitted %d times, want one\n%s%s", buildPosts(fb), out, errOut)
	}
	plan := catalogBuildPlan(t, lc, []string{"alpha"}, "alpha")
	assertNotAsked(t, errOut, plan.What)
	rec := oneRecord(t, w, managedmode.AuditAdmitted)
	if want := planDigest(t, plan); rec.PlanDigest != want {
		t.Errorf("the record's plan_digest is %q, want the sha256 of the document the person was shown (%q)", rec.PlanDigest, want)
	}
	if rec.Command != "fugaro image build" || rec.Project != initProjectName || rec.GCPProject != initProject {
		t.Errorf("the record names %q on %q/%q, want this command's own invocation of this project",
			rec.Command, rec.Project, rec.GCPProject)
	}
	if rec.AgentMarker != "" {
		t.Errorf("the record says the session carried the marker %q, and the person at this terminal read the gate's line", rec.AgentMarker)
	}
	rules := strings.Join(rec.Rules, "; ")
	for _, rule := range []string{
		"the build is an entry of this project's effective catalog (alpha)",
		"the entry is written in this project's own state (alpha names no source repository)",
		"the build identity is this project's own",
		"the project's kill switch is off",
		"the build is this checkout's own repository (acme/app)",
		"the base image is not another project's pull-through reference (b:1)",
		"the build pushes into this installation's own registry",
	} {
		if !strings.Contains(rules, rule) {
			t.Errorf("the admitted record does not carry the rule %q: %s", rule, rules)
		}
	}
	if strings.Contains(rules, "bound") {
		t.Errorf("the admitted record still states a bound on the builds one invocation may start, which the lease replaced (T4, D1543): %s", rules)
	}
	// The copy is the definition the submitted build pins: what the request
	// carries is the sha256 of the object in the bucket, so the two are one
	// value read from the bucket this command wrote, not two figures a test
	// spells out.
	copied, gen := catalogCopy(t, gcs, "alpha")
	if gen <= 0 || copied == "" {
		t.Fatalf("the entry's copy in the runs bucket is %q (generation %d), and the build behind the confirmation reads it", copied, gen)
	}
	if tag := catalogBuildSubs(t, fb)["_CATALOG_TAG"]; tag != sha256Hex([]byte(copied)) {
		t.Errorf("the build's _CATALOG_TAG is %v, and the copy the build it submitted reads hashes to %s", tag, sha256Hex([]byte(copied)))
	}
	// The account the run kept ends the way the command did (G3): this run
	// exits zero, so its last line is the reporter's own "Done" and the entry it
	// built is the step it ticked.
	if lines := reportLines(out); !strings.HasPrefix(lines[len(lines)-1], "Done in ") {
		t.Errorf("the run's account ends %q, want the reporter's done line:\n%s", lines[len(lines)-1], out)
	}
	if !strings.Contains(out, markDone+" alpha ") {
		t.Errorf("the entry this run built is not a ticked step:\n%s", out)
	}
}

// The gate re-reads the marks immediately before the write it is about to make
// (D1024), and this is what that second read is FOR: a project whose owner
// unflags it between the door's own read and the build's admission is not a
// managed project any more, so the gate has no verdict to give.
//
// What happens to the build in that window is T4's own answer, and it is the
// one thing about this case that changed: the typed question used to come back
// where the verdict failed to, and now there is no question to come back — the
// build is submitted under the lease this command takes either way. What the
// second read still decides is the RECORD: a session the gate does not stand in
// for leaves none, because the gate's document is a managed project's record of
// itself and this project is not managed at the moment of the write.
//
// The window is made reachable rather than assumed. The one read between the
// door's own look at the marks and the gate's second one is the project's kill
// switch, so the fake holds that request in flight (HoldNext) while the owner
// takes the label away and then lets it go: the gate's admission is decided on
// marks that changed inside the window, which is the case the second read exists
// for and the case no other world in this file builds — they all leave the marks
// as the door found them.
//
// The mutation this catches is the gate answering for a project that is no
// longer managed (returning the door's verdict at the fallback): the record it
// would write is a managed project's, filed against a project that is not one.
func TestImageBuildManagedRevokedMidCommandRecordsNothing(t *testing.T) {
	_, _, f := catalogBuildCheckout(t, bitbucketYAML, catalogBuildThreeYAML)
	w := managedBuildWorld(t, f, managedBuildMarker(1))
	noAgentSession(t)
	lc := fixtureConfig(t)
	plan := catalogBuildPlan(t, lc, []string{"alpha"}, "alpha")

	// The world the door read, so the revocation below is the only one between
	// the two reads.
	labelled(w.crmFake, initProject)
	m := catalogBuildGate(t, w, lc)
	stamped, release := w.db.HoldNext(budget.PathKillGlobal)

	cmd := gateCmd()
	out := &strings.Builder{}
	cmd.SetOut(out)
	cmd.SetErr(out)
	cmd.SetIn(&unreadStdin{})
	done := make(chan error, 1)
	go func() {
		done <- m.admitEntry(t.Context(), cmd, initflow.Conditions{Terminal: true},
			directRulesCatalog("alpha"), config.Entry{Name: "alpha", Source: config.Source{Kind: config.SourceInline}},
			plan)
	}()
	select {
	case <-stamped:
	case <-time.After(10 * time.Second):
		t.Fatal("the admission never read the project's kill switch, so the door was never reached")
	}
	w.crmFake.SetLabels(initProject, map[string]string{managed.ProjectLabelKey: "no"})
	release()
	err := <-done

	if err != nil {
		t.Fatalf("the admission refused a build it has no verdict about, and the lease is what bounds it now: %v", err)
	}
	if strings.Contains(out.String(), "Type "+initProjectName+" to submit the build: ") {
		t.Errorf("a project whose marks were taken away mid-command was asked for the project's name:\n%s", out)
	}
	if strings.Contains(out.String(), initflow.GateProceeded()) {
		t.Errorf("the gate printed its own sentence for a project it found is not managed any more:\n%s", out)
	}
	if got := w.audits(t); len(got) != 0 {
		t.Errorf("a session the gate does not stand in for left %d records (%+v)", len(got), got)
	}
}

// catalogBuildKillsSwitchYAML is the catalog the mid-run test builds a whole
// catalog of, and its order is the point: the repository-sourced entry comes
// FIRST, so the provider its copy is read with is opened before the second
// entry is judged. The copy is opened once per entry, between that entry's
// admission and its submission, so a hook there changes the marks between two
// builds and nowhere inside one.
const catalogBuildKillsSwitchYAML = `image_catalog:
  entries:
    - name: base
      tags: [node]
      source: { kind: dockerfile, repo: acme/app, path: .fugaro/base.Dockerfile }
    - name: tools
      tags: [node]
      source: { kind: inline, inline: "FROM example.invalid/base\nRUN true\n" }
`

// The same property with the value an operator actually changes: the project's
// kill switch is read before EACH build, so a switch turned on after the first
// build stops the second. A command that read the switch once for the whole
// invocation would submit both entries and fail this assertion of one.
//
// The switch read is the checkout's own repository's, one of the two a catalog
// build is stopped by: the row is stated over the project (D3818), so the
// repository is the plan's own (Slug) rather than an argument to the admission.
//
// It is also the one world in this file where a refusal stops a catalog run
// that has already built something, which is where the account and the exit
// code have to agree (G3): the account opened at the first entry, so its
// closing line is this run's verdict and the refused entry is the step it
// failed on — never a "Done" over a run the switch cut in half.
func TestImageBuildManagedReadsTheKillSwitchBeforeEachBuild(t *testing.T) {
	fb, _, f := catalogBuildCheckout(t, bitbucketYAML, catalogBuildKillsSwitchYAML)
	w := managedBuildWorld(t, f, managedBuildMarker(3))
	catalogBuildCredential(t, f)
	stubCatalogProviderHook(t, map[string]string{".fugaro/base.Dockerfile": catalogBuildFetched}, func() {
		w.db.Set(budget.PathKillRepo(mustSlug("bitbucket", "acme/app")), map[string]any{"on": true, "reason": "the project is being stopped"})
	})
	noAgentSession(t)
	fakeTerminal(t)

	out, errOut, err := executeStdinReader(t, &unreadStdin{}, "image", "build", "--base", "b:1")
	if err == nil {
		t.Fatalf("the run went on after the project's kill switch was turned on mid-run\n%s%s", out, errOut)
	}
	if !strings.Contains(err.Error(), "kill switch is on") || !strings.Contains(err.Error(), "budget resume") {
		t.Errorf("the refusal does not say which switch stopped it and how the owner lifts it:\n%v", err)
	}
	if buildPosts(fb) != 1 {
		t.Fatalf("submitted %d builds, want the first alone: the switch is re-read before each one\n%s%s", buildPosts(fb), out, errOut)
	}
	got := w.audits(t)
	if len(got) != 2 {
		t.Fatalf("the day holds %d records, want the admission and the refusal (%+v)", len(got), got)
	}
	for _, r := range got {
		if r.Verdict == managedmode.AuditRefused && !strings.Contains(strings.Join(r.Rules, "; "), "kill switch is on") {
			t.Errorf("the refused record's rules do not name the switch that refused it: %v", r.Rules)
		}
	}
	// The account this run kept ends the way the command did (G3): the refusal
	// stops a run whose first entry was built, so the account is open and its
	// closing line is the run's verdict. A command that exits non-zero may not
	// end on a "Done" — the entry the switch refused is the step it failed on.
	if lines := reportLines(out); !strings.HasPrefix(lines[len(lines)-1], "Failed in ") {
		t.Errorf("the run's account ends %q, want the reporter's failed line:\n%s", lines[len(lines)-1], out)
	}
	if !strings.Contains(out, markFailed+" tools") {
		t.Errorf("the entry the switch refused is not the failed step:\n%s", out)
	}
}

// A switch that cannot be read is one this program honours rather than one it
// ignores (D1013): the build does not run, the refusal names the read that
// failed and the command that shows the owner the switch, and the refusal is
// recorded (D1025).
//
// The denial is made after the gate's own read, because `DenyRead` answers for
// the node and every node above it — the ownership question D1017 asks reads
// the database's root — and this test is about the read a BUILD makes. The
// world is the direct one for the same reason: the command opens its door
// before any build, so a world whose switch cannot be read at all is a world
// whose door never opened.
func TestImageBuildManagedUnreadableKillSwitchStops(t *testing.T) {
	fb, _, f := catalogBuildCheckout(t, bitbucketYAML, catalogBuildThreeYAML)
	w := managedBuildWorld(t, f, managedBuildMarker(3))
	noAgentSession(t)
	lc := fixtureConfig(t)
	m := catalogBuildGate(t, w, lc)
	w.db.DenyRead(budget.PathKillGlobal)
	plan := catalogBuildPlan(t, lc, []string{"alpha"}, "alpha")
	cmd := gateCmd()
	cmd.SetIn(&unreadStdin{})

	err := m.admitEntry(t.Context(), cmd, initflow.Conditions{Terminal: true}, directRulesCatalog("alpha"),
		config.Entry{Name: "alpha", Source: config.Source{Kind: config.SourceInline}}, plan)
	if err == nil {
		t.Fatal("a build was judged with the kill switch unreadable")
	}
	if !strings.Contains(err.Error(), "kill switch could not be read") || !strings.Contains(err.Error(), "budget show") {
		t.Errorf("the refusal does not say which read failed and how the owner checks it:\n%v", err)
	}
	if buildPosts(fb) != 0 {
		t.Errorf("submitted %d builds with the kill switch unreadable", buildPosts(fb))
	}
	rec := oneRecord(t, w, managedmode.AuditRefused)
	if !strings.Contains(strings.Join(rec.Rules, "; "), "kill switch") {
		t.Errorf("the refused record's rules are %q, and the switch that refused is not among them", rec.Rules)
	}
}

// directRulesCatalog is the catalog the direct-admission tests state their
// rules over: the entry they judge is in it, so the rule that fires is the one
// each test is about — the catalog's own, the switch, the repository — and not
// another rule's.
func directRulesCatalog(name string) *config.Catalog {
	return &config.Catalog{Entries: []config.Entry{{Name: name, Source: config.Source{Kind: config.SourceInline}}}}
}

// TestImageBuildManagedRows is the gate's row read back as a verdict table
// (D3818). Each row is one clause of the row this command is admitted under —
// the entry exists in the effective catalog, the build identity is the
// project's own, neither switch that stops a build is on, and the restatements
// the command's own guards leave in the record — and each row pins the verdict
// it reaches: the plan is admitted, or refused naming the clause that refused
// it. A refused row is never turned into a prompt (the reader is never reached)
// and submits nothing.
//
// Why a table rather than one test per clause. D3818 rewrites the row's words
// from "the build account is the project's own for that entry's source
// repository" to "the build identity is the project's" and admits no session it
// did not admit before; the table is what says so, clause by clause, so a later
// edit that turned the rewording into a widening fails here rather than in a
// record an owner reads months later. Both switches a build is stopped by are
// rows for the same reason: the repository's is the plan's own now that the
// admission takes no slug, and a row is what keeps that read in force.
func TestImageBuildManagedRows(t *testing.T) {
	for _, tc := range []struct {
		name  string
		entry config.Entry
		tweak func(p *buildPlan, host string)
		kill  string
		admit bool
		rule  string
	}{
		{
			name:  "an entry of the effective catalog, built as the project's own identity",
			entry: config.Entry{Name: "tools", Source: config.Source{Kind: config.SourceInline}},
			admit: true,
			rule:  "the build is an entry of this project's effective catalog (tools)",
		},
		{
			name:  "an entry the catalog does not hold",
			entry: config.Entry{Name: "ghost", Source: config.Source{Kind: config.SourceInline}},
			rule:  "the build is an entry of this project's effective catalog (ghost is not)",
		},
		{
			name: "an entry whose Dockerfile is another repository's",
			entry: config.Entry{Name: "other", Source: config.Source{
				Kind: config.SourceDockerfile, Repo: "acme/other", Path: ".fugaro/other.Dockerfile",
			}},
			rule: "the entry's source repository is this checkout's own",
		},
		{
			name:  "a build identity belonging to another project",
			entry: config.Entry{Name: "tools", Source: config.Source{Kind: config.SourceInline}},
			tweak: func(p *buildPlan, _ string) { p.Account = "builder@another-project.iam.gserviceaccount.com" },
			rule:  "the build identity is this project's own",
		},
		{
			name:  "the project's kill switch on",
			entry: config.Entry{Name: "tools", Source: config.Source{Kind: config.SourceInline}},
			kill:  budget.PathKillGlobal,
			rule:  "the global kill switch is on",
		},
		{
			name:  "the checkout's repository kill switch on",
			entry: config.Entry{Name: "tools", Source: config.Source{Kind: config.SourceInline}},
			kill:  budget.PathKillRepo(mustSlug("bitbucket", "acme/app")),
			rule:  "the repo kill switch is on",
		},
		{
			name:  "a base that is another project's pull-through reference",
			entry: config.Entry{Name: "tools", Source: config.Source{Kind: config.SourceInline}},
			tweak: func(p *buildPlan, host string) {
				p.Base = host + "/" + infra.GhcrRegistry + "/evil/fugaro-base:1@sha256:" + strings.Repeat("a", 64)
			},
			rule: "the base image is not another project's pull-through reference",
		},
		{
			name:  "a registry that is not this installation's own",
			entry: config.Entry{Name: "tools", Source: config.Source{Kind: config.SourceInline}},
			tweak: func(p *buildPlan, _ string) { p.Registry = "evil.example/tools" },
			rule:  "the build pushes into this installation's own registry",
		},
		{
			name:  "a prebuilt entry, judged for what its run is",
			entry: config.Entry{Name: "prebuilt", Source: config.Source{Kind: config.SourceImage, Image: "docker.io/library/node:22"}},
			admit: true,
			rule:  "the entry is written in this project's own state (prebuilt names no source repository)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fb, _, f := catalogBuildCheckout(t, bitbucketYAML, catalogBuildYAML)
			w := managedBuildWorld(t, f, managedBuildMarker(1))
			noAgentSession(t)
			lc := fixtureConfig(t)
			m := catalogBuildGate(t, w, lc)
			// The catalog the command reads: the fixture states its own, so
			// the entry rule answers with it and no cloud is asked (D1140).
			cat := lc.ImageCatalogEffective(nil)
			if cat == nil {
				t.Fatal("the fixture's own catalog is not in its config")
			}
			host, _ := buildHostAndAccount(t, lc)
			plan := catalogBuildPlan(t, lc, []string{tc.entry.Name}, tc.entry.Name)
			if tc.tweak != nil {
				tc.tweak(&plan, host)
			}
			if tc.kill != "" {
				w.db.Set(tc.kill, map[string]any{"on": true, "reason": "the project is being stopped"})
			}
			cmd := gateCmd()
			stdin := &unreadStdin{}
			cmd.SetIn(stdin)

			err := m.admitEntry(t.Context(), cmd, initflow.Conditions{Terminal: true}, cat, tc.entry, plan)
			if tc.admit {
				if err != nil {
					t.Fatalf("a row the gate admits was refused: %v", err)
				}
			} else if err == nil {
				t.Fatal("a row the gate refuses was admitted")
			} else if !strings.Contains(err.Error(), tc.rule) {
				t.Errorf("the refusal does not name the rule that fired: %v", err)
			}
			if stdin.read {
				t.Errorf("a plan the gate judged was asked about instead of judged: %v", err)
			}
			// The record is the build's, written after the submission that is
			// the write (recorded): this call stands in for it, and after a
			// refusal it is the no-op the one-record assertion below pins.
			if err := m.recorded(t.Context()); err != nil {
				t.Fatal(err)
			}
			verdict := managedmode.AuditRefused
			if tc.admit {
				verdict = managedmode.AuditAdmitted
			}
			rec := oneRecord(t, w, verdict)
			if !strings.Contains(strings.Join(rec.Rules, "; "), tc.rule) {
				t.Errorf("the record does not carry the rule %q: %v", tc.rule, rec.Rules)
			}
			if buildPosts(fb) != 0 {
				t.Errorf("a judged plan reached Cloud Build %d times; the build is the caller's, after the verdict", buildPosts(fb))
			}
		})
	}
}

// The repository rule is the command's own guard restated, and it is stated
// over canonical forms for the same reason that guard is (task.CanonicalRepo):
// `--repo ACME/App` and `--repo acme/app.git` are the checkout's origin, so a
// rule comparing the raw strings would refuse a build the command accepted a
// moment earlier. The mutation this catches is the raw comparison, which is
// invisible to every other test here — they all spell the two the same way.
func TestImageBuildManagedAcceptsACanonicalRepoSpelling(t *testing.T) {
	for _, repo := range []string{"ACME/App", "acme/app.git", "acme/APP.git"} {
		t.Run(repo, func(t *testing.T) {
			_, _, f := catalogBuildCheckout(t, bitbucketYAML, catalogBuildThreeYAML)
			w := managedBuildWorld(t, f, managedBuildMarker(1))
			noAgentSession(t)
			lc := fixtureConfig(t)
			m := catalogBuildGate(t, w, lc)
			// The catalog the command reads: the fixture states its own, so
			// the keep rule answers with it and no cloud is asked (D1140).
			cat := lc.ImageCatalogEffective(nil)
			if cat == nil {
				t.Fatal("the fixture's own catalog is not in its config")
			}
			plan := catalogBuildPlan(t, lc, []string{"alpha"}, "alpha")
			plan.Repo = repo
			cmd := gateCmd()
			cmd.SetIn(&unreadStdin{})

			err := m.admitEntry(t.Context(), cmd, initflow.Conditions{Terminal: true},
				cat, config.Entry{Name: "alpha", Source: config.Source{Kind: config.SourceInline}}, plan)
			if err != nil {
				t.Fatalf("--repo %s is this checkout's origin and was refused: %v", repo, err)
			}
			// The record is the build's, written after the submission that is
			// the write (recorded): this call stands in for it.
			if err := m.recorded(t.Context()); err != nil {
				t.Fatal(err)
			}
			oneRecord(t, w, managedmode.AuditAdmitted)
		})
	}
}

// The same rule through the command, which is where the finding lived: the
// command's own guard compares canonical forms, so `--repo ACME/App` is this
// checkout's origin and the build is submitted — and a rule stated over the raw
// strings refused it a moment later, on a managed project only. The person at
// that terminal read a refusal for a command that had prompted and worked
// before, which is the false refusal this pins.
func TestImageBuildManagedAcceptsACanonicalRepoSpellingAtTheCommand(t *testing.T) {
	fb, _, f := catalogBuildCheckout(t, bitbucketYAML, catalogBuildThreeYAML)
	w := managedBuildWorld(t, f, managedBuildMarker(1))
	noAgentSession(t)
	fakeTerminal(t)
	lc := fixtureConfig(t)
	stdin := &unreadStdin{}

	out, errOut, err := executeStdinReader(t, stdin, "image", "build", "alpha", "--repo", "ACME/App", "--base", "b:1")
	if err != nil {
		t.Fatalf("--repo ACME/App is this checkout's origin: %v\n%s%s", err, out, errOut)
	}
	assertNotAsked(t, errOut, catalogBuildPlan(t, lc, []string{"alpha"}, "alpha").What)
	if stdin.read {
		t.Error("a managed project's own terminal was asked to type the project's name")
	}
	if buildPosts(fb) != 1 {
		t.Errorf("submitted %d builds, want the one that was admitted", buildPosts(fb))
	}
	oneRecord(t, w, managedmode.AuditAdmitted)
}

// A coding agent's session on the same managed project builds its catalog entry
// THROUGH the gate: the entry is judged by the row's own rules, admitted, and
// written as the project's record, and the session reads AgentProceeded — the
// sentence this design carries for a step of a managed project whose plan the
// gate admitted (managed-agent-converge §3.1, D55). What bounds the build beside
// the verdict is the same lease a person's build takes, and the one fence the
// policy puts around an agent is raising a cap (D1542), which a build cannot do
// — so an agent's session is bounded by a cap its owner set and it cannot lift.
//
// Why it is judged at all, given that no prompt stands here any more. The gate's
// verdict is what replaces a confirmation in BOTH sessions a confirmation used to
// decide, and this command HAS a document for a catalog entry (§6 of
// docs/repo-image-removal/spec.md, D1206): leaving the agent's session out of the
// judgement would leave the build that this row is about outside the record the
// owner has in place of every prompt (D1025). The mutation this catches is the
// door closing for a marker — the build goes out with no verdict reached and
// nothing recorded, which is what this test failed on before the fix — and the
// person's own sentence printed to a session that is not a person.
func TestImageBuildManagedAnAgentSessionIsAdmittedAndRecorded(t *testing.T) {
	fb, _, f := catalogBuildCheckout(t, bitbucketYAML, catalogBuildThreeYAML)
	w := managedBuildWorld(t, f, managedBuildMarker(1))
	fakeTerminal(t)
	t.Setenv(agentMarkers[0], "1")
	stdin := &unreadStdin{}

	out, errOut, err := executeStdinReader(t, stdin, "image", "build", "alpha", "--base", "b:1")
	if err != nil {
		t.Fatalf("a coding agent's session was refused a build the gate admits: %v\n%s%s", err, out, errOut)
	}
	if buildPosts(fb) != 1 {
		t.Errorf("the agent's build was submitted %d times, want the one its lease paid for", buildPosts(fb))
	}
	if stdin.read {
		t.Error("a coding agent's session was asked a question it can never answer")
	}
	if strings.Contains(errOut, initflow.AgentRefusal(agentMarkers[0])) {
		t.Errorf("the session read the refused-step sentence for a build the gate admits:\n%s", errOut)
	}
	if !strings.Contains(errOut, initflow.AgentProceeded(agentMarkers[0])) {
		t.Errorf("the session did not read that the gate's verdict is what admits it:\n%s", errOut)
	}
	if strings.Contains(errOut, initflow.GateProceeded()) {
		t.Errorf("a coding agent's session read the sentence that belongs to the owner's own terminal:\n%s", errOut)
	}
	rec := oneRecord(t, w, managedmode.AuditAdmitted)
	if rec.AgentMarker != agentMarkers[0] {
		t.Errorf("the record says the session carried the marker %q, want %q: a managed project's audit has to name the session its build was admitted for", rec.AgentMarker, agentMarkers[0])
	}
}

// The other half of the agent's branch: a session the verdict did not come for
// is refused. The window is the one the second read exists for — the owner took
// the project's managed label away between the door's read and this build's
// admission (D1024) — and it is the same window
// TestImageBuildManagedRevokedMidCommandRecordsNothing drives for the owner's
// terminal, judged here for a marker instead.
//
// Why the two sessions get two answers in that window. The owner at their
// terminal reads no sentence and is refused nothing: there is no prompt left to
// put, and the lease is what bounds the build. A coding agent's session has
// nothing of its own to proceed on — the gate's verdict IS what replaces the
// confirmation it cannot give (D55), so a build no verdict covers is a build it
// is refused — and that is the answer refreshBuilds' announceBuild gives its own
// per-build admission, and the answer this arm gave before T4. What neither
// session gets is a prompt: a refusal is not one.
func TestImageBuildManagedAnAgentSessionIsRefusedAVerdictThatDoesNotCome(t *testing.T) {
	_, _, f := catalogBuildCheckout(t, bitbucketYAML, catalogBuildThreeYAML)
	w := managedBuildWorld(t, f, managedBuildMarker(1))
	noAgentSession(t)
	lc := fixtureConfig(t)

	// The world the door read, so the revocation below is the only one between
	// the two reads.
	labelled(w.crmFake, initProject)
	m := catalogBuildGate(t, w, lc)
	stamped, release := w.db.HoldNext(budget.PathKillGlobal)

	cmd := gateCmd()
	out := &strings.Builder{}
	cmd.SetOut(out)
	cmd.SetErr(out)
	cmd.SetIn(&unreadStdin{})
	plan := catalogBuildPlan(t, lc, []string{"alpha"}, "alpha")
	done := make(chan error, 1)
	go func() {
		done <- m.admitEntry(t.Context(), cmd, initflow.Conditions{Terminal: true, Agent: agentMarkers[0]},
			directRulesCatalog("alpha"), config.Entry{Name: "alpha", Source: config.Source{Kind: config.SourceInline}},
			plan)
	}()
	select {
	case <-stamped:
	case <-time.After(10 * time.Second):
		t.Fatal("the admission never read the project's kill switch, so the door was never reached")
	}
	w.crmFake.SetLabels(initProject, map[string]string{managed.ProjectLabelKey: "no"})
	release()
	err := <-done

	var refused *initflow.AgentError
	if !errors.As(err, &refused) {
		t.Fatalf("a coding agent's session with no verdict to proceed on was not refused with the marker's own answer: %v", err)
	}
	if refused.Marker != agentMarkers[0] {
		t.Errorf("the refusal names the marker %q, want %q", refused.Marker, agentMarkers[0])
	}
	if s := out.String(); strings.Contains(s, initflow.AgentProceeded(agentMarkers[0])) || strings.Contains(s, initflow.GateProceeded()) {
		t.Errorf("a build no verdict covered read a sentence that claims one:\n%s", s)
	}
	if got := w.audits(t); len(got) != 0 {
		t.Errorf("a session the gate does not stand in for left %d records (%+v)", len(got), got)
	}
}

// A project whose marks do not say managed is refused the build itself
// (D2217): the fence stands in front of the command, so the submission never
// reaches the lease below it and nothing is recorded either way. It is the arm
// this file's gate tests are not: there the marks admit the build and the
// question is what the gate does with it, and here there is no gate to have a
// verdict, because the command was stopped before its clients existed.
//
// A coding agent's session is refused with the same sentence, and that is the
// point of running both: the fence is what an unmanaged project meets, and the
// session's own door (D1542's cap, the agent's refusals) is never reached, so
// there is no arm in which an unmanaged project builds quietly for an agent.
func TestImageBuildUnmanagedIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name    string
		session bool
	}{
		{"a person's run", false},
		{"a coding agent's session", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fb, _, f := catalogBuildCheckout(t, bitbucketYAML, catalogBuildThreeYAML)
			w := unmanagedBuildWorld(t, f)
			stubCatalogProvider(t, map[string]string{".fugaro/base.Dockerfile": catalogBuildFetched})
			fakeTerminal(t)
			if tc.session {
				t.Setenv(agentMarkers[0], "1")
			}
			stdin := &unreadStdin{}

			out, errOut, err := executeStdinReader(t, stdin, "image", "build", "alpha", "--base", "b:1")
			if err == nil {
				t.Fatalf("a project that is not managed submitted a build:\n%s%s", out, errOut)
			}
			said := out + errOut + err.Error()
			for _, want := range []string{initProject, "is not managed", "`" + managedFlagCommand() + "`, run by its owner at their own terminal"} {
				if !strings.Contains(said, want) {
					t.Errorf("the refusal does not say %q:\n%s", want, said)
				}
			}
			if stdin.read {
				t.Error("the refusal read the caller's own stdin, so a question was asked")
			}
			if buildPosts(fb) != 0 {
				t.Errorf("submitted %d builds on a project that is not managed", buildPosts(fb))
			}
			if got := w.audits(t); len(got) != 0 {
				t.Errorf("a project that is not managed left %d records (%+v)", len(got), got)
			}
		})
	}
}

// A mark that cannot be read is neither a permission nor a refusal: the door
// answers "the gate did not admit this", no record is written, and the build
// goes out under its own lease — the same answer as an unmanaged project's,
// because "the gate did not admit this" is one state and not two.
//
// The marks are all in place; what fails is the endpoint they are read through.
func TestImageBuildManagedAnswersAMarkItCannotRead(t *testing.T) {
	fb, _, f := catalogBuildCheckout(t, bitbucketYAML, catalogBuildThreeYAML)
	w := managedBuildWorld(t, f, managedBuildMarker(1))
	stubCatalogProvider(t, map[string]string{".fugaro/base.Dockerfile": catalogBuildFetched})
	rewriteConfig(t, "storage: "+w.gcs.URL+"/storage/v1/", "storage: "+deadEndpoint(t)+"/storage/v1/")
	noAgentSession(t)
	fakeTerminal(t)

	out, errOut, err := executeStdin(t, initProjectName+"\n", "image", "build", "alpha", "--base", "b:1")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if strings.Contains(errOut, "Type "+initProjectName+" to submit the build: ") {
		t.Errorf("a mark that could not be read was answered with a question:\n%s", errOut)
	}
	if buildPosts(fb) != 1 {
		t.Errorf("the build was submitted %d times, want the one its lease paid for", buildPosts(fb))
	}
	if got := w.audits(t); len(got) != 0 {
		t.Errorf("a gate the read never opened left %d records (%+v)", len(got), got)
	}
}

// TestPrebuiltEntrySmokedIsJudgedByTheGate: a prebuilt entry's smoke-only run
// is a billable Cloud Build like any other, so D1013's row judges it — the
// kill switch, the entry and the account the run is submitted as are the same
// facts they are for a build (the count bound went with the lease, T4, D1543).
// The two rules that are about a build's own inputs, the base image and the
// registry the build pushes into, are left out rather than reported as passed:
// a smoke reads no base and pushes nothing, and a record saying the verdict was
// reached on them would name values this run does not carry.
//
// The plan document is the invocation's own — the machine type and the base the
// operator passed are the command's inputs for the entries it was given — so its
// digest is the document this admission was made about.
func TestPrebuiltEntrySmokedIsJudgedByTheGate(t *testing.T) {
	fb, _, f := catalogBuildCheckout(t, bitbucketYAML, catalogBuildYAML)
	w := managedBuildWorld(t, f, managedBuildMarker(1))
	noAgentSession(t)
	fakeTerminal(t)
	lc := fixtureConfig(t)

	out, errOut, err := executeStdinReader(t, &unreadStdin{}, "image", "build", "prebuilt", "--base", "b:1")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if buildPosts(fb) != 1 {
		t.Fatalf("the prebuilt entry's run was submitted %d times, want one\n%s%s", buildPosts(fb), out, errOut)
	}
	rec := oneRecord(t, w, managedmode.AuditAdmitted)
	if plan := catalogPrebuiltPlan(t, lc); rec.PlanDigest != planDigest(t, plan) {
		t.Errorf("the record's plan_digest is %q, want the sha256 of the document this admission was made about (%q)", rec.PlanDigest, planDigest(t, plan))
	}
	rules := strings.Join(rec.Rules, "; ")
	for _, rule := range []string{
		"the build is an entry of this project's effective catalog (prebuilt)",
		"the entry is written in this project's own state (prebuilt names no source repository)",
		"the build identity is this project's own",
		"the project's kill switch is off",
		"the build is this checkout's own repository (acme/app)",
	} {
		if !strings.Contains(rules, rule) {
			t.Errorf("the admitted record does not carry the rule %q: %s", rule, rules)
		}
	}
	for _, rule := range []string{"pull-through reference", "pushes into this installation's own registry"} {
		if strings.Contains(rules, rule) {
			t.Errorf("the smoke's record carries %q, which is about a build's own inputs and not this run's: %s", rule, rules)
		}
	}
}

// TestImageBuildRefusesUnmanaged is T7c's own case for this file, and it is the
// arm T7a's TestImageBuildUnmanagedIsRefused is not: that one builds a CATALOG
// entry (a positional name), and this one builds the checkout's own derived
// image (`--workflow`), which is a different function of the command
// (runImageBuildCloud). Both reach the fence at the same seam — a derived build
// opens its installation through openBuildCloud, which is openCloud for the
// command's own selection and openCloudFor when a caller handed the config in —
// so a project whose marks do not say managed is refused in one sentence and
// nothing is submitted.
//
// Why it is worth a test of its own rather than a second case of the catalog
// arm: the fence is free at the seam only for the commands that open their
// clients there, and "image build" is on that list because of THESE two
// functions. A later edit that moved the derived arm onto a client set of its
// own would take the fence off it silently, and this is where that shows: the
// submission below would be made.
func TestImageBuildRefusesUnmanaged(t *testing.T) {
	noAgentSession(t)
	fugaroAtItsOwnName(t)
	fb, f := cloudBuildCheckout(t, false)
	unmanagedBuildWorld(t, f)
	fakeTerminal(t)
	stdin := &unreadStdin{}

	out, errOut, err := executeStdinReader(t, stdin, "image", "build", "--workflow", "app")
	checkFenceRefusal(t, err, "image build")
	if stdin.read {
		t.Errorf("the refusal read the caller's own stdin, so a question was asked:\n%s%s", out, errOut)
	}
	if n := buildPosts(fb); n != 0 {
		t.Errorf("a derived build was submitted %d time(s) on a project that is not managed", n)
	}
}
