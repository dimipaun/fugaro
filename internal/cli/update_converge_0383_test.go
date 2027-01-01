package cli

//fugaro:labels update

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/lift"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/task"
)

// X1 of docs/update-after-0-39-0: one `fugaro update` converges an installation
// whose credentials service is still the 0.38.3 one. The credentials-service
// stage really moves here: the rig's tfvars hold the release behind's image, so
// the stage applies, the reread stage fires and the reads go through the new
// service.

// serviceByRelease answers the read mint as the installation does around the
// move: the release behind refuses a person's call with its run-identity
// refusal, and this release mints only once the bundle holds the App key. It
// is the rig's own, because the shared stand-in cannot depend on the world's
// state.
func serviceByRelease(t *testing.T, r *anywhereRig, bundle, newImage string, behind bool) func() int {
	t.Helper()
	var minted, refused atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		raw, _ := os.ReadFile(filepath.Join(r.initRig.root(), infra.VarsFile))
		moved := !behind || strings.Contains(string(raw), newImage)
		switch {
		case !moved:
			refused.Add(1)
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"unverified_run_identity"}`))
		case !strings.Contains(string(r.sm.Latest(bundle)), config.GitHubAppKeySecret+":"):
			refused.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"mint_unavailable","class":"app_key"}`))
		default:
			minted.Add(1)
			var body map[string]string
			_ = json.NewDecoder(req.Body).Decode(&body)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "fake-read-token-not-a-credential", "repository": body["repository"],
				"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano),
			})
		}
	}))
	t.Cleanup(srv.Close)
	trustServer(t, srv)
	// At its Cloud Run address, which the public service's own is read from.
	host := strings.TrimPrefix(credentialsServiceURL, "https://")
	tr := http.DefaultTransport.(*http.Transport)
	proxy := tr.Proxy
	tr.Proxy = func(req *http.Request) (*url.URL, error) {
		if req.URL.Host == host {
			return nil, nil
		}
		return proxy(req)
	}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == host+":443" {
			addr = srv.Listener.Addr().String()
		}
		return new(net.Dialer).DialContext(ctx, network, addr)
	}
	tr.TLSClientConfig.ServerName = "example.com" // the test certificate's
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("read mint: %d minted, %d refused", minted.Load(), refused.Load())
		}
	})
	return func() int { return int(minted.Load()) }
}

type converging struct {
	*anywhereRig
	bundle string
	key    string
	minted func() int
}

