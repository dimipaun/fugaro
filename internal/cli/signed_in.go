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
	"github.com/dimipaun/fugaro/internal/safetext"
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
	convergeRun.Store(len(path) > 1 && slices.Contains([]string{"setup", "update", "restore", "managed", "login"}, path[1]))
}

// openSession is the project's session, nil where gcloud's login answers: there
// is none, no keychain to hold one, or an admin has both.
func openSession(project string) googlecred.Provider {
	if haveADCFile() {
		if convergeRun.Load() {
			return nil
		}
		if s := sessionBesideGcloud(project); s != nil {
			return s
		}
		return nil
	}
	if s := heldSession(project); s != nil {
		return s
	}
	return nil
}

// sessionBesideGcloud is the session of a person who has a gcloud login too, nil
// for an admin, who keeps to gcloud.
func sessionBesideGcloud(project string) *personsession.Session {
	// A keychain read can prompt, so one who never signed in pays none.
	if !signedInHere(project) {
		return nil
	}
	if s := heldSession(project); s != nil && s.Role() != accesslib.RoleAdmin {
		return s
	}
	return nil
}

func heldSession(project string) *personsession.Session {
	ctx, cancel := context.WithTimeout(context.Background(), googleLoginTimeout)
	defer cancel()
	s, ok, err := personsession.Open(ctx, project)
	if err != nil || !ok {
		return nil
	}
	return s
}

// gcloudRole is a variable so a test needs no Google.
var gcloudRole = callerRole

// updateOnSession moves a `fugaro update` from gcloud's login to the session of
// one who is no admin, where Google refuses that login or it cannot read a role
// here: a converge as that account would fail part way. nil keeps gcloud, which
// a project owner with no grant converges with. A variable for tests.
var updateOnSession = func(cmd *cobra.Command, lc *localcfg.Config) *callerRoleAnswer {
	if !canSignIn(lc) || !haveADCFile() || os.Getenv(personADCPathEnv) != "" || !machineOnlyRun(cmd) {
		return nil
	}
	s := sessionBesideGcloud(lc.GCPProject)
	if s == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), googleLoginTimeout)
	defer cancel()
	// Before gcloudRole, which sends gcloud's token to the project's database.
	why := ""
	switch {
	case checkLinkedProject(lc) != nil:
		why = "a sign-in link named this project, and you have not confirmed it for gcloud"
	case googleLoginRefused(googleToken(ctx)):
		why = "your gcloud login has ended"
	case gcloudRole(cmd.Context(), lc).Role == "":
		why = "your gcloud login could not read a role on this project"
	default:
		return nil
	}
	email, _ := s.Person()
	member, err := accesslib.Member(email)
	if err != nil {
		return nil
	}
	convergeRun.Store(false)
	googlecred.Reset()
	registerSession(lc)
	return &callerRoleAnswer{Member: member, Role: userLsMeRoleWord(s.Role()), Why: why}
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

// sessionFor is the session whose own token a person's call to service carries,
// nil where gcloud's does.
func sessionFor(ctx context.Context, service string) googlecred.Provider {
	if signingIn(ctx) {
		return nil
	}
	return googlecred.For(service)
}

// checkTokenTrust is checkTokenProjects for a person's call to service. A session
// was given by that very project, so its own token needs no trust there.
func checkTokenTrust(ctx context.Context, service string) error {
	if googlecred.Contested(service) {
		return userErr("two projects on this computer name %s as their own service: fix the wrong config", safetext.Field(hostOf(service)))
	}
	if sessionFor(ctx, service) != nil {
		return nil
	}
	return checkTokenProjects()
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

// errSignInAgain is an ended session, in a command's own words.
var errSignInAgain error = signInAgain{}

type signInAgain struct{}

func (signInAgain) Error() string        { return "not signed in: run fugaro login" }
func (signInAgain) Is(target error) bool { return target == personsession.ErrSignInAgain }

// refuseSessionEnrolment stops an enrolment before its first write where only a
// session would serve it: its last step is Terraform, which needs gcloud's login.
func refuseSessionEnrolment(lc *localcfg.Config) error {
	if sessionOf(lc) == nil || haveADCFile() {
		return nil
	}
	return userErr("enrolling a repository needs your gcloud login: run `gcloud auth application-default login`; nothing was enrolled")
}

// checkSignIn is checkGoogleLogin for a command that a session can serve.
func checkSignIn(ctx context.Context, lc *localcfg.Config) error {
	if s := sessionOf(lc); s != nil {
		if _, err := s.TokenSource(ctx).Token(); errors.Is(err, personsession.ErrSignInAgain) {
			return userErr("%w", errSignInAgain)
		}
		return nil
	}
	return googleLoginCheck(ctx, lc, func() string {
		if needsSignIn(lc) {
			return errSignInAgain.Error()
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
