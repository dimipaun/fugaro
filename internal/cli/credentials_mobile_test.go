package cli

//fugaro:labels credentials

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	infraTF "github.com/dimipaun/fugaro/internal/infra/tf"
)

// The public mobile service's argv is the one fact of the installation module
// that a plan cannot check: the module starts a container with
// `credentials serve --mobile` (mobile plan task P5; D2782 as amended by F31,
// O8), and whether this binary RUNS that command is a fact of internal/cli's
// own tree — cobra answers a flag it does not define with `unknown flag:
// --mobile`, so the revision never becomes ready and the apply that created it
// fails, on an installation whose runs are doing nothing wrong. The mode is
// I1's, and it has landed: `credentials serve` knows --mobile, so what this
// test holds now is the ONE direction that can still be wrong — a plan that
// starts the container while the binary cannot run the argv.
//
// The switch (var.enable_mobile_service, and its root's own) stays OFF by
// default: `fugaro update` writes it, after the node the process starts from
// (update_mobile.go), so no other apply starts a service that cannot run.
//
// Three sides, one fact. The argv is read from internal/infra/tf, which is what
// the cover holds every plan of this service to (mobileServiceArgs), and from
// the module's own container block — two languages, one string, which nothing
// but a comparison can hold together (the shape
// TestCredentialsServiceEnvIsTheDeploymentsOwn uses for the seven environment
// names). The switch's default is read from the module's variable, because a
// default is what an installation that writes no such key gets, and that is
// every installation until its update writes the key (update_mobile.go). The command tree is the REAL one — NewRootCmd, not a command built
// for a test — because what the container runs is the built binary.
//
// Mutation (verified, run and restored): removing the args line from
// mobile_service.tf fails the first comparison; removing --mobile from
// newCredentialsServeCmd with the switch on fails the second.
func TestMobileServiceIsOffUntilThisBinaryRunsIt(t *testing.T) {
	const module = "deploy/terraform/gcp/modules/installation/mobile_service.tf"
	src := readRepoFile(t, module)
	args := infraTF.MobileServiceArgs()

	// The module's own container block, and not a sentence of its header: the
	// argv the plan carries is what the platform starts.
	literal := regexp.MustCompile(`args\s*=\s*\[([^\]]*)\]`).FindStringSubmatch(src)
	if literal == nil {
		t.Fatalf("%s writes no args for the mobile service's container: without them the image's default command serves the credentials routes at a public URL, which is the outcome F31 exists to prevent — and this test cannot read the argv the plan carries", module)
	}
	var inModule []string
	for _, m := range regexp.MustCompile(`"([^"]*)"`).FindAllStringSubmatch(literal[1], -1) {
		inModule = append(inModule, m[1])
	}
	if !slices.Equal(inModule, args) {
		t.Errorf("%s starts the container with %v, internal/infra/tf's MobileServiceArgs is %v: the cover refuses any other argv on this service (mobileServiceChange), so a drift here is a plan nobody would apply", module, inModule, args)
	}

	// The command tree the image's own binary has, and the one question this
	// test asked it: does `credentials serve` know the mode?
	if len(args) < 3 || args[1] != "serve" {
		t.Fatalf("the mobile service's argv is %v, which is not `credentials serve <flag>`: this test reads the subcommand and the flag off it", args)
	}
	serve := findSub(t, findSub(t, NewRootCmd(), args[0]), args[1])
	runnable := serve.ParseFlags(args[2:]) == nil

	// ... and the switch that decides whether anything starts it. The module's
	// default, and the root's, because a tfvars key is what an operator's own
	// file carries and the module's variable is what it is passed into.
	on := variableBoolDefault(t, "deploy/terraform/gcp/modules/installation/variables.tf", "enable_mobile_service")
	if rootOn := variableBoolDefault(t, "deploy/terraform/gcp/roots/installation/variables.tf", "enable_mobile_service"); rootOn != on {
		t.Errorf("the installation root's enable_mobile_service defaults to %v and the module's to %v: the root passes its own value through (roots/installation/main.tf), so the two defaults are one switch and a second spelling is an installation whose tfvars say one thing and whose module does another", rootOn, on)
	}
	if on && !runnable {
		t.Errorf("the module starts the mobile service with %v, and this binary's `%s %s` does not run it (ParseFlags: unknown flag): every installation that turned the switch on would get a revision that never becomes ready, and `fugaro update` would fail on the service it had just created — the mode (internal/cli/credentials_serve.go, I1) has to run the argv the module writes before the switch is turned on", args, args[0], args[1])
	}
}