// the0383Installation is the fixture both tests start from: the two GitHub
// repositories of the anywhere rig, a bundle with no App key, each repository's
// own App key container (no project-wide one), and a credentials service that
// is the release behind's (behind: the service move and the git copy both
// trigger the reread) or already this release's, with its orchestrator block,
// so the credentials-service stage skips and only the git copy can trigger it.
func the0383Installation(t *testing.T, behind bool) *converging {
	t.Helper()
	node := staleNode(t)
	node["allow_repos"] = []any{"github/" + anywhereApp, "github/" + anywhereSandbox}
	a := newAnywhereRig(t, node)
	stubLiftReadsNothing(t)
	r := a.convergeRig
	publishCredentialsImage(t, r.imagesRig, convergeRelease)
	seedRepoClaimDeploy(t, r.imagesRig)
	if behind {
		seedCredentialsService(t, r.imagesRig, oldCredentialsRef(convergePrev))
		r.script["show -json"] = r.script["show"]
		r.script["plan@installation"] = map[string]any{"exit": 2}
		r.setPlanAt(t, "installation", append(installationServicePlan(intakeServiceShape(), "create", r.credentialsRef()),
			installationCredentialsPlan("update", r.credentialsRef())...)...)
	} else {
		seedConvergedInstallation(t, r, r.credentialsRef())
		seedOrchestratorBlock(t, r.imagesRig, r.credentialsRef())
		r.script["plan@installation"] = map[string]any{"exit": 0}
	}

	bundle := bundleFixtureFor(t, r.sm, initProjectName, copyBundleSeed(t))
	key := appKeyPEM(t)
	for _, repo := range []string{anywhereApp, anywhereSandbox} {
		slug, err := task.Slug(gitprov.KindGitHub, repo)
		if err != nil {
			t.Fatal(err)
		}
		label, err := gcp.RepoLabel(slug)
		if err != nil {
			t.Fatal(err)
		}
		r.sm.Seed(gcp.SecretID(slug, config.GitHubAppKeySecret),
			map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelSecret: config.GitHubAppKeySecret},
			[]byte(key))
	}
	minted := serviceByRelease(t, a, bundle, r.credentialsRef(), behind)
	if !behind {
		// The converged root already carries the address the service answers at.
		path := filepath.Join(r.imagesRig.root(), infra.VarsFile)
		vars, err := os.ReadFile(path)
		if err == nil {
			vars, err = infra.SetCredentialsServiceURL(vars, credentialsServiceURL)
		}
		if err == nil {
			vars, err = infra.SetIntakeURL(vars, intakeServiceURL)
		}
		if err == nil {
			err = os.WriteFile(path, vars, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	rewriteRigConfig(t, r.imagesRig, func(lc *localcfg.Config) {
		lc.CredentialsService.URL = credentialsServiceURL
		lc.Repos[anywhereSandbox] = localcfg.Repo{Provider: gitprov.KindGitHub, BaseBranch: "main", Workflows: []string{"web"}, GitHubAppID: "12345"}
	})
	registerInstallation(t, r.initRig)
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service":     map[string]any{"name": infra.CredentialsServiceName, "region": "us-east5", "url": credentialsServiceURL},
		"intake":                  intakeServiceOutput(),
		"mobile_service_account":  mobileTestAccount,
		"history_service_account": historyAccount,
		"history_job":             nil,
	})}
	r.save(t)
	// The config names the database and no web API key, which the root's outputs have.
	holdSigner(t, r.imagesRig)
	reached(r.imagesRig)
	signInDocument(t, r.imagesRig, nil)
	r.run.SetServiceImages(tf.MobileServiceName, r.credentialsRef())
	return &converging{anywhereRig: a, bundle: bundle, key: key, minted: minted}
}

// converges runs the one update with a run in flight and reads what it left.
func (c *converging) converges(t *testing.T) {
	t.Helper()
	r := c.convergeRig
	run := startRunInFlight(t, r)
	before, err := run.store.ReadRecord(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	out := convergeOn(t, r, []string{"policy-older-than-binary", "policy-rules-skew"})

	if !strings.Contains(string(r.sm.Latest(c.bundle)), config.GitHubAppKeySecret+":") {
		t.Error("the bundle holds no App key after one update: the per-repository container was not copied")
	}
	assertNoValue(t, out, c.key)
	if !strings.Contains(out, "read 2 repositories after the move") {
		t.Errorf("the repositories were not read again once the service moved:\n%s", out)
	}
	for _, bad := range []string{"⚠", "behind this release", "holds no usable GitHub App key"} {
		if strings.Contains(out, bad) {
			t.Errorf("the update's output still says %q after one update:\n%s", bad, out)
		}
	}
	if !signerDropped(r.imagesRig) {
		t.Errorf("one update did not take the public service's signing right away:\n%s", out)
	}
	if c.minted() == 0 {
		t.Error("no GitHub read mint succeeded: the service still holds no App key")
	}
	if !strings.Contains(out, "1 run in flight") {
		t.Errorf("the update does not count the run in flight:\n%s", out)
	}
	after, err := run.store.ReadRecord(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Errorf("the run in flight's record changed: %+v -> %+v", before, after)
	}
	run.laterWrites(t, r)
}

func TestUpdateConvergesFrom0383(t *testing.T) {
	screenOnly(t)
	the0383Installation(t, true).converges(t)
}

func TestUpdateConvergesFrom0390EmptyAppKey(t *testing.T) {
	screenOnly(t)
	the0383Installation(t, false).converges(t)
}

// stubLiftReadsNothing is the lift stage's reader answering "no repository
// writes a lifted key": it goes to api.github.com, which a hermetic test never
// reaches, and what it reads is not this test's subject.
func stubLiftReadsNothing(t *testing.T) {
	t.Helper()
	old := liftRepositories
	liftRepositories = func(context.Context, *initEngine, *localcfg.Config, []string) ([]lift.Repo, []string, error) {
		return nil, nil, nil
	}
	t.Cleanup(func() { liftRepositories = old })
}
