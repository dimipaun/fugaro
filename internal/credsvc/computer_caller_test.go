package credsvc

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/computersession"
	"github.com/dimipaun/fugaro/internal/identitywire"
)

const (
	testComputerUID    = "m~computer"
	testPhoneUID       = "m~phone"
	testIntakeAccount  = "fugaro-intake@" + testFirebase + ".iam.gserviceaccount.com"
	testComputerPerson = "Ana@example.com"
)

// computerWorld is the database side of the launcher class: the computers and
// the live roster, each of which a test may break.
type computerWorld struct {
	computers map[string]computersession.Computer
	grants    []accesslib.Grant
	unwritten bool
	migrated  bool
	readErr   error
	nodeErr   error
}

func (w *computerWorld) Computer(_ context.Context, uid string) (computersession.Computer, bool, error) {
	c, ok := w.computers[uid]
	if !ok {
		// A usable record, so that only found=false can refuse a phone or a run.
		c = w.computers[testComputerUID]
	}
	return c, ok, w.nodeErr
}

func (w *computerWorld) Read(context.Context) (accesslib.Node, error) {
	return accesslib.Node{Found: !w.unwritten, Grants: w.grants}, w.readErr
}

func (w *computerWorld) Migrated(context.Context) (bool, error) { return w.migrated, nil }

func projectGrant(address string, role accesslib.Role) accesslib.Grant {
	return accesslib.Grant{User: "user:" + address, Role: role, Scope: accesslib.Scope{Kind: accesslib.ScopeProject}}
}

func newComputerWorld(role accesslib.Role) *computerWorld {
	return &computerWorld{
		computers: map[string]computersession.Computer{
			testComputerUID: {Email: strings.ToLower(testComputerPerson), Sub: testLauncherSub, Role: "admin"},
		},
		grants: []accesslib.Grant{projectGrant(testComputerPerson, role)},
	}
}

func (w *computerWorld) configure(cfg *AuthConfig) {
	cfg.Computers = ComputerCallers{Computers: w, Records: w}
	cfg.IntakeAccount = testIntakeAccount
}

// computerToken is a Firebase ID token as Firebase issues one for a custom token.
func (f *fixture) computerToken(uid string, mutate ...func(map[string]any)) string {
	c := map[string]any{
		"iss": firebaseIssuer(testFirebase), "aud": testFirebase,
		"sub": uid, "user_id": uid,
		"iat": f.now.Unix() - 60, "exp": f.now.Unix() + 1800,
	}
	for _, m := range mutate {
		m(c)
	}
	return signJWT(f.t, testKey(), testKid, c)
}

func (f *fixture) googleToken(address string) string {
	return f.launcherToken(func(c map[string]any) { c["email"] = address })
}

func TestVerifyLauncherAdmitsAComputer(t *testing.T) {
	for _, role := range []accesslib.Role{accesslib.RoleOperator, accesslib.RoleAdmin} {
		f := newFixtureWith(t, newComputerWorld(role).configure)
		got, err := f.verifyLauncher(f.computerToken(testComputerUID))
		want := LauncherCaller{Account: testComputerPerson, Sub: testLauncherSub, Computer: true}
		if err != nil || got != want {
			t.Errorf("%s: answered %+v, %v; want %+v", role, got, err, want)
		}
	}
}

func refusedLauncher(t *testing.T, f *fixture, tok string, want error) {
	t.Helper()
	got, err := f.verifyLauncher(tok)
	if got != (LauncherCaller{}) || !errors.Is(err, want) {
		t.Errorf("answered %+v, %v; want %v", got, err, want)
	}
}

func TestVerifyLauncherRefusesARunsToken(t *testing.T) {
	f := newFixtureWith(t, newComputerWorld(accesslib.RoleAdmin).configure)
	refusedLauncher(t, f, f.runToken(), ErrUnverifiedJob)
}

func TestVerifyLauncherRefusesAPhonesToken(t *testing.T) {
	f := newFixtureWith(t, newComputerWorld(accesslib.RoleAdmin).configure)
	refusedLauncher(t, f, f.computerToken(testPhoneUID), ErrUnverifiedJob)
}