// TestCredentialsMobileNamesTheVariableNotItsValue: the refusal of a bad
// database URL names the variable and never echoes what it holds.
func TestCredentialsMobileNamesTheVariableNotItsValue(t *testing.T) {
	getenv := func(k string) string {
		if k == envRTDBURL {
			return "https://fakevalue.example.com"
		}
		return "set"
	}
	_, err := mobileServiceConfig(context.Background(), getenv, io.Discard)
	if err == nil || !strings.Contains(err.Error(), envRTDBURL) || strings.Contains(err.Error(), "fakevalue") {
		t.Fatalf("err = %v, want it to name %s and not its value", err, envRTDBURL)
	}
}

// mobileServiceFakes is a deployment the public service starts on: its environment,
// its signer, Firebase and a database that holds its deployment node.
func mobileServiceFakes(t *testing.T) (*gcpfake.RTDB, *gcpfake.IAMCredentials) {
	t.Helper()
	for _, n := range credentialsServiceEnvNames {
		t.Setenv(n, credentialsServeEnv[n])
	}
	t.Setenv(envFirebaseAPIKey, "a-web-key")
	t.Setenv("K_REVISION", "fugaro-mobile-00002-abc")
	signer := "fugaro-token-signer@" + credentialsServeEnv[envFirebaseFP] + ".iam.gserviceaccount.com"
	iam, db := gcpfake.NewIAMCredentials(t), gcpfake.NewRTDB(t)
	iam.AddSigner(signer)
	firebase := gcpfake.NewIdentityToolkit(t, iam, "a-web-key", credentialsServeEnv[envFirebaseFP])
	db.Set(mobileDeploymentPath, map[string]any{
		"endpoint": "https://mobile.example.com", "api_key": "an-api-key",
		"challenge_key": base64.RawURLEncoding.EncodeToString(make([]byte, mobileChallengeKeyBytes)),
	})
	fakeCredentialsService(t)
	credentialsTest.tokens = func(context.Context) (oauth2.TokenSource, error) {
		return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "the-service-account"}), nil
	}
	credentials := sessionRoute(t, signer, iam.URL)
	credentialsTest.mobile = func(cfg *token.Config, url *string, signer *credsvc.SessionSigner) {
		cfg.IdentityURL, cfg.SecureTokenURL, *url = firebase.URL, firebase.URL, db.URL
		if signer.URL != credentialsServeEnv[envCredentialsServiceURL] {
			t.Errorf("the public service asks %q to sign", signer.URL)
		}
		signer.URL, signer.Client = credentials.URL, credentials.Client()
		signer.IDToken = func(context.Context, string) (string, error) { return "own", nil }
	}
	return db, iam
}

