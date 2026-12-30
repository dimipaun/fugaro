package cli

//fugaro:labels update

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/catalog"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// A repository the service refused before it moved has its root retired in the
// same update, once the re-read answers (F30).
func TestRetireRootsOfReReadRepos(t *testing.T) {
	const repo = enrolledRootsSandbox
	r := newEnrolledRootsRig(t, enrolledRootsOpts{repos: []string{repo}, rooted: []string{repo}, proxy: true, forget: true})
	calls := 0
	stubEnrolledRepos(t, func(ctx context.Context, in enrolledIn) ([]repoView, []string) {
		calls++
		if calls == 1 {
			return []repoView{{Repo: repo, Provider: "bitbucket", Unread: "service refused the read"}}, nil
		}
		return r.readViews(ctx, in), nil
	})
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := NewRootCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	run := newInitRun(cmd, &initOptions{door: updateDoor.name})
	run.setProject(lc)
	e := &initEngine{r: run, lc: lc, path: r.cfg}
	if err := e.environment(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := run.retireEnrolledRoots(ctx, e, &initflow.Ledger{}); err != nil {
		t.Fatal(err)
	}
	if len(e.rechecks) != 1 || len(r.run.JobDeletes()) != 0 {
		t.Fatalf("the unread repository registers one re-check and retires nothing: %d, %v", len(e.rechecks), r.run.JobDeletes())
	}
	e.serviceMoves()
	views, _ := e.repos(ctx)
	if err := e.rechecks[0].fn(ctx, e.reposState.unseen(views)); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if want := "deleted the orphaned Cloud Run job " + enrolledJobName(r.slug[repo]); !strings.Contains(out.String(), want) {
		t.Errorf("the root of a repository read after the move was not retired:\n%s", out.String())
	}
}

const rereadDockerfileYAML = "version: 1\nproject: aurora\ngcp_project: proj-1234\n" +
	"git: { provider: bitbucket, base_branch: main }\n" +
	"workflows:\n  app:\n    dockerfile: Dockerfile\n    commands: { build: sh build.sh, test: sh test.sh }\n"

// The default catalog entry a read-less repository held back is written, and
// published, once the repository reads (F30).
func TestDefaultCatalogEntryForReReadRepos(t *testing.T) {
	const repo = enrolledRootsSandbox
	r := newEnrolledRootsRig(t, enrolledRootsOpts{repos: []string{repo}, proxy: true, yaml: rereadDockerfileYAML})
	r.save(t)
	moved := false
	stubEnrolledRepos(t, func(ctx context.Context, in enrolledIn) ([]repoView, []string) {
		if !moved {
			return []repoView{{Repo: repo, Provider: "bitbucket", Unread: "service refused the read"}}, nil
		}
		return r.readViews(ctx, in), nil
	})
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := NewRootCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	run := newInitRun(cmd, &initOptions{door: updateDoor.name})
	run.setProject(lc)
	e := &initEngine{r: run, lc: lc, path: r.cfg}
	e.policy = newPolicyMigrateStage(e)
	ctx := context.Background()
	e.createDefaultJobShapes(ctx)
	if _, ok := catalog.Default(config.Catalog{Entries: catalogEntries(e.lc.ImageCatalog)}); len(e.rechecks) != 1 || ok {
		t.Fatalf("an unread repository holds the entry back and registers one re-check: %d\n%s", len(e.rechecks), out.String())
	}
	moved = true
	e.serviceMoves()
	views, _ := e.repos(ctx)
	if err := e.rechecks[0].fn(ctx, e.reposState.unseen(views)); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if _, ok := catalog.Default(config.Catalog{Entries: catalogEntries(e.lc.ImageCatalog)}); !ok {
		t.Fatalf("no default catalog entry written:\n%s", out.String())
	}
	saved, err := localcfg.Load(r.cfg)
	if _, ok := catalog.Default(config.Catalog{Entries: catalogEntries(saved.ImageCatalog)}); err != nil || !ok {
		t.Errorf("the entry is not in the local config file: %v", err)
	}
}
