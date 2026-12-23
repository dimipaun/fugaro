package access

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

type fakeProjects struct {
	key string
	err error
}

func (f fakeProjects) RepoProject(context.Context, string) (projectpolicy.RepoProject, error) {
	return projectpolicy.RepoProject{Key: f.key}, f.err
}

const projectRepo = "bitbucket/ws/app"

func TestPatternSubsetProject(t *testing.T) {
	for _, c := range []struct {
		grantee, grantor string
		want             bool
	}{
		{"bitbucket/ws/core/*", "bitbucket/ws/*", true},
		{"bitbucket/ws/core/*", "*/ws/*", true},
		{"bitbucket/ws/core/*", "*", true},
		{"bitbucket/ws/core/app", "bitbucket/ws/app*", true},
		{"bitbucket/ws/core/*", "bitbucket/ws/app*", false},
		{"bitbucket/ws/core/*", "bitbucket/other/*", false},
		{"bitbucket/ws/core/app", "bitbucket/ws/core/*", true},
		{"bitbucket/ws/core/*", "bitbucket/ws/core/*", true},
		{"bitbucket/ws/core/*", "bitbucket/ws/core/app", false},
		{"bitbucket/ws/core/*", "bitbucket/ws/archive/*", false},
		{"bitbucket/ws/core/*", "bitbucket/ws/*/*", false},
		{"bitbucket/ws/core/*", "*/ws/core/*", false},
		{"bitbucket/ws/*", "bitbucket/ws/core/*", false},
		{"bitbucket/ws/app", "bitbucket/ws/core/*", false},
	} {
		if got := PatternInside(c.grantee, c.grantor); got != c.want {
			t.Errorf("PatternInside(%q, %q) = %v", c.grantee, c.grantor, got)
		}
	}
}

func TestEffectiveAdmitsByProject(t *testing.T) {
	ctx := context.Background()
	core := scope(t, "bitbucket/ws/core/*")
	in := knows(grant(alice, RoleOperator, core))
	for _, c := range []struct {
		name  string
		allow []string
		key   string
		want  Role
	}{
		{"both gates by project", []string{"bitbucket/ws/core/*"}, "CORE", RoleOperator},
		{"scope only", []string{"bitbucket/ws/*"}, "CORE", RoleOperator},
		{"other project", []string{"bitbucket/ws/*"}, "ARCH", RoleNone},
		{"not admitted", []string{"bitbucket/ws/archive/*"}, "CORE", RoleNone},
	} {
		in.AllowRepos = c.allow
		r := fakeProjects{key: c.key}
		if got, err := EffectiveIn(ctx, r, in, alice, projectRepo); got != c.want || err != nil {
			t.Errorf("%s: %q, %v", c.name, got, err)
		}
		if got, err := AllowedIn(ctx, r, in, alice, ActionLaunch, projectRepo); got != (c.want == RoleOperator) || err != nil {
			t.Errorf("%s: AllowedIn = %v, %v", c.name, got, err)
		}
		got, err := KnownMatchesIn(ctx, r, nil, core, []string{projectRepo})
		if slices.Contains(got, projectRepo) != (c.key == "CORE") || err != nil {
			t.Errorf("%s: KnownMatchesIn = %v, %v", c.name, got, err)
		}
	}
	if got := Effective(in, alice, projectRepo); got != RoleNone {
		t.Errorf("Effective without a resolver = %q", got)
	}
}

func TestScopeResolverErrorRefuses(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("boom")
	r := fakeProjects{err: boom}
	core := scope(t, "bitbucket/ws/core/*")
	in := knows(grant(alice, RoleOperator, core))
	for _, allow := range [][]string{{"bitbucket/ws/core/*"}, {"bitbucket/ws/*"}} {
		in.AllowRepos = allow
		if got, err := EffectiveIn(ctx, r, in, alice, projectRepo); got != RoleNone || !errors.Is(err, boom) {
			t.Errorf("%v: EffectiveIn = %q, %v", allow, got, err)
		}
		if got, err := AllowedIn(ctx, r, in, alice, ActionLaunch, projectRepo); got || !errors.Is(err, boom) {
			t.Errorf("%v: AllowedIn = %v, %v", allow, got, err)
		}
	}
	// The allow_repos gate comes first, so its error refuses an implicit admin
	// and an all-repos grant too.
	admin := knows(grant(alice, RoleOperator, scope(t, "all-repos")))
	admin.AllowRepos, admin.Implicit = []string{"bitbucket/ws/core/*"}, []string{bob}
	for _, who := range []string{alice, bob} {
		if got, err := EffectiveIn(ctx, r, admin, who, projectRepo); got != RoleNone || !errors.Is(err, boom) {
			t.Errorf("%s: EffectiveIn = %q, %v", who, got, err)
		}
	}
	if got, err := KnownMatchesIn(ctx, r, nil, core, []string{projectRepo}); got != nil || !errors.Is(err, boom) {
		t.Errorf("KnownMatchesIn = %v, %v", got, err)
	}
}
