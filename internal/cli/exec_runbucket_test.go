package cli

//fugaro:labels exec

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/selfupgrade"
)

// These are RS4's ordering half at the command that opens a run's bucket: a run
// launched with an identity ticket brings its identity up FIRST -- the claim,
// the exchange and the ask for its own storage token -- and only then opens the
// runs bucket. Nothing reads task.json, its records or anything else before
// that token is in hand, and the job's own credentials open nothing.

// storageTokenPathFixture is the route the run asks its storage token at, as
// RS3 mounts it — the service's own constant, which the runner reads too (I-RS,
// internal/runner's storageTokenPath): a run that asked anywhere else would find
// every ask answered 404 and would open its bucket with the job's credentials.
const storageTokenPathFixture = credsvc.StorageTokenPath

// runScopeFixture is one run's names and the slug its storage boundary is cut
// to. The slug is what task.Slug computes for the fixture repository, so the
// prefixes the service answers are the ones the runner holds the answer to.
const (
	runScopeFixtureRepo = "acme/app"
	runScopeFixtureRef  = "acme-app/20261129-195904-abcd"
	runScopeFixtureSlug = "acme-app"
	runScopeFixtureRun  = "20261129-195904-abcd"
	runScopeTicket      = "fixture-ticket-0a1b2c3d-not-a-credential"
)

// runScopeService is the credentials service a launched run meets: it answers
// the claim with a custom token, and the storage route with the answer the test
// chose. It records what it was asked, so the test reads the run's own calls
// and not the run's account of them. refuseClaim makes the claim route answer
// the one refusal the sequence is about (identity_refused), which is the answer
// a re-exec'd process meets on an image whose runner predates the claim nonce.
type runScopeService struct {
	srv *httptest.Server

	mu          sync.Mutex
	paths       []string
	claim       identitywire.ClaimRequest
	answer      func(w http.ResponseWriter, r *http.Request)
	openErr     error
	refuseClaim bool
}

func newRunScopeService(t *testing.T, answer func(w http.ResponseWriter, r *http.Request)) *runScopeService {
	t.Helper()
	s := &runScopeService{answer: answer}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		s.mu.Lock()
		s.paths = append(s.paths, r.URL.Path)
		if r.URL.Path == identitywire.ClaimPath {
			_ = json.Unmarshal(body, &s.claim)
		}
		refuse := s.refuseClaim
		s.mu.Unlock()
		if r.URL.Path == identitywire.ClaimPath {
			if refuse {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, `{"error":"identity_refused"}`)
				return
			}
			ts := time.Now().Add(time.Hour)
			writeFixtureJSON(w, identitywire.ClaimResponse{Token: fixtureCustomToken(t), ExpiresAt: ts})
			return
		}
		s.answer(w, r)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *runScopeService) asked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.paths...)
}

func (s *runScopeService) claimedTicket() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.claim.Ticket
}

func writeFixtureJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// fixtureCustomToken is the claim's answer: a custom token carrying this run's
// own claims, which is what the Identity Toolkit fake behind the exchange hands
// back as an ID token. It is a fixture's JWT and never a credential -- its
// signature is three characters and nothing verifies one here.
func fixtureCustomToken(t *testing.T) string {
	t.Helper()
	return jws(t, map[string]any{
		"exp": time.Now().Add(time.Hour).Unix(),
		"uid": runScopeFixtureRun,
		"claims": map[string]any{
			"fs": runScopeFixtureSlug, "fr": runScopeFixtureRun,
			"fp": "aurora", "rb": "fixture-person", "fx": runScopeFixtureFX,
			"fb": "fugaro/" + runScopeFixtureRun,
		},
	})
}

// jws builds header.payload.signature from a payload, which is all the budget
// token code reads of a JWT: the payload, decoded and unsigned.
func jws(t *testing.T, payload map[string]any) string {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	head := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	return head + "." + base64.RawURLEncoding.EncodeToString(b) + ".sig"
}

