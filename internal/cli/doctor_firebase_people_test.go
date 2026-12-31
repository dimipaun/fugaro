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
