package infra

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	terraform "github.com/dimipaun/fugaro/deploy/terraform"

	"github.com/dimipaun/fugaro/internal/config"
)

// The installation root's credentials_service key and the two functions that
// move it (C1.20, and the review that found the carry reading a file the
// workdir had already deleted). Both are read-modify-writes of ONE key of a
// document this program does not own the whole of: the tfvars on disk carry
// what a run's own DISCOVERY knew — the project-wide secret containers it
// found live, the legacy registry's adoption, the run's imports — and a
// document rebuilt from a spec would drop them and plan their destruction.

// credsVarsImage is a digest-pinned reference in the form the stage verifies
// (mirror.RemoteRef); nothing here calls the registry, so its value only has
// to be the shape the module's own validation admits.
func credsVarsImage() string { return credsVarsImageAt("1.2.3") }

func credsVarsSpec() CredentialsServiceSpec {
	return CredentialsServiceSpec{
		AccountID:    CredentialsAccountID,
		Service:      CredentialsServiceName,
		Image:        credsVarsImage(),
		BundleSecret: "fugaro-creds-bundle",
		// The four facts the process is configured with (C1.14), the job
		// table among them: the carry has to move the whole object, and a
		// field dropped here is an environment variable the module writes
		// empty on the next apply.
		FirebaseProject: "aurora-fp",
		RTDBURL:         "https://aurora-fp-default-rtdb.firebaseio.com",
		JobAccounts: []CredentialsJob{
			{Provider: "github", Repo: "acme/webapp", Workflow: "web"},
			{Provider: "github", Repo: "acme/webapp", Workflow: "web_bmb"},
		},
		URL: "https://fugaro-credentials-123456789012.us-east5.run.app",
	}
}

// credsVarsSpecEqual compares two specs by their JSON: the object carries a
// list, so it is not comparable with ==.
func credsVarsSpecEqual(a, b CredentialsServiceSpec) bool {
	ja, err := json.Marshal(a)
	if err != nil {
		return false
	}
	jb, err := json.Marshal(b)
	if err != nil {
		return false
	}
	return string(ja) == string(jb)
}

// credsVarsDiscovered is an installation tfvars as the installation stage
// writes it, discovery included: the module's project-wide containers and
// adopt_legacy_registry are keys no spec this program can build would
// reproduce (only that run's discovery knew them), which is exactly why the
// opt-in may not rebuild the document.
const credsVarsDiscovered = `{
  "project": "proj-1234",
  "fugaro_project": "aurora",
  "region": "us-east5",
  "adopt_legacy_registry": true,
  "project_secrets": {"log-bucket": "fugaro-log-bucket", "git-token": "fugaro-git-token"}
}
`

// credsVarsDoc decodes a tfvars document for comparison, with credentials_service
// removed: what is left is every OTHER key, which both functions must leave
// exactly as they found it.
func credsVarsDoc(t *testing.T, vars []byte) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(vars, &doc); err != nil {
		t.Fatalf("decoding %s: %v", vars, err)
	}
	delete(doc, "credentials_service")
	return doc
}

// SetCredentialsService writes the ONE key into the document the installation
// stage already wrote, and touches nothing else — "nothing else" being the
// project's live secret containers, whose absence plans their destruction
// (C1.18's module creates and adopts them; a rebuild says they should not
// exist).
//
// Mutation (verified, run and restored): rebuild the document from the spec
// instead of setting one key of it (marshal InstallationVars(InstallationSpec{
// CredentialsService: &svc}) and return that): this test fails — project_secrets
// and adopt_legacy_registry are gone.
func TestSetCredentialsServiceKeepsEveryOtherKey(t *testing.T) {
	svc := credsVarsSpec()
	got, err := SetCredentialsService([]byte(credsVarsDiscovered), svc)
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
		t.Fatalf("credentials_service was not written:\n%s", got)
	}
	if !credsVarsSpecEqual(*doc.CredentialsService, svc) {
		t.Errorf("credentials_service = %+v, want %+v", *doc.CredentialsService, svc)
	}
	if want, have := credsVarsDoc(t, []byte(credsVarsDiscovered)), credsVarsDoc(t, got); !mapsEqual(want, have) {
		t.Errorf("the document changed beyond the one key:\nwant %v\ngot  %v", want, have)
	}
	// The values that matter to the module's for_each, said again by name so
	// the failure reads for what it is.
	var after map[string]any
	if err := json.Unmarshal(got, &after); err != nil {
		t.Fatal(err)
	}
	secrets, _ := after["project_secrets"].(map[string]any)
	if len(secrets) != 2 {
		t.Errorf("project_secrets = %v, want the two containers discovery found: a rebuild would plan their destruction", after["project_secrets"])
	}
	if after["adopt_legacy_registry"] != true {
		t.Errorf("adopt_legacy_registry = %v, want it kept", after["adopt_legacy_registry"])
	}
}

