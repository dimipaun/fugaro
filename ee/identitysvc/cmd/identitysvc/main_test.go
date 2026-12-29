// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See ee/LICENSE for the terms.

package main

// The identity service's program (mobile identity plan task A1). What these
// tests hold is the half of the deployment no test in ee/identitysvc can state:
// the KMS answer is the one the *key ring* made over the bytes this program
// built, and the environment this program starts on is exactly the one it names
// — every other FUGARO_ variable, every missing one and every empty one is a
// refusal to start rather than a default nobody chose.
//
// The key here is generated inside the test's own process and its private half
// never leaves it: nothing under ee/ holds, reads or reaches a signing key
// (.claude/rules/ee.md R5). What the fake stands for is Cloud KMS's side of the
// call — it signs with the private half it holds and answers the CRC32C Cloud
// KMS answers beside it — so Sign's own checks run for real and the signature
// that comes back is verified against the public half the way a project's
// verifier verifies it. The pattern is ee/keyservice/kmssigner_test.go's, which
// holds the same checks on the minter's own signer.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/kms/apiv1/kmspb"
	"github.com/googleapis/gax-go/v2"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/dimipaun/fugaro/ee/coordinator/mcpauth"
	"github.com/dimipaun/fugaro/ee/identitysvc"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// fakeKeyRing is Cloud KMS as the signer sees it: one key version, its own
// private half, and the integrity fields the service fills in on the way back.
type fakeKeyRing struct {
	name string
	key  ed25519.PrivateKey

	// What the fake does differently, one fault at a time.
	failWith       error
	skipSignature  bool
	corruptSig     bool
	skipVerified   bool
	signWithOther  bool
	lastRequest    *kmspb.AsymmetricSignRequest
	lastSignatures int
}

func (f *fakeKeyRing) AsymmetricSign(_ context.Context, req *kmspb.AsymmetricSignRequest, _ ...gax.CallOption) (*kmspb.AsymmetricSignResponse, error) {
	f.lastRequest = req
	if f.failWith != nil {
		return nil, f.failWith
	}
	// A key ring that was asked to sign answers the same way whether or not it
	// agrees with the CRC32C it was sent (the flag is what says so), so the
	// request's own sum is read here only to be sure the service sent one.
	if req.GetDataCrc32C() == nil || req.GetDataCrc32C().Value != int64(crc32.Checksum(req.GetData(), crcTable)) {
		return nil, errors.New("the request carried no CRC32C of the bytes it asked to sign")
	}
	answer := &kmspb.AsymmetricSignResponse{
		Name:               f.name,
		VerifiedDataCrc32C: !f.skipVerified,
	}
	if f.signWithOther {
		answer.Name = strings.TrimSuffix(f.name, "/cryptoKeyVersions/1") + "/cryptoKeyVersions/2"
	}
	if f.skipSignature {
		return answer, nil
	}
	f.lastSignatures++
	signature := ed25519.Sign(f.key, req.GetData())
	answer.SignatureCrc32C = wrapperspb.Int64(int64(crc32.Checksum(signature, crcTable)))
	if f.corruptSig {
		// The bytes travel damaged while the sum beside them is the sum of what
		// the ring really made, which is the one shape a truncated answer has.
		signature[0] ^= 0xff
	}
	answer.Signature = signature
	return answer, nil
}

// fakeKeyRingFor builds one key ring with a key this test holds the public half
// of, which is what the assertion's signature is verified with.
func fakeKeyRingFor(t *testing.T) (*fakeKeyRing, ed25519.PublicKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("generating the ring's key: %v", err)
	}
	// The name is a key version's resource name, which is what the deployment's
	// FUGARO_IDENTITY_KEY_VERSION carries.
	return &fakeKeyRing{
		name: "projects/fugaro-ident/locations/europe-west1/keyRings/identity/cryptoKeys/assertion/cryptoKeyVersions/1",
		key:  priv,
	}, pub
}

