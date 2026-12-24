package httpjson

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
)

// ErrServiceUnreachable is a call to the credentials service that got no answer.
var ErrServiceUnreachable = errors.New("the credentials service could not be reached")

// ServiceAnswer is what the credentials service refused a call with, kept so a
// caller can tell an outage from a refusal. It prints as the status alone.
type ServiceAnswer struct {
	Status     int
	RetryAfter string
	// Class and UpstreamStatus are the wire refusal's own members.
	Class          string
	UpstreamStatus int
}

// NewServiceAnswer reads a refusal; a body that is not one leaves the status.
func NewServiceAnswer(status int, header http.Header, body []byte) *ServiceAnswer {
	var b struct {
		Class          string `json:"class"`
		UpstreamStatus int    `json:"upstream_status"`
	}
	if json.Unmarshal(body, &b) != nil {
		b.Class, b.UpstreamStatus = "", 0
	}
	return &ServiceAnswer{Status: status, RetryAfter: header.Get("Retry-After"), Class: b.Class, UpstreamStatus: b.UpstreamStatus}
}

func (a *ServiceAnswer) Error() string { return strconv.Itoa(a.Status) }