// CarriedCredentialsService carries the opt-in across an ordinary run's
// rewrite of the tfvars (which is built from a spec that never carries the
// key), and takes the previous document exactly as it found it: a key that is
// there is carried, a key that is absent is not invented, and no other key of
// the new document moves.
//
// Mutation (verified, run and restored): return vars untouched (carry
// nothing): this test fails.
func TestCarriedCredentialsServiceCarriesExactlyTheOneKey(t *testing.T) {
	svc := credsVarsSpec()
	optedIn, err := SetCredentialsService([]byte(credsVarsDiscovered), svc)
	if err != nil {
		t.Fatal(err)
	}
	// The ordinary run's own document: the same discovery's keys, no
	// credentials_service (InstallationVars of a spec, which never sets it).
	fresh := []byte(`{"project": "proj-1234", "region": "us-east5", "project_secrets": {"log-bucket": "fugaro-log-bucket", "git-token": "fugaro-git-token"}}`)

	got, err := CarriedCredentialsService(fresh, optedIn, nil)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		CredentialsService *CredentialsServiceSpec `json:"credentials_service"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("the result is not a tfvars document: %v\n%s", err, got)
	}
	if doc.CredentialsService == nil || !credsVarsSpecEqual(*doc.CredentialsService, svc) {
		t.Fatalf("credentials_service = %v, want the key carried forward as %+v\n%s", doc.CredentialsService, svc, got)
	}
	if want, have := credsVarsDoc(t, fresh), credsVarsDoc(t, got); !mapsEqual(want, have) {
		t.Errorf("the carried document changed beyond the one key:\nwant %v\ngot  %v", want, have)
	}

	// An installation that never opted in carries nothing, and a workdir
	// with no tfvars at all (nil: a first run) is the same case.
	for name, prev := range map[string][]byte{"no key in the previous document": []byte(credsVarsDiscovered), "no previous document": nil} {
		got, err := CarriedCredentialsService(fresh, prev, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var d map[string]any
		if err := json.Unmarshal(got, &d); err != nil {
			t.Fatal(err)
		}
		if _, ok := d["credentials_service"]; ok {
			t.Errorf("%s: a key was invented: %s", name, got)
		}
		if want, have := credsVarsDoc(t, fresh), credsVarsDoc(t, got); !mapsEqual(want, have) {
			t.Errorf("%s: the document changed:\nwant %v\ngot  %v", name, want, have)
		}
	}
}

// The carry writes the effective verifier list into the block it carries
// (CSR14), and that is the half of it a rebuild from this side could not do:
// an installation that opted in before this release carries a block with NO
// verifier_accounts member, and the member is what tells the module which
// identities the verify route admits. The three states are the field's own:
// the owner's list is written as it is, `[]` is written as a present empty
// array (the owner switching the route off, which the module would otherwise
// read as its own default), and nil deletes the member, which is the state the
// module's own verifier account is the default in.
//
// Mutation (verified, run and restored): carry the block verbatim and leave the
// member as it is found: this test fails on the list and on the clear, and the
// installation it describes admits the module's account on a route the owner
// had switched off (TestOrdinaryUpdateCarriesTheOwnersClearIntoTheBlock is the
// same mutation at the writer that runs it).
func TestCarriedCredentialsServiceWritesTheEffectiveVerifierList(t *testing.T) {
	svc := credsVarsSpec()
	optedIn, err := SetCredentialsService([]byte(credsVarsDiscovered), svc)
	if err != nil {
		t.Fatal(err)
	}
	fresh := []byte(`{"project": "proj-1234", "region": "us-east5"}`)
	// The block as an installation that opted in before this release holds it.
	blockOf := func(t *testing.T, vars []byte) map[string]any {
		t.Helper()
		var doc struct {
			CredentialsService map[string]any `json:"credentials_service"`
		}
		if err := json.Unmarshal(vars, &doc); err != nil {
			t.Fatalf("decoding %s: %v", vars, err)
		}
		return doc.CredentialsService
	}
	before := blockOf(t, optedIn)
	if before == nil {
		t.Fatalf("the fixture's opt-in wrote no block:\n%s", optedIn)
	}
	if _, ok := before["verifier_accounts"]; ok {
		t.Fatalf("the fixture's block already carries verifier_accounts: this test would assert nothing about the member it is here for")
	}

	for _, tc := range []struct {
		name string
		list []string
		// want is the member as it must read back: nil is the member absent,
		// which is not the same value as an empty list.
		want []string
	}{
		{"the owner's list is written as it is", []string{"person-1@example.com"}, []string{"person-1@example.com"}},
		{"the owner's clear is written as a present empty array", []string{}, []string{}},
		{"nothing anywhere names one, so the member is deleted", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := CarriedCredentialsService(fresh, optedIn, tc.list)
			if err != nil {
				t.Fatal(err)
			}
			block := blockOf(t, got)
			if block == nil {
				t.Fatalf("the block was not carried:\n%s", got)
			}
			raw, ok := block["verifier_accounts"]
			if (tc.want == nil) == ok {
				t.Fatalf("verifier_accounts present = %v, want %v: an absent member is the module's own verifier account as the default, while an empty list is the owner admitting nobody", ok, tc.want != nil)
			}
			if !ok {
				return
			}
			list, ok := raw.([]any)
			if !ok {
				t.Fatalf("verifier_accounts = %#v, want a JSON array: the module's caller refuses anything that is not a list", raw)
			}
			var have []string
			for _, e := range list {
				have = append(have, e.(string))
			}
			if len(have) != len(tc.want) {
				t.Fatalf("verifier_accounts = %v, want %v", have, tc.want)
			}
			for i := range have {
				if have[i] != tc.want[i] {
					t.Fatalf("verifier_accounts = %v, want %v", have, tc.want)
				}
			}
			// Everything else in the block is taken as it was found: a carry
			// that rebuilt the object would drop the URL and the job table.
			for k, v := range before {
				if k == "verifier_accounts" {
					continue
				}
				if !reflect.DeepEqual(block[k], v) {
					t.Errorf("the carry changed %s: %v, want %v", k, block[k], v)
				}
			}
		})
	}
}

// A previous document this program cannot read is an error, not "nothing to
// carry": the direction that fails closed is the one that refuses to write a
// plan which drops the service.
//
// Mutation (verified, run and restored): return vars on a decode failure: this
// test fails.
func TestCarriedCredentialsServiceRefusesUnreadablePreviousVars(t *testing.T) {
	fresh := []byte(`{"project": "proj-1234"}`)
	for _, prev := range [][]byte{[]byte("not json"), []byte(""), []byte("[1,2]")} {
		if _, err := CarriedCredentialsService(fresh, prev, nil); err == nil {
			t.Errorf("CarriedCredentialsService(fresh, %q) = nil error, want a refusal", prev)
		}
	}
}

// PrepareWorkdir hands the root's previous tfvars over BEFORE it rebuilds the
// tree, on Workdir.PrevVars (the ROOT CAUSE of C1.20's second review round,
// F3). After the rebuild the file is gone, so a caller that reads the path
// afterwards gets "nothing to carry" and an installation that opted in loses
// the key from its rewritten tfvars — and the next plan is the service's
// destruction, which the bundle container's prevent_destroy refuses.
//
// Mutation (verified, run and restored): read the tfvars after the
// os.RemoveAll of dir/gcp (fill PrevVars from the path once the tree is
// rebuilt): this test fails, PrevVars empty.
func TestPrepareWorkdirReadsTheVarsBeforeItRebuildsTheTree(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "installation")
	first, err := PrepareWorkdir(dir, "installation")
	if err != nil {
		t.Fatal(err)
	}
	if first.PrevVars != nil {
		t.Errorf("a fresh workdir carried %s, want nothing", first.PrevVars)
	}
	vars := []byte(credsVarsDiscovered)
	if err := first.WriteVars(vars); err != nil {
		t.Fatal(err)
	}

	second, err := PrepareWorkdir(dir, "installation")
	if err != nil {
		t.Fatal(err)
	}
	if string(second.PrevVars) != string(vars) {
		t.Errorf("the next workdir carried %q, want the tfvars the one before it held (%q)", second.PrevVars, vars)
	}
	// ...and the tree really was rebuilt: the file itself is gone, which is
	// why the copy is the only way to carry it.
	if _, err := os.Stat(WorkdirVarsPath(dir, "installation")); !os.IsNotExist(err) {
		t.Errorf("the rebuilt tree still holds %s (err %v): this test no longer proves what it says", VarsFile, err)
	}
	// A workdir for another root carries that root's own tfvars and never
	// this one's.
	other, err := PrepareWorkdir(filepath.Join(t.TempDir(), "compute"), "compute")
	if err != nil {
		t.Fatal(err)
	}
	if other.PrevVars != nil {
		t.Errorf("the compute root's workdir carried %q, want nothing", other.PrevVars)
	}
}

// mapsEqual compares two decoded JSON documents by their canonical encoding:
// the values here are plain JSON (strings, bools, objects), so equal bytes
// mean equal documents.
func mapsEqual(a, b map[string]any) bool {
	ja, err := json.Marshal(a)
	if err != nil {
		return false
	}
	jb, err := json.Marshal(b)
	if err != nil {
		return false
	}
	return string(ja) == string(jb)
}

// CredentialsServiceImageOf answers the ONE question the re-pin asks of an
// installation's document — is there an opted-in service here, and which image
// does it run — and it answers it off the DISK, which is not the same
// question CarriedCredentialsService answers: this one distinguishes "no
// service" (nothing to move, and no registry call) from "a service", and it
// errs where a document it cannot read would otherwise read as "no service"
// and leave the opt-in behind.
//
// Mutation (verified, run and restored): treat an unreadable document as "no
// service" (return "", false, nil on a decode failure): this test fails.
func TestCredentialsServiceImageOfReadsTheOptedInImage(t *testing.T) {
	optedIn, err := SetCredentialsService([]byte(credsVarsDiscovered), credsVarsSpec())
	if err != nil {
		t.Fatal(err)
	}
	image, ok, err := CredentialsServiceImageOf(optedIn)
	if err != nil {
		t.Fatalf("reading the image of an opted-in installation: %v", err)
	}
	if !ok || image != credsVarsImage() {
		t.Errorf("CredentialsServiceImageOf = %q, %v, want %q, true", image, ok, credsVarsImage())
	}

	// The four "no service to move here" answers, none of which is an error:
	// a first run (no document at all), an installation that never opted in,
	// and an entry an operator's own hand left without an image.
	for name, vars := range map[string][]byte{
		"a first run":                         nil,
		"an installation that never opted in": []byte(credsVarsDiscovered),
		"an entry with no image":              []byte(`{"credentials_service": {"service": "fugaro-credentials"}}`),
		"an entry whose image is empty":       []byte(`{"credentials_service": {"image": ""}}`),
	} {
		image, ok, err := CredentialsServiceImageOf(vars)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if ok || image != "" {
			t.Errorf("%s: = %q, %v, want nothing to move", name, image, ok)
		}
	}

	// A document this program cannot read is an ERROR and not "nothing to
	// move": the carry fails closed for the same reason (an installation whose
	// opt-in this run cannot see is not an installation without one), and a
	// re-pin that read it as "no service" would apply the root on whatever
	// prepare made of the unreadable document.
	for _, vars := range [][]byte{[]byte("not json"), []byte("[1,2]"), []byte("")} {
		if _, _, err := CredentialsServiceImageOf(vars); err == nil {
			t.Errorf("CredentialsServiceImageOf(%q) = no error, want a refusal", vars)
		}
	}
}

// SetCredentialsServiceImage changes the image and NOTHING else: not the
// service's other facts (its account, its bundle, the Firebase database it
// reads, the audience its callers mint their ID tokens for — a rebuild would
// replace the audience with the module's placeholder and admit nobody), and
// not the document's other keys (the discovery's secret containers, which a
// rebuild plans away).
//
// The two refusals are the ones that keep it from being a way to turn the
// service on or to write an image the module refuses at plan time.
//
// Mutation (verified, run and restored): rebuild the entry from the spec
// (marshal CredentialsServiceSpec{Image: image}) instead of setting one key of
// it: this test fails, the entry losing its audience.
func TestSetCredentialsServiceImageChangesOnlyTheImage(t *testing.T) {
	svc := credsVarsSpec()
	optedIn, err := SetCredentialsService([]byte(credsVarsDiscovered), svc)
	if err != nil {
		t.Fatal(err)
	}
	next := "us-east5-docker.pkg.dev/proj-1234/fugaro-ghcr/dimipaun/fugaro-credentials:1.2.4@sha256:" + strings.Repeat("cd", 32)
	got, err := SetCredentialsServiceImage(optedIn, next)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		CredentialsService map[string]any `json:"credentials_service"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("the result is not a tfvars document: %v\n%s", err, got)
	}
	if doc.CredentialsService["image"] != next {
		t.Errorf("credentials_service.image = %v, want %q", doc.CredentialsService["image"], next)
	}
	want := map[string]any{
		"account_id":       svc.AccountID,
		"service":          svc.Service,
		"bundle_secret":    svc.BundleSecret,
		"firebase_project": svc.FirebaseProject,
		"rtdb_url":         svc.RTDBURL,
		"url":              svc.URL,
	}
	for k, v := range want {
		if doc.CredentialsService[k] != any(v) {
			t.Errorf("credentials_service.%s = %v, want %v kept: the re-pin changes the image and nothing else", k, doc.CredentialsService[k], v)
		}
	}
	if jobs, _ := doc.CredentialsService["job_accounts"].([]any); len(jobs) != len(svc.JobAccounts) {
		t.Errorf("credentials_service.job_accounts = %v, want the %d rows the opt-in wrote", doc.CredentialsService["job_accounts"], len(svc.JobAccounts))
	}
	if wantDoc, have := credsVarsDoc(t, optedIn), credsVarsDoc(t, got); !mapsEqual(wantDoc, have) {
		t.Errorf("the document changed beyond the one key:\nwant %v\ngot  %v", wantDoc, have)
	}

	// An image that is not pinned by digest is refused, as the module's own
	// variable refuses it: a tag is mutable, and this service reads every model
	// credential the installation holds.
	for _, image := range []string{
		"us-east5-docker.pkg.dev/proj-1234/fugaro-ghcr/dimipaun/fugaro-credentials:1.2.4",
		"us-east5-docker.pkg.dev/proj-1234/fugaro-ghcr/dimipaun/fugaro-credentials:1.2.4@sha256:",
		"us-east5-docker.pkg.dev/proj-1234/fugaro-ghcr/dimipaun/fugaro-credentials:1.2.4@sha256:" + strings.Repeat("AB", 32),
		"",
	} {
		if _, err := SetCredentialsServiceImage(optedIn, image); err == nil {
			t.Errorf("SetCredentialsServiceImage(%q) = no error, want a refusal", image)
		}
	}

	// A document with no service is refused rather than given one: writing the
	// image there would turn the service on — account, bundle, grant and all —
	// for an installation whose owner never opted in.
	if _, err := SetCredentialsServiceImage([]byte(credsVarsDiscovered), next); err == nil {
		t.Error("SetCredentialsServiceImage gave a document with no credentials_service one: the image is a release's, and writing it there turns the service on for an owner who never asked")
	}
	if _, err := SetCredentialsServiceImage([]byte("not json"), next); err == nil {
		t.Error("SetCredentialsServiceImage rewrote a document it could not read")
	}
}