// sessionRoute is the credentials service's session route, whose admission
// internal/credsvc tests.
func sessionRoute(t *testing.T, signer, iamURL string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req identitywire.SessionRequest
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != identitywire.SessionPath || identitywire.DecodeStrict(body, &req) != nil || req.Validate() != nil {
			t.Errorf("asked %s with %s", r.URL.Path, body)
		}
		s, err := token.NewIAMSigner(signer, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "the-credentials-service"}), token.WithIAMEndpoint(iamURL))
		if err != nil {
			t.Error(err)
		}
		var ans identitywire.SessionResponse
		if req.Kind == identitywire.SessionService {
			ans.Token, err = token.MintService(r.Context(), s, rules.PublicServiceUID, rules.PublicServiceClaim, credentialsServeEnv[envProject], time.Now())
		} else {
			var dev token.DeviceToken
			dev, err = token.MintDeviceForUID(r.Context(), s, req.UID, req.Role, time.Now())
			ans.Token = dev.Token
		}
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(ans)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The public service reaches the database with its own token and never as its
// account, and leaves the mark `fugaro update` takes the database role away on. It
// waits out a signing that fails at first, and does not start without one.
func TestCredentialsMobileReachesTheDatabaseAsItself(t *testing.T) {
	wait, poll := mobileGrantWait, mobileGrantPoll
	mobileGrantWait, mobileGrantPoll = 5*time.Second, time.Millisecond
	t.Cleanup(func() { mobileGrantWait, mobileGrantPoll = wait, poll })
	db, iam := mobileServiceFakes(t)
	mark := credsvc.MobileReachPath("fugaro-mobile-00002-abc")
	iam.Refuse(http.StatusForbidden, "PERMISSION_DENIED", "", "")
	time.AfterFunc(50*time.Millisecond, func() { iam.Refuse(0, "", "", "") })
	if _, err := mobileServiceConfig(context.Background(), os.Getenv, io.Discard); err != nil {
		t.Fatal(err)
	}
	if db.Value(mark) == nil {
		t.Error("the revision left no mark that it reaches the database")
	}
	// The rules compare the claim with /fugaro/project, the project's name: its Firebase
	// project's ID is another value.
	if credentialsServeEnv[envProject] == credentialsServeEnv[envFirebaseFP] {
		t.Fatal("the fixture's two names are one, so it cannot tell them apart")
	}
	for _, c := range db.Credentials() {
		tok, ok := strings.CutPrefix(c, "auth:")
		var claims map[string]any
		if !ok || json.Unmarshal([]byte(decodedPayload(t, tok)), &claims) != nil || claims["user_id"] != rules.PublicServiceUID ||
			claims[rules.PublicServiceClaim] != credentialsServeEnv[envProject] {
			t.Errorf("the database was asked as %v with %s %v, want the service's own token naming %s", claims["user_id"], rules.PublicServiceClaim,
				claims[rules.PublicServiceClaim], credentialsServeEnv[envProject])
		}
	}

	db.Set(mark, nil)
	db.Deny(mark)
	if _, err := mobileServiceConfig(context.Background(), os.Getenv, io.Discard); err == nil {
		t.Error("started with no write to the database")
	}
	mobileGrantWait = 20 * time.Millisecond
	iam.Refuse(http.StatusForbidden, "PERMISSION_DENIED", "", "")
	if _, err := mobileServiceConfig(context.Background(), os.Getenv, io.Discard); err == nil || !strings.Contains(err.Error(), "could not sign in to the database") {
		t.Errorf("with no signer: %v", err)
	}
	t.Setenv(envFirebaseAPIKey, "")
	if _, err := mobileServiceConfig(context.Background(), os.Getenv, io.Discard); err == nil || !strings.Contains(err.Error(), envFirebaseAPIKey) {
		t.Errorf("with no web API key: %v", err)
	}
}

// The token the service really signs is what the rules a real update deploys admit, over
// a database that names the project as an update does. The rules package's
// TestPublicServiceWorksUnderItsOwnRules names the emulator and runs this.
func TestCredentialsMobileStartsUnderTheDeployedRules(t *testing.T) {
	emulator := os.Getenv("RULES_EMULATOR_URL")
	if emulator == "" {
		t.Skip("no Realtime Database emulator named")
	}
	target, err := url.Parse(emulator)
	if err != nil {
		t.Fatal(err)
	}
	ns := fmt.Sprintf("demo-fugaro-cli-%d", os.Getpid())
	db, _ := mobileServiceFakes(t)
	// rtdb.New keeps no query, and the emulator takes its namespace from one.
	proxy := httptest.NewServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		q := r.Out.URL.Query()
		q.Set("ns", ns)
		r.Out.URL.RawQuery = q.Encode()
	}})
	t.Cleanup(proxy.Close)
	owner := func(method, path string, body []byte) string {
		t.Helper()
		req, err := http.NewRequest(method, proxy.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer owner")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		answer, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, answer)
		}
		return string(answer)
	}
	doc, err := rules.Generate()
	if err != nil {
		t.Fatal(err)
	}
	owner(http.MethodPut, "/.settings/rules.json", doc)
	name, _ := json.Marshal(credentialsServeEnv[envProject])
	owner(http.MethodPut, "/"+budget.PathProject+".json", name)
	node, _ := json.Marshal(db.Value(mobileDeploymentPath))
	owner(http.MethodPut, "/"+mobileDeploymentPath+".json", node)

	faked := credentialsTest.mobile
	credentialsTest.mobile = func(cfg *token.Config, databaseURL *string, signer *credsvc.SessionSigner) {
		faked(cfg, databaseURL, signer)
		*databaseURL = proxy.URL
	}
	if _, err := mobileServiceConfig(context.Background(), os.Getenv, io.Discard); err != nil {
		t.Fatalf("the rules refuse the service's own token: %v", err)
	}
	if owner(http.MethodGet, "/"+credsvc.MobileReachPath("fugaro-mobile-00002-abc")+".json", nil) == "null" {
		t.Error("the revision left no mark")
	}
}