func TestVerifyLauncherRefusesAViewersComputer(t *testing.T) {
	// The node still says admin: only the roster's role counts.
	f := newFixtureWith(t, newComputerWorld(accesslib.RoleViewer).configure)
	refusedLauncher(t, f, f.computerToken(testComputerUID), ErrUnverifiedJob)

	w := newComputerWorld(accesslib.RoleOperator)
	w.grants[0].Scope = accesslib.Scope{Kind: accesslib.ScopeRepos, Repos: []string{"github/acme/app"}}
	f = newFixtureWith(t, w.configure)
	refusedLauncher(t, f, f.computerToken(testComputerUID), ErrUnverifiedJob)
}

func TestVerifyLauncherRefusesARemovedPerson(t *testing.T) {
	w := newComputerWorld(accesslib.RoleOperator)
	f := newFixtureWith(t, func(cfg *AuthConfig) {
		w.configure(cfg)
		cfg.LauncherAccounts = []string{testComputerPerson}
	})
	if _, err := f.verifyLauncher(f.computerToken(testComputerUID)); err != nil {
		t.Fatal(err)
	}
	w.grants = nil
	refusedLauncher(t, f, f.computerToken(testComputerUID), ErrUnverifiedJob)
	refusedLauncher(t, f, f.googleToken(testComputerPerson), ErrUnverifiedJob)
}

func TestVerifyLauncherRefusesABadComputerToken(t *testing.T) {
	set := func(k string, v any) func(map[string]any) { return func(c map[string]any) { c[k] = v } }
	f := newFixtureWith(t, newComputerWorld(accesslib.RoleOperator).configure)
	for name, tok := range map[string]string{
		"another project's issuer":   f.computerToken(testComputerUID, set("iss", firebaseIssuer("other"))),
		"another project's audience": f.computerToken(testComputerUID, set("aud", "other")),
		"expired":                    f.computerToken(testComputerUID, set("exp", f.now.Unix())),
		"from the future":            f.computerToken(testComputerUID, set("iat", f.now.Unix()+3600)),
		"two uids":                   f.computerToken(testComputerUID, set("user_id", testPhoneUID)),
		"a uid that is a path":       f.computerToken("../../" + testComputerUID),
		"no uid":                     f.computerToken(""),
		"signed by nobody":           f.computerToken(testComputerUID) + "x",
	} {
		t.Run(name, func(t *testing.T) { refusedLauncher(t, f, tok, ErrUnverifiedJob) })
	}

	w := newComputerWorld(accesslib.RoleOperator)
	w.computers[testComputerUID] = computersession.Computer{Email: testComputerPerson, Sub: "not-a-number"}
	f = newFixtureWith(t, w.configure)
	refusedLauncher(t, f, f.computerToken(testComputerUID), ErrUnverifiedJob)

	refusedLauncher(t, newFixture(t), f.computerToken(testComputerUID), ErrUnverifiedJob)
}

type awayKeys struct{}

func (awayKeys) Key(context.Context, string) (*rsa.PublicKey, error) {
	return nil, errors.New("the network is away")
}

func TestVerifyLauncherWithNoRosterToRead(t *testing.T) {
	w := newComputerWorld(accesslib.RoleOperator)
	f := newFixtureWith(t, func(cfg *AuthConfig) {
		w.configure(cfg)
		cfg.LauncherAccounts = []string{testLauncherAccount}
	})
	w.readErr = errors.New("the database is away")
	refusedLauncher(t, f, f.computerToken(testComputerUID), ErrUnavailable)
	refusedLauncher(t, f, f.googleToken(testComputerPerson), ErrUnavailable)
	if got, err := f.verifyLauncher(f.googleToken(testLauncherAccount)); err != nil || got.Account != testLauncherAccount || got.Computer {
		t.Errorf("the deployed list did not stand in: %+v, %v", got, err)
	}

	w.readErr, w.nodeErr = nil, errors.New("the database is away")
	refusedLauncher(t, f, f.computerToken(testComputerUID), ErrUnavailable)

	away := newFixtureWith(t, func(cfg *AuthConfig) {
		newComputerWorld(accesslib.RoleOperator).configure(cfg)
		cfg.Keys = awayKeys{}
	})
	refusedLauncher(t, away, away.computerToken(testComputerUID), ErrUnavailable)

	// An installation that never wrote a roster is still served by its list.
	w.nodeErr, w.grants, w.unwritten = nil, nil, true
	if _, err := f.verifyLauncher(f.googleToken(testLauncherAccount)); err != nil {
		t.Errorf("an unmigrated installation's launcher was refused: %v", err)
	}
	refusedLauncher(t, f, f.computerToken(testComputerUID), ErrUnverifiedJob)
}

