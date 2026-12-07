package runview

import (
	"slices"
	"testing"
)

// TestRowRepos: a `runs ls --json` row names its repositories in `all_repos`
// (D3705; C-REPOS, FL2b): the run's written repository first, then the task's
// read-only context repositories in the task's own order, without duplicates
// and without empty names. The order is the one the console's and `watch`'s
// repos cell shortens, so both read the same list.
func TestRowRepos(t *testing.T) {
	cases := []struct {
		name    string
		repo    string
		context []string
		want    []string
	}{
		{"the written repository alone", "o/api", nil, []string{"o/api"}},
		{
			"the written repository then its context, in the task's order",
			"o/api", []string{"o/web", "o/db", "o/ui"},
			[]string{"o/api", "o/web", "o/db", "o/ui"},
		},
		{
			"a context repeating the written repository is dropped",
			"o/api", []string{"o/api", "o/web"},
			[]string{"o/api", "o/web"},
		},
		{
			"a repeated context repository is dropped",
			"o/api", []string{"o/web", "o/web"},
			[]string{"o/api", "o/web"},
		},
		{
			"an empty context name is dropped",
			"o/api", []string{"", "o/web"},
			[]string{"o/api", "o/web"},
		},
		{"a run with no repository names none", "", nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := *spec
			s.Repo, s.ContextRepos = tc.repo, tc.context
			row := Join(Input{Task: &s}, prices, now)
			if !slices.Equal(row.AllRepos, tc.want) {
				t.Fatalf("AllRepos = %v, want %v", row.AllRepos, tc.want)
			}
		})
	}

	// A run whose task could not be read names no repositories at all, rather
	// than the empty name its `repo` would carry: absence is "no list", and the
	// console then falls back to the row's `repo` alone.
	row := Join(Input{RunID: "20260927-100000-abcd"}, prices, now)
	if len(row.AllRepos) != 0 {
		t.Fatalf("AllRepos = %v, want none", row.AllRepos)
	}
}
