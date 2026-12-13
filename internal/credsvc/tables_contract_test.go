package credsvc

// The credentials service's job tables may be absent (J5d-b10, job-model).
//
// The three keys an installation's document used to carry -- job_accounts,
// shared_job_accounts and review_job_accounts -- are optional from this tree
// on: a document that names none of them is one the service STARTS on, and the
// only class it then admits is the run identity's own, the profile-job class,
// whose whole reach is the run's claim set and nothing the account holds. This
// is the contract the writer (internal/infra/tfvars.go) and the reader
// (internal/cli/credentials_serve.go) are developed against, and an older
// reader of a document without the keys treats them as the empty table rather
// than refusing, which is why no version gate is needed.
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
// three tables the contract makes optional left out. Its fields are the ones
// the reader needs and not every key the document carries -- an unknown key is
// ignored, which is the other half of this contract.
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

	// An unknown key is ignored, never refused: the writer of a newer release
	// may add one and this reader still starts (CLAUDE.md, independent
	// components).
	var doc tablesAbsentDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("a document with an unknown key was refused: %v", err)
	}

	// The deployment's own configuration: the three tables absent, and the
	// installation's facts read from the document.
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
