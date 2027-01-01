package cli

//fugaro:labels project

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// statusFixture is the enrolment fixture with a Secret Manager fake wired in
// and a published allow-list: the state `status` is a doctor for.
//
// The allow-list matters to more than the first row: the view builds a row per
// concrete name the list admits, and a fixture whose node was never published
// would draw "admitted by nothing" about a repository the operator has, which
// is not the state any of these tests is about.
func statusFixture(t *testing.T) (*projectFixture, *gcpfake.Secrets) {
	t.Helper()
	f := newProjectFixture(t, "")
	sm := gcpfake.NewSecrets(t)
	setConfig(t, f, func(s string) string {
		s = strings.Replace(s, "no_auth: true", "secret_manager: "+sm.URL+"/, no_auth: true", 1)
		return strings.Replace(s,
			"acme/app: { provider: github, workflows: [web] }",
			`acme/app: { provider: github, workflows: [web], github_app_id: "12345" }`, 1)
	})
	viewCatalogNodeBase(t, f.db, []string{"github/acme/app"}, "")
	return f, sm
}

// seedGitHubAppKey stores the repository's github-app-key container and hands
// its ID back, so a test can take the enabled version away again.
func seedGitHubAppKey(t *testing.T, sm *gcpfake.Secrets) string {
	t.Helper()
	slug := slugOf(t, "github", "acme/app")
	id := gcp.SecretID(slug, "github-app-key")
	sm.Seed(id, map[string]string{
		gcp.LabelManaged: gcp.ManagedValue,
		gcp.LabelRepo:    slug,
		gcp.LabelSecret:  "github-app-key",
	}, []byte("not-a-secret-shaped-literal"))
	return id
}

// statusRowIn finds one row of one repository in the document.
func statusRowIn(t *testing.T, doc reposStatusDoc, canonical, id string) reposStatusRow {
	t.Helper()
	for _, r := range doc.Repos {
		if r.Canonical != canonical {
			continue
		}
		for _, row := range r.Rows {
			if row.ID == id {
				return row
			}
		}
		t.Fatalf("%s has no %s row: %+v", canonical, id, r.Rows)
	}
	t.Fatalf("no row for %s in %+v", canonical, doc.Repos)
	return reposStatusRow{}
}

func statusDocOf(t *testing.T, out string) reposStatusDoc {
	t.Helper()
	var doc reposStatusDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("not valid JSON: %v\n%s", err, out)
	}
	return doc
}

// TestReposStatusNamesTheEmptyCredentialAndItsFix is the red this task exists
// for.
//
// A repository whose github-app-key container holds no ENABLED version is the
// failure that made the whole command necessary: Terraform creates the
// container and never fills it, the readiness gate plans no job for a workflow
// mounting it, and the enrolment otherwise reads as complete. `status` must say
// so and must name the one command that puts it right — a row that says what is
// wrong and not what to type is the state the operator was already in (F11).
//
// Mutation (verified, run and restored): drop the `!creds.Entries[i].Enabled`
// arm of reposStatusRowCredentialOf and let the empty container fall through to
// the passing row — this test fails on the row's OK and on the exit status.
func TestReposStatusNamesTheEmptyCredentialAndItsFix(t *testing.T) {
	_, sm := statusFixture(t)
	id := seedGitHubAppKey(t, sm)
	// The empty container: the secret is there and every version is DISABLED,
	// which is exactly what `fugaro secrets set` writes over and what the
	// readiness gate reads as "no version".
	sm.DisableVersions(id)

	out, _, err := execute(t, "project", "repos", "status", "github/acme/app", "--json")
	if err == nil {
		t.Fatal("want a nonzero exit: the repository's credential container holds no enabled version")
	}
	doc := statusDocOf(t, out)
	row := statusRowIn(t, doc, "github/acme/app", reposStatusRowCredential)
	if row.OK {
		t.Errorf("the credential row passes on an empty container: %+v", row)
	}
	if row.Severity != "" {
		t.Errorf("the credential row is severity %q, want a failing row: a launch of this repository cannot start", row.Severity)
	}
	want := selfCommand() + " creds set github-app-key"
	if !strings.Contains(row.Fix, want) {
		t.Errorf("the credential row's fix is %q, want it to name %q", row.Fix, want)
	}
	if !strings.Contains(row.Problem, "no enabled version") {
		t.Errorf("the credential row's problem is %q, want it to say the container is empty", row.Problem)
	}
}

