// Package localrelay is the person's door to the credentials service for runs
// on their own machine (D4533, D4536): a container holds only its ticket and run
// token, and this loopback process adds the person's Google ID token, which
// Cloud Run's IAM front door asks for, on the routes a local record may use.
package localrelay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/googlecred"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const (
	// ContainerLabel marks the containers of local runs.
	ContainerLabel = "fugaro.run"

	// maxBody is Cloud Run's own HTTP/1 request limit.
	maxBody = 32 << 20
)

// Token answers the person's Google ID token for the service.
type Token func(context.Context) (string, error)

// Handler forwards a local run's calls to service and nowhere else, with the
// person's token at the door. alternate is the second token presented when the
// first one's identity is refused.
func Handler(service *url.URL, token, alternate Token) http.Handler {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableCompression = true
	quiet := log.New(io.Discard, "", 0)
	proxy := &httputil.ReverseProxy{
		Rewrite: func(p *httputil.ProxyRequest) {
			// The path stays as the caller wrote it: it is the one judged.
			p.Out.URL.Scheme, p.Out.URL.Host = service.Scheme, service.Host
			p.Out.Host = ""
			p.Out.Trailer = nil
			p.Out.Header.Del("X-Serverless-Authorization")
		},
		Transport:     door{transport, token, alternate},
		FlushInterval: -1,
		ErrorLog:      quiet,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			msg := "the relay could not reach the credentials service"
			if errors.Is(err, errMint) || errors.Is(err, errSession) {
				msg = err.Error()
			}
			http.Error(w, msg, http.StatusBadGateway)
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !localHost(r.Host) || len(r.Header.Values("Origin")) > 0 {
			http.Error(w, "the relay serves local runs only", http.StatusForbidden)
			return
		}
		// The mode is the service's to enforce, so the widest one is asked.
		if !credsvc.LocalRunRoute(r.URL.Path, projectpolicy.LocalRunsAll) {
			http.NotFound(w, r)
			return
		}
		for _, h := range credsvc.LocalRunRefusedHeaders() {
			if len(r.Header.Values(h)) > 0 {
				http.Error(w, "a local run does not send "+h, http.StatusForbidden)
				return
			}
		}
		if r.URL.Path != identitywire.ClaimPath && r.Header.Get(credsvc.HeaderRunIdentity) == "" {
			http.Error(w, "a local run sends its "+credsvc.HeaderRunIdentity, http.StatusForbidden)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
		if err != nil {
			http.Error(w, "the request body could not be read", http.StatusRequestEntityTooLarge)
			return
		}
		// The proxy drops whatever Connection names, which must not be the
		// header just checked.
		r.Header.Del("Connection")
		r.Header.Del("Upgrade")
		r.ContentLength, r.TransferEncoding = int64(len(body)), nil
		r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
		r.Body, _ = r.GetBody()
		proxy.ServeHTTP(w, r)
	})
}

func localHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = strings.Trim(hostport, "[]")
	}
	if host == "localhost" || host == "host.docker.internal" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

var (
	errMint    = errors.New("the relay could not mint your Google ID token: run gcloud auth application-default login")
	errSession = errors.New("the relay could not use your sign-in: run fugaro login")
)

// unminted is what a person does about a token the relay could not get for req.
func unminted(req *http.Request) error {
	if googlecred.For(req.URL.String()) != nil {
		return errSession
	}
	return errMint
}

// door adds the person's token. A RoundTripper follows no redirect.
type door struct {
	base             http.RoundTripper
	token, alternate Token
}

func (d door) RoundTrip(req *http.Request) (*http.Response, error) {
	tok, err := d.token(req.Context())
	if err != nil {
		return nil, unminted(req)
	}
	if err := googlecred.Authorize(req, tok); err != nil {
		return nil, unminted(req)
	}
	resp, err := d.base.RoundTrip(req)
	if err != nil || (resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != credsvc.StatusUnverified) || runEnded(resp) {
		return resp, err
	}
	// The CLI's own rule for a person's call (personMintDo): a service or a
	// front door that refuses the ADC token may admit gcloud's.
	alt, err := d.alternate(req.Context())
	if err != nil {
		return resp, nil
	}
	again := req.Clone(req.Context())
	if req.Body != nil && req.GetBody != nil {
		if again.Body, err = req.GetBody(); err != nil {
			return resp, nil
		}
	}
	resp.Body.Close()
	if err := googlecred.Authorize(again, alt); err != nil {
		return nil, unminted(req)
	}
	return d.base.RoundTrip(again)
}

