package credsvc

// The mint's tests (C2.1, D145): one installation token per call, for the
// calling job's OWN repository, with the run's own permissions, audited by
// name, and refused in every direction it cannot be served — including the one
// that matters most, a bundle that holds no App key.
//
// Everything here is hermetic (Convention 9): the GitHub API is a fake on
// loopback reached through a transport that refuses every other destination,
// and the App key and the token are built at run time (Convention 2: no
// secret-shaped literal in a test file).

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/identitywire"
)

// testAppID is the App ID a mint call carries. It is not a secret — the
// platform already passes it to a job as an environment variable — and it is
// not a credential: nothing here is signed with it.
const testAppID = "1234"

// testRecordedAppID is the App ID a project's own record holds for a
// repository, and it is a different number from testAppID on purpose: a test
// that read either for the other could not tell a mint signed as the call's App
// from one signed as the record's.
const testRecordedAppID = "4321"

// ghExpiry is the instant the fake GitHub says its token expires: an hour
// after the fixture's own clock (testNow), so github's minimum-validity rule
// (thirty minutes) is satisfied and the answer is comparable exactly.
var ghExpiry = testNow().Add(time.Hour)

// testAppKey is a real GitHub App private key for these tests: an RSA key
// generated for the run and encoded as PKCS#1 PEM, which is the form GitHub
// issues and the form github.ParsePrivateKey reads. It is generated rather
// than written down, so no test file holds a key (Convention 2), and it is
// generated once because a 2048-bit keygen is the slowest thing here.
var testAppKey = sync.OnceValue(func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic("credsvc test: generating an App key: " + err.Error())
	}
	return k
})

// appKeyPEM is that key in the PEM form the bundle holds.
func appKeyPEM(t *testing.T) string {
	t.Helper()
	return string(pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(testAppKey()),
	}))
}

// pemCore is the first line of a PEM's base64 body: the part of a private key
// that has no newline in it. A check for "the App key is in this text" has to
// use it rather than the whole PEM, because every text this test reads — an
// answer body, an audit line — is JSON, where a multi-line value's newlines are
// escaped and the PEM's own text therefore never appears. A 64-character line
// of a freshly generated key is distinctive enough that a match is the key and
// not a coincidence.
func pemCore(t *testing.T) string {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(appKeyPEM(t)), "\n")
	if len(lines) < 3 {
		t.Fatalf("the App key's PEM is not a PEM: %q", appKeyPEM(t))
	}
	return lines[1]
}

// mintBundleDoc is the installation's bundle with the GitHub App key in it:
// the fixture's own document (the model credentials) plus a private key. The
// key is written as a YAML block scalar, which is how a multi-line PEM reads
// in a document an operator wrote by hand.
func mintBundleDoc(t *testing.T) []byte {
	t.Helper()
	indented := "  " + strings.ReplaceAll(strings.TrimRight(appKeyPEM(t), "\n"), "\n", "\n  ")
	return append(testBundleDoc(t), []byte(config.GitHubAppKeySecret+": |\n"+indented+"\n")...)
}

// ---------------------------------------------------------------------------
// The fake GitHub
// ---------------------------------------------------------------------------

// ghSeen is one request the fake GitHub answered.
type ghSeen struct {
	method string
	path   string
	body   string
	auth   string
}

// ghFake stands in for api.github.com: it answers the two calls
// github.MintInstallationToken makes — the installation lookup and the token
// mint — and records what it was asked, so a test can read the repository, the
// permissions and the App ID the service sent. Any other request fails the
// test, because a mint makes these two and nothing else.
type ghFake struct {
	t   *testing.T
	srv *httptest.Server

	mu sync.Mutex
	// seen is every request the fake answered, in order.
	seen []ghSeen
	// status is the status the token call answers with. 0 is 201.
	status int
	// failBody is the body the token call answers with when status is not 2xx.
	failBody string
	// installation is the id the installation lookup answers. 0 is 777.
	installation int64
	// installations is the id the lookup answers with, by OWNER, which is what
	// a context mint needs: a run's context list may name repositories under
	// two owners, two owners are two App installations and so two tokens
	// (C5b). An owner the map does not name answers with installation.
	installations map[string]int64
	// token is the token the token call answers with.
	token string
	// expires is the instant the token call says the token expires.
	expires time.Time
}

func newGHFake(t *testing.T) *ghFake {
	t.Helper()
	f := &ghFake{t: t, token: fakeCred(t, "installation-token"), expires: ghExpiry}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *ghFake) serve(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		f.t.Errorf("reading the request body: %v", err)
	}
	f.mu.Lock()
	f.seen = append(f.seen, ghSeen{method: r.Method, path: r.URL.Path, body: string(body), auth: r.Header.Get("Authorization")})
	status, failBody, installation, token, expires := f.status, f.failBody, f.installation, f.token, f.expires
	byOwner := make(map[string]int64, len(f.installations))
	maps.Copy(byOwner, f.installations)
	f.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/installation"):
		if id := byOwner[ghOwner(r.URL.Path)]; id != 0 {
			installation = id
		}
		if installation == 0 {
			installation = 777
		}
		f.write(w, http.StatusOK, map[string]any{"id": installation})
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/access_tokens"):
		if status != 0 && status/100 != 2 {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, failBody)
			return
		}
		f.write(w, http.StatusCreated, map[string]any{
			"token":      token,
			"expires_at": expires.UTC().Format(time.RFC3339),
		})
	default:
		f.t.Errorf("the fake GitHub was asked for %s %s, and a mint makes two calls and no others", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

// ghOwner is the owner of the repository an installation lookup names, read
// out of "/repos/{owner}/{name}/installation": the segment a per-owner fake
// answers by, and the one thing about the path a fake has to read.
func ghOwner(path string) string {
	parts := strings.Split(path, "/")
	if len(parts) < 3 {
		return ""
	}
	return parts[2]
}

func (f *ghFake) write(w http.ResponseWriter, status int, body any) {
	raw, err := json.Marshal(body)
	if err != nil {
		f.t.Errorf("encoding the fake's answer: %v", err)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// requests is what the fake was asked, in order.
func (f *ghFake) requests() []ghSeen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ghSeen(nil), f.seen...)
}

// count is how many requests the fake saw.
func (f *ghFake) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.seen)
}

// both is the installation lookup and the mint, in that order, and it fails
// the test if the fake saw anything else.
func (f *ghFake) both(t *testing.T) (lookup, mint ghSeen) {
	t.Helper()
	seen := f.requests()
	if len(seen) != 2 {
		t.Fatalf("the fake GitHub saw %d requests, want the installation lookup and the mint: %v", len(seen), seen)
	}
	return seen[0], seen[1]
}

// ghTransport sends the service's GitHub calls to the fake and refuses every
// other destination. The service builds https://api.github.com itself — no
// caller and no configuration can name another host — so the destination is
// asserted here rather than assumed, and a test whose service reached
// anywhere else fails instead of leaving the process.
type ghTransport struct{ srv *httptest.Server }

func (h ghTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "api.github.com" {
		return nil, fmt.Errorf("the service sent a mint request to %s, and a mint reaches api.github.com alone", r.URL)
	}
	base, err := url.Parse(h.srv.URL)
	if err != nil {
		return nil, err
	}
	c := r.Clone(r.Context())
	c.URL.Scheme, c.URL.Host = base.Scheme, base.Host
	c.Host = base.Host
	return http.DefaultTransport.RoundTrip(c)
}

// ---------------------------------------------------------------------------
// The fixture
// ---------------------------------------------------------------------------

// newMintSvc is newSvc with a fake GitHub behind the service's client: the
// service's GitHub calls reach the fake, and every other destination is
// refused (ghTransport). mutate is newSvcWith's own hook, applied after the
// client is in place.
func newMintSvc(t *testing.T, mutate func(*svc, *Config)) (*svc, *ghFake) {
	t.Helper()
	gh := newGHFake(t)
	s := newSvcWith(t, func(sv *svc, cfg *Config) {
		cfg.Client = &http.Client{Transport: ghTransport{srv: gh.srv}}
		if mutate != nil {
			mutate(sv, cfg)
		}
	})
	return s, gh
}

// mintSvc is the whole fixture for a mint test: a service whose bundle holds
// the App key, and the fake GitHub behind it.
func mintSvc(t *testing.T, mutate func(*svc, *Config)) (*svc, *ghFake) {
	t.Helper()
	return newMintSvc(t, func(s *svc, cfg *Config) {
		s.src.docs = [][]byte{mintBundleDoc(t)}
		if mutate != nil {
			mutate(s, cfg)
		}
	})
}

// mintBody is a mint call's body, as the runner builds it.
func mintBody(appID string) string { return `{"app_id":"` + appID + `"}` }

// mintCall sends one mint call as the fixture's run and reads the answer.
func (s *svc) mintCall(t *testing.T, body string, mutate ...func(*http.Request)) (*http.Response, []byte) {
	t.Helper()
	return s.mintTokens(t, body, s.runToken(), s.jobToken(), s.job, mutate...)
}

// mintTokens is mintCall with the two identities and the reported job name
// given rather than minted, for the calls that must present one the service
// refuses.
func (s *svc) mintTokens(t *testing.T, body, runTok, jobTok, job string, mutate ...func(*http.Request)) (*http.Response, []byte) {
	t.Helper()
	resp := s.postTokens(t, MintPath, body, runTok, jobTok, job, mutate...)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading the answer: %v", err)
	}
	return resp, b
}

// mintAnswer reads a successful mint's answer strictly (Convention 6: the two
// ends of this contract are this repository's code).
func mintAnswer(t *testing.T, body []byte) MintResponse {
	t.Helper()
	var ans MintResponse
	if err := decodeStrict(body, &ans); err != nil {
		t.Fatalf("the mint's answer is not one this contract can read: %v (%s)", err, body)
	}
	return ans
}

// ---------------------------------------------------------------------------
// The mint
// ---------------------------------------------------------------------------