// TestKMSSignerVerifiesWithTheKeyring is the task's own: the signature the
// signer answers is the one the *key ring* made, over exactly the bytes this
// program built, and it verifies with the ring's public half — which is what
// makes an assertion a project's verifier accepts.
func TestKMSSignerVerifiesWithTheKeyring(t *testing.T) {
	ring, pub := fakeKeyRingFor(t)
	signer, err := newKMSSigner(ring, ring.name)
	if err != nil {
		t.Fatalf("building the signer: %v", err)
	}
	// A signing input shaped like the ones this service signs: two base64url
	// segments, and the same bytes twice has to give the same signature.
	payload := []byte("eyJhbGciOiJFZERTQSIsImtpZCI6ImlkZW50aXR5LTIwMjYtMTEifQ.eyJhdWQiOiJlZGdlIn0")
	first, err := signer.Sign(context.Background(), payload)
	if err != nil {
		t.Fatalf("signing: %v", err)
	}
	if len(first) != ed25519.SignatureSize {
		t.Fatalf("the signature is %d bytes, and an Ed25519 one is %d", len(first), ed25519.SignatureSize)
	}
	if !ed25519.Verify(pub, payload, first) {
		t.Fatal("the signature does not verify with the ring's public half, so the assertion verifies nowhere")
	}
	// The request named the configured key version and the payload as data: a
	// digest would be signed as opaque bytes and verify nowhere.
	if got := ring.lastRequest.GetName(); got != ring.name {
		t.Fatalf("the call named %q, and the deployment configured %q", got, ring.name)
	}
	if got := ring.lastRequest.GetData(); string(got) != string(payload) {
		t.Fatalf("the call asked for %q to be signed, and this service built %q", got, payload)
	}
	if ring.lastRequest.GetDigest() != nil {
		t.Fatal("the call handed the ring a digest, and an Ed25519 key signs the payload itself")
	}
	again, err := signer.Sign(context.Background(), payload)
	if err != nil {
		t.Fatalf("signing again: %v", err)
	}
	if string(again) != string(first) {
		t.Fatal("two signatures over one payload differ, and Ed25519 is deterministic")
	}
}

// TestKMSSignerRefusesWhatItCannotVerify is the other half: every answer that is
// not a whole signature is refused rather than assembled into an assertion no
// project can verify. Each case is a way a document would otherwise be minted
// around bytes nobody can use.
func TestKMSSignerRefusesWhatItCannotVerify(t *testing.T) {
	cases := []struct {
		name  string
		fault func(*fakeKeyRing)
		wants string
	}{
		{"the ring did not check the payload", func(f *fakeKeyRing) { f.skipVerified = true }, "did not check"},
		{"the ring answered no signature", func(f *fakeKeyRing) { f.skipSignature = true }, "empty signature"},
		{"the signature is not the one the ring counted", func(f *fakeKeyRing) { f.corruptSig = true }, "not the ones it counted"},
		{"the ring signed with another version", func(f *fakeKeyRing) { f.signWithOther = true }, "signed with"},
		{"the call failed", func(f *fakeKeyRing) { f.failWith = errors.New("permission denied") }, "signing API"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ring, _ := fakeKeyRingFor(t)
			tc.fault(ring)
			signer, err := newKMSSigner(ring, ring.name)
			if err != nil {
				t.Fatalf("building the signer: %v", err)
			}
			if _, err := signer.Sign(context.Background(), []byte("a signing input")); err == nil {
				t.Fatal("the signer answered a signature for an answer it should have refused")
			} else if !strings.Contains(err.Error(), tc.wants) {
				t.Fatalf("the refusal reads %q, and it should name %q", err, tc.wants)
			}
			// A refused call is one the service did not act on: nothing was
			// signed for the empty-signature case, and the one case where the
			// ring did sign is the one it then refused itself.
			if ring.corruptSig && ring.lastSignatures != 1 {
				t.Fatalf("the ring was asked to sign %d times", ring.lastSignatures)
			}
		})
	}
}

