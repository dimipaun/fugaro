package runner

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

const localExecution = "projects/p1/locations/us-central1/machines/mac/containers/fugaro-1"

// noMetadata is a metadata host that fails the test when dialled.
func noMetadata(t *testing.T) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a local run asked a metadata server: %s", r.URL)
		http.Error(w, "no", http.StatusForbidden)
	}))
	t.Cleanup(s.Close)
	return metadataHostEnv + "=" + strings.TrimPrefix(s.URL, "http://")
}

func TestDockerLocalNoMetadataCalls(t *testing.T) {
	var mu sync.Mutex
	var paths, auths []string
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		mu.Lock()
		paths, auths = append(paths, r.URL.Path), append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		http.Error(w, "{}", http.StatusForbidden)
	}))
	defer svc.Close()

	r := svcRun(t, func(r *run) {
		r.d.Execution = localExecution
		r.d.Env = []string{
			backend.LocalExecutionEnv + "=" + localExecution,
			backend.DeployedJobEnv + "=" + svcJob,
			credentialsServiceURLEnv + "=" + svc.URL,
			noMetadata(t),
		}
	})
	r.sess = svcSession(t)
	ctx := context.Background()

	if job, err := r.jobName(); err != nil || job != svcJob {
		t.Fatalf("jobName = %q, %v, want the deployed job, not the machine", job, err)
	}
	if _, err := r.claimPost(ctx, svc.URL, identitywire.ClaimRequest{Ticket: "t", Nonce: "n"}); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if _, _, err := r.storageToken(ctx, svc.URL); err == nil {
		t.Fatal("storage token: the fake refuses")
	}
	if _, err := r.slipPost(ctx, projectSlipWire, svc.URL, "slip", "", nil); err != nil {
		t.Fatalf("slip: %v", err)
	}
	tokens, err := r.serviceTokens(ctx)
	if err != nil || tokens == nil {
		t.Fatalf("git mint: %v, %v", tokens, err)
	}
	if _, err := tokens.IDToken(ctx); err != nil {
		t.Fatalf("git mint identity: %v", err)
	}
	up, err := r.serviceUpstream()
	if err != nil {
		t.Fatalf("upstream: %v", err)
	}
	if _, _, err := up.Service.Post(ctx, svc.URL, credsvc.MessagesPath, []byte("{}")); err != nil {
		t.Fatalf("upstream call: %v", err)
	}
	// The git mint's path is its client's; the rest were dialled above.
	paths = append(paths, credsvc.MintPath)
	for _, p := range paths {
		if !credsvc.LocalRunRoute(p, "no-secrets") {
			t.Errorf("%s is not a route of a local record", p)
		}
	}
	for _, a := range auths {
		if a != "Bearer "+relayBearer {
			t.Errorf("Authorization = %q, want the placeholder the relay replaces", a)
		}
	}
}

func TestRelayURLAdmittedOnDockerLocalOnly(t *testing.T) {
	const relay = "http://host.docker.internal:8123"
	check := func() []error {
		return []error{
			checkSlipServiceURL(relay),
			postRefusedURL(relay),
			mergeMintRefusedURL(relay),
			bitbucketProxyRefusedURL(relay),
			githubMintRefusedURL(relay),
		}
	}
	for _, env := range []map[string]string{
		{},
		{backend.LocalExecutionEnv: localExecution, "CLOUD_RUN_EXECUTION": "x", "CLOUD_RUN_JOB": "j"},
	} {
		for k, v := range env {
			t.Setenv(k, v)
		}
		for i, err := range check() {
			if err == nil {
				t.Errorf("env %v: guard %d admitted %s", env, i, relay)
			}
		}
	}
	t.Setenv("CLOUD_RUN_EXECUTION", "")
	t.Setenv("CLOUD_RUN_JOB", "")
	t.Setenv(backend.LocalExecutionEnv, localExecution)
	for i, err := range check() {
		if err != nil {
			t.Errorf("docker-local: guard %d refused %s: %v", i, relay, err)
		}
	}
	if err := checkSlipServiceURL("http://evil.example"); err == nil {
		t.Error("docker-local admitted another cleartext host")
	}
}