// TestMintForOwnRepositoryOnly is C2.1's red step, and it is the whole point
// of the endpoint: a run gets an installation token for ITS OWN repository and
// for no other.
//
// The caller names no repository — the body has one field, the App ID — so the
// repository is decided by the binding the service already made: the job
// account the caller's Google ID token verified as, whose slug must be the
// slug of the run identity's repository (review finding N1). The two halves
// below are that claim, and the repository the token names is the binding
// table's and not the caller's (TestRepositoryMintKeepsNamingTheAccountsRepository,
// which is the same claim read the other way round: the account's own
// repository, which the caller did not name and could not):
//
//   - a run of the repository its job account is bound to mints for it, and
//     GitHub is asked for exactly that repository;
//   - a run identity of ANOTHER repository, presented with a job token the
//     service admits, is refused before GitHub is reached at all.
func TestMintForOwnRepositoryOnly(t *testing.T) {
	t.Run("the run's own repository", func(t *testing.T) {
		s, gh := mintSvc(t, nil)
		runTok, jobTok := s.runToken(), s.jobToken()
		resp, body := s.mintTokens(t, mintBody(testAppID), runTok, jobTok, s.job)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the answer is %d, want 200: %s", resp.StatusCode, body)
		}
		ans := mintAnswer(t, body)
		if ans.Token != gh.token || !ans.ExpiresAt.Equal(ghExpiry) {
			t.Errorf("the answer = %+v, want the fake's token expiring %s", ans, ghExpiry)
		}
		if ans.Repository != testRepo {
			t.Errorf("the answer's repository is %q, want %q", ans.Repository, testRepo)
		}
		lookup, mint := gh.both(t)
		if want := "/repos/" + testRepoPath + "/installation"; lookup.path != want {
			t.Errorf("the installation lookup was %s, want %s", lookup.path, want)
		}
		if mint.method != http.MethodPost || mint.path != "/app/installations/777/access_tokens" {
			t.Errorf("the mint was %s %s, want the installation's own token path", mint.method, mint.path)
		}
		if !strings.Contains(mint.body, `"repositories":["aurora"]`) {
			t.Errorf("the mint asked GitHub for %s, want the run's own repository", mint.body)
		}
		// The answer carries a credential's value, so it is no-store and it
		// carries none of the forward path's headers: X-Fugaro-Tier and
		// X-Fugaro-Credential describe a credential that answered an
		// Anthropic call, and a mint has neither.
		if got := resp.Header.Get("Cache-Control"); got != "no-store" {
			t.Errorf("the answer is Cache-Control %q, want no-store: an intermediary must not cache a credential", got)
		}
		for name := range resp.Header {
			if strings.HasPrefix(name, "X-Fugaro-") {
				t.Errorf("the mint's answer carries %s, which describes a model call and not a mint", name)
			}
		}
		// The value hygiene the file's header claims — "the value is written to
		// the answer and to nothing else: no log line, no error, no header" —
		// and the App key's, which is written nowhere at all.
		//
		// A header is held to this by its VALUE and not by its name, which is
		// what the X-Fugaro- loop above cannot do: that loop names the family
		// this service owns, and a value written under a name nobody thought of
		// is the leak worth catching. The body is held to everything but the
		// token, which is the one value the answer exists to carry (and is
		// asserted above, from the parsed answer) — the App key's own PEM
		// included, because a caller that received it would hold what D145
		// exists to keep out of the job.
		//
		// The App key is looked for by pemCore and not by its whole PEM: this
		// text is JSON, and a multi-line value's newlines are escaped in it, so
		// the PEM as written never appears even when the key is right there.
		for _, secret := range []string{gh.token, pemCore(t), fakeCred(t, "default"), fakeCred(t, testAccount), fakeCred(t, "paid"), runTok, jobTok} {
			for name, values := range resp.Header {
				for _, v := range values {
					if strings.Contains(v, secret) {
						t.Errorf("the mint's answer carries a credential value in its %s header", name)
					}
				}
			}
			if strings.Contains(s.logs.String(), secret) {
				t.Errorf("a minted token's own request wrote a credential value to the service's log:\n%s", s.logs.String())
			}
			if strings.Contains(s.audit.String(), secret) {
				t.Error("the mint's audit line carries a credential value")
			}
			if secret != gh.token && strings.Contains(string(body), secret) {
				t.Errorf("the mint's answer body carries %q, and the token is the only value it may carry", secret)
			}
		}
		// The caller's own two tokens never reach GitHub: the App's JWT
		// authenticates the call, and the two identities are this service's to
		// verify and to keep (the rule C1.11's scrub keeps for a model call).
		for _, seen := range []ghSeen{lookup, mint} {
			for _, tok := range []string{runTok, jobTok} {
				if strings.Contains(seen.auth, tok) || strings.Contains(seen.body, tok) {
					t.Errorf("%s %s carried the caller's own token", seen.method, seen.path)
				}
			}
		}
	})

	t.Run("another repository's run is refused", func(t *testing.T) {
		s, gh := mintSvc(t, nil)
		// The fixture's job account is bound to testRepo; this run identity is
		// a well-formed run of the other repository — its uid spells its own
		// slug, so the run token verifies — and the pairing of the two
		// identities is what refuses it (review finding N1).
		otherSlug := testSlug(t, testOtherRepoPath)
		other := s.runToken(func(c map[string]any) {
			c["fs"] = otherSlug
			c["frp"] = testOtherRepo
			c["sub"] = "r~" + otherSlug + "~" + s.run
			c["user_id"] = c["sub"]
		})
		resp, body := s.mintTokens(t, mintBody(testAppID), other, s.jobToken(), s.job)
		if resp.StatusCode != StatusUnverified {
			t.Fatalf("the answer is %d, want %d: the run is not a run of the job's repository", resp.StatusCode, StatusUnverified)
		}
		if got := refusal(t, resp.StatusCode, body); got.Error != ErrorUnverifiedRunIdentity {
			t.Errorf("the refusal is %q, want %q", got.Error, ErrorUnverifiedRunIdentity)
		}
		if n := gh.count(); n != 0 {
			t.Errorf("GitHub saw %d requests for a run of another repository, want none", n)
		}
		// And the refusal is recorded (C1.13): the binding is asked after the
		// identity is verified, so the whole identity is known when the call is
		// refused — the run, the repository the RUN belongs to, the job and the
		// account — and the line is the mint the run asked for, because that is
		// the route it called. A mint's line always names the App key, which is
		// the credential a mint issues from and the only one this endpoint has
		// (auditMint), whether or not the bundle was read: the name is the
		// endpoint's, not a value read out of anything.
		lines := mintAuditLines(t, s)
		if len(lines) != 1 {
			t.Fatalf("the refused mint wrote %d audit lines, want exactly 1: %v", len(lines), lines)
		}
		line := lines[0]
		checkAuditShape(t, line)
		for field, want := range map[string]any{
			"purpose":    PurposeMint,
			"credential": config.GitHubAppKeySecret,
			"status":     ErrorUnverifiedRunIdentity,
			"run":        s.run,
			"repository": otherSlug,
			"job":        s.job,
			"caller":     testJobSA,
			"tier":       "",
		} {
			if got := line[field]; got != want {
				t.Errorf("the refused mint's audit line %s = %v, want %q", field, got, want)
			}
		}
	})

}

// TestRepositoryMintKeepsNamingTheAccountsRepository is F3's control, and it is
// the half of the claim that the two tests above cannot make on their own: the
// admitted job account is bound by THIS deployment to the other repository, and
// a run identity of that repository mints for it. Nothing the caller sent names
// a repository — the body has one field and a body that tries is refused — so
// what the token is scoped to, and what the answer tells the run it is for, is
// read from the binding table the service was configured with (JobAccount.Repo)
// and from nothing else.
//
// C3.9b changes which SET such a call is served and not which repository, and
// this is the test that holds the second half still: the review class resolves
// its repository through the table the pairing reads (D1066), which is this
// same table, and a repository class's answer that moved with it would be a
// mint scoped to a name the caller never named.
func TestRepositoryMintKeepsNamingTheAccountsRepository(t *testing.T) {
	otherSlug := testSlug(t, testOtherRepoPath)
	s, gh := mintSvc(t, func(_ *svc, cfg *Config) {
		cfg.JobAccounts = []JobAccount{{Email: testJobSA, Slug: otherSlug, Repo: testOtherRepo}}
	})
	other := s.runToken(func(c map[string]any) {
		c["fs"] = otherSlug
		c["frp"] = testOtherRepo
		c["sub"] = "r~" + otherSlug + "~" + s.run
		c["user_id"] = c["sub"]
	})
	resp, body := s.mintTokens(t, mintBody(testAppID), other, s.jobToken(), s.job)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the answer is %d, want 200: %s", resp.StatusCode, body)
	}
	if ans := mintAnswer(t, body); ans.Repository != testOtherRepo {
		t.Errorf("the answer's repository is %q, want the calling job's own %q", ans.Repository, testOtherRepo)
	}
	lookup, mint := gh.both(t)
	if want := "/repos/" + testOtherRepoPath + "/installation"; lookup.path != want {
		t.Errorf("the installation lookup was %s, want the calling job's own repository", lookup.path)
	}
	if !strings.Contains(mint.body, `"repositories":["borealis"]`) {
		t.Errorf("the mint asked GitHub for %s, want the calling job's own repository", mint.body)
	}
	// The line names the run's own slug, as every mint line does (C1.13), and
	// the canonical repository is the answer's field: the two spellings are
	// different strings and the line does not carry the canonical one.
	if lines := mintAuditLines(t, s); len(lines) != 1 || lines[0]["repository"] != otherSlug {
		t.Errorf("the mint's audit line = %v, want exactly one naming the run's own slug %q", lines, otherSlug)
	}
}

