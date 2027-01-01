package personsession

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/mailbox/keychain"
)

// Keychain is the one place a session is kept. Tests replace it with a Fake.
var Keychain = keychain.System

const (
	recordVersion = 1
	// itemMax is what Windows' credential store holds, the least of the platforms.
	itemMax = 2560
)

// keychainTimeout bounds one call of the keychain's program: a locked keyring may
// wait on a desktop prompt nobody answers. A variable for tests.
var keychainTimeout = 30 * time.Second

var errTooLarge = errors.New("the value is over what a keychain item holds")

// record is the session: the device key and the refresh token are one item, so
// neither is ever stored without the other.
type record struct {
	V int `json:"v"`
	// ID ties the cached tokens to this sign-in.
	ID           string      `json:"id"`
	Endpoint     string      `json:"endpoint"`
	GCPProject   string      `json:"gcp"`
	Key          []byte      `json:"key"`
	RefreshToken string      `json:"rt"`
	Role         access.Role `json:"role"`
	Email        string      `json:"email"`
	Sub          string      `json:"sub"`
	APIKey       string      `json:"api_key"`
	// Services are the URLs a front-door token is cached for, so that a logout
	// finds every item.
	Services []string `json:"services,omitempty"`
}

func (r record) device() ed25519.PrivateKey { return ed25519.NewKeyFromSeed(r.Key) }

// cached is one short-lived token.
type cached struct {
	ID      string `json:"id"`
	Token   string `json:"t"`
	Expires int64  `json:"e"`
}

// renewBefore is how long before its end a token is no longer handed out.
const renewBefore = 2 * time.Minute

func (c cached) good() bool {
	return c.Token != "" && now().Add(renewBefore).Before(time.Unix(c.Expires, 0))
}

const (
	kindSession = "session"
	kindAccess  = "access"
	kindPerson  = "person"
)

func kindDoor(service string) string {
	sum := sha256.Sum256([]byte(service))
	return "door-" + hex.EncodeToString(sum[:8])
}

// SessionItem is the keychain item that holds a GCP project's session.
func SessionItem(gcpProject string) string { return "fugaro-" + gcpProject + "-" + kindSession }

func itemFor(gcpProject, kind string) (keychain.Item, error) {
	if gcpProject == "" {
		return keychain.Item{}, errors.New("no GCP project to look a session up by")
	}
	return keychain.ParseItem("fugaro-"+gcpProject+"-"+kind, gcpProject)
}

// put writes v as base64url JSON: macOS takes no other alphabet.
func put(ctx context.Context, store keychain.Store, gcpProject, kind string, v any) error {
	item, err := itemFor(gcpProject, kind)
	if err != nil {
		return err
	}
	doc, err := json.Marshal(v)
	if err != nil {
		return err
	}
	value := base64.RawURLEncoding.EncodeToString(doc)
	if len(value) > itemMax {
		return errTooLarge
	}
	// A cancelled command must still finish its write.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), keychainTimeout)
	defer cancel()
	return store.Put(ctx, item, keychain.NewKey([]byte(value)))
}

// get reads what put wrote. A value this release cannot read is no value.
func get(ctx context.Context, store keychain.Store, gcpProject, kind string, v any) (bool, error) {
	item, err := itemFor(gcpProject, kind)
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, keychainTimeout)
	defer cancel()
	key, err := store.Key(ctx, item)
	if errors.Is(err, keychain.ErrNoKey) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	doc, err := base64.RawURLEncoding.DecodeString(string(key.Bytes()))
	return err == nil && json.Unmarshal(doc, v) == nil, nil
}

func remove(ctx context.Context, store keychain.Store, gcpProject, kind string) error {
	item, err := itemFor(gcpProject, kind)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, keychainTimeout)
	defer cancel()
	return store.Delete(ctx, item)
}

func readRecord(ctx context.Context, store keychain.Store, gcpProject string) (record, bool, error) {
	var r record
	ok, err := get(ctx, store, gcpProject, kindSession, &r)
	if !ok || r.V != recordVersion || len(r.Key) != ed25519.SeedSize || r.RefreshToken == "" || r.GCPProject != gcpProject {
		return record{}, false, err
	}
	return r, true, nil
}

// removeAll deletes the session first, so that a failure part way leaves only
// tokens that end within the hour.
func removeAll(ctx context.Context, store keychain.Store, r record) error {
	err := remove(ctx, store, r.GCPProject, kindSession)
	return errors.Join(err, removeTokens(ctx, store, r))
}

func removeTokens(ctx context.Context, store keychain.Store, r record) error {
	kinds := []string{kindAccess, kindPerson}
	for _, s := range r.Services {
		kinds = append(kinds, kindDoor(s))
	}
	var errs []error
	for _, k := range kinds {
		errs = append(errs, remove(ctx, store, r.GCPProject, k))
	}
	return errors.Join(errs...)
}

// CheckKeychain says whether this computer can keep a session at all, by writing
// an item and removing it: a keychain can be readable and still take nothing.
func CheckKeychain(ctx context.Context) error {
	const probe = "login-check"
	store := Keychain()
	if err := put(ctx, store, probe, kindSession, "ok"); err != nil {
		return fmt.Errorf("this computer has no usable keychain to keep a sign-in: %w", err)
	}
	return remove(ctx, store, probe, kindSession)
}
