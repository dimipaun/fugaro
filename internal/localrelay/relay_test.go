package localrelay

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/googlecred"
	"github.com/dimipaun/fugaro/internal/identitywire"
)

const childEnv = "FUGARO_TEST_RELAY_CHILD"

// TestMain lets Ensure start this test binary as the detached relay.
func TestMain(m *testing.M) {
	if dir := os.Getenv(childEnv); dir != "" {
		err := Serve(context.Background(), Options{
			Dir: dir, Key: os.Args[1], Service: &url.URL{Scheme: "http", Host: "127.0.0.1:1"},
			Token: fixed("t"), Alternate: fixed("t"),
			Running: func(context.Context) bool { return false }, Idle: time.Second, Poll: 50 * time.Millisecond,
		})
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fixed(v string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) { return v, nil }
}

type seen struct {
	method, uri, body string
	header            http.Header
}

type upstream struct {
	mu     sync.Mutex
	got    []seen
	answer func(http.ResponseWriter, *http.Request)
}

func (u *upstream) calls() []seen {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.got)
}

// relay is a fake service behind the relay, both on real sockets.
func relay(t *testing.T) (*upstream, string) {
	t.Helper()
	u := &upstream{}
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		u.mu.Lock()
		u.got = append(u.got, seen{r.Method, r.RequestURI, string(b), r.Header.Clone()})
		u.mu.Unlock()
		if u.answer != nil {
			u.answer(w, r)
		}
	}))
	t.Cleanup(svc.Close)
	target, err := url.Parse(svc.URL)
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(Handler(target, fixed("person-token"), fixed("other-token")))
	t.Cleanup(front.Close)
	return u, front.URL
}

// send writes one raw request, so no client cleans the path or the headers.
func send(t *testing.T, front, requestLine string, headers ...string) (int, string) {
	t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(front, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	head := requestLine + " HTTP/1.1\r\n"
	if !slices.ContainsFunc(headers, func(h string) bool { return strings.HasPrefix(h, "Host:") }) {
		head += "Host: host.docker.internal:1234\r\n"
	}
	for _, h := range headers {
		head += h + "\r\n"
	}
	if _, err := io.WriteString(conn, head+"Content-Length: 4\r\nConnection: close\r\n\r\nbody"); err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(conn)
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(raw))
	if len(fields) < 2 {
		t.Fatalf("no answer: %q", raw)
	}
	status := 0
	for _, c := range fields[1] {
		status = status*10 + int(c-'0')
	}
	return status, string(raw)
}

const runHeader = credsvc.HeaderRunIdentity + ": run-token"

func TestRelayForwardsLocalRoutes(t *testing.T) {
	u, front := relay(t)
	for _, route := range credsvc.LocalRunRoutes() {
		if strings.HasSuffix(route, "/") {
			route += "ws/repo.git/info/refs"
		}
		status, _ := send(t, front, "POST "+route+"?service=git-upload-pack", runHeader,
			"Authorization: Bearer container", "X-Serverless-Authorization: Bearer container", "X-Other: kept")
		if status != 200 {
			t.Fatalf("%s: status %d", route, status)
		}
		got := u.calls()[len(u.calls())-1]
		if got.uri != route+"?service=git-upload-pack" || got.body != "body" || got.method != "POST" {
			t.Errorf("%s: forwarded %s %s %q", route, got.method, got.uri, got.body)
		}
		if a := got.header.Values("Authorization"); !slices.Equal(a, []string{"Bearer person-token"}) {
			t.Errorf("%s: Authorization %q", route, a)
		}
		if p := got.header.Values(credsvc.HeaderPersonIdentity); !slices.Equal(p, []string{"person-token"}) {
			t.Errorf("%s: %s %q", route, credsvc.HeaderPersonIdentity, p)
		}
		if got.header.Values("X-Serverless-Authorization") != nil || got.header.Get("X-Other") != "kept" ||
			got.header.Get(credsvc.HeaderRunIdentity) != "run-token" || got.header.Get("X-Forwarded-For") != "" || got.header.Get("Accept-Encoding") != "" {
			t.Errorf("%s: headers %v", route, got.header)
		}
	}
	// The claim is the one call made before there is a run token.
	if status, _ := send(t, front, "POST "+identitywire.ClaimPath); status != 200 {
		t.Errorf("claim without a run token: %d", status)
	}
	// A percent-encoded path is judged decoded and forwarded as written.
	encoded := credsvc.BitbucketProxyPrefix + "ws%2Frepo.git"
	send(t, front, "GET "+encoded, runHeader)
	if got := u.calls()[len(u.calls())-1].uri; got != encoded {
		t.Errorf("forwarded %q, want %q", got, encoded)
	}
}

