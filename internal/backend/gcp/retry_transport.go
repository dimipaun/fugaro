package gcp

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"

	"google.golang.org/api/option"
	"google.golang.org/api/option/internaloption"
	htransport "google.golang.org/api/transport/http"
)

// briefBackoff is how long a read waits before each repeat, about 15 s in all.
// A Retry-After may ask for longer waits, up to the last of these each.
var briefBackoff = []time.Duration{1 * time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}

// Unavailable reports whether status is Google's service failing or refusing
// for load, which a later try of the same call can answer. It never means the
// caller's login is bad.
func Unavailable(status int) bool {
	switch status {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// RetryTransport repeats a GET that Google answered with an Unavailable status,
// with backoff, and hands back the last answer when none of them succeeds. A
// write goes through once: it may have landed.
type RetryTransport struct {
	Base http.RoundTripper // nil is http.DefaultTransport
	// NoWait repeats at once, for fakes.
	NoWait bool
	// Timeout bounds a read, its repeats and its body, which a server that accepts
	// and never answers would hold for ever. 0 is none; a write never has one.
	Timeout time.Duration
}

// readTimeout is what RetryReads gives each read.
const readTimeout = time.Minute

func (t *RetryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.Timeout == 0 || req.Method != http.MethodGet && !postRead(req.URL.Path) {
		return t.repeat(req)
	}
	silent := fmt.Errorf("%s did not answer in %s", req.URL.Host, t.Timeout)
	ctx, cancel := context.WithTimeoutCause(req.Context(), t.Timeout, silent)
	resp, err := t.repeat(req.WithContext(ctx))
	if err != nil {
		if context.Cause(ctx) == silent {
			err = silent
		}
		cancel()
		return nil, err
	}
	resp.Body = &timedBody{ReadCloser: resp.Body, ctx: ctx, cancel: cancel, silent: silent,
		unfinished: fmt.Errorf("%s started to answer but did not finish in %s", req.URL.Host, t.Timeout)}
	return resp, nil
}

// postRead reports whether a POST to path is one of the reads Google takes as a
// POST. Any other POST may be a write.
func postRead(path string) bool {
	return strings.HasSuffix(path, ":getIamPolicy") || strings.HasSuffix(path, ":testIamPermissions") || strings.HasSuffix(path, "/entries:list")
}

// timedBody keeps a read's deadline until its body is closed.
type timedBody struct {
	io.ReadCloser
	ctx        context.Context
	cancel     context.CancelFunc
	silent     error // the deadline's cause
	unfinished error // what a read past it reports: the server did answer
}

func (b *timedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF && context.Cause(b.ctx) == b.silent {
		err = b.unfinished
	}
	return n, err
}

func (b *timedBody) Close() error {
	defer b.cancel()
	return b.ReadCloser.Close()
}

func (t *RetryTransport) repeat(req *http.Request) (*http.Response, error) {
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}
	for i := 0; ; i++ {
		resp, err := base.RoundTrip(req)
		if err != nil || req.Method != http.MethodGet || req.Body != nil && req.Body != http.NoBody ||
			!Unavailable(resp.StatusCode) || i >= len(briefBackoff) {
			return resp, err
		}
		wait := briefBackoff[i] + rand.N(briefBackoff[i]/4)
		if s, perr := strconv.Atoi(resp.Header.Get("Retry-After")); perr == nil && time.Duration(s)*time.Second > wait {
			if s > int(briefBackoff[len(briefBackoff)-1]/time.Second) {
				return resp, nil
			}
			wait = time.Duration(s) * time.Second
		}
		// A wait the caller's deadline cuts short would hide this answer behind
		// "deadline exceeded".
		if d, ok := req.Context().Deadline(); ok && time.Until(d) <= wait && !t.NoWait {
			return resp, nil
		}
		// Drained, so the connection is reused.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		if t.NoWait {
			wait = 0
		}
		if err := sleepFor(req.Context(), wait); err != nil {
			return nil, err
		}
	}
}

// RetryReads is opts for a Google API client whose reads go through a
// RetryTransport. The client it builds carries opts' credentials and quota
// project, so an endpoint is the caller's to add after it.
func RetryReads(ctx context.Context, noWait bool, opts ...option.ClientOption) ([]option.ClientOption, error) {
	all := append([]option.ClientOption{
		internaloption.WithDefaultScopes("https://www.googleapis.com/auth/cloud-platform"),
		internaloption.EnableNewAuthLibrary(),
	}, opts...)
	hc, _, err := htransport.NewClient(ctx, all...)
	if err != nil {
		return nil, err
	}
	c := *hc
	c.Transport = &RetryTransport{Base: hc.Transport, NoWait: noWait, Timeout: readTimeout}
	return []option.ClientOption{option.WithHTTPClient(&c), option.WithLogger(discardLogger)}, nil
}
