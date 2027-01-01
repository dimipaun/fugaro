package github

// The GitHub read mint's client half: a PERSON asks the credentials service for
// a read-only GitHub installation token, and the provider the coordinator opens
// on that repository reads with it.
//
// It is the same shape as the run's service mint (apptoken.go's ServiceTokens)
// with the differences that are the whole of a person's read:
//
//   - the caller is a PERSON, so the token it presents is their own Google ID
//     token and there is no run identity header at all. The service verifies
//     that token's email against its own list of the installation's people and
//     mints for the person; there is no second identity to send and none is
//     sent.
//   - the body names ONE REPOSITORY, because the token is scoped to it: a
//     person reads one repository at a time, and the service resolves the
//     repository through the installation's own inventory and refuses one it
//     does not hold. The answer echoes the repository back, which is what this
//     client checks before it uses the token.
//   - the permissions are the service's own: its github read mint asks GitHub
//     with github.PersonReadTokenPermissions (contents, pull_requests and
//     metadata, all read). This client asks for none, because there is no field to ask in.
//
// The App ID travels in the body, and it is the one field of this contract that
// is neither the repository nor an identity. It is not a secret -- the platform
// passes the same number to a job as FUGARO_GITHUB_APP_ID -- and it is the one
// thing a GitHub App mint is signed as. It is OPTIONAL here: a call that names
// one is minted as it, which is what a caller holding the project's own
// recorded value (localcfg.Repo.GitHubAppID) still sends, and a call that names
// none is minted as the App ID the credentials service records for the
// repository (credsvc's Config.RepoAppIDs). The second is why a machine with no
// configuration for the repository can read its Dockerfile at all.
//
// The API root is not this file's business and must never become so: the mint
// is signed at the service, and the token this returns is the installation's.
// The only thing standing between it and an API root somebody overrode is that
// this code sends nothing to GitHub at all.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/googlecred"
)

// ServiceReadPath is where the credentials service mints a read-only GitHub
// installation token for a person. It is spelled here rather than imported
// because this package cannot import internal/credsvc -- credsvc imports this
// one -- and internal/credsvc's own route list holds every one of these to the
// service's spelling, so the two cannot drift.
const ServiceReadPath = "/v1/github/read-token"

// serviceReadRequest is a read mint's body and serviceReadAnswer is the
// service's answer: the one repository the token is asked for and the App ID
// the mint is signed as, and the token, its life and the repository it was
// minted for.
type serviceReadRequest struct {
	Repository string `json:"repository"`
	AppID      string `json:"app_id,omitempty"`
}

type serviceReadAnswer struct {
	Token      string    `json:"token"`
	ExpiresAt  time.Time `json:"expires_at"`
	Repository string    `json:"repository"`
	AppSlug    string    `json:"app_slug"`
}

// The read mint's own refusals, in the shape the run's mint already has: one
// for the service refusing or failing, and one for this caller's own inability
// to present what a read mint is verified by.
var (
	// ErrServiceRead is the credentials service refusing a read mint, or the
	// call to it failing. A read halts on it: the person's machine holds no
	// GitHub App key of its own to fall back to.
	ErrServiceRead = errors.New("github: the credentials service did not mint a read token")
	// ErrServiceReadIdentity is this caller's inability to present what a read
	// mint is verified by -- the service's URL, the repository and a Google ID
	// token for it. It is a fact about how the command was run (no installation
	// is configured for it, or its identity is not available) and never about
	// the service. The App ID is deliberately not one of them: a call that names
	// none is minted as the one the service records for the repository.
	ErrServiceReadIdentity = errors.New("github: a read mint needs the credentials service's URL, the repository and the caller's own identity")
)

