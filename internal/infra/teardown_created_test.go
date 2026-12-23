package infra

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	crm "google.golang.org/api/cloudresourcemanager/v1"
	"google.golang.org/api/option"
	storage "google.golang.org/api/storage/v1"

	"github.com/dimipaun/fugaro/internal/gcpfake"
)

const tdProject, tdGCP = "acme", "proj-1234"

// teardownCreatedRig is a project with the given fugaro_created label ("" for
// none) and, when marked, the managed label and the marker.
func teardownCreatedRig(t *testing.T, created string, marked bool) (*Clients, *gcpfake.CRM, *gcpfake.GCS) {
	t.Helper()
	ctx := context.Background()
	crmFake, gcs := gcpfake.NewCRM(t), gcpfake.NewGCS(t)
	crmFake.AddProject(tdGCP, 42)
	gcs.AddProject(tdGCP, 42)
	gcs.AddBucket("fugaro-runs-"+tdGCP, 42, map[string]string{"fugaro": "managed"})
	labels := map[string]string{}
	if created != "" {
		labels["fugaro_created"] = created
	}
	if marked {
		labels["fugaro_managed"] = "true"
		gcs.Put("fugaro-runs-"+tdGCP, "fugaro/managed.json", []byte(`{"version":1,"gcp_project":"`+tdGCP+`"}`))
	}
	crmFake.SetLabels(tdGCP, labels)
	cs, err := crm.NewService(ctx, option.WithEndpoint(crmFake.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	ss, err := storage.NewService(ctx, option.WithEndpoint(gcs.URL+"/storage/v1/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	return &Clients{CRM: cs, Storage: ss}, crmFake, gcs
}

func planCreated(t *testing.T, c *Clients, firebase string) createdTeardown {
	t.Helper()
	p, err := planCreatedTeardown(context.Background(), c, tdProject, tdGCP, firebase)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTeardownCreatedNeedsTheLabelAndTheMark(t *testing.T) {
	for _, tc := range []struct {
		name, label  string
		marked, want bool
	}{
		{"both", "true", true, true},
		{"label only", "true", false, false},
		{"mark only", "", true, false},
		{"neither", "", false, false},
	} {
		c, f, _ := teardownCreatedRig(t, tc.label, tc.marked)
		if got := planCreated(t, c, "").Created; got != tc.want {
			t.Errorf("%s: created %v, want %v", tc.name, got, tc.want)
		}
		err := deleteCreatedProject(context.Background(), c, tdProject, tdGCP, io.Discard)
		if tc.want != (err == nil) || tc.want != slices.Equal(f.Deletes(), []string{tdGCP}) || (!tc.want && len(f.Deletes()) != 0) {
			t.Errorf("%s: delete %v, deleted %v", tc.name, err, f.Deletes())
		}
	}
}

func TestTeardownAdoptedTakesTheInstalledPath(t *testing.T) {
	c, f, _ := teardownCreatedRig(t, "adopted", true)
	if planCreated(t, c, "").Created {
		t.Error("an adopted project is planned as created")
	}
	if err := deleteCreatedProject(context.Background(), c, tdProject, tdGCP, io.Discard); err == nil || len(f.Deletes()) != 0 {
		t.Errorf("delete %v, deleted %v", err, f.Deletes())
	}
}

func TestTeardownSeparateFirebaseIsLeftToTheOwner(t *testing.T) {
	c, f, _ := teardownCreatedRig(t, "true", true)
	p := planCreated(t, c, "fb-5678")
	if len(p.OwnerSteps) != 1 || !strings.Contains(p.OwnerSteps[0], "fb-5678") {
		t.Errorf("owner steps %q", p.OwnerSteps)
	}
	if got := planCreated(t, c, tdGCP).OwnerSteps; len(got) != 0 {
		t.Errorf("the same project is named: %q", got)
	}
	if err := deleteCreatedProject(context.Background(), c, tdProject, tdGCP, io.Discard); err != nil || !slices.Equal(f.Deletes(), []string{tdGCP}) {
		t.Errorf("delete %v, deleted %v", err, f.Deletes())
	}
}

func TestTeardownPendingDeletionCountsAsDone(t *testing.T) {
	c, f, _ := teardownCreatedRig(t, "true", true)
	f.SetLifecycle(tdGCP, "DELETE_REQUESTED")
	var out strings.Builder
	if err := deleteCreatedProject(context.Background(), c, tdProject, tdGCP, &out); err != nil || len(f.Deletes()) != 0 {
		t.Fatalf("delete %v, deleted %v", err, f.Deletes())
	}
	if !strings.Contains(out.String(), "30 days") {
		t.Errorf("output %q does not state the restore window", out.String())
	}
}

func TestTeardownUnbelievedMarkDeletesNothing(t *testing.T) {
	const bucket = "fugaro-runs-" + tdGCP
	for _, tc := range []struct {
		name      string
		break_    func(*gcpfake.CRM, *gcpfake.GCS)
		installed bool
	}{
		{"bucket 403", func(_ *gcpfake.CRM, g *gcpfake.GCS) {
			g.RefusePath("/b/"+bucket, 403, "PERMISSION_DENIED", "", "no")
		}, false},
		{"marker 403", func(_ *gcpfake.CRM, g *gcpfake.GCS) {
			g.RefusePath("managed.json", 403, "PERMISSION_DENIED", "", "no")
		}, false},
		{"marker 500", func(_ *gcpfake.CRM, g *gcpfake.GCS) {
			g.RefusePath("managed.json", 500, "INTERNAL", "", "no")
		}, false},
		{"unknown version", func(_ *gcpfake.CRM, g *gcpfake.GCS) {
			g.Put(bucket, "fugaro/managed.json", []byte(`{"version":99,"gcp_project":"`+tdGCP+`"}`))
		}, false},
		{"project read fails", func(f *gcpfake.CRM, _ *gcpfake.GCS) {
			f.FailGet(tdGCP, 403, "PERMISSION_DENIED", "no")
		}, false},
		{"marker 404", func(_ *gcpfake.CRM, g *gcpfake.GCS) { g.Remove(bucket, "fugaro/managed.json") }, true},
		{"no label, marker present", func(*gcpfake.CRM, *gcpfake.GCS) {}, false},
		{"no label, marker 403", func(_ *gcpfake.CRM, g *gcpfake.GCS) {
			g.RefusePath("managed.json", 403, "PERMISSION_DENIED", "", "no")
		}, false},
		{"no label, marker 500", func(_ *gcpfake.CRM, g *gcpfake.GCS) {
			g.RefusePath("managed.json", 500, "INTERNAL", "", "no")
		}, false},
		{"no label, bucket 403", func(_ *gcpfake.CRM, g *gcpfake.GCS) {
			g.RefusePath("/b/"+bucket, 403, "PERMISSION_DENIED", "", "no")
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			noLabel := strings.HasPrefix(tc.name, "no label")
			c, f, g := teardownCreatedRig(t, "true", !noLabel)
			if noLabel {
				g.Put(bucket, "fugaro/managed.json", []byte(`{"version":1,"gcp_project":"`+tdGCP+`"}`))
			}
			tc.break_(f, g)
			p, err := planCreatedTeardown(context.Background(), c, tdProject, tdGCP, "")
			if tc.installed != (err == nil) || p.Created {
				t.Errorf("plan: created %v, err %v", p.Created, err)
			}
			if err := deleteCreatedProject(context.Background(), c, tdProject, tdGCP, io.Discard); err == nil || len(f.Deletes()) != 0 {
				t.Errorf("delete %v, deleted %v", err, f.Deletes())
			}
		})
	}
}

// A pending project is read no further: with no terraform to open, planning or
// applying its roots would fail.
func TestTeardownPendingReadsNoRoot(t *testing.T) {
	ctx := context.Background()
	c, f, _ := teardownCreatedRig(t, "true", true)
	f.SetLifecycle(tdGCP, lifecyclePendingDelete)
	p, err := PlanTeardown(ctx, TeardownInput{Clients: c, Project: tdProject, GCPProject: tdGCP, FirebaseProject: "fb-5678"})
	if err != nil || !p.Pending || len(p.Roots) != 0 || !strings.Contains(strings.Join(p.OwnerSteps, "\n"), "check the Firebase project fb-5678") {
		t.Fatalf("plan %+v, %v", p, err)
	}
	if err := Quiesce(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := ApplyTeardown(ctx, p, io.Discard); err != nil {
		t.Fatal(err)
	}
}