// A roster emptied since it was written refuses the people still on the deployed list.
func TestVerifyLauncherAfterTheRosterWasEmptied(t *testing.T) {
	w := newComputerWorld(accesslib.RoleOperator)
	w.grants, w.unwritten, w.migrated = nil, true, true
	f := newFixtureWith(t, func(cfg *AuthConfig) {
		w.configure(cfg)
		cfg.LauncherAccounts = []string{testLauncherAccount}
	})
	refusedLauncher(t, f, f.googleToken(testLauncherAccount), ErrUnverifiedJob)
}

func TestVerifyLauncherAdmitsAnImplicitAdmin(t *testing.T) {
	w := newComputerWorld(accesslib.RoleOperator)
	w.grants = nil
	f := newFixtureWith(t, func(cfg *AuthConfig) {
		w.configure(cfg)
		cfg.Computers.Implicit = []string{"user:" + testComputerPerson}
	})
	for class, tok := range map[string]string{"computer": f.computerToken(testComputerUID), "gcloud": f.googleToken(testComputerPerson)} {
		if got, err := f.verifyLauncher(tok); err != nil || got.Account != testComputerPerson {
			t.Errorf("%s: answered %+v, %v", class, got, err)
		}
	}
}

func TestVerifyIntakeChecksTheAudience(t *testing.T) {
	f := newFixtureWith(t, newComputerWorld(accesslib.RoleOperator).configure)
	if got, err := f.auth.VerifyIntake(t.Context(), f.intakeToken()); err != nil || got != testIntakeAccount {
		t.Fatalf("answered %q, %v", got, err)
	}
	elsewhere := f.jobToken(func(c map[string]any) { c["email"], c["aud"] = testIntakeAccount, "https://other.example" })
	if got, err := f.auth.VerifyIntake(t.Context(), elsewhere); got != "" || !errors.Is(err, ErrUnverifiedJob) {
		t.Errorf("another service's token answered %q, %v", got, err)
	}
}

func TestVerifyLauncherReadsAPersonFromTheLiveRoster(t *testing.T) {
	f := newFixtureWith(t, newComputerWorld(accesslib.RoleOperator).configure)
	got, err := f.verifyLauncher(f.googleToken(testComputerPerson))
	if err != nil || got != (LauncherCaller{Account: testComputerPerson, Sub: testLauncherSub}) {
		t.Errorf("answered %+v, %v", got, err)
	}
}

func TestSharedAccountAloneIsNobody(t *testing.T) {
	f := newFixtureWith(t, newComputerWorld(accesslib.RoleAdmin).configure)
	for _, id := range []string{computersession.OperatorAccountID, computersession.ViewerAccountID} {
		tok := f.jobToken(func(c map[string]any) { c["email"] = serviceAccountEmail(id, testFirebase) })
		refusedLauncher(t, f, tok, ErrUnverifiedJob)
		refusedByOtherClasses(t, f, tok)
	}
}

func refusedByOtherClasses(t *testing.T, f *fixture, tok string) {
	t.Helper()
	ctx := context.Background()
	name := func(c LauncherCaller, err error) (string, error) { return c.Account, err }
	for class, verify := range map[string]func() (string, error){
		"person":          func() (string, error) { return f.auth.VerifyPersonCaller(ctx, tok) },
		"read":            func() (string, error) { return f.auth.VerifyReadCaller(ctx, tok) },
		"verifier":        func() (string, error) { return f.auth.VerifyVerifier(ctx, tok) },
		"orchestrator":    func() (string, error) { return f.auth.VerifyOrchestrator(ctx, tok) },
		"build":           func() (string, error) { return f.auth.VerifyBuildCaller(ctx, tok) },
		"intake":          func() (string, error) { return f.auth.VerifyIntake(ctx, tok) },
		"service account": func() (string, error) { return name(f.auth.VerifyServiceAccountLauncher(ctx, tok)) },
		"job": func() (string, error) {
			account, _, err := f.auth.verifyJob(ctx, tok, f.now)
			return account, err
		},
		"run": func() (string, error) {
			id, err := f.auth.Verify(ctx, Request{RunIDToken: tok, JobIDToken: f.jobToken(func(c map[string]any) { c["email"] = ProfileJobAccount(testFirebase) }), Job: f.job})
			return id.JobAccount, err
		},
	} {
		if got, err := verify(); got != "" || !errors.Is(err, ErrUnverifiedJob) && !errors.Is(err, ErrUnverified) {
			t.Errorf("the %s class answered %q, %v", class, got, err)
		}
	}
}