// ServiceReadTokens is where a person's GitHub token comes from when the
// installation's credentials service holds the App key: the service mints it,
// and the machine that reads holds no App key at all.
//
// It is a gitprov.TokenSource, and deliberately shaped like the run's service
// mint: the same cache and the same rule about minValid, because a mint is an
// act the service AUDITS and a token thrown away per call would be a line per
// API call. An installation token lives an hour and the provider asks for a
// build's worth of validity, so the cache is what keeps one mint per read
// rather than one per request.
//
// URL, Repository, AppID and IDToken are required, and a missing one is a
// refusal (ErrServiceReadIdentity) rather than a call the service would answer
// with less.
type ServiceReadTokens struct {
	// URL is the credentials service's base URL, from the installation's
	// published credentials_service block.
	URL string
	// Repository is the repository the token is asked for, in the
	// installation's own spelling ("owner/name"). The service resolves it
	// through its inventory rather than trusting this string, and the answer
	// names it back for this client to check.
	Repository string
	// AppID is the App the mint is signed as, from the project's own recorded
	// value (localcfg.Repo.GitHubAppID), and it may be EMPTY: the call then
	// names none and the service signs as the App ID the project records for the
	// repository. It is not a secret.
	AppID string
	// IDToken mints the caller's own Google ID token for URL, which is what the
	// service verifies a person by. It is called on every mint and never cached
	// here: a Google ID token lives an hour, and a read is one call.
	IDToken func(ctx context.Context) (string, error)
	// AlternateIDToken mints the caller's identity the other way, and it exists
	// for one answer: a credentials service deployed before the person's ADC
	// audience existed refuses the token IDToken mints with its identity refusal,
	// and this client asks the service once more with this token (mint). It is
	// not guaranteed to be the same account as IDToken's — the ADC and gcloud
	// logins are separate — only a second identity of the person who ran the
	// command. Nil means there is no second way to mint one, and a refusal is
	// then the whole answer.
	AlternateIDToken func(ctx context.Context) (string, error)
	// HTTP is the client the call is made with; nil means this package's own
	// hardened one (serviceMintClient: no redirects, no jar, no compression, a
	// bounded timeout).
	HTTP *http.Client
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	mu      sync.Mutex
	token   string
	expires time.Time
	slug    string
}

// AppSlug is the App's name as the last mint answered it, "" where it named none.
func (s *ServiceReadTokens) AppSlug() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.slug
}

// ServiceReadTokens is the TokenSource a provider installs (gitprov.TokenSource)
// when the installation's service mints a person's read, and it is a
// gitprov.TokenHolder so that the reader above can redact the token out of a
// host's echo of it: the token never passes through the reader's hands, so the
// holder is the only thing that knows it.
var (
	_ gitprov.TokenSource = (*ServiceReadTokens)(nil)
	_ gitprov.TokenHolder = (*ServiceReadTokens)(nil)
)

// HeldToken is the token this source last minted, or "" before the first mint.
// It is read under the same lock Token mints under, because the provider's
// calls and the reader's failure path are different goroutines.
func (s *ServiceReadTokens) HeldToken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token
}

func (s *ServiceReadTokens) now() time.Time {
	if s.Now == nil {
		return time.Now()
	}
	return s.Now()
}

// Repo is this client for one repository: the same service, the same identity,
// the same App and a fresh cache, because a token minted for one repository
// must never be handed to a read of another. The service mints for ONE
// repository per call and the answer names it, so the fields this sets are what
// the call carries and what the answer is checked against.
//
// It is a constructor rather than fields a caller sets, so a caller cannot
// leave the repository empty or carry one repository's cache into another's
// read. An EMPTY appID is allowed and means this client names none, which is
// what a caller with no configuration of its own for the repository sends.
func (s *ServiceReadTokens) Repo(repo, appID string) *ServiceReadTokens {
	return &ServiceReadTokens{
		URL:              s.URL,
		Repository:       repo,
		AppID:            appID,
		IDToken:          s.IDToken,
		AlternateIDToken: s.AlternateIDToken,
		HTTP:             s.HTTP,
		Now:              s.Now,
	}
}

// Token returns a read token valid for at least minValid, minting one at the
// service when the cached token would expire sooner.
//
// The whole check-then-mint runs under the lock, as ServiceTokens does: the API
// calls of one read reach Token at once, and a mint the service AUDITS must not
// happen once per caller.
func (s *ServiceReadTokens) Token(ctx context.Context, minValid time.Duration) (string, time.Time, error) {
	return s.tokenAt(ctx, ServiceReadPath, minValid)
}