// The job table is the ONE member of the block this side composes out of the
// local config rather than carrying, and the deploy is its only other writer:
// the run that creates the block fills the table in (Credentials), and every
// run after it carries the block as it is found. A repository onboarded after
// that deploy is therefore in the table of nobody, and the service refuses
// every call from a job account whose row it does not hold — while the
// repository's own root has already granted that job roles/run.invoker on the
// service (modules/workflow/sa.tf). No other command can put the row there:
// `fugaro update` is the whole upgrade (CLAUDE.md's HARD RULE).
//
// The rows found in the document are UNIONED with the derived ones and never
// replaced by them: the derivation's own comment says which way round that
// fails closed — "a row for an account a repository does not create binds an
// account no token is ever minted for, while a MISSING row is a job that holds
// an invoker grant and is refused by the service". The union is also what
// keeps an installation whose config has not changed converging on the very
// same bytes, which is what a carried block owes its readers.
//
// Mutation (verified, run and restored): drop the union and write only the
// derived rows — the first two assertions below fail, the found row gone from
// a table no command can rebuild it into.
func TestRefreshCredentialsServiceJobAccountsUnionsTheInstallationsJobs(t *testing.T) {
	lc := credentialsLC(t)
	// The block a deploy left: its table is the deploy's own, for a repository
	// this machine's config no longer describes (a config that has moved on
	// since, which is every installation that onboarded a repository after the
	// service was deployed).
	svc := credsVarsSpec()
	vars, err := SetCredentialsService([]byte(credsVarsDiscovered), svc)
	if err != nil {
		t.Fatal(err)
	}
	got, err := RefreshCredentialsServiceJobAccounts(vars, lc)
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
	want := []CredentialsJob{
		{Provider: "bitbucket", Repo: "acme/sandbox"},
		{Provider: "github", Repo: "acme/webapp", Workflow: "web"},
		{Provider: "github", Repo: "acme/webapp", Workflow: "web_bmb"},
	}
	if have := doc.CredentialsService.JobAccounts; !slices.Equal(have, want) {
		t.Errorf("credentials_service.job_accounts = %+v, want %+v (the config's own rows in their sorted place, and the rows the block already carried kept): a table the refresh DROPPED is a job that holds an invoker grant on the service and is refused by it", have, want)
	}
	// Every other member of the block, and every other key of the document, is
	// what it was.
	svc.JobAccounts = want
	if !credsVarsSpecEqual(*doc.CredentialsService, svc) {
		t.Errorf("credentials_service = %+v, want %+v: the table is the one member this side composes, and the image, the URL, the bundle, the database and the verifier list are the installation's own record", *doc.CredentialsService, svc)
	}
	if wantDoc, have := credsVarsDoc(t, vars), credsVarsDoc(t, got); !mapsEqual(wantDoc, have) {
		t.Errorf("the document changed beyond the one key:\nwant %v\ngot  %v", wantDoc, have)
	}
	// And it converges: a second refresh of the same document is byte for byte
	// the same file, which is what an installation whose config has not changed
	// carries into its plan.
	again, err := RefreshCredentialsServiceJobAccounts(got, lc)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(got) {
		t.Errorf("a second refresh changed the document:\nfirst  %s\nsecond %s", got, again)
	}

	// A document with no block is refused rather than given one: the table is a
	// member of a service this run did not deploy.
	if _, err := RefreshCredentialsServiceJobAccounts([]byte(credsVarsDiscovered), lc); err == nil {
		t.Error("RefreshCredentialsServiceJobAccounts gave a document with no credentials_service a table")
	}
	if _, err := RefreshCredentialsServiceJobAccounts([]byte("not json"), lc); err == nil {
		t.Error("RefreshCredentialsServiceJobAccounts rewrote a document it could not read")
	}
	// A config that cannot describe the table is refused rather than written
	// around, and the refusal is the derivation's own: refreshing from a config
	// that is missing a repository would be the removal the union exists to
	// prevent, so the caller keeps the block it found.
	noProvider := parseLC(t, credentialsBudgetYAML+`repos:
  acme/sandbox: { workflows: [web] }
`)
	if _, err := RefreshCredentialsServiceJobAccounts(vars, noProvider); err == nil || !strings.Contains(err.Error(), "repos.acme/sandbox.provider") {
		t.Errorf("a config that cannot name a repository's provider = %v, want the derivation's own refusal", err)
	}
	// A row this program cannot read is refused too, and for the same reason:
	// the table it cannot read is the table it would drop.
	broken := strings.Replace(string(vars), `"job_accounts": [`, `"job_accounts": "none"`, 1)
	if _, err := RefreshCredentialsServiceJobAccounts([]byte(broken), lc); err == nil {
		t.Error("RefreshCredentialsServiceJobAccounts replaced a table it could not read")
	}
}