// A header the caller names in Connection must not be dropped on the way, or the
// service would read the person's token with no run identity beside it.
func TestRelayKeepsHeadersNamedInConnection(t *testing.T) {
	u, front := relay(t)
	status, _ := send(t, front, "POST "+credsvc.MintPath, runHeader, "Connection: "+credsvc.HeaderRunIdentity)
	if status != 200 || u.calls()[0].header.Get(credsvc.HeaderRunIdentity) != "run-token" {
		t.Errorf("status %d, calls %v", status, u.calls())
	}
}

func TestRelayRefusesOtherRoutes(t *testing.T) {
	u, front := relay(t)
	for _, path := range []string{
		"/", "/v1", credsvc.SignPath, credsvc.VerifyPath, credsvc.SlipPath, credsvc.GitHubReadPath, credsvc.MergeMintPath, credsvc.BitbucketMergePath, credsvc.BitbucketDraftPath,
		identitywire.TicketPath, credsvc.MintPath + "/", "/" + credsvc.MintPath, credsvc.MintPath + "/../sign",
		credsvc.BitbucketProxyPrefix + "../../sign", credsvc.BitbucketProxyPrefix + "a/%2e%2e/b",
		credsvc.BitbucketProxyPrefix + "a%2F..%2Fb", credsvc.BitbucketProxyPrefix + "./a",
	} {
		if status, _ := send(t, front, "POST "+path, runHeader); status != 404 {
			t.Errorf("%s: status %d, want 404", path, status)
		}
	}
	for _, h := range credsvc.LocalRunRefusedHeaders() {
		for _, line := range []string{h + ": x", h + ":", strings.ToLower(h) + ":"} {
			if status, _ := send(t, front, "POST "+credsvc.MintPath, runHeader, line); status != 403 {
				t.Errorf("%q: status %d, want 403", line, status)
			}
		}
	}
	for _, route := range credsvc.LocalRunRoutes() {
		if route == identitywire.ClaimPath {
			continue
		}
		for _, headers := range [][]string{nil, {credsvc.HeaderRunIdentity + ":"}, {credsvc.HeaderRunIdentity + ":   "}} {
			if status, _ := send(t, front, "POST "+route, headers...); status != 403 {
				t.Errorf("%s with %q: status %d, want 403", route, headers, status)
			}
		}
	}
	if got := u.calls(); len(got) != 0 {
		t.Errorf("a refused request reached the service: %v", got)
	}
}

func TestRelayRefusesOriginAndForeignHost(t *testing.T) {
	u, front := relay(t)
	for _, h := range []string{"Origin: https://evil.example", "Origin:", "Host: evil.example", "Host: 10.0.0.1:80", "Host: host.docker.internal.evil.example"} {
		if status, _ := send(t, front, "POST "+credsvc.MintPath, runHeader, h); status != 403 {
			t.Errorf("%q: status %d, want 403", h, status)
		}
	}
	if status, _ := send(t, front, "POST http://evil.example"+credsvc.MintPath, runHeader); status != 403 {
		t.Errorf("an absolute-form request for another host: %d", status)
	}
	if len(u.calls()) != 0 {
		t.Errorf("reached the service: %v", u.calls())
	}
	for _, h := range []string{"Host: 127.0.0.1:9", "Host: localhost", "Host: [::1]:9", "Host: host.docker.internal"} {
		if status, _ := send(t, front, "POST "+credsvc.MintPath, runHeader, h); status != 200 {
			t.Errorf("%q: status %d, want 200", h, status)
		}
	}
}

func TestRelayNoRedirect(t *testing.T) {
	u, front := relay(t)
	u.answer = func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	}
	if status, _ := send(t, front, "POST "+credsvc.MintPath, runHeader); status != 307 || len(u.calls()) != 1 {
		t.Errorf("status %d after %d calls", status, len(u.calls()))
	}
}

func TestRelayRetriesARefusedIdentity(t *testing.T) {
	u, front := relay(t)
	u.answer = func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer other-token" {
			w.WriteHeader(http.StatusUnauthorized)
		}
	}
	status, _ := send(t, front, "POST "+credsvc.MintPath, runHeader)
	got := u.calls()
	if status != 200 || len(got) != 2 || got[1].body != "body" {
		t.Fatalf("status %d, calls %v", status, got)
	}
	for i, want := range []string{"person-token", "other-token"} {
		if p := got[i].header.Values(credsvc.HeaderPersonIdentity); !slices.Equal(p, []string{want}) {
			t.Errorf("call %d: %s %q", i, credsvc.HeaderPersonIdentity, p)
		}
	}
}

