package gateway

// The runner's loopback forwarder (B1.6, D495, G5, G11): the second listener
// this package serves, beside the budget gateway, and the half of the Bitbucket
// proxy that runs inside the job. A proxied repository's run holds no Bitbucket
// token at all (G1, the flip B1.13 part two makes real): git and the runner's
// Bitbucket client are pointed at this listener, and the credentials service's
// own route (internal/credsvc's Bitbucket proxy, B1.5) classifies the call,
// decides whether the run may make it, and forwards it with the token the
// bundle holds.
//
// Five things are the whole of its design.
//
//   - It holds no credential, and that is structural rather than a rule: there
//     is no field of GitForwardOptions a Bitbucket token could travel in, and
//     the three values a forward writes are the job's Google ID token, the
//     run's own identity and the job's name (G5). The caller's Authorization,
//     X-Serverless-Authorization and Proxy-Authorization are dropped whatever
//     they hold, and so is every X-Fugaro- header, by prefix: a caller that
//     sent the run identity itself, or a job name of its own, cannot have it
//     arrive as this job's answer — the forwarder writes those three over
//     whatever arrived.
//   - It mints the job's ID token per request and reads the run's identity per
//     request (G11, D495). That is the whole reason a forwarder exists rather
//     than the run identity written into git's configuration (the rejected
//     alternative, U1): the run's identity token is exchanged and refreshed
//     while the run is alive, a git command outlives one, and nothing here is
//     ever handed to git to keep.
//   - It reaches ONE credentials service, and which one is the run's own
//     route's answer (WS18, D2979): the project's own service, which is every
//     run with no record and every run whose record serves the Bitbucket kind
//     from its project, or the workspace's, whose address the record carries
//     (Workspace). The two are one call with two targets and not two paths:
//     the identity written on a forward is the identity of the service it goes
//     to, so a forward to the workspace's carries no slip and no declaration
//     (R18) — the identity a forwarder holds is built from the three values a
//     forward writes and from nothing else, so the workspace's own slip, which
//     the run holds for the model path (WC8), is structurally absent here.
//   - It decides nothing. The method, the escaped path and the query travel as
//     the caller spelled them, and the path is the ESCAPED one on purpose: the
//     service's classification is the only reading of a path in this design,
//     and it refuses a spelling whose meaning depends on who decodes it — a
//     reading this listener cannot do for it, because it would have to agree
//     with it byte for byte about every escape (G13). What it does check is
//     that the path is its own route's — the prefix, and then no segment that
//     walks out of it, in any spelling (traversalSegment) — because a listener
//     that relayed any path would present this job's identity to the
//     credentials service's every route, and a hop that normalized
//     "/v1/bitbucket/proxy/../v1/mint" or the "%2f"-spelled form of it before
//     routing it would be presenting it to another one.
//   - Both directions stream. The body is handed to the service as it arrives
//     and the answer as it is answered; nothing is read to measure or buffer
//     it. A proxied repository pushes its pack through here (Check 190's 33
//     MiB push is what the h2c listener, the service's streaming and this
//     listening exist for).
//   - It waits for a service it could not reach, by its own retry (send, WS18,
//     D2983): the git paths have no stage in flight to end and resume as the
//     model path's wait does, so a forward whose connection to the service
//     could not be made at all is made again, for the same bound
//     (serviceUnreachableBound) from the first such forward. Nothing that
//     reached the service is ever sent twice.
//   - It writes no audit line and no line per request: one audit line per
//     proxied request is the service's (G7), and this listener knows nothing
//     the line would want. What it logs is a forward it could not make, as a
//     class and the transport's own cause (forwardCause) — never the path, the
//     headers or a token — and one line when it starts waiting for the service.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// GitProxyPrefix is this package's copy of the credentials service's Bitbucket
// proxy route (credsvc.BitbucketProxyPrefix, B1.5). It cannot be imported: the
// service imports this package and the dependency cannot run the other way, so
// the string is spelled here a second time on purpose and the contract test
// (TestGitForwardMirrorsCredsvc) is what holds the two spellings together. It
// is also the whole of the forwarder's URL path, which is what a runner hands
// git as url.<URL>.insteadOf, so a rewritten fetch arrives with the route's
// prefix already on it and the service reads the path it would have read from
// the wire.
const GitProxyPrefix = "/v1/bitbucket/proxy/"