// TestReposStatusListingReportsEveryRowEnrolled: with no repository named, the
// document is a listing, and every row of it is enrolled — a row exists only
// for a repository this machine's config holds or the published allow-list
// admits — with a decided state.
//
// The pair is not decoration: D2411 reads enrolled=false with an empty state
// sentence as "nothing enrolls it", so a listing that wrote the zero pair
// would draw an enrolled repository as one nobody may run, and no error
// anywhere would tell a screen it had been lied to. The second repository here
// is admitted by the allow-list and held by no config on this machine, which
// is the row the console reads as unconfigured rather than as unenrolled.
//
// Mutation (verified, run and restored): drop the Enrolled default of
// reposStatusRepoOf — this test fails on every row of the listing, the
// allow-listed one included.
func TestReposStatusListingReportsEveryRowEnrolled(t *testing.T) {
	f, _ := statusFixture(t)
	viewCatalogNodeBase(t, f.db, []string{"github/acme/app", "github/acme/other"}, "")

	out, _, _ := execute(t, "project", "repos", "status", "--json")
	doc := statusDocOf(t, out)
	admitted := false
	for _, r := range doc.Repos {
		if r.Canonical == "github/acme/other" {
			admitted = true
		}
		if !r.Enrolled {
			t.Errorf("%s is listed with rows and drawn as not enrolled, which is D2411's sentence for a repository nothing enrolls", r.Canonical)
		}
		if r.State != "" {
			t.Errorf("%s's enrolment is %q, want a decided one: a row is drawn only for a repository a half of the enrolment knows", r.Canonical, r.State)
		}
		if len(r.Rows) != 9 {
			t.Errorf("%s carries %d rows, want the nine", r.Canonical, len(r.Rows))
		}
	}
	if !admitted {
		t.Fatalf("the listing is %+v, want a row for github/acme/other, which the allow-list admits and no config here holds", doc.Repos)
	}
}

// TestReposStatusCarriesTheSlugEveryReaderWouldHaveToSpell is the red this
// field exists for.
//
// The repository's storage key — the prefix its runs, its caches and its
// creds/workflowsecrets record are written under — is task.Slug's, and a reader
// outside this binary cannot derive it from the owner and the repository: the
// hash over the provider and the canonical name is the whole of what keeps two
// spellings of one repository, and two providers' same-named repositories,
// apart. An installation-side check that had to name the record had no way to
// learn the slug and read a label on a job instead, which a repository served
// by a shared job does not have.
//
// Mutation (verified, run and restored): drop the task.Slug assignment in
// reposStatusRepoOf and let Slug carry "" — this test fails on the row.
func TestReposStatusCarriesTheSlugEveryReaderWouldHaveToSpell(t *testing.T) {
	statusFixture(t)
	out, _, _ := execute(t, "project", "repos", "status", "--json")
	doc := statusDocOf(t, out)
	want := slugOf(t, "github", "acme/app")
	found := false
	for _, r := range doc.Repos {
		if r.Canonical != "github/acme/app" {
			continue
		}
		found = true
		if r.Slug != want {
			t.Errorf("github/acme/app carries slug %q, want %q: it is the key the repository's runs and its workflow-secrets record are written under", r.Slug, want)
		}
	}
	if !found {
		t.Fatalf("the answer is %+v, want a row for github/acme/app", doc.Repos)
	}
}