// runScopeWorld stands up everything a launched run reaches before its bucket:
// the metadata server the job's own ID token is read from, the identity
// Toolkit the custom token is exchanged at, a loopback budget database, and the
// credentials service. It sets the environment the job would carry and returns
// the service, so a test can read what the run asked it, and the loopback
// address the run's Firebase exchange is pointed at with
// --budget-identity-url.
func runScopeWorld(t *testing.T, answer func(w http.ResponseWriter, r *http.Request)) (*runScopeService, string) {
	t.Helper()
	meta := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "fixture-job-identity-token-0a1b2c3d")
	}))
	t.Cleanup(meta.Close)
	itk := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The exchange's answer, with the claims the custom token carried
		// flattened as Firebase flattens them, which is what the runner checks
		// its identity by.
		writeFixtureJSON(w, map[string]any{
			"idToken": jws(t, map[string]any{
				"exp": time.Now().Add(time.Hour).Unix(),
				"sub": runScopeFixtureRun, "user_id": runScopeFixtureRun,
				"fs": runScopeFixtureSlug, "fr": runScopeFixtureRun,
				"fp": "aurora", "rb": "fixture-person", "fx": runScopeFixtureFX,
				"fb": "fugaro/" + runScopeFixtureRun,
			}),
			"refreshToken": "fixture-refresh-0a1b2c3d",
			"expiresIn":    "3600",
		})
	}))
	t.Cleanup(itk.Close)
	db := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "null")
	}))
	t.Cleanup(db.Close)

	svc := newRunScopeService(t, answer)

	t.Setenv("FUGARO_RUN", "")
	t.Setenv("FUGARO_GIT_PROVIDER", "")
	t.Setenv("CLOUD_RUN_EXECUTION", "")
	t.Setenv("CLOUD_RUN_JOB", "")
	t.Setenv("BATCH_TASK_INDEX", "")
	t.Setenv("BATCH_TASK_COUNT", "")
	t.Setenv("FUGARO_IDENTITY_TICKET", runScopeTicket)
	t.Setenv("FUGARO_CREDENTIALS_SERVICE_URL", svc.srv.URL)
	t.Setenv("GCE_METADATA_HOST", strings.TrimPrefix(meta.URL, "http://"))
	t.Setenv("FUGARO_RTDB_URL", db.URL)
	t.Setenv("FUGARO_FIREBASE_API_KEY", "fixture-web-api-key")
	t.Setenv("FUGARO_GCP_PROJECT", "proj-1234")
	t.Setenv("FUGARO_PROJECT", "aurora")
	return svc, itk.URL
}

// TestNoReadBeforeClaim: a run launched with an identity ticket brings its
// identity up before it opens the runs bucket, and a credentials service that
// will not answer its storage token stops it there -- with the job's own
// credentials having opened nothing.
//
// Red step (RS4): with the bucket opened on the job's own credentials first
// (blobx.Open, before any claim), the run never reaches the claim or the
// storage route, and the assertions below on what the service was asked fail
// first.
//
// Mutation (run, restore): open the bucket before the storage token is asked
// for -- the `src.Token()` call before OpenOnToken removed, or blobx.Open put
// where OpenOnToken is -- and the ":refused" case fails: the file:// bucket
// opens on the job's own credentials and the run goes on to read task.json
// instead of stopping at the refusal.
func TestNoReadBeforeClaim(t *testing.T) {
	t.Run("refused", func(t *testing.T) {
		svc, itk := runScopeWorld(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != storageTokenPathFixture {
				t.Errorf("the run asked the credentials service at %q, want the storage route", r.URL.Path)
			}
			if got := r.Header.Get("Authorization"); !strings.HasPrefix(got, "Bearer fixture-job-identity-token") {
				t.Errorf("the storage ask presented %q, want the job's own identity token: the service admits the caller by it", got)
			}
			// A refusal of this run's storage token: nothing may be read from
			// the runs bucket after it.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"error":"identity-refused"}`)
		})
		dir := t.TempDir()
		_, _, err := execute(t, "exec", "--provider", "fake", "--bucket", "file://"+dir, "--run", runScopeFixtureRef,
			"--budget-identity-url", itk)
		if err == nil {
			t.Fatal("a run whose storage token was refused must stop")
		}
		if !strings.Contains(err.Error(), "storage token") {
			t.Fatalf("err = %v, want the storage token's refusal: the runner must stop at the ask and not at the bucket", err)
		}
		// The bucket the run was pointed at holds nothing new: no task.json was
		// written, and no record was read or written under the job's own
		// credentials.
		if entries, rerr := readDir(t, dir); rerr != nil || len(entries) > 0 {
			t.Fatalf("the runs bucket was touched before the run had a storage token: %v (%v)", entries, rerr)
		}
		assertAsked(t, svc)
	})

	t.Run("answered", func(t *testing.T) {
		// The storage route answers, so the run gets past the ask -- and the
		// runs bucket is opened only then. A file:// bucket is not one the run's
		// token reaches, so the run stops at that, which is itself the proof the
		// ask came first: had the bucket been opened first, this URL would have
		// opened on the job's own credentials and the run would have gone on.
		svc, itk := runScopeWorld(t, func(w http.ResponseWriter, r *http.Request) {
			writeFixtureJSON(w, identitywire.StorageTokenAnswer{
				Token:     "fixture-storage-token-0a1b2c3d",
				ExpiresAt: time.Now().Add(time.Hour),
				Prefixes:  identitywire.StoragePrefixes(runScopeFixtureSlug),
			})
		})
		dir := t.TempDir()
		_, _, err := execute(t, "exec", "--provider", "fake", "--bucket", "file://"+dir, "--run", runScopeFixtureRef,
			"--budget-identity-url", itk)
		if err == nil {
			t.Fatal("a file:// bucket is not one the run's own storage token reaches, so the run must stop")
		}
		if !strings.Contains(err.Error(), "gs://") {
			t.Fatalf("err = %v, want the refusal naming the scheme the run's token reaches (the bucket is opened on the run's token, and only after it is in hand)", err)
		}
		assertAsked(t, svc)
	})
}

