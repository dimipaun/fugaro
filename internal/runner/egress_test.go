package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// captureLog records the messages a listener logs, so a test can read the raw
// text without slog's quoting hiding the bytes safetext is meant to strip.
type captureLog struct {
	mu   sync.Mutex
	msgs []string
}

func (c *captureLog) Enabled(context.Context, slog.Level) bool { return true }

func (c *captureLog) Handle(_ context.Context, r slog.Record) error {
	c.mu.Lock()
	c.msgs = append(c.msgs, r.Message)
	c.mu.Unlock()
	return nil
}

func (c *captureLog) WithAttrs([]slog.Attr) slog.Handler { return c }
func (c *captureLog) WithGroup(string) slog.Handler      { return c }

func (c *captureLog) messages() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.msgs...)
}

type egressHarness struct {
	e      *egress
	socket string
	logs   *captureLog
}

// startTestEgress binds a socket in a temp dir and serves it with the given
// seams; a nil seam keeps the default.
func startTestEgress(t *testing.T, allow []string, readTimeout time.Duration, resolve func(context.Context, string) ([]net.IP, error), dial func(context.Context, string, string) (net.Conn, error)) *egressHarness {
	t.Helper()
	socket := filepath.Join(socketDir(t), egressSocketName)
	ctx, cancel := context.WithCancel(context.Background())
	e, err := newEgress(ctx, socket, allow)
	if err != nil {
		cancel()
		t.Fatalf("newEgress: %v", err)
	}
	if resolve != nil {
		e.resolve = resolve
	}
	if dial != nil {
		e.dial = dial
	}
	if readTimeout > 0 {
		e.readTimeout = readTimeout
	}
	cap := &captureLog{}
	e.setLog(slog.New(cap))
	e.serve()
	t.Cleanup(func() {
		cancel()
		_ = e.Close()
	})
	return &egressHarness{e: e, socket: socket, logs: cap}
}

func (h *egressHarness) connect(t *testing.T, line string) net.Conn {
	t.Helper()
	c, err := net.Dial("unix", h.socket)
	if err != nil {
		t.Fatalf("dial egress socket: %v", err)
	}
	// An empty line is no write at all: a zero-byte write to a connection the
	// listener has already refused and closed can fail with a broken pipe.
	if line != "" {
		if _, err := c.Write([]byte(line)); err != nil {
			t.Fatalf("write target line: %v", err)
		}
	}
	return c
}

// expectClosed asserts a refused connection is closed rather than answered.
func expectClosed(t *testing.T, c net.Conn) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	var b [1]byte
	n, err := c.Read(b[:])
	if err == nil {
		t.Fatalf("refused connection served %d bytes", n)
	}
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("refused connection was left open")
	}
}

func fixedResolver(ips ...string) func(context.Context, string) ([]net.IP, error) {
	return func(context.Context, string) ([]net.IP, error) {
		out := make([]net.IP, 0, len(ips))
		for _, s := range ips {
			out = append(out, net.ParseIP(s))
		}
		return out, nil
	}
}

// pipeDialer stands in for the dial: it records the address and hands the
// test the far end of a pipe so it can drive the relay.
type pipeDialer struct {
	mu    sync.Mutex
	addrs []string
	far   chan net.Conn
}

func newPipeDialer() *pipeDialer { return &pipeDialer{far: make(chan net.Conn, 8)} }

func (p *pipeDialer) dial(_ context.Context, _, addr string) (net.Conn, error) {
	p.mu.Lock()
	p.addrs = append(p.addrs, addr)
	p.mu.Unlock()
	server, client := net.Pipe()
	p.far <- client
	return server, nil
}

func (p *pipeDialer) dialed() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.addrs...)
}