// tokenAt is Token at one of the read mint's two routes.
func (s *ServiceReadTokens) tokenAt(ctx context.Context, path string, minValid time.Duration) (string, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != "" && s.expires.Sub(s.now()) >= minValid {
		return s.token, s.expires, nil
	}
	tok, exp, err := s.mint(ctx, path, minValid)
	if err != nil {
		return "", time.Time{}, err
	}
	s.token, s.expires = tok, exp
	return s.token, s.expires, nil
}

// mint makes one read mint call and returns its token.
//
// Nothing here can put a value in an error: the identity and the token are
// never formatted into one, and the service's answer is read for the status,
// the error code and the refusal's own class and upstream status -- three
// bounded words of this contract, which is what a command prints when the mint
// fails (serviceReadRefused). The MESSAGE beside them is the service's text --
// written for an operator's log and not for a command's output, and an answer's
// body is another writer's to fill -- so it is dropped rather than relayed,
// exactly as ServiceTokens drops it.
func (s *ServiceReadTokens) mint(ctx context.Context, path string, minValid time.Duration) (string, time.Time, error) {
	if s.URL == "" || s.Repository == "" || s.IDToken == nil {
		return "", time.Time{}, fmt.Errorf("%w: this command has no credentials service to mint at", ErrServiceReadIdentity)
	}
	// The URL is checked before anything is sent to it: a read mint presents
	// the caller's own Google ID token, which is a bearer credential, and over
	// plain http it would travel in cleartext.
	if err := checkServiceURL(s.URL); err != nil {
		return "", time.Time{}, err
	}
	body, err := json.Marshal(serviceReadRequest{Repository: s.Repository, AppID: s.AppID})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("%w: the read mint's request could not be built", ErrServiceRead)
	}
	id, status, data, err := s.identifyAndAsk(ctx, path, body)
	if err != nil {
		return "", time.Time{}, err
	}
	// A service deployed before the person's ADC audience existed answers the
	// token ADC minted with its own identity refusal (403), and Cloud Run's IAM
	// front door answers a token whose audience it does not recognise with 401
	// before the service sees it. Either way the person's identity is asked for
	// the other way — AlternateIDToken, which internal/cli's person mint answers
	// with the gcloud token — and the read is asked again with it, so an
	// installation one release behind serves the read instead of stranding the
	// person. Only those two statuses, only once, and only when there is a
	// second identity to present: a service that means its refusal still
	// refuses, and a second ask that fails leaves the first answer standing.
	if (status == http.StatusForbidden || status == http.StatusUnauthorized) && s.AlternateIDToken != nil {
		if again, aerr := s.AlternateIDToken(ctx); aerr == nil && printableValue(again) && again != id {
			if s2, d2, serr := s.ask(ctx, path, body, again); serr == nil {
				status, data = s2, d2
			}
		}
	}
	if status != http.StatusOK {
		return "", time.Time{}, fmt.Errorf("%w: the service answered %w%s", ErrServiceRead, httpjson.NewServiceAnswer(status, nil, data), serviceReadRefused(data))
	}
	var ans serviceReadAnswer
	if err := json.Unmarshal(data, &ans); err != nil {
		return "", time.Time{}, fmt.Errorf("%w: the service's answer is not a read mint's", ErrServiceRead)
	}
	if ans.Token == "" {
		return "", time.Time{}, fmt.Errorf("%w: the service's answer carries no token", ErrServiceRead)
	}
	// The answer names the repository it was minted for, and this is what makes
	// that field load-bearing: a token minted for another repository is one this
	// read must not use, and the only way a caller can know it is the one it
	// asked for is that the service said so and this checked it.
	if ans.Repository != s.Repository {
		return "", time.Time{}, fmt.Errorf("%w: the service's answer names another repository than the one this read asked for", ErrServiceRead)
	}
	if ans.ExpiresAt.Sub(s.now()) < minValid {
		return "", time.Time{}, fmt.Errorf("%w: the token the service minted expires too soon to satisfy the requested %s validity", ErrServiceRead, minValid)
	}
	s.slug = ans.AppSlug // under Token's lock
	return ans.Token, ans.ExpiresAt, nil
}

