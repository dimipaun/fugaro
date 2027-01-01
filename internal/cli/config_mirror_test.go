package cli

//fugaro:labels config

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// mirrorService answers the config-mirror act the way the credentials service
// does: it reads the object at the generation itself and keeps the bytes it
// would commit. status, when set, is what it answers instead.
type mirrorService struct {
	srv     *httptest.Server
	mu      sync.Mutex
	reqs    []creds.ConfigMirrorRequest
	commits [][]byte
	status  int
}

func newMirrorService(t *testing.T, read func(doc string, gen int64) ([]byte, error)) *mirrorService {
	t.Helper()
	s := &mirrorService{}
	s.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		var req creds.ConfigMirrorRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.URL.Path != creds.PersonActPath {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		s.reqs = append(s.reqs, req)
		if s.status != 0 {
			w.WriteHeader(s.status)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "the act is not served here"})
			return
		}
		if read != nil {
			b, err := read(req.Document, req.Generation)
			if err != nil {
				http.Error(w, "unpublished", http.StatusServiceUnavailable)
				return
			}
			s.commits = append(s.commits, b)
		}
		out, _ := creds.MarshalConfigMirrorAnswer("abc123", "fugaro/config-mirror")
		_, _ = w.Write(out)
	}))
	t.Cleanup(s.srv.Close)
	oldID, oldHTTP := serviceReadIdentity, personProxyHTTP
	serviceReadIdentity = func(context.Context, string, string) (personMint, error) {
		return personMint{Token: identityTokenFixture}, nil
	}
	personProxyHTTP = s.srv.Client()
	t.Cleanup(func() { serviceReadIdentity, personProxyHTTP = oldID, oldHTTP })
	return s
}

// mirrorRig is the layer rig with a service, a config home and a published
// policy that does (or does not) name a mirror.
func mirrorRig(t *testing.T, svc *mirrorService, configured bool) (*layerMergeRig, *strings.Builder) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r := newLayerMergeRig(t)
	r.lc.CredentialsService = &localcfg.CredentialsService{URL: svc.srv.URL}
	old := configMirrorPublished
	configMirrorPublished = func(context.Context, *localcfg.Config) (*projectpolicy.Policy, error) {
		if !configured {
			return &projectpolicy.Policy{}, nil
		}
		return &projectpolicy.Policy{ConfigMirror: &projectpolicy.ConfigMirror{Repo: "acme/config"}}, nil
	}
	t.Cleanup(func() { configMirrorPublished = old })
	return r, &strings.Builder{}
}

func (r *layerMergeRig) publishRounds(t *testing.T, w *strings.Builder, n string) int64 {
	t.Helper()
	l, _ := config.ParseProjectRepos([]byte(layerWithRounds(n)), config.ReposAnchor{})
	gen, err := publishRepos(withPublishMessage(context.Background(), "raise rounds"), w, r.b, l, false, nil, layerRecord{lc: r.lc, file: r.file}, nil)
	if err != nil {
		t.Fatalf("the publish failed: %v", err)
	}
	return gen
}

func owedSteps(t *testing.T, lc *localcfg.Config) []string {
	t.Helper()
	p, _, err := loadPendingSteps(lc)
	if err != nil {
		t.Fatal(err)
	}
	return p.Names()
}

func TestPublishCallsTheMirror(t *testing.T) {
	svc := newMirrorService(t, nil)
	r, w := mirrorRig(t, svc, true)
	gen := r.publishRounds(t, w, "4")
	if len(svc.reqs) != 1 {
		t.Fatalf("%d mirror calls, want one", len(svc.reqs))
	}
	got := svc.reqs[0]
	if got.Act != creds.PersonActConfigMirror || got.Document != creds.ConfigMirrorLayer || got.Generation != gen || got.Message != "raise rounds" {
		t.Errorf("the call = %+v, want the layer at generation %d with the publish message", got, gen)
	}
	if len(owedSteps(t, r.lc)) != 0 {
		t.Error("a mirrored publish owes a step")
	}
}

func TestNoMirrorConfiguredCallsNothing(t *testing.T) {
	svc := newMirrorService(t, nil)
	r, w := mirrorRig(t, svc, false)
	r.publishRounds(t, w, "4")
	if len(svc.reqs) != 0 || len(owedSteps(t, r.lc)) != 0 {
		t.Errorf("calls %v, owed %v with no config_mirror", svc.reqs, owedSteps(t, r.lc))
	}
}

