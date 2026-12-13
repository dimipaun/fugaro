package credsvc

// The credentials service's job tables may be absent (J5d-b10, job-model).
//
// The three keys an installation's document carries -- job_accounts,
// shared_job_accounts and review_job_accounts -- are optional from this tree
// on. This file is the CONTRACT J5d-b14 (the reader,
// internal/cli/credentials_serve.go) and J5d-b15 (the writer,
// internal/infra/tfvars.go) are developed against: it holds the service's OWN
// boundary, where NewServer starts with the three tables empty and the only
// class Verify then admits is the run identity's own, the profile-job class,
// whose whole reach is the run's claim set.
//
// The rest of the deployment path is NOT optional in this tree yet, and that is
// the debt J5d-b14 and J5d-b15 pay rather than something this file pretends
// away:
//
//   - deploy/terraform/gcp/roots/installation/variables.tf still declares
//     job_accounts a REQUIRED attribute, and
//     modules/installation/credentials.tf renders FUGARO_JOB_ACCOUNTS
//     unconditionally, so a document shaped like this fixture fails at plan;
//   - internal/cli/credentials_serve.go still lists FUGARO_JOB_ACCOUNTS among
//     its REQUIRED env names, so a deployment that reached the binary without it
//     would be refused before the service started;
//   - internal/infra/tfvars.go still writes job_accounts on every install.
//
// J5d-b15's file list names internal/infra/tfvars.go but NOT
// deploy/terraform/gcp/roots/installation/variables.tf, so whoever takes b15
// must add variables.tf to it and make job_accounts optional there. An absent
// key is NOT the empty table yet: FUGARO_JOB_ACCOUNTS is a required env name,
// and credentialsServiceJobAccounts accepts only a JSON array -- an empty array
// is the empty table, while an empty value is a decode error
// (internal/cli/credentials_serve.go). So J5d-b14 must read an absent value as
// the empty table, not only drop the required-name check. No version gate is
// needed once it does: the module renders "[]" for an installation with no
// jobs, which a service already reads as the empty table.
//
// The fixture is a document, not a credential: every value in it is a name or
// an address a deployment would hold, and nothing is secret-shaped.

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"
)

// tablesAbsentDoc is the shape of the fixture: the installation facts the
// service reads and the credentials_service block the writer renders, with the
// three tables the contract makes optional left out.
type tablesAbsentDoc struct {
	Project       string `json:"project"`
	FugaroProject string `json:"fugaro_project"`
	Service       struct {
		FirebaseProject string `json:"firebase_project"`
		URL             string `json:"url"`
	} `json:"credentials_service"`
}

// TestServiceStartsWithoutJobTables is J5d-b10's step. A document that names
// none of the three tables starts the service, the three maps are empty, and
// the only caller admitted is the run identity's own profile-job class: the
// per-repository, shared and review accounts a document of the previous shape
// carried are refused as strangers.
func TestServiceStartsWithoutJobTables(t *testing.T) {
	raw, err := os.ReadFile("testdata/tables_absent.json")
	if err != nil {
		t.Fatal(err)
	}

	// The three keys are ABSENT, not empty: the contract is the missing key,
	// and a document that carried them as [] would be a different one.
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	svcRaw, ok := root["credentials_service"]
	if !ok {
		t.Fatal("the fixture carries no credentials_service block")
	}
	var svcBlock map[string]json.RawMessage
	if err := json.Unmarshal(svcRaw, &svcBlock); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"job_accounts", "shared_job_accounts", "review_job_accounts"} {
		if _, present := svcBlock[key]; present {
			t.Errorf("the fixture carries %q: the contract is the key's absence", key)
		}
	}

	// The fixture carries a key no reader of this build knows -- one at the
	// root and one inside the block -- so a reader that must ignore what it
	// does not know (CLAUDE.md, independent components) has something to be
	// held against. The credsvc boundary decodes no document, so the ignoring
	// itself is b14/b15's to test; what is held here is that the fixture
	// exercises it, which is why the count is exact.
	unknown := 0
	if _, ok := root["unknown_root_key"]; ok {
		unknown++
	}
	if _, ok := svcBlock["unknown_future_key"]; ok {
		unknown++
	}
	if unknown != 2 {
		t.Errorf("the fixture carries %d unknown keys, want 2 (one at the root, one in the block)", unknown)
	}

	// The installation facts the service reads, decoded from the same document.
	var doc tablesAbsentDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("the fixture is not the document shape: %v", err)
	}

	// The deployment's own configuration: the three tables absent, and the
	// installation's facts read from the document. The absence is the CLI's own
	// rule (an absent key is the empty list); b14 wires the document to it.
	f := newFixtureWith(t, func(cfg *AuthConfig) {
		cfg.Project = doc.FugaroProject
		cfg.FirebaseProject = doc.Service.FirebaseProject
		cfg.Audience = doc.Service.URL
		cfg.GCPProject = doc.Project
		cfg.JobAccounts = nil
		cfg.SharedJobAccounts = nil
		cfg.ReviewJobAccounts = nil
	})
	config := func() Config {
		return Config{
			Auth:     f.auth,
			Bundles:  &BundleLoader{Source: &scriptedSource{docs: [][]byte{testBundleDoc(t)}}, Now: func() time.Time { return f.now }},
			Policy:   &fakePolicy{},
			State:    newFakeStore(),
			Kills:    &fakeKills{repos: map[string]bool{}},
			DB:       &fakePatcher{nodes: map[string]any{}},
			Probes:   newFakeProbes(),
			Slips:    testSlips(t),
			AuditLog: slog.NewJSONHandler(io.Discard, nil),
			Now:      func() time.Time { return f.now },
		}
	}
	srv, err := NewServer(config())
	if err != nil {
		t.Fatalf("NewServer refused a document that names no job table: %v", err)
	}
	if n := len(srv.jobs); n != 0 {
		t.Errorf("the service holds %d per-repository job rows and the document named none", n)
	}
	if n := len(srv.shared); n != 0 {
		t.Errorf("the service holds %d shared job rows and the document named none", n)
	}
	if n := len(srv.review); n != 0 {
		t.Errorf("the service holds %d review job rows and the document named none", n)
	}

	// The run identity is admitted as the profile-job class, whose reach is the
	// run's own claim set and nothing the account holds.
	profileAccount := ProfileJobAccount(doc.Project)
	id, err := f.verify(f.runToken(), f.jobToken(func(c map[string]any) { c["email"] = profileAccount }), f.job)
	if err != nil {
		t.Fatalf("the run identity was refused: %v", err)
	}
	if id.JobClass != ClassProfileJob {
		t.Errorf("the run identity was admitted as %q, want %q", id.JobClass, ClassProfileJob)
	}
	if id.JobAccount != profileAccount {
		t.Errorf("the run identity was admitted as %q, want the profile-job account %q", id.JobAccount, profileAccount)
	}

	// Every account the three tables used to carry is a stranger now.
	for _, tc := range []struct {
		name    string
		account string
	}{
		{"a per-repository job account", testJobSA},
		{"a shared project job account", testSharedSA},
		{"a review job account", testReviewSA},
	} {
		t.Run(tc.name+" is refused", func(t *testing.T) {
			_, err := f.verify(f.runToken(), f.jobToken(func(c map[string]any) { c["email"] = tc.account }), f.job)
			if !errors.Is(err, ErrUnverifiedJob) {
				t.Fatalf("the account was admitted: %v", err)
			}
		})
	}
}
