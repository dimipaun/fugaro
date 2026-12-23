package cli

//fugaro:labels repos

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/rtdb"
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
	got := seenNote(seenRepo{Name: local, Provider: "bitbucket"}, reposViewPublishedOf(v.Allow, local))
	if !strings.Contains(got, "unknown") || strings.Contains(got, "not admitted") || strings.Contains(got, "repos add") {
		t.Errorf("a failed lookup's seen note reads %q", got)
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

func TestReposBulkThroughProjectEntry(t *testing.T) {
	const entry = "bitbucket/ws/one/*"
	w := newBulkWorld(t, entry)
	w.serve(t, nil, wsProjects, 0)
	useFakeProjects(t, &fakeProjects{keys: map[string]string{"bitbucket/ws/app-one": "ONE"}})
	out, errOut, err := w.bulk(t, "bitbucket/ws/*")
	if err != nil || !strings.Contains(out, "bitbucket/ws/app-one: done: enrolled") || w.openedOf("bitbucket/ws/app-one") != 1 {
		t.Errorf("bulk enrolment through a project entry: %v\n%s%s", err, out, errOut)
	}
}

func TestReposBulkDoesNotAskAboutEnrolled(t *testing.T) {
	w := newBulkWorldOver(t, strings.Replace(enrolRigLocal, "\nrepos:\n", "\nrepos:\n  ws/app-two: { provider: bitbucket }\n", 1), "bitbucket/ws/one/*")
	w.serve(t, nil, wsProjects, 0)
	f := &fakeProjects{keys: map[string]string{"bitbucket/ws/app-one": "ONE"}}
	useFakeProjects(t, f)
	out, errOut, err := w.bulk(t, "bitbucket/ws/*")
	if err != nil || !strings.Contains(out, "bitbucket/ws/app-two: done: already enrolled") {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	for _, names := range f.asked {
		if slices.Contains(names, "bitbucket/ws/app-two") {
			t.Errorf("asked about an enrolled repository: %v", f.asked)
		}
	}
}

func TestReposBulkSharedLookupFails(t *testing.T) {
	// Named, so no listing answers for them.
	const one, two = "bitbucket/ws/app-one", "bitbucket/ws/app-two"
	w := newBulkWorld(t, "bitbucket/ws/one/*")
	useFakeProjects(t, &fakeProjects{err: errors.New("boom")})
	out, errOut, _ := w.bulk(t, one, two)
	if !strings.Contains(out, one+": unread:") || w.openedOf(one) != 0 {
		t.Errorf("a failed lookup is not unread:\n%s%s", out, errOut)
	}
}

// Listed repositories that cannot be enrolled cost no lookup, so they cannot
// keep the others from being enrolled.
func TestReposBulkListedWithoutFugaroYAMLAsksNothing(t *testing.T) {
	w := newBulkWorld(t, "bitbucket/ws/one/*", "bitbucket/ws/two/*")
	w.noYAML["bitbucket/ws/app-one"] = true
	w.serve(t, nil, wsProjects[1:], 0)
	f := &fakeProjects{err: errors.New("boom")}
	useFakeProjects(t, f)
	out, errOut, err := w.bulk(t, "bitbucket/ws/*")
	if err != nil || !strings.Contains(out, "bitbucket/ws/app-one: skipped: no fugaro.yaml") || !strings.Contains(out, "bitbucket/ws/app-two: done: enrolled") {
		t.Errorf("%v\n%s%s", err, out, errOut)
	}
	if len(f.asked) != 0 {
		t.Errorf("asked for what the listing says: %v", f.asked)
	}
}

func TestProjectSyncProjectLookupFails(t *testing.T) {
	f := bitbucketPolicyFixture(t, "bitbucket/acme/core/*")
	newBitbucketSyncRig(t, "acme/new")
	useFakeProjects(t, &fakeProjects{err: errors.New("boom")})
	out, errOut, err := executeStdin(t, "token-not-a-real-credential-abcdef\n", "project", "sync", "--bitbucket", "acme")
	if err != nil || strings.Contains(out, "already admits every one") || !strings.Contains(errOut, "boom") {
		t.Errorf("sync over a failed lookup: %v\n%s%s", err, out, errOut)
	}
	if got := publishedPolicy(t, f).AllowRepos; !slices.Equal(got, []string{"bitbucket/acme/core/*"}) {
		t.Errorf("allow_repos = %v after a failed lookup, want it unchanged", got)
	}
}

func TestRefuseRemovalWhileLiveProject(t *testing.T) {
	const entry, repo = "bitbucket/acme/core/*", "acme/x"
	for name, tc := range map[string]struct {
		f    *fakeProjects
		want string
	}{
		"in the project": {&fakeProjects{keys: map[string]string{"bitbucket/" + repo: "CORE"}}, "are live"},
		"other project":  {&fakeProjects{keys: map[string]string{"bitbucket/" + repo: "archive"}}, ""},
		"lookup fails":   {&fakeProjects{err: errors.New("boom")}, "boom"},
	} {
		f := newProjectFixture(t, "")
		useFakeProjects(t, tc.f)
		f.db.Set("agents", map[string]any{"s": map[string]any{"20261217-120000-2a1c": budget.AgentEntry{Repo: repo, StartedAt: time.Now().UnixMilli()}}})
		lc, err := localcfg.Load(f.path)
		if err != nil {
			t.Fatal(err)
		}
		db, err := rtdb.New(f.db.URL, rtdb.Auth{IDToken: func() string { return "" }})
		if err != nil {
			t.Fatal(err)
		}
		err = refuseRemovalWhileLive(context.Background(), db, lc, newBBProjects(lc), nil, []string{entry}, nil, "", "")
		if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
