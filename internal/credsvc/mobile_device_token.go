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

// firebaseTokenUID makes the signature, audience, issuer and time checks verifyRun
// makes for a run's token and answers the uid, or "" where the two uid claims
// disagree. why is a refusal of the token; err is the service's own failure.
func firebaseTokenUID(ctx context.Context, keys KeySource, project string, now time.Time, idToken string) (uid, why string, err error) {
	head, claims, err := decodeJWT(idToken)
	if err != nil {
		return "", "is not a JWT", nil
	}
	if claimString(head, "alg") != "RS256" {
		return "", "is not signed with RS256", nil
	}
	key, err := keys.Key(ctx, claimString(head, "kid"))
	if errors.Is(err, ErrUnknownKeyID) {
		return "", "is signed with a key Google does not publish", nil
	}
	if err != nil {
		return "", "", err
	}
	if verifySignature(idToken, key) != nil {
		return "", "does not verify", nil
	}
	if claimString(claims, "aud") != project || claimString(claims, "iss") != firebaseIssuer(project) {
		return "", "was issued by another Firebase project", nil
	}
	if exp, ok := claimInt(claims, "exp"); !ok || !now.Before(time.Unix(exp, 0)) {
		return "", "has expired", nil
	}
	if iat, ok := claimInt(claims, "iat"); ok && time.Unix(iat, 0).After(now.Add(clockSkew)) {
		return "", "is issued in the future", nil
	}
	uid = claimString(claims, "sub")
	if uid != claimString(claims, "user_id") {
		return "", "", nil
	}
	return uid, "", nil
}

// VerifyDevice answers the device a phone's token names. A token that fails a check
// is ErrUnverified; any other error but errMobileDeviceGone is the service's own
// failure.
func (v mobileDeviceTokens) VerifyDevice(ctx context.Context, idToken string) (MobileDeviceProof, error) {
	refuse := func(why string) (MobileDeviceProof, error) {
		return MobileDeviceProof{}, fmt.Errorf("%w: the device token %s", ErrUnverified, why)
	}
	uid, why, err := firebaseTokenUID(ctx, v.keys, v.project, v.now(), idToken)
	if err != nil {
		return MobileDeviceProof{}, err
	}
	if why != "" {
		return refuse(why)
	}
	if mobileDeviceUIDValid(uid) != nil {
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