func TestOtherClassesRefuseAComputer(t *testing.T) {
	w := newComputerWorld(accesslib.RoleAdmin)
	f := newFixtureWith(t, func(cfg *AuthConfig) {
		w.configure(cfg)
		cfg.PersonAccounts = []string{testComputerPerson}
	})
	// An address claim must not carry it into a class either.
	refusedByOtherClasses(t, f, f.computerToken(testComputerUID, func(c map[string]any) {
		c["email"], c["email_verified"] = testComputerPerson, true
	}))
}

func TestProbeRefusesAnAdminsComputer(t *testing.T) {
	s := computerSvc(t, newComputerWorld(accesslib.RoleAdmin), func(cfg *Config) {
		cfg.Identity.Signer = "signer@" + testFirebase + ".iam.gserviceaccount.com"
		cfg.Identity.Operators = []string{testComputerPerson}
	})
	resp, body := s.callPerson(t, identitywire.ProbePath, "{}", s.computerToken(testComputerUID))
	if e := refusal(t, resp.StatusCode, body); e.Error != identitywire.RefusalCallerNotAdmitted || !strings.Contains(e.Message, "signed-in computer") {
		t.Errorf("answered %d %+v", resp.StatusCode, e)
	}
}

func computerSvc(t *testing.T, w *computerWorld, mutate ...func(*Config)) *svc {
	t.Helper()
	return newSvcWith(t, func(s *svc, cfg *Config) {
		ac := s.auth.cfg
		w.configure(&ac)
		ac.PersonAccounts = []string{testPersonAccount}
		ac.LauncherAccounts = []string{testLauncherAccount}
		a, err := NewAuthenticator(ac)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Auth, s.auth = a, a
		for _, m := range mutate {
			m(cfg)
		}
	})
}

func (f *fixture) intakeToken() string {
	return f.jobToken(func(c map[string]any) { c["email"] = testIntakeAccount })
}

func asksAbout(tok string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set(HeaderPersonIdentity, tok) }
}

func TestPersonVerifyAnswersOnlyTheIntake(t *testing.T) {
	w := newComputerWorld(accesslib.RoleOperator)
	s := computerSvc(t, w)
	computer := s.computerToken(testComputerUID)
	resp, body := s.callPerson(t, PersonVerifyPath, "", s.intakeToken(), asksAbout(computer))
	var got PersonVerifyResponse
	if err := json.Unmarshal(body, &got); err != nil || resp.StatusCode != http.StatusOK || got != (PersonVerifyResponse{testComputerPerson, testLauncherSub}) {
		t.Fatalf("answered %d %s", resp.StatusCode, body)
	}
	if line := s.onlyAuditLine(t); auditField(line, "purpose") != PurposePersonVerify || auditField(line, "status") != StatusOK || auditField(line, "caller") != testIntakeAccount {
		t.Errorf("audit line = %v", line)
	}

	for name, tok := range map[string]func(*svc) string{
		"job":      func(s *svc) string { return s.jobToken() },
		"person":   func(s *svc) string { return s.personToken(testPersonAccount) },
		"launcher": func(s *svc) string { return s.launcherToken() },
		"shared account": func(s *svc) string {
			return s.personToken(serviceAccountEmail(computersession.OperatorAccountID, testFirebase))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := computerSvc(t, w)
			resp, body := s.callPerson(t, PersonVerifyPath, "", tok(s), asksAbout(computer))
			if e := refusal(t, resp.StatusCode, body); resp.StatusCode != StatusUnverified || e.Error != ErrorUnverifiedJobIdentity {
				t.Errorf("answered %d %s", resp.StatusCode, body)
			}
			if line := s.onlyAuditLine(t); auditField(line, "purpose") != PurposePersonVerify || auditField(line, "status") != ErrorUnverifiedJobIdentity {
				t.Errorf("audit line = %v", line)
			}
		})
	}
	// A computer, a run and a build prove no caller here, so there is no line.
	s = computerSvc(t, w)
	for _, tok := range []string{computer, s.runToken()} {
		if resp, body := s.callPerson(t, PersonVerifyPath, "", tok, asksAbout(computer)); resp.StatusCode != StatusUnverified {
			t.Errorf("answered %d %s", resp.StatusCode, body)
		}
	}
	if lines := s.auditLines(t); len(lines) != 0 {
		t.Errorf("wrote %v", lines)
	}
}