// identifyAndAsk asks for the caller's identity token and makes one read mint
// call with it, returning the token it used so a refusal can be answered with a
// second identity.
func (s *ServiceReadTokens) identifyAndAsk(ctx context.Context, path string, body []byte) (string, int, []byte, error) {
	id, err := s.IDToken(ctx)
	if err != nil {
		return "", 0, nil, fmt.Errorf("%w: the caller's identity token could not be minted: %w", ErrServiceReadIdentity, err)
	}
	if !printableValue(id) {
		return "", 0, nil, fmt.Errorf("%w: the caller's identity token is not one header value", ErrServiceReadIdentity)
	}
	status, data, err := s.ask(ctx, path, body, id)
	if err != nil {
		return "", 0, nil, err
	}
	return id, status, data, nil
}

// serviceReadRefused is a refused answer as this client prints it: the service's
// error code, and the refusal's own class and upstream status when it carries
// them -- ", refused: state_unavailable (upstream, answered 401)".
//
// It is the read mint's own reader and not apptoken.go's refusalCode, which the
// run's mint keeps: this is the one refusal a PERSON reads, and 503 with nothing
// beside it is what told the owner of a read that failed "did not mint a read
// token" and no more. The class is what a caller acts on (the service's own
// state, or the host it called), and the number is how that host answered --
// which is how a project whose recorded App ID GitHub refuses is told from a
// service that cannot read its bundle.
//
// Both are held to the shape this contract writes -- a bounded lower-case word
// and an HTTP status -- and a word outside it is dropped with the rest of an
// answer this code did not write. The message beside them is never read at all:
// it is another writer's sentence, an answer's body is that writer's to fill,
// and the one thing that must not reach a command's output through it is a
// value.
func serviceReadRefused(data []byte) string {
	var refusal struct {
		Error          string `json:"error"`
		Class          string `json:"class"`
		UpstreamStatus int    `json:"upstream_status"`
	}
	if json.Unmarshal(data, &refusal) != nil || !serviceErrorCode.MatchString(refusal.Error) {
		return ""
	}
	out := ", refused: " + refusal.Error
	// The class is a word of the service's own closed set and this client cannot
	// name the set -- credsvc imports this package and never the other way round
	// -- so it prints the word as the service spelled it, held to the one shape
	// every code and class of that contract has.
	class := ""
	if serviceErrorCode.MatchString(refusal.Class) {
		class = refusal.Class
	}
	switch {
	case class != "" && refusal.UpstreamStatus >= 100 && refusal.UpstreamStatus <= 599:
		return out + " (" + class + ", answered " + strconv.Itoa(refusal.UpstreamStatus) + ")"
	case class != "":
		return out + " (" + class + ")"
	}
	return out
}

// ask makes one read mint call presenting one identity token and reads its
// answer back, bounded. Nothing but the status, the error code and the
// refusal's class and upstream status leave here, so no token and no message of
// the service reaches a caller.
func (s *ServiceReadTokens) ask(ctx context.Context, path string, body []byte, id string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(s.URL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, fmt.Errorf("%w: the read mint's request could not be built", ErrServiceRead)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if err := googlecred.Authorize(req, id); err != nil {
		return 0, nil, fmt.Errorf("%w: %w", ErrServiceRead, err)
	}
	resp, err := serviceMintClient(s.HTTP).Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %w: run fugaro doctor", ErrServiceRead, httpjson.Unreachable(ctx))
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxServiceAnswerBytes+1))
	if err != nil {
		return 0, nil, fmt.Errorf("%w: the service's answer could not be read", ErrServiceRead)
	}
	if len(data) > maxServiceAnswerBytes {
		return 0, nil, fmt.Errorf("%w: the service's answer is larger than a read mint's", ErrServiceRead)
	}
	return resp.StatusCode, data, nil
}
