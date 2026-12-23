package projectpolicy

import (
	"context"
	"slices"
	"strings"
)

// AdmitRepoIn is AdmitRepo, plus project patterns: r is asked only when no
// plain pattern admits and a project pattern names the repository's workspace.
// A nil r admits by no project pattern, and so does a failed or empty answer.
func AdmitRepoIn(ctx context.Context, r ProjectResolver, patterns []string, pins map[string]string, canonical string) (bool, error) {
	if AdmitRepo(patterns, canonical) {
		return true, nil
	}
	c := strings.Split(canonical, "/")
	if r == nil || len(c) != 3 || c[0] != "bitbucket" || !slices.ContainsFunc(patterns, func(p string) bool {
		ws, _, _, ok := ProjectPattern(p)
		return ok && ws == c[1]
	}) {
		return false, nil
	}
	proj, err := r.RepoProject(ctx, canonical)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(patterns, func(p string) bool {
		return MatchProjectPattern(p, pins, canonical, proj)
	}), nil
}