// jobGrantFixture is a project with profile jobs: two github profiles, the
// shared job account's run.invoker on the credentials service, a checkout whose
// fugaro.yaml is yaml, and a Cloud Run fake holding exactly the named jobs. The
// mapping is the published workflow-to-entry map, keyed as RTDB holds it.
func jobGrantFixture(t *testing.T, yaml string, extra map[string]string, mapping map[string]any, jobNames ...string) *projectFixture {
	t.Helper()
	f := newProjectFixture(t, "")
	jobs, svcs, iam := gcpfake.NewRun(t), gcpfake.NewRunServices(t), gcpfake.NewIAM(t)
	url := cloudRunEndpoint(t, jobs, svcs)
	setConfig(t, f, func(s string) string {
		s = strings.Replace(s, "endpoints: { ", "endpoints: { run: "+url+"/, iam: "+iam.URL+"/, ", 1)
		return s + "credentials_service: { url: https://credentials.example.com }\n"
	})
	viewCatalogNodeBase(t, f.db, []string{"github/acme/app"}, "")
	node, _ := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	node["job_shapes"] = map[string]any{
		"standard": map[string]any{"provider": "github", "cpu": 2, "memory": "4Gi", "timeout_class": "6h"},
		"other":    map[string]any{"provider": "github", "cpu": 2, "memory": "4Gi", "timeout_class": "6h"},
	}
	if mapping != nil {
		node["workflow_images"] = mapping
	}
	f.db.Set(projectpolicy.PathShared(), node)
	catalogCheckoutFiles(t, yaml, extra)
	for _, j := range jobNames {
		jobs.SetJob(j, nil, "fake/app")
	}
	svcs.AddService(infra.CredentialsServiceName)
	svcs.SetServicePolicy(infra.CredentialsServiceName, gcpfake.Binding{Role: runInvokeRoles[0],
		Members: []string{"serviceAccount:" + identitywire.ProfileJobAccount("proj-1234")}})
	return f
}

const jobGrantWebYAML = "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n" +
	"  web: { commands: { build: sh build.sh, test: sh test.sh } }\n"

func jobGrantRow(t *testing.T) reposStatusRow {
	t.Helper()
	out, _, _ := execute(t, "project", "repos", "status", "github/acme/app", "--json")
	return statusRowIn(t, statusDocOf(t, out), "github/acme/app", reposStatusRowJobGrant)
}

// TestReposStatusJobGrantNamesTheSharedJobAccount is the red b6 exists for on
// the status side: the seventh row reads the grant held by the one shared
// profile job account every run goes out on, not a per-repository job account
// derived from the slug (J5d, D4), and the job it checks is the profile job the
// workflow's mapping names, not one carrying the repository's label.
//
// Mutation (verified, run and restored): put gcp.ServiceAccountID back into
// reposStatusRowJobGrantOf's member — this test fails, the row reporting the
// shared account holds no run.invoker.
func TestReposStatusJobGrantNamesTheSharedJobAccount(t *testing.T) {
	jobGrantFixture(t, jobGrantWebYAML, nil, map[string]any{"github%2Facme%2Fapp%2Fweb": "tools"}, gcp.ProfileJobName("standard", "tools"))
	if row := jobGrantRow(t); !row.OK {
		t.Fatalf("the job-and-grant row = %+v, want the mapped profile job and the shared account's run.invoker grant read as held", row)
	}
}

// TestReposStatusJobGrantEveryWorkflowJob: a repository whose workflows span two
// profiles, one job missing, fails naming only that workflow.
func TestReposStatusJobGrantEveryWorkflowJob(t *testing.T) {
	yaml := "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n" +
		"  web: { commands: { build: sh build.sh, test: sh test.sh } }\n" +
		"  ci: { job_shape: other, commands: { build: sh build.sh, test: sh test.sh } }\n"
	jobGrantFixture(t, yaml, nil, nil, gcp.ProfileJobName("standard", "base"))
	row := jobGrantRow(t)
	if row.OK || row.Severity == "warning" || !strings.Contains(row.Problem, "ci") || strings.Contains(row.Problem, "web") {
		t.Fatalf("the job-and-grant row = %+v, want a failure naming ci alone", row)
	}
}

// TestReposStatusJobGrantUnmappedWorkflowPasses: a workflow the mapping does not
// name that the launch places on the default entry's job passes.
func TestReposStatusJobGrantUnmappedWorkflowPasses(t *testing.T) {
	jobGrantFixture(t, jobGrantWebYAML, nil, nil, gcp.ProfileJobName("standard", "base"))
	if row := jobGrantRow(t); !row.OK {
		t.Fatalf("the job-and-grant row = %+v, want a pass for an unmapped workflow the launch accepts", row)
	}
}