// TestKMSSignerRefusesAPayloadItShouldNotSign: a signature over no bytes is one
// every empty payload shares, so it is refused before the ring rather than read
// as a key ring that failed.
func TestKMSSignerRefusesAPayloadItShouldNotSign(t *testing.T) {
	ring, _ := fakeKeyRingFor(t)
	signer, err := newKMSSigner(ring, ring.name)
	if err != nil {
		t.Fatalf("building the signer: %v", err)
	}
	if _, err := signer.Sign(context.Background(), nil); err == nil {
		t.Fatal("the signer signed an empty payload, and an empty signature crank is one every empty payload shares")
	}
	if ring.lastRequest != nil {
		t.Fatal("the empty payload reached the key ring")
	}
}

// TestKMSSignerNeedsAKeyVersion holds the one thing a signer cannot default: an
// asymmetric key has no primary version, so a signer built without a name would
// fail at the first sign-in instead of at the start.
func TestKMSSignerNeedsAKeyVersion(t *testing.T) {
	ring, _ := fakeKeyRingFor(t)
	if _, err := newKMSSigner(ring, "   "); err == nil {
		t.Fatal("a signer was built with no key version")
	}
	if _, err := newKMSSigner(nil, ring.name); err == nil {
		t.Fatal("a signer was built with no client")
	}
}

const testKeyVersion = "projects/fugaro-ident/locations/europe-west1/keyRings/identity/cryptoKeys/assertion/cryptoKeyVersions/1"

// configEnv is one deployment's environment, and the value of one variable in
// it replaced or removed: every case below is this program starting, or
// refusing to.
func configEnv(t *testing.T, mutate func(env map[string]string)) []string {
	t.Helper()
	env := map[string]string{
		varProject:   "fugaro-ident",
		varKeys:      `[{"kid":"identity-2026-11","not_before":"2026-11-01T00:00:00Z","version":"` + testKeyVersion + `"}]`,
		varKeySet:    "gs://fugaro-ident-keys/keyset.jws",
		varAlertDays: "30",
		varDatabase:  "https://fugaro-ident-default-rtdb.firebaseio.com",
		varListKey:   "projects/fugaro-ident/locations/europe-west1/keyRings/lists/cryptoKeys/list",
		// A variable outside this program's namespace is not its business.
		"PATH": "/usr/bin",
	}
	if mutate != nil {
		mutate(env)
	}
	out := make([]string, 0, len(env))
	for name, value := range env {
		out = append(out, name+"="+value)
	}
	return out
}

// TestLoadConfigReadsThisProgramsOwnEnvironment: the variables this service
// needs are read into the configuration a deployment runs as.
func TestLoadConfigReadsThisProgramsOwnEnvironment(t *testing.T) {
	cfg, err := loadConfig(configEnv(t, nil))
	if err != nil {
		t.Fatalf("loading the environment: %v", err)
	}
	if cfg.Project != "fugaro-ident" {
		t.Fatalf("the project is %q, and the environment named fugaro-ident", cfg.Project)
	}
	want := keyVersion{KID: "identity-2026-11", Version: testKeyVersion, NotBefore: time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)}
	if len(cfg.Keys) != 1 || cfg.Keys[0] != want {
		t.Fatalf("the signing keys are %+v, and the environment named %+v", cfg.Keys, want)
	}
	if cfg.AlertDays != 30 {
		t.Fatalf("the alert window is %d days, and the environment named 30", cfg.AlertDays)
	}
	if cfg.KeySetURL != "gs://fugaro-ident-keys/keyset.jws" {
		t.Fatalf("the key set's location is %q, and the environment named the bucket object", cfg.KeySetURL)
	}
}

