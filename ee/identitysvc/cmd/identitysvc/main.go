// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See ee/LICENSE for the terms.

// The identity service's program (mobile identity plan task A1).
//
// It builds the seams a deployment has and nothing else: the ID token verifier
// over Google's published Firebase keys, the KMS signing keys, the served key
// set read from the bucket only the owner writes, and the sealed paired list
// (K1). Over them it serves the assertion route, the two key documents (A2) and
// the paired-list route. There is no credential and no admin path in this
// process.
//
// **What it does not have is enforced, not promised.** The configuration is
// read from an environment this program names in full: a `FUGARO_` variable it
// does not read is a refusal at startup, so a deployment that reused another
// service's environment here could not start (the minter's shape,
// ee/keyservice/cmd/minter). Nothing it reads is a secret: names, addresses and
// a number of days.
//
// **The signing key is never here.** Each KMS key version is named and reached
// with the container's own service account (A3's IAM), and no file, fixture or
// environment in this process holds a private half (.claude/rules/ee.md R5).

package main

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	kms "cloud.google.com/go/kms/apiv1"
	"cloud.google.com/go/kms/apiv1/kmspb"
	"github.com/googleapis/gax-go/v2"
	"golang.org/x/oauth2/google"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/dimipaun/fugaro/ee/coordinator/mcpauth"
	"github.com/dimipaun/fugaro/ee/identitysvc"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// defaultPort is the platform's own: Cloud Run sets PORT and routes to it, and
// a container that listened elsewhere would be one nobody can reach.
const defaultPort = "8080"

// shutdownGrace is how long a request in flight has to finish once the platform
// asks the container to stop. An assertion is one signing call and a JSON
// answer, so the grace is short and it is here so a deploy does not cut a
// signature off after the key ring made it.
const shutdownGrace = 20 * time.Second

// maxKeySetBytes bounds the served key-set document this program reads. It is
// the same bound the parser holds, and it is here as well so the read is capped
// before the bytes are in memory.
const maxKeySetBytes = 64 << 10

// expiryWarnEvery is how often one container repeats a warning. The alerts it
// feeds mail once a day (terraform/main.tf).
const expiryWarnEvery = time.Hour

// rotationWarnDays is how long before the signing key's 90 days are up the
// service starts asking for the next one.
const rotationWarnDays = 14

// expiryRetry is how soon a failed expiry read is tried again, and
// expiryReadTimeout bounds one read.
const (
	expiryRetry       = time.Minute
	expiryReadTimeout = 10 * time.Second
)

// databaseScopes are what a Realtime Database token has to carry.
var databaseScopes = []string{"https://www.googleapis.com/auth/firebase.database", "https://www.googleapis.com/auth/userinfo.email"}

// The variables this program reads, and no others. They are not secrets, so a
// mistake in a deploy script is a name that does not resolve rather than a
// credential somewhere it should not be. terraform/main.tf sets exactly these;
// infra_test.go holds the two lists together.
const (
	varProject   = "FUGARO_IDENTITY_PROJECT"
	varKeys      = "FUGARO_IDENTITY_KEYS"
	varKeySet    = "FUGARO_IDENTITY_KEYSET"
	varAlertDays = "FUGARO_IDENTITY_KEYSET_ALERT_DAYS"
	varDatabase  = "FUGARO_IDENTITY_DATABASE_URL"
	varListKey   = "FUGARO_IDENTITY_PAIREDLIST_KEY"

	// deployVarPrefix is the namespace a variable has to be in to be this
	// program's business at all. Anything outside it (PATH, PORT, the
	// platform's own) is left alone.
	deployVarPrefix = "FUGARO_"
)

// config is the deployment this program runs as.
type config struct {
	// Project is the identity project's own Firebase project id: the bare id a
	// token's `aud` carries and the one whose securetoken issuer signs.
	Project string
	// Keys are the signing key versions this deployment knows. The newest one
	// that has started signs; the one before it stays published for the overlap.
	Keys []keyVersion
	// KeySetURL is where the served, root-signed key set lives: a bucket URI
	// (gs://bucket/object), the object only the owner writes and this service
	// reads (A3, A4).
	KeySetURL string
	// AlertDays is how many days before the signed set expires the service
	// starts warning (O7).
	AlertDays int
	// DatabaseURL and ListKey are where the paired lists live and the symmetric
	// key they are sealed under (K1).
	DatabaseURL string
	ListKey     string
}

// keyVersion is one signing key version as the deployment names it. The owner's
// key ceremony pairs the kid with the version, and the served key set carries
// the kid (Check 737).
type keyVersion struct {
	KID       string    `json:"kid"`
	Version   string    `json:"version"`
	NotBefore time.Time `json:"not_before"`
}

