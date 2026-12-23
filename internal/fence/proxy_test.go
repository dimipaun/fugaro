package fence

import (
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestProxySocketOption(t *testing.T) {
	argv := Argv(Options{ProxySocket: "/s/p.sock", ProxyToken: "t"})
	o, err := parseEntry(append(argv[slices.Index(argv, EntryArg)+1:], "true"))
	if err != nil || o.proxySocket != "/s/p.sock" || o.proxyToken != "t" {
		t.Errorf("parseEntry = %+v, %v", o, err)
	}
	if _, err := parseEntry([]string{optionKeepNetwork, optionProxySocket, "/s/p.sock", optionProxyToken, "t", "--", "true"}); err == nil {
		t.Error("a proxy with the caller's network was accepted")
	}
}

// The child's proxy variables name a loopback port relayed, byte for byte, to
// the runner's socket.
func TestStartProxyRelays(t *testing.T) {
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(k, "")
	}
	t.Setenv("NODE_USE_ENV_PROXY", "")
	t.Setenv("JAVA_TOOL_OPTIONS", "-Xmx1g")
	dir, err := os.MkdirTemp("", "p")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "p.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = io.Copy(c, c)
	}()
	if err := startProxy(socket, "t"); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(os.Getenv("HTTPS_PROXY"))
	if err != nil {
		t.Fatal(err)
	}
	want := "-Xmx1g -Dhttp.proxyHost=127.0.0.1 -Dhttp.proxyPort=" + u.Port() +
		" -Dhttps.proxyHost=127.0.0.1 -Dhttps.proxyPort=" + u.Port() +
		" -Daether.connector.http.useSystemProperties=true"
	if got := os.Getenv("JAVA_TOOL_OPTIONS"); got != want || os.Getenv("NODE_USE_ENV_PROXY") != "1" {
		t.Errorf("JAVA_TOOL_OPTIONS = %q, want %q and NODE_USE_ENV_PROXY=1", got, want)
	}
	c, err := net.Dial("tcp", u.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = io.WriteString(c, "hello")
	got := make([]byte, 7)
	if _, err := io.ReadFull(c, got); err != nil || string(got) != "t\nhello" {
		t.Errorf("relayed %q, %v", got, err)
	}
}
