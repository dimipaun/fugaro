package cli

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// publicationInputs resolves each --publication-from <run>:<name> to the
// version that run's record holds (R6). The run may be another repository's.
func publicationInputs(ctx context.Context, env *cloudEnv, refs []string) ([]task.PublicationInput, error) {
	var out []task.PublicationInput
	for _, v := range refs {
		ref, name, _ := strings.Cut(v, ":")
		if ref == "" || !task.ValidPublicationName(name) {
			return nil, userErr("--publication-from %q: use <run-id>:<name>", oneLineCLI(v))
		}
		slug, id, err := locateRun(ctx, env, ref)
		if err != nil {
			return nil, err
		}
		rec, err := runstore.Open(env.bucket.Bucket, slug, id).ReadRecord(ctx)
		if errors.Is(err, runstore.ErrNotFound) {
			return nil, userErr("--publication-from: run %s has no record, so %s is not published", id, name)
		} else if err != nil {
			return nil, remote(err)
		}
		p, ok, err := rec.FindPublication(name)
		switch {
		case err != nil:
			return nil, userErr("--publication-from: %v", err)
		case !ok:
			return nil, userErr("--publication-from: run %s (%s) has no publication %s", id, rec.Status, name)
		case p.Status != runstore.PublicationPublished && p.Status != runstore.PublicationReused:
			return nil, userErr("--publication-from: publication %s of run %s is %s, not published", name, id, oneLineCLI(string(p.Status)))
		}
		repo, err := task.CanonicalRepo(rec.Repo)
		if err != nil {
			return nil, userErr("--publication-from: run %s: %v", id, err)
		}
		// The upstream run's job writes its own record, so the repository it
		// names must be the one the run is stored under: a bump clones it and
		// runs its released commands.
		if !slices.ContainsFunc([]string{"github", "bitbucket", "fake"}, func(provider string) bool {
			s, err := task.Slug(provider, repo)
			return err == nil && s == slug
		}) {
			return nil, userErr("--publication-from: run %s: its record names %s, not the repository it ran for", id, oneLineCLI(repo))
		}
		in := task.PublicationInput{Name: name, Version: p.Version, Run: id, Repo: repo}
		if rec.PR != nil {
			in.PR = rec.PR.Number
		}
		out = append(out, in)
	}
	return out, nil
}
