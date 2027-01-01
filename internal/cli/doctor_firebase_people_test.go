package cli

//fugaro:labels doctor

import (
	"strings"
	"testing"

	crm "google.golang.org/api/cloudresourcemanager/v1"
	"google.golang.org/api/option"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

func TestDoctorNamesAPersonWithoutTheFirebaseRoles(t *testing.T) {
	fake := gcpfake.NewCRM(t)
	fake.AddProject("proj-1234", 1)
	c, err := crm.NewService(t.Context(), option.WithEndpoint(fake.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	db := gcpfake.NewRTDB(t)
	lc := &localcfg.Config{Name: "aurora", GCPProject: "proj-1234", Budget: &localcfg.Budget{FirebaseProject: "proj-1234", RTDBURL: db.URL}, Endpoints: localcfg.Endpoints{NoAuth: true}}
	// This machine's list is behind the roster: it lacks one and holds one revoked.
	lc.Terraform.Operators = []string{"user:Old@example.com", "user:revoked@example.com"}
	db.Set(accesslib.PathNode, accessNodeDoc(
		userStored(t, "user:old@example.com", accesslib.RoleAdmin, "project"),
		userStored(t, "user:new@example.com", accesslib.RoleOperator, "project"),
		userStored(t, "user:repo@example.com", accesslib.RoleOperator, "all-repos")))
	grant := func(last ...string) {
		var bs []gcpfake.Binding
		for i, role := range infra.FirebasePersonRoles {
			m := []string{"user:old@example.com", "user:new@example.com"}
			if i == len(infra.FirebasePersonRoles)-1 {
				m = last
			}
			bs = append(bs, gcpfake.Binding{Role: role, Members: m})
		}
		fake.SetPolicy("proj-1234", bs...)
	}

	grant("user:old@example.com")
	got := doctorFirebasePeople(t.Context(), lc, c)
	if len(got) != 1 || got[0].OK || got[0].Severity != "warning" || !strings.HasPrefix(got[0].Problem, "user:new@example.com cannot") {
		t.Fatalf("a person short of one role: %+v", got)
	}
	grant("user:old@example.com", "user:new@example.com")
	if got = doctorFirebasePeople(t.Context(), lc, c); len(got) != 1 || !got[0].OK {
		t.Fatalf("everyone holds the roles: %+v", got)
	}

	db.DenyRead(accesslib.PathNode)
	if got = doctorFirebasePeople(t.Context(), lc, c); len(got) != 1 || got[0].OK || got[0].Severity != "info" || !strings.Contains(got[0].Problem, "roster could not be read") {
		t.Fatalf("an unread roster: %+v", got)
	}
}

// Where people sign in through the public service, an operator no update granted
// anything is not short of a role; one it did, and an admin, still are.
func TestDoctorLeavesOutAPersonWhoOnlySignsIn(t *testing.T) {
	fake := gcpfake.NewCRM(t)
	fake.AddProject("proj-1234", 1)
	c, err := crm.NewService(t.Context(), option.WithEndpoint(fake.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	db, run := gcpfake.NewRTDB(t), gcpfake.NewRun(t)
	run.SetServicePolicy(tf.MobileServiceName, gcpfake.Binding{Role: "roles/run.invoker", Members: []string{"allUsers"}})
	lc := &localcfg.Config{Name: "aurora", GCPProject: "proj-1234", Region: "us-east5", Budget: &localcfg.Budget{FirebaseProject: "proj-1234", RTDBURL: db.URL}, Endpoints: localcfg.Endpoints{NoAuth: true, Run: run.URL}}
	lc.Terraform.Operators = []string{"user:Old@Example.com"}
	db.Set(mobileDeploymentPath, map[string]any{"serving": true, "config": "project: aurora", "services": []any{credentialsServiceURL}})
	db.Set(accesslib.PathNode, accessNodeDoc(
		userStored(t, "user:old@example.com", accesslib.RoleOperator, "project"),
		userStored(t, "user:new@example.com", accesslib.RoleOperator, "project"),
		userStored(t, "user:boss@example.com", accesslib.RoleAdmin, "project")))
	got := doctorFirebasePeople(t.Context(), lc, c)
	if len(got) != 1 || !strings.Contains(got[0].Problem, "old@example.com") || !strings.Contains(got[0].Problem, "boss@example.com") || strings.Contains(got[0].Problem, "new@example.com") {
		t.Fatalf("got %+v", got)
	}
}

func TestDoctorFirebasePeopleWithoutARoster(t *testing.T) {
	fake := gcpfake.NewCRM(t)
	fake.AddProject("proj-1234", 1)
	c, err := crm.NewService(t.Context(), option.WithEndpoint(fake.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	db := gcpfake.NewRTDB(t)
	lc := &localcfg.Config{Name: "aurora", GCPProject: "proj-1234", Budget: &localcfg.Budget{FirebaseProject: "proj-1234", RTDBURL: db.URL}, Endpoints: localcfg.Endpoints{NoAuth: true}}
	lc.Terraform.Operators = []string{"user:revoked@example.com"}
	if got := doctorFirebasePeople(t.Context(), lc, c); len(got) != 1 || got[0].OK || got[0].Severity != "info" || !strings.Contains(got[0].Problem, "no roster yet") {
		t.Fatalf("lists never moved into the roster: %+v", got)
	}
	db.Set(accesslib.PathMigrated, true)
	if got := doctorFirebasePeople(t.Context(), lc, c); len(got) != 0 {
		t.Fatalf("a roster of nobody: %+v", got)
	}
}

func TestDoctorNamesAGroupWithoutTheFirebaseRoles(t *testing.T) {
	fake := gcpfake.NewCRM(t)
	fake.AddProject("proj-1234", 1)
	c, err := crm.NewService(t.Context(), option.WithEndpoint(fake.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	db := gcpfake.NewRTDB(t)
	db.Set(accesslib.PathMigrated, true)
	lc := &localcfg.Config{Name: "aurora", GCPProject: "proj-1234", Budget: &localcfg.Budget{FirebaseProject: "proj-1234", RTDBURL: db.URL}, Endpoints: localcfg.Endpoints{NoAuth: true}}
	lc.Terraform.Operators = []string{"group:devs@example.com", "user:revoked@example.com"}
	lc.Terraform.Admins = []string{"group:leads@example.com"}
	grant := func(members ...string) {
		var bs []gcpfake.Binding
		for _, role := range infra.FirebasePersonRoles {
			bs = append(bs, gcpfake.Binding{Role: role, Members: members})
		}
		fake.SetPolicy("proj-1234", bs...)
	}

	grant("group:devs@example.com")
	got := doctorFirebasePeople(t.Context(), lc, c)
	if len(got) != 1 || got[0].OK || got[0].Severity != "info" || got[0].unread || !strings.HasSuffix(got[0].Problem, " proj-1234: group:leads@example.com") || !strings.Contains(got[0].Problem, "may be out of date") {
		t.Fatalf("a group of this machine's lists short of the roles: %+v", got)
	}
	if title := doctorShortProblem(got[0]); title != got[0].Problem {
		t.Errorf("the title %q claims more than the finding", title)
	} else if screen := doctorTitle(title, doctorTitleRoom(got[0].ID)); !strings.Contains(screen, "may be out of date") {
		t.Errorf("the screen cuts the caveat: %q", screen)
	}
	grant("group:devs@example.com", "group:leads@example.com")
	if got = doctorFirebasePeople(t.Context(), lc, c); len(got) != 1 || !got[0].OK {
		t.Fatalf("every group holds the roles: %+v", got)
	}
}

func TestDoctorFirebasePeopleWithoutADatabaseURL(t *testing.T) {
	c, err := crm.NewService(t.Context(), option.WithEndpoint(gcpfake.NewCRM(t).URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	lc := &localcfg.Config{Name: "aurora", GCPProject: "proj-1234", Budget: &localcfg.Budget{FirebaseProject: "fire-1234"}, Endpoints: localcfg.Endpoints{NoAuth: true}}
	got := doctorFirebasePeople(t.Context(), lc, c)
	if len(got) != 1 || got[0].OK || got[0].Severity != "info" || !strings.Contains(got[0].Problem, "budget.rtdb_url") || !strings.HasSuffix(got[0].Fix, " fugaro update") {
		t.Errorf("a Firebase project with no database URL: %+v", got)
	}
}
