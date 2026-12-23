package creds

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// ErrRunProjects is the run route's refusal; no error here carries a value.
var ErrRunProjects = errors.New("the Bitbucket projects of this run's repositories could not be read")

const maxRunProjectsBytes = 1 << 20

// ServiceRunProjects is the run route at the installation's credentials service.
type ServiceRunProjects struct {
	URL, Job   string
	HTTP       *http.Client // nil means serviceCallClient's hardened one
	IDToken    func(ctx context.Context) (string, error)
	RunIDToken func() string
}

var _ RunProjectsClient = (*ServiceRunProjects)(nil)

func (s *ServiceRunProjects) RunProjects(ctx context.Context) (RunProjectsAnswer, error) {
	var ans RunProjectsAnswer
	if err := checkServiceURL(s.URL, ErrRunProjects); err != nil {
		return ans, err
	}
	run := s.RunIDToken()
	if !printableValue(run) {
		return ans, fmt.Errorf("%w: this run has no identity token", ErrRunProjects)
	}
	id, err := s.IDToken(ctx)
	if err != nil || !printableValue(id) {
		return ans, fmt.Errorf("%w: the job's identity token could not be minted", ErrRunProjects)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(s.URL, "/")+RunProjectsPath, strings.NewReader("{}"))
	if err != nil {
		return ans, fmt.Errorf("%w: the request could not be built", ErrRunProjects)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+id)
	// gateway.HeaderRunIdentity and HeaderRunJob, which this package cannot import.
	req.Header.Set("X-Fugaro-Run-Identity", run)
	req.Header.Set("X-Fugaro-Run-Job", s.Job)
	resp, err := serviceCallClient(s.HTTP).Do(req)
	if err != nil {
		return ans, fmt.Errorf("%w: the credentials service could not be reached", ErrRunProjects)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRunProjectsBytes+1))
	if err != nil || len(data) > maxRunProjectsBytes {
		return ans, fmt.Errorf("%w: the service's answer could not be read", ErrRunProjects)
	}
	if resp.StatusCode != http.StatusOK {
		return ans, fmt.Errorf("%w: the service answered %d%s", ErrRunProjects, resp.StatusCode, refusalCode(data))
	}
	if err := json.Unmarshal(data, &ans); err != nil {
		return RunProjectsAnswer{}, fmt.Errorf("%w: the service's answer is not one", ErrRunProjects)
	}
	return ans, nil
}
