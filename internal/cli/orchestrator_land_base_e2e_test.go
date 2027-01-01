package cli

//fugaro:labels orchestrator

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// newDevelopWorld is a repository whose own fugaro.yaml, and nothing else,
// names develop as its base branch. The daemon has no checkout of it.
func newDevelopWorld(t *testing.T) *signedWorld {
	t.Helper()
	w := newSignedWorld(t)
	w.base = "develop"
	read := readRepoConfigAtRef
	readRepoConfigAtRef = func(ctx context.Context, e *cloudEnv, repo, ref string) ([]byte, error) {
		data, err := read(ctx, e, repo, ref)
		return []byte(strings.Replace(string(data), "base_branch: main", "base_branch: develop", 1)), err
	}
	t.Cleanup(func() { readRepoConfigAtRef = read })
	file, err := readRepoConfigAtRef(context.Background(), w.d.env, "acme/app", "main")
	if err != nil {
		t.Fatal(err)
	}
	seed := t.TempDir() + "/seed"
	testutil.Git(t, t.TempDir(), "clone", "--quiet", w.remote, seed)
	testutil.WriteFiles(t, seed, map[string]string{"fugaro.yaml": string(file)})
	testutil.Git(t, seed, "commit", "--quiet", "-am", "work on develop")
	testutil.Git(t, seed, "push", "--quiet", "origin", "HEAD:main", "HEAD:develop")
	return w
}

func TestLandBaseIsTheOneTheRepositoryNames(t *testing.T) {
	w := newDevelopWorld(t)
	w.code()
	if it := w.df.intent(t, "wi-1:1"); it.Base != "develop" {
		t.Errorf("the daemon recorded the base %q", it.Base)
	}
	w.reviews()
	w.tick()
	w.tick()
	if it := w.df.item(t, "wi-1"); it.Phase != orchestrator.PhaseDone || len(w.merges()) != 1 {
		t.Errorf("the item is %s after merges %v\n%s", it.Phase, w.merges(), w.out)
	}
}

// Nothing that a run can write moves the base: not its pull request, and not its
// own record, which a follow-up takes its base from.
func TestLandBaseHoldsARetargetedPullRequest(t *testing.T) {
	for name, work := range map[string]func(*signedWorld){
		"retargeted": func(w *signedWorld) {
			w.code()
			w.prov.State.PRs[0].Spec.Base = "main"
		},
		"a follow-up of a record that names another base": func(w *signedWorld) {
			if w.followed(func(rec *runstore.Record) { rec.BaseBranch = "main" }) == "" {
				w.t.Fatalf("no follow-up started\n%s", w.out)
			}
			w.prov.State.PRs[0].Spec.Base = "main"
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newDevelopWorld(t)
			work(w)
			w.reviews()
			w.tick()
			if len(w.merges()) != 0 || !strings.Contains(w.out.String(), "It now targets main, not develop") {
				t.Errorf("merges %v, a person was told: %s", w.merges(), w.out)
			}
		})
	}
}