func main() {
	if err := run(); err != nil {
		// The message goes to the platform's log and names what failed rather
		// than a stack: this program is only ever started by a deploy, and the
		// operator reading the log is the one who wrote the variables.
		log.Fatalf("identitysvc: %v", err)
	}
}

func run() error {
	cfg, err := loadConfig(os.Environ())
	if err != nil {
		return err
	}
	ctx := context.Background()
	client, err := kms.NewKeyManagementClient(ctx)
	if err != nil {
		return fmt.Errorf("the Cloud KMS client: %w", err)
	}
	defer client.Close()
	rotation, current, err := openRotation(ctx, client, cfg.Keys, time.Now())
	if err != nil {
		return err
	}
	signer, err := newKMSSigner(client, current.Version)
	if err != nil {
		return err
	}
	set, err := newBucketKeySet(ctx, cfg.KeySetURL)
	if err != nil {
		return err
	}
	// The verifier reads Google's published key set for the securetoken signer,
	// which is one global set for every Firebase project in the world: the
	// project is told from another's by the `aud`/`iss` pair and not by a key.
	verifier, err := identitysvc.NewIDTokenVerifier(cfg.Project, firebaseKeys{mcpauth.NewSecureTokenKeys()})
	if err != nil {
		return err
	}
	mint, err := identitysvc.NewSigner(identitysvc.SignerConfig{
		Issuer: identitysvc.IssuerPrefix + cfg.Project,
		KeyID:  current.KID,
		KMS:    signer,
		Set:    set,
		Tokens: verifier,
	})
	if err != nil {
		return err
	}
	published, err := identitysvc.NewKeySet(rotation, set)
	if err != nil {
		return err
	}
	lists, err := openPairedList(ctx, cfg, client, verifier)
	if err != nil {
		return err
	}
	return serve(withWarnings(routes(identitysvc.NewHandler(mint), published, lists), os.Stdout,
		keySetExpiring(published.DaysLeft, cfg.AlertDays), rotationDue(current.NotBefore, time.Now)))
}

// routes is every route this program answers.
func routes(assertions *identitysvc.Handler, published *identitysvc.KeySet, lists *identitysvc.PairedListHandler) *http.ServeMux {
	mux := assertions.Mux()
	published.Mount(mux)
	lists.Mount(mux)
	return mux
}

// openRotation reads each key version's public half from Cloud KMS and answers
// the rotation over them with the version that signs. The halves are read and
// not configured, so what is published is what the key ring holds.
func openRotation(ctx context.Context, ring identitysvc.PublicKeyRing, versions []keyVersion, now time.Time) (*identitysvc.Rotation, keyVersion, error) {
	keys := make([]identitysvc.SigningKey, 0, len(versions))
	for _, v := range versions {
		public, err := identitysvc.ReadPublicKey(ctx, ring, v.Version)
		if err != nil {
			return nil, keyVersion{}, fmt.Errorf("the signing key %q: %w", v.KID, err)
		}
		keys = append(keys, identitysvc.SigningKey{KID: v.KID, Public: public, NotBefore: v.NotBefore})
	}
	rotation, err := identitysvc.NewRotation(keys)
	if err != nil {
		return nil, keyVersion{}, err
	}
	current, ok := rotation.Current(now)
	if !ok {
		return nil, keyVersion{}, fmt.Errorf("%s: no key has started signing yet, so this service could sign nothing", varKeys)
	}
	for _, v := range versions {
		if v.KID == current.KID {
			return rotation, v, nil
		}
	}
	return nil, keyVersion{}, fmt.Errorf("%s names no key %q", varKeys, current.KID)
}

// openPairedList builds the paired-list route over the project's database, as
// the service's own account.
func openPairedList(ctx context.Context, cfg config, client identitysvc.SymmetricKMS, verifier *identitysvc.IDTokenVerifier) (*identitysvc.PairedListHandler, error) {
	sealer, err := identitysvc.NewKMSListSealer(client, cfg.ListKey)
	if err != nil {
		return nil, err
	}
	tokens, err := google.DefaultTokenSource(ctx, databaseScopes...)
	if err != nil {
		return nil, fmt.Errorf("the paired list's database credentials: %w", err)
	}
	db, err := rtdb.New(cfg.DatabaseURL, rtdb.Auth{Source: tokens})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", varDatabase, err)
	}
	store, err := identitysvc.NewRTDBPairedStore(db)
	if err != nil {
		return nil, err
	}
	list, err := identitysvc.NewPairedList(sealer, store)
	if err != nil {
		return nil, err
	}
	return identitysvc.NewPairedListHandler(verifier, list)
}

