package httpjson

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
)

// ErrServiceUnreachable is a call to the credentials service that got no answer.
var ErrServiceUnreachable = errors.New("the credentials service could not be reached")

// Unreachable is the cause of a call that got no answer. The caller's own
// cancel is not an outage.
func Unreachable(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return context.Canceled
	}
	return ErrServiceUnreachable
}

// ServiceAnswer is what the credentials service refused a call with, kept so a
// caller can tell an outage from a refusal. It prints as the status alone.
type ServiceAnswer struct {
	Status     int
	RetryAfter string
	// Class, UpstreamStatus and Reason are the wire refusal's own members.
	Class          string
	UpstreamStatus int
	Reason         string
}

// NewServiceAnswer reads a refusal; a body that is not one leaves the status.
func NewServiceAnswer(status int, header http.Header, body []byte) *ServiceAnswer {
	var b struct {
		Class          string `json:"class"`
		UpstreamStatus int    `json:"upstream_status"`
		Reason         string `json:"reason"`
	}
	if json.Unmarshal(body, &b) != nil {
		b.Class, b.UpstreamStatus, b.Reason = "", 0, ""
	}
	return &ServiceAnswer{Status: status, RetryAfter: header.Get("Retry-After"), Class: b.Class, UpstreamStatus: b.UpstreamStatus, Reason: b.Reason}
}

func (a *ServiceAnswer) Error() string { return strconv.Itoa(a.Status) }