func TestMirrorFailureLeavesThePublishAndOwesTheStep(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusNotFound, http.StatusInternalServerError} {
		svc := newMirrorService(t, nil)
		svc.status = status
		r, w := mirrorRig(t, svc, true)
		gen := r.publishRounds(t, w, "4")
		if _, got, err := r.b.ReadMaxStrict(context.Background(), config.ReposKey, config.ReposMaxBytes); err != nil || got != gen {
			t.Fatalf("status %d: the publish did not stand (%d, %v)", status, got, err)
		}
		lines := strings.Split(strings.TrimSpace(w.String()), "\n")
		if last := lines[len(lines)-1]; !strings.HasPrefix(last, "warning: the layer was published but not mirrored") || len(last) > 200 {
			t.Errorf("status %d: the line = %q", status, last)
		}
		if got := owedSteps(t, r.lc); len(got) != 1 || got[0] != apply.ConfigMirror {
			t.Errorf("status %d: owed %v, want the config-mirror step", status, got)
		}
	}
}

func TestMirrorIsNotAnAgentsToAsk(t *testing.T) {
	svc := newMirrorService(t, nil)
	r, w := mirrorRig(t, svc, true)
	t.Setenv("CLAUDECODE", "1")
	r.publishRounds(t, w, "4")
	if len(svc.reqs) != 0 {
		t.Error("an agent's session asked for the act")
	}
}

func TestApplyRetriesTheMirror(t *testing.T) {
	svc := newMirrorService(t, nil)
	svc.status = http.StatusServiceUnavailable
	r, w := mirrorRig(t, svc, true)
	r.publishRounds(t, w, "4")
	old := sharedBucketOpener
	sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) { return r.b, nil }
	t.Cleanup(func() { sharedBucketOpener = old })

	svc.status = 0
	var out strings.Builder
	if !applyConfigMirror(context.Background(), &out, r.lc) {
		t.Fatalf("the retry is not done: %s", out.String())
	}
	if n := len(svc.reqs); n != 2 || svc.reqs[1].Document != creds.ConfigMirrorLayer {
		t.Errorf("calls = %+v, want the failed one and the retry of the layer", svc.reqs)
	}
	svc.status = http.StatusServiceUnavailable
	if applyConfigMirror(context.Background(), &out, r.lc) {
		t.Error("a refused retry reads as done")
	}
}

func TestPublishMirrorsEndToEnd(t *testing.T) {
	var r *layerMergeRig
	svc := newMirrorService(t, func(doc string, gen int64) ([]byte, error) {
		if doc != creds.ConfigMirrorLayer {
			return nil, errors.New("not the layer")
		}
		return r.b.ReadGeneration(context.Background(), config.ReposKey, gen)
	})
	r, w := mirrorRig(t, svc, true)
	r.publishRounds(t, w, "4")
	if len(svc.commits) != 1 || string(svc.commits[0]) != layerWithRounds("4") {
		t.Fatalf("commits = %d, want one of the published bytes", len(svc.commits))
	}
	if !strings.Contains(w.String(), "mirrored the layer") || len(owedSteps(t, r.lc)) != 0 {
		t.Errorf("output %q, owed %v", w.String(), owedSteps(t, r.lc))
	}
}

func TestProjectPublishCallsTheMirror(t *testing.T) {
	svc := newMirrorService(t, nil)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	old := configMirrorPublished
	configMirrorPublished = func(context.Context, *localcfg.Config) (*projectpolicy.Policy, error) {
		return &projectpolicy.Policy{ConfigMirror: &projectpolicy.ConfigMirror{Repo: "acme/config"}}, nil
	}
	t.Cleanup(func() { configMirrorPublished = old })
	lc := r.lc()
	lc.CredentialsService = &localcfg.CredentialsService{URL: svc.srv.URL}
	res, err := publishProjectConfig(context.Background(), lc, projectPublishOptions{})
	if err != nil || !res.Written {
		t.Fatalf("the publish: %+v, %v", res, err)
	}
	if len(svc.reqs) != 1 || svc.reqs[0].Document != creds.ConfigMirrorProject || svc.reqs[0].Generation != res.Generation {
		t.Errorf("calls = %+v, want the project document at generation %d", svc.reqs, res.Generation)
	}
}