func TestEgressRefusesUnlisted(t *testing.T) {
	resolved := false
	refusedDial := false
	h := startTestEgress(t, []string{"registry.example.com"}, 0,
		func(context.Context, string) ([]net.IP, error) {
			resolved = true
			return []net.IP{net.ParseIP("10.0.0.1")}, nil
		},
		func(context.Context, string, string) (net.Conn, error) {
			refusedDial = true
			return nil, errors.New("must not dial")
		})

	for _, line := range []string{
		egressTargetLine("evil.example.com", "443"),
		egressTargetLine("registry.example.com", "80"),
	} {
		c := h.connect(t, line)
		expectClosed(t, c)
		_ = c.Close()
	}
	if resolved {
		t.Error("an unlisted target was resolved")
	}
	if refusedDial {
		t.Error("an unlisted target was dialled")
	}
	if got := h.e.refusedListedAddress(); got {
		t.Error("an unlisted refusal was reported as a listed-address refusal")
	}
}

func TestEgressRefusedRanges(t *testing.T) {
	for _, addr := range []string{
		"127.0.0.1",
		"169.254.169.254",
		"::ffff:169.254.169.254",
		"0.1.2.3",
		"::",
		"64:ff9b::a9fe:a9fe",
		"fd20:ce::254",
		"fe80::1",
		"224.0.0.1",
		"ff02::1",
	} {
		t.Run(addr, func(t *testing.T) {
			ip := net.ParseIP(addr)
			if ip == nil {
				t.Fatalf("bad test address %q", addr)
			}
			var dialed string
			h := startTestEgress(t, []string{"blocked.example"}, 0,
				fixedResolver(addr),
				func(_ context.Context, _, a string) (net.Conn, error) {
					dialed = a
					return nil, errors.New("must not dial")
				})
			c := h.connect(t, egressTargetLine("blocked.example", "443"))
			expectClosed(t, c)
			_ = c.Close()
			if dialed != "" {
				t.Errorf("a refused address was dialled: %s", dialed)
			}
			if !h.e.refusedListedAddress() {
				t.Errorf("%s was not reported as a listed-address refusal", addr)
			}
		})
	}
}

func TestEgressAllowsPrivate(t *testing.T) {
	p := newPipeDialer()
	h := startTestEgress(t, []string{"nexus.internal"}, 0, fixedResolver("10.1.2.3"), p.dial)
	c := h.connect(t, egressTargetLine("nexus.internal", "443"))
	defer c.Close()
	far := <-p.far
	defer far.Close()

	if got := p.dialed(); len(got) != 1 || got[0] != "10.1.2.3:443" {
		t.Fatalf("private address not dialled as checked: %v", got)
	}
	if h.e.refusedListedAddress() {
		t.Error("an allowed private address was reported as a refusal")
	}
}

func TestEgressDialsCheckedAddress(t *testing.T) {
	p := newPipeDialer()
	h := startTestEgress(t, []string{"reg.example:8443"}, 0, fixedResolver("192.0.2.5"), p.dial)
	c := h.connect(t, egressTargetLine("reg.example", "8443"))
	defer c.Close()
	far := <-p.far
	defer far.Close()

	got := p.dialed()
	if len(got) != 1 || got[0] != "192.0.2.5:8443" {
		t.Fatalf("dialled %v, want the checked address 192.0.2.5:8443", got)
	}
}

