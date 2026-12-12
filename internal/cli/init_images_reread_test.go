package cli

//fugaro:labels init update

import (
	"context"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
)

// A base kind only a repository read after the service moved uses is pinned,
// and the installation root is applied once more to deploy it (F24, OI3).
func TestImagesPinsKindsOfReReadRepos(t *testing.T) {
	r := newImagesRig(t, "v1.2.3")
	fakeTerminal(t)
	stubViews(t, repoView{Repo: "acme/app", Unread: "service refused the read"})
	e := rigEngine(t, r.initRig, &initOptions{yes: true})
	applied := 0
	old := reapplyInstallation
	reapplyInstallation = func(context.Context, *initEngine) error { applied++; return nil }
	t.Cleanup(func() { reapplyInstallation = old })

	newImagesStage(e)
	e.repos(t.Context())
	stubViews(t, repoView{Repo: "acme/app", Cfg: viewCfg(t, bakedWorkflowYAML)})
	e.serviceMoves()
	st := newRereadStage(e)
	if _, err := st.Apply(t.Context(), initflow.Env{}); err != nil {
		t.Fatal(err)
	}
	if got := e.lc.BaseImages["base"]; got != r.pinnedBase("base", "1.2.3") {
		t.Errorf("base_images.base = %q, want the release pin", got)
	}
	if applied != 1 {
		t.Errorf("installation applied %d times, want 1", applied)
	}
}