// runEnded reports the refusal no other token changes, leaving the body whole.
func runEnded(resp *http.Response) bool {
	head, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), resp.Body), resp.Body}
	if err != nil {
		return false
	}
	e, err := credsvc.ReadWireError(resp.StatusCode, head)
	return err == nil && e.Error == credsvc.ErrorRunEnded
}

// Key names the one relay of a service URL and a person.
func Key(serviceURL, person string) string {
	sum := sha256.Sum256([]byte(serviceURL + "\n" + person))
	return hex.EncodeToString(sum[:8])
}

func path(dir, key string) string { return filepath.Join(dir, "relay-"+key+".addr") }

// Options is one relay: where it records its address, what it forwards to and
// when it gives up.
type Options struct {
	Dir, Key         string
	Service          *url.URL
	Token, Alternate Token
	// Running reports whether a Fugaro container runs; nil asks Docker.
	Running    func(context.Context) bool
	Idle, Poll time.Duration // zero: 10 minutes, 30 seconds
}

// Serve runs the relay until ctx ends or no container has run for Idle. It
// returns at once, with no error, where another process already serves Key.
func Serve(ctx context.Context, o Options) error {
	if o.Running == nil {
		o.Running = dockerRunning
	}
	if o.Idle == 0 {
		o.Idle = 10 * time.Minute
	}
	if o.Poll == 0 {
		o.Poll = 30 * time.Second
	}
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path(o.Dir, o.Key), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	// The lock is held for the process's life and the kernel drops it on death,
	// so a recorded address is never trusted after its relay is gone.
	defer f.Close()
	if !lock(f) {
		return nil
	}
	if err := f.Truncate(0); err != nil {
		return err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: Handler(o.Service, o.Token, o.Alternate), ReadHeaderTimeout: 10 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	defer srv.Close()
	served := make(chan error, 1)
	go func() { served <- srv.Serve(l) }()
	if _, err := f.WriteAt([]byte(l.Addr().String()), 0); err != nil {
		return err
	}
	tick := time.NewTicker(o.Poll)
	defer tick.Stop()
	for last := time.Now(); ; {
		select {
		case <-ctx.Done():
			return nil
		case err := <-served:
			return err
		case <-tick.C:
			if o.Running(ctx) {
				last = time.Now()
				continue
			}
			// Ensure touches the file when it hands this relay out.
			if info, err := f.Stat(); err == nil && info.ModTime().After(last) {
				last = info.ModTime()
			}
			if time.Since(last) >= o.Idle {
				return f.Truncate(0)
			}
		}
	}
}

// dockerRunning counts a Docker that does not answer as running nothing: a
// daemon that stays gone for the whole idle time runs no container.
// shortcut: an image pull longer than the idle time, before the first container
// starts, ends the relay; the launcher calls Ensure again after it, if it bites.
func dockerRunning(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "ps", "-q", "--filter", "label="+ContainerLabel).Output()
	return err == nil && len(bytes.TrimSpace(out)) > 0
}

// Ensure returns the address of the relay serving key, starting argv detached
// where none answers. argv must call Serve with the same dir and key.
func Ensure(ctx context.Context, dir, key string, argv []string) (string, error) {
	// Touched before it is read, so the relay answered here stays a whole idle
	// time more. It fails only where there is no file, so no relay either.
	now := time.Now()
	_ = os.Chtimes(path(dir, key), now, now)
	if addr := alive(path(dir, key)); addr != "" {
		return addr, nil
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	Detach(cmd)
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("the local relay could not be started: %w", err)
	}
	go func() { _ = cmd.Wait() }()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		if addr := alive(path(dir, key)); addr != "" {
			return addr, nil
		}
		select {
		case <-ctx.Done():
			return "", errors.New("the local relay did not start: run `fugaro local relay` to see why")
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// alive is the address a live relay recorded in file, or "".
func alive(file string) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	if !held(f) {
		return ""
	}
	addr, err := io.ReadAll(io.LimitReader(f, 64))
	if err != nil {
		return ""
	}
	return string(addr)
}