func TestPersonVerifyRefusalsWriteOneLine(t *testing.T) {
	for _, tc := range []struct {
		name   string
		break_ func(*computerWorld)
		ask    func(*svc) func(*http.Request)
		status int
		typ    string
	}{
		{"a phone", nil, func(s *svc) func(*http.Request) { return asksAbout(s.computerToken(testPhoneUID)) }, StatusUnverified, identitywire.RefusalCallerNotAdmitted},
		{"a run", nil, func(s *svc) func(*http.Request) { return asksAbout(s.runToken()) }, StatusUnverified, identitywire.RefusalCallerNotAdmitted},
		{"a Google token", nil, func(s *svc) func(*http.Request) { return asksAbout(s.launcherToken()) }, StatusUnverified, identitywire.RefusalCallerNotAdmitted},
		{"nobody", nil, func(*svc) func(*http.Request) { return func(*http.Request) {} }, StatusRequestRefused, ErrorRequestRefused},
		{"no roster", func(w *computerWorld) { w.readErr = errors.New("away") }, func(s *svc) func(*http.Request) { return asksAbout(s.computerToken(testComputerUID)) }, StatusUnavailable, ErrorStateUnavailable},
		{"a run's header", nil, func(s *svc) func(*http.Request) {
			return func(r *http.Request) {
				asksAbout(s.computerToken(testComputerUID))(r)
				r.Header.Set(HeaderRunIdentity, "x")
			}
		}, StatusUnverified, ErrorUnverifiedRunIdentity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newComputerWorld(accesslib.RoleOperator)
			if tc.break_ != nil {
				tc.break_(w)
			}
			s := computerSvc(t, w)
			resp, body := s.callPerson(t, PersonVerifyPath, "", s.intakeToken(), tc.ask(s))
			if e := refusal(t, resp.StatusCode, body); resp.StatusCode != tc.status || e.Error != tc.typ {
				t.Errorf("answered %d %s, want %d %s", resp.StatusCode, body, tc.status, tc.typ)
			}
			if line := s.onlyAuditLine(t); auditField(line, "purpose") != PurposePersonVerify || auditField(line, "caller") != testIntakeAccount {
				t.Errorf("audit line = %v", line)
			}
		})
	}
}

func TestPersonVerifyRemoteCallers(t *testing.T) {
	w := newComputerWorld(accesslib.RoleOperator)
	s := computerSvc(t, w)
	local, err := NewLaunchers(LauncherConfig{Audience: "https://intake.example.invalid", Accounts: []string{testLauncherAccount}, Keys: s.jobKeys, Now: s.auth.now})
	if err != nil {
		t.Fatal(err)
	}
	callers := RemoteCallers{Local: local, URL: s.http.URL, Token: func(_ context.Context, audience string) (string, error) {
		if audience != s.http.URL {
			t.Errorf("asked for a token for %q", audience)
		}
		return s.intakeToken(), nil
	}}
	ctx := context.Background()
	ask := func(c RemoteCallers, tok string, want LauncherCaller, wantErr error) {
		t.Helper()
		if got, err := c.VerifyLauncher(ctx, tok); got != want || !errors.Is(err, wantErr) {
			t.Errorf("answered %+v, %v; want %+v, %v", got, err, want, wantErr)
		}
	}
	computer := s.computerToken(testComputerUID)
	ask(callers, computer, LauncherCaller{Account: testComputerPerson, Sub: testLauncherSub, Computer: true}, nil)
	ask(callers, s.launcherToken(), LauncherCaller{Account: testLauncherAccount, Sub: testLauncherSub}, nil)
	ask(callers, s.computerToken(testPhoneUID), LauncherCaller{}, ErrUnverifiedJob)

	w.readErr = errors.New("away")
	ask(callers, computer, LauncherCaller{}, ErrUnavailable)
	w.readErr = nil

	// The intake's own refusal is this installation's fault, not the person's.
	stranger := callers
	stranger.Token = func(context.Context, string) (string, error) { return s.jobToken(), nil }
	ask(stranger, computer, LauncherCaller{}, ErrUnavailable)
	ask(RemoteCallers{Local: local}, computer, LauncherCaller{}, ErrUnavailable)

	for _, answer := range []string{`{}`, `not json`, `{"account":"` + testIntakeAccount + `","sub":"1"}`} {
		odd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(answer)) }))
		c := callers
		c.URL, c.Token = odd.URL, func(context.Context, string) (string, error) { return "own", nil }
		ask(c, computer, LauncherCaller{}, ErrUnavailable)
		odd.Close()
	}
}