// The classes a forward that did not reach the service is reported with: the
// caller is answered the class, and the run's log line carries it beside the
// cause, which is never a token and never the caller's own text.
const (
	reasonNoRunIdentity = "no_run_identity"
	reasonNoJobIdentity = "no_job_identity"
	reasonTarget        = "target"
	reasonUnreachable   = "unreachable"
)

// GitForwardOptions configure the forwarder.
type GitForwardOptions struct {
	// Service is the credentials service's own URL: a scheme and a host, https
	// or http on a loopback address (checkBaseURL, the rule the model path's
	// service upstream is held to). It has no default — it is the
	// installation's own service.
	Service string
	// Identity is how every forward identifies itself to Service. It is
	// the same type the model path's service upstream presents, and the same
	// rules hold it (validate): the service verifies both identities on every
	// call, and one reading of what an identity is keeps the two paths from
	// drifting apart.
	Identity Service
	// Workspace, when the run's credential route serves the Bitbucket kind
	// from a workspace's credentials service, is that service: the forwards
	// this listener makes go to the address the run's record carries instead
	// of to Service, which is the one the job's environment names (WS18,
	// D2979, R3).
	//
	// It is WS11's second upstream, and what a call to it carries is what that
	// upstream carries: the job's Google identity minted for its address, the
	// run's own token and the job's name, and no slip and no declaration —
	// those three values are the whole of what StartGitForward builds an
	// identity from, so the workspace's own slip (R18, and WC8's for the model
	// path) has no way into a forwarder. A forwarder built with one holds the
	// two services as the run was handed them, and the route's answer is the
	// one it uses: a run whose forge credential is served from the workspace
	// never sends that traffic to the project's service.
	Workspace *Workspace
	// Log is where a forward that could not be made is reported. nil discards.
	Log *slog.Logger
}

// validate refuses a forwarder that could not present an identity or could not
// reach a service: there is nothing to fall back to (G5, D143), so this is
// refused at the start rather than once per git command.
//
// A forwarder handed a workspace upstream is held to that upstream's own
// rules, which are this function's for it (Workspace.validate): the service it
// reaches is that one, so the address the record carries is the one that has
// to be a service's, and the identity it presents is the workspace's own.
func (o GitForwardOptions) validate() error {
	if o.Workspace != nil {
		return o.Workspace.validate()
	}
	if o.Service == "" {
		return errors.New("gateway: the git forwarder has no service URL")
	}
	if err := checkBaseURL(o.Service); err != nil {
		return err
	}
	if o.Identity.IDToken == nil {
		return errors.New("gateway: the git forwarder has no job identity (the ID token Cloud Run IAM admits)")
	}
	if o.Identity.RunIDToken == nil {
		return errors.New("gateway: the git forwarder has no run identity")
	}
	if !validJobName(o.Identity.Job) {
		return errors.New("gateway: the git forwarder reports no Cloud Run job name")
	}
	return nil
}

// GitForward is a running forwarder.
type GitForward struct {
	o        GitForwardOptions
	log      *slog.Logger
	service  string  // the service's URL, with no trailing slash
	identity Service // how every forward identifies itself to that service
	url      string  // this listener's address with the proxy route's prefix on it
	client   *http.Client
	srv      *http.Server
	ln       net.Listener

	handlers  sync.WaitGroup // every forward being handled
	closeOnce sync.Once
	closeErr  error

	mu               sync.Mutex
	unreachableSince time.Time // when the outage this listener is waiting out began
}

