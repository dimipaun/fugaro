package cli

// A person's own Google ID token: the identity every command a person runs
// presents to the installation's credentials service (A3, D902), which verifies
// it against the installation's own people list and mints a read-only GitHub
// installation token for one repository. The launcher holds no App key
// (spec.md §5).
//
// ONE mint serves every caller — the launch with no checkout (personIDToken),
// the read mint and the launcher's asks (serviceReadIdentity, slipIdentity,
// launchIdentity), a workspace's grant (personGrantIdentity) and the
// coordinator's own person calls (ee/coordinator/cli's coordinatorPersonIdentity,
// which delegates here: that package imports this one and never the reverse,
// internal/eeboundary's boundary test, reconciliation F13). What a caller
// differs in is the `what` a refusal is written for.
//
// It mints from the person's Application Default Credentials first, and falls
// back to `gcloud auth print-identity-token` — which resolves gcloud's own
// LOGIN and never the ADC — for every machine the exchange cannot serve
// (personIdentity). The process seams are this package's own for gcloud
// (reviewverify.go's reviewGcloud*): a second way to run one would be a second
// place a child process's words could reach an error about a credential.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcloudexec"
	"github.com/dimipaun/fugaro/internal/googlecred"
)

// personIdentityArgs is the argv the mint is run with: the account is the
// person's own (no --account), and --quiet is passed so that nothing gcloud
// would ask can hold a read.
//
// The flags are not constants, and they are properties of the ACCOUNT rather
// than preferences. gcloud refuses --audiences outright for a user account
// ("Invalid account type for --audiences. Requires valid service account"), so
// a person's own login can only mint the plain token — the one whose audience
// is gcloud's own client id, which is the second audience the credentials
// service's person class admits (credsvc.GcloudAudience). A service account, or
// an identity gcloud is impersonating, keeps the audience form: that token
// names the credentials service's URL, which is what the service's own audience
// check wants (credsvc.AuthConfig.Audience). An IMPERSONATED identity needs
// --include-email as well, and a user account or a logged-in service account
// must not be given it (personGcloudConfig.impersonated): the email claim is
// what the service looks a caller up by, and an impersonated mint's elevation
// call defaults it off. Which of the three the account is comes from gcloud's
// own listing (personGcloudAccount), never from the refusal of an attempted
// mint — that would mean asking for a credential the account cannot have.
func personIdentityArgs(url string, cfg personGcloudConfig) []string {
	args := []string{"auth", "print-identity-token"}
	if cfg.serviceAccount() {
		args = append(args, "--audiences="+url)
	}
	if cfg.impersonated() {
		args = append(args, "--include-email")
	}
	return append(args, "--quiet")
}

// personGcloudConfigArgs reads the ACTIVE account out of gcloud's own
// configuration. `config list` rather than `auth list` because one call answers
// both halves of the question — which account is active, and whether gcloud
// would mint as an account it is impersonating instead — and because it prints
// an empty object rather than failing when nothing is configured, which is the
// state the refusal below names the fix for.
func personGcloudConfigArgs() []string {
	return []string{"config", "list", "--format=json"}
}

// personGcloudConfig is the part of that listing this mint reads. Both fields
// are gcloud's own statement about the credential it would mint with, and it is
// the address that decides the argv: a user account is what cannot take
// --audiences.
type personGcloudConfig struct {
	Core struct {
		Account string `json:"account"`
	} `json:"core"`
	Auth struct {
		ImpersonateServiceAccount string `json:"impersonate_service_account"`
	} `json:"auth"`
}

// serviceAccount reports whether gcloud would mint as a service account:
// either the active account is one or gcloud is impersonating one.
func (c personGcloudConfig) serviceAccount() bool {
	return c.impersonated() ||
		strings.HasSuffix(strings.ToLower(c.Core.Account), ".gserviceaccount.com")
}

// impersonated reports whether gcloud would mint as an account it is
// IMPERSONATING rather than as the one logged in, and it is the argv's other
// half (personIdentityArgs).
func (c personGcloudConfig) impersonated() bool {
	return c.Auth.ImpersonateServiceAccount != ""
}

// loggedIn reports whether gcloud names a credential to mint with at all.
func (c personGcloudConfig) loggedIn() bool {
	return c.Core.Account != "" || c.Auth.ImpersonateServiceAccount != ""
}

