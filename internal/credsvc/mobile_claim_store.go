package credsvc

// The compare-and-set store that makes a single-use value single-use across the
// public service's several instances (C1's ClaimStore, F39). The pairing
// route's jti and the restore route's challenge are both spent here, and the
// store is deliberately a database node and not a map in the process: two
// instances of the public service are two places a value would otherwise be
// unused in twice.
//
// It is the deployment's store and not a route's: the pairing route reaches it
// through the assertion verifier (P1), and the restore route holds it directly
// (K2). I1 wires it here so both sides of a pairing are the same instance.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/mobilesession"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// mobileClaimRoot is where the store keeps its nodes: under the same
// admin-only subtree the device nodes and the refresh families live in, which
// the rules deny every client and only a service account reaches.
const mobileClaimRoot = "config/admin/mobile/claims"

// RTDBClaimStore is C1's ClaimStore over the installation's database.
type RTDBClaimStore struct {
	// DB is the database; *rtdb.Client is one.
	DB creds.DB
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// claimNode is what one spent value leaves behind: when it was spent and when
// the record may be forgotten. A value read back after Expires is treated as
// unused, which is what keeps a jti and a challenge from accumulating forever.
type claimNode struct {
	Expires time.Time `json:"expires"`
}

// Claim records key as used for ttl and reports whether this call is the one
// that used it. False with no error is the ordinary case the store exists for:
// a value another instance (or an earlier call) already spent.
func (c RTDBClaimStore) Claim(ctx context.Context, namespace, key string, ttl time.Duration) (bool, error) {
	path, err := mobileClaimPath(namespace, key)
	if err != nil {
		return false, err
	}
	now := time.Now()
	if c.Now != nil {
		now = c.Now()
	}
	for range creds.DefaultAttempts {
		var raw json.RawMessage
		etag, found, err := c.DB.GetETag(ctx, path, &raw)
		if err != nil {
			return false, err
		}
		if found {
			var held claimNode
			if err := json.Unmarshal(raw, &held); err == nil && held.Expires.After(now) {
				return false, nil
			}
		}
		if err := c.DB.PutIfMatch(ctx, path, etag, claimNode{Expires: now.Add(ttl)}); err != nil {
			if errors.Is(err, rtdb.ErrPrecondition) {
				continue
			}
			return false, err
		}
		return true, nil
	}
	return false, creds.ErrContention
}

// mobileClaimPath is the node one value is spent at. The key is hashed rather
// than spelled into the path, because a jti and a challenge are caller-chosen
// text and a path is segments: a key carrying a separator, a dot or a `$` would
// reach another node than the one intended. The namespace is validated against
// C1's two constants so that a caller cannot invent a third store.
func mobileClaimPath(namespace, key string) (string, error) {
	switch namespace {
	case mobilesession.NamespaceJTI, mobilesession.NamespaceChallenge:
	default:
		return "", fmt.Errorf("credsvc: %q is not a namespace a single-use value is claimed under", namespace)
	}
	if key == "" {
		return "", errors.New("credsvc: a single-use value needs a key")
	}
	sum := sha256.Sum256([]byte(namespace + "\x00" + key))
	return mobileClaimRoot + "/" + namespace + "/" + hex.EncodeToString(sum[:]), nil
}

// mobileReachLife keeps a revision's mark past any update that was cut off.
const mobileReachLife = 365 * 24 * time.Hour

// RecordReach marks that this revision of the public service reads and writes the
// database with its own token. `fugaro update` takes the account's old database role
// away only once the revision that serves has left it (MobileReachPath).
func (c RTDBClaimStore) RecordReach(ctx context.Context, revision string) error {
	_, err := c.Claim(ctx, mobilesession.NamespaceJTI, mobileReachKey(revision), mobileReachLife)
	return err
}

// MobileReachPath is where RecordReach leaves a revision's mark.
func MobileReachPath(revision string) string {
	path, _ := mobileClaimPath(mobilesession.NamespaceJTI, mobileReachKey(revision))
	return path
}

func mobileReachKey(revision string) string { return "reach:" + revision }
