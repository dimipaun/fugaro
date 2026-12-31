package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/spf13/cobra"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/googlecred"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/personsession"
)

// registerSession lets a selected project's calls use its `fugaro login`
// session. It reads nothing: the keychain is asked when a credential is wanted.
func registerSession(lc *localcfg.Config) {
	if !canSignIn(lc) {
		return
	}
	addresses := []string{lc.BucketURL(), recordReadURL(lc), configuredCredentialsServiceURL(lc), budgetDatabaseURL(lc)}
	if intake, err := intakeURLOf(lc); err == nil {
		addresses = append(addresses, intake)
	}
	project := lc.GCPProject
	googlecred.Register(project, func() googlecred.Provider { return openSession(project) }, addresses...)
}

// canSignIn is whether the project's config names a service to sign in at.
func canSignIn(lc *localcfg.Config) bool {
	if lc == nil || lc.GCPProject == "" || lc.Endpoints.NoAuth || backend.OnPlatform(os.Getenv) {
		return false
	}
	_, err := pairMobileEndpoint(lc)
	return err == nil
}

// convergeRun is whether this process runs a command that acts as the person's
// own Google account, whose gcloud login answers whatever their role is.
var convergeRun atomic.Bool

func noteConvergeRun(cmd *cobra.Command) {
	path := strings.Fields(cmd.CommandPath())
	convergeRun.Store(len(path) > 1 && slices.Contains([]string{"setup", "update", "restore", "managed"}, path[1]))
}

// openSession is the project's session, nil where gcloud's login answers: there
// is none, no keychain to hold one, or an admin has both.
func openSession(project string) googlecred.Provider {
	adc := haveADCFile()
	// A keychain read can prompt, so one who has gcloud and never signed in pays none.
	if adc && (convergeRun.Load() || !signedInHere(project)) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), googleLoginTimeout)
	defer cancel()
	s, ok, err := personsession.Open(ctx, project)
	if err != nil || !ok || (adc && s.Role() == accesslib.RoleAdmin) {
		return nil
	}
	return s
}

func haveADCFile() bool {
	path, err := adcFile()
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

// signedInHere reports the lock file a sign-in leaves (personsession's
// lockProject), which outlives the session.
func signedInHere(project string) bool {
	dir, err := os.UserCacheDir()
	if err != nil {
		return true
	}
	_, err = os.Stat(filepath.Join(dir, "fugaro", "sessions", "fugaro-"+project+"-session.lock"))
	return err == nil
}

// sessionOf is the signed-in person's session of lc's project, nil where gcloud's
// login answers.
func sessionOf(lc *localcfg.Config) googlecred.Provider {
	if lc == nil {
		return nil
	}
	return googlecred.For(lc.GCPProject)
}

// callerOf is the member a command acts as: who signed in, and the credential's
// own account (lookup) without a session. A session's credential is a shared
// account's, which lookup would refuse.
func callerOf(ctx context.Context, lc *localcfg.Config, lookup func(context.Context) (string, error)) (string, error) {
	if s := sessionOf(lc); s != nil {
		email, _ := s.Person()
		return accesslib.Member(email)
	}
	return lookup(ctx)
}

// personEmailOf is whose token this is. A session's own need name no address.
func personEmailOf(service, token string) string {
	if s := googlecred.For(service); s != nil {
		email, _ := s.Person()
		return email
	}
	return personTokenEmail(token)
}

// signingIn is whether `fugaro login` is running: a session is no proof of who
// signs in, and may be the ended one it replaces.
func signingIn(ctx context.Context) bool {
	cmd := managedCommandFrom(ctx)
	return cmd != nil && cmd.CommandPath() == "fugaro login"
}

// sessionMint is the person's token of a session. The front door's is fetched
// here, where its failure can be told, and presented by googlecred.Authorize.
func sessionMint(ctx context.Context, s googlecred.Provider, service, what string) (personMint, error) {
	tok, err := s.PersonToken(ctx)
	if err == nil {
		_, err = s.FrontDoorToken(ctx, service)
	}
	switch {
	case errors.Is(err, personsession.ErrSignInAgain):
		return personMint{}, userErr("%s as you, and you are not signed in: run fugaro login", what)
	case err != nil:
		return personMint{}, remote(fmt.Errorf("%s as you, and your sign-in failed: %w", what, err))
	}
	return personMint{Token: tok}, nil
}

// checkSignIn is checkGoogleLogin for a command that a session can serve.
func checkSignIn(ctx context.Context, lc *localcfg.Config) error {
	if s := sessionOf(lc); s != nil {
		if _, err := s.TokenSource(ctx).Token(); errors.Is(err, personsession.ErrSignInAgain) {
			return userErr("not signed in: run fugaro login")
		}
		return nil
	}
	return googleLoginCheck(ctx, lc, func() string {
		if needsSignIn(lc) {
			return "not signed in: run fugaro login"
		}
		return noGoogleLogin()
	})
}

// needsSignIn is whether `fugaro login` is what a person with no credential
// needs. One who has a gcloud login is told about that login.
func needsSignIn(lc *localcfg.Config) bool {
	return canSignIn(lc) && os.Getenv(personADCPathEnv) == "" && !haveADCFile()
}

// registryOf is checkRegistry on the credential of lc's project.
func registryOf(lc *localcfg.Config) *imagecheck.Registry {
	r := checkRegistry()
	r.Project = lc.GCPProject
	return r
}