func TestUnreadablePolicyMirrorsNothingAndOwesNothing(t *testing.T) {
	svc := newMirrorService(t, nil)
	r, w := mirrorRig(t, svc, true)
	configMirrorPublished = func(context.Context, *localcfg.Config) (*projectpolicy.Policy, error) {
		return nil, errors.New("no budget.rtdb_url")
	}
	r.publishRounds(t, w, "4")
	if strings.Contains(w.String(), "mirror") || len(svc.reqs) != 0 || len(owedSteps(t, r.lc)) != 0 {
		t.Errorf("output %q, calls %v, owed %v: a policy that cannot be read must stay quiet", w.String(), svc.reqs, owedSteps(t, r.lc))
	}
}

func TestMirrorIsOwedWhenTheRecordsBesideTheWriteFail(t *testing.T) {
	svc := newMirrorService(t, nil)
	svc.status = http.StatusServiceUnavailable
	r, w := mirrorRig(t, svc, true)
	l, _ := config.ParseProjectRepos([]byte(layerWithRounds("4")), config.ReposAnchor{})
	rec := layerRecord{lc: r.lc, file: r.file, path: t.TempDir() + "/missing.yaml"}
	_, err := publishRepos(context.Background(), w, r.b, l, false, nil, rec, nil)
	if !errors.Is(err, errLayerWritten) {
		t.Fatalf("the record write did not fail after the object landed: %v", err)
	}
	if got := owedSteps(t, r.lc); len(got) != 1 || got[0] != apply.ConfigMirror {
		t.Errorf("owed %v, want the mirror step", got)
	}
}

func TestApplyConfigMirrorIsNotAnAgentsToRun(t *testing.T) {
	svc := newMirrorService(t, nil)
	r, _ := mirrorRig(t, svc, true)
	old := sharedBucketOpener
	sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) { return r.b, nil }
	t.Cleanup(func() { sharedBucketOpener = old })
	t.Setenv("CLAUDECODE", "1")
	var out strings.Builder
	if applyConfigMirror(context.Background(), &out, r.lc) || len(svc.reqs) != 0 {
		t.Errorf("an agent's session ran the mirror: calls %v", svc.reqs)
	}
}

func TestApplyRunsTheOwedMirror(t *testing.T) {
	svc := newMirrorService(t, nil)
	rig, _ := applyWorld(t)
	rig.appendConfig(t, "credentials_service: { url: "+svc.srv.URL+" }\n")
	gcs := gcpfake.NewGCS(t)
	b := gcs.Bucket(t, "fugaro-runs-"+initProject)
	if _, err := b.Create(context.Background(), config.ReposKey, []byte(testProjectLayer), "application/yaml"); err != nil {
		t.Fatal(err)
	}
	old, oldPub := sharedBucketOpener, configMirrorPublished
	// Each open is its own handle, as the real one is: apply closes what it opens.
	sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) {
		return gcs.Bucket(t, "fugaro-runs-"+initProject), nil
	}
	configMirrorPublished = func(context.Context, *localcfg.Config) (*projectpolicy.Policy, error) {
		return &projectpolicy.Policy{ConfigMirror: &projectpolicy.ConfigMirror{Repo: "acme/config"}}, nil
	}
	t.Cleanup(func() { sharedBucketOpener, configMirrorPublished = old, oldPub })
	owed(t, apply.ConfigMirror, apply.Change{Kind: apply.Resource, Key: apply.ResourceConfigMirror})

	out, errOut, err := executeStdin(t, "", "apply", "--json")
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, out+errOut)
	}
	if len(svc.reqs) != 1 || svc.reqs[0].Document != creds.ConfigMirrorLayer {
		t.Errorf("calls = %+v, want one for the layer", svc.reqs)
	}
	if doc := applyDocOf(t, out); !slices.Contains(doc.Applied, apply.ConfigMirror) || len(doc.Pending) != 0 {
		t.Errorf("applied %v, pending %v: the mirror step is not retried and cleared", doc.Applied, applySteps(doc.Pending))
	}
}
