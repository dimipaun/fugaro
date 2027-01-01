package personsession

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/dimipaun/fugaro/internal/computersession"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// Transport carries every call to the sign-in service and to Identity Toolkit.
// Tests replace it; nil is Go's own.
var Transport http.RoundTripper

var retryAfter = time.Second

const (
	callTimeout = 30 * time.Second
	answerMax   = 1 << 20
	// personHeader is creds.PersonIdentityHeader.
	personHeader = "X-Fugaro-Person-Identity"
	identityURL  = "https://identitytoolkit.googleapis.com/v1/accounts:signInWithCustomToken"
)

// ErrSignInAgain is a session that ended: only a new sign-in helps.
var ErrSignInAgain = errors.New("the session is over")

// Refusal is the service's own no.
type Refusal struct {
	Code    computersession.Code
	Message string
}

func (r *Refusal) Error() string {
	switch r.Code {
	case computersession.CodeSignInAgain:
		return "the session is over: run fugaro login"
	case computersession.CodeNotAMember:
		return "you are not on this project: ask an admin to run fugaro invite with your address"
	case computersession.CodeRepoRoleOnly:
		return "your role covers only some repositories, and signing in needs one for the whole project: ask an admin"
	case computersession.CodeNeedsLink:
		return "this sign-in needs an admin's link: ask for one, then run fugaro login with it"
	case computersession.CodeStrictNeedsLink:
		return "this project needs an admin's link for every new computer: ask for one, then run fugaro login with it"
	case computersession.CodeInviteVoid:
		return "this link no longer works: ask an admin for a new one"
	case computersession.CodeInviteUsed:
		return "this link has already signed in a computer: ask an admin for a new one"
	case computersession.CodeInviteExpired:
		return "this link has expired: ask an admin for a new one"
	case computersession.CodeInviteWrongAccount:
		return "this link is for another Google account: sign in with the address it was sent to"
	case computersession.CodeGoogleOnly:
		return "only a Google account can sign in: run fugaro login again and choose Google"
	}
	if r.Message == "" {
		return "the sign-in service refused"
	}
	return "the sign-in service refused: " + safetext.Field(r.Message)
}

// Is makes the refusals that end a held session ErrSignInAgain.
func (r *Refusal) Is(target error) bool {
	return target == ErrSignInAgain &&
		(r.Code == computersession.CodeSignInAgain || r.Code == computersession.CodeNotAMember || r.Code == computersession.CodeRepoRoleOnly)
}

func httpClient() *http.Client {
	return &http.Client{
		Transport: Transport, Timeout: callTimeout,
		// A followed redirect would carry the body's token to another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// post makes one call. proof is the person's Google ID token, or "".
func post(ctx context.Context, endpoint, route, proof string, in, out any) error {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New("the sign-in service's address is not an https URL")
	}
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+route, bytes.NewReader(body))
	if err != nil {
		return errors.New("the sign-in service's address is not one this computer can call")
	}
	req.Header.Set("Content-Type", "application/json")
	if proof != "" {
		req.Header.Set(personHeader, proof)
	}
	host := safetext.Field(u.Host)
	resp, err := httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("the sign-in service %s could not be reached: %w", host, bare(err))
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, answerMax))
	if err != nil {
		return fmt.Errorf("the sign-in service's answer could not be read: %w", err)
	}
	if resp.StatusCode == http.StatusOK {
		if json.Unmarshal(data, out) != nil {
			return fmt.Errorf("the sign-in service %s gave an answer this release cannot read", host)
		}
		return nil
	}
	var e computersession.Error
	// A 5xx or a 429 says nothing about the person, whatever its body says.
	if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests &&
		json.Unmarshal(data, &e) == nil && (e.Code != "" || e.Message != "") {
		return &Refusal{Code: e.Code, Message: e.Message}
	}
	failed := fmt.Errorf("the sign-in service %s answered %d: try again", host, resp.StatusCode)
	if resp.StatusCode == http.StatusServiceUnavailable {
		if json.Unmarshal(data, &e) == nil && e.Message != "" {
			failed = errors.New(safetext.Field(e.Message))
		}
		return &unavailable{failed}
	}
	return failed
}

// unavailable is a 503, which the service answers for a fault of its own.
type unavailable struct{ error }

// bare is a failed call without its URL, which may hold the API key.
func bare(err error) error {
	if ue := (*url.Error)(nil); errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

func sign(key ed25519.PrivateKey, purpose, refreshToken string) string {
	return base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, computersession.SignatureMessage(purpose, refreshToken)))
}

func postRefresh(ctx context.Context, r record) (computersession.Tokens, error) {
	in := computersession.RefreshRequest{
		RefreshToken: r.RefreshToken, Signature: sign(r.device(), computersession.PurposeRefresh, r.RefreshToken),
	}
	var out computersession.Tokens
	err := post(ctx, r.Endpoint, computersession.RouteRefresh, "", in, &out)
	// The same token is taken again, so one more try is safe.
	if down := (*unavailable)(nil); errors.As(err, &down) {
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(retryAfter):
		}
		err = post(ctx, r.Endpoint, computersession.RouteRefresh, "", in, &out)
	}
	return out, err
}

func postLogout(ctx context.Context, r record) error {
	return post(ctx, r.Endpoint, computersession.RouteLogout, "", computersession.LogoutRequest{
		RefreshToken: r.RefreshToken, Signature: sign(r.device(), computersession.PurposeLogout, r.RefreshToken),
	}, &computersession.LogoutResponse{})
}

// exchange turns the custom token into the Firebase ID token that names the
// person. Firebase's refresh token is dropped: it would outlive the roster.
func exchange(ctx context.Context, apiKey, custom string) (string, time.Time, error) {
	fail := func(why string) (string, time.Time, error) {
		return "", time.Time{}, fmt.Errorf("the project's Firebase did not confirm who you are (%s): try again", why)
	}
	body, err := json.Marshal(map[string]any{"token": custom, "returnSecureToken": true})
	if err != nil {
		return "", time.Time{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, identityURL+"?key="+url.QueryEscape(apiKey), bytes.NewReader(body))
	if err != nil {
		return "", time.Time{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	asked := now()
	resp, err := httpClient().Do(req)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("the project's Firebase could not be reached: %w", bare(err))
	}
	defer resp.Body.Close()
	var out struct {
		IDToken   string `json:"idToken"`
		ExpiresIn string `json:"expiresIn"`
	}
	if resp.StatusCode != http.StatusOK {
		return fail(fmt.Sprintf("it answered %d", resp.StatusCode))
	}
	if json.NewDecoder(io.LimitReader(resp.Body, answerMax)).Decode(&out) != nil || out.IDToken == "" {
		return fail("its answer holds no token")
	}
	secs, err := strconv.Atoi(out.ExpiresIn)
	if err != nil || secs < 1 || secs > 24*3600 {
		return fail("its token has no usable lifetime")
	}
	return out.IDToken, asked.Add(time.Duration(secs) * time.Second), nil
}
