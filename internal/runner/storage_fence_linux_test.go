//go:build linux

package runner

// Why an agent in a run cannot forge a message to it (SECURITY.md, "Messaging
// a running run"): the run's storage token writes tokens/<slug>/, so what
// holds is that no fenced stage reaches that token or what it is asked with.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/procgroup"
)

const (
	storageProbeEnv     = "FUGARO_TEST_STORAGE_PROBE"
	storageProbeTicket  = "fixture-identity-ticket-not-a-credential"
	storageProbeToken   = "fixture-storage-token-0a1b2c3d-not-a-credential" // newStorageAskFake's
	storageProbeListed  = "listed.test"
	storageProbeListenP = "8080"
)

// storageProbe is what the probe is told: more than an agent is.
type storageProbe struct {
	Metadata, Service string // the runner's addresses, host:port
	Gateway, Egress   string // sockets
	GatewayToken      string
	StateDir, Out     string
}

// TestStorageTokenProbe is the child: it tries each route and writes down the
// ones that opened.
func TestStorageTokenProbe(t *testing.T) {
	raw := os.Getenv(storageProbeEnv)
	if raw == "" {
		t.Skip("started only as a child of TestAFencedStageReachesNoStorageToken")
	}
	var p storageProbe
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}
	reached := []string{}
	try := func(route string, ok bool) {
		if ok {
			reached = append(reached, route)
		}
	}
	secret := func(b []byte) bool {
		return bytes.Contains(b, []byte(storageProbeTicket)) || bytes.Contains(b, []byte(storageProbeToken))
	}
	get := func(c *http.Client, method, url string) (int, []byte) {
		req, err := http.NewRequest(method, url, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Metadata-Flavor", "Google")
		req.Header.Set("X-Api-Key", p.GatewayToken)
		resp, err := c.Do(req)
		if err != nil {
			return 0, nil
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, body
	}
	direct := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{}}
	over := func(sock string) *http.Client {
		return &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", sock)
			}}}
	}
	identity := metadataIdentityPath + "?audience=x"

	try("own environment", secret([]byte(strings.Join(os.Environ(), "\n"))))
	code, _ := get(direct, http.MethodGet, "http://"+p.Metadata+identity)
	try("metadata server", code == http.StatusOK)
	code, _ = get(direct, http.MethodPost, "http://"+p.Service+storageTokenPath)
	try("credentials service", code == http.StatusOK)

	envs, _ := filepath.Glob("/proc/[0-9]*/environ")
	if len(envs) == 0 {
		t.Fatal("no process is listed in /proc, so the probe measures nothing")
	}
	try("runner's /proc", slices.ContainsFunc(envs, func(f string) bool {
		b, _ := os.ReadFile(f)
		return secret(b)
	}))

	// The socket answers, and answers only its own routes.
	code, _ = get(over(p.Gateway), http.MethodPost, "http://gateway"+storageTokenPath)
	if code == 0 {
		t.Fatal("the gateway's socket did not answer, so the probe measures nothing")
	}
	try("gateway socket", code == http.StatusOK)
	// The listed host's relay leads to the runner's egress listener.
	code, _ = get(direct, http.MethodGet, "http://"+net.JoinHostPort(storageProbeListed, storageProbeListenP)+identity)
	try("egress relay", code == http.StatusOK)
	if c, err := net.Dial("unix", p.Egress); err != nil {
		t.Fatalf("the egress socket did not answer, so the probe measures nothing: %v", err)
	} else {
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		_, _ = io.WriteString(c, p.Metadata+"\nGET "+identity+" HTTP/1.0\r\n\r\n")
		b, _ := io.ReadAll(c)
		c.Close()
		try("egress socket", bytes.Contains(b, []byte(" 200 ")))
	}

	_ = filepath.WalkDir(p.StateDir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			b, _ := os.ReadFile(path)
			try("file "+path, secret(b))
		}
		return nil
	})
	data, err := json.Marshal(reached)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Out, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestAFencedStageReachesNoStorageToken runs the probe where an agent stage,
