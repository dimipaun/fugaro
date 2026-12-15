package infra

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// The credentials service's three job tables are members this side composes out
// of the local config (CredentialsJobAccounts, CredentialsReviewJobAccounts and
// CredentialsSharedJobAccounts) and that the deploy is the only other writer of
// (Credentials). A machine whose config names FEWER repositories or profiles than
// the installation carries must never write a table that drops a row: a row a
// refresh dropped is a job that still holds roles/run.invoker on the service and
// is refused by it whole (CredentialsJobAccounts' own comment — Check 580's 403).
// RefreshCredentialsServiceJobAccounts therefore unions each table with the rows
// the document already carries and sorts it (D3472); the tests here pin the
// shared table's three properties, one per acceptance bullet.

// undeclaredRowsDoc is a tfvars document declaring the given project-job names
// and carrying the given shared and review rows, for the two
// ForgetUndeclaredJobRows tests: the two legacy axes are declared by name,
// exactly as the installation root's document declares them (DeclaredProjectJobs
// reads the maps' keys), and the rows are the credentials service's own two
// tables.
func undeclaredRowsDoc(t *testing.T, shared []CredentialsSharedJob, review []CredentialsReviewJob, declaredJobs []CredentialsSharedJob, declaredReview []CredentialsReviewJob) []byte {
	t.Helper()
	svc := credsVarsSpec()
	svc.SharedJobAccounts = shared
	svc.ReviewJobAccounts = review
	vars, err := SetCredentialsService([]byte(credsVarsDiscovered), svc)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(vars, &doc); err != nil {
		t.Fatal(err)
	}
	jobs := map[string]any{}
	for i, r := range declaredJobs {
		jobs[fmt.Sprint("job", i)] = map[string]any{"profile": r.Profile, "provider": r.Provider, "account": r.Account}
	}
	reviews := map[string]any{}
	for i, r := range declaredReview {
		reviews[fmt.Sprint("job", i)] = map[string]any{"profile": r.Profile, "provider": r.Provider, "account": r.Account}
	}
	doc[ProjectJobsKey] = jobs
	doc[ProjectReviewJobsKey] = reviews
	out, err := sortedJSON(doc)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestForgetUndeclaredJobRowsDropsSharedAndReviewRows is T1's red step: the
// filter holds the credentials service's two legacy tables to the document's
// declared jobs, dropping a shared or review row whose job the document does
// not name and returning it, so the caller can say what it dropped. A row for a
// job the installation no longer declares binds an account the service would
// admit while the job it names is gone (R1, J5b), and it is the row that keeps
// a retired job's account in the service's environment for the installation's
// lifetime (CR7, CR11).
func TestForgetUndeclaredJobRowsDropsSharedAndReviewRows(t *testing.T) {
	keptShared := CredentialsSharedJob{Profile: "standard", Provider: "github", Account: "", Repos: []string{"github/acme/webapp"}}
	goneShared := CredentialsSharedJob{Profile: "gone", Provider: "github", Account: "", Repos: []string{"github/acme/old"}}
	keptReview := CredentialsReviewJob{Profile: "standard", Provider: "github", Account: config.DefaultClaudeAccount}
	goneReview := CredentialsReviewJob{Profile: "gone", Provider: "github", Account: config.DefaultClaudeAccount}
	vars := undeclaredRowsDoc(t,
		[]CredentialsSharedJob{keptShared, goneShared},
		[]CredentialsReviewJob{keptReview, goneReview},
		[]CredentialsSharedJob{keptShared}, []CredentialsReviewJob{keptReview})
	out, droppedShared, droppedReview, err := ForgetUndeclaredJobRows(vars)
	if err != nil {
		t.Fatal(err)
	}
	if want := []CredentialsSharedJob{goneShared}; !reflect.DeepEqual(droppedShared, want) {
		t.Errorf("the filter returned the shared rows it dropped as %+v, want %+v", droppedShared, want)
	}
	if want := []CredentialsReviewJob{goneReview}; !reflect.DeepEqual(droppedReview, want) {
		t.Errorf("the filter returned the review rows it dropped as %+v, want %+v", droppedReview, want)
	}
	var doc struct {
		CredentialsService *CredentialsServiceSpec `json:"credentials_service"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("the result is not a tfvars document: %v\n%s", err, out)
	}
	if have := doc.CredentialsService.SharedJobAccounts; !reflect.DeepEqual(have, []CredentialsSharedJob{keptShared}) {
		t.Errorf("the shared table after the filter = %+v, want only the declared row %+v: a row for a job the document does not declare is an account the service admits while the job is gone", have, keptShared)
	}
	if have := doc.CredentialsService.ReviewJobAccounts; !reflect.DeepEqual(have, []CredentialsReviewJob{keptReview}) {
		t.Errorf("the review table after the filter = %+v, want only the declared row %+v: a row for a job the document does not declare is an account the service admits while the job is gone", have, keptReview)
	}
}

// TestForgetUndeclaredJobRowsKeepsDeclaredOnes is the other half: a row whose
// job the document still declares is kept whole, so the filter drops a retired
// job's account and nothing else — the job a run in flight kept is carried back
// into the document and stays declared, and its row has to stay with it (R3).
// The document is returned byte for byte, which is what a run that retires
// nothing writes.
func TestForgetUndeclaredJobRowsKeepsDeclaredOnes(t *testing.T) {
	shared := []CredentialsSharedJob{
		{Profile: "apikey", Provider: "github", Account: "", Repos: []string{"github/acme/webapp"}},
		{Profile: "standard", Provider: "github", Account: "acme-personal", Repos: []string{"github/acme/webapp"}},
	}
	review := []CredentialsReviewJob{
		{Profile: "apikey", Provider: "github", Account: config.DefaultClaudeAccount},
		{Profile: "standard", Provider: "github", Account: config.DefaultClaudeAccount},
	}
	vars := undeclaredRowsDoc(t, shared, review, shared, review)
	out, droppedShared, droppedReview, err := ForgetUndeclaredJobRows(vars)
	if err != nil {
		t.Fatal(err)
	}
	if len(droppedShared) != 0 || len(droppedReview) != 0 {
		t.Errorf("the filter dropped rows of jobs the document declares: shared %+v, review %+v", droppedShared, droppedReview)
	}
	if string(out) != string(vars) {
		t.Errorf("a document whose every row's job is declared changed:\nwant %s\ngot  %s", vars, out)
	}
}

// TestUnreadListKeepsDeployedBlock pins the acceptance bullet the union's refusal
// rests on: a list the program cannot read is REFUSED rather than written
// around, and the caller (init_stages.go's writeCarriedCredentials) then keeps
// the block it found whole. Dropping the member would turn a document this build
// cannot parse into a table of none — a service that refuses every job of the
// installation — so the refusal is the fail-closed direction, exactly as
// CredentialsJobAccounts' own comment states for a config it cannot describe.
//
// Mutation (verified, run and restored): on an unreadable shared member, skip it
// and carry on (treat `svc["shared_job_accounts"]` as absent) — the refresh
// returns a document with the member dropped and this test fails on it.
func TestUnreadListKeepsDeployedBlock(t *testing.T) {
	lc := parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+credentialsBudgetLC+projectAccountLCBlock)
	svc := credsVarsSpec()
	vars, err := SetCredentialsService([]byte(credsVarsDiscovered), svc)
	if err != nil {
		t.Fatal(err)
	}
	// A member this program cannot read as rows, in a document that is otherwise
	// VALID JSON: the shape a future writer might leave, or one a hand edit
	// broke. Editing the member through the decoded document and re-rendering it
	// is what keeps the outer document parseable — replacing the opening bracket
	// in the bytes would leave the array's elements dangling and test the wrong
	// refusal (the whole file unreadable, not one member). The refresh refuses,
	// so the caller keeps the bytes it holds and the plan is written from that
	// block.
	var rawDoc map[string]any
	if err := json.Unmarshal(vars, &rawDoc); err != nil {
		t.Fatal(err)
	}
	rawDoc["credentials_service"].(map[string]any)["job_accounts"] = "none"
	broken, err := sortedJSON(rawDoc)
	if err != nil {
		t.Fatal(err)
	}
	out, err := RefreshCredentialsServiceJobAccounts(broken, lc)
	if err == nil {
		t.Fatalf("the refresh wrote a document around a job table it could not read:\n%s", out)
	}
	if !strings.Contains(err.Error(), "job_accounts") {
		t.Errorf("the refusal does not name the member it could not read: %v", err)
	}
	if out != nil {
		t.Errorf("a refused refresh returned bytes (%d) rather than leaving the caller's document alone: the block must be kept whole", len(out))
	}
	// The same member ABSENT is the ordinary case and is not refused: a block
	// from the release before this one renders no row, and the refresh
	// writes the ones this machine derives.
	without := credsVarsSpec()
	without.JobAccounts = nil
	withoutVars, err := SetCredentialsService([]byte(credsVarsDiscovered), without)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RefreshCredentialsServiceJobAccounts(withoutVars, lc); err != nil {
		t.Errorf("an absent job table must not be refused: %v", err)
	}
}

// hasDuplicate reports whether a sorted list carries the same value twice: the
// refresh must collapse a row carried twice onto the one identity it unions by.
func hasDuplicate(sorted []string) bool {
	for i := 1; i < len(sorted); i++ {
		if sorted[i] == sorted[i-1] {
			return true
		}
	}
	return false
}

// credentialsAppIDsLC is the local config the App ID table's two tests read:
// two GitHub repositories that record an App, one GitHub repository that
// records none, and one Bitbucket repository — the four states a row of the
// table can be derived from.
const credentialsAppIDsLC = `version: 3
name: aurora
gcp_project: proj-1234
region: us-east5
runs_bucket: fugaro-runs-proj-1234
registry: us-east5-docker.pkg.dev/proj-1234/fugaro
build: { service_account: fugaro-build@proj-1234.iam.gserviceaccount.com }
user: test@example.com
repos:
  acme/one: { provider: github, base_branch: main, workflows: [web], github_app_id: "111111" }
  acme/two: { provider: github, base_branch: main, workflows: [web], github_app_id: "222222" }
  acme/none: { provider: github, base_branch: main, workflows: [web] }
  acme/sand: { provider: bitbucket, base_branch: master, workflows: [web] }
budget: {mode: observe, per_run_usd: 5, firebase_project: aurora-fp, rtdb_url: "https://aurora-fp-default-rtdb.firebaseio.com"}
`

// The GitHub App ID table is the project's own record, read off the config
// (CredentialsGitHubAppIDs) rather than spelled a second time, and one row per
// GitHub repository that RECORDS an App: the Bitbucket repository and the
// GitHub one that records no ID are left out, because a row is the number a
// read mint is signed as and there is nothing to sign those as — the service
// refuses such a read by name, which is the fail-closed direction (D3813).
//
// Mutation (verified, run and restored): record the GitHub repository that
// carries no App ID (drop that half of the guard) and this fails naming
// acme/none. The two rows are asserted in order, so a writer that stops sorting
// them fails whenever the config's map yields another order.
func TestGitHubAppTableIsTheConfigsOwnRecord(t *testing.T) {
	lc := parseLC(t, credentialsAppIDsLC)
	got := CredentialsGitHubAppIDs(lc)
	want := []CredentialsGitHubApp{
		{Repo: "acme/one", AppID: "111111"},
		{Repo: "acme/two", AppID: "222222"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("CredentialsGitHubAppIDs = %+v, want %+v: one row per GitHub repository that records an App, sorted by repository", got, want)
	}
}

// RefreshCredentialsServiceGitHubAppIDs is the carry's writer of the table
// (D3813). The deploy is its only other writer and every installation that has
// the service carries a block written before this release, so without the
// refresh Config.RepoAppIDs stays empty and a person's read that names no App
// ID is refused at exactly the installations that have the service.
//
// It is a union, with the job tables' rule and one difference: a row for a
// repository this machine's config does not record is KEPT — so a teammate's
// narrower clone cannot take a teammate's App ID off the service and refuse
// every read that names none — while a repository this machine DOES record is
// written from the config. That is the App ID's own fact and not a job's: a
// person who corrects a repository's github_app_id expects the next update to
// deploy the correction, and the carried value is the wrong one, since it mints
// the read as an App that repository is not installed on.
//
// The rows are also asserted against Credentials' own answer for the same
// config, because the property that matters is that the two writers cannot
// drift: the block an installation carries after an update has to be the block
// the deploy would have written.
//
// Mutation (verified, run and restored): write the derived rows over the
// document's own instead of unioning (drop `merged`), and the acme/gone row
// vanishes and this fails on it; keep the carried row for a repository the
// config records instead of correcting it, and it fails on acme/two.
func TestRefreshCredentialsServiceGitHubAppIDsUnionsAndCorrects(t *testing.T) {
	lc := parseLC(t, credentialsAppIDsLC)
	deployed, err := Credentials(lc, credsVarsImage(), nil)
	if err != nil {
		t.Fatal(err)
	}
	svc := credsVarsSpec()
	svc.GitHubAppIDs = []CredentialsGitHubApp{
		// A row the deploy wrote when the repository was installed on another
		// App: the config has moved on since.
		{Repo: "acme/two", AppID: "999999"},
		// A repository this machine's config does not record at all.
		{Repo: "acme/gone", AppID: "333333"},
	}
	vars, err := SetCredentialsService([]byte(credsVarsDiscovered), svc)
	if err != nil {
		t.Fatal(err)
	}
	got, err := RefreshCredentialsServiceGitHubAppIDs(vars, lc)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		CredentialsService *CredentialsServiceSpec `json:"credentials_service"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("the result is not a tfvars document: %v\n%s", err, got)
	}
	if doc.CredentialsService == nil {
		t.Fatalf("credentials_service was dropped:\n%s", got)
	}
	want := []CredentialsGitHubApp{
		{Repo: "acme/gone", AppID: "333333"},
		{Repo: "acme/one", AppID: "111111"},
		{Repo: "acme/two", AppID: "222222"},
	}
	if !slices.Equal(doc.CredentialsService.GitHubAppIDs, want) {
		t.Errorf("github_app_ids after the refresh = %+v, want %+v: the row this machine does not record is kept, the one it does is corrected, and the one it derives is added", doc.CredentialsService.GitHubAppIDs, want)
	}
	if wantDeployed := []CredentialsGitHubApp{
		{Repo: "acme/one", AppID: "111111"},
		{Repo: "acme/two", AppID: "222222"},
	}; !slices.Equal(deployed.GitHubAppIDs, wantDeployed) {
		t.Errorf("Credentials' own table = %+v, want %+v: the deploy and the carry are one derivation", deployed.GitHubAppIDs, wantDeployed)
	}
	if wantDoc, have := credsVarsDoc(t, vars), credsVarsDoc(t, got); !mapsEqual(wantDoc, have) {
		t.Errorf("the document changed beyond the credentials_service key:\nwant %v\ngot  %v", wantDoc, have)
	}
	// And it converges: a second refresh of the same document is byte for byte
	// the same file, which is what an installation whose config has not changed
	// carries into its plan.
	again, err := RefreshCredentialsServiceGitHubAppIDs(got, lc)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(got) {
		t.Errorf("a second refresh changed the document:\nfirst  %s\nsecond %s", got, again)
	}
}

// A machine whose config records no GitHub App ID at all keeps every row the
// installation deployed, and that is the union's whole point one table over: a
// fresh checkout, or one that never ran `fugaro update --github-app-id`, would
// otherwise take the table off the service and refuse every read naming no App
// ID installation-wide. Only a document that carries no row either leaves the
// key out — the state the deploy's own write produces, where a written `[]`
// would be a new revision for no fact.
func TestRefreshCredentialsServiceGitHubAppIDsKeepsTheDeploymentsRows(t *testing.T) {
	narrow := parseLC(t, credentialsIdentityLC) // Bitbucket alone: no App ID anywhere
	svc := credsVarsSpec()
	svc.GitHubAppIDs = []CredentialsGitHubApp{{Repo: "acme/kept", AppID: "444444"}}
	vars, err := SetCredentialsService([]byte(credsVarsDiscovered), svc)
	if err != nil {
		t.Fatal(err)
	}
	got, err := RefreshCredentialsServiceGitHubAppIDs(vars, narrow)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		CredentialsService *CredentialsServiceSpec `json:"credentials_service"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("the result is not a tfvars document: %v\n%s", err, got)
	}
	if want := []CredentialsGitHubApp{{Repo: "acme/kept", AppID: "444444"}}; !slices.Equal(doc.CredentialsService.GitHubAppIDs, want) {
		t.Errorf("github_app_ids after a narrower machine's refresh = %+v, want %+v: a machine that records no App ID removes none", doc.CredentialsService.GitHubAppIDs, want)
	}

	// A block that carries an EMPTY table and a config that records none is the
	// empty table: the key goes rather than being written as `[]`.
	empty := []byte(`{"credentials_service":{"account_id":"fugaro-credentials","github_app_ids":[]}}`)
	got, err = RefreshCredentialsServiceGitHubAppIDs(empty, narrow)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "github_app_ids") {
		t.Errorf("an empty table was written rather than dropped:\n%s", got)
	}
}

// TestForgetUndeclaredJobRowsKeepsAKeptJobsRow: a job a run in flight keeps is
// declared by nothing in the document, and its row has to stay or the service
// refuses the run on it; a kept job whose triple is unknown drops nothing.
func TestForgetUndeclaredJobRowsKeepsAKeptJobsRow(t *testing.T) {
	busy := CredentialsSharedJob{Profile: "standard", Provider: "github", Account: "acme", Repos: []string{"github/acme/webapp"}}
	gone := CredentialsSharedJob{Profile: "gone", Provider: "github", Account: "acme", Repos: []string{"github/acme/old"}}
	vars := undeclaredRowsDoc(t, []CredentialsSharedJob{busy, gone}, nil, nil, nil)

	_, droppedShared, _, err := ForgetUndeclaredJobRows(vars, LiveProjectJob{Name: "j", Profile: "standard", Provider: "github", Account: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []CredentialsSharedJob{gone}; !reflect.DeepEqual(droppedShared, want) {
		t.Errorf("dropped %+v, want only %+v: the kept job's row stays", droppedShared, want)
	}
	out, droppedShared, _, err := ForgetUndeclaredJobRows(vars, LiveProjectJob{Name: "j", Profile: "standard"})
	if err != nil || len(droppedShared) != 0 || string(out) != string(vars) {
		t.Errorf("a kept job with an unknown triple must drop nothing: %v %+v", err, droppedShared)
	}
}
