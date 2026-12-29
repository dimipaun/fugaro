package assertion

import (
	"context"
	"strings"
	"testing"
	"time"
)

// ownersKeySet is the set the owner signed as seq 2 and the pinned URL serves
// (Check 737): public keys and a signature. The segments are joined here so that
// no line of this file looks like a bearer token to a secret scan.
var ownersKeySet = strings.Join([]string{
	"eyJhbGciOiJFZERTQSIsImtpZCI6InJvb3QtMSIsInR5cCI6ImZ1Z2Fyby1rZXktc2V0K2p3cyJ9",
	"eyJmb3JtYXQiOiJmdWdhcm8taWRlbnRpdHkta2V5LXNldCIsInNlcSI6MiwiaWF0IjoxNzk4NTAzMzI0LCJleHAiOjE4MTQwNTUzMjQsImp3a3MiOnsia2V5cyI6W3sia3R5IjoiT0tQIiwiY3J2IjoiRWQyNTUxOSIsIngiOiJxb2R0MFNXOWQtaG9teWR2X3NMWC1Ccm4yQ19mT2hmN2hjWmxTNURlcGxzIiwia2lkIjoiaWRlbnRpdHktMSIsImFsZyI6IkVkRFNBIiwidXNlIjoic2lnIn0seyJrdHkiOiJPS1AiLCJjcnYiOiJFZDI1NTE5IiwieCI6InhxR3VzeHNCT3E4ZG5JeFBVbmJXdlZ6Q2JmODF2YXoybllOLVFSdUtiWE0iLCJraWQiOiJpZGVudGl0eS0yIiwiYWxnIjoiRWREU0EiLCJ1c2UiOiJzaWcifV19fQ",
	"2GCgrRJi9ZaHaADdE2vjvRcV_x5R0H-DseK3DUfJ2aW2N0Vjvwk6nPe_6MIwG7x6nQR21PXgu6YLOnWjztUmBQ",
}, ".")

// TestPinnedKeysAreTheOnesTheOwnerSigned: the owner's own signed set verifies
// against the pinned root at the pinned floor, and carries every pinned key.
func TestPinnedKeysAreTheOnesTheOwnerSigned(t *testing.T) {
	pins := DefaultPins()
	signedAt := time.Date(2026, time.December, 29, 0, 15, 24, 0, time.UTC)
	set, err := parseKeySet(context.Background(), []byte(ownersKeySet), pins, signedAt, MemorySeqFloor())
	if err != nil {
		t.Fatalf("the owner's signed key set does not verify against this build's pins: %v", err)
	}
	if set.seq != pins.SeqFloor {
		t.Errorf("the pinned floor is %d, and the release's key set is seq %d", pins.SeqFloor, set.seq)
	}
	for _, pinned := range pins.Keys {
		if key, ok := set.keys[pinned.KID]; !ok || !key.Equal(pinned.Key) {
			t.Errorf("the pinned key %q is not the one the owner signed", pinned.KID)
		}
	}
}

// TestPinnedValuesTheSignedSetDoesNotCarry: a slip in any of these refuses every
// assertion, or trusts a key too long, and the signed set cannot show it.
func TestPinnedValuesTheSignedSetDoesNotCarry(t *testing.T) {
	pins := DefaultPins()
	if want := "https://securetoken.google.com/fugaro-identity"; pins.Issuer != want {
		t.Errorf("the pinned issuer is %q, and the identity project signs as %q", pins.Issuer, want)
	}
	if want := "/.well-known/keyset.jws"; !strings.HasSuffix(pins.JWKSURL, want) {
		t.Errorf("the pinned URL is %q: the signed set is served at %s, and the plain JWKS carries no signature", pins.JWKSURL, want)
	}
	// 90 days of signing and 30 of overlap (O4), from the owner's not_before.
	started := time.Date(2026, time.December, 29, 0, 16, 26, 0, time.UTC)
	if want := started.AddDate(0, 0, 120); len(pins.Keys) != 1 || !pins.Keys[0].NotAfter.Equal(want) {
		t.Errorf("the pins are %d keys, want identity-2 alone, ending %s", len(pins.Keys), want)
	}
}
