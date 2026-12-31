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

// findGoogleLogin finds the Application Default Credentials without using them.
// A variable so a test needs no Google.
var findGoogleLogin = func(ctx context.Context) error {
	if _, err := google.FindDefaultCredentials(ctx, cloudPlatformScope); err != nil {
		return fmt.Errorf("%w: %w", errNoGoogleLogin, err)
	}
	return nil
}

// googleLoginRefused is whether err says there is no usable Google login: none
// was found, or Google refused the one there is.
func googleLoginRefused(err error) bool {
	var refused *oauth2.RetrieveError
	if errors.As(err, &refused) && refused.Response != nil {
		switch refused.Response.StatusCode {
		case http.StatusBadRequest, http.StatusUnauthorized:
			return true
		}
	}
	return errors.Is(err, errNoGoogleLogin)
}

// googleLoginFix is what to do about a login googleLoginRefused reports.
func googleLoginFix() string {
	if os.Getenv(personADCPathEnv) != "" {
		return "fix or unset " + personADCPathEnv
	}
	return "run gcloud auth application-default login"
}

// checkGoogleLogin refuses a command whose Google login (ADC) is missing or
// refused, before it does anything. Only a definite refusal stops it: a token
// endpoint that is down or slow says nothing about the login. The gcloud login
// is never asked, because nothing ADC can serve needs it. A login that works still
// acts on no project that only a sign-in link names.
//
// It is for setup and update, which act as the person's own Google account;
// checkSignIn is every other command's.
func checkGoogleLogin(ctx context.Context, lc *localcfg.Config) error {
	return googleLoginCheck(ctx, lc, noGoogleLogin)
}

func noGoogleLogin() string { return "not signed in to Google: " + googleLoginFix() }

func googleLoginCheck(ctx context.Context, lc *localcfg.Config, refusal func() string) error {
	if lc == nil || lc.Endpoints.NoAuth {
		return nil
	}
	if googleLoginOK.Load() {
		return checkLoginTrust(ctx, lc)
	}
	tctx, cancel := context.WithTimeout(ctx, googleLoginTimeout)
	defer cancel()
	err := googleToken(tctx)
	if err == nil {
		googleLoginOK.Store(true)
		return checkLoginTrust(ctx, lc)
	}
	if ctx.Err() != nil {
		return remote(fmt.Errorf("the Google login was not checked: %w", ctx.Err()))
	}
	if !googleLoginRefused(err) {
		return checkLoginTrust(ctx, lc)
	}
	return userErr("%s", refusal())
}
