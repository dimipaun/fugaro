package runview

//fugaro:labels core

import (
	"slices"
	"testing"
)

func TestRunviewAllReposBareNames(t *testing.T) {
	got := rowRepos("o/api", []string{"o/web@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "o/db", "o/web", "o/api@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"})
	if want := []string{"o/api", "o/web", "o/db"}; !slices.Equal(got, want) {
		t.Fatalf("all_repos = %v, want %v", got, want)
	}
}