// TestLoadConfigRefusesAnEnvironmentItCannotRun is the fence: a variable that is
// missing, empty, spelled wrongly or set for another service is a refusal to
// start. Each of them would otherwise run as a default nobody chose — and a
// defaulted key id or project id here is an assertion signed for a project
// nobody named.
func TestLoadConfigRefusesAnEnvironmentItCannotRun(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(env map[string]string)
		wants  string
	}{
		{"no project", func(env map[string]string) { delete(env, varProject) }, varProject},
		{"no signing keys", func(env map[string]string) { delete(env, varKeys) }, varKeys},
		{"signing keys that are not a list", func(env map[string]string) { env[varKeys] = "identity-2026-11" }, varKeys},
		{"no alert window", func(env map[string]string) { delete(env, varAlertDays) }, varAlertDays},
		{"an alert window of no days", func(env map[string]string) { env[varAlertDays] = "0" }, varAlertDays},
		{"no database", func(env map[string]string) { delete(env, varDatabase) }, varDatabase},
		{"no paired-list key", func(env map[string]string) { delete(env, varListKey) }, varListKey},
		{"no key set", func(env map[string]string) { delete(env, varKeySet) }, varKeySet},
		{"an empty project", func(env map[string]string) { env[varProject] = "  " }, varProject},
		{"an empty key set", func(env map[string]string) { env[varKeySet] = "" }, varKeySet},
		{"a variable of another service", func(env map[string]string) { env["FUGARO_PORTAL_URL"] = "https://portal.example" }, "FUGARO_PORTAL_URL"},
		{"a misspelled variable", func(env map[string]string) { env["FUGARO_IDENTITY_KEYID"] = "identity-2026-11" }, "FUGARO_IDENTITY_KEYID"},
		{"a key set that is not a URI", func(env map[string]string) { env[varKeySet] = "://nope" }, varKeySet},
		{"a key set with no scheme", func(env map[string]string) { env[varKeySet] = "fugaro-ident-keys/keyset.jws" }, "not a bucket URI"},
		{"a key set naming no object", func(env map[string]string) { env[varKeySet] = "gs://fugaro-ident-keys" }, "names no object"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := loadConfig(configEnv(t, tc.mutate))
			if err == nil {
				t.Fatalf("the environment was read as %+v, and this program cannot start on it", cfg)
			}
			if !strings.Contains(err.Error(), tc.wants) {
				t.Fatalf("the refusal reads %q, and it should name %q", err, tc.wants)
			}
		})
	}
	// A line that is not a NAME=value pair at all is refused as well: the
	// platform's own environment is not this program's to interpret, but a
	// malformed entry would otherwise be skipped as though it were absent.
	if _, err := loadConfig([]string{"not a pair"}); err == nil {
		t.Fatal("an environment holding a line that is not NAME=value was read")
	}
}

// TestTheRootSetsExactlyWhatThisProgramReads: the program refuses a missing
// variable and an unknown FUGARO_ one alike, so a Terraform root that sets any
// other list deploys a container that never starts.
func TestTheRootSetsExactlyWhatThisProgramReads(t *testing.T) {
	root, err := os.ReadFile("../../terraform/main.tf")
	if err != nil {
		t.Fatal(err)
	}
	var set []string
	for _, m := range regexp.MustCompile(`name\s*=\s*"(FUGARO_[A-Z_]+)"`).FindAllSubmatch(root, -1) {
		set = append(set, string(m[1]))
	}
	read := []string{varProject, varKeys, varKeySet, varAlertDays, varDatabase, varListKey}
	slices.Sort(set)
	slices.Sort(read)
	if !slices.Equal(set, read) {
		t.Fatalf("terraform/main.tf sets %v, and this program reads %v", set, read)
	}
	for _, route := range []string{identitysvc.RouteKeySet, identitysvc.RouteJWKS} {
		if !bytes.Contains(root, []byte(`.uri}`+route+`"`)) {
			t.Errorf("terraform/main.tf outputs no URL ending in %s, which is where this program answers", route)
		}
	}
}

// fakePublicKeys answers one public half per key version.
type fakePublicKeys map[string]ed25519.PublicKey

func (f fakePublicKeys) GetPublicKey(_ context.Context, req *kmspb.GetPublicKeyRequest, _ ...gax.CallOption) (*kmspb.PublicKey, error) {
	public, ok := f[req.GetName()]
	if !ok {
		return nil, errors.New("no such key version")
	}
	der, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		return nil, err
	}
	return &kmspb.PublicKey{
		Algorithm: kmspb.CryptoKeyVersion_EC_SIGN_ED25519,
		Pem:       string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})),
	}, nil
}

