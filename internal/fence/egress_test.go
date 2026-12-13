package fence

import (
	"bufio"
	"io"
	"net"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestHostsFileMapsEachHost pins the fence's side of an egress list (R3): each
// distinct host, in first-appearance order, resolves to 127.1.0.N and is
// listened on for every port it was declared with, and the hosts file gets one
// line per host.
func TestHostsFileMapsEachHost(t *testing.T) {
	const base = "127.0.0.1 localhost\n::1 localhost\n"
	hosts := planEgress([]string{"nexus.example.com", "repo.example.com:8443", "nexus.example.com:8443", "nexus.example.com"})
	wantHosts := []egressHost{
		{host: "nexus.example.com", addr: "127.1.0.1", ports: []string{"443", "8443"}},
		{host: "repo.example.com", addr: "127.1.0.2", ports: []string{"8443"}},
	}
	if !reflect.DeepEqual(hosts, wantHosts) {
		t.Errorf("planEgress = %+v, want %+v", hosts, wantHosts)
	}
	want := base + "127.1.0.1 nexus.example.com\n127.1.0.2 repo.example.com\n"
	if got := string(egressHostsFile([]byte(base), hosts)); got != want {
		t.Errorf("egressHostsFile = %q, want %q", got, want)
	}
	// A hosts file with no trailing newline still gets whole lines appended.
	if got, want := string(egressHostsFile([]byte("127.0.0.1 localhost"), hosts[:1])), "127.0.0.1 localhost\n127.1.0.1 nexus.example.com\n"; got != want {
		t.Errorf("egressHostsFile without a trailing newline = %q, want %q", got, want)
	}
	// No hosts: the file is left exactly as it was.
	if got := string(egressHostsFile([]byte(base), nil)); got != base {
		t.Errorf("egressHostsFile with no hosts = %q, want the file unchanged", got)
	}
}

// TestArgvCarriesEgress pins the contract between a spawn site and the entry:
// the list and the socket reach the entry through Argv, and the entry parses
// them back out.
func TestArgvCarriesEgress(t *testing.T) {
	o := Options{Egress: []string{"nexus.example.com", "repo.example.com:8443"}, EgressSocket: "/run/egress.sock"}
	argv := Argv(o)
	wantTail := []string{optionEgress, "nexus.example.com", optionEgress, "repo.example.com:8443", optionEgressSocket, "/run/egress.sock", "--"}
	if len(argv) < len(wantTail) || !slices.Equal(argv[len(argv)-len(wantTail):], wantTail) {
		t.Errorf("Argv(%+v) = %v, want it to end with %v", o, argv, wantTail)
	}
	parsed, err := parseEntry(entryArgvFor(t, o, []string{"--", "sh"}))
	if err != nil {
		t.Fatalf("the entry refused its own argv: %v", err)
	}
	if !slices.Equal(parsed.egress, o.Egress) || parsed.egressSocket != o.EgressSocket {
		t.Errorf("the entry read egress %v, socket %q; want %v, %q", parsed.egress, parsed.egressSocket, o.Egress, o.EgressSocket)
	}
	// No list: no egress arguments at all, so a fence with none is the fence it
	// always was.
	got := Argv(Options{Services: "postgres"})
	if slices.Contains(got, optionEgress) || slices.Contains(got, optionEgressSocket) {
		t.Errorf("Argv with no egress = %v, want no egress arguments", got)
	}
}

// TestEntryRefusesEgressWithKeepNetwork is R3's refusal: a fence that keeps the
// caller's network already reaches the hosts, and a relay in it would listen on
// the caller's own loopback. Argv passes the pair through to the entry's
// refusal rather than dropping it.
func TestEntryRefusesEgressWithKeepNetwork(t *testing.T) {
	argv := entryArgvFor(t, Options{KeepNetwork: true, Egress: []string{"nexus.example.com"}, EgressSocket: "/run/egress.sock"}, []string{"--", "sh"})
	_, err := parseEntry(argv)
	if err == nil {
		t.Fatalf("parseEntry(%v) accepted egress with the network kept", argv)
	}
	for _, want := range []string{optionEgress, optionKeepNetwork} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("parseEntry err = %v, want it to name %q", err, want)
		}
	}
}

// TestRelayWritesTargetLine pins the relay's half of E4's line format: the
// socket's first line is `host:port`, and the client's own bytes follow it. The
// runner on the far side is what enforces the list (F9).
func TestRelayWritesTargetLine(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "egress.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listening on the runner's socket: %v", err)
	}
	defer ln.Close()

	first := make(chan string, 1)
	rest := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		first <- line
		data, _ := io.ReadAll(r)
		rest <- string(data)
	}()

	client, server := net.Pipe()
	go func() { _ = relayConn(client, sock, "nexus.example.com:8443") }()
	if _, err := io.WriteString(server, "GET / HTTP/1.0\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	server.Close()

	select {
	case got := <-first:
		if got != "nexus.example.com:8443\n" {
			t.Errorf("the socket's first line is %q, want the target line %q", got, "nexus.example.com:8443\n")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the relay wrote no target line to the socket")
	}
	select {
	case got := <-rest:
		if got != "GET / HTTP/1.0\r\n\r\n" {
			t.Errorf("the bytes after the target line are %q, want the client's own", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the relay did not copy the client's bytes to the socket")
	}
}
