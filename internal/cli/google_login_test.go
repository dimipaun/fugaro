package cli

//fugaro:labels personid, update

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"golang.org/x/oauth2"

	"github.com/dimipaun/fugaro/internal/gcloudexec"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

func stubGoogleToken(t *testing.T, err error) *int {
	t.Helper()
	calls := 0
	old := googleToken
	googleToken = func(context.Context) error { calls++; return err }
	googleLoginOK.Store(false)
	t.Cleanup(func() { googleToken = old; googleLoginOK.Store(false) })
	return &calls
}

func TestCheckGoogleLogin(t *testing.T) {
	const signIn = "not signed in to Google: run gcloud auth application-default login"
	answered := func(status int) error {
		return &oauth2.RetrieveError{Response: &http.Response{StatusCode: status}}
	}
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"a login that works":            {nil, ""},
		"no login":                      {errNoGoogleLogin, signIn},
		"an expired login":              {answered(400), signIn},
		"a token endpoint that is down": {answered(503), ""},
		"no network":                    {errors.New("dial tcp: no route to host"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(personADCPathEnv, "")
			stubGoogleToken(t, c.err)
			got := ""
			if err := checkGoogleLogin(t.Context(), &localcfg.Config{}); err != nil {
				got = err.Error()
			}
			if got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
	t.Run("a credential the environment names", func(t *testing.T) {
		t.Setenv(personADCPathEnv, "/nonexistent/key.json")
		stubGoogleToken(t, errNoGoogleLogin)
		if err := checkGoogleLogin(t.Context(), &localcfg.Config{}); err == nil || !strings.Contains(err.Error(), personADCPathEnv) {
			t.Errorf("err = %v, want the variable named", err)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		stubGoogleToken(t, errNoGoogleLogin)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := checkGoogleLogin(ctx, &localcfg.Config{}); !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "gcloud") {
			t.Errorf("err = %v, want the cancellation and no login", err)
		}
	})
	t.Run("asked once, and never of fakes", func(t *testing.T) {
		calls := stubGoogleToken(t, nil)
		for range 2 {
			_ = checkGoogleLogin(t.Context(), &localcfg.Config{})
		}
		_ = checkGoogleLogin(t.Context(), &localcfg.Config{Endpoints: localcfg.Endpoints{NoAuth: true}})
		if *calls != 1 {
			t.Errorf("the token was refreshed %d times, want once", *calls)
		}
	})
}

// A mint that was interrupted says so, and never blames the login.
func TestCancelledMintNamesNoLogin(t *testing.T) {
	personADCDocumentStub(t, "")
	gcloud := (&personGcloudStub{tokenErr: errors.New("signal: killed")}).use(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := personIdentity(ctx, "https://svc.invalid", "a read asks")
	if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "login") {
		t.Fatalf("err = %v, want the cancellation and no login", err)
	}
	if len(gcloud.args) != 0 {
		t.Errorf("a cancelled mint still ran gcloud %q", gcloud.args)
	}
}

func TestEnrolledIdentityLineNamesTheCause(t *testing.T) {
	for name, c := range map[string]struct {
		cause error
		want  string
	}{
		"cancelled":               {context.Canceled, "context canceled"},
		"timed out":               {context.DeadlineExceeded, "timed out"},
		"an expired gcloud login": {gcloudReauthRefusal(nil), "gcloud login expired: run gcloud auth login"},
		"any other":               {errors.New("x"), "gcloud auth application-default login"},
	} {
		for _, sentinel := range []error{github.ErrServiceReadIdentity, bitbucket.ErrServiceReadIdentity} {
			got := enrolledReadRefusal(fmt.Errorf("%w: could not be minted: %w", sentinel, c.cause)).Error()
			if !strings.Contains(got, c.want) {
				t.Errorf("%s: %q does not say %q", name, got, c.want)
			}
			if errors.Is(c.cause, context.Canceled) && strings.Contains(got, "login") {
				t.Errorf("%s: %q gives login advice", name, got)
			}
		}
	}
	if !errors.Is(gcloudReauthRefusal(nil), gcloudexec.ErrReauth) {
		t.Error("the refusal for an expired login lost its cause")
	}
}

// The login is refused at the door, before the update's other problems.
func TestUpdateChecksTheGoogleLoginFirst(t *testing.T) {
	isolateProjects(t, t.TempDir())
	writeProject(t, "aurora", "proj-1234")
	t.Chdir(t.TempDir())
	t.Setenv(personADCPathEnv, "")
	calls := stubGoogleToken(t, errNoGoogleLogin)
	out, _, err := execute(t, "update", "--project", "aurora")
	if ExitCode(err) != ExitUserError || err == nil || err.Error() != "not signed in to Google: run gcloud auth application-default login" {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
	if *calls != 1 || out != "" {
		t.Errorf("%d refreshes and output %q, want one refresh and nothing printed", *calls, out)
	}
}
