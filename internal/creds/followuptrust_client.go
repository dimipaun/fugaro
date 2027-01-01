package creds

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
)

var (
	// ErrFollowUpTrust is a failure that may pass; no error here carries a value.
	ErrFollowUpTrust = errors.New("the credentials service did not say who holds a role")
	// ErrFollowUpTrustAbsent is a service without the route: nobody counts by role.
	ErrFollowUpTrustAbsent = errors.New("the credentials service has no route that says who holds a role")
)

const maxFollowUpTrustBytes = 1 << 20

// ServiceFollowUpTrust is the follow-up trust route at the installation's
// credentials service.
type ServiceFollowUpTrust struct {
	URL, Job   string
	HTTP       *http.Client // nil means serviceCallClient's hardened one
	IDToken    func(ctx context.Context) (string, error)
	RunIDToken func() string
}

// FollowUpTrust asks once about 1 to MaxFollowUpTrustIDs account IDs. An ID in
// the answer that was not asked about is dropped.
func (s *ServiceFollowUpTrust) FollowUpTrust(ctx context.Context, ids []string) (FollowUpTrustAnswer, error) {
	var ans FollowUpTrustAnswer
	if err := checkServiceURL(s.URL, ErrFollowUpTrust); err != nil {
		return ans, err
	}
	run := s.RunIDToken()
	if !printableValue(run) {
		return ans, fmt.Errorf("%w: this run has no identity token", ErrFollowUpTrust)
	}
	id, err := s.IDToken(ctx)
	if err != nil || !printableValue(id) {
		return ans, fmt.Errorf("%w: the job's identity token could not be minted", ErrFollowUpTrust)
	}
	body, err := json.Marshal(FollowUpTrustRequest{IDs: ids})
	if err != nil {
		return ans, fmt.Errorf("%w: the request could not be built", ErrFollowUpTrust)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(s.URL, "/")+FollowUpTrustPath, bytes.NewReader(body))
	if err != nil {
		return ans, fmt.Errorf("%w: the request could not be built", ErrFollowUpTrust)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+id)
	// gateway.HeaderRunIdentity and HeaderRunJob, which this package cannot import.
	req.Header.Set("X-Fugaro-Run-Identity", run)
	req.Header.Set("X-Fugaro-Run-Job", s.Job)
	resp, err := serviceCallClient(s.HTTP).Do(req)
	if err != nil {
		return ans, fmt.Errorf("%w: it could not be reached", ErrFollowUpTrust)
	}
	defer resp.Body.Close()
	// 404 and 405 are how a service that does not serve a route answers it.
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		return ans, ErrFollowUpTrustAbsent
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxFollowUpTrustBytes+1))
	if err != nil || len(data) > maxFollowUpTrustBytes {
		return ans, fmt.Errorf("%w: its answer could not be read", ErrFollowUpTrust)
	}
	if resp.StatusCode != http.StatusOK {
		return ans, fmt.Errorf("%w: it answered %d%s", ErrFollowUpTrust, resp.StatusCode, refusalCode(data))
	}
	if err := json.Unmarshal(data, &ans); err != nil {
		return FollowUpTrustAnswer{}, fmt.Errorf("%w: its answer is not one", ErrFollowUpTrust)
	}
	notAsked := func(id string) bool { return !slices.Contains(ids, id) }
	ans.Trusted, ans.Linked = slices.DeleteFunc(ans.Trusted, notAsked), slices.DeleteFunc(ans.Linked, notAsked)
	return ans, nil
}
