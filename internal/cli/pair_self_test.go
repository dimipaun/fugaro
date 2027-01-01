package cli

//fugaro:labels pair

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/googlecred"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mobilesession"
)

const pairSelfToken = "the-members-own-sign-in"

// pairMobileService stands in for the project's mobile service at its real
// address, opens the member's path and signs the caller in.
func pairMobileService(t *testing.T, answer http.HandlerFunc) *[]*http.Request {
	t.Helper()
	asked := &[]*http.Request{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.TrimSpace(string(body)) != "{}" {
			t.Errorf("the call carries %s, want nothing", body)
		}
		*asked = append(*asked, r)
		answer(w, r)
	}))
	t.Cleanup(srv.Close)

	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		// Only this package's own fakes are on loopback.
		if strings.HasPrefix(addr, mobileServiceName+"-") {
			addr = srv.Listener.Addr().String()
		} else if !strings.HasPrefix(addr, "127.0.0.1:") {
			t.Errorf("the command called %s", addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	prevTransport, prevIdentity, prevOpen := http.DefaultTransport, pairIdentity, pairSelfCodesOpen
	http.DefaultTransport = tr
	pairIdentity = func(context.Context, string) (personMint, error) { return personMint{Token: pairSelfToken}, nil }
	pairSelfCodesOpen = true
	t.Cleanup(func() {
		http.DefaultTransport, pairIdentity, pairSelfCodesOpen = prevTransport, prevIdentity, prevOpen
	})
	return asked
}

func pairSelfAnswer(endpoint string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(mobilesession.SelfCodeResponse{
			Endpoint: endpoint, Email: pairLauncher, Nonce: "a-nonce", ConsumerKeyFingerprint: "a-fingerprint", ExpiresAt: pairT0.Add(10 * time.Minute),
		})
	}
}

// Another test's rig closes this, so what ships is read before any runs.
var pairSelfCodesAsReleased = pairSelfCodesOpen

func TestPairSelfCodeIsOpenInThisRelease(t *testing.T) {
	if !pairSelfCodesAsReleased {
		t.Fatal("`fugaro pair` asks the mobile service for the caller's code")
	}
}

// A teammate with no local config, no reach into the database and no right to
// read the Cloud Run service gets their own code.
func TestPairSelfCodeNeedsNoRights(t *testing.T) {
	// Read before the rig leaves this directory.
	schema := pairSchema(t)
	teammateRig(t, fenceOwnAddress, false)
	noCloudRun := fenceAPIServer(t, http.StatusForbidden, "Permission denied.")
	fetch := sharedFetch
	sharedFetch = func(ctx context.Context, getenv func(string) string, now time.Time, name, gcp string) (*localcfg.Config, string, error) {
		c, note, err := fetch(ctx, getenv, now, name, gcp)
		if err == nil {
			c.Endpoints.Run = noCloudRun
		}
		return c, note, err
	}
	t.Cleanup(func() { sharedFetch = fetch })
	budgetTransport = pairNoDatabase{}
	endpoint := strings.Replace(fenceOwnAddress, "fugaro-credentials", mobileServiceName, 1)
	asked := pairMobileService(t, pairSelfAnswer(endpoint))

	out, errOut, err := execute(t, "pair", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if len(*asked) != 1 {
		t.Fatalf("the service was asked %d times", len(*asked))
	}
	r := (*asked)[0]
	if "https://"+r.Host != endpoint || r.Method != http.MethodPost || r.URL.Path != mobilesession.RouteSelfCode ||
		r.Header.Get(credsvc.HeaderPersonIdentity) != pairSelfToken || r.Header.Get("Authorization") != "" {
		t.Errorf("the call was %s %s%s with %v", r.Method, r.Host, r.URL.Path, r.Header)
	}

	line := strings.TrimSpace(out)
	v, err := jsonschema.UnmarshalJSON(strings.NewReader(line))
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(v); err != nil {
		t.Errorf("the event does not match the schema: %v", err)
	}
	var e pairEvent
	if err := json.Unmarshal([]byte(line), &e); err != nil {
		t.Fatal(err)
	}
	var code pairInviteQR
	if err := json.Unmarshal([]byte(e.Payload), &code); err != nil {
		t.Fatal(err)
	}
	want := pairInviteQR{V: pairQRVersion, Endpoint: endpoint, Email: pairLauncher, Nonce: "a-nonce", ConsumerKeyFingerprint: "a-fingerprint"}
	if e.Event != pairEventSelfCode || code != want {
		t.Errorf("the event is %q with %+v, want %+v", e.Event, code, want)
	}
}

// pairNoDatabase refuses every database call, as the rules do a viewer.
type pairNoDatabase struct{}

func (pairNoDatabase) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":"Permission denied"}`)), Request: r}, nil
}

