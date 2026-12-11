package creds

// The settle mint's client (G10b, D3910): the call `coordinator settle` makes
// for the settle-only token its pull requests are written with. It presents the
// coordinator's own Google ID token for the service's URL and nothing else; the
// request and the answer are the service's own (credsvc/settlemint.go).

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
	"time"
)

// SettleMintPath is the path the settle token is asked for on, spelled as the
// service spells it (credsvc.SettleMintPath).
const SettleMintPath = "/v1/github/settle-token"

// ErrSettleMint is the service refusing, or the call to it failing.
var ErrSettleMint = errors.New("creds: the credentials service did not mint a settle token")

// SettleMember is one pull request of the change set and the head it must be at.
type SettleMember struct {
	Repository string `json:"repository"`
	Number     int    `json:"number"`
	HeadSHA    string `json:"head_sha"`
}

type settleMintRequest struct {
	ChangeSet string         `json:"change_set"`
	Members   []SettleMember `json:"members"`
	AppID     string         `json:"app_id,omitempty"`
}

type settleMintAnswer struct {
	Token        string    `json:"token"`
	ExpiresAt    time.Time `json:"expires_at"`
	Repositories []string  `json:"repositories"`
}

// SettleToken is one settle token and the repositories it covers.
type SettleToken struct {
	Token        string
	ExpiresAt    time.Time
	Repositories []string
}

// ServiceSettleMint is the settle mint reached over HTTP at the installation's
// credentials service.
type ServiceSettleMint struct {
	// URL is the credentials service's base URL.
	URL string
	// AppID is optional: the service answers from the project's record without it.
	AppID string
	// HTTP is the client the call is made with; nil means this package's own.
	HTTP *http.Client
	// IDToken mints the coordinator's Google ID token for URL, on every call.
	IDToken func(ctx context.Context) (string, error)
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// MintSettle asks for the token covering members, all under one owner, and
// returns it only if the service minted one for exactly those repositories.
func (m *ServiceSettleMint) MintSettle(ctx context.Context, changeSet string, members []SettleMember) (SettleToken, error) {
	if m.URL == "" || m.IDToken == nil {
		return SettleToken{}, fmt.Errorf("%w: there is no credentials service to ask", ErrSettleMint)
	}
	if changeSet == "" || len(members) == 0 {
		return SettleToken{}, fmt.Errorf("%w: the call names no change set or no member", ErrSettleMint)
	}
	for _, mem := range members {
		if !repoShape(mem.Repository) || mem.Number < 1 || !headShape.MatchString(mem.HeadSHA) {
			return SettleToken{}, fmt.Errorf("%w: a member names no repository, pull request or head commit", ErrSettleMint)
		}
	}
	if err := checkServiceURL(m.URL, ErrSettleMint); err != nil {
		return SettleToken{}, err
	}
	id, err := m.IDToken(ctx)
	if err != nil {
		return SettleToken{}, fmt.Errorf("%w: the identity token could not be minted: %v", ErrSettleMint, err)
	}
	if !printableValue(id) {
		return SettleToken{}, fmt.Errorf("%w: the identity token is not one header value", ErrSettleMint)
	}
	body, err := json.Marshal(settleMintRequest{ChangeSet: changeSet, Members: members, AppID: m.AppID})
	if err != nil {
		return SettleToken{}, fmt.Errorf("%w: the request could not be built", ErrSettleMint)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(m.URL, "/")+SettleMintPath, bytes.NewReader(body))
	if err != nil {
		return SettleToken{}, fmt.Errorf("%w: the request could not be built", ErrSettleMint)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+id)
	resp, err := serviceCallClient(m.HTTP).Do(req)
	if err != nil {
		return SettleToken{}, fmt.Errorf("%w: the credentials service could not be reached", ErrSettleMint)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxMergeAnswerBytes+1))
	if err != nil || len(data) > maxMergeAnswerBytes {
		return SettleToken{}, fmt.Errorf("%w: the service's answer could not be read", ErrSettleMint)
	}
	if resp.StatusCode != http.StatusOK {
		return SettleToken{}, fmt.Errorf("%w: the service answered %d%s", ErrSettleMint, resp.StatusCode, refusalCode(data))
	}
	var ans settleMintAnswer
	if err := json.Unmarshal(data, &ans); err != nil || ans.Token == "" {
		return SettleToken{}, fmt.Errorf("%w: the service's answer carries no token", ErrSettleMint)
	}
	want := make([]string, len(members))
	for i, mem := range members {
		want[i] = mem.Repository
	}
	if !slices.Equal(ans.Repositories, want) {
		return SettleToken{}, fmt.Errorf("%w: the service's answer is for other repositories", ErrSettleMint)
	}
	now := time.Now
	if m.Now != nil {
		now = m.Now
	}
	if !ans.ExpiresAt.After(now()) {
		return SettleToken{}, fmt.Errorf("%w: the token the service minted has expired", ErrSettleMint)
	}
	return SettleToken{Token: ans.Token, ExpiresAt: ans.ExpiresAt, Repositories: ans.Repositories}, nil
}
