package cli

//fugaro:labels update,initsecrets

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/initflow"
)

func TestSecretsRecheckedAfterServiceMoves(t *testing.T) {
	declared := checkoutYAML("github", "oauth", "aurora", ", secrets: [{ name: app-key, env: APP_KEY }]")
	r := listRig(t, repoView{Repo: "acme/app", Provider: "github", Unread: "service refused the read"})
	if _, err := r.run(t); err != nil {
		t.Fatal(err)
	}
	if r.stage.list[0].state != initflow.RepoUnread || len(r.e.rechecks) != 1 {
		t.Fatalf("want one unread target and one re-check, got %q and %d", r.stage.list[0].state, len(r.e.rechecks))
	}
	fresh := []repoView{repoViewOf(t, "acme/app", "github", declared)}
	if err := r.e.rechecks[0].fn(context.Background(), fresh); err != nil {
		t.Fatal(err)
	}
	if got := r.stage.list[0].state; got != initflow.RepoNeedsYou {
		t.Errorf("after the move the repository is %q, want needs-you (nothing stored)", got)
	}
	if got := r.stage.RepoLines()[0].State; got != initflow.RepoNeedsYou {
		t.Errorf("the stage's line is %q, want needs-you", got)
	}
}

// guardFlaky refuses a ref read until the service has moved.
type guardFlaky struct {
	guardRepository
	moved *bool
}

func (g guardFlaky) Commit(ctx context.Context, ref string) (string, error) {
	if !*g.moved {
		return "", fmt.Errorf("%w: the service answered 403, refused: unverified_run_identity", bitbucket.ErrServiceRead)
	}
	return g.guardRepository.Commit(ctx, ref)
}

func TestCatalogGuardSecondPassReadsOnly(t *testing.T) {
	h, before := newGuardRig(t, guardPinnedYAML, guardState())
	moved := false
	stubGuardProvider(t, guardFlaky{guardRepository{Provider: &fake.Provider{Repo: "acme/app", State: guardState()}}, &moved})
	e := h.s.e
	e.guardCatalogEntries(context.Background())
	if n := len(guardLines(h.out.String())); n != 1 || len(e.rechecks) != 1 {
		t.Fatalf("want one 'not checked' line and one re-check, got %d lines, %d re-checks:\n%s", n, len(e.rechecks), h.out.String())
	}
	recheck := e.rechecks[0].fn
	ctx := context.Background()

	if err := recheck(ctx, []repoView{{Repo: "acme/other"}}); err != nil || len(guardLines(h.out.String())) != 1 {
		t.Fatalf("a repository that was not re-read is read again:\n%s", h.out.String())
	}
	if err := recheck(ctx, []repoView{{Repo: "acme/app"}}); err != nil || len(guardLines(h.out.String())) != 1 {
		t.Fatalf("a refusal that stands repeats its line:\n%s", h.out.String())
	}
	moved = true
	if err := recheck(ctx, []repoView{{Repo: "acme/app"}}); err != nil {
		t.Fatal(err)
	}
	lines := guardLines(h.out.String())
	if len(lines) != 2 || !strings.Contains(lines[1], "edit image_catalog.entries") {
		t.Fatalf("the second pass names the stale pin and does not fix it:\n%s", h.out.String())
	}
	if guardRead(t, h) != before {
		t.Error("the second pass wrote the config")
	}
}