func decodedPayload(t *testing.T, jwt string) string {
	t.Helper()
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatal("not a JWT")
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestCredentialsMobileReadsTheOwnerAndThePriorDevice: the mobile mode hands its
// routes the implicit admins as the members a roster is matched by, and a verifier
// for the phone a pairing replaces.
func TestCredentialsMobileReadsTheOwnerAndThePriorDevice(t *testing.T) {
	db, _ := mobileServiceFakes(t)
	t.Setenv(envImplicitAdmins, `["owner@example.com"]`)
	cfg, err := mobileServiceConfig(context.Background(), os.Getenv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Mobile.Pair.ImplicitAdmins; !slices.Equal(got, []string{"user:owner@example.com"}) {
		t.Errorf("the implicit admins are %q", got)
	}
	if cfg.Mobile.Pair.DeviceTokens == nil {
		t.Error("no verifier for the phone a pairing replaces")
	}
	computers := cfg.Mobile.Computers
	if got, err := computers.Deployment(context.Background()); err != nil || !reflect.DeepEqual(got, credsvc.ComputerDeployment{}) {
		t.Errorf("before update writes them, the computer keys read %+v, %v", got, err)
	}
	for k, v := range map[string]any{"gcp_project": "p", "region": "r", "services": []any{"https://a"}, "config": "c"} {
		db.Set(mobileDeploymentPath+"/"+k, v)
	}
	want := credsvc.ComputerDeployment{GCPProject: "p", Region: "r", Services: []string{"https://a"}, Config: "c"}
	if got, err := computers.Deployment(context.Background()); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the computer keys read %+v, %v with no restart", got, err)
	}
}

// TestCredentialsMobileLendsWithTheCloudPlatformScope: IAM Credentials refuses a token
// of any other scope.
func TestCredentialsMobileLendsWithTheCloudPlatformScope(t *testing.T) {
	mobileServiceFakes(t)
	oldSource, oldTransport := serviceTokenSource, http.DefaultTransport
	t.Cleanup(func() { serviceTokenSource, http.DefaultTransport = oldSource, oldTransport })
	// The token's text is its scopes, so whoever presents it says what it was built with.
	serviceTokenSource = func(_ context.Context, scopes ...string) (oauth2.TokenSource, error) {
		return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: strings.Join(scopes, ",")}), nil
	}
	credentialsTest.tokens = nil
	cfg, err := mobileServiceConfig(context.Background(), os.Getenv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}

	presented := map[string]string{}
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		_, method, _ := strings.Cut(r.URL.Path, ":")
		presented[method] = r.Header.Get("Authorization")
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r,
			Body: io.NopCloser(strings.NewReader(`{"accessToken":"a","expireTime":"2027-01-01T00:00:00Z","token":"i"}`))}, nil
	})
	if _, _, _, err := cfg.Mobile.Computers.Tokens.Lend(context.Background(), "v@p.iam.gserviceaccount.com", []string{"https://a"}); err != nil {
		t.Error(err)
	}
	for _, method := range []string{"generateAccessToken", "generateIdToken"} {
		if presented[method] != "Bearer "+cloudPlatformScope {
			t.Errorf("%s was called with %q, want the cloud-platform scope", method, presented[method])
		}
	}
}

// variableBoolDefault is a root's or a module's default for a bool variable,
// read off the file: a default is the value every installation that writes no
// such key gets, which is the whole of what this test needs to know about a
// switch the CLI has no writer for yet. It fails when the variable is not
// there, because a test that read "false" out of a missing block would pass on
// a tree where the switch had never been written.
func variableBoolDefault(t *testing.T, path, name string) bool {
	t.Helper()
	src := readRepoFile(t, path)
	block := regexp.MustCompile(`(?s)variable "` + name + `" \{(.*?)\n\}`).FindStringSubmatch(src)
	if block == nil {
		t.Fatalf("%s declares no variable %q: this test reads that variable's default, and a tree without it is one where the mobile service has no switch at all", path, name)
	}
	m := regexp.MustCompile(`(?m)^\s*default\s*=\s*(true|false)\s*$`).FindStringSubmatch(block[1])
	if m == nil {
		t.Fatalf("%s's variable %q has no bool default: an installation that writes no key gets the module's own default, and a variable without one is required", path, name)
	}
	return m[1] == "true"
}