// deadline is a date the owner has to act before: the event its alert matches
// (terraform/main.tf), how many days are left, how many are the warning window,
// and what to do.
type deadline struct {
	event    string
	daysLeft func(context.Context) (int, error)
	window   int
	message  string
}

func keySetExpiring(daysLeft func(context.Context) (int, error), window int) deadline {
	return deadline{"keyset_expiring", daysLeft, window, "the signed key set expires in %d day(s): sign a new one"}
}

// rotationDue counts to the end of the current key's signing period. Builds
// that pin the key refuse it one overlap later (P8), so this comes first.
func rotationDue(started time.Time, now func() time.Time) deadline {
	due := started.Add(identitysvc.RotationPeriod)
	left := func(context.Context) (int, error) {
		return int(math.Floor(due.Sub(now()).Hours() / 24)), nil
	}
	return deadline{"rotation_due", left, rotationWarnDays, "the signing key's 90 days end in %d day(s): rotate it (docs/mobile-identity-pairing/key-ceremony.md)"}
}

// withWarnings warns of both deadlines: each is a parameter, so neither can be
// left out.
func withWarnings(next http.Handler, out io.Writer, keySet, rotation deadline) http.Handler {
	return warnBefore(warnBefore(next, keySet, out), rotation, out)
}

// warnBefore writes the line a deadline's alert matches while the deadline is
// inside its window. It runs on a request because Cloud Run gives an idle
// container no CPU, and at most once an hour; the uptime check in
// terraform/main.tf is the request when nobody else calls.
func warnBefore(next http.Handler, d deadline, out io.Writer) http.Handler {
	var due atomic.Int64
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := time.Now()
		if at := due.Load(); now.UnixNano() >= at && due.CompareAndSwap(at, now.Add(expiryWarnEvery).UnixNano()) {
			// The caller hanging up must not cost the hour's one read.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), expiryReadTimeout)
			left, err := d.daysLeft(ctx)
			cancel()
			switch {
			case err != nil:
				due.Store(now.Add(expiryRetry).UnixNano())
				log.Printf("the days left for %s could not be read: %v", d.event, err)
			case left <= d.window:
				line, _ := json.Marshal(map[string]any{
					"severity": "WARNING", "event": d.event, "days_left": left,
					"message": fmt.Sprintf(d.message, left),
				})
				fmt.Fprintf(out, "%s\n", line)
			}
		}
		next.ServeHTTP(w, r)
	})
}

// loadConfig reads this program's environment.
//
// Every variable this program reads must be set and non-empty, and every
// `FUGARO_` variable it does not read is refused: a name spelled wrongly, or one
// left over from another service's deployment, would otherwise run as a default
// nobody chose — and for this service a defaulted key id or project id would be
// an assertion signed for a project nobody named.
func loadConfig(environ []string) (config, error) {
	read := map[string]string{}
	for _, entry := range environ {
		name, value, ok := strings.Cut(entry, "=")
		if !ok {
			return config{}, fmt.Errorf("the environment holds %q, which is not a NAME=value pair", entry)
		}
		if !strings.HasPrefix(name, deployVarPrefix) {
			continue
		}
		read[name] = value
	}
	value := func(name string) (string, error) {
		value, ok := read[name]
		if !ok {
			return "", fmt.Errorf("the environment does not set %s, and this service cannot start without it", name)
		}
		if strings.TrimSpace(value) == "" {
			return "", fmt.Errorf("the environment sets %s to nothing, and a variable this service reads has no empty meaning", name)
		}
		delete(read, name)
		return strings.TrimSpace(value), nil
	}
	cfg := config{}
	var keys, days string
	for _, into := range []struct {
		name string
		to   *string
	}{
		{varProject, &cfg.Project},
		{varKeys, &keys},
		{varKeySet, &cfg.KeySetURL},
		{varAlertDays, &days},
		{varDatabase, &cfg.DatabaseURL},
		{varListKey, &cfg.ListKey},
	} {
		got, err := value(into.name)
		if err != nil {
			return config{}, err
		}
		*into.to = got
	}
	for name := range read {
		return config{}, fmt.Errorf("the environment sets %s, which this program does not read: a variable spelled wrongly or set for another service would otherwise run as a default nobody chose", name)
	}
	// The location is read here as well as at startup so that a variable that is
	// not a bucket URI at all is named as a configuration mistake rather than
	// reported later as a bucket that could not be opened.
	if _, _, err := splitBucketURL(cfg.KeySetURL); err != nil {
		return config{}, fmt.Errorf("%s: %w", varKeySet, err)
	}
	if err := json.Unmarshal([]byte(keys), &cfg.Keys); err != nil {
		return config{}, fmt.Errorf("%s is not a list of signing keys: %w", varKeys, err)
	}
	var err error
	if cfg.AlertDays, err = strconv.Atoi(days); err != nil || cfg.AlertDays <= 0 {
		return config{}, fmt.Errorf("%s is %q, and it is a positive number of days", varAlertDays, days)
	}
	return cfg, nil
}

