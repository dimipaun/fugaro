package watch

import "testing"

// TestShortRepos is the Go half of the repos rule (ShortRepos, C-REPOS of
// docs/console-fixes-dec/implementation-plan.md, D3705). The table is the same
// one console/test/unit/repos.test.ts runs against shortRepos, so the CLI and
// the console spell a run's repositories the same way; the two are the rule
// docs/console-fixes-dec/contract-repos.md states.
func TestShortRepos(t *testing.T) {
	cases := []struct {
		name    string
		repo    string
		context []string
		max     int
		want    string
	}{
		{"the written repo only", "o/api", nil, 2, "api"},
		{"the written repo then context, cut at max", "o/api", []string{"o/web", "o/db", "o/ui"}, 2, "api, web +2"},
		{"every name fits inside max", "o/api", []string{"o/web"}, 2, "api, web"},
		{"max one", "o/api", []string{"o/web", "o/db"}, 1, "api +2"},
		{"max writes every name", "o/api", []string{"o/web"}, 5, "api, web"},
		{"a collision keeps both owners", "o/api", []string{"o2/api", "o/web"}, 2, "o/api, o2/api +1"},
		{"a collision after the cut still keeps the owner", "o/api", []string{"o/web", "o2/api"}, 2, "o/api, web +1"},
		{"a collision among context names keeps their owners", "o/api", []string{"x/web", "y/web"}, 2, "api, x/web +1"},
		{"the same name twice is written once", "o/api", []string{"o/api", "o/web"}, 2, "api, web"},
		{"names without owners", "api", []string{"web", "db"}, 2, "api, web +1"},
		{"no repositories", "", nil, 2, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ShortRepos(tc.repo, tc.context, tc.max); got != tc.want {
				t.Errorf("ShortRepos(%q, %v, %d) = %q, want %q", tc.repo, tc.context, tc.max, got, tc.want)
			}
		})
	}
}
