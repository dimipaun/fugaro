package runner

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/dimipaun/fugaro/internal/backend"
	jobfence "github.com/dimipaun/fugaro/internal/fence"
)

const provisionSocketName = "provision.sock"

var errProvisionToken = errors.New("provision proxy: no step's token")

// provisionProxy is the forward proxy a local run's mise and cache warm reach
// the internet through from a network namespace of their own: any host, but
// never an address the egress listener would refuse (F21). It serves only
// a connection that opens with the running step's token, which only that step's
// fence is told: an agent is live during a lazy warm, and its socket must not
// take it past the egress list.
type provisionProxy struct {
	*egress
	socket string
	token  atomic.Pointer[string]
	// conns are the step's open connections, both sides of a tunnel, closed
	// with it: the token is checked once, when a connection opens.
	conns sync.Map
}

func (r *run) dockerLocal() bool { return backend.DockerLocalCodec().On(r.jobEnv) }

// localProvisionFence has a network of its own. With no proxy started it has no
// way out at all.
func (r *run) localProvisionFence() []string {
	var o jobfence.Options
	if p := r.provNet; p != nil {
		if t := p.token.Load(); t != nil {
			o.ProxySocket, o.ProxyToken = p.socket, *t
		}
	}
	return jobfence.Argv(o)
}

// startProvisionProxy starts the proxy on an isolated local run, and nothing
// otherwise. A run it fails on must stop.
func (r *run) startProvisionProxy(ctx context.Context) error {
	if !r.isolated() || !r.dockerLocal() {
		return nil
	}
	socket := filepath.Join(r.d.StateDir, provisionSocketName)
	e, err := newEgress(ctx, socket, nil)
	if err != nil {
		return err
	}
	if err := e.refuseLocal(ctx); err != nil {
		_ = e.Close()
		return err
	}
	e.setLog(r.d.Log)
	r.provNet = &provisionProxy{egress: e, socket: socket}
	r.provNet.serve()
	return nil
}

// openProvisionNet lets the proxy serve a step's fence, built after this call,
// until the returned func is called.
func (r *run) openProvisionNet() func() {
	p := r.provNet
	if p == nil {
		return func() {}
	}
	t := rand.Text()
	p.token.Store(&t)
	return func() {
		p.token.Store(nil)
		p.conns.Range(func(c, _ any) bool {
			_ = c.(net.Conn).Close()
			p.conns.Delete(c)
			return true
		})
	}
}

// Accept hands the server connections that check their token line on first read.
func (p *provisionProxy) Accept() (net.Conn, error) {
	c, err := p.ln.Accept()
	if err != nil {
		return nil, err
	}
	return &tokenConn{Conn: c, p: p}, nil
}

func (p *provisionProxy) Addr() net.Addr { return p.ln.Addr() }

type tokenConn struct {
	net.Conn
	p  *provisionProxy
	ok bool
}

func (c *tokenConn) Read(b []byte) (int, error) {
	if !c.ok {
		line, err := c.p.readTarget(c.Conn)
		// Listed before the token is read, so a step ending now closes it.
		c.p.conns.Store(c, nil)
		t := c.p.token.Load()
		if err != nil || t == nil || line != *t {
			// Closed here, so the server answers nothing.
			_ = c.Close()
			return 0, errProvisionToken
		}
		c.ok = true
	}
	return c.Conn.Read(b)
}

func (c *tokenConn) Close() error {
	c.p.conns.Delete(c)
	return c.Conn.Close()
}

// CloseWrite passes the upstream's end of stream on to the client.
func (c *tokenConn) CloseWrite() error {
	egressCloseWrite(c.Conn)
	return nil
}

func (p *provisionProxy) serve() {
	forward := &httputil.ReverseProxy{
		// A forward proxy sends the request where it was addressed.
		Rewrite: func(*httputil.ProxyRequest) {},
		// The dial already logged a refusal; nothing else is worth a line.
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(http.StatusBadGateway) },
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(address)
				if err != nil {
					return nil, err
				}
				conn, err := p.dialChecked(ctx, host, port)
				if err != nil {
					p.refuse(address, err.Error())
				}
				return conn, err
			},
		},
	}
	srv := &http.Server{
		ReadHeaderTimeout: egressFirstLineTimeout,
		BaseContext:       func(net.Listener) context.Context { return p.baseCtx },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			switch {
			case req.Method == http.MethodConnect:
				p.tunnel(w, req)
			case req.URL.Scheme == "http" && req.URL.Host != "":
				forward.ServeHTTP(w, req)
			default:
				http.Error(w, "not a proxy request", http.StatusBadRequest)
			}
		}),
	}
	go func() { _ = srv.Serve(p) }()
	go func() {
		<-p.baseCtx.Done()
		_ = p.Close()
	}()
}

func (p *provisionProxy) tunnel(w http.ResponseWriter, req *http.Request) {
	host, port, err := egressParseTarget(req.Host)
	if err != nil {
		http.Error(w, "bad target", http.StatusBadRequest)
		return
	}
	up, err := p.dialChecked(req.Context(), host, port)
	if err != nil {
		p.refuse(req.Host, err.Error())
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	defer up.Close()
	p.conns.Store(up, nil)
	defer p.conns.Delete(up)
	// The step may have ended while dialling, after its connections were closed.
	if p.token.Load() == nil {
		return
	}
	conn, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n")); err != nil {
		return
	}
	// Bytes the client sent behind the request are already in the reader.
	if n := buf.Reader.Buffered(); n > 0 {
		b, _ := buf.Reader.Peek(n)
		if _, err := up.Write(b); err != nil {
			return
		}
	}
	egressRelay(conn, up)
}
