package watch

//fugaro:labels core

import (
	"slices"
	"testing"
)

func TestWatchAllReposBareName(t *testing.T) {
	got := allRepos("o/api", []string{"o/web@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "o/db"})
	if want := []string{"o/api", "o/web", "o/db"}; !slices.Equal(got, want) {
		t.Fatalf("all_repos = %v, want %v", got, want)
	}
}
