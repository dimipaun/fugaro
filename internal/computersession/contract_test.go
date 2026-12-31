package computersession

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/mobilesession"
)

func TestBindingDependsOnBothParts(t *testing.T) {
	base := Binding("challenge", "key")
	if base == "" || base != Binding("challenge", "key") {
		t.Fatalf("Binding is not stable: %q", base)
	}
	for _, other := range []string{Binding("challenge2", "key"), Binding("challenge", "key2"), Binding("", "key"), Binding("challenge", "")} {
		if other == base {
			t.Errorf("two different logins share the binding %q", base)
		}
	}
	if Binding("", "key") != "" || Binding("challenge", "") != "" {
		t.Error("a login that is missing a part has a binding")
	}
}

func TestSignatureMessageRefusesAnUnknownPurpose(t *testing.T) {
	if got := string(SignatureMessage(PurposeRefresh, "tok")); got != "fugaro-computer-refresh:tok" {
		t.Errorf("refresh message = %q", got)
	}
	if got := string(SignatureMessage(PurposeLogout, "tok")); got != "fugaro-computer-logout:tok" {
		t.Errorf("logout message = %q", got)
	}
	if SignatureMessage("other", "tok") != nil || SignatureMessage(PurposeRefresh, "") != nil {
		t.Error("an unknown purpose or an empty token is signed")
	}
}

func TestAccountForRoles(t *testing.T) {
	for role, want := range map[access.Role]string{
		access.RoleViewer:   "fugaro-person-viewer@proj.iam.gserviceaccount.com",
		access.RoleOperator: "fugaro-person-operator@proj.iam.gserviceaccount.com",
		access.RoleAdmin:    "fugaro-person-operator@proj.iam.gserviceaccount.com",
	} {
		if got, ok := AccountFor(role, "proj"); !ok || got != want {
			t.Errorf("AccountFor(%q) = %q, %v; want %q", role, got, ok, want)
		}
	}
	for _, role := range []access.Role{access.RoleNone, "owner"} {
		if got, ok := AccountFor(role, "proj"); ok || got != "" {
			t.Errorf("AccountFor(%q) = %q, %v; want none", role, got, ok)
		}
	}
	if _, ok := AccountFor(access.RoleViewer, ""); ok {
		t.Error("no project still names an account")
	}
}

func TestRoutesAreNotThePhones(t *testing.T) {
	phones := mobilesession.Routes()
	for _, r := range Routes() {
		if slices.Contains(phones, r) {
			t.Errorf("%s is a phone's route too", r)
		}
	}
	if len(Routes()) != 4 {
		t.Errorf("Routes() = %v", Routes())
	}
}

func TestLoginResponseIgnoresAnUnknownKey(t *testing.T) {
	var got LoginResponse
	if err := json.Unmarshal([]byte(`{"project_id":"acme","role":"operator","later":1}`), &got); err != nil {
		t.Fatal(err)
	}
	if got.ProjectID != "acme" || got.Role != access.RoleOperator {
		t.Errorf("got %+v", got)
	}
}

func TestAddressPathsFoldTheCase(t *testing.T) {
	for name, path := range map[string]func(string) (string, error){MembersRoot: MemberPath, ClosedRoot: ClosedPath} {
		a, err := path("Ana@Example.com")
		b, err2 := path("ana@example.com")
		if err != nil || err2 != nil || a != b || !strings.HasPrefix(a, name+"/") {
			t.Errorf("%q and %q, %v, %v", a, b, err, err2)
		}
	}
}
