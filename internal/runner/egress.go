package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/safetext"
)

// The egress socket: a fenced process reaches the entry's allowed hosts
// through it alone (fence-egress R2, F9). E6 names it under the run's state
// directory; E5's relay writes its line and copies the rest.
const (
	egressSocketName = "egress.sock"

	// A connection opens with one line, the requested "host:port", newline
	// terminated, at most 300 bytes, read within 5 seconds.
	egressMaxFirstLine     = 300
	egressFirstLineTimeout = 5 * time.Second

	// At most 64 connections are served at once.
	egressMaxConns = 64

	// The checked address is dialled with this connect timeout.
	egressDialTimeout = 10 * time.Second

	// The first 20 refusals get a line each; after that only a count is
	// logged, once, when the listener closes.
	egressRefusalLogLimit = 20
	egressHostRunes       = 80
)

// errEgressTarget marks a first line that is not a usable "host:port".
var errEgressTarget = errors.New("egress: bad target line")

// egressTargetLine is the one line a client writes before the tunnel: the
// requested "host:port", newline terminated (E5's relay writes it).
func egressTargetLine(host, port string) string { return net.JoinHostPort(host, port) + "\n" }

// egress is the listener a run's fenced processes reach the entry's allowed
// hosts through. It judges every connection by the list and by the address
// the host resolves to; nothing else on the far side of the socket can widen
// what a fenced process reaches (F9).
type egress struct {
	ln    net.Listener
	allow map[string]struct{}

	// resolve and dial are the seams the test replaces; the address dialled
	// is the one resolved and checked, never the host again (R2).
	resolve func(ctx context.Context, host string) ([]net.IP, error)
	dial    func(ctx context.Context, network, address string) (net.Conn, error)

	// localHost is what host.docker.internal resolves to on a docker-local
	// run; non-nil also refuses the private ranges (F21).
	localHost []net.IP

	baseCtx     context.Context
	readTimeout time.Duration
	sem         chan struct{}

	mu            sync.Mutex
	log           *slog.Logger
	refusals      int
	suppressed    int
	listedRefused bool
	closed        bool
}

// startEgress listens on the socket and serves until Close or ctx ends. only
// an isolated run with a non-empty allow-list starts one (E6); a listed host
// that resolves into a refused range is refused and reported by
// refusedListedAddress (H1, D4065).
func startEgress(ctx context.Context, socket string, allow []string, dockerLocal bool) (*egress, error) {
	e, err := newEgress(ctx, socket, allow)
	if err != nil {
		return nil, err
	}
	if dockerLocal {
		if err := e.refuseLocal(ctx); err != nil {
			_ = e.Close()
			return nil, err
		}
	}
	e.serve()
	return e, nil
}

// newEgress binds the socket and builds the listener without serving, so a
// caller can set the seams before the first connection arrives.
func newEgress(ctx context.Context, socket string, allow []string) (*egress, error) {
	// A file an earlier run left at this path would make Listen fail rather
	// than bind: the path is this run's own.
	if err := os.Remove(socket); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("runner: egress socket: %w", err)
	}
	ln, err := net.Listen("unix", socket)
	if err != nil {
		return nil, fmt.Errorf("runner: egress listen: %w", err)
	}
	// Owner-only, as the run's own processes are the only ones meant to
	// reach it.
	if err := os.Chmod(socket, 0o600); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("runner: egress socket: %w", err)
	}
	return &egress{
		ln:          ln,
		allow:       egressAllowSet(allow),
		resolve:     egressResolve,
		dial:        egressDial,
		baseCtx:     ctx,
		readTimeout: egressFirstLineTimeout,
		sem:         make(chan struct{}, egressMaxConns),
		log:         slog.New(slog.DiscardHandler),
	}, nil
}

// egressAllowSet normalises the entry's list: a host with no port is the
// default 443, and names are lower-case (R1).
func egressAllowSet(allow []string) map[string]struct{} {
	m := make(map[string]struct{}, len(allow))
	for _, a := range allow {
		host, port, err := net.SplitHostPort(a)
		if err != nil {
			host, port = a, "443"
		}
		m[net.JoinHostPort(strings.ToLower(host), port)] = struct{}{}
	}
	return m
}