// StartGitForward listens on 127.0.0.1 on a free port and serves until Close.
// The context bounds the start only.
func StartGitForward(ctx context.Context, o GitForwardOptions) (*GitForward, error) {
	if err := o.validate(); err != nil {
		return nil, err
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("gateway: git forward: listen: %w", err)
	}
	f := &GitForward{
		o:        o,
		log:      o.Log,
		service:  strings.TrimSuffix(o.Service, "/"),
		identity: o.Identity,
		url:      "http://" + ln.Addr().String() + GitProxyPrefix,
		client:   upstreamClient(nil),
		ln:       ln,
	}
	if o.Workspace != nil {
		// The route's answer, read the one way this package reads a call to a
		// workspace's service (Workspace.upstream): the record's address, the
		// job's identity minted for it and the run's own token. The identity
		// is built from those three values rather than from the upstream
		// whole, so a forwarder never holds the workspace's slip the run may
		// be carrying for the model path (WC8): what this listener writes is
		// the three, and R18 is structural here rather than a rule (G5).
		up := o.Workspace.upstream()
		f.service = strings.TrimSuffix(up.BaseURL, "/")
		f.identity = Service{
			Job:        up.Service.Job,
			RunIDToken: up.Service.RunIDToken,
			IDToken:    up.Service.IDToken,
			RunEnded:   up.Service.RunEnded,
		}
	}
	if f.log == nil {
		f.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	f.srv = &http.Server{
		Handler:           f,
		ReadHeaderTimeout: 30 * time.Second,
		ErrorLog:          log.New(io.Discard, "", 0), // a client's broken connection isn't the run's news
	}
	go func() { _ = f.srv.Serve(ln) }()
	return f, nil
}

// URL is the address git and the run's Bitbucket client are pointed at:
// "http://127.0.0.1:<port>" with the proxy route's prefix. It ends in a slash
// and the prefix does too, which is what makes the insteadOf rewrite a textual
// prefix replacement and not a path join.
func (f *GitForward) URL() string { return f.url }

// Close stops the listener and waits for the forwards in flight, bounded by
// ctx. A forward still running when ctx ends is cut short: the run it belonged
// to is over, and the service's answer to it is nobody's (G8's rule for the
// proxy the run stops with).
func (f *GitForward) Close(ctx context.Context) error {
	f.closeOnce.Do(func() {
		if err := f.srv.Shutdown(ctx); err != nil {
			_ = f.srv.Close()
			f.closeErr = fmt.Errorf("gateway: git forward: close: %w", err)
		}
		done := make(chan struct{})
		go func() { f.handlers.Wait(); close(done) }()
		select {
		case <-done:
		case <-ctx.Done():
			if f.closeErr == nil {
				f.closeErr = fmt.Errorf("gateway: git forward: close: %w", ctx.Err())
			}
		}
	})
	return f.closeErr
}

// ServeHTTP forwards one request, or refuses it by name.
func (f *GitForward) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.handlers.Add(1)
	defer f.handlers.Done()
	if !gitRoute(r.URL.EscapedPath()) {
		// Not this listener's route: the proxy route, and nothing that walks
		// out of it. A listener that relayed whatever path it was handed would
		// be one more way to present this job's identity to the credentials
		// service's other routes, and the service's routes are gated for the
		// callers that make them.
		http.Error(w, "fugaro: this listener serves "+GitProxyPrefix+" only", http.StatusNotFound)
		return
	}
	up, body, ok := f.upstream(w, r)
	if !ok {
		return
	}
	resp, err := f.send(up, body, r.Context())
	if err != nil {
		f.fail(w, reasonUnreachable, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden && f.identity.RunEnded != nil {
		head, _ := io.ReadAll(io.LimitReader(resp.Body, maxServiceRefusalBytes))
		f.identity.noteRunEnded(resp.StatusCode, head)
		resp.Body = replayBody{io.MultiReader(bytes.NewReader(head), resp.Body), resp.Body}
	}
	copyForwardAnswer(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

// gitRoute reports whether an escaped request path is this listener's route:
// the proxy's prefix, and then no segment that can be read as a step out of it.
//
// The prefix alone does not say it. "/v1/bitbucket/proxy/../v1/mint" is
// prefixed by the route and is a path to the service's mint route, and
// "/v1/bitbucket/proxy/..%2f..%2fv1%2fmint" is the same path spelled so that
// only a hop which decodes before it normalizes reads it as one — the hop this
// check exists for. This listener is the one client that puts a run's identity
// on a call to the service, and either spelling would hand that identity to a
// route gated for someone else. The service's classifier refuses both (a path
// whose meaning depends on who decodes it is not one it classifies), but that
// refusal happens after the identity is on the request, and this check is the
// one that keeps it off.
func gitRoute(p string) bool {
	rest, ok := strings.CutPrefix(p, GitProxyPrefix)
	if !ok {
		return false
	}
	for _, seg := range strings.Split(rest, "/") {
		if traversalSegment(seg) {
			return false
		}
	}
	return true
}

// traversalSegment is a path segment that can be read as a step out of the
// route: one or two dots, or one carrying a separator, once the escapes that
// can spell either are read.
//
// Both readings are refused in every spelling — ".." and "%2e%2e", "..%2f..%2f"
// and "..%5c..%5c" — because which spelling a hop reads is the hop's own
// decision: a check that judged only the plain ones would hand the run's
// identity to a hop that decodes and then normalizes, which is the whole of
// what this is for. Only %2e, %2f and %5c are read (in either case): those are
// the escapes that can hide a step, and every other escape means what the
// service's own classification says it means (G13).
func traversalSegment(seg string) bool {
	if strings.Contains(seg, "%") {
		var b strings.Builder
		b.Grow(len(seg))
		for i := 0; i < len(seg); i++ {
			if seg[i] == '%' && i+2 < len(seg) {
				if c, ok := stepEscape(seg[i+1], seg[i+2]); ok {
					b.WriteByte(c)
					i += 2
					continue
				}
			}
			b.WriteByte(seg[i])
		}
		seg = b.String()
	}
	return seg == "." || seg == ".." || strings.ContainsAny(seg, `/\`)
}

// stepEscape is the byte the three escapes that can hide a step out of the
// route name: a dot, and the two separators. ok is false for every other
// escape, which is left as it was written.
func stepEscape(hi, lo byte) (byte, bool) {
	switch {
	case hi == '2' && (lo == 'e' || lo == 'E'):
		return '.', true
	case hi == '2' && (lo == 'f' || lo == 'F'):
		return '/', true
	case hi == '5' && (lo == 'c' || lo == 'C'):
		return '\\', true
	}
	return 0, false
}

// upstream builds the call to the service for one arriving request, or answers
// the caller and reports false.
//
// The request's own context is the upstream's: a git command that went away
// takes its forward with it, and nothing here outlives the caller that asked.
func (f *GitForward) upstream(w http.ResponseWriter, r *http.Request) (*http.Request, *forwardBody, bool) {
	run := f.identity.RunIDToken()
	if run == "" {
		// An unauthenticated call to the service under the job's own Google
		// identity is not a call this forwarder makes: the run's identity is
		// what the service verifies the run with, and there is no second way
		// to be admitted (D143).
		f.fail(w, reasonNoRunIdentity, nil)
		return nil, nil, false
	}
	id, err := f.identity.IDToken(r.Context())
	if err != nil {
		f.fail(w, reasonNoJobIdentity, err)
		return nil, nil, false
	}
	if id == "" {
		f.fail(w, reasonNoJobIdentity, nil)
		return nil, nil, false
	}
	// A body is sent through a reader of this listener's own, which is what
	// says whether any of it reached the wire (send) and what keeps a failure
	// from closing the caller's body under a forward that is made again. A
	// request with no body is sent with none: that is what makes a fetch a
	// bodyless request and not an empty chunked one.
	var src io.Reader
	var body *forwardBody
	if r.Body != nil && r.Body != http.NoBody {
		body = &forwardBody{r: r.Body}
		src = body
	}
	// The escaped path and the raw query: the service's classification is the
	// one reading of a path (G13), and what it must read is what the caller
	// wrote — an encoded separator reaches it as one and is refused there.
	up, err := http.NewRequestWithContext(r.Context(), r.Method, f.service+r.URL.RequestURI(), src)
	if err != nil {
		f.fail(w, reasonTarget, err)
		return nil, nil, false
	}
	up.Header = forwardRequestHeaders(r.Header)
	up.Header.Set("Authorization", "Bearer "+id)
	up.Header.Set(HeaderRunIdentity, run)
	up.Header.Set(HeaderRunJob, f.identity.Job)
	// Never replayed by net/http: a request rebuilt from its own body would be
	// a second push. send's wait is the one retry this listener makes, and it
	// makes it only where nothing of the request went out.
	up.GetBody = nil
	if body != nil {
		// The caller's own length, which may be unknown: a push streamed in
		// chunked framing stays streamed, and no pack is held here to measure
		// it.
		up.ContentLength = r.ContentLength
	}
	return up, body, true
}

// forwardBody is the caller's body as the service is sent it.
//
// It counts what the transport has read, which is what send waits on: a byte
// read is a byte scheduled for the wire, and a body nothing of which was read
// is a request that never reached the service. And it never closes the
// caller's body: that body is the listener's own server's — http.Server closes
// it when the handler returns — and a transport that closed it on a failure
// would leave a forward that is made again with a body nobody can read.
type forwardBody struct {
	r io.Reader
	n atomic.Int64
}

func (b *forwardBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.n.Add(int64(n))
	return n, err
}

func (b *forwardBody) Close() error { return nil }

// send makes one forward, waiting out a service it could not reach (WS18,
// D2983).
//
// The wait is this listener's own because a git path has no stage in flight:
// the model path's wait ends the stage and resumes it when the service is back
// (C1.17), and a clone or a push is not a stage — there is nothing to end and
// nothing that could resume it. The bound is the same one, read from
// service.go so the two cannot come apart, and the clock is this listener's:
// an outage met on the git path does not spend the wait the run's model calls
// have, and every forward the service answers clears it (noteReached), so an
// outage that ends starts a fresh bound the next time it is met.
//
// Nothing that reached the service is sent twice. A forward is made again only
// when the transport could not make the connection at all (dialFailed) AND no
// byte of the request's body was read to put on the wire — which is the state
// a service that is down leaves every forward in, a push's included. A failure
// after that — a reset mid-pack, an answer that could not be read — is the
// caller's at once, and whatever retry the git command then makes is the only
// thing that could send those bytes again.
func (f *GitForward) send(up *http.Request, body *forwardBody, ctx context.Context) (*http.Response, error) {
	for {
		resp, err := f.client.Do(up)
		if err == nil {
			f.noteReached()
			return resp, nil
		}
		if !dialFailed(err) || (body != nil && body.n.Load() > 0) {
			return nil, err
		}
		until, started := f.noteUnreachable()
		if !time.Now().Before(until) {
			return nil, err
		}
		if started {
			f.log.Warn("gateway: the credentials service could not be reached; the git forward is made again",
				"retry_at", until.UTC().Format(time.RFC3339))
		}
		select {
		case <-time.After(gitForwardRetryDelay):
		case <-ctx.Done():
			return nil, err
		}
	}
}

// noteUnreachable records a forward that could not reach the service and
// answers when this listener stops waiting for it: the first such forward,
// plus serviceUnreachableBound (D2983). started reports whether this is the
// forward that began the wait, which is where the one log line is written.
func (f *GitForward) noteUnreachable() (until time.Time, started bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.unreachableSince.IsZero() {
		f.unreachableSince, started = time.Now(), true
	}
	return f.unreachableSince.Add(serviceUnreachableBound), started
}

// noteReached clears the outage clock: a forward the service answered — with
// any status, a refusal included — is the service being reachable.
func (f *GitForward) noteReached() {
	f.mu.Lock()
	f.unreachableSince = time.Time{}
	f.mu.Unlock()
}

// gitForwardRetryDelay is how long this listener waits between two attempts at
// a service it could not reach. It is a var, like the bound it is spent
// against, so the tests do not spend it.
var gitForwardRetryDelay = time.Second

// dialFailed reports whether a forward never reached the service: the
// transport could not make the connection, so no byte of the request is on the
// wire and the service has read nothing. Every other failure — a reset after
// the request went out, an answer cut short — is a forward the service may
// have read and acted on, and none of those is made again here.
//
// net/http reports a connection it could not make as a *net.OpError whose Op
// is "dial", under the *url.Error client.Do wraps everything in, and that is
// what this reads: a service that accepts the connection and then never
// answers is not a service this waits for — the client's own timeout ends that
// forward, upstreamClient's bound, and a second send would be a second request
// to a service that is up.
func dialFailed(err error) bool {
	var oe *net.OpError
	return errors.As(err, &oe) && oe.Op == "dial"
}

// dropForwardRequestHeaders are the headers of the caller's request that never
// go to the service.
//
// Authorization and X-Serverless-Authorization are the two headers Cloud Run
// IAM reads an identity from — the second ahead of the first (reconciliation.md
// U1, unverified, and the reason check190's callerCredential treats it as a
// caller credential too) — so both are dropped and the job's own ID token is
// written into Authorization (G5): what reaches the service has to be this
// job's identity and never whatever the caller put in either header, or the
// caller would be the one choosing the identity the service admits a call
// under. A caller that minted the job's ID token itself gains nothing here, and
// one that put anything else in either header does not get to send it. The
// X-Fugaro- headers are the contract's own (the model path's forward.go drops
// them from a request too, by the same prefix), plus the hop-by-hop headers of
// RFC 9110, which describe this hop and not the next one, plus Host and
// Content-Length: net/http writes those two itself from the request it is
// given — Host from the URL, and the length from the request's own field, which
// upstream fills in with the caller's — and never from a header map, so
// dropping them here loses nothing a push needs (a body of unknown length stays
// chunked). What is
// left is what git and the REST adapter actually send (Content-Type, Accept,
// User-Agent, Git-Protocol, Accept-Encoding) — headers the protocol needs, none
// of which names a host or carries a credential.
var dropForwardRequestHeaders = map[string]bool{
	"Authorization": true, "X-Serverless-Authorization": true, "Proxy-Authorization": true,
	"Host": true, "Content-Length": true,
	"Connection": true, "Keep-Alive": true, "Proxy-Connection": true, "Proxy-Authenticate": true,
	"Te": true, "Trailer": true, "Transfer-Encoding": true, "Upgrade": true,
}

// forwardRequestHeaders is the header set the service call is made with: the
// caller's, less the ones above and this contract's own by prefix — a header
// this contract gains later is dropped by the prefix rule too, as the service's
// own forwardHeaders drops it before bitbucket.org. Accept-Encoding is kept on
// purpose, unlike on the model path: a fetch's answer is a pack, git asked for
// it compressed and knows what to do with it, and a forwarder that asked for
// identity would put the decompression where the bytes are largest.
func forwardRequestHeaders(in http.Header) http.Header {
	out := make(http.Header, len(in))
	for k, vs := range in {
		ck := http.CanonicalHeaderKey(k)
		if dropForwardRequestHeaders[ck] || strings.HasPrefix(ck, "X-Fugaro-") {
			continue
		}
		out[ck] = append([]string(nil), vs...)
	}
	return out
}

// copyForwardAnswer relays the service's answer headers. The hop-by-hop ones
// describe this hop, and Content-Length is net/http's to write for what this
// listener copies. A redirect's destination is dropped and its status kept, on
// the service's own reasoning for bitbucket.org's answers (B1.5's
// stripRedirect): this listener follows no redirect (upstreamClient), and a
// Location handed back to the caller is a hop the CALLER would make — git
// follows the redirects it is answered, to a host no rule named. A run told 302
// with nowhere to go fails loudly, which is what a redirect nobody may follow
// should do.
func copyForwardAnswer(dst, src http.Header) {
	for k, vs := range src {
		ck := http.CanonicalHeaderKey(k)
		if hopByHop[ck] || ck == "Content-Length" || ck == "Location" || ck == "Content-Location" {
			continue
		}
		dst[ck] = append([]string(nil), vs...)
	}
}

// fail answers a forward this listener could not make. The caller gets a status
// and the class; the run's log gets the class and the cause, which is the
// runner's to read and nobody else's. No token, no header and no path of the
// caller's is in either: the cause is forwardCause's, which is the transport's
// own and not the URL net/http wraps it in.
func (f *GitForward) fail(w http.ResponseWriter, reason string, cause error) {
	attrs := []any{"reason", reason}
	if c := forwardCause(cause); c != nil {
		attrs = append(attrs, "error", c)
	}
	f.log.Error("gateway: a git forward failed", attrs...)
	http.Error(w, "fugaro: this run's git request could not be forwarded to the credentials service ("+reason+")", http.StatusBadGateway)
}

// forwardCause is the cause of a failed forward as the log line may carry it.
// net/http answers every failure of client.Do — and of a request's own build —
// with a *url.Error, whose text is the URL the forward went to with the
// caller's escaped path and query on it: the one way a path could reach a line
// this listener promises never carries one. Under it is the transport's error —
// a dial failure, a TLS failure, a reset — which names the address and no path,
// and is the whole of what a run's operator can act on. Nothing under it (a
// *url.Error that is only a URL) is nil, and the class is then the line. An
// error that is no *url.Error is logged as it is: the other two a forward fails
// with are a run with no identity and a refused mint, and neither carries the
// caller's path.
func forwardCause(err error) error {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return err
	}
	return ue.Err
}
