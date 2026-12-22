package infra

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gcpfake"
)

const (
	daCompute = "serviceAccount:123-compute@developer.gserviceaccount.com"
	daAppspot = "serviceAccount:proj-1234@appspot.gserviceaccount.com"
	daOther   = "serviceAccount:fugaro-runner@proj-1234.iam.gserviceaccount.com"
	daUser    = "user:a@example.com"
)

func roleMembers(f *cloud, role string, conditional bool) []string {
	var out []string
	for _, b := range f.crm.Policy("proj-1234") {
		if b.Role == role && (b.Condition != nil) == conditional {
			out = append(out, b.Members...)
		}
	}
	return out
}

func TestRemoveDefaultAccountRolesIsAnEtagdMemberEdit(t *testing.T) {
	f := newCloud(t)
	f.crm.SetPolicy("proj-1234", gcpfake.Binding{Role: "roles/editor", Members: []string{daCompute, daAppspot, daUser}})
	f.crm.ConflictPolicyWrites("proj-1234", 1)
	got, err := RemoveDefaultAccountRoles(context.Background(), f.c, "proj-1234")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"123-compute@developer.gserviceaccount.com (roles/editor)", "proj-1234@appspot.gserviceaccount.com (roles/editor)"}; !slices.Equal(got, want) {
		t.Errorf("removed = %v, want %v", got, want)
	}
	if w := f.crm.PolicyWrites("proj-1234"); len(w) != 1 || w[0].Version != 3 || w[0].Etag == "" {
		t.Errorf("writes = %+v, want the one retried after the conflict, at version 3 with the etag", w)
	}
	if m := roleMembers(f, "roles/editor", false); !slices.Equal(m, []string{daUser}) {
		t.Errorf("editors = %v, want only the person", m)
	}
}

func TestRemoveDefaultAccountRolesKeepsOtherMembers(t *testing.T) {
	f := newCloud(t)
	f.crm.SetPolicy("proj-1234",
		gcpfake.Binding{Role: "roles/owner", Members: []string{daCompute, daUser, daOther}},
		gcpfake.Binding{Role: "roles/editor", Members: []string{daOther}},
		gcpfake.Binding{Role: "roles/viewer", Members: []string{daCompute}},
		gcpfake.Binding{Role: "roles/run.invoker", Members: []string{daCompute}})
	if _, err := RemoveDefaultAccountRoles(context.Background(), f.c, "proj-1234"); err != nil {
		t.Fatal(err)
	}
	if m := roleMembers(f, "roles/owner", false); !slices.Equal(m, []string{daUser, daOther}) {
		t.Errorf("owners = %v", m)
	}
	for role, want := range map[string]string{"roles/editor": daOther, "roles/viewer": daCompute, "roles/run.invoker": daCompute} {
		if m := roleMembers(f, role, false); !slices.Equal(m, []string{want}) {
			t.Errorf("%s = %v, want %s kept", role, m, want)
		}
	}
}

func TestRemoveDefaultAccountRolesKeepsAConditionalBinding(t *testing.T) {
	f := newCloud(t)
	cond := &gcpfake.IAMCondition{Title: "t", Expression: "request.time < timestamp('2030-01-01T00:00:00Z')"}
	f.crm.SetPolicy("proj-1234",
		gcpfake.Binding{Role: "roles/editor", Members: []string{daCompute}, Condition: cond},
		gcpfake.Binding{Role: "roles/editor", Members: []string{daCompute, daUser}})
	if _, err := RemoveDefaultAccountRoles(context.Background(), f.c, "proj-1234"); err != nil {
		t.Fatal(err)
	}
	if m := roleMembers(f, "roles/editor", true); !slices.Equal(m, []string{daCompute}) {
		t.Errorf("the conditional binding = %v, want it kept whole", m)
	}
	if m := roleMembers(f, "roles/editor", false); !slices.Equal(m, []string{daUser}) {
		t.Errorf("the plain binding = %v", m)
	}
}

func TestRemoveDefaultAccountRolesWritesNothingWhenThereIsNothing(t *testing.T) {
	f := newCloud(t)
	f.crm.SetPolicy("proj-1234", gcpfake.Binding{Role: "roles/editor", Members: []string{daUser, daOther}})
	got, err := RemoveDefaultAccountRoles(context.Background(), f.c, "proj-1234")
	if err != nil || len(got) != 0 || len(f.crm.PolicyWrites("proj-1234")) != 0 {
		t.Errorf("removed %v, writes %v, err %v: nothing to remove, nothing to write", got, f.crm.PolicyWrites("proj-1234"), err)
	}
}

func TestRemoveDefaultAccountRolesGivesUpUnderContinualConflict(t *testing.T) {
	f := newCloud(t)
	f.crm.SetPolicy("proj-1234", gcpfake.Binding{Role: "roles/editor", Members: []string{daCompute}})
	f.crm.ConflictPolicyWrites("proj-1234", 99)
	_, err := RemoveDefaultAccountRoles(context.Background(), f.c, "proj-1234")
	if err == nil || !strings.Contains(err.Error(), "kept changing") {
		t.Errorf("err = %v", err)
	}
}
