package creds

// The Bitbucket merge client: the orchestrator daemon asks the credentials
// service to merge one pull request, or to change whether it is a draft, and no
// token comes back.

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

// BitbucketDraftPath is the path of the route that changes a draft.
const BitbucketDraftPath = "/v1/bitbucket/draft"

// The states BitbucketDraftRequest asks for, and its answer's outcome.
const (
	BitbucketStateReady = "ready"
	BitbucketStateDraft = "draft"
)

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
	// ErrBitbucketDraft is a draft that was not changed, as far as is known.
	ErrBitbucketDraft = errors.New("creds: the draft could not be changed")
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

// BitbucketDraftRequest is the draft route's body. State is one of the two words.
type BitbucketDraftRequest struct {
	BitbucketMergeRequest
	State string `json:"state"`
}

// BitbucketMergeAnswer is either route's answer to a call it did not refuse.
type BitbucketMergeAnswer struct {
	Repository string               `json:"repository"`
	Number     int                  `json:"number"`
	Outcome    gitprov.MergeOutcome `json:"outcome"`
}

// ServiceBitbucketMerge is the two routes reached at the installation's credentials
// service. Every field but HTTP is required.
type ServiceBitbucketMerge struct {
	URL  string
	HTTP *http.Client
	// IDToken mints the daemon's own Google ID token for URL, on every call.
	IDToken func(ctx context.Context) (string, error)
}

// Merge asks once for the merge and answers MergeDone or MergeAlready; anything
// else is ErrBitbucketMerge or ErrBitbucketMergeUnknown.
func (s *ServiceBitbucketMerge) Merge(ctx context.Context, call BitbucketMergeRequest) (gitprov.MergeOutcome, error) {
	outcome, err := s.ask(ctx, BitbucketMergePath, call, call, ErrBitbucketMerge, ErrBitbucketMergeUnknown)
	if err != nil {
		return "", err
	}
	switch outcome {
	case gitprov.MergeDone, gitprov.MergeAlready:
		return outcome, nil
	case gitprov.MergeStarted:
		return "", fmt.Errorf("%w: Bitbucket is still merging it", ErrBitbucketMergeUnknown)
	}
	return "", fmt.Errorf("%w: Bitbucket's answer was lost", ErrBitbucketMergeUnknown)
}

// SetDraft makes the pull request ready or a draft. After any error, read it
// again: the same call may be repeated.
func (s *ServiceBitbucketMerge) SetDraft(ctx context.Context, call BitbucketMergeRequest, draft bool) error {
	req := BitbucketDraftRequest{BitbucketMergeRequest: call, State: BitbucketStateReady}
	if draft {
		req.State = BitbucketStateDraft
	}
	outcome, err := s.ask(ctx, BitbucketDraftPath, call, req, ErrBitbucketDraft, ErrBitbucketDraft)
	if err == nil && string(outcome) != req.State {
		err = fmt.Errorf("%w: the service's answer is not this call's", ErrBitbucketDraft)
	}
	return err
}

// ask sends body, the whole request of call, to path. no is the error of a write
// that was not made, unknown of one that may have been.
func (s *ServiceBitbucketMerge) ask(ctx context.Context, path string, call BitbucketMergeRequest, request any, no, unknown error) (gitprov.MergeOutcome, error) {
	switch {
	case s.URL == "" || s.IDToken == nil:
		return "", fmt.Errorf("%w: this daemon has no credentials service to ask", no)
	case !repoShape(call.Repository) || call.Number < 1 || !headShape.MatchString(call.HeadSHA) || call.Base == "" || call.Branch == "":
		return "", fmt.Errorf("%w: the call needs a repository, a pull request, its full head, its base and its branch", no)
	}
	if err := checkServiceURL(s.URL, no); err != nil {
		return "", err
	}
	id, err := s.IDToken(ctx)
	if err != nil {
		return "", fmt.Errorf("%w: the daemon's identity token could not be minted: %v", no, err)
	}
	if !printableValue(id) {
		return "", fmt.Errorf("%w: the daemon's identity token is not one header value", no)
	}
	body, err := json.Marshal(request)
	if err != nil {
		return "", fmt.Errorf("%w: the request could not be built", no)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(s.URL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("%w: the request could not be built", no)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+id)
	hc := serviceCallClient(s.HTTP)
	if s.HTTP == nil {
		hc.Timeout = bitbucketMergeTimeout
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: the call to the credentials service failed", unknown)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxMergeAnswerBytes))
	if err != nil {
		return "", fmt.Errorf("%w: the service's answer could not be read", unknown)
	}
	if resp.StatusCode != http.StatusOK {
		// Only the service's own refusal says nothing was written: a front end's
		// 502 or 504 can hide a write that went through.
		if refusalError(data) == "" {
			return "", fmt.Errorf("%w: HTTP %d with no refusal of the service's", unknown, resp.StatusCode)
		}
		return "", fmt.Errorf("%w: the service answered %w%s%s", no, httpjson.NewServiceAnswer(resp.StatusCode, resp.Header, data), refusalCode(data), labelReason(data))
	}
	var ans BitbucketMergeAnswer
	if json.Unmarshal(data, &ans) != nil || ans.Repository != call.Repository || ans.Number != call.Number {
		return "", fmt.Errorf("%w: the service's answer is not this call's", unknown)
	}
	return ans.Outcome, nil
}
