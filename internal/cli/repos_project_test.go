package cli

//fugaro:labels repos

import (
	"errors"
	"strings"
	"testing"
)

func TestReposViewProjectEntry(t *testing.T) {
	const entry, local, named = "bitbucket/acme/core/*", "bitbucket/acme/other", "bitbucket/acme/x"
	f := newProjectFixture(t, "")
	viewCatalogNode(t, f.db, []string{entry, "bitbucket/acme/core/app"})
	fake := &fakeProjects{keys: map[string]string{local: "CORE", named: "core"}}
	useFakeProjects(t, fake)

	v := viewOf(t, f.path, f.db, named)
	for _, c := range []string{local, named} {
		if p := viewRow(t, v, c).Published; !p.Admitted || p.Pattern != entry {
			t.Errorf("%s: published %+v, want admitted by %s", c, p, entry)
		}
	}
	for _, c := range canonicalsOf(v) {
		if strings.HasPrefix(c, "bitbucket/acme/core/") {
			t.Errorf("the project entry %s drew a row", c)
		}
	}

	fake.err, fake.keys = errors.New("boom"), nil
	v = viewOf(t, f.path, f.db, named)
	if v.Named.Enrolled || !strings.Contains(v.Named.State, "boom") {
		t.Errorf("a failed lookup reads %+v, want it undecided naming the cause", v.Named)
	}
	p := viewRow(t, v, local).Published
	if got := reposLsPublishedCell(p); !strings.Contains(got, "unknown") {
		t.Errorf("a failed lookup prints %q", got)
	}
}

func TestReposRmProjectEntry(t *testing.T) {
	const entry = "bitbucket/acme/core/*"
	newProjectFixture(t, "")
	useFakeProjects(t, &fakeProjects{keys: map[string]string{"bitbucket/acme/other": "CORE", "bitbucket/acme/x": "CORE"}})
	for _, args := range [][]string{{"project", "policy", "publish"}, {"project", "repos", "add", entry, "--allow-list-only"}} {
		if _, _, err := execute(t, args...); err != nil {
			t.Fatal(err)
		}
	}
	_, _, err := execute(t, "project", "repos", "rm", "bitbucket/acme/x")
	if err == nil || !strings.Contains(err.Error(), "the pattern "+entry+" admits it") {
		t.Errorf("rm of a repository the project entry admits: %v", err)
	}
	out, _, err := execute(t, "project", "repos", "rm", "bitbucket/acme/other")
	if err != nil || !strings.Contains(out, entry+" still admits it") {
		t.Errorf("rm with the project entry left: %v\n%s", err, out)
	}
	if still, by, err := admittedBy(nil, nil, []string{entry, "bitbucket/acme/*"}, entry); err != nil || !still || by != "bitbucket/acme/*" {
		t.Errorf("a project entry inside its workspace's: %v %q %v", still, by, err)
	}
}