// Only a bare `fugaro pair` asks the service: --email names the invitation, or the
// terminal pairing of the caller's own address.
func TestPairEmailNeverAsksForASelfCode(t *testing.T) {
	for _, email := range []string{pairLauncher, pairMe} {
		f := newPairFixture(t, pairMe, pairInviteEndpoint)
		pairMobileService(t, pairSelfAnswer(pairInviteEndpointURL))
		// Another project's database refuses both; the service would answer a code.
		f.db.Set("fugaro/project", "borealis")
		if out, _, err := pairRun(t, "--json", "--email", email); err == nil || strings.Contains(out, pairEventSelfCode) {
			t.Errorf("--email %s asked for a self code: %v\n%s", email, err, out)
		}
	}
}

func TestPairSelfCodeIsDrawn(t *testing.T) {
	newPairFixture(t, pairLauncher, pairInviteEndpoint)
	pairMobileService(t, pairSelfAnswer(pairInviteEndpointURL))
	out, _, err := pairRun(t)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "█") || !strings.Contains(out, "signed in as "+pairLauncher) {
		t.Errorf("no code was drawn:\n%s", out)
	}
}

func TestPairSelfCodeRefusals(t *testing.T) {
	refuse := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		}
	}
	noAnswer := func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }
	for name, c := range map[string]struct {
		answer http.HandlerFunc
		args   []string
		code   string
		exit   int
		says   string
	}{
		"not a member":     {refuse(403, `{"code":"not_a_member"}`), nil, pairRefusedSelfMember, ExitUserError, "ask an admin to invite you"},
		"strict":           {refuse(403, `{"code":"strict_needs_admin"}`), nil, pairRefusedSelfStrict, ExitUserError, "ask your admin for a code"},
		"mobile off":       {refuse(403, `{"code":"mobile_disabled"}`), nil, pairRefusedSelfOff, ExitUserError, "fugaro settings set mobile.enabled true"},
		"sign-in refused":  {refuse(403, `{"error":"unverified_job_identity"}`), nil, pairRefusedSelfSignIn, ExitUserError, "gcloud auth application-default login"},
		"an older service": {refuse(404, `{"error":"not_found"}`), nil, pairRefusedSelfService, ExitUserError, "ask an admin to run `fugaro update`"},
		"a failure":        {refuse(503, `{"code":"not_a_member"}`), nil, pairRefusedUnreachable, ExitRemoteError, "try again"},
		"another 403":      {refuse(403, `<html>`), nil, pairRefusedUnreachable, ExitRemoteError, "answered 403"},
		"unreachable":      {noAnswer, nil, pairRefusedUnreachable, ExitRemoteError, "could not be reached"},
		"no nonce":         {refuse(200, `{"endpoint":"https://m.example.com","email":"a@example.com"}`), nil, pairRefusedSelfAnswer, ExitRemoteError, "no usable code"},
		"a role":           {refuse(500, ``), []string{"--role", "viewer"}, pairRefusedSelfFlag, ExitUserError, "drop --name and --role"},
	} {
		t.Run(name, func(t *testing.T) {
			newPairFixture(t, pairLauncher, pairInviteEndpoint)
			asked := pairMobileService(t, c.answer)
			out, _, err := pairRun(t, append([]string{"--json"}, c.args...)...)
			if err == nil || ExitCode(err) != c.exit {
				t.Fatalf("err = %v, want exit %d", err, c.exit)
			}
			events := pairLines(t, out)
			if len(events) != 1 || events[0].Code != c.code || !strings.Contains(events[0].Reason, c.says) {
				t.Errorf("events = %+v, want one %s saying %q", events, c.code, c.says)
			}
			if len(events[0].Reason) > 140 || strings.Contains(events[0].Reason, pairSelfToken) {
				t.Errorf("the refusal is %q", events[0].Reason)
			}
			if c.args != nil && len(*asked) != 0 {
				t.Error("a refused flag still asked the service")
			}
		})
	}

	t.Run("no service address", func(t *testing.T) {
		newPairFixture(t, pairLauncher)
		pairMobileService(t, noAnswer)
		if code := pairRefusedCode(t, nil); code != pairRefusedSelfEndpoint {
			t.Errorf("code = %q", code)
		}
	})
	t.Run("not signed in", func(t *testing.T) {
		newPairFixture(t, pairLauncher, pairInviteEndpoint)
		pairMobileService(t, noAnswer)
		pairIdentity = func(context.Context, string) (personMint, error) {
			return personMint{}, userErr("run `gcloud auth application-default login`")
		}
		if code := pairRefusedCode(t, nil); code != pairRefusedSelfSignIn {
			t.Errorf("code = %q", code)
		}
	})
}

