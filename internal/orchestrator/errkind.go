package orchestrator

// Which errors count toward a dependency's breaker: the dependency is tagged
// where the call is made, the kind is read off the error here.

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"google.golang.org/api/googleapi"

	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// FailureKind is what a failed call says about its dependency.
type FailureKind string

const (
	// FailureWork is the work's own outcome and never trips a breaker.
	FailureWork           FailureKind = "work"
	FailureInfrastructure FailureKind = "infrastructure"
	FailureRateLimit      FailureKind = "rate-limit"
	FailurePermission     FailureKind = "permission"
)

// maxServerRetry caps a server's retry time: DepBreaker takes it as given, and
// an absurd one would hold the dependency for good.
const maxServerRetry = time.Hour

// DepError is an error with the dependency that raised it. It reads as Err.
type DepError struct {
	Dependency Dependency
	Err        error
	// Cause is classified instead of Err, where Err's words dropped it.
	Cause error
}

func (e *DepError) Error() string { return e.Err.Error() }

func (e *DepError) Unwrap() error { return e.Err }

// TagDep marks err as raised by dep. The innermost tag wins.
func TagDep(dep Dependency, err error) error { return tagDep(dep, nil, err) }

// TagCall tags a read of forge made through the credentials service: the
// failure is the service's own unless the service blames the host behind it.
// cause is the call's error and err what the caller returns.
func TagCall(forge Dependency, cause, err error) error {
	var a *httpjson.ServiceAnswer
	switch {
	case errors.As(cause, &a) && a.Reason == reasonProjectUnreadable:
		forge = DepBitbucket
	case errors.Is(cause, httpjson.ErrServiceUnreachable), a != nil && a.Class != classUpstream:
		forge = DepCredentialsService
	}
	return tagDep(forge, cause, err)
}

func tagDep(dep Dependency, cause, err error) error {
	var d *DepError
	if err == nil || errors.As(err, &d) {
		return err
	}
	return &DepError{Dependency: dep, Err: err, Cause: cause}
}

// Failure is an error sorted. An empty Dependency is an untagged error, which
// counts against none.
type Failure struct {
	Dependency Dependency
	Kind       FailureKind
	// RetryAt is the server's own retry time, or zero.
	RetryAt time.Time
}

// ErrKind sorts err. Anything it cannot place is work.
func ErrKind(err error) Failure {
	// RepoUnavailable does not unwrap to the refusal that carries the tag.
	var r *RepoUnavailable
	if errors.As(err, &r) && r.Refusal != nil {
		err = r.Refusal
	}
	var f Failure
	var d *DepError
	if errors.As(err, &d) {
		f.Dependency = d.Dependency
		if d.Cause != nil {
			err = d.Cause
		}
	}
	f.Kind, f.RetryAt = failureKind(err, time.Now())
	return f
}

// The wire's refusal classes and reasons this reads (credsvc.ClassUpstream,
// ClassAppID and the label route's labelReason).
const (
	classUpstream           = "upstream"
	classAppID              = "app_id"
	reasonRateLimited       = "rate-limited"
	reasonNoToken           = "no-token"
	reasonNoAppKey          = "no-app-key"
	reasonBadAppKey         = "bad-app-key"
	reasonProjectUnreadable = "project-unreadable"
	// The merge mint's, spelled as creds.MergeReasonNotGranted and its neighbours.
	reasonNotGranted     = "not-granted"
	reasonMayBypass      = "may-bypass"
	reasonBypassUnknown  = "bypass-unknown"
	reasonRulesForbidden = "rules-forbidden"
)

func failureKind(err error, now time.Time) (FailureKind, time.Time) {
	var (
		a  *httpjson.ServiceAnswer
		s  *httpjson.StatusError
		g  *googleapi.Error
		db *rtdb.Error
		u  *url.Error
		n  *net.OpError
	)
	switch {
	case errors.Is(err, context.Canceled):
		return FailureWork, time.Time{}
	case errors.As(err, &a):
		switch {
		// One repository's cap, setup or missing token is no outage of the service.
		case a.Class == classAppID, a.Reason == reasonRateLimited, a.Reason == reasonNoToken,
			a.Reason == reasonNoAppKey, a.Reason == reasonBadAppKey,
			a.Reason == reasonNotGranted, a.Reason == reasonMayBypass,
			a.Reason == reasonBypassUnknown, a.Reason == reasonRulesForbidden:
			return FailureWork, time.Time{}
		case a.Class == classUpstream && a.UpstreamStatus == 0:
			return FailureInfrastructure, time.Time{}
		case a.Class == classUpstream:
			return statusKind(a.UpstreamStatus, a.RetryAfter, now)
		}
		return statusKind(a.Status, a.RetryAfter, now)
	case errors.As(err, &s):
		a := httpjson.NewServiceAnswer(s.Status, nil, []byte(s.Body))
		if a.Class == classUpstream && a.UpstreamStatus != 0 {
			return statusKind(a.UpstreamStatus, s.RetryAfter, now)
		}
		return statusKind(s.Status, s.RetryAfter, now)
	case errors.As(err, &g):
		return statusKind(g.Code, g.Header.Get("Retry-After"), now)
	case errors.As(err, &db):
		switch {
		case errors.Is(db, rtdb.ErrPermission):
			return FailurePermission, time.Time{}
		case db.Status == http.StatusTooManyRequests:
			return FailureRateLimit, time.Time{}
		case errors.Is(db, rtdb.ErrUnavailable):
			return FailureInfrastructure, time.Time{}
		}
	case errors.Is(err, httpjson.ErrServiceUnreachable), errors.Is(err, context.DeadlineExceeded),
		errors.Is(err, io.ErrUnexpectedEOF), errors.As(err, &u), errors.As(err, &n):
		return FailureInfrastructure, time.Time{}
	}
	return FailureWork, time.Time{}
}

func statusKind(status int, retryAfter string, now time.Time) (FailureKind, time.Time) {
	at := retryTime(retryAfter, now)
	switch {
	case status == http.StatusTooManyRequests:
		return FailureRateLimit, at
	// GitHub's secondary rate limit is a 403 that names a wait.
	case status == http.StatusForbidden && !at.IsZero():
		return FailureRateLimit, at
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return FailurePermission, at
	case status == http.StatusRequestTimeout, status >= 500:
		return FailureInfrastructure, at
	}
	return FailureWork, time.Time{}
}

// retryTime reads a Retry-After header, seconds or a date, capped.
func retryTime(v string, now time.Time) time.Time {
	var at time.Time
	if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
		at = now.Add(time.Duration(min(secs, int64(maxServerRetry/time.Second))) * time.Second)
	} else if t, err := http.ParseTime(v); err == nil {
		at = t
	}
	switch limit := now.Add(maxServerRetry); {
	case !at.After(now):
		return time.Time{}
	case at.After(limit):
		return limit
	}
	return at
}