// TestReposStatusJobGrantOwnImageFails: an unmapped workflow that builds its own
// image is one the launch refuses, so the row fails naming it.
func TestReposStatusJobGrantOwnImageFails(t *testing.T) {
	yaml := "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n" +
		"  web: { dockerfile: Dockerfile, commands: { build: sh build.sh, test: sh test.sh } }\n"
	jobGrantFixture(t, yaml, map[string]string{"Dockerfile": "FROM scratch\n"}, nil, gcp.ProfileJobName("standard", "base"))
	row := jobGrantRow(t)
	if row.OK || row.Severity == "warning" || !strings.Contains(row.Problem, "web") {
		t.Fatalf("the job-and-grant row = %+v, want a failure naming web", row)
	}
}

// TestReposStatusJobGrantUnreadIsWarning: a policy that could not be read, or no
// checkout to read workflows from, is a warning and never a failure (F8).
func TestReposStatusJobGrantUnreadIsWarning(t *testing.T) {
	t.Run("no policy", func(t *testing.T) {
		f := jobGrantFixture(t, jobGrantWebYAML, nil, nil, gcp.ProfileJobName("standard", "base"))
		f.db.Set(projectpolicy.PathShared(), nil)
		if row := jobGrantRow(t); row.OK || row.Severity != "warning" {
			t.Fatalf("the job-and-grant row = %+v, want a warning", row)
		}
	})
	t.Run("no checkout", func(t *testing.T) {
		jobGrantFixture(t, jobGrantWebYAML, nil, nil, gcp.ProfileJobName("standard", "base"))
		t.Chdir(t.TempDir())
		if row := jobGrantRow(t); row.OK || row.Severity != "warning" {
			t.Fatalf("the job-and-grant row = %+v, want a warning", row)
		}
	})
}

// TestReposStatusJobGrantNamesRefusedAndMissingTogether: a refused workflow and
// an undeployed one are both named in the one line, the refusal in its own
// words, and the line stays within 140 characters with ten workflows.
func TestReposStatusJobGrantNamesRefusedAndMissingTogether(t *testing.T) {
	yaml := "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n" +
		"  web: { commands: { build: sh build.sh, test: sh test.sh } }\n" +
		"  own: { dockerfile: Dockerfile, commands: { build: sh build.sh, test: sh test.sh } }\n"
	jobGrantFixture(t, yaml, map[string]string{"Dockerfile": "FROM scratch\n"}, nil)
	row := jobGrantRow(t)
	if row.OK || !strings.Contains(row.Problem, "own") || !strings.Contains(row.Problem, "web") {
		t.Fatalf("the job-and-grant row = %+v, want both workflows named", row)
	}
	if !strings.Contains(row.Fix, "update") {
		t.Errorf("fix = %q, want the update fix for the undeployed job", row.Fix)
	}

	var many strings.Builder
	many.WriteString("version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n")
	for i := 0; i < 10; i++ {
		many.WriteString("  workflow-number-" + string(rune('a'+i)) + ": { commands: { build: sh build.sh, test: sh test.sh } }\n")
	}
	jobGrantFixture(t, many.String(), nil, nil)
	if row := jobGrantRow(t); row.OK || len([]rune(row.Problem)) > 140 {
		t.Fatalf("the row = %+v (%d chars), want a failure within 140", row, len([]rune(row.Problem)))
	}
}

// TestReposStatusJobGrantUnlistedJobsIsWarning: jobs that cannot be listed are
// a warning, never a failure.
func TestReposStatusJobGrantUnlistedJobsIsWarning(t *testing.T) {
	f := jobGrantFixture(t, jobGrantWebYAML, nil, nil)
	setConfig(t, f, func(s string) string {
		i := strings.Index(s, "run: ")
		j := strings.Index(s[i:], "/,") + i
		return s[:i] + "run: http://127.0.0.1:1" + s[j:]
	})
	if row := jobGrantRow(t); row.OK || row.Severity != "warning" || !strings.Contains(row.Problem, "could not be listed") {
		t.Fatalf("the job-and-grant row = %+v, want the unlisted-jobs warning", row)
	}
}