// The shared config names the service's address, so one that is not Cloud Run's
// is refused before the member's sign-in is asked for.
func TestPairSelfCodeSendsTheSignInToCloudRunAlone(t *testing.T) {
	for _, address := range []string{
		"https://fugaro-credentials-abc.example.com",
		"https://fugaro-credentials-abc.run.app.example.com",
		"https://fugaro-credentials-abc.a.run.app:8443",
		"http://fugaro-credentials-abc.a.run.app",
	} {
		asked := pairMobileService(t, pairSelfAnswer(address))
		pairIdentity = func(context.Context, string) (personMint, error) {
			t.Errorf("%s was given the member's sign-in", address)
			return personMint{Token: pairSelfToken}, nil
		}
		lc := &localcfg.Config{Name: "acme", CredentialsService: &localcfg.CredentialsService{URL: address}}
		cmd := &cobra.Command{}
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := pairRunSelfCode(context.Background(), cmd, &pairOptions{}, &pairEventWriter{w: io.Discard, now: pairNow}, lc); err == nil {
			t.Errorf("%s was accepted", address)
		}
		if len(*asked) != 0 {
			t.Errorf("%s was called", address)
		}
	}
}

// A redirect is an answer, never a second host that receives the sign-in.
func TestPairSelfCodeFollowsNoRedirect(t *testing.T) {
	endpoint := "https://" + mobileServiceName + "-abc.a.run.app"
	asked := pairMobileService(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, endpoint+"/elsewhere", http.StatusTemporaryRedirect)
	})
	status, _, err := pairAskSelfCode(context.Background(), endpoint, pairSelfToken)
	if err != nil || status != http.StatusTemporaryRedirect || len(*asked) != 1 {
		t.Errorf("status %d, err %v, %d calls: want the redirect itself and one call", status, err, len(*asked))
	}
}

func TestPairSelfCodeSendsOneWithoutGcloudToAnAdmin(t *testing.T) {
	newPairFixture(t, pairLauncher, pairInviteEndpoint)
	asked := pairMobileService(t, pairSelfAnswer("https://m.example.com"))
	t.Setenv(personADCPathEnv, "")
	t.Setenv("CLOUDSDK_CONFIG", t.TempDir())
	reason := func() string {
		t.Helper()
		out, _, err := pairRun(t, "--json")
		events := pairLines(t, out)
		if err == nil || len(events) != 1 || events[0].Code != pairRefusedSelfSignIn || len(events[0].Reason) > 140 {
			t.Fatalf("%v, %+v", err, events)
		}
		return events[0].Reason
	}
	pairIdentity = func(context.Context, string) (personMint, error) { return personMint{}, userErr("no gcloud") }
	if got := reason(); !strings.Contains(got, "ask an admin for an invitation") {
		t.Errorf("without gcloud: %q", got)
	}
	// gcloud's login is another person than the one signed in here.
	pairIdentity = func(context.Context, string) (personMint, error) {
		return personMint{Token: idToken("other@example.com")}, nil
	}
	googlecred.Reset() // an earlier test may have registered the project
	t.Cleanup(googlecred.Reset)
	googlecred.Register("proj-1234", func() googlecred.Provider { return adminSession{} })
	if got := reason(); !strings.Contains(got, "someone else") {
		t.Errorf("gcloud is another person: %q", got)
	}
	if len(*asked) != 0 {
		t.Error("a refused pairing still asked the service")
	}
}