// firebaseKeys is the ID token verifier's key set over Google's published
// JWKS.
//
// It translates one sentinel and only one: mcpauth's ErrUnknownKeyID — a token
// whose key the set does not hold, which is a refusal of that token — becomes
// this package's, so the verifier tells a rotation from an outage. Everything
// else, mcpauth's ErrUnavailable included, travels as itself: a key endpoint
// that could not be read is this service's fault and answers 503 rather than
// anybody's bad sign-in.
type firebaseKeys struct {
	keys *mcpauth.SecureTokenKeys
}

func (f firebaseKeys) Key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	key, err := f.keys.Key(ctx, kid)
	if err != nil && errors.Is(err, mcpauth.ErrUnknownKeyID) {
		return nil, fmt.Errorf("%w: %w", identitysvc.ErrUnknownKeyID, err)
	}
	return key, err
}

// bucketKeySet is the served, root-signed key set as the deployment holds it:
// the document A4's signing command wrote and A2 serves, read from the object
// only the owner writes (O7). It is read per request rather than cached: the
// document is small, a read is one round trip, and a signer deciding whether it
// may sign is the last place to hold an answer that has since been replaced.
type bucketKeySet struct {
	bucket *blobx.Bucket
	key    string
}

// newBucketKeySet opens the bucket once, at startup, so a bucket this service
// cannot reach is a refusal to start rather than the first person's sign-in.
func newBucketKeySet(ctx context.Context, rawURL string) (*bucketKeySet, error) {
	bucketURL, key, err := splitBucketURL(rawURL)
	if err != nil {
		return nil, err
	}
	bucket, err := blobx.Open(ctx, bucketURL)
	if err != nil {
		return nil, fmt.Errorf("the bucket the served key set lives in: %w", err)
	}
	return &bucketKeySet{bucket: bucket, key: key}, nil
}

// splitBucketURL reads the one variable that names the served key set: a bucket
// URI of the form gs://bucket/object, split into the bucket to open and the
// object to read. The scheme is kept and not assumed to be `gs` — a local run
// reads a file:// or mem:// location, which is how this program is exercised
// without a cloud — and the object is required, because a location with no
// object is a bucket whose key set nobody named.
func splitBucketURL(rawURL string) (bucketURL, key string, err error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", "", errors.New("the served key set's location is not a bucket URI such as gs://bucket/object")
	}
	key = strings.TrimPrefix(u.Path, "/")
	if key == "" {
		return "", "", errors.New("the served key set's location names no object in the bucket")
	}
	return u.Scheme + "://" + u.Host, key, nil
}

// Current reads the served document and answers the two things the signer needs
// from it. The document's own signature is not verified here: what signed it and
// whether its `seq` is above the floor is the publisher's and the project
// verifier's (A2, P1), and the signer reads only whether the key it holds is
// published and whether the publication is still in its life.
func (s *bucketKeySet) Current(ctx context.Context) (identitysvc.ServedSet, error) {
	doc, err := s.Document(ctx)
	if err != nil {
		return identitysvc.ServedSet{}, err
	}
	return identitysvc.ParseServedSet(doc)
}

// Document answers the signed set as the owner wrote it, for the pinned URL.
func (s *bucketKeySet) Document(ctx context.Context) ([]byte, error) {
	doc, _, err := s.bucket.ReadMaxStrict(ctx, s.key, maxKeySetBytes)
	if err != nil {
		return nil, fmt.Errorf("reading the served key set: %w", err)
	}
	if len(doc) == 0 {
		return nil, errors.New("the served key set is empty")
	}
	return doc, nil
}

// AsymmetricSigner is the whole of what this program needs of Cloud KMS: sign
// bytes with one asymmetric key version. It is *kms.KeyManagementClient as it
// stands, and like every other seam here it is an interface so that the test
// that builds a program's worth of configuration does not need a key ring.
type AsymmetricSigner interface {
	AsymmetricSign(ctx context.Context, req *kmspb.AsymmetricSignRequest, opts ...gax.CallOption) (*kmspb.AsymmetricSignResponse, error)
}

