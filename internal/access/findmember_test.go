package access

import (
	"errors"
	"testing"
)

func TestFindMemberIgnoresCaseAndNeverChooses(t *testing.T) {
	grant := func(user string) Grant { return Grant{User: user, Role: RoleViewer, Scope: Scope{Kind: ScopeProject}} }
	for name, c := range map[string]struct {
		in   Input
		want string
		err  error
	}{
		"nobody":                      {in: Input{Grants: []Grant{grant("user:bob@corp.com")}}},
		"the same spelling":           {in: Input{Grants: []Grant{grant("user:alice@corp.com")}}, want: "user:alice@corp.com"},
		"another case":                {in: Input{Grants: []Grant{grant("user:Alice@corp.com")}}, want: "user:Alice@corp.com"},
		"an implicit admin":           {in: Input{Implicit: []string{"user:ALICE@corp.com"}}, want: "user:ALICE@corp.com"},
		"one person's several grants": {in: Input{Grants: []Grant{grant("user:Alice@corp.com"), grant("user:Alice@corp.com")}}, want: "user:Alice@corp.com"},
		"two spellings":               {in: Input{Grants: []Grant{grant("user:alice@corp.com"), grant("user:Alice@corp.com")}}, err: ErrAmbiguousMember},
		"two spellings, one implicit": {in: Input{Implicit: []string{"user:alice@corp.com"}, Grants: []Grant{grant("user:Alice@corp.com")}}, want: "user:Alice@corp.com"},
		"two implicit spellings":      {in: Input{Implicit: []string{"user:alice@corp.com", "user:Alice@corp.com"}}, err: ErrAmbiguousMember},
		"a long s that folds to s":    {in: Input{Grants: []Grant{grant("user:alice@corp.com\u017f")}}},
	} {
		got, err := FindMember(c.in, "user:alice@corp.com")
		if got != c.want || !errors.Is(err, c.err) {
			t.Errorf("%s: %q, %v; want %q, %v", name, got, err, c.want, c.err)
		}
	}
	if SameAddress("mike@corp.com", "mi\u212ae@corp.com") {
		t.Error("the Kelvin sign passed for a k")
	}
}