// TestReposStatusEmptyContainerExitIsNonzero: the exit status of the empty
// container is checksFail's own rule, not a flag — a row that blocks a launch
// fails the command (D2412), and the warning rows around it never do.
func TestReposStatusEmptyContainerExitIsNonzero(t *testing.T) {
	_, sm := statusFixture(t)
	sm.DisableVersions(seedGitHubAppKey(t, sm))
	_, _, err := execute(t, "project", "repos", "status", "github/acme/app")
	if err == nil {
		t.Fatal("want a nonzero exit for a repository whose container holds no enabled version")
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Errorf("exit code = %d, want %d", got, ExitUserError)
	}
}

// TestReposStatusUnknownRepoIsItsOwnLine: a repository the caller named that
// nothing enrolls is a row of its own, with the command that admits it, and a
// nonzero exit.
//
// It must not be an empty screen — an operator who mistypes a name has to be
// told the repository is not there — and it must not be the nine rows drawn
// against a repository this project does not have, which would report a
// repository the person never enrolled as misconfigured (F25, D2411).
//
// Mutation (verified, run and restored): let an unenrolled named repository
// fall through to the nine rows — this test fails: the enrolment row is gone
// and the answer claims a repository that is not enrolled has a missing
// credential.
func TestReposStatusUnknownRepoIsItsOwnLine(t *testing.T) {
	statusFixture(t)
	out, _, err := execute(t, "project", "repos", "status", "github/acme/nope", "--json")
	if err == nil {
		t.Fatal("want a nonzero exit: the named repository is not enrolled")
	}
	doc := statusDocOf(t, out)
	if len(doc.Repos) != 1 || doc.Repos[0].Canonical != "github/acme/nope" {
		t.Fatalf("the answer is %+v, want one line for the repository the caller named", doc.Repos)
	}
	r := doc.Repos[0]
	if r.Enrolled {
		t.Errorf("%s is reported as enrolled: %+v", r.Canonical, r)
	}
	if len(r.Rows) != 1 || r.Rows[0].ID != reposStatusRowEnrolment {
		t.Fatalf("the rows are %+v, want the enrolment row alone", r.Rows)
	}
	if !strings.Contains(r.Rows[0].Fix, selfCommand()+" project repos add github/acme/nope") {
		t.Errorf("the enrolment row's fix is %q, want the command that enrolls it", r.Rows[0].Fix)
	}
}

// TestReposStatusIsReadOnly: the command is a read on every path, the shape
// TestDoctorReadOnly holds doctor to.
//
// Nothing here may write: not a secret's value (D2415 — the row names a
// container and never what it holds), not a container, not a version, not the
// published policy and not a run record. The fakes refuse a value read by
// themselves, so the assertion below is the second half of it: no non-read call
// reached any fake at all.
func TestReposStatusIsReadOnly(t *testing.T) {
	f, sm := statusFixture(t)
	seedGitHubAppKey(t, sm)
	before := f.db.Value(projectpolicy.PathShared())
	rules := f.db.RulePuts()

	_, _, _ = execute(t, "project", "repos", "status", "github/acme/app")
	_, _, _ = execute(t, "project", "repos", "status")

	if got := sm.Accessed(); got != nil {
		t.Errorf("status read a secret's value: %v", got)
	}
	if got := sm.Deleted(); got != nil {
		t.Errorf("status deleted a container: %v", got)
	}
	if got := sm.Destroyed(); got != nil {
		t.Errorf("status destroyed a version: %v", got)
	}
	if got := sm.Disabled(); got != nil {
		t.Errorf("status disabled a version: %v", got)
	}
	if got := f.db.RulePuts(); got != rules {
		t.Errorf("status wrote the database rules: %d puts, want %d", got, rules)
	}
	after := f.db.Value(projectpolicy.PathShared())
	if !sameJSON(t, before, after) {
		t.Errorf("status changed the published policy node:\n before %v\n after  %v", before, after)
	}
}

// sameJSON compares two decoded database nodes by their JSON spelling.
func sameJSON(t *testing.T, a, b any) bool {
	t.Helper()
	ab, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	bb, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return string(ab) == string(bb)
}

