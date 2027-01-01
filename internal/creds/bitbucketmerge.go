package creds

// The Bitbucket merge client: the orchestrator daemon asks the credentials
// service to merge one pull request, and no token comes back.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
)

// BitbucketMergePath is the route's path (credsvc.BitbucketMergePath).
const BitbucketMergePath = "/v1/bitbucket/merge"

// bitbucketMergeTimeout outlasts Bitbucket's own wait for a merge, after which
// it answers that the merge goes on.
const bitbucketMergeTimeout = 3 * time.Minute

var (
	// ErrBitbucketMerge is a merge that was not made, with the reason beside it.
	ErrBitbucketMerge = errors.New("creds: nothing was merged")
	// ErrBitbucketMergeUnknown is a merge that may have been made, or is still
	// being made: read the pull request before anything else, and ask again only
	// where it is still open.
	ErrBitbucketMergeUnknown = errors.New("creds: whether the merge happened is unknown")
)

// BitbucketMergeRequest is one call's body: one pull request, and what it must
// still be. Each value is required in full.
type BitbucketMergeRequest struct {
	Repository string `json:"repository"`
	Number     int    `json:"number"`
	HeadSHA    string `json:"head_sha"`
	Base       string `json:"base"`
	Branch     string `json:"branch"`
}

// BitbucketMergeAnswer is the route's answer to a call it did not refuse.
type BitbucketMergeAnswer struct {
	Repository string               `json:"repository"`
	Number     int                  `json:"number"`
	Outcome    gitprov.MergeOutcome `json:"outcome"`
}

// ServiceBitbucketMerge is the route reached at the installation's credentials
// service. Every field but HTTP is required.
type ServiceBitbucketMerge struct {
	URL  string
	HTTP *http.Client
	// IDToken mints the daemon's own Google ID token for URL, on every call.
	IDToken func(ctx context.Context) (string, error)
}

// Merge asks once for the merge and answers MergeDone or MergeAlready; anything
// else is one of this file's two errors.
func (s *ServiceBitbucketMerge) Merge(ctx context.Context, call BitbucketMergeRequest) (gitprov.MergeOutcome, error) {
	switch {
	case s.URL == "" || s.IDToken == nil:
		return "", fmt.Errorf("%w: this daemon has no credentials service to ask", ErrBitbucketMerge)
	case !repoShape(call.Repository) || call.Number < 1 || !headShape.MatchString(call.HeadSHA) || call.Base == "" || call.Branch == "":
		return "", fmt.Errorf("%w: the call needs a repository, a pull request, its full head, its base and its branch", ErrBitbucketMerge)
	}
	if err := checkServiceURL(s.URL, ErrBitbucketMerge); err != nil {
		return "", err
	}
	id, err := s.IDToken(ctx)
	if err != nil {
		return "", fmt.Errorf("%w: the daemon's identity token could not be minted: %v", ErrBitbucketMerge, err)
	}
	if !printableValue(id) {
		return "", fmt.Errorf("%w: the daemon's identity token is not one header value", ErrBitbucketMerge)
	}
	body, err := json.Marshal(call)
	if err != nil {
		return "", fmt.Errorf("%w: the request could not be built", ErrBitbucketMerge)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(s.URL, "/")+BitbucketMergePath, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("%w: the request could not be built", ErrBitbucketMerge)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+id)
	hc := serviceCallClient(s.HTTP)
	if s.HTTP == nil {
		hc.Timeout = bitbucketMergeTimeout
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: the call to the credentials service failed", ErrBitbucketMergeUnknown)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxMergeAnswerBytes))
	if err != nil {
		return "", fmt.Errorf("%w: the service's answer could not be read", ErrBitbucketMergeUnknown)
	}
	if resp.StatusCode != http.StatusOK {
		// Only the service's own refusal says nothing was merged: a front end's
		// 502 or 504 can hide a merge that went through.
		if refusalError(data) == "" {
			return "", fmt.Errorf("%w: HTTP %d with no refusal of the service's", ErrBitbucketMergeUnknown, resp.StatusCode)
		}
		return "", fmt.Errorf("%w: the service answered %w%s%s", ErrBitbucketMerge, httpjson.NewServiceAnswer(resp.StatusCode, resp.Header, data), refusalCode(data), labelReason(data))
	}
	var ans BitbucketMergeAnswer
	if json.Unmarshal(data, &ans) != nil || ans.Repository != call.Repository || ans.Number != call.Number {
		return "", fmt.Errorf("%w: the service's answer is not this merge's", ErrBitbucketMergeUnknown)
	}
	switch ans.Outcome {
	case gitprov.MergeDone, gitprov.MergeAlready:
		return ans.Outcome, nil
	case gitprov.MergeStarted:
		return "", fmt.Errorf("%w: Bitbucket is still merging it", ErrBitbucketMergeUnknown)
	}
	return "", fmt.Errorf("%w: Bitbucket's answer was lost", ErrBitbucketMergeUnknown)
}
