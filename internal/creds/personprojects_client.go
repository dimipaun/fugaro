package creds

// The person projects route's client (contract.md): the person check client's
// rules, on PersonProjectsPath.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/dimipaun/fugaro/internal/googlecred"
)

// ErrPersonProjects is the service refusing, or the call to it failing. It is
// never an answer of "no project".
var ErrPersonProjects = errors.New("creds: the credentials service did not answer the project question")

// ServicePersonProjects is the person route reached over HTTP at the
// installation's credentials service.
type ServicePersonProjects struct {
	// URL is the credentials service's base URL.
	URL string
	// HTTP is the client the calls are made with; nil means serviceCallClient's.
	HTTP *http.Client
	// IDToken mints the person's Google ID token for URL, on every call.
	IDToken func(ctx context.Context) (string, error)
}

var _ PersonProjectsClient = (*ServicePersonProjects)(nil)

// PersonProjects asks the route.
func (s *ServicePersonProjects) PersonProjects(ctx context.Context, req PersonProjectsRequest) (PersonProjectsAnswer, error) {
	var none PersonProjectsAnswer
	if s.URL == "" || s.IDToken == nil {
		return none, fmt.Errorf("%w: there is no credentials service to ask", ErrPersonProjects)
	}
	if err := checkServiceURL(s.URL, ErrPersonProjects); err != nil {
		return none, err
	}
	id, err := s.IDToken(ctx)
	if err != nil {
		return none, fmt.Errorf("%w: your identity token could not be minted: %v", ErrPersonProjects, err)
	}
	if !printableValue(id) {
		return none, fmt.Errorf("%w: your identity token is not one header value", ErrPersonProjects)
	}
	body, err := json.Marshal(req)
	if err != nil {
		return none, fmt.Errorf("%w: the request could not be built", ErrPersonProjects)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(s.URL, "/")+PersonProjectsPath, bytes.NewReader(body))
	if err != nil {
		return none, fmt.Errorf("%w: the request could not be built", ErrPersonProjects)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if err := googlecred.Authorize(httpReq, id); err != nil {
		return none, fmt.Errorf("%w: %w", ErrPersonProjects, err)
	}
	resp, err := serviceCallClient(s.HTTP).Do(httpReq)
	if err != nil {
		return none, fmt.Errorf("%w: the credentials service could not be reached", ErrPersonProjects)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, personCheckMaxListing+1))
	if err != nil || len(data) > personCheckMaxListing {
		return none, fmt.Errorf("%w: the service's answer could not be read", ErrPersonProjects)
	}
	if resp.StatusCode != http.StatusOK {
		return none, fmt.Errorf("%w: %s", ErrPersonProjects, personCheckRefusal(resp.StatusCode, data))
	}
	var ans PersonProjectsAnswer
	if err := json.Unmarshal(data, &ans); err != nil {
		return none, fmt.Errorf("%w: the service's answer is not a project answer", ErrPersonProjects)
	}
	return ans, nil
}
