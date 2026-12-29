package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

const googleLoginTimeout = 10 * time.Second

// errNoGoogleLogin is a machine with no usable Application Default Credentials.
var errNoGoogleLogin = errors.New("no Application Default Credentials")

// googleLoginOK remembers that this process's login answered, so a command that
// opens several clients asks once.
var googleLoginOK atomic.Bool

// googleToken refreshes the Application Default Credentials' token. A variable
// so a test needs no Google.
var googleToken = func(ctx context.Context) error {
	creds, err := google.FindDefaultCredentials(ctx, cloudPlatformScope)
	if err != nil {
		return fmt.Errorf("%w: %w", errNoGoogleLogin, err)
	}
	_, err = creds.TokenSource.Token()
	return err
}

// checkGoogleLogin refuses a command whose Google login (ADC) is missing or
// refused, before it does anything. Only a definite refusal stops it: a token
// endpoint that is down or slow says nothing about the login. The gcloud login
// is never asked, because nothing ADC can serve needs it.
func checkGoogleLogin(ctx context.Context, lc *localcfg.Config) error {
	if lc == nil || lc.Endpoints.NoAuth || googleLoginOK.Load() {
		return nil
	}
	tctx, cancel := context.WithTimeout(ctx, googleLoginTimeout)
	defer cancel()
	err := googleToken(tctx)
	if err == nil {
		googleLoginOK.Store(true)
		return nil
	}
	if ctx.Err() != nil {
		return remote(fmt.Errorf("the Google login was not checked: %w", ctx.Err()))
	}
	var refused *oauth2.RetrieveError
	if errors.As(err, &refused) && refused.Response != nil {
		switch refused.Response.StatusCode {
		case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden:
			err = errNoGoogleLogin
		}
	}
	if !errors.Is(err, errNoGoogleLogin) {
		return nil
	}
	if os.Getenv(personADCPathEnv) != "" {
		return userErr("not signed in to Google: the credential %s names does not work; fix it or unset it", personADCPathEnv)
	}
	return userErr("not signed in to Google: run gcloud auth application-default login")
}