// personGcloudAccount runs the listing. A listing that cannot be read is not
// distinguished from one that names nothing: both mean this machine has no
// credential to mint the person's token with, and both take the same refusal.
func personGcloudAccount(ctx context.Context) (personGcloudConfig, error) {
	out, err := reviewGcloudRun(ctx, personGcloudConfigArgs()...)
	if err != nil {
		return personGcloudConfig{}, err
	}
	var cfg personGcloudConfig
	if err := json.Unmarshal(out, &cfg); err != nil {
		return personGcloudConfig{}, err
	}
	return cfg, nil
}

// personMint is one person's own Google ID token for the installation's
// credentials service at a URL: the identity that service's person class
// verifies, and the same credential every other command a person runs reaches
// the project with.
type personMint struct {
	// Token is the token to present.
	Token string
	// Gcloud mints the token this path presented before a person's Application
	// Default Credentials could (personGcloudIdentity), and it is nil when
	// Token already came from gcloud.
	//
	// It is the version skew and nothing else: a service deployed before the
	// ADC audience was added refuses the token ADC mints (`credsvc: the
	// caller's ID token is for another audience`), and CLAUDE.md's rule that a
	// writer never judges a reader's release means this release names no
	// version and refuses nothing — it presents the token that service does
	// admit, once, and the person is asked to run nothing.
	Gcloud func(ctx context.Context) (string, error)
}

// personIdentity mints the caller's own Google ID token for the installation's
// credentials service at url, from the person's own credentials. It is the ONE
// person mint: the launch outside a repository's checkout (personIDToken), the
// read mint and the launcher's asks (serviceReadIdentity, slipIdentity,
// launchIdentity), a workspace's grant (personGrantIdentity) and the
// coordinator's own person calls (ee/coordinator/cli) all reach the service
// with what this answers, and what each of them differs in is the `what` a
// refusal is written for.
//
// It mints from the person's APPLICATION DEFAULT CREDENTIALS first, because
// those are what a person's other commands reach Google with and they are
// refreshed on their own: a gcloud LOGIN and an ADC expire separately, so a
// machine whose Workspace session was re-authenticated holds fresh ADC and an
// expired gcloud login, and a mint that read the login would send the person
// through `gcloud auth login` every day. `gcloud auth
// print-identity-token` resolves the LOGIN and not the ADC (verified
// 2026-11-30: with fresh ADC and an expired login it fails with
// "Reauthentication failed"), which is what this changes.
//
// The exchange is the ADC file's own refresh token, and the audience of the
// ID token it answers is the ADC client's id and not this service's URL
// (credsvc.ADCAudience, which the two people classes admit). A machine with no
// ADC, and one whose ADC is a service account's, an impersonated account's or
// an external account's, take the gcloud mint instead — that is the old path
// word for word, its argv is chosen from the account gcloud would mint as, and
// nothing that worked before stops working.
//
// It is also where the address is checked, when a published config named it
// (checkSharedAddress): every person token starts here, so none leaves for an
// address that is not the installation's own.
func personIdentity(ctx context.Context, url, what string) (personMint, error) {
	if err := checkTokenProjects(); err != nil {
		return personMint{}, err
	}
	if err := checkSharedAddress(ctx, url); err != nil {
		return personMint{}, err
	}
	cctx, cancel := context.WithTimeout(ctx, reviewIdentityTimeout)
	defer cancel()
	if s := googlecred.For(url); s != nil && !signingIn(ctx) {
		return sessionMint(cctx, s, url, what)
	}
	if doc := personADCDocument(); len(doc) != 0 {
		if tok, ok := personADCExchange(cctx, doc); ok {
			return personMint{Token: tok, Gcloud: func(ctx context.Context) (string, error) {
				// The fallback is bounded exactly as the direct path is: it runs
				// gcloud, and a child that never answers must not hold the call
				// that presented the first token.
				gctx, cancel := context.WithTimeout(ctx, reviewIdentityTimeout)
				defer cancel()
				return personGcloudIdentity(gctx, url, what)
			}}, nil
		}
	}
	tok, err := personGcloudIdentity(cctx, url, what)
	if err != nil {
		return personMint{}, err
	}
	return personMint{Token: tok}, nil
}