func TestEgressFirstLineBounded(t *testing.T) {
	h := startTestEgress(t, nil, 200*time.Millisecond, nil, nil)

	t.Run("300 bytes accepted", func(t *testing.T) {
		line := strings.Repeat("a", 296) + ":443"
		if len(line) != egressMaxFirstLine {
			t.Fatalf("fixture line is %d bytes", len(line))
		}
		client, server := net.Pipe()
		defer server.Close()
		defer client.Close()
		go func() { _, _ = client.Write([]byte(line + "\n")) }()
		raw, err := h.e.readTarget(server)
		if err != nil {
			t.Fatalf("300-byte first line refused: %v", err)
		}
		host, port, err := egressParseTarget(raw)
		if err != nil {
			t.Fatalf("300-byte target did not parse: %v", err)
		}
		if host != strings.Repeat("a", 296) || port != "443" {
			t.Fatalf("read %q:%q", host, port)
		}
	})

	t.Run("301 bytes refused", func(t *testing.T) {
		line := strings.Repeat("a", 297) + ":443"
		client, server := net.Pipe()
		defer server.Close()
		defer client.Close()
		go func() { _, _ = client.Write([]byte(line + "\n")) }()
		if _, err := h.e.readTarget(server); err == nil {
			t.Fatal("a first line longer than 300 bytes was accepted")
		}
	})

	t.Run("no line within the timeout refused", func(t *testing.T) {
		client, server := net.Pipe()
		defer server.Close()
		defer client.Close()
		if _, err := h.e.readTarget(server); err == nil {
			t.Fatal("a silent connection was accepted")
		}
	})
}