func (e *egress) serve() {
	go func() {
		for {
			conn, err := e.ln.Accept()
			if err != nil {
				return
			}
			select {
			case e.sem <- struct{}{}:
				go func() {
					defer func() { <-e.sem }()
					e.handle(conn)
				}()
			default:
				// The cap is reached: the connection is dropped, not held.
				_ = conn.Close()
			}
		}
	}()
	go func() {
		<-e.baseCtx.Done()
		_ = e.Close()
	}()
}

// handle serves one connection: read the target, judge it, and relay.
func (e *egress) handle(conn net.Conn) {
	defer conn.Close()
	line, err := e.readTarget(conn)
	if err != nil {
		e.refuse(line, "unreadable target")
		return
	}
	host, port, err := egressParseTarget(line)
	if err != nil {
		e.refuse(line, "unreadable target")
		return
	}
	if _, ok := e.allow[net.JoinHostPort(strings.ToLower(host), port)]; !ok {
		e.refuse(line, "not in the egress list")
		return
	}
	up, err := e.dialChecked(e.baseCtx, host, port)
	if err != nil {
		e.refuse(line, err.Error())
		return
	}
	defer up.Close()
	egressRelay(conn, up)
}

// dialChecked resolves host and dials it, unless any address it has is one
// this run refuses. The error is the refusal's reason.
func (e *egress) dialChecked(ctx context.Context, host, port string) (net.Conn, error) {
	ips, err := e.resolve(ctx, strings.ToLower(host))
	if err != nil || len(ips) == 0 {
		return nil, errors.New("cannot resolve")
	}
	for _, ip := range ips {
		if egressAddressRefused(ip) || e.localRefused(ip) {
			e.markListedRefused()
			return nil, errors.New("resolves to a blocked address")
		}
	}
	// The address checked is the address dialled: the host is never resolved
	// again, and every address tried here was checked (R2).
	for _, ip := range ips {
		if up, err := e.dial(ctx, "tcp", net.JoinHostPort(ip.String(), port)); err == nil {
			return up, nil
		}
	}
	return nil, errors.New("unreachable")
}

// readTarget reads the connection's first line: "host:port", at most
// egressMaxFirstLine bytes, within e.readTimeout. It returns what it read
// (which the refusal line logs, passed through safetext) and reads byte by
// byte so nothing after the newline is consumed from the stream the relay
// copies.
func (e *egress) readTarget(conn net.Conn) (string, error) {
	if err := conn.SetReadDeadline(time.Now().Add(e.readTimeout)); err != nil {
		return "", err
	}
	line := make([]byte, 0, 64)
	var b [1]byte
	for {
		n, err := conn.Read(b[:])
		if err != nil {
			return string(line), err
		}
		if n == 0 {
			continue
		}
		if b[0] == '\n' {
			break
		}
		if len(line) >= egressMaxFirstLine {
			return string(line), errEgressTarget
		}
		line = append(line, b[0])
	}
	_ = conn.SetReadDeadline(time.Time{})
	return string(line), nil
}

// egressParseTarget turns the first line into the host and port the list and
// the resolver are judged by.
func egressParseTarget(line string) (host, port string, err error) {
	host, port, err = net.SplitHostPort(strings.TrimRight(line, "\r"))
	if err != nil || host == "" {
		return "", "", errEgressTarget
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return "", "", errEgressTarget
	}
	return host, port, nil
}

func (e *egress) refuse(asked, reason string) {
	e.mu.Lock()
	if e.refusals >= egressRefusalLogLimit {
		e.suppressed++
		e.mu.Unlock()
		return
	}
	e.refusals++
	log := e.log
	e.mu.Unlock()
	safe := safetext.Clip(safetext.OneLine(asked), egressHostRunes)
	log.Warn("egress: refused " + safe + ": " + reason)
}

func (e *egress) markListedRefused() {
	e.mu.Lock()
	e.listedRefused = true
	e.mu.Unlock()
}

// refusedListedAddress reports whether a host on the list was refused because
// an address it resolved to is blocked (R6's fourth hint, D4065).
func (e *egress) refusedListedAddress() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.listedRefused
}

