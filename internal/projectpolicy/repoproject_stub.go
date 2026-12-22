package projectpolicy

import (
	"context"
	"strings"
)

// AdmitRepoIn is AdmitRepo, plus project patterns: r is asked only when no
// plain pattern admits and a project pattern names the repository's workspace.
// A nil r admits by no project pattern.
//
// shortcut: matches by key and ignores pins, until the project patterns' last
// wiring replaces this file with the pinned match.
func AdmitRepoIn(ctx context.Context, r ProjectResolver, patterns []string, pins map[string]string, canonical string) (bool, error) {
	if AdmitRepo(patterns, canonical) {
		return true, nil
	}
	c := strings.Split(canonical, "/")
	if r == nil || len(c) != 3 {
		return false, nil
	}
	var named [][2]string // key, repo
	for _, p := range patterns {
		if ws, key, repo, ok := ProjectPattern(p); ok && c[0] == "bitbucket" && ws == c[1] {
			named = append(named, [2]string{key, repo})
		}
	}
	if len(named) == 0 {
		return false, nil
	}
	proj, err := r.RepoProject(ctx, canonical)
	if err != nil {
		return false, err
	}
	for _, n := range named {
		if strings.EqualFold(n[0], proj.Key) && matchSeg(n[1], c[2]) {
			return true, nil
		}
	}
	return false, nil
}
