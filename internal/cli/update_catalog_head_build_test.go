package cli

//fugaro:labels update

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

const catalogHeadCommit = "fedcba9876543210fedcba9876543210fedcba98"

// resubmitRequest is the request a rebuild of the fixture's entry sends when
// it builds commit, pinned to the copy the bucket holds.
func resubmitRequest(t *testing.T, commit string, gen int64, sum string, entry config.Entry, lc *localcfg.Config) map[string]any {
	t.Helper()
	want, err := gcp.CatalogBuildRequest("proj-1234", gcp.CatalogBuildSpec{
		Entry: entry.Name, Slug: mustSlug("bitbucket", "acme/app"),
		GitProvider: "bitbucket", RepoURL: "https://bitbucket.org/acme/app.git", BaseBranch: "main",
		GitUser: bitbucket.GitUsername,
		Base:    lc.BaseImage(config.BaseKind), Image: catalogBuildImage(t, entry.Name),
		Definition:            gcp.CatalogDefinition{SourceCommit: commit, Generation: gen, SHA256: sum},
		ServiceAccount:        gcp.BuildIdentityEmail("proj-1234"),
		MachineType:           lc.Build.MachineType,
		Bucket:                "gs://" + catalogBuildBucket,
		CredentialsServiceURL: "https://credentials.example.com",
		TemplateSalt:          gcp.TemplateSalt(Version),
		Epoch:                 imagecheck.BaseEpoch,
		Selftest:              catalogCheckSelftest(t, "acme/app", commit),
	})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(want)
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// An update rebuild builds the head it staged, pinned to the copy the bucket
// holds, and names that commit.
func TestUpdateCatalogRebuildBuildsBranchHead(t *testing.T) {
	lc, cat, entry, fb, _, gen, sum := seedCatalogResubmit(t, catalogResubmitLocal)
	_, src, err := newCatalogResubmitter(lc, cat).ResubmitAt(context.Background(), entry, catalogHead{Commit: catalogHeadCommit, Generation: gen})
	if err != nil {
		t.Fatal(err)
	}
	if src.Commit != catalogHeadCommit {
		t.Fatalf("source = %+v, want the staged head", src)
	}
	want := resubmitRequest(t, catalogHeadCommit, gen, hex.EncodeToString(sum[:]), entry, lc)
	if got := fb.Last(); !reflect.DeepEqual(got, want) {
		t.Fatalf("request =\n%v\nwant\n%v", got, want)
	}
}

// The nightly check's path passes no head and builds the recorded commit.
func TestNightlyCatalogCheckStillBuildsRecordedCommit(t *testing.T) {
	lc, cat, entry, fb, _, gen, sum := seedCatalogResubmit(t, catalogResubmitLocal)
	_, src, err := newCatalogResubmitter(lc, cat).Resubmit(context.Background(), entry)
	if err != nil {
		t.Fatal(err)
	}
	if src.Commit != catalogCheckCommit {
		t.Fatalf("source = %+v, want the recorded commit", src)
	}
	want := resubmitRequest(t, catalogCheckCommit, gen, hex.EncodeToString(sum[:]), entry, lc)
	if got := fb.Last(); !reflect.DeepEqual(got, want) {
		t.Fatalf("request =\n%v\nwant\n%v", got, want)
	}
}

// A copy another writer changed between the staging and the submit is not
// built under the head's label: nothing is submitted.
func TestUpdateCatalogRefusesACopyChangedAfterStaging(t *testing.T) {
	lc, cat, entry, fb, gcs, gen, _ := seedCatalogResubmit(t, catalogResubmitLocal)
	key, err := config.CatalogDockerfileKey(entry.Name)
	if err != nil {
		t.Fatal(err)
	}
	gcs.Put(catalogBuildBucket, key, []byte("FROM example.invalid/base\nRUN another writer\n"))
	_, _, err = newCatalogResubmitter(lc, cat).ResubmitAt(context.Background(), entry, catalogHead{Commit: catalogHeadCommit, Generation: gen})
	if err == nil {
		t.Fatal("a copy changed after it was staged was submitted")
	}
	if fb.Last() != nil {
		t.Fatalf("a build was submitted: %v", fb.Last())
	}
}