// TestReposStatusJSONCarriesNoValue: `--json` is read outside this binary, so
// the no-value rule (D2415) has to hold member by member and not only on the
// screen.
//
// Mutation (verified, run and restored): make reposViewCredentialsOf carry the
// container's value in the credential entry's ID — the gcpfake refuses the
// read by itself before this assertion, and the JSON this test walks would hold
// it.
func TestReposStatusJSONCarriesNoValue(t *testing.T) {
	const stored = "not-a-secret-shaped-literal"
	_, sm := statusFixture(t)
	id := seedGitHubAppKey(t, sm)
	sm.AddVersion(id, []byte(stored))

	out, _, _ := execute(t, "project", "repos", "status", "github/acme/app", "--json")
	if strings.Contains(out, stored) {
		t.Fatalf("the document carries the stored value: %s", out)
	}
	doc := statusDocOf(t, out)
	if doc.Version != reposStatusDocVersion {
		t.Errorf("version = %d, want %d", doc.Version, reposStatusDocVersion)
	}
	if doc.Project != "aurora" {
		t.Errorf("project = %q, want the installation the read was aimed at", doc.Project)
	}
	if len(doc.Repos) == 0 || len(doc.Repos[0].Rows) != 9 {
		t.Fatalf("the document is %+v, want the nine rows of one repository", doc.Repos)
	}
	c := statusRowIn(t, doc, "github/acme/app", reposStatusRowCredential)
	if !c.OK || !strings.Contains(c.Problem, "github-app-key") {
		t.Errorf("the credential row is %+v, want it to name the container and not its contents", c)
	}
}

// A git credential lives in the credentials bundle since G21 and its container
// is retired: the row passes when the bundle holds it, and a row that cannot
// pass names `creds set`, never the refused `secrets set`.
func TestReposStatusCredentialRowReadsTheBundleAndNamesCredsSet(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	block := strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})))
	held := "github-app-key: |\n  " + strings.ReplaceAll(block, "\n", "\n  ") + "\n"

	for _, tc := range []struct {
		name string
		doc  string
		ok   bool
	}{{"bundle holds the key", held, true}, {"bundle holds nothing", "", false}} {
		t.Run(tc.name, func(t *testing.T) {
			_, sm := statusFixture(t)
			t.Setenv("CLAUDECODE", "")
			appendConfig(t, "credentials_service: { url: https://credentials.example.com }\n")
			var doc []byte
			if tc.doc != "" {
				doc = []byte(tc.doc)
			}
			bundleFixtureFor(t, sm, "aurora", doc)
			out, _, _ := execute(t, "project", "repos", "status", "github/acme/app", "--json")
			r := statusRowIn(t, statusDocOf(t, out), "github/acme/app", reposStatusRowCredential)
			if r.OK != tc.ok {
				t.Fatalf("row OK = %v, want %v: %+v", r.OK, tc.ok, r)
			}
			if strings.Contains(r.Fix, "secrets set") || (!tc.ok && !strings.Contains(r.Fix, "creds set github-app-key")) {
				t.Errorf("fix %q must name creds set and never the refused secrets set", r.Fix)
			}
		})
	}
}

// A run is served from the bundle, so a container holding the key does not make
// the row pass once the bundle was read and lacks it.
func TestReposStatusCredentialRowFailsWhenBundleLacksKeyDespiteContainer(t *testing.T) {
	_, sm := statusFixture(t)
	t.Setenv("CLAUDECODE", "")
	appendConfig(t, "credentials_service: { url: https://credentials.example.com }\n")
	seedGitHubAppKey(t, sm)
	bundleFixtureFor(t, sm, "aurora", nil)
	out, _, _ := execute(t, "project", "repos", "status", "github/acme/app", "--json")
	r := statusRowIn(t, statusDocOf(t, out), "github/acme/app", reposStatusRowCredential)
	if r.OK || r.Severity == "warning" || !strings.HasSuffix(r.Fix, " update") {
		t.Fatalf("row must fail naming update, which copies the container: %+v", r)
	}
}

