package credsvc

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// errMobileDeviceGone is a token this project issued to a device whose node is no
// longer there: there is nothing left to retire.
var errMobileDeviceGone = errors.New("credsvc: the device this token names has no node")

// mobileDeviceTokens is MobileDeviceTokens over the project's own Firebase signing
// keys. The address comes from the device node, because a custom token's ID token
// carries a uid and no address.
type mobileDeviceTokens struct {
	keys    KeySource
	project string
	devices MobileDeviceStore
	now     func() time.Time
}

// NewMobileDeviceTokens verifies ID tokens of firebaseProject with keys, which is
// NewGoogleKeys() in a deployment. A nil now is time.Now.
func NewMobileDeviceTokens(keys KeySource, firebaseProject string, devices MobileDeviceStore, now func() time.Time) MobileDeviceTokens {
	if now == nil {
		now = time.Now
	}
	return mobileDeviceTokens{keys: keys, project: firebaseProject, devices: devices, now: now}
}

// VerifyDevice makes the signature, audience, issuer, time and uid checks verifyRun
// makes for a run's token. A token that fails one is ErrUnverified; any other error
// but errMobileDeviceGone is the service's own failure.
func (v mobileDeviceTokens) VerifyDevice(ctx context.Context, idToken string) (MobileDeviceProof, error) {
	refuse := func(why string) (MobileDeviceProof, error) {
		return MobileDeviceProof{}, fmt.Errorf("%w: the device token %s", ErrUnverified, why)
	}
	head, claims, err := decodeJWT(idToken)
	if err != nil {
		return refuse("is not a JWT")
	}
	if claimString(head, "alg") != "RS256" {
		return refuse("is not signed with RS256")
	}
	key, err := v.keys.Key(ctx, claimString(head, "kid"))
	if errors.Is(err, ErrUnknownKeyID) {
		return refuse("is signed with a key Google does not publish")
	}
	if err != nil {
		return MobileDeviceProof{}, err
	}
	if verifySignature(idToken, key) != nil {
		return refuse("does not verify")
	}
	if claimString(claims, "aud") != v.project || claimString(claims, "iss") != firebaseIssuer(v.project) {
		return refuse("was issued by another Firebase project")
	}
	now := v.now()
	if exp, ok := claimInt(claims, "exp"); !ok || !now.Before(time.Unix(exp, 0)) {
		return refuse("has expired")
	}
	if iat, ok := claimInt(claims, "iat"); ok && time.Unix(iat, 0).After(now.Add(clockSkew)) {
		return refuse("is issued in the future")
	}
	uid := claimString(claims, "sub")
	if uid != claimString(claims, "user_id") || mobileDeviceUIDValid(uid) != nil {
		return refuse("names no device")
	}
	device, found, err := v.devices.Device(ctx, uid)
	if err != nil {
		return MobileDeviceProof{}, err
	}
	if !found {
		return MobileDeviceProof{}, errMobileDeviceGone
	}
	return MobileDeviceProof{UID: uid, Email: device.Email}, nil
}