// TestRepositoryMintKeepsTheRunSet is F5 read for the class C3.9b leaves alone:
// a repository caller is still issued the run's own set, and CSR1's read-only
// set is served to the review class alone (mintPermissions, review.go). It is
// the counterpart of the review class's own test
// (TestReviewMintServesTheReadOnlySetForTheRunsRepository) — the two sets can
// only be told apart by asking both classes — and it asserts the two apart as
// well, because a comparison of the run's set with itself would pass on the day
// the two spellings became one.
//
// The set is chosen from the verified email and the class it lands in, so this
// is what fails if the chooser ever answers a repository caller the narrow set:
// the read-only set would take the push and the pull request away from every
// run of the installation, while a class this service does not mint for is
// refused rather than served either set.
func TestRepositoryMintKeepsTheRunSet(t *testing.T) {
	run := github.RunTokenPermissions()
	if review := github.ReviewTokenPermissions(); maps.Equal(run, review) {
		t.Fatalf("the run's set and the review class's read-only set are the same map (%v): the two classes' sets are what this test and the review class's hold apart", run)
	}
	s, gh := mintSvc(t, nil)
	resp, body := s.mintCall(t, mintBody(testAppID))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the answer is %d, want 200: %s", resp.StatusCode, body)
	}
	_, mint := gh.both(t)
	var sent struct {
		Permissions map[string]string `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(mint.body), &sent); err != nil {
		t.Fatalf("the mint's body is not the JSON this test reads: %v (%s)", err, mint.body)
	}
	if !maps.Equal(sent.Permissions, run) {
		t.Errorf("the repository's mint asked GitHub for %v, want the run's own set %v", sent.Permissions, run)
	}
	if maps.Equal(sent.Permissions, github.ReviewTokenPermissions()) {
		t.Errorf("the repository's mint asked GitHub for the review class's read-only set %v: no run of the installation could push or open its pull request", sent.Permissions)
	}
}

// TestRepositoryMintKeepsTheRunSetForAReviewShapedIdentity: the class is the
// verified email's and never the run identity's shape (spec §2.1). This caller
// is a per-repository job's account — its run is bound to its own repository by
// the same comparison as any other — and its identity is shaped like a
// review's: it pushes nothing and names a pull request. It is served the run's
// set, because the claim rule is the review class's rule and a repository
// caller is admitted with or without the two claims
// (TestReviewIdentityRequiresNoBranchAndAtLeastOnePR).
//
// The half that matters is what does NOT happen: the narrow set is not an
// identity's to earn by presenting a shape, which is what "chosen from the
// class" means where a caller can write the claims.
//
// The class is what decides HERE because this fixture's launcher writes no
// claim set at all (the stub answers the zero one), so this run is served under
// the purpose its account's class carries (identityScope). Under a claim set of
// its own the purpose decides, and a run that names `review` is served the
// read-only set wherever it runs — the shape still earns nothing on its own:
// TestReviewClaimGetsReadOnly is the other half.
func TestRepositoryMintKeepsTheRunSetForAReviewShapedIdentity(t *testing.T) {
	s, gh := mintSvc(t, nil)
	run := s.runToken(func(c map[string]any) { c["fpr"] = []any{7} })
	resp, body := s.mintTokens(t, mintBody(testAppID), run, s.jobToken(), s.job)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the answer is %d, want 200: a repository caller's claims are not the review class's rule: %s", resp.StatusCode, body)
	}
	if ans := mintAnswer(t, body); ans.Repository != testRepo {
		t.Errorf("the answer's repository is %q, want the calling job's own %q", ans.Repository, testRepo)
	}
	_, mint := gh.both(t)
	var sent struct {
		Permissions map[string]string `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(mint.body), &sent); err != nil {
		t.Fatalf("the mint's body is not the JSON this test reads: %v (%s)", err, mint.body)
	}
	if !maps.Equal(sent.Permissions, github.RunTokenPermissions()) {
		t.Errorf("the mint asked GitHub for %v, want the run's own set: this identity is not the review class, whatever shape it reports", sent.Permissions)
	}
	// The audit line is the class's own who: the repository job's account, and
	// the review class's row is not what served this call.
	lines := mintAuditLines(t, s)
	if len(lines) != 1 {
		t.Fatalf("the mint wrote %d audit lines, want exactly one: %s", len(lines), s.audit.String())
	}
	if got := lines[0]["caller"]; got != testJobSA {
		t.Errorf("the mint's line records caller %v, want the repository job's own account %q", got, testJobSA)
	}
}