// personGcloudIdentity mints the person's token with `gcloud auth
// print-identity-token`: the fallback, and the whole of what this mint was
// before ADC could answer.
//
// The argv depends on the account gcloud would mint as (personIdentityArgs): a
// person's own user account mints the plain token — gcloud refuses
// --audiences outright for one ("Invalid account type for --audiences.
// Requires valid service account"), and the audience it does mint, gcloud's own
// client id, is the second one the people classes admit — while a service
// account, or an identity gcloud is impersonating, mints for this service's own
// URL. Which of the two it is comes from gcloud's own listing
// (personGcloudAccount), never from the refusal of an attempted mint.
//
// An expired login is its own refusal (gcloudReauthRefusal). Every other one
// names the fix that answers ALL of them, which is the ADC login:
// it is what the mint reads first, and a person who runs it needs no gcloud
// login at all. No refusal carries a value: the token is a credential, and
// gcloud's own words are another writer's.
func personGcloudIdentity(ctx context.Context, url, what string) (string, error) {
	if err := mintEnded(ctx, what); err != nil {
		return "", err
	}
	expired, _ := ctx.Value(gcloudReauthKey{}).(*atomic.Bool)
	if expired != nil && expired.Load() {
		return "", gcloudReauthRefusal(expired)
	}
	if _, err := reviewGcloudLookPath(reviewGcloudBin); err != nil {
		return "", userErr("%s with a Google ID token, and %s is not on PATH: install the Google Cloud CLI, then run `%s auth application-default login`", what, reviewGcloudBin, reviewGcloudBin)
	}
	cfg, err := personGcloudAccount(ctx)
	if errors.Is(err, gcloudexec.ErrReauth) {
		return "", gcloudReauthRefusal(expired)
	}
	if ended := mintEnded(ctx, what); err != nil && ended != nil {
		return "", ended
	}
	if err == nil && !cfg.loggedIn() {
		err = errors.New("gcloud names no active account")
	}
	if err != nil {
		return "", userErr("%s with a Google ID token, and this machine has no Google account: run `%s auth application-default login`", what, reviewGcloudBin)
	}
	out, err := reviewGcloudRun(ctx, personIdentityArgs(url, cfg)...)
	if errors.Is(err, gcloudexec.ErrReauth) {
		return "", gcloudReauthRefusal(expired)
	}
	if ended := mintEnded(ctx, what); err != nil && ended != nil {
		return "", ended
	}
	if err != nil {
		return "", userErr("%s with a Google ID token, and it could not be minted: run `%s auth application-default login`", what, reviewGcloudBin)
	}
	tok := strings.TrimSpace(string(out))
	if tok == "" || len(tok) > reviewIdentityMaxBytes || !reviewPrintableToken(tok) {
		return "", userErr("%s with a Google ID token, and %s gave no usable identity token: run `%s auth application-default login`", what, reviewGcloudBin, reviewGcloudBin)
	}
	return tok, nil
}

// mintEnded is the answer for a mint whose context was cancelled or ran out:
// that says nothing about the login, so it names none.
func mintEnded(ctx context.Context, what string) error {
	if ctx.Err() == nil {
		return nil
	}
	return remote(fmt.Errorf("%s with a Google ID token, and the request for it ended: %w", what, ctx.Err()))
}

type gcloudReauthKey struct{}

// withGcloudReauthMemo remembers an expired gcloud login for one `fugaro
// update`. A long-lived process installs none, so its next mint tries again.
func withGcloudReauthMemo(ctx context.Context) context.Context {
	return context.WithValue(ctx, gcloudReauthKey{}, new(atomic.Bool))
}

// isUpdateRun reports whether ctx is one `fugaro update`'s, which is the one
// command that installs the memo.
func isUpdateRun(ctx context.Context) bool {
	return ctx.Value(gcloudReauthKey{}) != nil
}

// gcloudReauthRefusal is the refusal for an expired gcloud login, and records
// it in the run's memo when there is one. Only `fugaro update` has one.
func gcloudReauthRefusal(memo *atomic.Bool) error {
	again := "run the command"
	if memo != nil {
		memo.Store(true)
		again = "fugaro update"
	}
	return userErr("%w: run %s auth login, then %s again", gcloudexec.ErrReauth, reviewGcloudBin, again)
}

