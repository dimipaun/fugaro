package cli

//fugaro:labels update

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

func TestStageSummariesCreds(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{copySummary(3, 1, 0), "copied 3 model keys and 1 account token"},
		{copySummary(1, 0, 2), "copied 1 model key"},
		{copySummary(0, 0, 2), "merged 2 equal repository entries"},
		{routeSummary(2, 0), "published 2 credential routes"},
		{routeSummary(0, 1), "removed 1 credential route"},
		{routeSummary(3, 1), "published 3 credential routes, removed 1"},
		{modelPricesSummary(1), "renamed 1 cache price"},
		{modelPricesSummary(3), "renamed 3 cache prices"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
		if len(c.got) > 60 {
			t.Errorf("%q is %d characters", c.got, len(c.got))
		}
	}
}

func TestCredsStagesHaveGroups(t *testing.T) {
	for _, name := range []string{initflow.CredentialsCopy, initflow.CredentialsRoute, initflow.Lift, initflow.ModelPrices} {
		if initflow.Group(name) != initflow.GroupCredentials {
			t.Errorf("group of %q = %q", name, initflow.Group(name))
		}
	}
}

// The counter is wired: a rename of three prices says three, and a converged
// file or a skip says nothing, so its Detail stays on the screen.
func TestModelPricesStageSummary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aurora.yaml")
	if err := os.WriteFile(path, []byte(commentFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Parse([]byte(commentFixture))
	if err != nil {
		t.Fatal(err)
	}
	e := &initEngine{r: &initRun{o: &initOptions{}, w: &syncBuf{}}, lc: lc, path: path}
	out, err := newModelPricesStage(e).Apply(context.Background(), initflow.Env{})
	if err != nil {
		t.Fatal(err)
	}
	if want := "renamed 3 cache prices"; !out.Changed || out.Summary != want {
		t.Errorf("renamed outcome = %+v, want Summary %q", out, want)
	}
	again, err := newModelPricesStage(e).Apply(context.Background(), initflow.Env{})
	if err != nil {
		t.Fatal(err)
	}
	if again.Changed || again.Summary != "" || again.Detail == "" {
		t.Errorf("converged outcome = %+v, want a Detail and no Summary", again)
	}
	skip, err := newModelPricesStage(&initEngine{r: e.r}).Apply(context.Background(), initflow.Env{})
	if err != nil || skip.Summary != "" || skip.Detail == "" {
		t.Errorf("skipped outcome = %+v (%v)", skip, err)
	}
}

// The route's counters are wired: two records published say two, one removed
// says one, and neither is a bare "applied".
func TestRouteStageSummary(t *testing.T) {
	r := newRouteRig(t, "")
	routeSeedBundle(t, r.sm, config.ReviewSigningKeySecret("alice")+": "+credsValue(t, "review"))
	routeSeedPolicy(t, r.f, map[string][]string{config.AnthropicKeyAccount: {"github/acme/app"}},
		[]string{"bitbucket/acme/other", "github/acme/app"}, nil)
	if oc, _ := r.apply(t); oc.Summary != "published 2 credential routes" {
		t.Errorf("publish Summary = %q", oc.Summary)
	}

	sm := gcpfake.NewSecrets(t)
	f := newProjectFixture(t, routeCredsService)
	rewriteConfigLine(t, "no_auth: true", "no_auth: true, secret_manager: "+sm.URL+"/")
	f.db.Set(creds.RoutePath(routeSlug(t, "github", "acme/app")), map[string]any{
		"version": creds.RouteVersion, "address": routeAddress, "model": string(creds.HolderWorkspace)})
	if oc, _ := newRouteRigOn(t, f, sm).apply(t); oc.Summary != "removed 1 credential route" {
		t.Errorf("remove Summary = %q", oc.Summary)
	}
}

// A copy says what it copied: the key, an account token beside it, and a run
// that only merges an equal repository entry into the project's says that.
func TestCopyStageSummary(t *testing.T) {
	value := credsValue(t, "summary")
	h := newCopyRig(t, nil, value)
	first, _, err := h.apply(t)
	if err != nil {
		t.Fatal(err)
	}
	if want := "copied 1 model key"; !first.Changed || first.Summary != want {
		t.Errorf("first copy = %+v, want Summary %q", first, want)
	}

	acct := newCopyRig(t, nil, value)
	ac := accountCopyFor(t, "team-a")
	withCopyAccountSources(t, ac)
	acct.sm.Seed(ac.container, nil, []byte(credsValue(t, "acct")))
	oc, _, err := acct.apply(t)
	if err != nil {
		t.Fatal(err)
	}
	if want := "copied 1 model key and 1 account token"; oc.Summary != want {
		t.Errorf("account copy Summary = %q, want %q", oc.Summary, want)
	}

	// The project entry already says what its container holds and an equal
	// repository entry sits beside it: all the run has to do is merge it.
	pair := copyPair(t)
	projKey, kerr := credsvc.ProjectProviderKey("openrouter")
	if kerr != nil {
		t.Fatal(kerr)
	}
	doc := copyEntryDoc(projKey, value, pair.baseURL, pair.auth, credsvc.ProviderKeySource{}) +
		copyEntryDoc(pair.entry, value, pair.baseURL, pair.auth, credsvc.ProviderKeySource{Container: pair.repoID, Version: "1"})
	withCopyAccountSources(t)
	m := newCopyRig(t, []byte(doc), value)
	m.sm.Seed(pair.projectID, nil, []byte(value))
	merged, _, err := m.apply(t)
	if err != nil {
		t.Fatal(err)
	}
	if want := "merged 1 equal repository entry"; merged.Summary != want {
		t.Errorf("collapse-only Summary = %q (%+v), want %q", merged.Summary, merged, want)
	}
}