// The review table is the block's SECOND member this side composes out of the
// local config, and it carries the job table's hazard one step along the axis
// (CredentialsReviewJobAccounts): the deploy fills it in on the run that
// CREATES the block, every later run carries the block as it is found, and a
// profile or a Claude account added after that deploy is a review variant the
// service's table does not name — refused by the service while the variant
// itself runs with the service's address in its environment (modules/project's
// review job, D893(c)). No other command can put the row there: `fugaro
// update` is the whole upgrade (CLAUDE.md's HARD RULE).
//
// The union is the job table's rule and for the same reason, and the empty
// union is the one place the two differ: an installation that names no profile
// derives no review row, and a member the module renders no entry for is left
// exactly as the document carried it — absent stays absent — because writing
// an empty one would change a carried block, and the plan of an installation
// that deploys no review job, for no fact at all.
//
// Mutation (verified, run and restored): write the derived rows over the found
// ones instead of unioning them — the first assertion fails, the row gone from
// a table no command can rebuild it into.
func TestRefreshCredentialsServiceJobAccountsUnionsTheReviewVariants(t *testing.T) {
	lc := parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+credentialsBudgetLC+projectAccountLCBlock)
	svc := credsVarsSpec()
	// The block a deploy left: a review row for a variant this machine's config
	// no longer describes.
	svc.ReviewJobAccounts = []CredentialsReviewJob{{Profile: "gone", Provider: "github", Account: config.DefaultClaudeAccount}}
	vars, err := SetCredentialsService([]byte(credsVarsDiscovered), svc)
	if err != nil {
		t.Fatal(err)
	}
	got, err := RefreshCredentialsServiceJobAccounts(vars, lc)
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
	want := []CredentialsReviewJob{
		{Profile: "apikey", Provider: "github", Account: config.DefaultClaudeAccount},
		{Profile: "gone", Provider: "github", Account: config.DefaultClaudeAccount},
		{Profile: "standard", Provider: "github", Account: "acme-personal"},
		{Profile: "standard", Provider: "github", Account: config.DefaultClaudeAccount},
	}
	if have := doc.CredentialsService.ReviewJobAccounts; !slices.Equal(have, want) {
		t.Errorf("credentials_service.review_job_accounts = %+v, want %+v (the config's own variants in their sorted place, and the row the block already carried kept): a table the refresh DROPPED is a review job that holds the service's address and is refused by it", have, want)
	}
	// The coding table is refreshed in the same pass and by the same rule, and
	// so is the shared class's own table (B5.1's rows, derived from the same
	// config: every profile, on the axis's own spelling, with the repositories
	// its profile serves). Every other member of the block is the
	// installation's own record.
	svc.ReviewJobAccounts = want
	svc.SharedJobAccounts = []CredentialsSharedJob{
		{Profile: "apikey", Provider: "github", Account: "", Repos: []string{"github/acme/webapp"}},
		{Profile: "standard", Provider: "github", Account: "", Repos: []string{"github/acme/webapp"}},
		{Profile: "standard", Provider: "github", Account: "acme-personal", Repos: []string{"github/acme/webapp"}},
	}
	// The coding table's rows are the record's own plus the derivation's, one
	// per repository and naming no workflow (JX7, J5d-a): the rows the block
	// already holds stay, because the union never narrows, and the derivation
	// adds only the repository's own row.
	svc.JobAccounts = []CredentialsJob{
		{Provider: "bitbucket", Repo: "acme/sandbox"},
		{Provider: "github", Repo: "acme/webapp"},
		{Provider: "github", Repo: "acme/webapp", Workflow: "web"},
		{Provider: "github", Repo: "acme/webapp", Workflow: "web_bmb"},
	}
	if !credsVarsSpecEqual(*doc.CredentialsService, svc) {
		t.Errorf("credentials_service = %+v, want %+v: the two tables are the members this side composes, and the image, the URL, the bundle, the database and the verifier list are the installation's own record", *doc.CredentialsService, svc)
	}
	if wantDoc, have := credsVarsDoc(t, vars), credsVarsDoc(t, got); !mapsEqual(wantDoc, have) {
		t.Errorf("the document changed beyond the one key:\nwant %v\ngot  %v", wantDoc, have)
	}
	// And it converges: a second refresh of the same document is byte for byte
	// the same file.
	again, err := RefreshCredentialsServiceJobAccounts(got, lc)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(got) {
		t.Errorf("a second refresh changed the document:\nfirst  %s\nsecond %s", got, again)
	}

	// An installation that names no profile derives no review row, and a block
	// that carries none keeps no member: what the module renders for an empty
	// list is nothing, so the refresh leaves the document — and with it the
	// plan of an installation that deploys no review job — exactly as it was.
	plain := credentialsLC(t)
	none, err := SetCredentialsService([]byte(credsVarsDiscovered), credsVarsSpec())
	if err != nil {
		t.Fatal(err)
	}
	got, err = RefreshCredentialsServiceJobAccounts(none, plain)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "review_job_accounts") {
		t.Errorf("the refresh gave an installation that deploys no review job a review_job_accounts member:\n%s", got)
	}
	// A review table this program cannot read is refused too, and for the job
	// table's own reason: the table it cannot read is the table it would drop.
	brokenReview := strings.Replace(string(vars), `"review_job_accounts": [`, `"review_job_accounts": "none"`, 1)
	if _, err := RefreshCredentialsServiceJobAccounts([]byte(brokenReview), lc); err == nil {
		t.Error("RefreshCredentialsServiceJobAccounts replaced a review table it could not read")
	}
}