// personMintTokens adapts a person mint to the two identity functions a
// credentials service client asks for: the token to present, and the alternate
// to present when the service refuses it (personMint.Gcloud). A read mint asks
// the second one after the service's identity refusal and only then, so a
// service deployed before the ADC audience was added still mints the person a
// token, and an installation that admits the ADC token is never asked for the
// gcloud one.
//
// The mint itself is asked lazily, and asked again once the token it answered is
// near its `exp`: a process that holds one provider for longer than an ID token
// lives — a long `fugaro update` — would otherwise present an expired one. A
// token whose `exp` cannot be read is cached for the life of the closure, which
// is what this did before and is all a token of unknown life allows.
func personMintTokens(mint func(ctx context.Context) (personMint, error)) (present, alternate func(context.Context) (string, error)) {
	var mu sync.Mutex
	var first *personMint
	var expires time.Time
	load := func(ctx context.Context) (personMint, error) {
		mu.Lock()
		defer mu.Unlock()
		if first != nil && (expires.IsZero() || personMintNow().Before(expires.Add(-personMintRefreshSkew))) {
			return *first, nil
		}
		m, err := mint(ctx)
		if err != nil {
			return personMint{}, err
		}
		first = &m
		expires = personTokenExpiry(m.Token)
		return *first, nil
	}
	present = func(ctx context.Context) (string, error) {
		m, err := load(ctx)
		if err != nil {
			return "", err
		}
		return m.Token, nil
	}
	alternate = func(ctx context.Context) (string, error) {
		m, err := load(ctx)
		if err != nil {
			return "", err
		}
		if m.Gcloud == nil {
			return "", errors.New("this machine mints your Google ID token one way and the installation's credentials service refused it")
		}
		return m.Gcloud(ctx)
	}
	return present, alternate
}

// personTokens is the pair personMintTokens answers.
type personTokens struct {
	present, alternate func(context.Context) (string, error)
}

// sharedPersonTokens is the token pair one opener shares across the
// repositories it opens, one per service address. It lives as long as the
// opener and is never logged or written.
//
// Beyond personMintTokens it mints the alternate once and asks a failed mint
// once. The other callers must keep retrying, so neither belongs there.
func sharedPersonTokens(what string) func(serviceURL string) personTokens {
	var mu sync.Mutex
	byURL := map[string]personTokens{}
	return func(serviceURL string) personTokens {
		mu.Lock()
		defer mu.Unlock()
		t, ok := byURL[serviceURL]
		if !ok {
			t = shareMint(func(ctx context.Context) (personMint, error) { return serviceReadIdentity(ctx, serviceURL, what) })
			byURL[serviceURL] = t
		}
		return t
	}
}

func shareMint(mint func(context.Context) (personMint, error)) personTokens {
	present, alternate := personMintTokens(failOnce(mint))
	// The alternate goes through the same cache, so it refreshes near its own exp.
	once, _ := personMintTokens(failOnce(func(ctx context.Context) (personMint, error) {
		tok, err := alternate(ctx)
		return personMint{Token: tok}, err
	}))
	return personTokens{present: present, alternate: once}
}

// failOnce keeps mint's first failure, unless the caller's own context ended:
// that says nothing about the next repository. It needs no lock because
// personMintTokens calls mint under its own.
func failOnce(mint func(context.Context) (personMint, error)) func(context.Context) (personMint, error) {
	var failed error
	return func(ctx context.Context) (personMint, error) {
		if failed != nil {
			return personMint{}, failed
		}
		m, err := mint(ctx)
		if err != nil && ctx.Err() == nil {
			failed = err
		}
		return m, err
	}
}

// personMintRefreshSkew is how long before its `exp` a cached person token is
// minted again: a token presented in the last minutes of its hour can expire
// between the mint and the service reading it.
const personMintRefreshSkew = 5 * time.Minute

// personMintNow is the clock the mint's cache reads, and a package variable
// because a test moves it past a token's `exp`: no test waits an hour.
var personMintNow = time.Now