// TestExecReexecdRunNamesTheImageWhenItsClaimIsRefused: the claim is made in
// OpenRunBucket, before upgradeToStamp re-execs the runner, so a run the upgrade
// re-exec'd into claims its ticket a second time -- and on an image whose runner
// predates the claim nonce the service refuses it as already claimed. exec.go
// must carry the upgrade marker onto RunBucketConfig (UpgradedDir, read off
// selfupgrade.EnvDir) so OpenRunBucket can tell that refusal from a lost race
// and halt naming the image and fugaro update. Without it the halt falls back to
// "Start a new run", which halts the same way on the same image.
//
// This is the exec path's own wiring, the line no other test reaches: the marker
// is on the job's environment and no nonce came across the re-exec. Delete
// `UpgradedDir: os.Getenv(selfupgrade.EnvDir)` on the OpenRunBucket call and
// this test fails on the generic sentence.
func TestExecReexecdRunNamesTheImageWhenItsClaimIsRefused(t *testing.T) {
	svc, itk := runScopeWorld(t, func(w http.ResponseWriter, r *http.Request) {})
	svc.refuseClaim = true
	// The process an upgrade re-exec'd into: the install marker is set, and no
	// claim nonce travelled with it (the pre-nonce image).
	t.Setenv(selfupgrade.EnvDir, t.TempDir())
	t.Setenv(runner.ClaimNonceEnv, "")

	dir := t.TempDir()
	_, _, err := execute(t, "exec", "--provider", "fake", "--bucket", "file://"+dir, "--run", runScopeFixtureRef,
		"--budget-identity-url", itk)
	if err == nil {
		t.Fatal("a re-exec'd run whose claim was refused must stop")
	}
	msg := err.Error()
	for _, want := range []string{"image's runner", "fugaro update", "rebuilds the run's image"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the halt does not name %q: %q", want, msg)
		}
	}
	if strings.Contains(msg, "Start a new run") {
		t.Errorf("a re-exec'd run fell back to the fix an ordinary lost race gets, which halts the same way on the same image: %q", msg)
	}
}

// assertAsked holds the run to the calls it must have made, in the order it
// must have made them: the claim, and then the storage route.
func assertAsked(t *testing.T, svc *runScopeService) {
	t.Helper()
	asked := svc.asked()
	if len(asked) != 2 || asked[0] != identitywire.ClaimPath || asked[1] != storageTokenPathFixture {
		t.Fatalf("the credentials service was asked %v, want the claim and then the storage route", asked)
	}
	if got := svc.claimedTicket(); got != runScopeTicket {
		t.Fatalf("the claim carried the ticket %q, want the launch's own: the run claims the identity it was launched with", got)
	}
}

// readDir lists a directory, reporting whether it exists at all.
func readDir(t *testing.T, dir string) ([]string, error) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out, nil
}

// runScopeFixtureFX is read once: the custom token and the ID token it is
// exchanged for must carry the same fx, or the runner refuses the identity.
var runScopeFixtureFX = time.Now().Add(time.Hour).UnixMilli()
