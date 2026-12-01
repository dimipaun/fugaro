package token

import (
	"crypto/rand"
	"encoding/base64"
	"io"
)

// The one spelling this package writes a key in (D171): unpadded base64url. It
// is how a pairing's MAC key travels inside SealDelivery's payload (device.go's
// wire) and how `fugaro pair` stores the pairing key in the operator's keychain
// and in the database, so the bytes the phone holds, the bytes the keychain
// item holds and the bytes the database node holds are one value and not three
// encodings of it.
//
// It is an encoding and nothing more: nothing here is a seal, a KDF or a
// protection, and EncodeKey claims no more than that.

// KeySize is the length in bytes of every key this package draws: a pairing's
// MAC key (NewMACKey) and the device envelope's own keys. A key is generated at
// 32 bytes and carried as one unpadded base64url string (43 characters).
const KeySize = 32

// keyReader is the random source every draw in this package reads from
// (NewMACKey, and the device envelope's keys through their own readers):
// crypto/rand, replaced only by tests.
var keyReader io.Reader = rand.Reader

// EncodeKey renders key in the one spelling this package carries a key in: one
// unpadded base64url string.
func EncodeKey(key []byte) string { return base64.RawURLEncoding.EncodeToString(key) }
