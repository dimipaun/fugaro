package infra

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"

	"golang.org/x/oauth2"
	crm "google.golang.org/api/cloudresourcemanager/v1"
	"google.golang.org/api/option"
	storage "google.golang.org/api/storage/v1"

	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/firestore"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

const stGCP = "proj-1234"

func storesRig(t *testing.T) (*Clients, *gcpfake.GCS) {
	t.Helper()
	ctx := context.Background()
	crmFake, gcs := gcpfake.NewCRM(t), gcpfake.NewGCS(t)
	crmFake.AddProject(stGCP, 42)
	gcs.AddProject(stGCP, 42)
	cs, err := crm.NewService(ctx, option.WithEndpoint(crmFake.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	ss, err := storage.NewService(ctx, option.WithEndpoint(gcs.URL+"/storage/v1/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	return &Clients{CRM: cs, Storage: ss}, gcs
}

func objectCount(t *testing.T, c *Clients, bucket string) int {
	t.Helper()
	o, err := c.Storage.Objects.List(bucket).Versions(true).Do()
	if err != nil {
		t.Fatal(err)
	}
	return len(o.Items)
}

func TestTeardownEmptiesVersionedBuckets(t *testing.T) {
	ctx := context.Background()
	c, gcs := storesRig(t)
	gcs.AddBucket("runs", 42, map[string]string{"fugaro": "managed"})
	gcs.SetVersioning("runs", true)
	// Two writes and a delete: a noncurrent version beside a live object.
	for _, data := range []string{"a", "b"} {
		if _, err := c.Storage.Objects.Insert("runs", &storage.Object{Name: "runs/x"}).Media(strings.NewReader(data)).Do(); err != nil {
			t.Fatal(err)
		}
	}
	gcs.Put("runs", "other", []byte("c"))
	if n := objectCount(t, c, "runs"); n != 3 {
		t.Fatalf("%d versions to start", n)
	}
	if err := emptyBuckets(ctx, c, stGCP, []string{"runs", "gone"}); err != nil {
		t.Fatal(err)
	}
	if n := objectCount(t, c, "runs"); n != 0 {
		t.Errorf("%d versions left", n)
	}

	// One bucket that is not Fugaro's deletes nothing at all.
	gcs.Put("runs", "other", []byte("c"))
	gcs.AddBucket("theirs", 42, nil)
	gcs.Put("theirs", "data", []byte("d"))
	if err := emptyBuckets(ctx, c, stGCP, []string{"runs", "theirs"}); err == nil {
		t.Error("an unmarked bucket is emptied")
	}
	if objectCount(t, c, "runs") != 1 || objectCount(t, c, "theirs") != 1 {
		t.Error("something was deleted")
	}
}

func TestTeardownChecksTheStateBucketFirst(t *testing.T) {
	ctx := context.Background()
	c, gcs := storesRig(t)
	state := map[string]string{"fugaro": "tfstate"}
	gcs.AddBucket("mine", 42, state)
	gcs.Put("mine", "fugaro/installation/default.tfstate", []byte("{}"))
	gcs.AddBucket("foreign", 7, state)
	gcs.Put("foreign", "fugaro/installation/default.tfstate", []byte("{}"))
	if err := deleteStateBuckets(ctx, c, stGCP, []string{"mine", "foreign"}); err == nil {
		t.Fatal("another project's bucket is deleted")
	}
	if objectCount(t, c, "mine") != 1 || objectCount(t, c, "foreign") != 1 {
		t.Fatal("something was deleted")
	}
	if err := deleteStateBuckets(ctx, c, stGCP, []string{"mine", "gone"}); err != nil {
		t.Fatal(err)
	}
	if ok, err := CheckStateBucket(ctx, c, stGCP, "mine"); err != nil || ok {
		t.Errorf("the bucket is still there: %v %v", ok, err)
	}
	// Something else in the bucket keeps it.
	gcs.AddBucket("shared", 42, state)
	gcs.Put("shared", "notes.txt", []byte("n"))
	if err := deleteStateBuckets(ctx, c, stGCP, []string{"shared"}); err == nil || objectCount(t, c, "shared") != 1 {
		t.Errorf("the owner's object: %v", err)
	}
}

func TestTeardownDeletesOnlyFugarosData(t *testing.T) {
	ctx := context.Background()
	dbFake, fsFake := gcpfake.NewRTDB(t), gcpfake.NewFirestore(t)
	db, err := rtdb.New(dbFake.URL, rtdb.Auth{Source: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "t"})})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	fsc, err := firestore.New(fsFake.URL, stGCP, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "t"}))
	if err != nil {
		t.Fatal(err)
	}
	fsFake.SetDatabase("us-east5")
	d := fugaroData{db: db, fs: fsc, project: "acme", gcpProject: stGCP, firebaseProject: stGCP}
	seed := func(project string) {
		dbFake.Set("fugaro/mark", map[string]any{"managed_by": markBy, "project": project, "gcp_project": stGCP, "version": 1})
		dbFake.Set("runs/a/b", 1)
		dbFake.Set("theirs/x", 1)
		s := FirestoreStep{FP: stGCP, Project: project, GCPProject: stGCP}
		fsFake.Set(FirestoreMetaCollection, FirestoreMarkDoc, s.mark().fields("v1.0.0"))
		fsFake.Set("runIndex", "r1", map[string]any{"a": "b"})
		fsFake.Set("theirs", "doc", map[string]any{"a": "b"})
	}
	seed("other")
	if err := deleteFugaroData(ctx, d, io.Discard); err == nil || dbFake.Value("runs/a/b") == nil || len(fsFake.IDs("runIndex")) != 1 {
		t.Fatalf("another installation's data: %v", err)
	}
	seed("acme")
	if err := deleteFugaroData(ctx, d, io.Discard); err != nil {
		t.Fatal(err)
	}
	if dbFake.Value("runs") != nil || dbFake.Value("fugaro") != nil || dbFake.Value("theirs/x") == nil {
		t.Errorf("Realtime Database: runs %v, theirs %v", dbFake.Value("runs"), dbFake.Value("theirs"))
	}
	if len(fsFake.IDs("runIndex")) != 0 || len(fsFake.IDs(FirestoreMetaCollection)) != 0 || len(fsFake.IDs("theirs")) != 1 {
		t.Error("Firestore was not left with only the other data")
	}
	// A second run finds no mark and is done.
	if err := deleteFugaroData(ctx, d, io.Discard); err != nil || dbFake.Value("theirs/x") == nil {
		t.Error(err)
	}
}

// Every node the deployed rules name is one destroy knows.
func TestTeardownKnowsEveryRulesNode(t *testing.T) {
	gen, err := rules.Generate()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Rules map[string]json.RawMessage `json:"rules"`
	}
	if err := json.Unmarshal(gen, &doc); err != nil {
		t.Fatal(err)
	}
	for n := range doc.Rules {
		if n != ".read" && n != ".write" && n != "fugaro" && !slices.Contains(fugaroNodes, n) {
			t.Errorf("node %q is not in fugaroNodes", n)
		}
	}
}
