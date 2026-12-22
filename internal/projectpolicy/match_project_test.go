package projectpolicy

import "testing"

func TestMatchRepoBitbucketProjectNeverByPath(t *testing.T) {
	for _, p := range []string{"bitbucket/acme/group/*", "bitbucket/acme/group/app", "*/acme/group/app", "bit*/acme/group/*"} {
		if MatchRepo(p, "bitbucket/acme/group/app") || AdmitRepo([]string{p}, "bitbucket/acme/group/app") {
			t.Errorf("%q matched by path", p)
		}
	}
	if !MatchRepo("bitbucket/acme/*", "bitbucket/acme/app") {
		t.Error("the workspace pattern stopped matching")
	}
}

func TestProjectPatternPinWinsOverKey(t *testing.T) {
	const repo = "bitbucket/acme/app"
	pins := ProjectPins{"acme/core": "{aaaa}"}
	for _, tc := range []struct {
		name, pattern, canonical string
		pins                     ProjectPins
		project                  RepoProject
		want                     bool
	}{
		{"key, unpinned", "bitbucket/acme/core/*", repo, nil, RepoProject{Key: "CORE"}, true},
		{"other key", "bitbucket/acme/core/*", repo, nil, RepoProject{Key: "OLD"}, false},
		{"no project", "bitbucket/acme/core/*", repo, nil, RepoProject{}, false},
		{"pinned uuid", "bitbucket/acme/core/*", repo, pins, RepoProject{Key: "RENAMED", UUID: "{AAAA}"}, true},
		{"reused key", "bitbucket/acme/core/*", repo, pins, RepoProject{Key: "CORE", UUID: "{bbbb}"}, false},
		{"empty pin", "bitbucket/acme/core/*", repo, ProjectPins{"acme/core": ""}, RepoProject{Key: "CORE"}, false},
		{"pin in another case", "bitbucket/acme/core/*", repo, ProjectPins{"Acme/CORE": "{aaaa}"}, RepoProject{Key: "CORE", UUID: "{bbbb}"}, false},
		{"wildcard key, pinned", "bitbucket/acme/*/app", repo, ProjectPins{"acme/*": "{aaaa}"}, RepoProject{Key: "*", UUID: "{aaaa}"}, false},
		{"empty key", "bitbucket/acme//app", repo, ProjectPins{"acme/": "{aaaa}"}, RepoProject{UUID: "{aaaa}"}, false},
		{"repo glob", "bitbucket/acme/core/svc-*", repo, nil, RepoProject{Key: "CORE"}, false},
		{"other workspace", "bitbucket/other/core/*", repo, nil, RepoProject{Key: "CORE"}, false},
		{"github", "bitbucket/acme/core/*", "github/acme/app", nil, RepoProject{Key: "CORE"}, false},
		{"workspace pattern", "bitbucket/acme/*", repo, nil, RepoProject{Key: "CORE"}, false},
	} {
		if got := MatchProjectPattern(tc.pattern, tc.pins, tc.canonical, tc.project); got != tc.want {
			t.Errorf("%s: got %v", tc.name, got)
		}
	}
}

func TestProjectPatternWildcardKeyMatchesNothing(t *testing.T) {
	for _, p := range []string{"bitbucket/acme/*/*", "bitbucket/acme/co*/app", "bitbucket/*/core/*", "*/acme/core/*"} {
		if MatchProjectPattern(p, nil, "bitbucket/acme/app", RepoProject{Key: "core"}) {
			t.Errorf("%q matched", p)
		}
	}
}

func TestValidWritePatternProjectForm(t *testing.T) {
	for _, tc := range []struct {
		pattern string
		ok      bool
	}{
		{"*", true},
		{"bitbucket/acme/*", true},
		{"bitbucket/acme/core/*", true},
		{"bitbucket/acme/core/svc-*", true},
		{"*/acme/*", true},
		{"bitbucket/acme/*/*", false},
		{"bitbucket/acme/co*/app", false},
		{"bitbucket/*/core/*", false},
		{"*/acme/core/*", false},
		{"bitbucket/acme", false},
	} {
		if err := ValidWritePattern(tc.pattern); (err == nil) != tc.ok {
			t.Errorf("ValidWritePattern(%q) = %v", tc.pattern, err)
		}
	}
	// Readers must still take what a published node may already hold.
	if err := ValidPattern("bitbucket/acme/co*/*"); err != nil {
		t.Errorf("ValidPattern tightened: %v", err)
	}
}