// crcTable is the checksum Cloud KMS counts in: Castagnoli's, not the IEEE one,
// because the field is named crc32c on both sides of the call.
var crcTable = crc32.MakeTable(crc32.Castagnoli)

// kmsSigner signs an assertion through one asymmetric key version's own signing
// API, so the private half never leaves the managed store and no file, fixture
// or environment here holds one (.claude/rules/ee.md R5).
//
// The pattern is ee/keyservice/kmssigner.go's, copied rather than imported: that
// signer belongs to the minter, and its file and its test say the minter's
// program is the only one that builds it. The checks are the same ones and for
// the same reason — a signature is what turns claims into an assertion a project
// accepts, so an answer that arrived damaged or in part would be one nobody can
// verify, minted as though it worked. Cloud KMS answers a CRC32C of the
// signature beside it and checks one sent with the payload, so both directions
// are compared: the bytes signed are the ones this service built, and the
// signature answered is the one the key ring made. Neither is a cryptographic
// check — the project's verifier is that — but they are what tells a truncated
// answer from a whole one before an assertion is assembled around it.
type kmsSigner struct {
	client     AsymmetricSigner
	keyVersion string
}

// newKMSSigner builds the signer this deployment signs through.
//
// The key version is required and is not a default: an asymmetric key has no
// primary version to fall back to, so a signer built with none would sign nothing
// at all — and the failure would arrive at the first person's sign-in rather than
// at the start, which is the shape a deploy is most expensive in.
func newKMSSigner(client AsymmetricSigner, keyVersion string) (*kmsSigner, error) {
	if client == nil {
		return nil, errors.New("a KMS signer has no client, so it can sign nothing")
	}
	version := strings.TrimSpace(keyVersion)
	if version == "" {
		return nil, errors.New("a KMS signer names no key version, and an asymmetric key has no primary version to fall back to")
	}
	return &kmsSigner{client: client, keyVersion: version}, nil
}

// Sign hands the payload to the key version's signing API and answers the
// signature it made.
//
// The payload travels as the request's `data` and not as a digest: the signing
// key is Ed25519 (A3), and a managed Ed25519 key signs the payload itself — a
// digest would be signed as opaque bytes and what came back would verify
// nowhere.
func (s *kmsSigner) Sign(ctx context.Context, payload []byte) ([]byte, error) {
	if len(payload) == 0 {
		return nil, errors.New("a signature over no bytes is one every empty payload shares, so there is no assertion to mint from it")
	}
	sum := int64(crc32.Checksum(payload, crcTable))
	answer, err := s.client.AsymmetricSign(ctx, &kmspb.AsymmetricSignRequest{
		Name:       s.keyVersion,
		Data:       payload,
		DataCrc32C: wrapperspb.Int64(sum),
	})
	if err != nil {
		return nil, fmt.Errorf("the key ring's signing API: %w", err)
	}
	if !answer.GetVerifiedDataCrc32C() {
		return nil, fmt.Errorf("the key ring did not check the %d byte(s) it was asked to sign, so what it signed is not what this service built", len(payload))
	}
	// The answer names the key version that signed, and it is compared rather
	// than read: a signature under a version this service did not ask for is an
	// assertion whose `kid` names a key nobody published.
	if signed := answer.GetName(); signed != "" && signed != s.keyVersion {
		return nil, fmt.Errorf("the key ring signed with %s, and this service signs under %s", signed, s.keyVersion)
	}
	signature := answer.GetSignature()
	if len(signature) == 0 {
		return nil, errors.New("the key ring answered an empty signature")
	}
	counted := answer.GetSignatureCrc32C()
	if counted == nil || counted.Value != int64(crc32.Checksum(signature, crcTable)) {
		return nil, fmt.Errorf("the key ring answered a %d-byte signature whose bytes are not the ones it counted, so the signature is not the one it made", len(signature))
	}
	return signature, nil
}

// serve runs the routes on the platform's port until the platform asks the
// container to stop, then lets what is in flight finish.
func serve(handler http.Handler) error {
	port := os.Getenv("PORT")
	if port == "" {
		port = defaultPort
	}
	server := &http.Server{
		Addr:              ":" + port,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	done := make(chan error, 1)
	go func() {
		err := server.ListenAndServe()
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		done <- err
	}()
	stop, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	select {
	case err := <-done:
		return err
	case <-stop.Done():
		ctx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
		defer cancel()
		return server.Shutdown(ctx)
	}
}