// An empty bundle holds nothing a repository without a GitHub App needs: a
// warning. With the App configured, the same bundle is red.
func TestReposStatusCredentialRowEmptyBundleWarnsUnlessTheRepositoryNeedsTheKey(t *testing.T) {
	for _, tc := range []struct {
		name  string
		noApp bool
		sev   string
	}{{"no App configured", true, "warning"}, {"App configured", false, ""}} {
		t.Run(tc.name, func(t *testing.T) {
			f, sm := statusFixture(t)
			if tc.noApp {
				setConfig(t, f, func(s string) string { return strings.Replace(s, `, github_app_id: "12345"`, "", 1) })
			}
			t.Setenv("CLAUDECODE", "")
			appendConfig(t, "credentials_service: { url: https://credentials.example.com }\n")
			bundleFixtureFor(t, sm, "aurora", nil)
			out, _, _ := execute(t, "project", "repos", "status", "github/acme/app", "--json")
			r := statusRowIn(t, statusDocOf(t, out), "github/acme/app", reposStatusRowCredential)
			if r.OK || r.Severity != tc.sev || (tc.noApp && len(r.Problem) > 140) || !strings.Contains(r.Fix, "creds set github-app-key") {
				t.Fatalf("row = %+v, want severity %q", r, tc.sev)
			}
		})
	}
}

// A Bitbucket repository the allow-list leaves out is not proxied, but its jobs
// still mount their own bitbucket-token container, so an empty bundle must not
// hide an empty container.
func TestReposStatusCredentialRowBitbucketEmptyBundleReadsTheContainer(t *testing.T) {
	slug := slugOf(t, "bitbucket", "acme/other")
	id := gcp.SecretID(slug, config.BitbucketSecret)
	for _, tc := range []struct {
		name      string
		allow     string
		container bool
		ok        bool
	}{
		{"admitted and missing", "[acme/other]", false, false},
		{"default allow and missing", "", false, false},
		{"not proxied, empty container", `["elsewhere/*"]`, false, false},
		{"not proxied, container holds a version", `["elsewhere/*"]`, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, sm := statusFixture(t)
			viewCatalogNodeBase(t, f.db, []string{"github/acme/app", "bitbucket/acme/other"}, "")
			t.Setenv("CLAUDECODE", "")
			if tc.allow != "" {
				appendConfig(t, "project_secrets:\n  "+config.BitbucketSecret+":\n    allow_data_to: "+tc.allow+"\n")
			}
			appendConfig(t, "credentials_service: { url: https://credentials.example.com }\n")
			bundleFixtureFor(t, sm, "aurora", nil)
			if tc.container {
				sm.Seed(id, map[string]string{
					gcp.LabelManaged: gcp.ManagedValue,
					gcp.LabelRepo:    slug,
					gcp.LabelSecret:  config.BitbucketSecret,
				}, []byte("not-a-secret-shaped-literal"))
			}
			out, _, _ := execute(t, "project", "repos", "status", "bitbucket/acme/other", "--json")
			r := statusRowIn(t, statusDocOf(t, out), "bitbucket/acme/other", reposStatusRowCredential)
			if r.OK != tc.ok || r.Severity == "warning" {
				t.Fatalf("row = %+v, want ok=%v and never a warning", r, tc.ok)
			}
		})
	}
}

// TestReposStatusBrokerRowAccountAbsent is the red this task exists for: a
// Claude account a run of this project may go out on whose token is not in the
// credentials bundle means the service does not serve a run of this repository
// on it — a run halts with no candidate at all — so the row must say so, name
// the account and `fugaro doctor`, in place of "the credentials service serves
// <repo>".
//
// The account is looked up by its SERVED name (team-a), never the entry name
// the container carries (claude-oauth-token-team-a), and the set judged is the
// project's own and not this repository's (R2, R7). The bundle here holds the
// default account alone, so team-a is the one absent.
func TestReposStatusBrokerRowAccountAbsent(t *testing.T) {
	_, sm := statusFixture(t)
	t.Setenv("CLAUDECODE", "")
	appendConfig(t, "claude_accounts:\n  team-a: { allow_data_to: [\"acme/app\"] }\n")
	appendConfig(t, "credentials_service: { url: https://credentials.example.com }\n")
	bundleFixtureFor(t, sm, "aurora", []byte(config.ClaudeOAuthToken+": not-a-secret-shaped-literal\n"))

	out, _, _ := execute(t, "project", "repos", "status", "github/acme/app", "--json")
	row := statusRowIn(t, statusDocOf(t, out), "github/acme/app", reposStatusRowBroker)
	if row.OK || row.Severity == "warning" {
		t.Fatalf("the broker row passes with an account absent from the bundle: %+v", row)
	}
	if !strings.Contains(row.Problem, "team-a") {
		t.Errorf("the broker row's problem is %q, want it to name the account team-a", row.Problem)
	}
	if !strings.Contains(row.Fix, selfCommand()+" doctor") {
		t.Errorf("the broker row's fix is %q, want it to name fugaro doctor", row.Fix)
	}
}