// The shared table is the block's THIRD member this side composes out of the
// local config, and it is the one Check 580's 403 was about: a shared project
// job whose triple the service's environment does not carry falls through to
// the per-repository table, which holds no row for a job shared by a whole
// profile's admitted set, and the clone the run starts with comes back
// unverified_job_identity. The deploy fills the member in on the run that
// CREATES the block and every later run carries the block as it is found, so a
// profile added after that deploy — or the very first release that renders the
// name at all, on an installation that has been carried since before it did —
// is a shared job the service does not admit. No other command can put the row
// there: `fugaro update` is the whole upgrade (CLAUDE.md's HARD RULE).
//
// The union is the other two tables' rule, with the difference the row shape
// gives: a row's repositories are not part of its identity, so a row the config
// still derives is taken from the config WHOLE and a row it no longer derives
// is kept as found. Both directions are asserted below, and the first is the
// one that fails closed: a carried row kept verbatim holds an admission the
// config no longer states.
//
// Mutation (verified, run and restored): write the derived rows over the found
// ones instead of unioning them — the "gone" row disappears from a table no
// command can rebuild it into, and the assertion fails on it.
func TestRefreshCredentialsServiceJobAccountsUnionsTheSharedJobs(t *testing.T) {
	lc := parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+credentialsBudgetLC+projectAccountLCBlock)
	svc := credsVarsSpec()
	// The block a deploy left: a shared row for a profile this machine's config
	// no longer describes, and one the config still derives whose repositories
	// are stale (a profile's allow_repos narrowed since the deploy, which a row
	// kept verbatim would go on serving).
	svc.SharedJobAccounts = []CredentialsSharedJob{
		{Profile: "gone", Provider: "github", Account: "", Repos: []string{"github/acme/old"}},
		{Profile: "standard", Provider: "github", Account: "", Repos: []string{"github/acme/old"}},
	}
	vars, err := SetCredentialsService([]byte(credsVarsDiscovered), svc)
	if err != nil {
		t.Fatal(err)
	}
	got, err := RefreshCredentialsServiceJobAccounts(vars, lc)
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
	want := []CredentialsSharedJob{
		{Profile: "apikey", Provider: "github", Account: "", Repos: []string{"github/acme/webapp"}},
		{Profile: "gone", Provider: "github", Account: "", Repos: []string{"github/acme/old"}},
		{Profile: "standard", Provider: "github", Account: "", Repos: []string{"github/acme/webapp"}},
		{Profile: "standard", Provider: "github", Account: "acme-personal", Repos: []string{"github/acme/webapp"}},
	}
	if have := doc.CredentialsService.SharedJobAccounts; !reflect.DeepEqual(have, want) {
		t.Errorf("credentials_service.shared_job_accounts = %+v, want %+v (the config's own rows in their sorted place, the row it still derives taken from the config whole, and the row it no longer derives kept): a table the refresh DROPPED is a shared job whose every call the service refuses", have, want)
	}
	// The other two tables are refreshed in the same pass and by their own
	// rules, and every other member of the block is the installation's own
	// record.
	svc.SharedJobAccounts = want
	svc.ReviewJobAccounts = []CredentialsReviewJob{
		{Profile: "apikey", Provider: "github", Account: config.DefaultClaudeAccount},
		{Profile: "standard", Provider: "github", Account: "acme-personal"},
		{Profile: "standard", Provider: "github", Account: config.DefaultClaudeAccount},
	}
	// The coding table's rows are the record's own plus the derivation's, one
	// per repository and naming no workflow (JX7, J5d-a): the rows the block
	// already holds stay, because the union never narrows, and the derivation
	// adds only the repository's own row.
	svc.JobAccounts = []CredentialsJob{
		{Provider: "bitbucket", Repo: "acme/sandbox"},
		{Provider: "github", Repo: "acme/webapp"},
		{Provider: "github", Repo: "acme/webapp", Workflow: "web"},
		{Provider: "github", Repo: "acme/webapp", Workflow: "web_bmb"},
	}
	if !credsVarsSpecEqual(*doc.CredentialsService, svc) {
		t.Errorf("credentials_service = %+v, want %+v: the three tables are the members this side composes, and the image, the URL, the bundle, the database and the verifier list are the installation's own record", *doc.CredentialsService, svc)
	}
	if wantDoc, have := credsVarsDoc(t, vars), credsVarsDoc(t, got); !mapsEqual(wantDoc, have) {
		t.Errorf("the document changed beyond the one key:\nwant %v\ngot  %v", wantDoc, have)
	}
	// And it converges: a second refresh of the same document is byte for byte
	// the same file, which is what an installation whose config has not changed
	// carries into its plan — and what the release that first renders
	// FUGARO_SHARED_JOB_ACCOUNTS leaves on every `fugaro update` after it.
	again, err := RefreshCredentialsServiceJobAccounts(got, lc)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(got) {
		t.Errorf("a second refresh changed the document:\nfirst  %s\nsecond %s", got, again)
	}

	// An installation that names no shared profile derives no row, and a block
	// that carries none keeps no member — the module renders no entry for an
	// empty list, so the refresh leaves the document, and the plan of an
	// installation with no shared job, exactly as it was.
	plain := credentialsLC(t)
	none, err := SetCredentialsService([]byte(credsVarsDiscovered), credsVarsSpec())
	if err != nil {
		t.Fatal(err)
	}
	got, err = RefreshCredentialsServiceJobAccounts(none, plain)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "shared_job_accounts") {
		t.Errorf("the refresh gave an installation with no shared job a shared_job_accounts member:\n%s", got)
	}
	// A shared table this program cannot read is refused too, and for the other
	// tables' own reason: the table it cannot read is the table it would drop.
	brokenShared := strings.Replace(string(vars), `"shared_job_accounts": [`, `"shared_job_accounts": "none"`, 1)
	if _, err := RefreshCredentialsServiceJobAccounts([]byte(brokenShared), lc); err == nil {
		t.Error("RefreshCredentialsServiceJobAccounts replaced a shared table it could not read")
	}
}