func TestEgressConnectionCap(t *testing.T) {
	h := startTestEgress(t, []string{"x.example"}, 0, nil, nil)

	held := make([]net.Conn, 0, egressMaxConns)
	for i := 0; i < egressMaxConns; i++ {
		held = append(held, h.connect(t, ""))
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(h.e.sem) < egressMaxConns && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := len(h.e.sem); got != egressMaxConns {
		t.Fatalf("only %d of %d slots were taken", got, egressMaxConns)
	}
	over := h.connect(t, "")
	expectClosed(t, over)
	_ = over.Close()
	for _, c := range held {
		_ = c.Close()
	}
}

func TestEgressLogsSafeHost(t *testing.T) {
	h := startTestEgress(t, nil, 0, nil, nil)
	host := "bad\x1bhost\x00" + strings.Repeat("z", 150)
	c := h.connect(t, egressTargetLine(host, "443"))
	expectClosed(t, c)
	_ = c.Close()

	msgs := h.logs.messages()
	if len(msgs) != 1 {
		t.Fatalf("got %d log lines, want 1: %v", len(msgs), msgs)
	}
	msg := msgs[0]
	if strings.ContainsAny(msg, "\x1b\x00\n\r") {
		t.Errorf("the log line carries a raw control character: %q", msg)
	}
	if !strings.Contains(msg, "not in the egress list") {
		t.Errorf("the log line does not name the reason: %q", msg)
	}
	if n := len([]rune(msg)); n > 130 {
		t.Errorf("the log line is %d runes, want it clipped", n)
	}
}

func TestEgressRefusalLogBounded(t *testing.T) {
	h := startTestEgress(t, nil, 0, nil, nil)
	const excess = 5
	for i := 0; i < egressRefusalLogLimit+excess; i++ {
		c := h.connect(t, egressTargetLine(fmt.Sprintf("h%d.example", i), "443"))
		expectClosed(t, c)
		_ = c.Close()
	}
	count := func(sub string) int {
		n := 0
		for _, m := range h.logs.messages() {
			if strings.Contains(m, sub) {
				n++
			}
		}
		return n
	}
	if n := count("egress: refused "); n != egressRefusalLogLimit {
		t.Fatalf("got %d per-refusal lines, want %d", n, egressRefusalLogLimit)
	}
	if n := count("more connections refused"); n != 0 {
		t.Fatalf("the count line was logged before Close: %d", n)
	}
	_ = h.e.Close()
	if n := count("more connections refused"); n != 1 {
		t.Fatalf("got %d count lines at Close, want 1", n)
	}
	if count(fmt.Sprintf("%d more connections refused", excess)) != 1 {
		t.Fatalf("the count line does not carry the count: %v", h.logs.messages())
	}
}

func TestEgressReportsAnAddressRefusal(t *testing.T) {
	t.Run("listed host in a refused range", func(t *testing.T) {
		h := startTestEgress(t, []string{"meta.example"}, 0, fixedResolver("169.254.169.254"), nil)
		c := h.connect(t, egressTargetLine("meta.example", "443"))
		expectClosed(t, c)
		_ = c.Close()
		if !h.e.refusedListedAddress() {
			t.Error("a listed host refused by address was not reported")
		}
	})

	t.Run("listed host that resolves fine", func(t *testing.T) {
		p := newPipeDialer()
		h := startTestEgress(t, []string{"svc.example"}, 0, fixedResolver("192.0.2.9"), p.dial)
		c := h.connect(t, egressTargetLine("svc.example", "443"))
		defer c.Close()
		far := <-p.far
		defer far.Close()
		if h.e.refusedListedAddress() {
			t.Error("a served connection was reported as a refusal")
		}
	})
}

func TestEgressRelaysBytes(t *testing.T) {
	p := newPipeDialer()
	h := startTestEgress(t, []string{"svc.example"}, 0, fixedResolver("192.0.2.7"), p.dial)
	c := h.connect(t, egressTargetLine("svc.example", "443"))
	defer c.Close()
	far := <-p.far
	defer far.Close()

	payload := []byte("ping")
	if _, err := c.Write(payload); err != nil {
		t.Fatalf("write payload: %v", err)
	}
	_ = far.SetReadDeadline(time.Now().Add(2 * time.Second))
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(far, got); err != nil {
		t.Fatalf("read relayed payload: %v", err)
	}
	if string(got) != "ping" {
		t.Fatalf("relayed %q, want %q", got, payload)
	}

	if _, err := far.Write([]byte("pong")); err != nil {
		t.Fatalf("write response: %v", err)
	}
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	resp := make([]byte, 4)
	if _, err := io.ReadFull(c, resp); err != nil {
		t.Fatalf("read relayed response: %v", err)
	}
	if string(resp) != "pong" {
		t.Fatalf("relayed %q, want %q", resp, "pong")
	}
}

// localEgress starts a listener for a run of a list whose one host resolves to
// addr, with host.docker.internal at a public address, so the host's refusal
// does not rest on the private ranges. It reports what was dialled.
func localEgress(t *testing.T, dockerLocal bool, addr string) string {
	t.Helper()
	old := egressHostResolve
	egressHostResolve = fixedResolver("203.0.113.7")
	t.Cleanup(func() { egressHostResolve = old })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e, err := newEgress(ctx, filepath.Join(socketDir(t), egressSocketName), []string{"listed.example"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	if dockerLocal {
		if err := e.refuseLocal(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var dialed string
	e.resolve = fixedResolver(addr)
	e.dial = func(_ context.Context, _, a string) (net.Conn, error) {
		dialed = a
		return nil, errors.New("unreachable")
	}
	client, server := net.Pipe()
	done := make(chan struct{})
	go func() { e.handle(server); close(done) }()
	if _, err := client.Write([]byte(egressTargetLine("listed.example", "443"))); err != nil {
		t.Fatal(err)
	}
	<-done
	return dialed
}

var egressPrivate = []string{
	"10.1.2.3", "172.16.0.1", "172.31.255.254", "192.168.1.10", "::ffff:192.168.1.10",
	"100.64.0.1", "100.127.255.254", "fc00::1", "fdc4:f303:9324::254", "203.0.113.7",
}

func TestEgressDockerLocalRefusesPrivate(t *testing.T) {
	for _, addr := range egressPrivate {
		if got := localEgress(t, true, addr); got != "" {
			t.Errorf("%s: dialled %s", addr, got)
		}
	}
	if got := localEgress(t, true, "93.184.216.34"); got == "" {
		t.Error("a public address was refused")
	}
}

func TestEgressCloudUnchanged(t *testing.T) {
	for _, addr := range egressPrivate {
		if got := localEgress(t, false, addr); got == "" {
			t.Errorf("%s: refused on a cloud run", addr)
		}
	}
}