// A named account's stored token settles a missing default one, so the row passes.
func TestReposStatusBrokerRowWithoutTheDefaultToken(t *testing.T) {
	_, sm := statusFixture(t)
	t.Setenv("CLAUDECODE", "")
	appendConfig(t, "claude_accounts:\n  team-a: {}\n")
	appendConfig(t, "credentials_service: { url: https://credentials.example.com }\n")
	bundleFixtureFor(t, sm, "aurora", []byte(config.ClaudeOAuthTokenPrefix+"team-a: not-a-secret-shaped-literal\n"))

	out, _, _ := execute(t, "project", "repos", "status", "github/acme/app", "--json")
	if row := statusRowIn(t, statusDocOf(t, out), "github/acme/app", reposStatusRowBroker); !row.OK {
		t.Errorf("the broker row = %+v, want it to pass", row)
	}
}

// TestReposStatusBrokerRowBundleUnread: an unread bundle is unknown, never
// "serves" (R2). An agent's session reads no bundle, and a row that answered
// "the credentials service serves <repo>" from a read that did not happen would
// tell the person the one thing the issue is about — that a run on an absent
// account is served — with no error anywhere.
func TestReposStatusBrokerRowBundleUnread(t *testing.T) {
	_, sm := statusFixture(t)
	t.Setenv("CLAUDECODE", "1")
	appendConfig(t, "credentials_service: { url: https://credentials.example.com }\n")
	bundleFixtureFor(t, sm, "aurora", []byte(config.ClaudeOAuthToken+": not-a-secret-shaped-literal\n"))

	out, _, _ := execute(t, "project", "repos", "status", "github/acme/app", "--json")
	row := statusRowIn(t, statusDocOf(t, out), "github/acme/app", reposStatusRowBroker)
	if row.OK || row.Severity != "warning" {
		t.Fatalf("the broker row = %+v, want a warning: the bundle was not read", row)
	}
	if strings.HasSuffix(row.Problem, "serves github/acme/app") {
		t.Errorf("the broker row says the service serves the repository on a bundle it never read: %q", row.Problem)
	}
	if !strings.Contains(row.Problem, "could not be checked") {
		t.Errorf("the broker row's problem is %q, want it to say the accounts could not be checked", row.Problem)
	}
}

// TestReposStatusBrokerRowIgnoresBitbucketAnswer: the row judges the accounts
// through the bundle's own names, never through bundleHolds, whose answer is
// the git credential's alone — any name but github-app-key takes the Bitbucket
// token's answer (F7). A bundle holding only the git token holds no account at
// all, so a row that read the accounts through bundleHolds would pass on a
// repository no serve can reach.
func TestReposStatusBrokerRowIgnoresBitbucketAnswer(t *testing.T) {
	_, sm := statusFixture(t)
	t.Setenv("CLAUDECODE", "")
	appendConfig(t, "credentials_service: { url: https://credentials.example.com }\n")
	bundleFixtureFor(t, sm, "aurora", []byte(config.BitbucketSecret+": not-a-secret-shaped-literal\n"))

	out, _, _ := execute(t, "project", "repos", "status", "github/acme/app", "--json")
	row := statusRowIn(t, statusDocOf(t, out), "github/acme/app", reposStatusRowBroker)
	if row.OK {
		t.Fatalf("the broker row passes on a bundle holding only the git token, so it judged an account through bundleHolds: %+v", row)
	}
	if !strings.Contains(row.Problem, config.DefaultClaudeAccount) {
		t.Errorf("the broker row's problem is %q, want it to name the absent account", row.Problem)
	}
}