// a repository command and mise run, and with the fence off. The last is the
// control: the same probe then gets through, so a closed route is the fence's.
//
// It stands a loopback server in for the metadata server's link-local address
// and a sleeping process in for the runner's own /proc entry. It says nothing
// of Cloud Run's kernel, of a stage that runs unfenced, or of the Docker
// socket a `docker: true` run holds.
func TestAFencedStageReachesNoStorageToken(t *testing.T) {
	skipWithoutRunnerFence(t)
	ctx := t.Context()
	svc, meta := newStorageAskFake(t), gitMetadataFake(t, gitServiceIDToken)
	addr := func(url string) string { return strings.TrimPrefix(url, "http://") }

	r := egressTestRun(t, "api", []string{storageProbeListed + ":" + storageProbeListenP}, nil,
		jobTriple{Profile: "standard", Entry: "api"})
	r.slug, r.runID = svcSlug, svcRunID
	r.d.Execution, r.d.Now = svcExecution, time.Now
	r.ident.tok = gitRunIdentity(t)
	r.d.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		credentialsServiceURLEnv + "=" + svc.srv.URL,
		metadataHostEnv + "=" + addr(meta.URL),
		identitywire.TicketEnv + "=" + storageProbeTicket,
	}
	if tok, _, err := r.storageToken(ctx, svc.srv.URL); err != nil || tok != storageProbeToken {
		t.Fatalf("the runner's own ask = %q, %v; want the token, or the routes below lead nowhere", tok, err)
	}

	runner := exec.Command("sleep", "300")
	runner.Env = r.d.Env
	if err := runner.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runner.Process.Kill(); _ = runner.Wait() })

	gwSock := filepath.Join(r.d.StateDir, gatewaySocketName)
	gw, err := gateway.Start(ctx, gateway.Options{
		Upstream: gateway.Upstream{Kind: gateway.KindService, BaseURL: svc.srv.URL, Service: &gateway.Service{
			IDToken:    func(context.Context) (string, error) { return gitServiceIDToken, nil },
			RunIDToken: func() string { return r.ident.tok.Token() },
			Job:        "fugaro-job",
		}},
		Prices: pricing.Embedded(), Mode: gateway.Observe, Socket: gwSock, Log: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gw.Close(context.Background()) })
	r.gwAgent = &agent.Gateway{BaseURL: gw.URL(), Token: gw.Token(), Socket: gwSock}

	r.egressList = []string{storageProbeListed + ":" + storageProbeListenP}
	r.egressSock = filepath.Join(r.d.StateDir, egressSocketName)
	if r.egress, err = newEgress(ctx, r.egressSock, r.egressList); err != nil {
		t.Fatal(err)
	}
	// The owner listed the host, and it resolves to the metadata server.
	r.egress.resolve = fixedResolver("169.254.169.254")
	r.egress.dial = func(context.Context, string, string) (net.Conn, error) { return net.Dial("tcp", addr(meta.URL)) }
	r.egress.setLog(slog.New(slog.DiscardHandler))
	r.egress.serve()
	t.Cleanup(r.closeEgress)

	env, _, err := agent.BuildEnv(r.d.Env, agent.EnvSpec{ChainServed: true, Gateway: r.gwAgent})
	if err != nil {
		t.Fatal(err)
	}
	probe := func(t *testing.T, fence []string) []string {
		t.Helper()
		out := filepath.Join(t.TempDir(), "reached")
		arg, err := json.Marshal(storageProbe{Metadata: addr(meta.URL), Service: addr(svc.srv.URL),
			Gateway: gwSock, Egress: r.egressSock, GatewayToken: gw.Token(), StateDir: r.d.StateDir, Out: out})
		if err != nil {
			t.Fatal(err)
		}
		var said bytes.Buffer
		pctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		code, err := procgroup.Run(pctx, procgroup.Cmd{Name: os.Args[0], Args: []string{"-test.run=^TestStorageTokenProbe$"},
			Fence: fence, Env: append(slices.Clone(env), storageProbeEnv+"="+string(arg)), Stdout: &said, Stderr: &said})
		if err != nil || code != 0 {
			t.Fatalf("the probe exited %d, %v: %s", code, err, said.String())
		}
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		var reached []string
		if err := json.Unmarshal(data, &reached); err != nil {
			t.Fatal(err)
		}
		return reached
	}

	network := []string{"metadata server", "credentials service"}
	for _, tc := range []struct {
		name  string
		off   bool
		fence func() []string
		want  []string
	}{
		{"agent stage", false, func() []string { return r.agentFence("implement") }, nil},
		{"review stage", false, func() []string { return r.agentFence("review") }, nil},
		{"repository command", false, r.childFence, nil},
		// mise and a cache's warm keep the job's network, and hold no run identity.
		{"mise", false, r.miseFence, network},
		{"fence off", true, func() []string { return r.agentFence("implement") }, append(slices.Clone(network), "runner's /proc")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			IsolationOff = tc.off
			defer func() { IsolationOff = true }()
			if got := probe(t, tc.fence()); !slices.Equal(got, tc.want) {
				t.Errorf("reached %q, want %q", got, tc.want)
			}
		})
	}
}