func TestDockerLocalRefusesUnfencedStage(t *testing.T) {
	defer func(v bool) { IsolationOff = v }(IsolationOff)
	IsolationOff = false
	r := svcRun(t, func(r *run) {
		r.d.Env = []string{backend.LocalExecutionEnv + "=" + localExecution}
	})
	if err := r.unfencedRefusal("implement"); err == nil {
		t.Fatal("a stage with no gateway ran unfenced on a local run")
	}
	r.d.Env = nil
	if err := r.unfencedRefusal("implement"); err != nil {
		t.Fatalf("a cloud run keeps the warning: %v", err)
	}
}

// postRefusedURL is the gateway's own cleartext guard, seen through Post: the
// call is cancelled, so a URL that passes the guard fails later and is nil here.
func postRefusedURL(u string) error {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := gateway.Service{Job: svcJob}.Post(ctx, u, "/x", nil)
	if err != nil && strings.Contains(err.Error(), "upstream base") {
		return err
	}
	return nil
}

// The three below are the other guards of the same rule, each seen through an
// exported call that fails after the guard: nil is a URL the guard admitted.
func mergeMintRefusedURL(u string) error {
	m := &creds.ServiceMergeMint{URL: u, AppID: "1", IDToken: func(context.Context) (string, error) { return "", errors.New("no token") }}
	_, err := m.MintMerge(context.Background(), "o/r", 1, strings.Repeat("a", 40))
	return refusedFor(err, "must be https")
}

func bitbucketProxyRefusedURL(u string) error {
	_, err := bitbucket.PersonProxy(u, "ws", "slug", func(context.Context) (string, error) { return "id", nil }, nil)
	return refusedFor(err, "must be https")
}

func githubMintRefusedURL(u string) error {
	s := &github.ServiceTokens{URL: u, RunIDToken: func() string { return "" },
		IDToken: func(context.Context) (string, error) { return "", nil }}
	_, _, err := s.Token(context.Background(), 0)
	return refusedFor(err, "must be https")
}

func refusedFor(err error, why string) error {
	if err != nil && strings.Contains(err.Error(), why) {
		return err
	}
	return nil
}

func TestDockerLocalJobNameOnACloudPlatform(t *testing.T) {
	r := svcRun(t, func(r *run) {
		r.d.Env = []string{
			"CLOUD_RUN_EXECUTION=x",
			backend.LocalExecutionEnv + "=" + localExecution,
			backend.DeployedJobEnv + "=another-job",
		}
	})
	if job, err := r.jobName(); err != nil || job != svcJob {
		t.Fatalf("jobName = %q, %v, want the platform's job", job, err)
	}
}

func TestDockerLocalUnfencedStageNotRun(t *testing.T) {
	defer func(v bool) { IsolationOff = v }(IsolationOff)
	IsolationOff = false
	var log bytes.Buffer
	r := svcRun(t, func(r *run) {
		r.d.Env = []string{backend.LocalExecutionEnv + "=" + localExecution}
		r.d.Log = slog.New(slog.NewTextHandler(&log, nil))
		r.budget = Budget{Start: time.Now(), Total: time.Hour, Now: time.Now}
		r.rec = &runstore.Record{Version: 1}
		r.haltDone = make(chan struct{})
		r.spec = &task.Spec{}
	})
	if _, _, err := r.stageOnce(context.Background(), "implement", agent.Request{}, stageOpts{}); err == nil ||
		!strings.Contains(err.Error(), "can't be isolated") {
		t.Fatalf("stageOnce = %v, want the unfenced refusal", err)
	}
	r.gw, r.checkpointCall = &gateway.Server{}, true
	r.halt = &runstore.Halt{}
	r.checkpointStage(context.Background())
	if !strings.Contains(log.String(), "the checkpoint call is not made") {
		t.Fatalf("checkpointStage did not refuse: %s", log.String())
	}
}
