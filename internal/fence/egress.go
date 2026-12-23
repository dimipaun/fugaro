package fence

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
)

// egressHost is one distinct host of an egress list and the loopback address
// the fence gives it: a fenced process resolves the host to addr and reaches
// the relay the fence listens on there.
type egressHost struct {
	host  string
	addr  string
	ports []string
}

// defaultEgressPort is the port a target that names none is reached on (R1), so
// `nexus.example.com` and `nexus.example.com:443` are the same host.
const defaultEgressPort = "443"

// planEgress turns an egress list into the hosts the fence maps and listens
// for: each distinct host, in first-appearance order, gets 127.1.0.N (N from 1)
// and the set of ports it was declared with. The runner validated the list
// where the owner wrote it; the fence only relays (F9), so it maps what it is
// given rather than judging it.
func planEgress(list []string) []egressHost {
	var hosts []egressHost
	index := map[string]int{}
	for _, target := range list {
		host, port := splitEgressTarget(target)
		if host == "" {
			continue
		}
		i, ok := index[host]
		if !ok {
			hosts = append(hosts, egressHost{
				host: host,
				addr: fmt.Sprintf("127.1.0.%d", len(hosts)+1),
			})
			i = len(hosts) - 1
			index[host] = i
		}
		if !slices.Contains(hosts[i].ports, port) {
			hosts[i].ports = append(hosts[i].ports, port)
		}
	}
	return hosts
}

// splitEgressTarget splits `host` or `host:port`; a target with no port gets
// the default. IPv6 is out of scope (R1 refuses IP literals), so the first
// colon separates the two.
func splitEgressTarget(target string) (host, port string) {
	host, port = target, defaultEgressPort
	if i := strings.IndexByte(target, ':'); i >= 0 {
		host, port = target[:i], target[i+1:]
		if port == "" {
			port = defaultEgressPort
		}
	}
	return host, port
}

// egressHostsFile returns /etc/hosts' contents with a line per distinct host
// appended, so the child's resolver finds each allowed host on the fence's own
// loopback (R3).
func egressHostsFile(data []byte, hosts []egressHost) []byte {
	if len(hosts) == 0 {
		return data
	}
	var b bytes.Buffer
	b.Write(data)
	if n := b.Len(); n > 0 && b.Bytes()[n-1] != '\n' {
		b.WriteByte('\n')
	}
	for _, h := range hosts {
		fmt.Fprintf(&b, "%s %s\n", h.addr, h.host)
	}
	return b.Bytes()
}

// relayConn sends one accepted connection to the runner's egress socket: the
// socket's first line is the target, `host:port`, exactly as the runner's
// listener reads it (E4, R3), and the bytes then flow both ways. Each direction
// is half-closed when its source ends, so a client that shuts its write side
// after its request still reads the answer. The runner enforces the list on the
// far side; the entry only relays (F9).
func relayConn(conn net.Conn, socket, target string) error {
	up, err := net.Dial("unix", socket)
	if err != nil {
		conn.Close()
		return fmt.Errorf("fence: egress: %w", err)
	}
	if _, err := io.WriteString(up, target+"\n"); err != nil {
		up.Close()
		conn.Close()
		return fmt.Errorf("fence: egress: %w", err)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); copyThenCloseWrite(up, conn) }()
	go func() { defer wg.Done(); copyThenCloseWrite(conn, up) }()
	wg.Wait()
	up.Close()
	conn.Close()
	return nil
}

// startProxy listens on this namespace's loopback, relays every connection to
// the runner's proxy socket behind the token line, and points the child's proxy variables at it.
func startProxy(socket, token string) error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("fence: proxy: %w", err)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _ = relayConn(conn, socket, token) }()
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	url := "http://" + addr.String()
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		os.Setenv(k, url)
	}
	for _, k := range []string{"NO_PROXY", "no_proxy"} {
		os.Setenv(k, "localhost,127.0.0.1,::1")
	}
	// The JVM (Maven, Gradle) and Node read none of the above. The relay adds
	// the token, so neither needs credentials. The JVM's own default already
	// bypasses loopback.
	java := os.Getenv("JAVA_TOOL_OPTIONS")
	for _, scheme := range []string{"http", "https"} {
		java += fmt.Sprintf(" -D%s.proxyHost=%s -D%s.proxyPort=%d", scheme, addr.IP, scheme, addr.Port)
	}
	// Maven 3.9's own HTTP client ignores even those without this.
	java += " -Daether.connector.http.useSystemProperties=true"
	os.Setenv("JAVA_TOOL_OPTIONS", strings.TrimSpace(java))
	os.Setenv("NODE_USE_ENV_PROXY", "1")
	return nil
}

// copyThenCloseWrite copies src to dst and then half-closes dst's write side, so
// the far end sees end-of-stream while this side can still read — a full close
// here would cut the answer off from a client that shut its own write side. A
// connection whose type carries no half-close is closed instead.
func copyThenCloseWrite(dst, src net.Conn) {
	_, _ = io.Copy(dst, src)
	if cw, ok := dst.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
		return
	}
	_ = dst.Close()
}
