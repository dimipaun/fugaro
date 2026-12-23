package runner

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/procgroup"
)

// provisionTestRun is an isolated docker-local run with its proxy started,
// whose dials all land on a test server.
func provisionTestRun(t *testing.T) *run {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "pong") }))
	t.Cleanup(srv.Close)
	IsolationOff = false
	old := egressHostResolve
	egressHostResolve = fixedResolver("192.168.65.254")
	t.Cleanup(func() { IsolationOff, egressHostResolve = true, old })
	r := egressTestRun(t, "api", nil, []string{backend.LocalExecutionEnv + "=x"}, jobTriple{})
	r.d.Log = slog.New(slog.DiscardHandler)
	if err := r.startProvisionProxy(context.Background()); err != nil {
		t.Fatalf("startProvisionProxy: %v", err)
	}
	t.Cleanup(r.closeEgress)
	r.provNet.dial = func(context.Context, string, string) (net.Conn, error) {
		return net.Dial("tcp", srv.Listener.Addr().String())
	}
	return r
}

func stepToken(r *run) string {
	if t := r.provNet.token.Load(); t != nil {
		return *t
	}
	return ""
}

// proxyStatus sends one request line to the proxy and answers the status, and
// for an accepted tunnel the status of a request sent through it.
func proxyStatus(t *testing.T, r *run, token, method, target string) (int, int) {
	t.Helper()
	c, err := net.Dial("unix", r.provNet.socket)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	req := token + "\n" + method + " " + target + " HTTP/1.1\r\nHost: x.invalid\r\n\r\n"
	if _, err := io.WriteString(c, req); err != nil {
		return 0, 0
	}
	br := bufio.NewReader(c)
	res, err := http.ReadResponse(br, &http.Request{Method: method})
	if err != nil {
		return 0, 0 // closed unanswered
	}
	if method != http.MethodConnect || res.StatusCode != http.StatusOK {
		return res.StatusCode, 0
	}
	if _, err := io.WriteString(c, "GET / HTTP/1.1\r\nHost: x.invalid\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	inner, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, inner.StatusCode
}

func TestProvisionProxyChecksAddresses(t *testing.T) {
	r := provisionTestRun(t)
	done := r.openProvisionNet()
	old := stepToken(r)
	done()
	for _, token := range []string{"", old} {
		if got, _ := proxyStatus(t, r, token, "CONNECT", "192.0.2.5:443"); got != 0 {
			t.Errorf("CONNECT outside a provisioning step = %d, want the connection closed", got)
		}
	}
	defer r.openProvisionNet()()
	token := stepToken(r)
	if got, _ := proxyStatus(t, r, old, "CONNECT", "192.0.2.5:443"); got != 0 {
		t.Errorf("CONNECT with an earlier step's token = %d, want the connection closed", got)
	}
	if got, inner := proxyStatus(t, r, token, "CONNECT", "192.0.2.5:443"); got != 200 || inner != 200 {
		t.Errorf("CONNECT to a public address = %d/%d, want 200/200", got, inner)
	}
	if got, _ := proxyStatus(t, r, token, "GET", "http://192.0.2.5/x"); got != 200 {
		t.Errorf("GET of a public address = %d, want 200", got)
	}
	// The LAN, the host (and its relay), loopback and metadata.
	for _, host := range []string{"192.168.1.10", "10.0.0.1", "192.168.65.254", "127.0.0.1", "169.254.169.254", "[::ffff:192.168.1.10]"} {
		if got, _ := proxyStatus(t, r, token, "CONNECT", host+":443"); got != http.StatusForbidden {
			t.Errorf("CONNECT %s = %d, want 403", host, got)
		}
		if got, _ := proxyStatus(t, r, token, "GET", "http://"+host+"/"); got == 200 {
			t.Errorf("GET %s = 200, want a refusal", host)
		}
	}
}

func TestProvisionFenceAndMise(t *testing.T) {
	r := provisionTestRun(t)
	if argv := r.miseFence(); slices.Contains(argv, "--proxy-socket") {
		t.Errorf("miseFence outside a step = %v, want no network", argv)
	}
	done := r.openProvisionNet()
	argv := r.miseFence()
	done()
	if !argvHasPair(argv, "--proxy-socket", r.provNet.socket) || slices.Contains(argv, "--keep-network") || argv[1] != "-Urnpf" {
		t.Errorf("local miseFence = %v, want its own network and the proxy", argv)
	}
	var proxied []bool
	miseRun = func(_ context.Context, c procgroup.Cmd) (int, error) {
		proxied = append(proxied, argvHasPair(c.Fence, "--proxy-token", stepToken(r)))
		return 0, nil
	}
	defer func() { miseRun = procgroup.Run }()
	if err := r.miseInstall(context.Background(), []string{"mise.toml"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(proxied, []bool{true, true}) || stepToken(r) != "" {
		t.Errorf("proxied = %v, token after = %q; want both mise calls proxied, then closed", proxied, stepToken(r))
	}
	r.closeEgress()
	r.provNet = nil
	if argv := r.miseFence(); slices.Contains(argv, "--keep-network") {
		t.Errorf("miseFence with no proxy = %v, want no network", argv)
	}
}

func TestProvisionProxyFailsClosedAndCloudUnchanged(t *testing.T) {
	r := provisionTestRun(t)
	cloud := egressTestRun(t, "api", nil, nil, jobTriple{})
	if err := cloud.startProvisionProxy(context.Background()); err != nil || cloud.provNet != nil {
		t.Errorf("a cloud run: proxy = %v, %v; want none", cloud.provNet, err)
	}
	if argv := cloud.miseFence(); !slices.Contains(argv, "--keep-network") {
		t.Errorf("cloud miseFence = %v, want the job's network", argv)
	}
	egressHostResolve = fixedResolver()
	r.closeEgress()
	r.provNet = nil
	if err := r.startProvisionProxy(context.Background()); err == nil || r.provNet != nil {
		t.Errorf("startProvisionProxy with no host address = %v, want a refusal", err)
	}
}

// TestFencedProvisioningUsesProxy: under miseFence on a local run the only way
// out is the proxy, and it refuses the LAN.
func TestFencedProvisioningUsesProxy(t *testing.T) {
	skipWithoutRunnerFence(t)
	r := provisionTestRun(t)
	defer r.openProvisionNet()()
	code, stderr := runFencedChild(t, r.miseFence(), "http://192.0.2.5/", "")
	if code != 0 {
		t.Fatalf("the fenced command exited %d: %s", code, stderr)
	}
}

// A connection the step opened is dead once the step ends: a warm child can
// leave one, or the token, to the agent.
func TestProvisionProxyClosesWithTheStep(t *testing.T) {
	r := provisionTestRun(t)
	done := r.openProvisionNet()
	token := stepToken(r)
	kept, keptR := proxyDial(t, r, token, "GET http://192.0.2.5/ HTTP/1.1\r\nHost: x.invalid\r\n\r\n")
	tunnel, tunnelR := proxyDial(t, r, token, "CONNECT 192.0.2.5:443 HTTP/1.1\r\nHost: x.invalid\r\n\r\n")
	done()
	for name, c := range map[string]struct {
		conn net.Conn
		r    *bufio.Reader
	}{"kept-alive": {kept, keptR}, "tunnel": {tunnel, tunnelR}} {
		_, _ = io.WriteString(c.conn, "GET http://192.0.2.5/ HTTP/1.1\r\nHost: x.invalid\r\n\r\n")
		if _, err := c.r.ReadByte(); err == nil || os.IsTimeout(err) {
			t.Errorf("%s connection after the step: %v, want it closed", name, err)
		}
	}
}

func TestProvisionProxyPassesUpstreamEOF(t *testing.T) {
	r := provisionTestRun(t)
	defer r.openProvisionNet()()
	c, br := proxyDial(t, r, stepToken(r), "CONNECT 192.0.2.5:443 HTTP/1.1\r\nHost: x.invalid\r\n\r\n")
	if _, err := io.WriteString(c, "GET / HTTP/1.1\r\nHost: x.invalid\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(br); err != nil || !strings.HasSuffix(string(got), "pong") {
		t.Errorf("read %q, %v; want the answer and then EOF", got, err)
	}
}

// proxyDial opens a connection, sends one request and reads its whole answer.
func proxyDial(t *testing.T, r *run, token, request string) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("unix", r.provNet.socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := io.WriteString(c, token+"\n"+request); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(c)
	method, _, _ := strings.Cut(request, " ")
	res, err := http.ReadResponse(br, &http.Request{Method: method})
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("%s: %v, %v", method, res, err)
	}
	if method != http.MethodConnect {
		_, _ = io.Copy(io.Discard, res.Body)
	}
	return c, br
}

func TestWarmOpensProvisionProxy(t *testing.T) {
	w, _ := warmRunFixture(t)
	p := provisionTestRun(t)
	w.d.Env = append(w.d.Env, backend.LocalExecutionEnv+"=x")
	w.provNet = p.provNet
	var proxied, ran bool
	warmRun = func(_ context.Context, c procgroup.Cmd) (int, error) {
		ran, proxied = true, stepToken(w) != "" && argvHasPair(c.Fence, "--proxy-token", stepToken(w))
		return 1, nil
	}
	w.warmCaches(context.Background())
	if !ran || !proxied || stepToken(w) != "" {
		t.Errorf("ran %v, proxied %v, token after %q; want the warm proxied, then closed", ran, proxied, stepToken(w))
	}
}