// personTokenExpiry is the `exp` claim of a person's own ID token and nothing
// else: the signature is not verified here (Google signed it, and this is when
// the token this machine already holds stops being one), and a token this code
// cannot read answers the zero time, which means "no known expiry" rather than
// "expired".
func personTokenExpiry(tok string) time.Time {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return time.Time{}
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if json.Unmarshal(raw, &claims) != nil || claims.Exp == 0 {
		return time.Time{}
	}
	return time.Unix(claims.Exp, 0)
}

// personTokenSubject is the token's `sub`, read as personTokenExpiry reads its
// `exp`, "" where it cannot be read.
func personTokenSubject(tok string) string {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Sub string `json:"sub"`
	}
	_ = json.Unmarshal(raw, &claims)
	return claims.Sub
}

// personMintDo makes one call to the credentials service with a person's own
// identity, and makes it ONCE MORE with the gcloud-minted token when the service
// answers its identity refusal to a token ADC minted (personMint).
//
// Two answers are retried, and both mean the same thing to this caller: the
// credentials service's own identity refusal (403 — `credsvc: the caller's ID
// token is for another audience`, or a caller its lists do not hold) and Cloud
// Run's IAM front door refusing the token before the service sees it (401, which
// is what it answers for an ID token whose audience it does not recognise — the
// front door admits no ADC-minted token, and there is nothing to prove it does).
// A second token is the one thing that can differ there. A 5xx, an unreachable
// service or a body that could not be read is not retried — the call is not made
// twice for those, and a retry nothing answered is the caller's business
// (askRetry's rule). An alternate mint that fails leaves the service's OWN
// answer standing, which is the answer the caller already knows how to read.
func personMintDo(ctx context.Context, m personMint, call func(ctx context.Context, token string) (*http.Response, error)) (*http.Response, error) {
	resp, err := call(ctx, m.Token)
	if err != nil || m.Gcloud == nil || !personIdentityRefused(resp.StatusCode) {
		return resp, err
	}
	alt, err := m.Gcloud(ctx)
	if err != nil {
		return resp, nil
	}
	resp.Body.Close()
	return call(ctx, alt)
}

// personIdentityRefused reports whether a service's answer is one a second
// identity can answer: the credentials service's own identity refusal (403) or
// Cloud Run's IAM front door refusing the ID token before the service sees it
// (401). Every other status is the caller's business and is not retried.
func personIdentityRefused(status int) bool {
	return status == credsvc.StatusUnverified || status == http.StatusUnauthorized
}

// The Application Default Credentials the mint reads: the one file the Google
// libraries themselves would use, in their own order — GOOGLE_APPLICATION_
// CREDENTIALS first, then gcloud's own directory (CLOUDSDK_CONFIG, else
// ~/.config/gcloud) and the file `gcloud auth application-default login`
// writes there.
const (
	personADCPathEnv   = "GOOGLE_APPLICATION_CREDENTIALS"
	personADCConfigEnv = "CLOUDSDK_CONFIG"
	personADCFileName  = "application_default_credentials.json"
	// personADCMaxBytes bounds the ADC document and the token endpoint's
	// answer: both are a few hundred bytes, and neither is read unbounded.
	personADCMaxBytes = 1 << 20
	// personADCTokenEndpoint is Google's OAuth 2.0 token endpoint, and
	// personADCTimeout bounds one exchange. Neither is read out of the
	// environment: a variable that moved the endpoint would be a value deciding
	// where a person's refresh token is sent (personADCTokenURL, which is that
	// endpoint and is replaced by a test and by nothing else).
	personADCTokenEndpoint = "https://oauth2.googleapis.com/token"
	personADCTimeout       = 10 * time.Second
	// personADCAuthorizedUser is the ADC type of a person's own login, which is
	// the one type the exchange below answers: a service account's, an
	// impersonated account's and an external account's ADC take the gcloud
	// mint, which reads the account and chooses the argv for it.
	personADCAuthorizedUser = "authorized_user"
)

// personADCTokenURL is personADCTokenEndpoint, and a package variable because a
// test points it at a server of its own: no test sends a person's refresh token
// to Google, and no command reads the endpoint from anywhere but this file.
var personADCTokenURL = personADCTokenEndpoint

