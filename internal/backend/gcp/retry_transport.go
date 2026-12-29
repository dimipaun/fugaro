package gcp

import (
	"context"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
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
}

func (t *RetryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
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
	c.Transport = &RetryTransport{Base: hc.Transport, NoWait: noWait}
	return []option.ClientOption{option.WithHTTPClient(&c), option.WithLogger(discardLogger)}, nil
}
