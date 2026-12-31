package credsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"golang.org/x/oauth2"

	"github.com/dimipaun/fugaro/internal/computersession"
)

// PersonTokens lends the tokens of one of the two shared accounts.
type PersonTokens interface {
	// Lend answers an access token of account and, per audience, an ID token that
	// opens that service's front door.
	Lend(ctx context.Context, account string, audiences []string) (access string, expires time.Time, frontDoor map[string]string, err error)
}

// NewPersonTokens lends through IAM Credentials, as the identity ts yields.
func NewPersonTokens(ts oauth2.TokenSource) PersonTokens {
	return personTokens{ts: ts, endpoint: "https://iamcredentials.googleapis.com", client: upstreamClient(&http.Client{Timeout: personTokenTimeout})}
}

const (
	personTokenTimeout = 20 * time.Second
	personTokenBytes   = 64 << 10
)

// personTokenScopes is what the CLI asks of gcloud's login today: the Realtime
// Database takes its own two and not cloud-platform.
var personTokenScopes = []string{
	"https://www.googleapis.com/auth/cloud-platform",
	"https://www.googleapis.com/auth/firebase.database",
	"https://www.googleapis.com/auth/userinfo.email",
}

type personTokens struct {
	ts       oauth2.TokenSource
	endpoint string
	client   *http.Client
}

func (p personTokens) Lend(ctx context.Context, account string, audiences []string) (string, time.Time, map[string]string, error) {
	fail := func(err error) (string, time.Time, map[string]string, error) { return "", time.Time{}, nil, err }
	var lent struct {
		AccessToken string    `json:"accessToken"`
		ExpireTime  time.Time `json:"expireTime"`
	}
	lifetime := strconv.Itoa(int(computersession.AccessTokenLifetime/time.Second)) + "s"
	if err := p.call(ctx, account, "generateAccessToken", map[string]any{"scope": personTokenScopes, "lifetime": lifetime}, &lent); err != nil {
		return fail(err)
	}
	if lent.AccessToken == "" || lent.ExpireTime.IsZero() {
		return fail(errors.New("credsvc: generateAccessToken answered without a token or its expiry"))
	}
	frontDoor := make(map[string]string, len(audiences))
	for _, audience := range audiences {
		var id struct {
			Token string `json:"token"`
		}
		if err := p.call(ctx, account, "generateIdToken", map[string]any{"audience": audience, "includeEmail": true}, &id); err != nil {
			return fail(err)
		}
		if id.Token == "" {
			return fail(errors.New("credsvc: generateIdToken answered without a token"))
		}
		frontDoor[audience] = id.Token
	}
	return lent.AccessToken, lent.ExpireTime, frontDoor, nil
}

// call is one IAM Credentials request. Its errors carry the method and the status
// and never a body, which may hold a token.
func (p personTokens) call(ctx context.Context, account, method string, body, out any) error {
	own, err := p.ts.Token()
	if err != nil {
		return fmt.Errorf("credsvc: %s: this service's own credential could not be read", method)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	u := p.endpoint + "/v1/projects/-/serviceAccounts/" + url.PathEscape(account) + ":" + method
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("credsvc: %s: the request could not be built", method)
	}
	req.Header.Set("Content-Type", contentTypeJSON)
	req.Header.Set("Authorization", "Bearer "+own.AccessToken)
	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("credsvc: %s for %s: %w", method, account, err)
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, personTokenBytes))
	if err != nil {
		return fmt.Errorf("credsvc: %s for %s: the answer could not be read", method, account)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("credsvc: %s for %s answered HTTP %d", method, account, resp.StatusCode)
	}
	if json.Unmarshal(answer, out) != nil {
		return fmt.Errorf("credsvc: %s for %s answered something that is not JSON", method, account)
	}
	return nil
}