// setLog points the listener at the run's logger. The caller sets it before
// the first fenced command; every read is under the lock.
func (e *egress) setLog(log *slog.Logger) {
	e.mu.Lock()
	e.log = log
	e.mu.Unlock()
}

// Close stops the listener and logs the count of refusals past the first 20,
// once, if any (R2).
func (e *egress) Close() error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	n := e.suppressed
	log := e.log
	e.mu.Unlock()
	err := e.ln.Close()
	if n > 0 {
		log.Warn(fmt.Sprintf("egress: %d more connections refused", n))
	}
	return err
}

// egressRelay copies bytes both ways until both directions end.
func egressRelay(client, upstream net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(upstream, client)
		egressCloseWrite(upstream)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(client, upstream)
		egressCloseWrite(client)
	}()
	wg.Wait()
}

// egressCloseWrite signals end of stream to the peer where the connection
// supports it, so a relayed protocol that half-closes is not cut short.
func egressCloseWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

// egressResolve is the default resolver: every address the host has.
func egressResolve(ctx context.Context, host string) ([]net.IP, error) {
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		ips = append(ips, a.IP)
	}
	return ips, nil
}

// egressDial is the default dialer: the checked address, 10 seconds to connect.
func egressDial(ctx context.Context, network, address string) (net.Conn, error) {
	d := &net.Dialer{Timeout: egressDialTimeout}
	return d.DialContext(ctx, network, address)
}

// egressHostName is the name Docker Desktop gives the machine a container
// runs on.
const egressHostName = "host.docker.internal"

// egressHostResolve is the test's seam for looking that name up.
var egressHostResolve = egressResolve

// refuseLocal makes e also refuse the LAN and the launching machine, which a
// docker-local run can reach and a cloud run has nothing on (F21). It fails
// where the host's address cannot be learned: that address need not be in a
// private range.
func (e *egress) refuseLocal(ctx context.Context) error {
	ips, err := egressHostResolve(ctx, egressHostName)
	if err == nil && len(ips) == 0 {
		err = errors.New("no address")
	}
	if err != nil {
		return fmt.Errorf("runner: egress: cannot resolve %s, so the host cannot be refused (local runs need Docker Desktop): %w", egressHostName, err)
	}
	e.localHost = ips
	return nil
}

// localRefused reports whether ip is one only a docker-local run refuses.
func (e *egress) localRefused(ip net.IP) bool {
	if e.localHost == nil {
		return false
	}
	return slices.ContainsFunc(e.localHost, ip.Equal) ||
		slices.ContainsFunc(egressLocalNets, func(n net.IPNet) bool { return n.Contains(ip) })
}

// egressLocalNets are the private ranges: RFC 1918, carrier-grade NAT and
// IPv6 unique local.
// shortcut: a LAN host with a public IPv6 address is not covered; refuse the
// host's on-link prefixes if the launcher ever passes them in.
var egressLocalNets = parseNets("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "fc00::/7")

// egressRefusedNets are the ranges a listed host may never resolve into
// (R2, F10): loopback, link-local (IPv4 and IPv6), the whole 0.0.0.0/8,
// multicast, and NAT64.
var egressRefusedNets = parseNets(
	"127.0.0.0/8",
	"::1/128",
	"169.254.0.0/16",
	"fe80::/10",
	"0.0.0.0/8",
	"::/128",
	"224.0.0.0/4",
	"ff00::/8",
	"64:ff9b::/96",
)

func parseNets(cidrs ...string) []net.IPNet {
	nets := make([]net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			panic("runner: bad egress refused range " + c)
		}
		nets = append(nets, *n)
	}
	return nets
}

// egressGCPMetadata6 is GCP's IPv6 metadata address, refused by name (R2).
var egressGCPMetadata6 = net.ParseIP("fd20:ce::254")

// egressAddressRefused reports whether an address is one a listed host may
// not resolve into, whatever the list says.
func egressAddressRefused(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.Equal(egressGCPMetadata6) {
		return true
	}
	for i := range egressRefusedNets {
		if egressRefusedNets[i].Contains(ip) {
			return true
		}
	}
	return false
}
