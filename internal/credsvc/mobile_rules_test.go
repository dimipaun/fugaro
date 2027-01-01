package credsvc

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// rulesEmulatorEnv names a running Realtime Database emulator. The rules package's
// TestPublicServiceWorksUnderItsOwnRules sets it and runs this package's tests, so
// every call they make is also judged by the rules, as the public service.
const rulesEmulatorEnv = "RULES_EMULATOR_URL"

// The project's name, which the rules compare the claim with, and its Firebase
// project's ID, which is another value.
const (
	rulesProject  = "e2e"
	rulesFirebase = "demo-fugaro"
)

// rulesShared is the one emulator database of this process: each keeps its own parsed
// rules, and one per test runs the emulator out of memory. Every request replaces
// what it holds, so rulesShared's lock is what keeps two tests apart.
var rulesShared struct {
	sync.Mutex
	deployed bool
}

// newMobileDB is the public service's client of db.
func newMobileDB(t *testing.T, db *gcpfake.RTDB) *rtdb.Client {
	t.Helper()
	var opts []rtdb.Option
	if emulator := os.Getenv(rulesEmulatorEnv); emulator != "" {
		j := &rulesJudge{t: t, db: db, url: emulator, ns: fmt.Sprintf("demo-fugaro-credsvc-%d", os.Getpid())}
		if err := j.deploy(); err != nil {
			t.Fatal(err)
		}
		opts = append(opts, rtdb.WithHTTPClient(&http.Client{Transport: j}))
	}
	client, err := rtdb.New(db.URL, rtdb.Auth{IDToken: func() string { return "" }}, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// rulesJudge sends each request to the emulator first, over a copy of the fake
// database as it stands, and fails the test when the rules refuse it.
type rulesJudge struct {
	t   *testing.T
	db  *gcpfake.RTDB
	url string
	ns  string
}

func (j *rulesJudge) deploy() error {
	rulesShared.Lock()
	defer rulesShared.Unlock()
	if rulesShared.deployed {
		return nil
	}
	doc, err := rules.Generate()
	if err != nil {
		return err
	}
	if err := j.send(http.MethodPut, "/.settings/rules.json", "", doc); err != nil {
		return err
	}
	rulesShared.deployed = true
	return nil
}

func (j *rulesJudge) RoundTrip(r *http.Request) (*http.Response, error) {
	rulesShared.Lock()
	defer rulesShared.Unlock()
	var body []byte
	if r.Body != nil {
		var err error
		if body, err = io.ReadAll(r.Body); err != nil {
			return nil, err
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	tree, _ := j.db.Value("").(map[string]any)
	with := map[string]any{"fugaro": map[string]any{"project": rulesProject}}
	for k, v := range tree {
		with[k] = v
	}
	state, err := json.Marshal(with)
	if err != nil {
		return nil, err
	}
	if err := j.send(http.MethodPut, "/.json", "", state); err != nil {
		return nil, err
	}
	claims, _ := json.Marshal(map[string]any{"sub": rules.PublicServiceUID, "user_id": rules.PublicServiceUID, "uid": rules.PublicServiceUID,
		rules.PublicServiceClaim: rulesProject, "iat": 1, "exp": 1 << 40, "aud": rulesFirebase, "iss": "https://securetoken.google.com/" + rulesFirebase})
	token := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`)) + "." + base64.RawURLEncoding.EncodeToString(claims) + "."
	verdict := j.send(r.Method, r.URL.EscapedPath(), token, body)
	resp, err := http.DefaultTransport.RoundTrip(r)
	// A lost compare-and-set is answered before any rule is read.
	if verdict != nil && (err != nil || resp.StatusCode != http.StatusPreconditionFailed) {
		j.t.Error(verdict)
	}
	return resp, err
}

// send is a call as the service with a token, and past the rules without one.
func (j *rulesJudge) send(method, path, token string, body []byte) error {
	req, err := http.NewRequest(method, j.url+path+"?ns="+j.ns, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if token == "" {
		req.Header.Set("Authorization", "Bearer owner")
	} else {
		req.URL.RawQuery += "&auth=" + token
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the rules answer the public service's %s %s with %d: %s\n%s", method, path, resp.StatusCode, answer, body)
	}
	return nil
}