func testPublicKey(t *testing.T) ed25519.PublicKey {
	t.Helper()
	public, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return public
}

// TestOpenRotationSignsWithTheNewestStartedKey: a key added ahead of its start
// does not sign, and one the key ring does not hold is a refusal to start.
func TestOpenRotationSignsWithTheNewestStartedKey(t *testing.T) {
	now := time.Date(2027, time.March, 1, 0, 0, 0, 0, time.UTC)
	ring := fakePublicKeys{"v1": testPublicKey(t), "v2": testPublicKey(t), "v3": testPublicKey(t)}
	versions := []keyVersion{
		{KID: "k1", Version: "v1", NotBefore: now.AddDate(0, -3, 0)},
		{KID: "k2", Version: "v2", NotBefore: now.Add(-time.Hour)},
		{KID: "k3", Version: "v3", NotBefore: now.Add(time.Hour)},
	}
	rotation, current, err := openRotation(context.Background(), ring, versions, now)
	if err != nil {
		t.Fatal(err)
	}
	if current != versions[1] {
		t.Errorf("the service signs with %+v, want %+v", current, versions[1])
	}
	if got := rotation.Published(now); len(got) != 2 || !got[0].Public.Equal(ring["v2"]) || !got[1].Public.Equal(ring["v1"]) {
		t.Errorf("the published keys are %+v, want k2 then k1 with the halves the key ring holds", got)
	}
	if _, _, err := openRotation(context.Background(), ring, versions[2:], now); err == nil {
		t.Error("a deployment whose only key has not started was opened")
	}
	if _, _, err := openRotation(context.Background(), ring, []keyVersion{{KID: "k4", Version: "v4", NotBefore: now}}, now); err == nil {
		t.Error("a key version the ring does not hold was opened")
	}
}

type fixedDocument string

func (d fixedDocument) Document(context.Context) ([]byte, error) { return []byte(d), nil }

// TestRoutesAnswerEveryDocument: the key documents and the paired list are
// mounted beside the assertion route.
func TestRoutesAnswerEveryDocument(t *testing.T) {
	rotation, err := identitysvc.NewRotation([]identitysvc.SigningKey{{KID: "k1", Public: testPublicKey(t), NotBefore: time.Unix(1, 0)}})
	if err != nil {
		t.Fatal(err)
	}
	published, err := identitysvc.NewKeySet(rotation, fixedDocument("a.b.c"))
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := identitysvc.NewIDTokenVerifier("fugaro-ident", firebaseKeys{mcpauth.NewSecureTokenKeys()})
	if err != nil {
		t.Fatal(err)
	}
	sealer, err := identitysvc.NewKMSListSealer(noListKey{}, "k")
	if err != nil {
		t.Fatal(err)
	}
	db, err := rtdb.New("https://fugaro-ident-default-rtdb.firebaseio.com", rtdb.Auth{IDToken: func() string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	store, err := identitysvc.NewRTDBPairedStore(db)
	if err != nil {
		t.Fatal(err)
	}
	list, err := identitysvc.NewPairedList(sealer, store)
	if err != nil {
		t.Fatal(err)
	}
	lists, err := identitysvc.NewPairedListHandler(verifier, list)
	if err != nil {
		t.Fatal(err)
	}
	mux := routes(identitysvc.NewHandler(nil), published, lists)
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, identitysvc.RouteKeySet, http.StatusOK},
		{http.MethodGet, identitysvc.RouteJWKS, http.StatusOK},
		{http.MethodGet, identitysvc.RoutePairedList, http.StatusUnauthorized},
		{http.MethodPost, identitysvc.RouteAssertion, http.StatusServiceUnavailable},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.status {
			t.Errorf("%s %s answered %d, want %d", tc.method, tc.path, rec.Code, tc.status)
		}
	}
}

type noListKey struct{ identitysvc.SymmetricKMS }

