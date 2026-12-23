package bitbucket

// The person proxy's client plumbing (personproxy.go): the service URL check,
// the hardened client and the header-value rule. The root of the Bitbucket API
// is not this file's business: nothing here reads an environment value.

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
)

// serviceReadTimeout bounds one read mint call. A mint is a short call: one
// request, one answer, no streaming. It is internal/gitprov/github's own
// serviceMintTimeout, respelled here for the reason this package respells
// several of that one's helpers -- the two are separate packages and neither
// imports the other.
const serviceReadTimeout = 30 * time.Second

// printableValue reports whether v is one clean HTTP header value: non-empty
// printable ASCII with no space (internal/credsvc's own rule for a presented
// token).
func printableValue(v string) bool {
	for i := 0; i < len(v); i++ {
		if v[i] < 0x21 || v[i] > 0x7e {
			return false
		}
	}
	return v != ""
}

// isLoopback reports whether host is a loopback IP literal. It is
// internal/gitprov/github's own check, respelled here because that package does
// not export it.
func isLoopback(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// The refusals a person read ends in: sentences written here, none carrying a
// token, an identity or the service's own text.
var (
	// ErrServiceRead is the credentials service refusing a read mint, or the
	// call to it failing. A read halts on it: the person's machine holds no
	// Bitbucket credential of its own to fall back to.
	ErrServiceRead = errors.New("bitbucket: the credentials service did not mint a read token")
	// ErrServiceReadIdentity is this caller's inability to present what a read
	// mint is verified by -- the service's URL and a Google ID token for it. It
	// is a fact about how the command was run (no installation is configured
	// for it, or its identity is not available) and never about the service.
	ErrServiceReadIdentity = errors.New("bitbucket: a read mint needs the credentials service's URL and the caller's own identity")
)

// checkServiceURL refuses a credentials service URL this code will not send a
// read mint to: https, or http on a loopback address. It is github's
// checkServiceURL rule for the run's mint, respelled here because that package
// does not export it and this one cannot import it.
//
// The refusal carries the URL's shape and never the URL.
func checkServiceURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%w: the credentials service URL must be a scheme and a host only", ErrServiceRead)
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" && (u.Hostname() == "localhost" || isLoopback(u.Hostname()) || backend.RelayHost(u.Hostname())) {
		return nil
	}
	return fmt.Errorf("%w: the credentials service URL must be https, or http on a loopback address", ErrServiceRead)
}

// serviceReadClient is the client a read mint is made with: it never follows a
// redirect, never keeps a cookie jar, and -- when this code builds the transport
// rather than being handed one -- never asks for compression on its own and
// never waits on an answer forever.
//
// The redirect half is the one that matters. The request carries the caller's
// own Google ID token in Authorization, and a followed 307 or 308 would replay
// it to whatever host the Location named. A client handed in is copied, not used
// as it is, so its redirect policy and jar are this function's whatever the
// caller set.
func serviceReadClient(c *http.Client) *http.Client {
	var out http.Client
	if c != nil {
		out = *c
	} else {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.DisableCompression = true
		out.Transport = t
		out.Timeout = serviceReadTimeout
	}
	out.Jar = nil
	out.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &out
}
