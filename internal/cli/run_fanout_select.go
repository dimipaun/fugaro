package cli

import (
	"context"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// selectFanOut reads the project's repository view, not allow_repos: the
// allow-list may be "*", which names no repository to launch on.
func selectFanOut(view *reposView, repos, globs []string) ([]string, error) {
	known := make([]string, 0, len(view.Repos))
	for _, r := range view.Repos {
		known = append(known, r.Canonical)
	}
	picked := map[string]bool{}
	for _, arg := range repos {
		c, err := fanOutResolve(known, arg)
		if err != nil {
			return nil, err
		}
		picked[c] = true
	}
	var projects projectpolicy.ProjectResolver
	if view.Allow.projects != nil {
		projects = view.Allow.projects
	}
	var pins map[string]string
	if view.Allow.policy != nil {
		pins = view.Allow.policy.BitbucketProjectPins
	}
	for _, g := range globs {
		pat := task.ASCIILower(g)
		if view.Allow.projects != nil {
			view.Allow.projects.Want([]string{pat}, known...)
		}
		n := 0
		for _, c := range known {
			// A project glob matches no name: its repositories are asked for.
			inProject, err := projectpolicy.AdmitRepoIn(context.Background(), projects, []string{pat}, pins, c)
			if err != nil {
				return nil, userErr("--repo-glob %q: %v", g, err)
			}
			if inProject || projectpolicy.MatchRepo(pat, c) || projectpolicy.MatchRepo(pat, projectpolicy.RepoName(c)) {
				picked[c] = true
				n++
			}
		}
		if n == 0 {
			return nil, userErr("--repo-glob %q matches no repository this project knows", g)
		}
	}
	if len(picked) == 0 {
		return nil, userErr("a fan-out needs repositories: give --repo or --repo-glob")
	}
	out := make([]string, 0, len(picked))
	for c := range picked {
		out = append(out, c)
	}
	slices.Sort(out)
	return out, nil
}

// fanOutResolve takes the forms a single launch's --repo takes (owner/name)
// and the canonical provider/owner/name.
func fanOutResolve(known []string, arg string) (string, error) {
	name, err := task.CanonicalRepo(arg)
	if err != nil {
		return "", userErr("--repo %q: %v", arg, err)
	}
	if slices.Contains(known, name) {
		return name, nil
	}
	var hits []string
	for _, c := range known {
		if projectpolicy.RepoName(c) == name {
			hits = append(hits, c)
		}
	}
	switch len(hits) {
	case 0:
		return "", userErr("--repo %q is not a repository this project knows", arg)
	case 1:
		return hits[0], nil
	}
	return "", userErr("--repo %q is on more than one provider (%s): name it provider/owner/name", arg, strings.Join(hits, ", "))
}
