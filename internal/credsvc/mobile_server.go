package credsvc

// The credentials service has TWO MODES OF MOUNTING (I1, F31): the default one,
// which serves the routes a run's gateway and the installation's daemons call,
// and the mobile one, which serves C1's mobile routes and none of the existing
// ones. One image, two Cloud Run services (P5): `credentials serve` is the
// private service's default and `credentials serve --mobile` is the public
// one's, and the flag is the whole of what tells them apart.
//
// The mount is a dispatch and not a check. A service in mobile mode does not
// hold the bundle, the job tables, the cascade's state or the kill switches —
// its runtime account carries none of the grants those reads need and its
// container carries none of the environment the default service is configured
// from — so a mobile route cannot fall through to a private one and a private
// caller cannot reach a mobile one: each mode mounts its own set and answers
// everything else a 404. That is the cross-class property I1's test pins, and it
// is a property of the ROUTE SET rather than of a check inside a handler.

import (
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/computersession"
	"github.com/dimipaun/fugaro/internal/mobilesession"
)

// MobileConfig is everything the mobile service mounts: the three handlers C1's
// two sides are (the pairing route's dependencies, the session's two routes and
// the restore's two) and the one auditor every mobile act is written through.
//
// It is a field of Config and not a second server type, because the two modes
// share what a Server IS — the refusal writer, the auditor, the clock — and
// differ only in which routes it serves. A deployment hands one in exactly when
// it starts the public service (internal/cli's `credentials serve --mobile`),
// and the default service hands in nil, which mounts the mobile routes nowhere.
type MobileConfig struct {
	// Pair is the pairing, invitation lookup and self-code routes' dependencies
	// (mobile_pair.go, mobile_self_code.go).
	Pair MobilePairDeps
	// Session serves the refresh and revoke-self routes (mobile_session.go).
	Session *MobileSession
	// Restore serves the restore challenge and restore routes (mobile_restore.go).
	Restore *MobileRestore
	// Computers serves `fugaro login`'s routes (computer_login.go).
	Computers *Computers
	// Audit is the service's auditor, the same writer the rest of the service
	// uses (C1.13): the mobile purposes are its own (P0). The mobile service
	// builds it over a no-op scrub — its container holds no credential value the
	// way the private service's bundle does — and the pairing route writes
	// through it for the three facts every route of this service shares.
	Audit *Auditor
}

// validate refuses a mobile configuration that would mount a route it cannot
// serve. It is deliberately the same fail-closed direction NewServer takes for
// the private service: a service that starts without one of these is a service
// whose route answers every caller a fault, and an operator would read it as
// healthy while every phone failed to pair.
func (m MobileConfig) validate() error {
	switch {
	case m.Session == nil:
		return errors.New("credsvc: the mobile service has no session routes, so it would answer no refresh and no revoke-self")
	case m.Restore == nil:
		return errors.New("credsvc: the mobile service has no restore routes, so it would answer no challenge and no restore")
	case m.Computers == nil:
		return errors.New("credsvc: the mobile service has no computer routes, so nobody could sign in on a computer")
	case m.Audit == nil:
		return errors.New("credsvc: the mobile service has no auditor, and an act it could not record is not made")
	case m.Pair.Verifier == nil:
		return errors.New("credsvc: the mobile service has no assertion verifier, so no pairing could decide")
	case m.Pair.Refresh == nil:
		return errors.New("credsvc: the mobile service has no refresh store, so no pairing could start a family")
	case m.Pair.Minter == nil:
		return errors.New("credsvc: the mobile service has no minter, so no pairing could mint a session")
	case m.Pair.Invites == nil:
		return errors.New("credsvc: the mobile service cannot read an invitation, so no pairing could use one")
	case m.Pair.Members == nil:
		return errors.New("credsvc: the mobile service cannot read a member record, so no pairing could record an identity")
	case m.Pair.Nodes == nil:
		return errors.New("credsvc: the mobile service cannot write a device node, so no pairing could admit a phone")
	case m.Pair.Policy == nil:
		return errors.New("credsvc: the mobile service cannot read the published policy, so no pairing could judge a member")
	case m.Pair.Admit == nil:
		return errors.New("credsvc: the mobile service has no membership policy, so no pairing could admit a person")
	case m.Pair.GoogleKeys == nil:
		return errors.New("credsvc: the mobile service cannot verify a Google sign-in, so no member could get a code")
	case m.Pair.Project.ProjectID == "":
		return errors.New("credsvc: the mobile service has no project id, so no session answer could name the project")
	}
	return nil
}