// A shared row whose repositories the update derived from the machine's own
// record — a profile that names no allow_repos, sharedJobRepos' fallback — is
// UNIONED on refresh and never narrowed by the config of whichever machine runs
// the command. An installation is updated from any of its machines, and one
// whose config does not record a teammate's repository is the ordinary case:
// without the union, that machine's refresh writes the row down to its own
// repositories while the CODING table keeps the teammate's job (it is unioned
// like every table here), so the job exists, holds roles/run.invoker and is
// refused by the service whole — Check 580's 403, one axis over.
//
// The profile's own allow_repos is the other branch and it still replaces the
// carried list (the test above pins it): that list is the project's own
// statement of what the profile serves, so the deployment follows it. The
// boundary in both directions is the published policy: the service reads
// projectpolicy.Admits on every call (credsvc's pairShared), so a repository
// the installation no longer publishes is refused there whatever a row holds.
//
// Mutation (verified, run and restored): replace the row with the derived list
// alone (drop unionSharedRepos from the refresh) — the teammate's repository
// disappears from the row and this test fails on it.
func TestRefreshCredentialsServiceJobAccountsNeverNarrowsAMachineDerivedRow(t *testing.T) {
	// The machine that ran the last update recorded both of the profile's
	// repositories, and the block it left carries them.
	wide := parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+credentialsBudgetLC+projectAccountLCBlock)
	rows, err := CredentialsSharedJobAccounts(wide)
	if err != nil {
		t.Fatal(err)
	}
	svc := credsVarsSpec()
	svc.SharedJobAccounts = nil
	for _, r := range rows {
		if r.Profile != "apikey" {
			continue
		}
		r.Repos = append(slices.Clone(r.Repos), "github/acme/extra")
		svc.SharedJobAccounts = append(svc.SharedJobAccounts, r)
	}
	if len(svc.SharedJobAccounts) != 1 {
		t.Fatalf("the wide config derives no apikey row: %+v", rows)
	}
	vars, err := SetCredentialsService([]byte(credsVarsDiscovered), svc)
	if err != nil {
		t.Fatal(err)
	}
	// This machine's config records one repository of its own for the provider
	// and the block's own, and not the teammate's one above: a fresh teammate's
	// clone, or a checkout that was never `fugaro repos add`ed for it. It has to
	// record acme/webapp, because the account's own allow_data_to names it and
	// the block is the account's own record now — a repository the config does
	// not enroll is left off (projectpolicy.DeriveOwnAccounts), and a profile
	// naming the account would then be refused rather than refreshed.
	narrow := parseLC(t, m4LocalConfig+projectJobRepoLC+
		"  acme/narrow: { provider: github, base_branch: main, workflows: [web], github_app_id: \"123456789\" }\n"+
		m5Additions+credentialsBudgetLC+projectAccountLCBlock)
	got, err := RefreshCredentialsServiceJobAccounts(vars, narrow)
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
	var have []string
	for _, r := range doc.CredentialsService.SharedJobAccounts {
		if r.Profile == "apikey" {
			have = r.Repos
		}
	}
	// The row's order is not a fact this test has any business pinning (the
	// derived list comes first, the carried entries it does not hold follow),
	// so the two are compared as sets.
	haveSorted := slices.Clone(have)
	slices.Sort(haveSorted)
	want := []string{"github/acme/extra", "github/acme/narrow", "github/acme/webapp"}
	if !slices.Equal(haveSorted, want) {
		t.Errorf("the apikey row's repositories after a narrower machine's refresh = %v, want %v: the fallback list is the updating machine's record, and a row narrowed by it refuses the teammate's shared run whole", have, want)
	}
	// And it converges: the union of the row with the same derived list is the
	// row, so every later update from this machine writes the same document.
	again, err := RefreshCredentialsServiceJobAccounts(got, narrow)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(got) {
		t.Errorf("a second refresh changed the document:\nfirst  %s\nsecond %s", got, again)
	}

	// The same defect one step earlier: the member is written for the FIRST
	// time — a block that carries none, which is every installation on the
	// release that first renders the name — by a machine that does not record
	// the teammate's repository. The coding table keeps that repository's job
	// (union), so the row has to name it too, and the merged table is where the
	// refresh reads it.
	fresh := credsVarsSpec()
	fresh.SharedJobAccounts = nil
	freshVars, err := SetCredentialsService([]byte(credsVarsDiscovered), fresh)
	if err != nil {
		t.Fatal(err)
	}
	got, err = RefreshCredentialsServiceJobAccounts(freshVars, narrow)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("the result is not a tfvars document: %v\n%s", err, got)
	}
	have = nil
	for _, r := range doc.CredentialsService.SharedJobAccounts {
		if r.Profile == "apikey" {
			have = r.Repos
		}
	}
	haveSorted = slices.Clone(have)
	slices.Sort(haveSorted)
	if want := []string{"github/acme/narrow", "github/acme/webapp"}; !slices.Equal(haveSorted, want) {
		t.Errorf("the apikey row a first render writes = %v, want %v: the coding table runs a job for the repository the machine's own config does not record, and a row that does not name it refuses that job's shared run", have, want)
	}
}

