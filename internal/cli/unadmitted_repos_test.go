package cli

//fugaro:labels update,doctor

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// unadmitted_repos_test.go pins the owner's ruling of 2026-12-17: update and
// doctor name every repository the config means to run that the published
// allow-list refuses, with the command that enrols it, and never admit one.

// TestUpdateNamesARepositoryAnEmptyPolicyRefuses: a node seeded empty refuses
// the config's repos: entry; update names it and leaves allow_repos alone.
func TestUpdateNamesARepositoryAnEmptyPolicyRefuses(t *testing.T) {
	screenOnly(t)
	node := currentNode()
	node["allow_repos"] = []string{}
	r := newConvergeRig(t, node)
	registerInstallation(t, r.initRig)
	out := convergeOn(t, r, []string{"policy-vs-jobs"})

	want := "the policy refuses its runs: fugaro project repos add github/acme/app --project " + updatedConfig(t).Name
	if strings.Count(out, want) != 1 {
		t.Errorf("the update does not name the refused repository once with %q:\n%s", want, out)
	}
	if got := convergeNode(t, r).AllowRepos; len(got) != 0 {
		t.Errorf("allow_repos = %v after the update, want it left empty: update admits nothing", got)
	}
}

// unadmittedEngine is an update engine over a local config holding yaml, with
// the converge's policy memo already holding allow.
func unadmittedEngine(t *testing.T, yaml string, allow []string) *initEngine {
	t.Helper()
	e, _ := localKeysEngine(t, yaml, &initOptions{})
	e.r.policy = policyReadOnce{done: true, found: true, p: &projectpolicy.Policy{AllowRepos: allow}}
	return e
}

// TestUpdateNamesARetiredProfileEntryBeforeRemovingIt: the retired allow_repos
// entry is named before P5's line says it left the file.
func TestUpdateNamesARetiredProfileEntryBeforeRemovingIt(t *testing.T) {
	e := unadmittedEngine(t, "job_shapes:\n  standard:\n    cpu: 1\n    allow_repos: [github/acme/other]\n", []string{"github/acme/app"})
	e.nameUnadmittedRepos(t.Context())
	e.removeRetiredLocalJobShapeKeys()
	out := e.r.w.(interface{ String() string }).String()
	named := strings.Index(out, "fugaro project repos add github/acme/other --project ")
	removed := strings.Index(out, "removed allow_repos from the local config's job_shapes")
	if named < 0 || removed < 0 || named > removed {
		t.Errorf("want the refused entry named (at %d) before the removal (at %d):\n%s", named, removed, out)
	}
}

// TestUpdateNamesNothingThePolicyAdmits: an entry admitted exactly or by a
// pattern, in either source, gets no line. The rig's config also names bitbucket/acme/sandbox.
func TestUpdateNamesNothingThePolicyAdmits(t *testing.T) {
	for _, allow := range [][]string{{"github/acme/app", "github/acme/other", "bitbucket/acme/sandbox"}, {"github/acme/*", "bitbucket/acme/*"}, {"*"}} {
		e := unadmittedEngine(t, "job_shapes:\n  standard:\n    allow_repos: [github/acme/other]\n", allow)
		e.nameUnadmittedRepos(t.Context())
		if w := e.r.res.Warnings; len(w) > 0 {
			t.Errorf("allow_repos %v: update named %q", allow, w)
		}
	}
}

// TestUnadmittedLinesBatch: past a few repositories the rest is one line, and
// a pattern's command is the one that admits a pattern.
func TestUnadmittedLinesBatch(t *testing.T) {
	refused := []string{"github/a/1", "github/a/2", "github/a/3", "github/a/*", "github/a/5"}
	lines := unadmittedLines(refused, "p")
	if len(lines) != 4 || lines[3] != "2 more the policy refuses: fugaro doctor names them" {
		t.Errorf("lines = %q, want three named and one for the other two", lines)
	}
	for _, l := range lines {
		if len(l) > 140 {
			t.Errorf("%q is over 140 characters", l)
		}
	}
	if got := unadmittedLines([]string{"github/a/*"}, "p")[0]; !strings.HasSuffix(got, "add github/a/* --project p --allow-list-only") {
		t.Errorf("a pattern's line = %q, want --allow-list-only", got)
	}
}

// TestDoctorUncoveredCoversARetiredProfileEntry: doctor's check reads both
// sources, and its fix is update's command.
func TestDoctorUncoveredCoversARetiredProfileEntry(t *testing.T) {
	lc := &localcfg.Config{Name: "p", Repos: map[string]localcfg.Repo{"acme/app": {Provider: "github"}}}
	p := &projectpolicy.Policy{AllowRepos: []string{"github/acme/app"}}
	if c := doctorAllowListUncovered(lc, nil, p); c != nil {
		t.Fatalf("an admitted repos: entry was flagged: %+v", c)
	}
	retired := retiredJobShapeAllowRepos([]byte("job_shapes:\n  standard:\n    allow_repos: [github/acme/other]\n"))
	if !slices.Equal(retired, []string{"github/acme/other"}) {
		t.Fatalf("retired = %v", retired)
	}
	c := doctorAllowListUncovered(lc, retired, p)
	if c == nil || !strings.Contains(c.Problem, "github/acme/other") || !strings.HasPrefix(c.Fix, "fugaro project repos add github/acme/other --project p ") {
		t.Errorf("doctor = %+v, want the retired entry named with update's command", c)
	}
}
