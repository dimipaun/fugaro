package infra

import (
	"encoding/json"
	"io/fs"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	terraform "github.com/dimipaun/fugaro/deploy/terraform"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// variableRE and outputRE find a root's top-level variable and output
// blocks, as the import checks find resource blocks.
var (
	variableRE = regexp.MustCompile(`(?s)variable "([a-z_]+)" \{(.*?)\n\}`)
	outputRE   = regexp.MustCompile(`(?m)^output "([a-z_]+)" \{`)
	defaultRE  = regexp.MustCompile(`(?m)^\s*default\s*=`)
)

// rootVariables are the installation root's variables, and whether each
// is required (has no default).
func rootVariables(t *testing.T) map[string]bool {
	t.Helper()
	b, err := fs.ReadFile(terraform.FS, "gcp/roots/installation/variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]bool{}
	for _, m := range variableRE.FindAllStringSubmatch(string(b), -1) {
		vars[m[1]] = !defaultRE.MatchString(m[2])
	}
	if len(vars) == 0 {
		t.Fatal("no variable found in the installation root")
	}
	return vars
}

func jsonKeys(t *testing.T, data []byte) []string {
	t.Helper()
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return slices.Sorted(maps.Keys(doc))
}

// The tfvars fugaro update writes are exactly the root's variables: a key
// the root lacks fails the plan, and a required variable without a key
// fails it too. The outputs fugaro update reads are exactly the root's.
func TestInstallationVarsMatchModule(t *testing.T) {
	vars := rootVariables(t)
	spec := installationSpec(t)
	spec.Budget = &Budget{BillingAccount: "000000-000000-000000", Amount: 50, CurrencyCode: "USD"}
	email := "ops@example.com"
	spec.AlertEmail = &email
	// The default leaves log_isolation out; the rollback's ForgetSpec
	// writes log_isolation=false, which must be a root variable too.
	//
	// The third case is the viewer list's (RS4, roles.md §4): an empty list
	// is left out of the tfvars, so the two cases above write no viewers key
	// and nothing would check that the key the module's role and grants are
	// gated on is a variable of the root.
	withViewers := spec
	withViewers.Viewers = []string{"user:viewer@example.com"}
	for name, s := range map[string]InstallationSpec{"default": spec, "viewers": withViewers, "forget": ForgetSpec(spec)} {
		data, err := InstallationVars(s)
		if err != nil {
			t.Fatal(err)
		}
		keys := jsonKeys(t, data)
		if name == "forget" && !slices.Contains(keys, "log_isolation") {
			t.Errorf("forget: the tfvars have no log_isolation key")
		}
		for _, k := range keys {
			if _, ok := vars[k]; !ok {
				t.Errorf("%s: the tfvars key %s is not a variable of the installation root", name, k)
			}
		}
		for v, required := range vars {
			if required && !slices.Contains(keys, v) {
				t.Errorf("%s: the installation root's required variable %s has no tfvars key", name, v)
			}
		}
	}

	b, err := fs.ReadFile(terraform.FS, "gcp/roots/installation/outputs.tf")
	if err != nil {
		t.Fatal(err)
	}
	var outputs []string
	for _, m := range outputRE.FindAllStringSubmatch(string(b), -1) {
		outputs = append(outputs, m[1])
	}
	slices.Sort(outputs)
	var tags []string
	typ := reflect.TypeFor[InstallationOutputs]()
	for i := range typ.NumField() {
		tag, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		tags = append(tags, tag)
	}
	slices.Sort(tags)
	if len(outputs) == 0 || !slices.Equal(outputs, tags) {
		t.Errorf("the root's outputs %q are not InstallationOutputs' fields %q", outputs, tags)
	}
}

// The installation root passes each of its variables to the module
// unchanged, so a value the tfvars carry is never dropped on the way. A
// variable the root iterates instead (project_jobs, one module per project
// job) is handed over entry by entry, which is the same guarantee: the whole
// map reaches a module, and for_each = var.x is the only other shape a root
// variable may have.
func TestInstallationRootPassesEveryVariable(t *testing.T) {
	b, err := fs.ReadFile(terraform.FS, "gcp/roots/installation/main.tf")
	if err != nil {
		t.Fatal(err)
	}
	for v := range rootVariables(t) {
		passed := regexp.MustCompile(`(?m)^\s*` + v + `\s*=\s*var\.` + v + `\s*$`).Match(b)
		iterated := regexp.MustCompile(`(?m)^\s*for_each\s*=\s*var\.` + v + `\s*$`).Match(b)
		if !passed && !iterated {
			t.Errorf("the installation root neither passes var.%s to a module nor iterates it", v)
		}
	}
}

// log_isolation is left to the module's default (on) unless it is turned
// off, which only --no-log-isolation and the rollback do.
func TestInstallationLogIsolation(t *testing.T) {
	lc := parseLC(t, m4LocalConfig+m5Additions)
	s, err := Installation(lc, InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := InstallationVars(s)
	if strings.Contains(string(data), "log_isolation") {
		t.Errorf("the default tfvars set log_isolation:\n%s", data)
	}
	s, err = Installation(lc, InstallOptions{NoLogIsolation: true})
	if err != nil {
		t.Fatal(err)
	}
	data, _ = InstallationVars(s)
	if !strings.Contains(string(data), `"log_isolation": false`) {
		t.Errorf("--no-log-isolation tfvars:\n%s", data)
	}
}

// TestInstallationCredentialsServiceVars is the installation root's side of
// the opt-in (docs/credentials-service, D146, D147; C1.20): an installation
// credentialsLC is m4LocalConfig plus the budget backend `fugaro update
// --firebase` writes: the Firebase project and the database the credentials
// service's own environment carries, and the repository its job table is
// derived from. The two facts are required (infra.Credentials refuses an
// installation whose config names neither), so the fixture has to carry them
// the way a real one does.
func credentialsLC(t *testing.T) *localcfg.Config {
	t.Helper()
	return parseLC(t, m4LocalConfig+m5Additions+credentialsBudgetLC)
}

// credentialsBudgetLC is the budget block `fugaro update --firebase` writes:
// the Firebase project and the database the credentials service's own
// environment carries, and the two facts Credentials refuses to write the key
// without.
const credentialsBudgetLC = `budget: {mode: observe, per_run_usd: 5, firebase_project: ` + credentialsFP + `, rtdb_url: "https://` + credentialsFP + `-default-rtdb.firebaseio.com"}
`

// credentialsFP is the Firebase project the credentials fixture records: the
// one a run's identity is verified against (budget.firebase_project).
const credentialsFP = "aurora-fp"

// that has not opted in writes no credentials_service key at all — its plan
// is the one it always was, which is the OFF-by-default half of D147 — and
// the one that has carries the four values the module reads, with the bundle
// container's ID derived the way the loader derives it (the project-wide
// secret of CredentialsBundleName).
//
// The spec's field is set directly, and deliberately NOT through
// InstallOptions: there is no option for it and there must not be one. The
// credentials stage (internal/cli/init_credentials.go) does not build a spec
// at all — it read-modify-writes the key into the document the installation
// stage already wrote (SetCredentialsService), because a document rebuilt from
// a spec would drop the discovery's project_secrets and plan their
// destruction.
//
// TestInstallationVarsMatchModule beside it is what holds the key to the
// root's own variable: this test is about the value.
func TestInstallationCredentialsServiceVars(t *testing.T) {
	lc := credentialsLC(t)
	s, err := Installation(lc, InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	data, err := InstallationVars(s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "credentials_service") {
		t.Errorf("an installation that has not opted in writes credentials_service:\n%s", data)
	}
	// The service on: the digest-pinned image the stage verified, and the one
	// bundle container of Q6.
	image := "us-east5-docker.pkg.dev/proj-1234/fugaro-ghcr/dimipaun/fugaro-credentials:1.2.3@sha256:" + strings.Repeat("ab", 32)
	svc, err := Credentials(lc, image, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err = Installation(lc, InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s.CredentialsService = &svc
	data, err = InstallationVars(s)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		CredentialsService *CredentialsServiceSpec `json:"credentials_service"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.CredentialsService == nil {
		t.Fatalf("the opt-in's tfvars have no credentials_service:\n%s", data)
	}
	if got := *doc.CredentialsService; got.Image != image || got.AccountID != CredentialsAccountID || got.Service != CredentialsServiceName {
		t.Errorf("credentials_service = %+v, want the pinned image beside the account and service names", got)
	}
	// The literal, not the constant: the loader derives this name itself
	// (C1.11's CredsBundleSecretID, "creds-bundle"), and the two must be the
	// one string (modules/installation/credentials.tf's own comment says so).
	if want := gcp.ProjectSecretID(lc.Name, "creds-bundle"); doc.CredentialsService.BundleSecret != want {
		t.Errorf("bundle_secret = %q, want %q: the module creates the container the loader derives by the same name", doc.CredentialsService.BundleSecret, want)
	}
	// The four facts the process is configured with (C1.14). The two Firebase
	// ones are the local config's own budget block, and the job table is
	// derived from the repository the config records — the same triples the
	// module turns into FUGARO_JOB_ACCOUNTS, which the service decodes to
	// work out which repository a caller belongs to.
	if got := *doc.CredentialsService; got.FirebaseProject != credentialsFP ||
		got.RTDBURL != "https://"+credentialsFP+"-default-rtdb.firebaseio.com" {
		t.Errorf("credentials_service carries firebase_project %q and rtdb_url %q, want the config's budget block (%s): the service reads the installation's own database and refuses to start without it",
			got.FirebaseProject, got.RTDBURL, credentialsFP)
	}
	if got := doc.CredentialsService.JobAccounts; len(got) != 1 || got[0] != (CredentialsJob{Provider: "bitbucket", Repo: "acme/sandbox", Workflow: "web"}) {
		t.Errorf("credentials_service.job_accounts = %+v, want the config's one repository job (bitbucket acme/sandbox web): the service binds a caller to its repository through the triple", got)
	}
	if doc.CredentialsService.URL != "" {
		t.Errorf("credentials_service.url = %q, want it empty on the spec the stage writes to CREATE the service: Cloud Run assigns the URL, and the stage fills it on the apply after this one (fillAudience)", doc.CredentialsService.URL)
	}
}

// CredentialsJobAccounts is the derivation the service's binding is built
// from, and it has three answers worth pinning: a repository whose provider
// the config does not name (refused — no row is derivable, and skipping it
// would deploy a service that refuses that repository's calls), a config that
// names no repository at all (an EMPTY table and no error, T9,
// docs/credentials-identity-repo: the service takes the repository from the
// run's identity, so the empty table is a project with no repository and not
// one that cannot have a service), and the workflow axis — one row per
// workflow, named after it, with no row per named Claude account (JX7).
func TestCredentialsJobAccountsDerivesTheTable(t *testing.T) {
	lc := credentialsLC(t)
	jobs, err := CredentialsJobAccounts(lc)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0] != (CredentialsJob{Provider: "bitbucket", Repo: "acme/sandbox", Workflow: "web"}) {
		t.Errorf("jobs = %+v, want one row for the config's one repository workflow", jobs)
	}

	// Two workflows and a named Claude account: one row per workflow, named
	// after it — the account adds no row, because it is no job of its own
	// any more (JX7) — and the rows are sorted.
	named := parseLC(t, credentialsBudgetYAML+`repos:
  acme/sandbox: { provider: bitbucket, base_branch: master, workflows: [web, docs] }
claude_accounts: {bmb: {allow_data_to: ["acme/sandbox"]}}
`)
	jobs, err = CredentialsJobAccounts(named)
	if err != nil {
		t.Fatal(err)
	}
	want := []CredentialsJob{
		{Provider: "bitbucket", Repo: "acme/sandbox", Workflow: "docs"},
		{Provider: "bitbucket", Repo: "acme/sandbox", Workflow: "web"},
	}
	if !slices.Equal(jobs, want) {
		t.Errorf("jobs = %+v, want %+v (one row per workflow)", jobs, want)
	}

	// A repository the config does not say the provider of: refused, with the
	// key to add named, rather than skipped — a table quietly missing that
	// repository's jobs is a service that refuses their calls while init
	// reports success.
	noProvider := parseLC(t, credentialsBudgetYAML+`repos:
  acme/sandbox: { workflows: [web] }
`)
	if _, err := CredentialsJobAccounts(noProvider); err == nil || !strings.Contains(err.Error(), "repos.acme/sandbox.provider") {
		t.Errorf("a repository with no provider = %v, want a refusal naming the key to add", err)
	}

	// Nothing to bind: an empty table and no error (T9). The module renders it
	// as `[]`, so what this hands the stage must not be nil: an absent member
	// is a plan with no shape for the key, and the service of a project with no
	// repository is a service that admits nobody rather than one the project
	// cannot have.
	noRepos := parseLC(t, credentialsBudgetYAML+`repos:
  acme/sandbox: { provider: bitbucket, base_branch: master, workflows: [] }
`)
	empty, err := CredentialsJobAccounts(noRepos)
	if err != nil {
		t.Fatalf("a config naming no repository job = %v, want an empty table and no error", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Errorf("jobs = %+v, want an empty and non-nil table (JSON `[]`, never `null`)", empty)
	}
	if b, err := json.Marshal(empty); err != nil || string(b) != "[]" {
		t.Errorf("an empty job table marshals as %s (%v), want []", b, err)
	}
	// And the whole spec Credentials composes carries it, because the
	// installation's tfvars are written from the spec and not from this table
	// alone: a config with no repository is an installation the service
	// deploys into, with the table it must render as [].
	pinned := "us-east5-docker.pkg.dev/proj-1234/fugaro-ghcr/dimipaun/fugaro-credentials:1.2.3@sha256:" + strings.Repeat("ab", 32)
	spec, err := Credentials(noRepos, pinned, nil)
	if err != nil {
		t.Fatalf("Credentials over a config that names no repository job = %v, want a spec carrying the empty table", err)
	}
	if doc, err := SetCredentialsService([]byte("{}"), spec); err != nil {
		t.Fatal(err)
	} else if !strings.Contains(string(doc), `"job_accounts": []`) {
		t.Errorf("the installation's tfvars carry no empty job table:\n%s", doc)
	}
}

// TestCredentialsNamesRepositoryJob: the typed answer to "does this config name
// a repository with a workflow", which CredentialsJobAccounts states as an
// error and cannot be read from — the same error is a repository that names no
// git provider, a state with a different remedy.
func TestCredentialsNamesRepositoryJob(t *testing.T) {
	if !CredentialsNamesRepositoryJob(credentialsLC(t)) {
		t.Error("a config naming a repository with a workflow reads as none")
	}
	// A repository with no workflow is no job of the service's, and a config
	// naming none has no table at all.
	for _, yaml := range []string{
		credentialsBudgetYAML + "repos:\n  acme/sandbox: { provider: bitbucket, base_branch: master, workflows: [] }\n",
		credentialsBudgetYAML,
	} {
		if CredentialsNamesRepositoryJob(parseLC(t, yaml)) {
			t.Errorf("a config with no repository workflow reads as one:\n%s", yaml)
		}
	}
	// A repository that names no git provider still has a workflow, so the
	// answer is yes: the config names a job, and CredentialsJobAccounts' refusal
	// about the provider is a different state.
	noProvider := parseLC(t, credentialsBudgetYAML+"repos:\n  acme/sandbox: { workflows: [web] }\n")
	if !CredentialsNamesRepositoryJob(noProvider) {
		t.Error("a repository with a workflow but no provider reads as no repository job")
	}
}

// CredentialsReviewJobAccounts is the review class's admitted set as the
// service's environment carries it (FUGARO_REVIEW_JOB_ACCOUNTS), and it is
// read off the deployment's own derivation rather than spelled a second time:
// one row per review job ProjectReviewJobs creates, the (profile, provider,
// account) triple the variant's job name and service account are hashed from.
// The account is the policy's spelling and never the empty string the job
// axis uses for a profile's no-account job, because it is the name the
// service's own pairing looks a review call up by
// (credsvc.ReviewJobAccount.Account) and a service configured with an empty
// one refuses to bind a port at all.
//
// This is the half PR #1915's finding is about: the class's code is on main,
// the variants deploy, and a deployment that carries the coding table alone
// admits no review caller — so every review launch is refused by a service
// that looks healthy. The claim is the pair below, not one side of it: the
// rows are the variants' own triples, so the accounts this service admits are
// the accounts the deployment runs.
//
// Mutations (each run and restored): deriving the rows from ProjectJobs
// instead of ProjectReviewJobs names the coding jobs and their empty accounts
// rather than the variants, and carrying Account as "" drops the account the
// service pairs a review call by. Both fail the first assertion, so neither
// reaches a deployment as a service that binds and refuses every review.
func TestCredentialsReviewJobAccountsDerivesTheReviewVariants(t *testing.T) {
	// An installation that names no profile deploys no project job and so no
	// variant: no rows, and no error. The empty review set is the fail-closed
	// state — a service that admits no review caller — and not the refusal
	// the coding table's own empty case is.
	plain := credentialsLC(t)
	if got, err := CredentialsReviewJobAccounts(plain); err != nil || got != nil {
		t.Errorf("CredentialsReviewJobAccounts of an installation with no profile = %v, %v, want none and no error: it deploys no review job, and the service that admits no review caller is the fail-closed state", got, err)
	}
	// ... and the spec the stage writes leaves the key out for it, so an
	// installation that deploys no variant writes the document it wrote
	// before this field existed.
	image := "us-east5-docker.pkg.dev/proj-1234/fugaro-ghcr/dimipaun/fugaro-credentials:1.2.3@sha256:" + strings.Repeat("ab", 32)
	svc, err := Credentials(plain, image, nil)
	if err != nil {
		t.Fatal(err)
	}
	if svc.ReviewJobAccounts != nil {
		t.Errorf("credentials_service.review_job_accounts = %+v, want none for an installation with no profile", svc.ReviewJobAccounts)
	}
	doc, err := json.Marshal(svc)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(doc), "review_job_accounts") {
		t.Errorf("the opt-in's document carries review_job_accounts for an installation with no profile:\n%s", doc)
	}

	// A config with two profiles on the account axis: one serving no Claude
	// account (its job's account segment is empty) and one serving a named
	// account beside the default one, which the axis writes as the empty
	// string and the admissions spell config.DefaultClaudeAccount.
	lc := parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+credentialsBudgetLC+projectAccountLCBlock)
	variants, err := ProjectReviewJobs(lc, "fugaro-runs-proj-1234", false)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := CredentialsReviewJobAccounts(lc)
	if err != nil {
		t.Fatal(err)
	}
	want := []CredentialsReviewJob{
		{Profile: "apikey", Provider: "github", Account: config.DefaultClaudeAccount},
		{Profile: "standard", Provider: "github", Account: "acme-personal"},
		{Profile: "standard", Provider: "github", Account: config.DefaultClaudeAccount},
	}
	if !slices.Equal(rows, want) {
		t.Fatalf("CredentialsReviewJobAccounts = %+v, want %+v (one row per review variant, the account as the admissions spell it, sorted)", rows, want)
	}
	// The rows are the deployment's own set, and every row is a variant that
	// exists: a row naming a triple no job was created for is an account the
	// service admits and nothing ever calls as, and a variant with no row is
	// the review job that is refused.
	deployed := make([]CredentialsReviewJob, 0, len(variants))
	for _, v := range variants {
		deployed = append(deployed, CredentialsReviewJob{Profile: v.Profile, Provider: v.Provider, Account: v.Account})
	}
	slices.SortFunc(deployed, func(a, b CredentialsReviewJob) int {
		if c := strings.Compare(a.Profile, b.Profile); c != 0 {
			return c
		}
		if c := strings.Compare(a.Provider, b.Provider); c != 0 {
			return c
		}
		return strings.Compare(a.Account, b.Account)
	})
	if !slices.Equal(rows, deployed) {
		t.Errorf("the review set %+v is not the set of review jobs the deployment creates %+v: the accounts the service admits must be the accounts the deployer ran", rows, deployed)
	}
	for _, r := range rows {
		if r.Profile == "" || r.Provider == "" || r.Account == "" {
			t.Errorf("the row %+v leaves a field empty: the service derives a review job's account from the triple and serves a call by the account it names, and a row missing either is one it refuses at start-up", r)
		}
	}
	// And the spec carries them, under the key the module reads
	// (review_job_accounts, credentials.tf's FUGARO_REVIEW_JOB_ACCOUNTS): the
	// builder filling a field the stage then drops is a service that still
	// admits no review caller.
	svc, err = Credentials(lc, image, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(svc.ReviewJobAccounts, want) {
		t.Errorf("credentials_service.review_job_accounts = %+v, want the derived rows %+v", svc.ReviewJobAccounts, want)
	}
	doc, err = json.Marshal(svc)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doc), `"review_job_accounts":[{"profile":"apikey"`) {
		t.Errorf("the opt-in's document does not carry the rows under review_job_accounts:\n%s", doc)
	}
}

// TestCredentialsReviewJobAccountsCarryTheImplicitJob is the implicit default
// review job (the owner's requirement of 2026-11-13) on the OTHER side of the
// same claim: the rows this deployment writes into the credentials service's
// review table are the accounts the service admits, and a job whose row is
// missing is a review the service refuses the moment its reviewer calls — the
// failure internal/credsvc's own equality test
// (TestReviewAccountsAreTheNamesProjectJobsDeploys) exists to prevent, one step
// before it: where that one compares the service's derivation with the
// deployer's set, this one holds the deployment's own table to the rows the
// derivation has to grow for piece 2 of C1.
//
// The fixture records a repository of each provider, so there is one job per
// provider (plan task RJ8, finding F6): the table is the whole set of them, in
// the order the deployment writes it — (profile, provider, account), so
// bitbucket before github. The rows are named once (implicitReviewRowOf), so
// the two sides cannot drift apart by a spelling: the test asserts the table
// this run writes is exactly those rows for a project that has nothing else, and
// that the job each row names is the job ProjectReviewJobs deploys — under the
// same name the service derives a review's caller account from
// (credsvc.ReviewServiceAccountID over the (profile, provider, account) triple).
func TestCredentialsReviewJobAccountsCarryTheImplicitJob(t *testing.T) {
	lc := parseLC(t, implicitReviewLC())
	want := []CredentialsReviewJob{implicitReviewRowOf(bitbucketProvider), implicitReviewRowOf(githubProvider)}
	rows, err := CredentialsReviewJobAccounts(lc)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rows, want) {
		t.Fatalf("CredentialsReviewJobAccounts = %+v, want %+v: the implicit default review job is one variant like any other, and the account the service admits a review caller by is its row", rows, want)
	}
	jobs, err := ProjectReviewJobs(lc, "fugaro-runs-proj-1234", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range want {
		job, ok := jobs[credsvc.ReviewJobName(row.Profile, row.Provider, row.Account)]
		if !ok {
			t.Fatalf("the deployment built %v, and the row %+v names a job nothing created: the service would admit an account no review ever runs as", sortedJobNames(jobs), row)
		}
		if got, want := job.ServiceAccount.AccountID, credsvc.ReviewServiceAccountID(row.Profile, row.Provider, row.Account); got != want {
			t.Errorf("the account %s runs the job the row %+v names, and the service admits %s: a review caller is admitted by the account its job runs as", got, row, want)
		}
	}
	// And the spec carries them, under the key the module reads — the builder
	// filling a field the stage then drops is the failure the test above is
	// about, and this is the same claim for these rows.
	image := "us-east5-docker.pkg.dev/proj-1234/fugaro-ghcr/dimipaun/fugaro-credentials:1.2.3@sha256:" + strings.Repeat("ab", 32)
	svc, err := Credentials(lc, image, nil)
	if err != nil {
		// Credentials is the stage's own builder and refuses an installation
		// whose config names no budget block: the fixture is the job's, and
		// this half needs the service's two Firebase facts (credentialsLC's
		// budget block) to be read at all.
		t.Fatal(err)
	}
	if !slices.Equal(svc.ReviewJobAccounts, want) {
		t.Errorf("credentials_service.review_job_accounts = %+v, want the implicit rows %+v", svc.ReviewJobAccounts, want)
	}
}

// CredentialsSharedJobAccounts is the shared coding class's table: one row per
// (profile, provider, account) the installation deploys a SHARED project job
// under, each with the repositories that job may serve. The service admits a
// shared caller by that triple (B5.1) and binds its clone to the row's
// repositories; a caller it has no row for falls through to the
// per-repository table and comes back unverified_job_identity — which on a
// shared job is every clone, the per-repository table holding no triple for a
// job whose account serves one profile's whole admitted set (Check 580's 403).
//
// The empty case is the installation that names no profile, and deliberately
// NOT "an installation that names no shared profile": every kind of
// config.Providers is answered by SharedJobProvider today, so the two are the
// same installation. The test with the gate below pins that the shared set is
// that predicate, and not a second list that could drift from the jobs the
// deployment actually builds.
//
// Mutations (each run and restored): taking the SharedJobProvider gate out
// admits a row for a provider the deployment builds no job for, and the
// closed-set assertion below fails on it; deriving the rows from ProjectJobs
// instead of from lc.Profiles loses a carried profile the deployment skipped
// this round, which no assertion here would see (the job exists beside the
// row either way) — it is the carry that needs the walk.
func TestCredentialsSharedJobAccountsDerivesTheSharedJobs(t *testing.T) {
	// An installation that names no profile deploys no shared project job and
	// has no row: none, and no error. The empty set is the fail-closed state —
	// a service that admits no shared caller — and, on the wire, the absence
	// of the member, so an installation with no shared job writes the
	// credentials_service key it wrote before this field existed and the
	// module renders no FUGARO_SHARED_JOB_ACCOUNTS for it.
	plain := credentialsLC(t)
	if got, err := CredentialsSharedJobAccounts(plain); err != nil || got != nil {
		t.Errorf("CredentialsSharedJobAccounts of an installation with no profile = %v, %v, want none and no error: it deploys no shared project job, and a service that admits no shared caller is the fail-closed state", got, err)
	}
	image := "us-east5-docker.pkg.dev/proj-1234/fugaro-ghcr/dimipaun/fugaro-credentials:1.2.3@sha256:" + strings.Repeat("ab", 32)
	plainSvc, err := Credentials(plain, image, nil)
	if err != nil {
		t.Fatal(err)
	}
	if plainSvc.SharedJobAccounts != nil {
		t.Errorf("credentials_service.shared_job_accounts = %+v, want none for an installation with no profile", plainSvc.SharedJobAccounts)
	}
	plainDoc, err := json.Marshal(plainSvc)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plainDoc), "shared_job_accounts") {
		t.Errorf("the opt-in's document carries shared_job_accounts for an installation with no profile:\n%s", plainDoc)
	}

	// A config with two profiles on GitHub: apikey, which names no allow_repos,
	// and standard, which names one and holds a named Claude account beside its
	// default. The default account is the axis's own empty string — never the
	// review table's "default", which is a different axis's spelling of a
	// different job — and the repositories are the profile's own allow_repos
	// verbatim, patterns kept, because that is what the service matches a
	// caller's repository against. apikey names none, so its row takes the
	// repositories this installation records for GitHub, canonicalised.
	lc := parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+credentialsBudgetLC+projectAccountLCBlock)
	rows, err := CredentialsSharedJobAccounts(lc)
	if err != nil {
		t.Fatal(err)
	}
	want := []CredentialsSharedJob{
		{Profile: "apikey", Provider: "github", Account: "", Repos: []string{"github/acme/webapp"}},
		{Profile: "standard", Provider: "github", Account: "", Repos: []string{"github/acme/webapp"}},
		{Profile: "standard", Provider: "github", Account: "acme-personal", Repos: []string{"github/acme/webapp"}},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("CredentialsSharedJobAccounts = %+v, want %+v (one row per shared project job's triple, sorted, each with the repositories it may serve)", rows, want)
	}
	// The rows are the deployment's own set, both ways round: a row naming a
	// triple no job was created for admits an account nothing ever calls as,
	// and a shared job with no row is that job's every caller refused
	// unverified_job_identity. Neither half is visible from the other, which is
	// why this test holds both.
	jobs, err := ProjectJobs(lc, "fugaro-runs-proj-1234", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		job, ok := jobs[gcp.ProjectJobName(row.Profile, row.Provider, row.Account)]
		if !ok {
			t.Fatalf("the deployment built %v, and the row %+v names a job nothing created: the service would admit an account no shared job runs as", sortedJobNames(jobs), row)
		}
		if got, want := job.ServiceAccount.AccountID, gcp.ProjectServiceAccountID(row.Profile, row.Provider, row.Account); got != want {
			t.Errorf("the account %s runs the job the row %+v names, and the service admits %s: a shared caller is admitted by the account its job runs as", got, row, want)
		}
	}
	for _, j := range jobs {
		if !slices.ContainsFunc(rows, func(r CredentialsSharedJob) bool {
			return r.Profile == j.Profile && r.Provider == j.Provider && r.Account == j.Account
		}) {
			t.Errorf("the deployment builds %s (%s, %s, %q) and no row carries its triple: that job's every caller falls through to the per-repository table and is refused unverified_job_identity", j.Job, j.Profile, j.Provider, j.Account)
		}
	}
	// And the tfvars carry them, under the key the module reads. The
	// credentials_service object type is declared twice — in the module and in
	// the installation root's own variables.tf, which is what the document
	// decodes against — and an attribute the root's copy is missing is dropped
	// in silence, so this is asserted on what InstallationVars really writes.
	svc, err := Credentials(lc, image, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(svc.SharedJobAccounts, want) {
		t.Errorf("credentials_service.shared_job_accounts = %+v, want %+v", svc.SharedJobAccounts, want)
	}
	s, err := Installation(lc, InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s.CredentialsService = &svc
	data, err := InstallationVars(s)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		CredentialsService *CredentialsServiceSpec `json:"credentials_service"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.CredentialsService == nil || !reflect.DeepEqual(doc.CredentialsService.SharedJobAccounts, want) {
		t.Errorf("the tfvars' credentials_service.shared_job_accounts = %+v, want %+v:\n%s", doc.CredentialsService, want, data)
	}

	// The Bitbucket path is the one Check 580's 403 came back on, and the
	// provider on a row is the profile's own: the shared table serves whatever
	// provider the profile names, and the repositories are that provider's.
	bb := parseLC(t, m4LocalConfig+m5Additions+credentialsBudgetLC+bitbucketProjectLC)
	rows, err = CredentialsSharedJobAccounts(bb)
	if err != nil {
		t.Fatal(err)
	}
	wantBB := []CredentialsSharedJob{
		{Profile: "standard", Provider: "bitbucket", Account: "", Repos: []string{"bitbucket/acme/sandbox"}},
	}
	if !reflect.DeepEqual(rows, wantBB) {
		t.Errorf("CredentialsSharedJobAccounts of a Bitbucket project = %+v, want %+v: a shared job's provider and repositories are its profile's", rows, wantBB)
	}
	// The gate is SharedJobProvider, the same predicate the deployment skips a
	// profile with: a provider whose path is not admitted deploys no shared job,
	// and the service must carry no row for one. Both providers are admitted
	// today, so this is the only way to see the gate at all — and it is why the
	// empty case above is an installation with no profile rather than one whose
	// profiles are all "not shared".
	admitSharedJobProviders(t, "github")
	rows, err = CredentialsSharedJobAccounts(bb)
	if err != nil {
		t.Fatal(err)
	}
	if rows != nil {
		t.Errorf("CredentialsSharedJobAccounts = %+v with only github admitted, want none: the installation builds no shared Bitbucket job, and a row for one admits an account nothing calls as", rows)
	}
}

// credentialsBudgetYAML is the local config of an installation with a
// Firebase backend and no repository yet: the budget block the service's two
// Firebase facts come from, ready to have repos: appended to it.
const credentialsBudgetYAML = `version: 1
name: aurora
gcp_project: proj-1234
region: us-east5
runs_bucket: fugaro-runs-proj-1234
registry: us-east5-docker.pkg.dev/proj-1234/fugaro
user: test@example.com
budget: {mode: observe, per_run_usd: 5, firebase_project: ` + credentialsFP + `, rtdb_url: "https://` + credentialsFP + `-default-rtdb.firebaseio.com"}
`

// Credentials refuses an installation whose config names no Firebase project
// and database: the service reads the installation's own database and refuses
// to bind a port without one (C1.14), so writing the key with the two facts
// empty would deploy a revision that cannot serve.
func TestCredentialsRefusesWithoutTheFirebaseFacts(t *testing.T) {
	lc := parseLC(t, m4LocalConfig+m5Additions)
	image := "us-east5-docker.pkg.dev/proj-1234/fugaro-ghcr/dimipaun/fugaro-credentials:1.2.3@sha256:" + strings.Repeat("ab", 32)
	if _, err := Credentials(lc, image, nil); err == nil || !strings.Contains(err.Error(), "budget.firebase_project") {
		t.Errorf("Credentials without a Firebase project and database = %v, want a refusal naming budget.firebase_project and budget.rtdb_url", err)
	}
	// A database URL that is not one: refused by name here too. The local
	// config's own parse rule already rejects this shape (so the fixture is
	// built by hand rather than through parseLC), and this second check is
	// what a config that reached the stage another way still has to pass.
	lc = credentialsLC(t)
	lc.Budget.RTDBURL = "aurora-fp-default-rtdb.firebaseio.com"
	if _, err := Credentials(lc, image, nil); err == nil || !strings.Contains(err.Error(), "budget.rtdb_url") {
		t.Errorf("Credentials with a database URL that is not one = %v, want a refusal naming budget.rtdb_url", err)
	}
}

// TestCredentialsRefusesAnImageThatIsNotADigest: the stage's own half of the
// module's image rule (variables.tf's validation, and why it is a security
// rule rather than a preference: every operator holds
// roles/artifactregistry.writer on the registry the image comes from, and
// this service runs as the account that reads every credential in the
// bundle). A tag is refused here, before a tfvars is written, so the plan
// never sees one; a digest with a tag BESIDE it is what the stage writes and
// is admitted (mirror.RemoteRef's form, tf.cover's own case).
func TestCredentialsRefusesAnImageThatIsNotADigest(t *testing.T) {
	lc := credentialsLC(t)
	digest := "@sha256:" + strings.Repeat("ab", 32)
	reg := "us-east5-docker.pkg.dev/proj-1234/"
	for image, ok := range map[string]bool{
		reg + "fugaro-ghcr/dimipaun/fugaro-credentials:1.2.3" + digest:            true,
		reg + "fugaro-base/fugaro-credentials" + digest:                           true,
		reg + "fugaro-base/fugaro-credentials:latest":                             false,
		reg + "fugaro-ghcr/dimipaun/fugaro-credentials:1.2.3":                     false,
		reg + "fugaro-base/fugaro-credentials@sha256:" + strings.Repeat("AB", 32): false, // upper case is not a digest
		"": false,
	} {
		svc, err := Credentials(lc, image, nil)
		switch {
		case ok && err != nil:
			t.Errorf("Credentials(%q) = %v, want it admitted", image, err)
		case ok && !strings.Contains(svc.Image, "@sha256:"):
			t.Errorf("Credentials(%q) lost the digest: %q", image, svc.Image)
		case !ok && err == nil:
			t.Errorf("Credentials(%q) was admitted; it is not pinned by digest", image)
		case !ok && !strings.Contains(err.Error(), "@sha256:"):
			t.Errorf("the refusal of %q does not say what is missing: %v", image, err)
		}
	}
}

// TestCredentialsVerifierAccountsFollowTheKeepRule is the writer's half of the
// one rule both writers apply (C3.9g1, localcfg's VerifierAccountsEffective,
// D1075): the configuration's own list when it states one — an explicit empty
// one included, which is how the verify route is turned off on purpose — and
// the published node's, which the caller reads and this writer cannot,
// otherwise. A list that was written is written as it is, and the empty one is
// written as a PRESENT empty array: an absent member is no longer "no verifier"
// but the module's own default — the verifier account the same apply creates
// (CSR14) — so an owner's `[]` that reached the module as an absent member
// would admit the account they cleared. The last case is the one where nothing
// anywhere names a verifier: no entry at all, which is the state the default
// is for.
func TestCredentialsVerifierAccountsFollowTheKeepRule(t *testing.T) {
	image := "us-east5-docker.pkg.dev/proj-1234/fugaro-ghcr/dimipaun/fugaro-credentials:1.2.3@sha256:" + strings.Repeat("ab", 32)
	published := []string{"person-1@example.com"}
	for _, tc := range []struct {
		name string
		// own is the configuration's field, which is a pointer so that the
		// written empty list is a value of its own rather than an absent key.
		own       *[]string
		published []string
		// want nil is the member absent from the tfvars, which is the only
		// state the module's own verifier account is the default in.
		want []string
	}{
		{"a config silent about the list keeps the published one", nil, published, published},
		{"a config that states one writes it", &[]string{"person-2@example.com"}, published, []string{"person-2@example.com"}},
		{"an explicit empty list is written as a present empty array", &[]string{}, published, []string{}},
		{"a config silent and a node that names none writes no entry", nil, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lc := credentialsLC(t)
			lc.VerifierAccounts = tc.own
			svc, err := Credentials(lc, image, tc.published)
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case tc.want == nil && svc.VerifierAccounts != nil:
				t.Errorf("VerifierAccounts = %v, want no entry: the module's own verifier account is the default, and a list written here would be one it is never added to", *svc.VerifierAccounts)
			case tc.want != nil && svc.VerifierAccounts == nil:
				t.Errorf("VerifierAccounts = nil, want %v written: nil omits the key, which the module reads as its own default", tc.want)
			case tc.want != nil && !slices.Equal(*svc.VerifierAccounts, tc.want):
				t.Errorf("VerifierAccounts = %v, want %v", *svc.VerifierAccounts, tc.want)
			}
			data, err := json.Marshal(svc)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(data), "verifier_accounts"); got != (tc.want != nil) {
				t.Errorf("the tfvars carry verifier_accounts = %v, want %v:\n%s", got, tc.want != nil, data)
			}
			// A present member is a JSON array, empty one included: a bare
			// string is refused by the module's own caller.
			if tc.want != nil && !strings.Contains(string(data), `"verifier_accounts":[`) {
				t.Errorf("verifier_accounts is not written as an array:\n%s", data)
			}
		})
	}
}

// The installation spec carries the launchers' condition exactly as
// gcp.LauncherBucketCondition spells it, for the spec's own runs bucket.
func TestInstallationSpecCarriesTheLauncherCondition(t *testing.T) {
	spec := installationSpec(t)
	want := Condition{Title: gcp.LauncherBucketConditionTitle, Expression: gcp.LauncherBucketCondition(spec.RunsBucket)}
	if spec.LauncherBucketCondition != want {
		t.Fatalf("launcher condition = %+v, want %+v", spec.LauncherBucketCondition, want)
	}
	data, err := InstallationVars(spec)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		C Condition `json:"launcher_bucket_condition"`
	}
	if err := json.Unmarshal(data, &doc); err != nil || doc.C != want {
		t.Fatalf("tfvars launcher_bucket_condition = %+v (%v), want %+v", doc.C, err, want)
	}
}

// The remote repository's name travels to the installation root with the
// other registry names: the module's own validation names it (variables.tf
// lists each registry ID one by one, so a new one is unvalidated until it
// is listed), and every reader of the pin reads it from the installation's
// outputs (design §3.1, §5.3).
func TestInstallationNamesCarryTheRemoteRepository(t *testing.T) {
	spec := installationSpec(t)
	if spec.Names.GhcrRegistry != GhcrRegistry {
		t.Fatalf("names.ghcr_registry = %q, want %q", spec.Names.GhcrRegistry, GhcrRegistry)
	}
	if GhcrRegistry != "fugaro-ghcr" {
		t.Errorf("GhcrRegistry = %q, want fugaro-ghcr: it must satisfy cover.go's repoID and be a registry ID the module validates", GhcrRegistry)
	}
	data, err := InstallationVars(spec)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Names struct {
			GhcrRegistry string `json:"ghcr_registry"`
		} `json:"names"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Names.GhcrRegistry != GhcrRegistry {
		t.Errorf("tfvars names.ghcr_registry = %q, want %q", doc.Names.GhcrRegistry, GhcrRegistry)
	}
}

func TestDecodeOutputs(t *testing.T) {
	raw := map[string]json.RawMessage{
		"runs_bucket":               json.RawMessage(`"fugaro-runs-proj-1234"`),
		"registry_host":             json.RawMessage(`"us-east5-docker.pkg.dev/proj-1234"`),
		"base_registry":             json.RawMessage(`"fugaro-base"`),
		"ghcr_registry":             json.RawMessage(`"fugaro-ghcr"`),
		"legacy_registry":           json.RawMessage(`null`),
		"scheduler_service_account": json.RawMessage(`"fugaro-scheduler@proj-1234.iam.gserviceaccount.com"`),
		"role_ids":                  json.RawMessage(`{"launcher":"projects/proj-1234/roles/fugaroLauncher","job_runner":"projects/proj-1234/roles/fugaroJobRunner","build_submitter":"projects/proj-1234/roles/fugaroBuildSubmitter","tag_mover":"projects/proj-1234/roles/fugaroTagMover"}`),
		"launchers":                 json.RawMessage(`["user:a@example.com"]`),
		"operators":                 json.RawMessage(`[]`),
		"log_view":                  json.RawMessage(`"projects/proj-1234/locations/global/buckets/fugaro/views/fugaro-runs"`),
		"registry_cleanup_dry_run":  json.RawMessage(`true`),
	}
	o, err := DecodeOutputs(raw)
	if err != nil {
		t.Fatal(err)
	}
	if o.RunsBucket != "fugaro-runs-proj-1234" || o.LegacyRegistry != "" || o.RoleIDs.JobRunner != "projects/proj-1234/roles/fugaroJobRunner" ||
		o.GhcrRegistry != GhcrRegistry ||
		o.RoleIDs.TagMover != "projects/proj-1234/roles/fugaroTagMover" ||
		!slices.Equal(o.Launchers, []string{"user:a@example.com"}) || o.LogView == "" || o.RegistryCleanupDryRun == nil || !*o.RegistryCleanupDryRun {
		t.Fatalf("outputs = %+v", o)
	}
	if _, err := DecodeOutputs(map[string]json.RawMessage{"runs_bucket": json.RawMessage(`42`)}); err == nil {
		t.Error("an output of the wrong type decoded")
	}
	if _, err := DecodeOutputs(map[string]json.RawMessage{}); err == nil {
		t.Error("no outputs (an empty state) decoded as an installation")
	}
}

func TestCountPlan(t *testing.T) {
	p := &tf.Plan{ResourceChanges: []tf.ResourceChange{
		{Address: "a", Change: tf.Change{Actions: []string{"no-op"}, Importing: &tf.Importing{ID: "x"}}},
		{Address: "b", Change: tf.Change{Actions: []string{"update"}, Importing: &tf.Importing{ID: "y"}}},
		{Address: "c", Change: tf.Change{Actions: []string{"create"}}},
		{Address: "d", Change: tf.Change{Actions: []string{"update"}}},
		{Address: "e", Change: tf.Change{Actions: []string{"delete"}}},
		{Address: "f", Change: tf.Change{Actions: []string{"delete", "create"}}},
		{Address: "g", Change: tf.Change{Actions: []string{"no-op"}}},
	}}
	got := CountPlan(p)
	want := PlanCounts{Imports: 2, Creates: 1, Updates: 2, Deletes: 1, Replaces: 1}
	if got != want {
		t.Fatalf("counts = %+v, want %+v", got, want)
	}
	if s := got.String(); s != "2 imports, 1 creates, 2 updates, 1 deletes, 1 replaces" {
		t.Errorf("String() = %q", s)
	}
	if s := (PlanCounts{Creates: 3}).String(); s != "0 imports, 3 creates, 0 updates" {
		t.Errorf("String() = %q", s)
	}
}

func TestAdoptsRunsBucket(t *testing.T) {
	im := Imports{List: []Import{newImport(importBaseRegistry, "proj-1234", "us-east5", "", BaseRegistry)}}
	if im.AdoptsRunsBucket() {
		t.Fatal("adopts the runs bucket without its import")
	}
	im.List = append(im.List, newImport(importRunsBucket, "proj-1234", "us-east5", "", "fugaro-runs-proj-1234"))
	if !im.AdoptsRunsBucket() {
		t.Fatal("the runs bucket's import is not seen")
	}
}

// A refused delete of something only flags declare says which flags keep it.
func TestDeleteHints(t *testing.T) {
	p := &tf.Plan{ResourceChanges: []tf.ResourceChange{
		{Address: "module.installation.google_billing_budget.this[0]", Change: tf.Change{Actions: []string{"delete"}}},
		{Address: "module.installation.data.google_project.this[0]", Change: tf.Change{Actions: []string{"delete"}}},
		{Address: "module.installation.google_monitoring_alert_policy.image[\"check\"]", Change: tf.Change{Actions: []string{"delete"}}},
		{Address: "module.installation.google_monitoring_notification_channel.email[0]", Change: tf.Change{Actions: []string{"delete"}}},
		{Address: `module.installation.google_project_iam_member.launcher["user:a@example.com"]`, Change: tf.Change{Actions: []string{"delete"}}},
		{Address: "module.installation.google_storage_bucket.runs", Change: tf.Change{Actions: []string{"update"}}},
	}}
	hints := DeleteHints(p, nil)
	if len(hints) != 3 || !strings.Contains(hints[0], "--budget, --budget-currency and --billing-account") ||
		!strings.Contains(hints[1], "--alert-email") || !strings.Contains(hints[2], "--operator") {
		t.Fatalf("hints = %q", hints)
	}
	if hints := DeleteHints(p, []string{"module.installation.google_billing_budget.this[0]"}); len(hints) != 2 {
		t.Fatalf("an allowed delete still hinted: %q", hints)
	}
}

// An API only the local config or the budget flags declare, planned away,
// says where each comes from. The Billing Budgets API is named with the flags
// that declare one AND with the alert an installation already holds, which is
// what keeps it through a run that passes no budget flag at all (the carry,
// R5 and R7 of docs/managed-flag-ergonomics) — the flags alone would send a
// reader to re-pass a trio the run did not need.
func TestDeleteHintsAPIs(t *testing.T) {
	p := &tf.Plan{ResourceChanges: []tf.ResourceChange{
		{Address: `module.installation.google_project_service.this["aiplatform.googleapis.com"]`, Change: tf.Change{Actions: []string{"delete"}}},
		{Address: `module.installation.google_project_service.this["billingbudgets.googleapis.com"]`, Change: tf.Change{Actions: []string{"delete"}}},
	}}
	hints := DeleteHints(p, nil)
	if len(hints) != 1 {
		t.Fatalf("hints = %q, want one about the APIs", hints)
	}
	for _, want := range []string{"Vertex AI", "repos.<repo>.vertex", "fugaro update", "--budget", "the alert the installation already holds"} {
		if !strings.Contains(hints[0], want) {
			t.Errorf("the APIs' hint lacks %q: %q", want, hints[0])
		}
	}
	if strings.Contains(hints[0], "pass them again") {
		t.Errorf("the APIs' hint still tells the reader to pass the budget flags again, which the carry made unnecessary: %q", hints[0])
	}
}

// managed_deployer_scoped is left out of the tfvars unless the installation
// opts in, so a default installation's tfvars are the same bytes as before the
// variable existed and its plan has no scoped deployer role or binding (0.10.0
// gates the seven of each off: deploy/terraform/gcp/modules/installation/
// deployer.tf). The opt-in writes the key, which must be a variable of the
// installation root.
func TestInstallationManagedDeployerScopedIsOptIn(t *testing.T) {
	lc := parseLC(t, m4LocalConfig+m5Additions)
	s, err := Installation(lc, InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := InstallationVars(s)
	if strings.Contains(string(data), "managed_deployer_scoped") {
		t.Errorf("the default tfvars name managed_deployer_scoped:\n%s", data)
	}
	s, err = Installation(lc, InstallOptions{ManagedDeployerScoped: true})
	if err != nil {
		t.Fatal(err)
	}
	data, _ = InstallationVars(s)
	if !slices.Contains(jsonKeys(t, data), "managed_deployer_scoped") || !strings.Contains(string(data), `"managed_deployer_scoped": true`) {
		t.Errorf("the opt-in's tfvars do not set managed_deployer_scoped to true:\n%s", data)
	}
	if _, ok := rootVariables(t)["managed_deployer_scoped"]; !ok {
		t.Error("managed_deployer_scoped is not a variable of the installation root")
	}
}