// credentialsIdentityLC is a project config with a roster that names every
// member class at once — a person, a service account and a group on each of the
// two lists the launcher class comes from, and the same on budget_admins, whose
// `user:` entries are the launch gate's implicit admins. The classes that carry
// no address are the ones the two lists must be seen to drop.
const credentialsIdentityLC = `version: 3
name: aurora
gcp_project: proj-1234
region: us-east5
runs_bucket: fugaro-runs-proj-1234
registry: us-east5-docker.pkg.dev/proj-1234/fugaro
build: { service_account: fugaro-build@proj-1234.iam.gserviceaccount.com }
user: test@example.com
repos:
  acme/sandbox: { provider: bitbucket, base_branch: master, workflows: [web] }
budget: {mode: observe, per_run_usd: 5, firebase_project: aurora-fp, rtdb_url: "https://aurora-fp-default-rtdb.firebaseio.com"}
terraform:
  operators: ['user:ops@example.com', 'serviceAccount:fugaro-p-acme-sandbox-0123abcd@proj-1234.iam.gserviceaccount.com', 'group:eng@example.com']
  admins: ['serviceAccount:fugaro-reports@proj-1234.iam.gserviceaccount.com', 'domain:example.com']
  budget_admins: ['user:Boss@Example.COM', 'group:eng@example.com', 'user:second@example.com']
`