// An ended run stays ended whoever asks, so it is not asked twice.
func TestRelayDoesNotRetryRunEnded(t *testing.T) {
	u, front := relay(t)
	u.answer = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(credsvc.StatusUnverified)
		io.WriteString(w, `{"error":"`+credsvc.ErrorRunEnded+`","message":"over"}`)
	}
	status, raw := send(t, front, "POST "+credsvc.MintPath, runHeader)
	if status != credsvc.StatusUnverified || len(u.calls()) != 1 || !strings.Contains(raw, "over") {
		t.Fatalf("status %d, %d calls: %s", status, len(u.calls()), raw)
	}
}

// session is a sign-in whose tokens nobody asks for.
type session struct{ googlecred.Provider }

func TestRelayMintFailureNamesNoCause(t *testing.T) {
	front := httptest.NewServer(Handler(&url.URL{Scheme: "http", Host: "127.0.0.1:1"},
		func(context.Context) (string, error) { return "", io.ErrUnexpectedEOF }, fixed("")))
	defer front.Close()
	status, body := send(t, front.URL, "POST "+credsvc.MintPath, runHeader)
	if status != 502 || strings.Contains(body, "EOF") || !strings.Contains(body, "gcloud") {
		t.Errorf("status %d, %q", status, body)
	}
	t.Setenv(googlecred.EnvFile, "")
	t.Cleanup(googlecred.Reset)
	googlecred.Register("p", func() googlecred.Provider { return session{} }, "http://127.0.0.1:1")
	status, body = send(t, front.URL, "POST "+credsvc.MintPath, runHeader)
	if status != 502 || strings.Contains(body, "gcloud") || !strings.Contains(body, "run fugaro login") {
		t.Errorf("one signed in: status %d, %q", status, body)
	}
}

func start(t *testing.T, dir, key string) string {
	t.Helper()
	t.Setenv(childEnv, dir)
	addr, err := Ensure(t.Context(), dir, key, []string{os.Args[0], key})
	if err != nil {
		t.Fatal(err)
	}
	return addr
}

func TestRelayLoopbackOnly(t *testing.T) {
	host, _, err := net.SplitHostPort(start(t, t.TempDir(), "k"))
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Errorf("listens on %q: %v", host, err)
	}
}

func TestRelayPerServiceAndPerson(t *testing.T) {
	if a, b, c := Key("https://a", "p@example.com"), Key("https://b", "p@example.com"), Key("https://a", "q@example.com"); a == b || a == c {
		t.Errorf("keys collide: %s %s %s", a, b, c)
	}
	dir := t.TempDir()
	first := start(t, dir, "one")
	if again := start(t, dir, "one"); again != first {
		t.Errorf("a second relay was started: %s then %s", first, again)
	}
	if other := start(t, dir, "two"); other == first {
		t.Errorf("two keys share %s", first)
	}
}

// The child idles out after a second and a later Ensure starts another.
func TestRelayIdleExit(t *testing.T) {
	dir := t.TempDir()
	addr := start(t, dir, "k")
	deadline := time.Now().Add(20 * time.Second)
	for alive(path(dir, "k")) != "" {
		if time.Now().After(deadline) {
			t.Fatal("the idle relay did not exit")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if c, err := net.Dial("tcp", addr); err == nil {
		c.Close()
		t.Error("still listening")
	}
	if start(t, dir, "k") == "" {
		t.Error("no new relay")
	}
}

func TestRelayIdleExitWaitsForContainers(t *testing.T) {
	var mu sync.Mutex
	running, done := true, make(chan error, 1)
	go func() {
		done <- Serve(t.Context(), Options{
			Dir: t.TempDir(), Key: "k", Service: &url.URL{Scheme: "http", Host: "127.0.0.1:1"},
			Token: fixed("t"), Alternate: fixed("t"), Idle: 200 * time.Millisecond, Poll: 20 * time.Millisecond,
			Running: func(context.Context) bool { mu.Lock(); defer mu.Unlock(); return running },
		})
	}()
	select {
	case err := <-done:
		t.Fatalf("exited with a container running: %v", err)
	case <-time.After(600 * time.Millisecond):
	}
	mu.Lock()
	running = false
	mu.Unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("did not exit")
	}
}

func TestRelayHandedOutIsNotIdle(t *testing.T) {
	dir, done := t.TempDir(), make(chan error, 1)
	go func() {
		done <- Serve(t.Context(), Options{
			Dir: dir, Key: "k", Service: &url.URL{Scheme: "http", Host: "127.0.0.1:1"},
			Token: fixed("t"), Alternate: fixed("t"), Idle: time.Second, Poll: 20 * time.Millisecond,
			Running: func(context.Context) bool { return false },
		})
	}()
	for alive(path(dir, "k")) == "" {
		time.Sleep(10 * time.Millisecond)
	}
	for range 25 {
		if _, err := Ensure(t.Context(), dir, "k", []string{"/nonexistent"}); err != nil {
			t.Fatalf("the relay handed out had exited: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("did not exit")
	}
}