// newMobileServer builds the public service (I1, F31). It validates the mobile
// configuration and nothing of the private one: the container P5 deploys
// carries no bundle, no job document and no cascade, and a validation of those
// here would refuse the deployment rather than the mode.
//
// The Server it returns holds no launcher pool and no run-scope source: those
// are the INSTALLATION's answers (NewServer assigns the package-level seams from
// the private service's tables), and a public service neither writes a slip nor
// reads a run — so the package's own values are left as the process found them,
// which is the stub a build with no installation service keeps (I1's own note in
// chain.go). No mobile route reads either.
func newMobileServer(cfg Config) (*Server, error) {
	if err := cfg.Mobile.validate(); err != nil {
		return nil, err
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	cfg.Client = upstreamClient(cfg.Client)
	s := &Server{
		cfg:   cfg,
		log:   cfg.Log,
		now:   cfg.Now,
		audit: cfg.Mobile.Audit,
		mobile: &mobileMount{
			pair:      cfg.Mobile.Pair,
			session:   cfg.Mobile.Session,
			restore:   cfg.Mobile.Restore,
			computers: cfg.Mobile.Computers,
		},
	}
	return s, nil
}

// mobileMount is the three handlers a mobile-mode Server dispatches to. It is
// built once, at NewServer, and read per call.
type mobileMount struct {
	pair      MobilePairDeps
	session   *MobileSession
	restore   *MobileRestore
	computers *Computers
}

// mobileNotFound is the one answer a mobile-mode service gives a path it does
// not mount, and it names the route set and nothing else: a caller of an
// existing credsvc route reaching the public service must learn that the route
// is not here, and not a list of the routes the private service answers — which
// is a map of a service it cannot reach (D143's "no admin surface", read the
// other way round).
func mobileNotFound() string {
	routes := append(mobilesession.Routes(), computersession.Routes()...)
	slices.Sort(routes)
	return "this service serves the mobile routes " + strings.Join(routes, ", ") + " and nothing else: the credentials routes are served by the installation's private service, whose URL is not this one"
}

// serveMobile answers one call to a mobile-mode service.
//
// The route is decided first and the whole set is closed: a path outside
// mobilesession.Routes() and computersession.Routes() is a 404 and reaches no handler. Every route of the set
// then takes the same caller shape (mobileCallShape): no bearer (but on the
// self-code route), no run identity and no job header — the three ways an existing caller class presents itself —
// and a POST. That shape check is asked here, once for the set, so that a route
// that forgot to ask it in its own handler is still fenced: it is the mount's
// property, not a handler's to remember.
func (s *Server) serveMobile(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case mobilesession.RoutePair, mobilesession.RouteRefresh, mobilesession.RouteRestoreChallenge,
		mobilesession.RouteRestore, mobilesession.RouteRevokeSelf, mobilesession.RouteInvite,
		mobilesession.RouteSelfCode,
		computersession.RouteChallenge, computersession.RouteLogin, computersession.RouteRefresh, computersession.RouteLogout:
	default:
		s.refuse(w, http.StatusNotFound, "not_found", mobileNotFound())
		return
	}
	if !s.mobileCallShape(w, r) {
		return
	}
	switch r.URL.Path {
	case mobilesession.RoutePair:
		s.mobilePair(r.Context(), w, r, s.mobile.pair)
	case mobilesession.RouteInvite:
		s.mobileInviteLookup(r.Context(), w, r, s.mobile.pair)
	case mobilesession.RouteSelfCode:
		s.mobileSelfCode(r.Context(), w, r, s.mobile.pair)
	case mobilesession.RouteRefresh:
		s.mobile.session.ServeRefresh(w, r)
	case mobilesession.RouteRevokeSelf:
		s.mobile.session.ServeRevokeSelf(w, r)
	case mobilesession.RouteRestoreChallenge:
		s.mobile.restore.ServeChallenge(w, r)
	case mobilesession.RouteRestore:
		s.mobile.restore.ServeRestore(w, r)
	default:
		s.mobile.computers.ServeHTTP(w, r)
	}
}
