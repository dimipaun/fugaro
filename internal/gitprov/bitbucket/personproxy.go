package bitbucket

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// personProxyPrefix is where the credentials service proxies Bitbucket
// (credsvc.BitbucketProxyPrefix, spelled here because credsvc imports this
// package); the request's own path, "/2.0/...", follows it.
const personProxyPrefix = "/v1/bitbucket/proxy"

// personProxyMark and personProxyIdentity are credsvc.HeaderPersonProxy and
// credsvc.HeaderPersonIdentity: the first marks the call as a person's read,
// the second carries the ID token past a front end that replaces Authorization.
const (
	personProxyMark     = "X-Fugaro-Person-Proxy"
	personProxyIdentity = "X-Fugaro-Person-Identity"
)

// PersonProxy opens a provider for workspace/slug whose requests go to the
// credentials service's Bitbucket proxy, carrying the caller's own ID token and
// no upstream token: the service chooses the Bitbucket token (G1c). The service
// URL is checked as the read mint's is; redirects are never followed, as the
// token would travel with them (Contents follows only same-host ones on the
// service's own API root). idToken is asked on every request.
func PersonProxy(serviceURL, workspace, slug string, idToken func(context.Context) (string, error), hc *http.Client) (*Provider, error) {
	if idToken == nil {
		return nil, ErrServiceReadIdentity
	}
	if err := checkServiceURL(serviceURL); err != nil {
		return nil, err
	}
	c := serviceReadClient(hc)
	svc, err := url.Parse(strings.TrimSuffix(serviceURL, "/") + personProxyPrefix)
	if err != nil {
		return nil, err
	}
	c.Transport = personTransport{base: c.Transport, service: svc}
	// BaseURL stays Bitbucket's own, so a next link on api.bitbucket.org passes
	// PagePath while the transport sends every request to the service alone.
	p, err := New(Options{
		Workspace: workspace, Slug: slug, TokenSource: idTokenSource(idToken), HTTP: c,
	})
	if err != nil {
		return nil, err
	}
	p.person = true
	return p, nil
}

// idTokenSource serves the caller's ID token as the provider's bearer: asked on
// every call, never cached, and never an upstream token.
type idTokenSource func(context.Context) (string, error)

func (f idTokenSource) Token(ctx context.Context, _ time.Duration) (string, time.Time, error) {
	id, err := f(ctx)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("%w: the caller's identity token could not be minted: %v", ErrServiceReadIdentity, err)
	}
	if !printableValue(id) {
		return "", time.Time{}, fmt.Errorf("%w: the caller's identity token is not one header value", ErrServiceReadIdentity)
	}
	return id, time.Time{}, nil
}

// personTransport adds what the provider's Authorization does not carry: the
// copy of the token a front end cannot replace, and the mark of a person's read.
type personTransport struct {
	base    http.RoundTripper
	service *url.URL // the service's URL with the proxy prefix
}

func (t personTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	u := *r.URL
	u.Scheme, u.Host = t.service.Scheme, t.service.Host
	u.Path = t.service.Path + r.URL.Path
	u.RawPath = t.service.EscapedPath() + r.URL.EscapedPath()
	r.URL, r.Host = &u, ""
	if id, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		r.Header.Set(personProxyIdentity, id)
	}
	r.Header.Set(personProxyMark, "1")
	if t.base == nil {
		return http.DefaultTransport.RoundTrip(r)
	}
	return t.base.RoundTrip(r)
}