// personADCClient is the client the exchange is made with: it never follows a
// redirect, because the request's body is the person's REFRESH TOKEN and a
// followed 307 or 308 would carry it to whatever host the Location named
// (slipClient's rule, for a longer-lived credential than that call's token).
var personADCClient = &http.Client{
	Timeout:       personADCTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// personADCDocument reads the ADC document this machine's Google libraries
// would use, or nil when it has none. A path that cannot be read, an
// unreadable file and a directory are all the same answer: this machine has no
// ADC, and the gcloud mint is the fallback.
//
// It is a package variable so that a test replaces it: no test reads the
// machine it runs on, and no ADC document — a refresh token and a client
// secret — reaches an error, a log line or an output. The lookup itself is
// personADCDocumentFromDisk, kept beside it so a test can drive the order.
var personADCDocument = personADCDocumentFromDisk

func personADCDocumentFromDisk() []byte {
	path := os.Getenv(personADCPathEnv)
	if path == "" {
		dir := os.Getenv(personADCConfigEnv)
		if dir == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil
			}
			dir = filepath.Join(home, ".config", "gcloud")
		}
		path = filepath.Join(dir, personADCFileName)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	doc, err := io.ReadAll(io.LimitReader(f, personADCMaxBytes))
	if err != nil {
		return nil
	}
	return doc
}

// personADCExchange exchanges an authorized-user ADC document for a Google ID
// token, and reports whether it could. It answers the ADC login's own id_token,
// whose audience is that login's client id — the audience the two people
// classes admit beside this service's URL and gcloud's (credsvc.ADCAudience),
// because the ADC login's scope list already carries `openid` and
// `userinfo.email`, which is what the email claim the service looks a caller up
// by is minted from.
//
// A document that is not an authorized user's, an exchange the endpoint
// refuses, an answer that could not be read and one with no usable token are
// ALL the same answer: this machine's ADC cannot mint one, and the gcloud mint
// is the fallback. That is why it is a bool and not an error — there is one
// thing a caller does about any of them, and a reason would be a place a
// refresh token, a client secret or Google's own words about them could reach.
//
// It is a package variable so that a test replaces it: no test exchanges a real
// credential.
var personADCExchange = func(ctx context.Context, doc []byte) (string, bool) {
	var adc struct {
		Type         string `json:"type"`
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.Unmarshal(doc, &adc); err != nil {
		return "", false
	}
	if adc.Type != personADCAuthorizedUser || adc.ClientID == "" || adc.ClientSecret == "" || adc.RefreshToken == "" {
		return "", false
	}
	// The form is built from the document's OWN values, and neither of the two
	// literals of a person's login appears in this source, a fixture or a log.
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {adc.ClientID},
		"client_secret": {adc.ClientSecret},
		"refresh_token": {adc.RefreshToken},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, personADCTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", false
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := personADCClient.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, personADCMaxBytes))
	if err != nil || resp.StatusCode != http.StatusOK {
		return "", false
	}
	var out struct {
		IDToken string `json:"id_token"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", false
	}
	tok := strings.TrimSpace(out.IDToken)
	if tok == "" || len(tok) > reviewIdentityMaxBytes || !reviewPrintableToken(tok) {
		return "", false
	}
	return tok, true
}

// PersonMint is personMint, exported for the coordinator's own person calls
// (ee/coordinator/cli): the two halves of the mint are what a caller presents
// and what it presents when the service refuses it, and a package outside this
// one holds the seam a test replaces.
type PersonMint = personMint

// PersonIdentityMint mints a person's own Google ID token for the installation's
// credentials service at url, exactly as this package's own commands do
// (personIdentity), and PersonMintTokens adapts the answer to the identity
// functions a credentials service client asks for.
func PersonIdentityMint(ctx context.Context, url, what string) (PersonMint, error) {
	return personIdentity(ctx, url, what)
}

// PersonMintTokens is personMintTokens for the callers outside this package.
func PersonMintTokens(mint func(ctx context.Context) (PersonMint, error)) (present, alternate func(context.Context) (string, error)) {
	return personMintTokens(mint)
}

// personIDToken mints the launcher's own Google ID token for the installation's
// credentials service at url (personIdentity), which is how a launch outside a
// repository's checkout reads that repository's fugaro.yaml.
//
// It is a package variable so that a test replaces it: no test mints a real
// credential.
var personIDToken = func(ctx context.Context, url string) (personMint, error) {
	return personIdentity(ctx, url, "a launch outside a repository's checkout reads its fugaro.yaml")
}
