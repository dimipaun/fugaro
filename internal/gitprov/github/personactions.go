package github

// A person's (or the orchestrator's) read of one repository's CI (D5417): the
// read mint's client on the service's second route, `actions: read` alone.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
)

// ServicePersonActionsTokenPath is credsvc.PersonActionsTokenPath, spelled
// here for ServiceReadPath's reason.
const ServicePersonActionsTokenPath = "/v1/github/person-actions-token"

// ErrNoPersonActions is a credentials service that predates the route.
var ErrNoPersonActions = errors.New("github: the credentials service is older than this release and cannot read CI")

// PersonActionsTokens is ServiceReadTokens, fields and cache, on the CI route.
type PersonActionsTokens ServiceReadTokens

var (
	_ gitprov.TokenSource = (*PersonActionsTokens)(nil)
	_ gitprov.TokenHolder = (*PersonActionsTokens)(nil)
)

// HeldToken is ServiceReadTokens.HeldToken.
func (p *PersonActionsTokens) HeldToken() string { return (*ServiceReadTokens)(p).HeldToken() }

// Token is ServiceReadTokens.Token on the CI route.
func (p *PersonActionsTokens) Token(ctx context.Context, minValid time.Duration) (string, time.Time, error) {
	tok, exp, err := (*ServiceReadTokens)(p).tokenAt(ctx, ServicePersonActionsTokenPath, minValid)
	var answer *httpjson.ServiceAnswer
	if errors.As(err, &answer) && answer.Status == http.StatusNotFound {
		return "", time.Time{}, fmt.Errorf("%w (%w)", ErrNoPersonActions, err)
	}
	return tok, exp, err
}