// TestMintPermissionsAreTokenPermissions: the token the service mints is a
// RUN's token — the four permissions design §6.1 gives a run, and no more —
// and the service adds none of its own. github.RunTokenPermissions is the
// exported spelling of the set internal/gitprov/github's own provider mints
// with (its test holds the two together), so the in-job path and the service's
// path ask GitHub for the same reach on the same run.
func TestMintPermissionsAreTokenPermissions(t *testing.T) {
	s, gh := mintSvc(t, nil)
	resp, body := s.mintCall(t, mintBody(testAppID))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the answer is %d, want 200: %s", resp.StatusCode, body)
	}
	_, mint := gh.both(t)
	var sent struct {
		Repositories []string          `json:"repositories"`
		Permissions  map[string]string `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(mint.body), &sent); err != nil {
		t.Fatalf("the mint's body is not the JSON this test reads: %v (%s)", err, mint.body)
	}
	if want := github.RunTokenPermissions(); !maps.Equal(sent.Permissions, want) {
		t.Errorf("the mint asked for %v, want the run's own %v", sent.Permissions, want)
	}
	if len(sent.Repositories) != 1 || sent.Repositories[0] != "aurora" {
		t.Errorf("the mint asked for repositories %v, want the run's own alone", sent.Repositories)
	}
	// The body carries those two fields and nothing else: a third would be
	// this service adding something to the request (a repository_selection, a
	// second scope) that no run asked for.
	var whole map[string]any
	if err := json.Unmarshal([]byte(mint.body), &whole); err != nil {
		t.Fatal(err)
	}
	for k := range whole {
		if k != "repositories" && k != "permissions" {
			t.Errorf("the mint's body carries %q, which this service does not send", k)
		}
	}
}

// TestMintRefusesEndedRun: a run that has ended is refused before the mint,
// exactly as it is refused before a model call — it is the same identity check
// and it runs first — and the ended run's placement is removed by that refusal
// (C1.9's N4 cleanup), because this is another call path whose liveness check
// learns the run is over.
func TestMintRefusesEndedRun(t *testing.T) {
	s, gh := mintSvc(t, nil)
	r := s.credsRun()
	s.nodes.nodes[creds.PathCurrent(r)] = "alice"
	s.db.set(budget.PathOutcome(budget.Day(s.now), r.Slug, r.ID))

	resp, body := s.mintCall(t, mintBody(testAppID))
	if resp.StatusCode != StatusUnverified {
		t.Fatalf("the answer is %d, want %d: the run has ended", resp.StatusCode, StatusUnverified)
	}
	if got := refusal(t, resp.StatusCode, body); got.Error != ErrorUnverifiedRunIdentity {
		t.Errorf("the refusal is %q, want %q", got.Error, ErrorUnverifiedRunIdentity)
	}
	if n := gh.count(); n != 0 {
		t.Errorf("GitHub saw %d requests for an ended run, want none", n)
	}
	if _, ok := s.nodes.nodes[creds.PathCurrent(r)]; ok {
		t.Error("the ended run's placement is still there: the mint's refusal did not clean it up")
	}
}

// TestMintAudited: a mint writes C1.13's audit line, through C1.13's auditor
// and not through a spelling of its own — one line per act, an issuance and a
// refusal alike, carrying the contract's fields and no value.
//
// The event is the one C1.13 defines for a mint: PurposeMint, the App key's
// NAME as the credential, and NO tier (the App key is not a model credential
// of the cascade, and C1.13 refuses a tier on a mint rather than recording one
// this service never assigned). The status is C1.13's own vocabulary: StatusOK
// for a token that was issued, and the refusal's wire error type — for every
// refusal this endpoint writes, state_unavailable — for one that was not.
func TestMintAudited(t *testing.T) {
	s, gh := mintSvc(t, nil)
	resp, body := s.mintCall(t, mintBody(testAppID))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the answer is %d, want 200: %s", resp.StatusCode, body)
	}
	lines := mintAuditLines(t, s)
	if len(lines) != 1 {
		t.Fatalf("the mint wrote %d audit lines, want one per act: %v", len(lines), lines)
	}
	line := lines[0]
	checkAuditShape(t, line)
	for field, want := range map[string]any{
		"purpose":    PurposeMint,
		"credential": config.GitHubAppKeySecret,
		"status":     StatusOK,
		"run":        s.run,
		"repository": s.slug,
		"job":        s.job,
		"caller":     testJobSA,
		// The tier is present and EMPTY: C1.13 writes every field, empty ones
		// included, so a reader does not have to tell "not known" from "not
		// there" — and a tier here would be refused rather than recorded.
		"tier": "",
	} {
		if got := line[field]; got != want {
			t.Errorf("the mint's audit line %s = %v, want %q", field, got, want)
		}
	}
	for _, secret := range []string{gh.token, pemCore(t), fakeCred(t, "default")} {
		if strings.Contains(s.audit.String(), secret) {
			t.Fatal("the audit line carries a credential value")
		}
	}

	// A refusal is audited too, with the refusal's own status and no value
	// either — and the message the refusal carried to the run is not in the
	// line: the line is the contract's fields, and a refusal's sentence is the
	// run's.
	s.audit.b.Reset()
	resp, body = s.mintCall(t, mintBody("not-a-number"))
	if resp.StatusCode != StatusUnavailable {
		t.Fatalf("the answer is %d, want %d", resp.StatusCode, StatusUnavailable)
	}
	lines = mintAuditLines(t, s)
	if len(lines) != 1 {
		t.Fatalf("the refused mint wrote %d audit lines, want one: %v", len(lines), lines)
	}
	line = lines[0]
	checkAuditShape(t, line)
	for field, want := range map[string]any{
		"purpose":    PurposeMint,
		"credential": config.GitHubAppKeySecret,
		"status":     ErrorStateUnavailable,
		"run":        s.run,
		"repository": s.slug,
		"tier":       "",
	} {
		if got := line[field]; got != want {
			t.Errorf("the refusal's audit line %s = %v, want %q", field, got, want)
		}
	}
	for _, secret := range []string{gh.token, pemCore(t), "not-a-number"} {
		if strings.Contains(s.audit.String(), secret) {
			t.Errorf("the refusal's audit line carries %q", secret)
		}
	}
}

// mintAuditLines parses the lines C1.13's auditor wrote for this fixture. They
// are the auditor's own lines and not the service's (the fixture builds the
// auditor on its own handler, server_test.go), so what this reads is the
// contract's line and nothing the service's logger added to it.
func mintAuditLines(t *testing.T, s *svc) []map[string]any {
	t.Helper()
	return parseAuditLines(t, s.audit.String())
}

// TestMintRefusesWhenItCannotBeAudited: C1.13's fail-closed rule is the mint's
// too (D143). A token whose line cannot be written is a token this service does
// not hand to anybody — the answer is a refusal and the token is in no answer,
// no log line and no error — and a mint it REFUSED is answered as the refusal
// it already was, because an act this service will not record is not made
// either way and the refusal is not the act.
//
// The auditor cannot be built unarmed (NewAuditor) and cannot be built without
// a handler, so "cannot be audited" is the two halves C1.13's line() names: a
// handler that fails to write, and a log that does not record at the line's
// level.
func TestMintRefusesWhenItCannotBeAudited(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler slog.Handler
	}{
		{name: "a handler that fails to write", handler: &recordHandler{err: errors.New("the log is not recording")}},
		{name: "a log that does not record the level", handler: &levelOffHandler{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The handler is handed to the SERVICE and not to an auditor built
			// here: the mint writes through the auditor the service builds for
			// every line it writes (NewServer's NewProbeAuditor), so a handler
			// the service cannot write through is one the mint cannot either.
			s, gh := mintSvc(t, func(_ *svc, cfg *Config) { cfg.AuditLog = tc.handler })
			resp, body := s.mintCall(t, mintBody(testAppID))
			if resp.StatusCode != StatusUnavailable {
				t.Fatalf("the answer is %d, want %d: a token this service could not audit is handed to nobody", resp.StatusCode, StatusUnavailable)
			}
			got := refusal(t, resp.StatusCode, body)
			if got.Error != ErrorStateUnavailable || !strings.Contains(got.Message, ErrMintUnaudited.Error()) {
				t.Errorf("the refusal is %+v, want state_unavailable and the unaudited class", got)
			}
			if n := gh.count(); n != 2 {
				t.Errorf("GitHub saw %d requests, want the lookup and the mint: the token was minted and then withheld", n)
			}
			// The token reaches nothing the run or an operator can read: not
			// the answer, not the service's own log.
			if strings.Contains(string(body), gh.token) || strings.Contains(s.logs.String(), gh.token) {
				t.Fatal("the token was handed out by a mint that could not be audited")
			}
			// The operator gets the auditor's own error, which names the field
			// and the class and never a value (C1.13).
			if logs := s.logs.String(); !strings.Contains(logs, "audit line was not written") {
				t.Errorf("the service did not log the audit failure:\n%s", logs)
			}
		})
	}

	// The other half: a refused mint is still refused, and the audit failure is
	// on the service's log rather than in the run's answer.
	t.Run("a refusal is still refused", func(t *testing.T) {
		s, gh := mintSvc(t, func(_ *svc, cfg *Config) {
			cfg.AuditLog = &recordHandler{err: errors.New("the log is not recording")}
		})
		resp, body := s.mintCall(t, mintBody("not-a-number"))
		if resp.StatusCode != StatusUnavailable {
			t.Fatalf("the answer is %d, want %d", resp.StatusCode, StatusUnavailable)
		}
		if got := refusal(t, resp.StatusCode, body); got.Error != ErrorStateUnavailable {
			t.Errorf("the refusal is %q, want %q", got.Error, ErrorStateUnavailable)
		}
		if n := gh.count(); n != 0 {
			t.Errorf("GitHub saw %d requests for a body this service cannot read, want none", n)
		}
	})
}

// TestEveryMintLineNamesTheAppKey is the naming rule of a mint's line, and it
// is one rule and not a rule per stage: EVERY line this endpoint writes names
// the App key (auditMint). The name is this endpoint's own — the credential an
// installation token is issued from — and not something read out of the bundle,
// so it is the same whether the refusal was taken before the bundle was read or
// after it, and it is never empty. Which credential answered is what an operator
// audits a mint by, and a line that named none would be a mint they cannot
// account for.
//
// The stages below are the two sides of the bundle read (a body this endpoint
// cannot read, the operator's stop switch; then a bundle with no App key in it),
// and the binding refusal and the issuance are pinned beside the calls they
// belong to (TestMintForOwnRepositoryOnly, TestMintIsStoppedByTheKillSwitch,
// TestMintAudited).
func TestEveryMintLineNamesTheAppKey(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*svc, *Config)
		body   string
	}{
		{
			name: "a body this endpoint cannot read, before the bundle",
			body: mintBody("not-a-number"),
		},
		{
			name:   "the operator's stop switch, before the bundle",
			mutate: func(s *svc, _ *Config) { s.kills.repos[s.slug] = true },
			body:   mintBody(testAppID),
		},
		{
			name: "a bundle with no App key, after the bundle",
			mutate: func(s *svc, _ *Config) {
				s.src.docs = [][]byte{testBundleDoc(t)}
			},
			body: mintBody(testAppID),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := mintSvc(t, tc.mutate)
			resp, body := s.mintCall(t, tc.body)
			if resp.StatusCode != StatusUnavailable {
				t.Fatalf("the answer is %d, want %d: %s", resp.StatusCode, StatusUnavailable, body)
			}
			lines := mintAuditLines(t, s)
			if len(lines) != 1 {
				t.Fatalf("the refused mint wrote %d audit lines, want exactly 1: %v", len(lines), lines)
			}
			line := lines[0]
			checkAuditShape(t, line)
			if got := line["credential"]; got != config.GitHubAppKeySecret {
				t.Errorf("the mint's audit line names credential %v, want the App key's name %q", got, config.GitHubAppKeySecret)
			}
			if got := line["tier"]; got != "" {
				t.Errorf("the mint's audit line carries tier %v, and the App key has none", got)
			}
			if got := line["purpose"]; got != PurposeMint {
				t.Errorf("the mint's audit line carries purpose %v, want %q", got, PurposeMint)
			}
		})
	}
}

// TestTheRefusalOfAnUnauditedMintIsAudited: the mint twin of the answer path's
// test of the same name. A mint whose issuance line could not be written is
// refused — the token reaches nobody (D143) — and that refusal is a refusal of
// this endpoint after admission like any other, so it is recorded through
// refuseMint: one line, purpose mint, the App key's name, the refusal's class
// state_unavailable.
//
// The handler fails the FIRST line it is handed and records the rest, which is
// the only way to see it: a handler that fails every write leaves the refusal
// nothing to be written with either, and that half is
// TestMintRefusesWhenItCannotBeAudited's.
func TestTheRefusalOfAnUnauditedMintIsAudited(t *testing.T) {
	failed := false
	mintLog := &logBuf{}
	s, gh := mintSvc(t, func(_ *svc, cfg *Config) {
		cfg.AuditLog = &failFirstHandler{inner: slog.NewJSONHandler(mintLog, nil), failed: &failed}
	})
	resp, body := s.mintCall(t, mintBody(testAppID))
	if resp.StatusCode != StatusUnavailable {
		t.Fatalf("the answer is %d, want %d: %s", resp.StatusCode, StatusUnavailable, body)
	}
	got := refusal(t, resp.StatusCode, body)
	if got.Error != ErrorStateUnavailable || !strings.Contains(got.Message, ErrMintUnaudited.Error()) {
		t.Errorf("the refusal is %+v, want state_unavailable and the unaudited class", got)
	}
	if n := gh.count(); n != 2 {
		t.Errorf("GitHub saw %d requests, want the lookup and the mint: the token was minted and then withheld", n)
	}
	// The token reaches nothing the run or an operator can read, and the
	// refusal the run got is the refusal this endpoint always answers.
	if strings.Contains(string(body), gh.token) || strings.Contains(s.logs.String(), gh.token) {
		t.Fatal("the token was handed out by a mint that could not be audited")
	}
	lines := parseAuditLines(t, mintLog.String())
	if len(lines) != 1 {
		t.Fatalf("the refused mint wrote %d audit lines, want exactly 1 (the refusal's): %v", len(lines), lines)
	}
	line := lines[0]
	checkAuditShape(t, line)
	for field, want := range map[string]any{
		"purpose":    PurposeMint,
		"credential": config.GitHubAppKeySecret,
		"status":     ErrorStateUnavailable,
		"run":        s.run,
		"repository": s.slug,
		"job":        s.job,
		"caller":     testJobSA,
		"tier":       "",
	} {
		if got := line[field]; got != want {
			t.Errorf("the refusal's audit line %s = %v, want %q", field, got, want)
		}
	}
}

// TestAMintWhoseAnswerCannotBeBuiltIsRefusedUnaudited is the other half of the
// mint's fail-closed pair, and the one an operator reads the trail differently
// for: an answer this endpoint cannot build is a call that hands out NO token,
// so it must leave no line saying a token was issued. The refusal is written
// through refuseMint and carries its own line, and the log holds exactly one
// line for the call — the refusal's.
//
// The order in answerMint is what this pins: the body is built BEFORE the
// issuance is audited. A mint that audited first (the revert this test is for)
// writes an `ok` line, then fails to build the answer, and an operator reading
// the trail sees a mint that was served and a run that got a refusal — with the
// token's existence at GitHub to match the line and no answer to explain it.
//
// The failure is driven by hand because a real mint cannot reach it: the
// endpoint's answer is three fields, and the only one encoding/json can refuse
// is the expiry time.Time, whose refusal needs a year outside [0,9999] while
// every year GitHub's RFC3339 timestamps can name is four digits. The branch is
// kept so that this call is answered rather than panicked on
// (github.go's answerMint), and this is the test that holds what it answers.
//
// Mutation (run, restore): audit the issuance before building the body in
// github.go's answerMint, and this test is red on the count ("want exactly 1
// line, the refusal's") and on the ok status being found beside it.
func TestAMintWhoseAnswerCannotBeBuiltIsRefusedUnaudited(t *testing.T) {
	s, auditLog := auditSvc(t, nil)
	id := Identity{Slug: s.slug, Run: s.run, Job: s.job, JobAccount: testJobSA}
	rec := httptest.NewRecorder()
	// A token and an expiry encoding/json refuses: a year outside its range.
	token := fakeCred(t, "installation-token")
	s.server.answerMint(context.Background(), rec, id, MintResponse{
		Token:      token,
		ExpiresAt:  time.Date(10000, time.January, 1, 0, 0, 0, 0, time.UTC),
		Repository: testRepo,
	})

	if rec.Code != StatusUnavailable {
		t.Fatalf("the answer is %d, want %d: %s", rec.Code, StatusUnavailable, rec.Body.String())
	}
	e := refusal(t, rec.Code, rec.Body.Bytes())
	if e.Error != ErrorStateUnavailable || e.Message != mintAnswerRefusal {
		t.Errorf("the refusal is %+v, want state_unavailable and this file's own sentence %q", e, mintAnswerRefusal)
	}
	// The token is in no answer: the call it was minted for is over.
	if strings.Contains(rec.Body.String(), token) {
		t.Fatalf("the refusal carries the token:\n%s", rec.Body.String())
	}
	if !strings.Contains(s.logs.String(), "the mint's answer could not be built") {
		t.Errorf("the service's log says nothing about the answer it could not build: %s", s.logs.String())
	}
	lines := parseAuditLines(t, auditLog.String())
	if len(lines) != 1 {
		t.Fatalf("the refused mint wrote %d audit lines, want exactly 1 (the refusal's, and no issuance line): %v", len(lines), lines)
	}
	line := lines[0]
	checkAuditShape(t, line)
	for field, want := range map[string]any{
		"run":        s.run,
		"repository": s.slug,
		"job":        s.job,
		"caller":     testJobSA,
		"credential": config.GitHubAppKeySecret,
		"tier":       "",
		"purpose":    PurposeMint,
		"status":     ErrorStateUnavailable,
	} {
		if got := line[field]; got != want {
			t.Errorf("the refusal's audit line %s = %v, want %q", field, got, want)
		}
	}
}

// levelOffHandler is a handler that records nothing: Enabled is false for every
// level, which is the half of "cannot be audited" a level-filtered log is
// (C1.13's line(): slog's own LogAttrs would drop such a record silently).
type levelOffHandler struct{}

func (levelOffHandler) Enabled(context.Context, slog.Level) bool  { return false }
func (levelOffHandler) Handle(context.Context, slog.Record) error { return nil }
func (levelOffHandler) WithAttrs([]slog.Attr) slog.Handler        { return levelOffHandler{} }
func (levelOffHandler) WithGroup(string) slog.Handler             { return levelOffHandler{} }

// TestMintFailsClosedWithNoAppKeyInTheBundle: a bundle that holds no App key
// is a typed refusal and never a fallback. The service has no other key to
// reach — the job's own copy is in the job, and nothing here reads an
// environment or a file — so the shape of this test is the claim: the mint
// refuses, and GitHub is not called at all. A mint that quietly minted from
// somewhere else would be indistinguishable from a working installation, which
// is what D143 forbids.
//
// The refusal is state_unavailable, the refusal a run halts on.
func TestMintFailsClosedWithNoAppKeyInTheBundle(t *testing.T) {
	s, gh := mintSvc(t, func(s *svc, _ *Config) {
		// The installation's bundle as C1.11 knew it: the model credentials.
		s.src.docs = [][]byte{testBundleDoc(t)}
	})
	resp, body := s.mintCall(t, mintBody(testAppID))
	if resp.StatusCode != StatusUnavailable {
		t.Fatalf("the answer is %d, want %d", resp.StatusCode, StatusUnavailable)
	}
	got := refusal(t, resp.StatusCode, body)
	if got.Error != ErrorStateUnavailable {
		t.Errorf("the refusal is %q, want %q", got.Error, ErrorStateUnavailable)
	}
	if !strings.Contains(got.Message, ErrMintNoAppKey.Error()) {
		t.Errorf("the refusal is %q, want the class of a bundle with no App key", got.Message)
	}
	if n := gh.count(); n != 0 {
		t.Errorf("GitHub saw %d requests with no App key to sign with, want none", n)
	}
	for _, secret := range []string{fakeCred(t, "default"), fakeCred(t, "paid"), fakeCred(t, "appkey")} {
		if strings.Contains(string(body), secret) {
			t.Error("the refusal carries a credential value")
		}
	}
}

// TestMintRefusesWhatItCannotSignWith: the App key is looked up by name AND by
// kind, and a value that is not a private key is a refusal rather than a
// panic, a GitHub call or an echoed parse error.
//
// The second case is the collision worth naming: a bundle may hold an ACCOUNT
// named "github-app-key" (claude-oauth-token-github-app-key is a legal named
// account), and a lookup that took that token for the App key would offer an
// OAuth token to a PEM parser. The kind the document records tells them apart.
func TestMintRefusesWhatItCannotSignWith(t *testing.T) {
	for _, tc := range []struct {
		name string
		doc  func(*testing.T) []byte
		want error
	}{
		{
			name: "a value that is not a PEM",
			doc: func(t *testing.T) []byte {
				return append(testBundleDoc(t), []byte(config.GitHubAppKeySecret+": "+fakeCred(t, "appkey")+"\n")...)
			},
			want: ErrMintBadAppKey,
		},
		{
			name: "a token under the account prefix that spells the App key's name",
			doc: func(t *testing.T) []byte {
				return append(testBundleDoc(t), []byte(config.ClaudeAccountSecret(config.GitHubAppKeySecret)+": "+fakeCred(t, "appkey")+"\n")...)
			},
			want: ErrMintNoAppKey,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, gh := mintSvc(t, func(s *svc, _ *Config) { s.src.docs = [][]byte{tc.doc(t)} })
			resp, body := s.mintCall(t, mintBody(testAppID))
			if resp.StatusCode != StatusUnavailable {
				t.Fatalf("the answer is %d, want %d", resp.StatusCode, StatusUnavailable)
			}
			got := refusal(t, resp.StatusCode, body)
			if !strings.Contains(got.Message, tc.want.Error()) {
				t.Errorf("the refusal is %q, want the class %q", got.Message, tc.want)
			}
			if n := gh.count(); n != 0 {
				t.Errorf("GitHub saw %d requests, want none", n)
			}
			if strings.Contains(string(body), fakeCred(t, "appkey")) {
				t.Error("the refusal carries the value it refused")
			}
		})
	}
}

// TestMintSignsWithTheKeyAndNotTheAccountNamedAfterIt: the App key and the
// account family are two namespaces that can spell the same string, so a
// bundle may hold both config.GitHubAppKeySecret and an account whose resolved
// name is exactly that (claude-oauth-token-github-app-key -> "github-app-key").
// The mint reads the key by its KIND (Bundle.AppKey), never by a name the two
// can share, so the account's token is never handed to the PEM parser and the
// mint still issues — which is what proves it read the key: a mint that had
// taken the account for the key would have refused with ErrMintBadAppKey
// before reaching GitHub.
func TestMintSignsWithTheKeyAndNotTheAccountNamedAfterIt(t *testing.T) {
	doc := append(mintBundleDoc(t), []byte(config.ClaudeAccountSecret(config.GitHubAppKeySecret)+": "+fakeCred(t, "account")+"\n")...)
	s, gh := mintSvc(t, func(s *svc, _ *Config) { s.src.docs = [][]byte{doc} })
	resp, body := s.mintCall(t, mintBody(testAppID))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the answer is %d, want 200: %s", resp.StatusCode, body)
	}
	if ans := mintAnswer(t, body); ans.Token != gh.token {
		t.Errorf("the answer = %+v, want the fake's token", ans)
	}
	if n := gh.count(); n != 2 {
		t.Errorf("GitHub saw %d requests, want the installation lookup and the mint", n)
	}
}

// TestMintRefusesABodyItCannotRead: the mint's body is this contract's, and
// this contract is strict (Convention 6). A field the service does not know, a
// missing or malformed App ID, an oversized body and another method are all
// refused before GitHub is reached.
func TestMintRefusesABodyItCannotRead(t *testing.T) {
	for _, tc := range []struct {
		name   string
		method string
		body   string
		status int
		// wantMsg is a phrase the refusal must carry, for the cases whose
		// refusal is only distinguishable by what it says.
		wantMsg string
	}{
		{name: "no app id", method: http.MethodPost, body: `{}`, status: StatusUnavailable},
		{name: "an app id that is not a number", method: http.MethodPost, body: mintBody("abc"), status: StatusUnavailable},
		{name: "an app id over the bound", method: http.MethodPost, body: mintBody(strings.Repeat("9", 21)), status: StatusUnavailable},
		{name: "a repository the caller tried to name", method: http.MethodPost, body: `{"app_id":"` + testAppID + `","repository":"` + testRepoPath + `"}`, status: StatusUnavailable},
		{name: "a body that is not JSON", method: http.MethodPost, body: "app_id=1234", status: StatusUnavailable},
		{
			// A body that is a mint call but for its size: the bound is what
			// refuses it, and the refusal says so. The padding is a literal
			// size rather than maxMintRequestBytes, so this pins the bound
			// instead of moving with it.
			name: "an oversized body", method: http.MethodPost, status: StatusUnavailable,
			body:    `{"app_id":"` + testAppID + `","pad":"` + strings.Repeat("x", 8<<10) + `"}`,
			wantMsg: "larger than",
		},
		{name: "another method", method: http.MethodGet, body: mintBody(testAppID), status: http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, gh := mintSvc(t, nil)
			resp, body := s.mintTokens(t, tc.body, s.runToken(), s.jobToken(), s.job, func(r *http.Request) {
				r.Method = tc.method
			})
			if resp.StatusCode != tc.status {
				t.Fatalf("the answer is %d, want %d: %s", resp.StatusCode, tc.status, body)
			}
			if n := gh.count(); n != 0 {
				t.Errorf("GitHub saw %d requests for a body this service refuses, want none", n)
			}
			if tc.status == StatusUnavailable {
				got := refusal(t, resp.StatusCode, body)
				if got.Error != ErrorStateUnavailable {
					t.Errorf("the refusal is %q, want %q", got.Error, ErrorStateUnavailable)
				}
				if tc.wantMsg != "" && !strings.Contains(got.Message, tc.wantMsg) {
					t.Errorf("the refusal is %q, want it to carry %q", got.Message, tc.wantMsg)
				}
			}
		})
	}
}

// TestMintRelaysNoGitHubTextAndHaltsTheRun: GitHub's refusal is a refusal the
// run halts on, and it is this service's sentence rather than GitHub's.
// httpjson's own error quotes up to 512 bytes of the answer's body, so relaying
// it would put another service's text — which can echo the request, the
// installation or anything else it chose — in a run's halt message.
func TestMintRelaysNoGitHubTextAndHaltsTheRun(t *testing.T) {
	marker := "the-installation-is-suspended-" + t.Name()
	s, gh := mintSvc(t, nil)
	gh.mu.Lock()
	gh.status, gh.failBody = http.StatusUnauthorized, `{"message":"`+marker+`"}`
	gh.mu.Unlock()

	resp, body := s.mintCall(t, mintBody(testAppID))
	if resp.StatusCode != StatusUnavailable {
		t.Fatalf("the answer is %d, want %d: a mint that could not be made halts the run", resp.StatusCode, StatusUnavailable)
	}
	got := refusal(t, resp.StatusCode, body)
	if got.Error != ErrorStateUnavailable {
		t.Errorf("the refusal is %q, want %q", got.Error, ErrorStateUnavailable)
	}
	if strings.Contains(got.Message, marker) || strings.Contains(got.Message, "401") {
		t.Errorf("the refusal carries GitHub's own text: %q", got.Message)
	}
	// GitHub's own text is in NO line this service writes: not the answer (the
	// two checks above), not the audit line, and not the operator's log line —
	// which is the one that matters most here, because the failed request
	// carried the App's JWT and httpjson's StatusError quotes up to 512 bytes
	// of the answer's body, so an operator's line built from err.Error() would
	// be relaying another service's sentence and could be echoing the request
	// back. The status alone is what this service writes about it.
	if strings.Contains(s.logs.String(), marker) {
		t.Errorf("the operator's log line carries GitHub's own text:\n%s", s.logs.String())
	}
	if strings.Contains(s.audit.String(), marker) {
		t.Error("the audit line carries GitHub's own text")
	}
	// The operator's line is still written, so a broken App is diagnosable —
	// by the status GitHub answered with, which is the thing an operator acts
	// on — and the audit line records the refusal with C1.13's own status for
	// it, which is the wire error type the run halted on and not a word of this
	// file's.
	logs := s.logs.String()
	for _, want := range []string{"could not be minted", "status=401"} {
		if !strings.Contains(logs, want) {
			t.Errorf("a failed mint's log does not name %q:\n%s", want, logs)
		}
	}
	lines := mintAuditLines(t, s)
	if len(lines) != 1 {
		t.Fatalf("a failed mint wrote %d audit lines, want one: %v", len(lines), lines)
	}
	if got := lines[0]["status"]; got != ErrorStateUnavailable {
		t.Errorf("the failed mint's audit line status = %v, want %q", got, ErrorStateUnavailable)
	}
	if got := lines[0]["credential"]; got != config.GitHubAppKeySecret {
		t.Errorf("the failed mint's audit line credential = %v, want %q", got, config.GitHubAppKeySecret)
	}
}

// TestMintIsStoppedByTheKillSwitch: the operator's stop flag is read before the
// bundle and before the mint, so a stopped service issues nothing — an
// installation token included. The run halts on the refusal, as it does for a
// model call.
func TestMintIsStoppedByTheKillSwitch(t *testing.T) {
	// The audit lines go to a buffer of their own, which is the handler the
	// SERVICE is configured with (AuditLog): the mint has no sink of its own
	// (auditMint), so a line for this call that the service's one auditor did
	// not write would be a line this test does not find — and the fixture's
	// default buffer, which nothing is writing through any more, must stay
	// empty for this call.
	mintLog := &logBuf{}
	s, gh := mintSvc(t, func(s *svc, cfg *Config) {
		s.kills.global = true
		cfg.AuditLog = slog.NewJSONHandler(mintLog, nil)
	})
	resp, body := s.mintCall(t, mintBody(testAppID))
	if resp.StatusCode != StatusUnavailable {
		t.Fatalf("the answer is %d, want %d", resp.StatusCode, StatusUnavailable)
	}
	if got := refusal(t, resp.StatusCode, body); got.Error != ErrorStateUnavailable {
		t.Errorf("the refusal is %q, want %q", got.Error, ErrorStateUnavailable)
	}
	if n := gh.count(); n != 0 {
		t.Errorf("GitHub saw %d requests with the kill switch on, want none", n)
	}
	// And the refusal is recorded as what the run asked for: one line, purpose
	// "mint". The stop switches are read before the route is branched on
	// (server.go), so a purpose taken from the branch would be "forward" here
	// and the audit would tell an operator that a model call was refused when
	// the run asked for an installation token.
	lines := auditLines(t, mintLog)
	if len(lines) != 1 {
		t.Fatalf("the stopped mint wrote %d audit lines, want exactly 1: %v", len(lines), lines)
	}
	if other := s.audit.String(); other != "" {
		t.Errorf("the call wrote to a second audit sink, want none: the mint has one writer: %s", other)
	}
	line := lines[0]
	checkAuditShape(t, line)
	for field, want := range map[string]any{
		"purpose":    PurposeMint,
		"status":     ErrorStateUnavailable,
		"run":        s.run,
		"repository": s.slug,
		"job":        s.job,
		"caller":     testJobSA,
		// A mint's line always names the App key — the credential this
		// endpoint issues from and the only one it has (auditMint) — whether
		// the refusal was taken before the bundle was read (this one) or after
		// it: the name is the endpoint's own and not something read out of a
		// bundle or a document.
		"credential": config.GitHubAppKeySecret,
		"tier":       "",
	} {
		if got := line[field]; got != want {
			t.Errorf("the stopped mint's audit line %s = %v, want %q", field, got, want)
		}
	}
}

// TestMintRefusesARepositoryThatIsNotGitHubs: the repository a mint is scoped
// to is the run identity's own signed name (T8, R1), and this endpoint mints
// GitHub tokens only. An installation whose jobs are Bitbucket's has no GitHub
// repository to mint for, and the refusal is the point: a canonical name this
// code cannot read is a name it must not guess a repository out of, because the
// token it mints is scoped to what those two strings say.
func TestMintRefusesARepositoryThatIsNotGitHubs(t *testing.T) {
	slug := bitbucketSlug(t, testRepoPath)
	const other = "bitbucket/" + testRepoPath
	s, gh := mintSvc(t, func(s *svc, cfg *Config) {
		cfg.JobAccounts = []JobAccount{{Email: testJobSA, Slug: slug, Repo: other}}
		// The name is the project's own and its policy admits it, so what refuses
		// the call is this route's forge rule and not the admission.
		s.policy.shared = decodeTestPolicy(t, bodyPolicyDoc(other))
	})
	run := s.runToken(func(c map[string]any) {
		c["fs"] = slug
		c["frp"] = other
		c["sub"] = "r~" + slug + "~" + s.run
		c["user_id"] = c["sub"]
	})
	resp, body := s.mintTokens(t, mintBody(testAppID), run, s.jobToken(), s.job)
	if resp.StatusCode != StatusUnavailable {
		t.Fatalf("the answer is %d, want %d: %s", resp.StatusCode, StatusUnavailable, body)
	}
	if got := refusal(t, resp.StatusCode, body); !strings.Contains(got.Message, ErrMintRepository.Error()) {
		t.Errorf("the refusal is %q, want the class %q", got.Message, ErrMintRepository)
	}
	if n := gh.count(); n != 0 {
		t.Errorf("GitHub saw %d requests for a repository it does not host, want none", n)
	}
}

// TestMintRefusesAClaimThatIsNotACanonicalName: the three names below reach
// this service only in a claim, and a claim that is not a canonical
// provider/owner/name is refused where every claim is — the identity's own
// verification (ValidateRepoClaim, D3740) — so the mint never sees a repository
// it would have to guess at. The name is never repeated in the refusal: it is
// caller text.
func TestMintRefusesAClaimThatIsNotACanonicalName(t *testing.T) {
	for _, tc := range []struct{ name, claim string }{
		{"a name with no provider", testRepoPath},
		{"a name with four segments", "github/acme/nested/aurora"},
		{"a name with an empty repository", "github/acme/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, gh := mintSvc(t, nil)
			run := s.runToken(func(c map[string]any) { c["frp"] = tc.claim })
			resp, body := s.mintTokens(t, mintBody(testAppID), run, s.jobToken(), s.job)
			if resp.StatusCode != StatusUnverified {
				t.Fatalf("the answer is %d, want %d: %s", resp.StatusCode, StatusUnverified, body)
			}
			if got := refusal(t, resp.StatusCode, body); got.Error != ErrorUnverifiedRunIdentity {
				t.Errorf("the refusal is %q, want %q", got.Error, ErrorUnverifiedRunIdentity)
			}
			if n := gh.count(); n != 0 {
				t.Errorf("GitHub saw %d requests for a claim this service cannot read, want none", n)
			}
		})
	}
}

// TestTheAppKeyIsNeverACascadeCandidate: the App key is in the bundle and is
// NOT a model credential, so the cascade never sees it. A candidate the
// cascade could select would be an App private key attached to an Anthropic
// call as the caller's credential — the worst thing this service could do with
// it — so this is asserted at the accessor the cascade reads (candidates) and
// end to end: a Messages call against a bundle that holds the App key sends
// the model credential and nothing else.
func TestTheAppKeyIsNeverACascadeCandidate(t *testing.T) {
	s := newSvcWith(t, func(s *svc, _ *Config) { s.src.docs = [][]byte{mintBundleDoc(t)} })
	b, err := ParseBundle(mintBundleDoc(t))
	if err != nil {
		t.Fatalf("the test's own bundle document is not one the loader accepts: %v", err)
	}
	cands, _, _, _, err := s.server.candidates(context.Background(), Identity{Slug: s.slug, JobClass: ClassRepository}, testRepo, s.policy.shared, b)
	if err != nil {
		t.Fatalf("candidates: %v", err)
	}
	if len(cands) == 0 {
		t.Fatal("the bundle's model credentials did not become candidates at all")
	}
	for _, c := range cands {
		if c.Name == config.GitHubAppKeySecret {
			t.Fatalf("the cascade was offered the App key: %v", c)
		}
	}

	// End to end: the call goes to the model credential, and the App key is
	// nowhere in what reached the upstream.
	resp, body := s.call(t, callBody("app-key-not-a-candidate"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the answer is %d, want 200: %s", resp.StatusCode, body)
	}
	req := s.firstUpstream(t)
	for name, vals := range req.Header {
		for _, v := range vals {
			if strings.Contains(v, appKeyPEM(t)) {
				t.Errorf("the upstream was sent the App key in %s", name)
			}
		}
	}
	if got := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer "); !slices.Contains([]string{
		fakeCred(t, "default"), fakeCred(t, testAccount), fakeCred(t, "paid"),
	}, got) {
		t.Errorf("the upstream was called with a credential that is not one of the bundle's model credentials: %q", got)
	}
}

// TestTheServiceTokenContractIsTheMints pins the runner's half of the mint to
// this service's own spelling.
//
// The run's mint (internal/gitprov/github's ServiceTokens) is written in a
// package that cannot import this one -- this one imports it, for
// MintInstallationToken and RunTokenPermissions -- so the path, the two
// identity headers and the JSON fields are spelled there a second time. This
// test is what holds the two spellings together: a change to either side that
// the other did not follow fails here, which is the only place both are
// visible.
func TestTheServiceTokenContractIsTheMints(t *testing.T) {
	if github.ServiceTokenPath != MintPath {
		t.Errorf("the run asks for a mint at %q, this service serves %q", github.ServiceTokenPath, MintPath)
	}
	if github.ServiceHeaderRunIdentity != HeaderRunIdentity {
		t.Errorf("the run presents its identity in %q, this service reads %q", github.ServiceHeaderRunIdentity, HeaderRunIdentity)
	}
	if github.ServiceHeaderRunJob != HeaderRunJob {
		t.Errorf("the run reports its job in %q, this service reads %q", github.ServiceHeaderRunJob, HeaderRunJob)
	}
	// The body: the runner's request (internal/runner's git_service_internal_test.go
	// holds the bytes it sends) is this service's own request type, verbatim.
	body, err := json.Marshal(MintRequest{AppID: "1234"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(body), `{"app_id":"1234"}`; got != want {
		t.Errorf("a mint's body is %s, want %s -- and the run sends exactly this", got, want)
	}
	// The answer: the fields the runner reads (token, expires_at) are the
	// fields this service writes, spelled the same way. What is read is the
	// SERVICE's answer, from a real mint call, and not a MintResponse this
	// test marshalled: a struct built here would carry whatever the test put
	// in it, so an assertion over it could never fail and would be looking at
	// nothing. The bundle this call signs with holds the App key, so the bytes
	// below are the ones a leak would be in.
	s, _ := mintSvc(t, nil)
	resp, ans := s.mintCall(t, mintBody("1234"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a mint was answered %d: %s", resp.StatusCode, ans)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(ans, &fields); err != nil {
		t.Fatalf("a mint's answer is not one JSON object: %v", err)
	}
	for _, name := range []string{"token", "expires_at"} {
		if fields[name] == nil {
			t.Errorf("a mint's answer carries no %q, so a run reading one reads nothing: %s", name, ans)
		}
	}
	// The answer is an object of those fields and no credential of its own:
	// the App key that signed the mint is nowhere in the bytes the service
	// wrote. The scan is over the whole answer BODY as it came off the wire
	// and not over the fields above, so a leak into a field this contract does
	// not enumerate -- a header's value, an extra key, text after the JSON --
	// is found too. It is for the key's PEM CORE and not the whole PEM,
	// because the body is JSON and a multi-line value's newlines are escaped
	// (the trap pemCore's own comment describes; a whole-PEM comparison would
	// pass without looking at anything).
	if strings.Contains(string(ans), pemCore(t)) {
		t.Errorf("a mint's answer carries the App key")
	}
}

// ---------------------------------------------------------------------------
// The claim set (RS2a)
// ---------------------------------------------------------------------------

// testProfileJob is a profile job name as C-JOBNAME derives it
// (`fugaro-p-<profile>-<entry>`): what a launcher of this release names in its
// claim set. Nothing on these routes reads it — RS1's check is the admission's —
// and Validate holds a claim set to naming one.
const testProfileJob = "fugaro-p-profile-one-implement"

// claimsSource is a run-scope source that answers ONE claim set for every
// identity, which is what a test of this contract needs: the service's real
// source (I-RS) reads the claims off the identity, so a fixture that answered
// per identity could not tell a claim set's repository from the identity's, and
// that difference is the whole of what these tests ask. StorageToken serves no
// token: this file is about the git half of the contract.
type claimsSource struct{ scope identitywire.RunScope }

func (c claimsSource) RunScope(Identity) identitywire.RunScope { return c.scope }

func (c claimsSource) StorageToken(context.Context, identitywire.RunScope) (identitywire.StorageTokenAnswer, error) {
	return identitywire.StorageTokenAnswer{}, ErrStorageTokenUnavailable
}

// withClaims serves one claim set for the rest of the test, and puts the
// deployment's own source back afterwards: the real one, whose zero answer for an
// identity that names no claims is the release-behind path every other test in
// this package runs on.
func withClaims(t *testing.T, scope identitywire.RunScope) {
	t.Helper()
	prev := runScopeSource
	t.Cleanup(func() { runScopeSource = prev })
	runScopeSource = claimsSource{scope: scope}
}

// testClaimSet is a launcher's claim set: the shape a run of this release
// carries, with the fields a test is not asking about filled in.
func testClaimSet(repo string, mutate ...func(*identitywire.RunScope)) identitywire.RunScope {
	scope := identitywire.RunScope{
		Repo:     repo,
		Forge:    identitywire.ForgeGitHub,
		Workflow: testWorkflow,
		Purpose:  identitywire.PurposeCode,
		Job:      testProfileJob,
	}
	for _, m := range mutate {
		m(&scope)
	}
	return scope
}

// TestGitTokenFromClaims: which repository an installation token is minted for
// is the run identity's own signed name (T8, R1) and never the calling job
// account's, and the claim set is the whole boundary for the facts only a
// launcher can state (C-RS: "no identity, no token").
//
// The claim set here names the installation's OTHER repository while the run
// identity carries the fixture's own, and that is deliberate: the two are
// different strings (the slug shortens the path, the canonical name carries the
// forge), so a mint that let a claim set move it answers a different repository
// and each assertion below fails. A claim set that named the identity's own
// repository could not tell the two apart.
//
// The other two halves are the contract's: a run identity that carries no name
// resolves no repository (T8, R1), and one whose name the project's policy does
// not admit is refused by the per-call admission (D3741). The last sub-test is
// the release-behind path, and it is the one this task's judgement call is
// about (see the PR body): the ZERO claim set — what the stub answers, and what
// a launcher whose ticket carries no claims sends — keeps being served what the
// verified identity itself carries, because the run-scope slice retires nothing
// and refusing it would halt every run in flight the moment the service is
// updated (D3602, implementation-plan §Slices).
func TestGitTokenFromClaims(t *testing.T) {
	// otherSlug is the storage slug of the installation's second repository:
	// what a launcher's claim set names for a run of it.
	otherSlug := testSlug(t, testOtherRepoPath)

	t.Run("the identity's own signed name is the one the token is minted for", func(t *testing.T) {
		s, gh := mintSvc(t, nil)
		withClaims(t, testClaimSet(otherSlug))
		resp, body := s.mintCall(t, mintBody(testAppID))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the answer is %d, want 200: %s", resp.StatusCode, body)
		}
		if ans := mintAnswer(t, body); ans.Repository != testRepo {
			t.Errorf("the answer's repository is %q, want the identity's own %q", ans.Repository, testRepo)
		}
		lookup, mint := gh.both(t)
		if want := "/repos/" + testRepoPath + "/installation"; lookup.path != want {
			t.Errorf("the installation lookup was %s, want the identity's own repository %s", lookup.path, want)
		}
		_, name, _ := strings.Cut(testRepoPath, "/")
		if !strings.Contains(mint.body, `"repositories":["`+name+`"]`) {
			t.Errorf("the mint asked GitHub for %s, want the identity's own repository %q alone", mint.body, name)
		}
		if _, other, _ := strings.Cut(testOtherRepoPath, "/"); strings.Contains(mint.body, other) {
			t.Errorf("the mint asked GitHub for the claim set's repository %q in %s: a claim set may not move a mint off the run's own signed name", other, mint.body)
		}
	})

	t.Run("a run identity that carries no name is refused", func(t *testing.T) {
		s, gh := mintSvc(t, nil)
		// A launcher of the release behind: its run token names no repository,
		// and the table that answered one in phase 1 is gone (T8, R1), so
		// there is nothing to mint for.
		run := s.runToken(func(c map[string]any) { delete(c, "frp") })
		resp, body := s.mintTokens(t, mintBody(testAppID), run, s.jobToken(), s.job)
		if resp.StatusCode != StatusUnverified {
			t.Fatalf("the answer is %d, want %d: %s", resp.StatusCode, StatusUnverified, body)
		}
		got := refusal(t, resp.StatusCode, body)
		if got.Error != ErrorUnverifiedRunIdentity {
			t.Errorf("the refusal is %q, want %q", got.Error, ErrorUnverifiedRunIdentity)
		}
		if !strings.Contains(got.Message, "repository") {
			t.Errorf("the refusal is %q, want it to name the repository that is missing", got.Message)
		}
		if n := gh.count(); n != 0 {
			t.Errorf("GitHub saw %d requests, want none: no installation token was asked for", n)
		}
		if n := s.src.readCount(); n != 0 {
			t.Errorf("the bundle was read %d times, want none: the identity comes before it", n)
		}
		lines := mintAuditLines(t, s)
		if len(lines) != 1 {
			t.Fatalf("the refusal wrote %d audit lines, want exactly one: %s", len(lines), s.audit.String())
		}
		if got, want := lines[0]["status"], ErrorUnverifiedRunIdentity; got != want {
			t.Errorf("the refusal's audit line records status %v, want %q", got, want)
		}
	})

	t.Run("a signed name the project's policy does not admit is refused", func(t *testing.T) {
		s, gh := mintSvc(t, func(s *svc, cfg *Config) {
			cfg.JobAccounts = []JobAccount{{Email: testJobSA, Slug: otherSlug, Repo: testOtherRepo}}
			s.policy.shared = decodeTestPolicy(t, bodyPolicyDoc(testRepo))
		})
		// A run of the installation's second repository whose project has since
		// dropped it from allow_repos: the name is signed and hashed to the
		// run's own slug, so the identity verifies, and the per-call admission
		// (D3741) is what refuses it — before the bundle.
		run := s.runToken(func(c map[string]any) {
			c["fs"] = otherSlug
			c["frp"] = testOtherRepo
			c["sub"] = "r~" + otherSlug + "~" + s.run
			c["user_id"] = c["sub"]
		})
		resp, body := s.mintTokens(t, mintBody(testAppID), run, s.jobToken(), s.job)
		if resp.StatusCode != StatusUnverified {
			t.Fatalf("the answer is %d, want %d: %s", resp.StatusCode, StatusUnverified, body)
		}
		if got := refusal(t, resp.StatusCode, body); got.Error != ErrorUnverifiedRunIdentity {
			t.Errorf("the refusal is %q, want %q", got.Error, ErrorUnverifiedRunIdentity)
		}
		if n := gh.count(); n != 0 {
			t.Errorf("GitHub saw %d requests, want none: no installation token was asked for", n)
		}
		if n := s.src.readCount(); n != 0 {
			t.Errorf("the bundle was read %d times, want none: the admission comes before it", n)
		}
		if lines := mintAuditLines(t, s); len(lines) != 1 {
			t.Errorf("the refusal wrote %d audit lines, want exactly one: %s", len(lines), s.audit.String())
		}
	})

	t.Run("a claim set on another forge is refused", func(t *testing.T) {
		s, gh := mintSvc(t, nil)
		withClaims(t, testClaimSet(otherSlug, func(sc *identitywire.RunScope) {
			sc.Forge = identitywire.ForgeBitbucket
		}))
		resp, body := s.mintCall(t, mintBody(testAppID))
		if resp.StatusCode != StatusUnavailable {
			t.Fatalf("the answer is %d, want %d: %s", resp.StatusCode, StatusUnavailable, body)
		}
		got := refusal(t, resp.StatusCode, body)
		if got.Error != ErrorStateUnavailable {
			t.Errorf("the refusal is %q, want %q", got.Error, ErrorStateUnavailable)
		}
		if got.Message != mintWrongForge {
			t.Errorf("the refusal is %q, want this route's own sentence about the forge", got.Message)
		}
		if strings.Contains(got.Message, string(identitywire.ForgeBitbucket)) {
			t.Errorf("the refusal %q echoes the forge the claim set named: a claim's value is a caller's text", got.Message)
		}
		if n := gh.count(); n != 0 {
			t.Errorf("GitHub saw %d requests, want none: no installation token was asked for", n)
		}
		if n := s.src.readCount(); n != 0 {
			t.Errorf("the bundle was read %d times, want none: the forge comes before it", n)
		}
		if lines := mintAuditLines(t, s); len(lines) != 1 {
			t.Errorf("the refusal wrote %d audit lines, want exactly one: %s", len(lines), s.audit.String())
		}
	})

	t.Run("no claim set at all serves what the identity carries", func(t *testing.T) {
		// The stub's own answer, which is what a launcher of the release behind
		// leaves this service to read: the repository is the identity's slug
		// and the purpose its account's class.
		s, gh := mintSvc(t, nil)
		resp, body := s.mintCall(t, mintBody(testAppID))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the answer is %d, want 200: a launcher that writes no claim set keeps being served: %s", resp.StatusCode, body)
		}
		if ans := mintAnswer(t, body); ans.Repository != testRepo {
			t.Errorf("the answer's repository is %q, want the identity's own %q", ans.Repository, testRepo)
		}
		lookup, _ := gh.both(t)
		if want := "/repos/" + testRepoPath + "/installation"; lookup.path != want {
			t.Errorf("the installation lookup was %s, want the identity's own repository %s", lookup.path, want)
		}
	})
}

// TestContextReposFromClaims: the context mint's boundary is the claim set's
// context list (F17) and not the identity's own fcr claim, which is the
// direction that matters: an identity's claim set is the launcher's word about
// the run, and the list a request is held to is the one the launcher wrote.
//
// The two are read apart here by ordering them: the claim set names ONE of the
// two repositories the identity's fcr names, and the call names the other — a
// repository the project's own allow-list holds and the fixture's policy admits,
// so what refuses it is the claim set and not the policy (the two contexts the
// existing tests cover: TestServiceRefusesContextRepoNotInClaim, for a
// repository outside the identity's launch, and
// TestServiceRefusesContextRepoOutsidePolicy, for one the project withdrew).
// The launch behind this service's own stub is the release-behind path, and the
// rest of this file's context tests are what hold it: the zero claim set serves
// the identity's fcr, unchanged.
func TestContextReposFromClaims(t *testing.T) {
	s, gh := contextSvc(t, nil)
	withClaims(t, testClaimSet(s.slug, func(sc *identitywire.RunScope) {
		sc.ContextRepos = []string{contextRepo}
	}))
	// The identity names both, and the claim set names the first alone: the
	// launcher's list is the reach, and it is narrower than the launch's.
	launch := []string{contextRepo, contextSecondRepo}

	resp, body := s.contextCall(t, launch, contextBody(contextSecondRepo))
	if resp.StatusCode != StatusRequestRefused {
		t.Fatalf("the answer is %d, want %d: %s", resp.StatusCode, StatusRequestRefused, body)
	}
	got := refusal(t, resp.StatusCode, body)
	if got.Error != ErrorRequestRefused {
		t.Errorf("the refusal is %q, want %q", got.Error, ErrorRequestRefused)
	}
	if !strings.Contains(got.Message, contextSecondRepo) {
		t.Errorf("the refusal is %q, want it to name the repository the claim set does not hold", got.Message)
	}
	if n := gh.count(); n != 0 {
		t.Errorf("the fake GitHub saw %d requests, want none: the claim set comes before the key", n)
	}

	// The repository the claim set DOES name is served, so the refusal above is
	// the boundary and not a service that serves nothing at all.
	resp, body = s.contextCall(t, launch, contextBody(contextRepo))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the answer is %d, want 200: the claim set's own context repository is what this route is for: %s", resp.StatusCode, body)
	}
	ans := contextAnswer(t, body)
	if len(ans.Tokens) != 1 || !slices.Equal(ans.Tokens[0].Repositories, []string{contextRepo}) {
		t.Errorf("the answer is %+v, want one token over the claim set's own %s", ans, contextRepo)
	}
}

// TestMintRechecksThePublishedAdmission pins R3 on the git mint (D3740,
// D3741): the repository the run's signed claim names — resolved through the
// calling job's table — is held to the project's published allow_repos on every
// call, and a policy that cannot be read is the service's failure and not a
// verdict about the run. The mint's only gate before this was the installation's
// table, so a repository an operator took out of the project went on being
// minted an installation token until its run ended.
func TestMintRechecksThePublishedAdmission(t *testing.T) {
	claim := func(c map[string]any) { c["frp"] = testRepo }

	t.Run("a repository the project's own list dropped", func(t *testing.T) {
		s, gh := mintSvc(t, func(s *svc, _ *Config) {
			s.policy.shared = decodeTestPolicy(t, testPolicyDocAllowRepos(
				`["`+testOtherRepo+`"]`,
				`"default": {"allow_repos": ["`+testRepo+`"]}, "`+testAccount+`": {"allow_repos": ["`+testRepo+`"]}`))
		})
		resp, body := s.mintTokens(t, mintBody(testAppID), s.runToken(claim), s.jobToken(), s.job)
		if resp.StatusCode != StatusUnverified {
			t.Fatalf("the mint answered %d, want %d: %s", resp.StatusCode, StatusUnverified, body)
		}
		if e := refusal(t, resp.StatusCode, body); e.Error != ErrorUnverifiedRunIdentity {
			t.Errorf("the refusal is %q, want %q", e.Error, ErrorUnverifiedRunIdentity)
		}
		if n := gh.count(); n != 0 {
			t.Errorf("the GitHub API saw %d calls, and the refusal is taken before the bundle is read", n)
		}
		line := s.onlyAuditLine(t)
		if got := auditField(line, "purpose"); got != PurposeMint {
			t.Errorf("the line's purpose is %q, want %q", got, PurposeMint)
		}
	})

	t.Run("a policy that cannot be read is answered as unavailable", func(t *testing.T) {
		s, gh := mintSvc(t, func(s *svc, _ *Config) {
			s.policy.sharedErr = errors.New("the policy database could not be read")
		})
		resp, body := s.mintTokens(t, mintBody(testAppID), s.runToken(claim), s.jobToken(), s.job)
		if resp.StatusCode != StatusUnavailable {
			t.Fatalf("the mint answered %d, want %d: %s", resp.StatusCode, StatusUnavailable, body)
		}
		if e := refusal(t, resp.StatusCode, body); e.Error != ErrorStateUnavailable {
			t.Errorf("the refusal is %q, want %q", e.Error, ErrorStateUnavailable)
		}
		if n := gh.count(); n != 0 {
			t.Errorf("the GitHub API saw %d calls under a policy the service could not read", n)
		}
		line := s.onlyAuditLine(t)
		for field, want := range map[string]string{
			"purpose": PurposeMint, "status": ErrorStateUnavailable, "repository": s.slug,
		} {
			if got := auditField(line, field); got != want {
				t.Errorf("the line's %s is %q, want %q: %v", field, got, want, line)
			}
		}
	})

	t.Run("a run of the release behind whose repository the project dropped", func(t *testing.T) {
		// The release-behind path (R1): no claim set and no signed name, so the
		// table's name is the one there is — and it is held to the project's
		// published admission on the same footing as a signed one (R3), so a
		// repository `fugaro project repos rm` took out of allow_repos stops
		// being minted for a run already in flight at the upgrade.
		s, gh := mintSvc(t, func(s *svc, _ *Config) {
			s.policy.shared.AllowRepos = []string{testOtherRepo}
		})
		resp, body := s.mintCall(t, mintBody(testAppID))
		if resp.StatusCode != StatusUnverified {
			t.Fatalf("the mint answered %d, want %d: %s", resp.StatusCode, StatusUnverified, body)
		}
		if e := refusal(t, resp.StatusCode, body); e.Error != ErrorUnverifiedRunIdentity {
			t.Errorf("the refusal is %q, want %q", e.Error, ErrorUnverifiedRunIdentity)
		}
		if n := gh.count(); n != 0 {
			t.Errorf("the GitHub API saw %d calls, want none: the gate is before the bundle", n)
		}
		if line := s.onlyAuditLine(t); auditField(line, "purpose") != PurposeMint {
			t.Errorf("the line's purpose is %q, want %q", auditField(line, "purpose"), PurposeMint)
		}
	})
}

// TestMintHoldsAProfileJobToThePolicy is R3 on the PROFILE-JOB class of the git
// mint (D3740, D3741, the acceptance's own item): the class's ONE account names
// no repository (spec item 5, F25), so a call of it is bound by its claim set
// and the published policy together — the repository the run's signed name
// resolves to is held to the project's published mapping and to its allow_repos
// on every call — and a policy the service cannot read is its own failure,
// answered unavailable and never as a verdict about the call. No test built an
// identity of the class before this one, so both answers went unpinned.
func TestMintHoldsAProfileJobToThePolicy(t *testing.T) {
	// The class's ONE account, at the address the fixture's own project derives
	// it to: a call presenting it is verified as ClassProfileJob, which is the
	// whole point of this fixture.
	asProfileJob := func(c map[string]any) { c["email"] = profileAccount() }
	// The run's own signed name (frp), which the class's gate resolves and holds
	// to the policy.
	named := func(c map[string]any) { c["frp"] = testRepo }
	// The claim set of a run on the fixture's repository, naming the one job the
	// published policy maps it to: present, so the class is bound by it, and on
	// the mapping, so the admission is what the subtests below are judged on.
	claimSet := func(t *testing.T, s *svc) {
		t.Helper()
		withClaims(t, testClaimSet(s.slug, func(sc *identitywire.RunScope) {
			sc.Job = gcp.ProfileJobName("standard", testProfileEntry)
		}))
	}

	t.Run("a repository the project's own list dropped", func(t *testing.T) {
		s, gh := mintSvc(t, func(s *svc, cfg *Config) {
			rs1Policy(t)(s, cfg)
			// The list `fugaro project repos rm` narrows: the catalog's mapping
			// and the profiles still name the repository, and the project does
			// not, which is exactly the gap that command leaves.
			s.policy.shared.AllowRepos = []string{testOtherRepo}
		})
		claimSet(t, s)
		resp, body := s.mintTokens(t, mintBody(testAppID), s.runToken(named), s.jobToken(asProfileJob), s.job)
		if resp.StatusCode != StatusUnverified {
			t.Fatalf("the mint answered %d, want %d: %s", resp.StatusCode, StatusUnverified, body)
		}
		if e := refusal(t, resp.StatusCode, body); e.Error != ErrorUnverifiedRunIdentity {
			t.Errorf("the refusal is %q, want %q", e.Error, ErrorUnverifiedRunIdentity)
		}
		if n := gh.count(); n != 0 {
			t.Errorf("the GitHub API saw %d calls, want none: the gate is before the bundle", n)
		}
		if line := s.onlyAuditLine(t); auditField(line, "purpose") != PurposeMint {
			t.Errorf("the line's purpose is %q, want %q", auditField(line, "purpose"), PurposeMint)
		}
	})

	t.Run("a policy that cannot be read is answered as unavailable", func(t *testing.T) {
		s, gh := mintSvc(t, func(s *svc, cfg *Config) {
			rs1Policy(t)(s, cfg)
			s.policy.sharedErr = errors.New("the policy database could not be read")
		})
		claimSet(t, s)
		resp, body := s.mintTokens(t, mintBody(testAppID), s.runToken(named), s.jobToken(asProfileJob), s.job)
		if resp.StatusCode != StatusUnavailable {
			t.Fatalf("the mint answered %d, want %d: an unreadable policy is the service's failure and never a verdict about the run: %s", resp.StatusCode, StatusUnavailable, body)
		}
		if e := refusal(t, resp.StatusCode, body); e.Error != ErrorStateUnavailable {
			t.Errorf("the refusal is %q, want %q", e.Error, ErrorStateUnavailable)
		}
		if n := gh.count(); n != 0 {
			t.Errorf("the GitHub API saw %d calls under a policy the service could not read", n)
		}
		line := s.onlyAuditLine(t)
		for field, want := range map[string]string{"purpose": PurposeMint, "status": ErrorStateUnavailable} {
			if got := auditField(line, field); got != want {
				t.Errorf("the line's %s is %q, want %q: %v", field, got, want, line)
			}
		}
	})
}
