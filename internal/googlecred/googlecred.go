// Package googlecred is the one place a command's Google credential comes from:
// the person's `fugaro login` session where the project has one, and Application
// Default Credentials otherwise. A session is one project's, so it is asked for by
// the project or by an address of that project, and never answers for another.
package googlecred

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/option"
)

// PersonHeader names the person to a private service, whose front end replaces
// Authorization (credsvc.HeaderPersonIdentity).
const PersonHeader = "X-Fugaro-Person-Identity"

// EnvFile is the variable that names a credential file. It wins over a session.
const EnvFile = "GOOGLE_APPLICATION_CREDENTIALS"

// Provider is a signed-in person's session.
type Provider interface {
	// TokenSource answers the shared account's access tokens, renewing them.
	TokenSource(ctx context.Context) oauth2.TokenSource
	// Person is who signed in, never the shared account.
	Person() (email, sub string)
	// FrontDoorToken opens a private service's Cloud Run door.
	FrontDoorToken(ctx context.Context, service string) (string, error)
	// PersonToken is the Firebase ID token that names the person.
	PersonToken(ctx context.Context) (string, error)
}

type entry struct {
	open func() Provider
	once sync.Once
	p    Provider
}

var (
	mu sync.Mutex
	// entries is keyed by GCP project and by address. A nil entry is an address
	// that two projects name, which answers for neither.
	entries = map[string]*entry{}
)

// Register makes a project's session findable by its GCP project and by its
// addresses (gs:// and https:// URLs). open is asked once, when a credential is
// first wanted, and answers nil where the project has no session.
func Register(gcpProject string, open func() Provider, addresses ...string) {
	mu.Lock()
	defer mu.Unlock()
	e := entries[gcpProject]
	if e == nil {
		e = &entry{open: open}
		entries[gcpProject] = e
	}
	for _, a := range addresses {
		k := key(a)
		if k == "" {
			continue
		}
		if was, taken := entries[k]; taken && was != e {
			entries[k] = nil
			continue
		}
		entries[k] = e
	}
}

// Reset forgets every project, so that the next Register asks again.
func Reset() {
	mu.Lock()
	defer mu.Unlock()
	entries = map[string]*entry{}
}

// key is an address without its path, or a GCP project as it is.
func key(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return address
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

// For is the session of a GCP project, or of the project an address belongs to,
// and nil where Application Default Credentials answer.
func For(address string) Provider {
	if os.Getenv(EnvFile) != "" {
		return nil
	}
	mu.Lock()
	e := entries[key(address)]
	mu.Unlock()
	if e == nil {
		return nil
	}
	e.once.Do(func() { e.p = e.open() })
	return e.p
}

// TokenSource answers tokens for address. A session's outlives ctx, as Google's
// own does, so a client that holds it for hours can renew.
func TokenSource(ctx context.Context, address string, scopes ...string) (oauth2.TokenSource, error) {
	if p := For(address); p != nil {
		return p.TokenSource(context.WithoutCancel(ctx)), nil
	}
	return google.DefaultTokenSource(ctx, scopes...)
}

// ClientOptions are the options of a Google client that acts on a GCP project:
// its session's, or none, which is Application Default Credentials. Only the
// latter needs a quota project: a session's account is the project's own.
func ClientOptions(gcpProject string) []option.ClientOption {
	p := For(gcpProject)
	if p == nil {
		return nil
	}
	return []option.ClientOption{option.WithTokenSource(p.TokenSource(context.Background()))}
}

// Authorize presents a person's token to a private service. The token goes in
// both headers, except that a session's opens no front door: there the shared
// account's goes in Authorization.
func Authorize(r *http.Request, token string) error {
	door := token
	if fromSession(token) {
		if p := For(r.URL.String()); p != nil {
			var err error
			if door, err = p.FrontDoorToken(r.Context(), r.URL.Scheme+"://"+r.URL.Host); err != nil {
				return err
			}
		}
	}
	r.Header.Set("Authorization", "Bearer "+door)
	r.Header.Set(PersonHeader, token)
	return nil
}

// fromSession is whether Firebase issued the token. The claim only picks the
// header: the service is who verifies it.
func fromSession(token string) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Issuer string `json:"iss"`
	}
	return err == nil && json.Unmarshal(raw, &claims) == nil && strings.HasPrefix(claims.Issuer, "https://securetoken.google.com/")
}