// TestWarnBeforeSurvivesACallerThatHangsUp: a dropped request must not use up
// the hour's one warning.
func TestWarnBeforeSurvivesACallerThatHangsUp(t *testing.T) {
	var out bytes.Buffer
	h := warnBefore(http.NotFoundHandler(), keySetExpiring(func(ctx context.Context) (int, error) { return 3, ctx.Err() }, 30), &out)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx))
	if !strings.Contains(out.String(), "keyset_expiring") {
		t.Fatalf("a cancelled request wrote %q, and the warning is not the caller's to cancel", out.String())
	}
}

// TestWarnBeforeWritesTheAlertsLine: the line carries what the alert's filter
// matches, once an hour, and only inside the window.
func TestWarnBeforeWritesTheAlertsLine(t *testing.T) {
	for _, tc := range []struct {
		name  string
		left  int
		err   error
		lines int
	}{
		{"outside the window", 31, nil, 0},
		{"inside it", 30, nil, 1},
		{"already expired", -2, nil, 1},
		{"no set yet", 0, errors.New("absent"), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			served := 0
			h := warnBefore(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served++ }),
				keySetExpiring(func(context.Context) (int, error) { return tc.left, tc.err }, 30), &out)
			for range 2 {
				h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
			}
			if served != 2 {
				t.Errorf("%d of 2 requests were served", served)
			}
			if got := strings.Count(out.String(), "\n"); got != tc.lines {
				t.Fatalf("%d line(s) were written, want %d: %s", got, tc.lines, out.String())
			}
			if tc.lines == 0 {
				return
			}
			var line struct{ Severity, Event string }
			if err := json.Unmarshal(out.Bytes(), &line); err != nil || line.Severity != "WARNING" || line.Event != "keyset_expiring" {
				t.Errorf("the line is %s, and the alert matches severity WARNING and event keyset_expiring (%v)", out.String(), err)
			}
		})
	}
}

// TestRotationDueWarnsBeforeTheKeysPeriodEnds: the warning starts 14 days before
// the key's 90 are up, and goes on until the key is rotated.
func TestRotationDueWarnsBeforeTheKeysPeriodEnds(t *testing.T) {
	started := time.Date(2026, time.December, 29, 0, 16, 26, 0, time.UTC)
	for _, tc := range []struct {
		name string
		day  int
		warn bool
	}{
		{"a new key", 0, false},
		{"the day before the window", 75, false},
		{"the window's first day", 76, true},
		{"past the period", 100, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			now := func() time.Time { return started.AddDate(0, 0, tc.day) }
			warnBefore(http.NotFoundHandler(), rotationDue(started, now), &out).
				ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
			if !tc.warn {
				if out.Len() != 0 {
					t.Fatalf("day %d wrote %s", tc.day, out.String())
				}
				return
			}
			var line struct{ Severity, Event string }
			if err := json.Unmarshal(out.Bytes(), &line); err != nil || line.Severity != "WARNING" || line.Event != "rotation_due" {
				t.Errorf("day %d wrote %q, and the alert matches severity WARNING and event rotation_due (%v)", tc.day, out.String(), err)
			}
		})
	}
}

// TestBothWarningsAreWritten: one request writes both lines, and an unreadable
// key set does not silence the rotation's.
func TestBothWarningsAreWritten(t *testing.T) {
	due := rotationDue(time.Now().Add(-identitysvc.RotationPeriod), time.Now)
	for _, tc := range []struct {
		name   string
		err    error
		events []string
	}{
		{"both due", nil, []string{"keyset_expiring", "rotation_due"}},
		{"the key set unreadable", errors.New("absent"), []string{"rotation_due"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			set := keySetExpiring(func(context.Context) (int, error) { return 1, tc.err }, 30)
			withWarnings(http.NotFoundHandler(), &out, set, due).
				ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
			for _, event := range tc.events {
				if strings.Count(out.String(), event) != 1 {
					t.Errorf("want one %s line, got %s", event, out.String())
				}
			}
			if got := strings.Count(out.String(), "\n"); got != len(tc.events) {
				t.Errorf("%d lines were written, want %d: %s", got, len(tc.events), out.String())
			}
		})
	}
}