// RefreshCredentialsServiceIdentity is the carry's writer of the block's three
// identity names (LM13 of docs/launcher-does-not-mint; D3121, D3123, F29/R16),
// and the reason it exists is that the deploy is their only OTHER writer: the
// run that CREATES the block fills them in (Credentials), every later run
// carries the block as it is found (CarriedCredentialsService), and the three
// names are new in this release — so an installation that already has the
// service carries a block without them and nothing else ever adds them. The
// service then renders no FUGARO_ROSTER_SERVICE_ACCOUNTS and no
// FUGARO_IMPLICIT_ADMINS at exactly the installations that have it, which is
// LM13's acceptance unmet where it counts, and LM14's probe has no signer to
// read, so the minter grant can never move.
//
// The values are asserted against Credentials' own answer for the same config
// rather than against literals, because the property that matters is that the
// two writers cannot drift: the block an installation carries after an update
// has to be the block the deploy would have written.
//
// Mutation (verified, run and restored): make writeCarriedCredentials skip the
// infra.RefreshCredentialsServiceIdentity call, or drop the call from
// RefreshCredentialsServiceIdentity's own body, and this test fails on all
// three names — while the CLI-side test beside it (init_credentials_test.go's
// TestUpdateNamesTheServicesIdentity) fails on the signer the service reads.
func TestRefreshCredentialsServiceIdentityNamesTheService(t *testing.T) {
	lc := parseLC(t, credentialsIdentityLC)
	deployed, err := Credentials(lc, credsVarsImage(), nil)
	if err != nil {
		t.Fatal(err)
	}
	// The block a run of an earlier release left: the deploy's own members
	// without the three names, which is what every installation that has the
	// service carries into this release.
	carried := credsVarsSpec()
	vars, err := SetCredentialsService([]byte(credsVarsDiscovered), carried)
	if err != nil {
		t.Fatal(err)
	}
	got, err := RefreshCredentialsServiceIdentity(vars, lc)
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
	if have := doc.CredentialsService.SignerAccount; have != deployed.SignerAccount {
		t.Errorf("credentials_service.signer_account = %q, want %q: the signer is the Firebase root's own account, derived from the project the budget block names — the name the service signs a run's identity as, and the one LM14's probe reads", have, deployed.SignerAccount)
	}
	if have := doc.CredentialsService.RosterServiceAccounts; !slices.Equal(have, deployed.RosterServiceAccounts) {
		t.Errorf("credentials_service.roster_service_accounts = %v, want %v: the roster's service accounts as the bare addresses an ID token's email claim carries — the module makes the service's invoker grant for this same list, so the account that may knock and the account that may be served are one value", have, deployed.RosterServiceAccounts)
	}
	if have := doc.CredentialsService.ImplicitAdmins; !slices.Equal(have, deployed.ImplicitAdmins) {
		t.Errorf("credentials_service.implicit_admins = %v, want %v: the gate's own list, so the issuer's scope check gives the gate's answer (F29, R16 arm 1)", have, deployed.ImplicitAdmins)
	}
	// The two classes that hold no address are not resolved into either list:
	// the fixture names a `group:` and a `domain:` on each, and a `group:`
	// member written through would match no token's email claim while admitting
	// everyone the group means.
	for _, list := range [][]string{doc.CredentialsService.RosterServiceAccounts, doc.CredentialsService.ImplicitAdmins} {
		for _, m := range list {
			if strings.Contains(m, ":") {
				t.Errorf("an identity list holds %q: the lists are bare addresses, the spelling a Google ID token's email claim carries", m)
			}
		}
	}
	if !slices.Contains(doc.CredentialsService.ImplicitAdmins, "Boss@example.com") {
		t.Errorf("implicit_admins = %v, want the gate's own normalisation (the domain lowered, the local part as written)", doc.CredentialsService.ImplicitAdmins)
	}
	// Every other member of the block, and every other key of the document, is
	// what it was: the image, the URL, the bundle container, the database, the
	// job tables and the verifier list are the installation's own record.
	carried.SignerAccount = deployed.SignerAccount
	carried.RosterServiceAccounts = deployed.RosterServiceAccounts
	carried.ImplicitAdmins = deployed.ImplicitAdmins
	if !credsVarsSpecEqual(*doc.CredentialsService, carried) {
		t.Errorf("credentials_service = %+v, want %+v: the three names are the only members this refresh writes", *doc.CredentialsService, carried)
	}
	if wantDoc, have := credsVarsDoc(t, vars), credsVarsDoc(t, got); !mapsEqual(wantDoc, have) {
		t.Errorf("the document changed beyond the one key:\nwant %v\ngot  %v", wantDoc, have)
	}
	// And it converges: a second refresh of the same document is byte for byte
	// the same file, which is what an installation whose config has not changed
	// carries into its plan.
	again, err := RefreshCredentialsServiceIdentity(got, lc)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(got) {
		t.Errorf("a second refresh changed the document:\nfirst  %s\nsecond %s", got, again)
	}

	// A name with nothing to carry is DELETED rather than written empty, which
	// is what the spec's omitempty tags write and what the module's defaults
	// read as the empty class. This config names no service account on either
	// launcher list and no implicit admin; the signer is still derived, because
	// the project is.
	bare := parseLC(t, credentialsBudgetYAML+`repos:
  acme/sandbox: { workflows: [web], provider: bitbucket }
`)
	got, err = RefreshCredentialsServiceIdentity(vars, bare)
	if err != nil {
		t.Fatal(err)
	}
	var bareDoc map[string]any
	if err := json.Unmarshal(got, &bareDoc); err != nil {
		t.Fatal(err)
	}
	bareSvc, _ := bareDoc["credentials_service"].(map[string]any)
	if _, ok := bareSvc["roster_service_accounts"]; ok {
		t.Errorf("roster_service_accounts = %v, want the key absent: a list with nothing in it is what the deploy writes nothing for, and an empty array here is a member a later run would carry for no fact", bareSvc["roster_service_accounts"])
	}
	if _, ok := bareSvc["implicit_admins"]; ok {
		t.Errorf("implicit_admins = %v, want the key absent, for the same reason", bareSvc["implicit_admins"])
	}
	if bareSvc["signer_account"] == nil || bareSvc["signer_account"] == "" {
		t.Errorf("signer_account = %v, want the account the budget block's project names: the signer is not a list and is never empty where the project is known", bareSvc["signer_account"])
	}

	// A document with no block is refused rather than given one: the three
	// names are members of a service this run did not deploy.
	if _, err := RefreshCredentialsServiceIdentity([]byte(credsVarsDiscovered), lc); err == nil {
		t.Error("RefreshCredentialsServiceIdentity gave a document with no credentials_service the identity names")
	}
	if _, err := RefreshCredentialsServiceIdentity([]byte("not json"), lc); err == nil {
		t.Error("RefreshCredentialsServiceIdentity rewrote a document it could not read")
	}
	// A config that cannot name the Firebase project the signer lives in is
	// refused rather than written around, and the caller keeps the block it
	// found — the direction the job tables' refresh takes.
	if _, err := RefreshCredentialsServiceIdentity(vars, parseLC(t, m4LocalConfig+m5Additions)); err == nil || !strings.Contains(err.Error(), "budget.firebase_project") {
		t.Errorf("a config that names no Firebase project = %v, want the derivation's own refusal naming budget.firebase_project", err)
	}
}

// The release an image reference names is read by BOTH sides out of the same
// string: this program, which decides whether the installation needs the
// re-pin, and the module's credentials.tf (credentials_image_release), which
// decides whether the process in that image serves HTTP/2 cleartext and
// therefore whether the Cloud Run container's port is named h2c. The two
// patterns must move together — a reference whose version one side can read
// and the other cannot is an installation whose image and port disagree — so
// the module is read here, from the embedded tree the binary actually plans
// with.
//
// Mutation (verified, run and restored): change either pattern (drop the
// trailing colon from this one, or the doubled backslash from the module's):
// this test fails.
func TestCredentialsServiceImageReleaseIsTheModulesOwnReading(t *testing.T) {
	mod, err := terraform.FS.ReadFile("gcp/modules/installation/credentials.tf")
	if err != nil {
		t.Fatal(err)
	}
	// HCL escapes a backslash in a string literal, so the module writes the
	// pattern with two of them where Go writes one.
	hcl := strings.ReplaceAll(credsImageReleaseRE.String(), `\`, `\\`)
	if !strings.Contains(string(mod), `regex("`+hcl+`"`) {
		t.Errorf("the module does not read the release with this program's pattern (%s): the version one side reads and the other cannot is an installation whose container port and image disagree", credsImageReleaseRE.String())
	}

	for _, tc := range []struct{ ref, want string }{
		{credsVarsImage(), "1.2.3"},
		{credsVarsImageAt("1.10.0"), "1.10.0"},
		// A digest with no release tag, and a mutable tag: neither names a
		// release, on either side, and the re-pin treats both as "move it".
		{"ghcr.io/dimipaun/fugaro-credentials@sha256:" + strings.Repeat("ab", 32), ""},
		{"ghcr.io/dimipaun/fugaro-credentials:latest@sha256:" + strings.Repeat("ab", 32), ""},
		{"ghcr.io/dimipaun/fugaro-credentials:v1.2.3@sha256:" + strings.Repeat("ab", 32), ""},
		{"", ""},
	} {
		if got := CredentialsServiceImageRelease(tc.ref); got != tc.want {
			t.Errorf("CredentialsServiceImageRelease(%q) = %q, want %q", tc.ref, got, tc.want)
		}
	}
}

// credsVarsImageAt is credsVarsImage for another release.
func credsVarsImageAt(version string) string {
	return "us-east5-docker.pkg.dev/proj-1234/fugaro-ghcr/dimipaun/fugaro-credentials:" + version + "@sha256:" + strings.Repeat("ab", 32)
}
