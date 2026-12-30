package cli

//fugaro:labels unplaced

// The mobile identity pairing's security claims, pinned (the mobile identity
// plan's D1, F27; D2798).
//
// I1 wired the identity project, the signer, the public service and the app's
// session together; J5c and P9 changed what a phone holds and what a member
// removal reaches. This file is the documentation half of those tasks, and it
// is the half that rots silently: the acceptance is SECURITY.md's own
// subsection, the amendment of the pairing-key paragraph for a phone that no
// longer has a MAC key, and the two rows of the website's claims file that
// D2798 requires. A release that shipped the identity project without
// SECURITY.md's reach, its revocation limits and its residual risk would be a
// documentation failure of a security feature, so every one of them is pinned
// here as a sentence.
//
// Two things about how the pins are read, borrowed from docs_workspaces_security_test.go:
//
//   - **The claims are read out of the section** (docSection), never out of the
//     whole document. A claim stated only in the push section or the pairing
//     key's section must not satisfy a pin on its own: the identity project's
//     limits are stated in one place, and that is where a reader finds them.
//   - **The overclaims are read out of the whole document**, because a bullet
//     that points at the section is as wrong as the section is. Each banned
//     sentence is one a rewrite drifts into: that the identity project is not a
//     runtime dependency, that revocation is immediate, that the public service
//     can be reached only by a paired phone, that IAM limits what the signer
//     signs, that the device key is hardware-backed on every platform, and that
//     a notification's absence from the synced list is what keeps the endpoints
//     off Fugaro's side.
//
// The red step is this file's first run: the sentences it pins are not written
// yet, so it fails on the section's own absence.

import (
	"strings"
	"testing"
)

// miSecurityHeading is the subsection SECURITY.md states the mobile identity
// project's trust model in. It is a "###" beside the pairing key's own section
// and the push section's, in the existing shape F27 names: what is reachable,
// what a stolen token or phone reaches, what revocation does not do, and the
// residual risk.
const miSecurityHeading = "### The mobile app's identity project, the session and the synced list"

// TestDocsMobileIdentitySecurityStatesTheModel is D1's headline pin: the
// identity project as a runtime dependency, the public service and what reaches
// it, what a stolen assertion, session token and phone reach, what revocation
// does not do, the F8 single point of compromise, the O8 signer-account reach
// IAM cannot limit, the O13 mailbox authority a compromise of that service
// gains, the O7 pinned root key and signed key set and the CLI release a lost
// root needs, the O7 deployer who can run as the signer, the O16/O17 consumer
// key in KMS and its fingerprint, the synced list's contents, the O14 last-grant
// revocation, and the residual risk.
func TestDocsMobileIdentitySecurityStatesTheModel(t *testing.T) {
	s := readDoc(t, "SECURITY.md")
	if !strings.Contains(s, "\n"+miSecurityHeading+"\n") {
		t.Fatalf("SECURITY.md has no `%s` section: the identity project signs every pairing and restore, and the section is where the trust model states what it reaches", miSecurityHeading)
	}
	section := flattenDoc(docSection(t, "SECURITY.md", s, miSecurityHeading))
	for _, want := range []string{
		// The runtime dependency (F2, D2798), the second public service (F31,
		// O8) and the seven routes it serves.
		"**A phone that pairs by identity is served by a second, public Cloud Run service, and the identity project is a runtime dependency of pairing and restore",
		"`fugaro-mobile`",
		"`/mobile/v1/pair`",
		"`/mobile/v1/invite`",
		"`/mobile/v1/self-code`",
		"`/mobile/v1/refresh`",
		"`/mobile/v1/restore/challenge`",
		"`/mobile/v1/restore`",
		"`/mobile/v1/revoke-self`",
		"stays private with its invoker grant untouched",
		"carries no Secret Manager grant",
		// What the outage reaches, and what it does not.
		"its outage blocks a new pairing, a new-device restore",
		"once a refresh credential has lapsed, the re-issue behind it",
		// Reachability: anyone may call the container, and the process is the gate.
		"**Any host may reach the container, and the process is the gate.**",
		"are refused before any route acts",
		"the private service mounts none of the mobile routes",
		// The one route a Google sign-in opens, and what a stolen one reaches.
		"the only mobile route that takes a bearer token",
		"could not use it: the phone must also be signed in as that address",
		"Nothing limits how often a member asks",
		// A stolen assertion, session token and phone.
		"**What a stolen assertion, session token and phone reach.**",
		"single-use by its `jti`",
		"two minutes",
		"the QR nonce at pairing or a service-issued challenge at restore",
		"a replay is refused",
		"bound to a device key",
		"until an admin revokes the device or the person signs out everywhere",
		"The one just replaced still works until its successor has been used once",
		"An older one ends the session.",
		"The signature covers the token alone",
		"without the key, until the successor has been used once",
		"that person cannot restore the project on any phone until they pair again",
		// What revocation does not do: the access token already minted, the
		// person's other devices, and the lag.
		"**What revocation does not do.**",
		"an access token already minted keeps working until it expires",
		"not instantaneous across a person's devices",
		"ends only the signing-out phone's own sessions",
		"with the stored refresh token and a device-key signature, so it needs no live session",
		// The F8 single point of compromise.
		"**The single point of compromise (F8).**",
		"can mint an assertion for any member into every project that carries that member",
		"**The QR nonce protects only the first pairing**",
		// The O8 signer-account reach, which IAM cannot limit to device claims.
		"**The signer account's reach, which IAM cannot limit (O8).**",
		"`iam.serviceAccounts.signJwt`",
		"signs any claim set for any uid",
		"no route takes a caller-chosen uid or claim",
		"a key that can be disabled alone and an audit trail of its own, and nothing more",
		// The O13 mailbox authority a compromise of the public service gains.
		"**The mailbox authority a compromise of that service gains (O13).**",
		"plant a key on a device node and gain that device's mailbox authority",
		"the caps and deleting the node remain the controls",
		"The consumer's role check is not one of them",
		"to hold `operator` or `admin` in that repository on the roster at that moment",
		// The O7 pinned root key and root-signed key set.
		"**The pinned root key and the signed key set (O7).**",
		"a fetched set is accepted only inside an envelope the root key signed",
		"a `seq` no lower than the cached one",
		"**The root key lives in Cloud KMS in a separate, owner-only project**",
		"**A lost or compromised root needs a CLI release with a new root**",
		// The O7 deployer who can run as the signer.
		"**A deployer to the identity project who can run as the signer still signs any assertion (O7).**",
		"can redeploy the signer and sign any assertion with the legitimate key",
		// The O16/O17 consumer key in KMS and the fingerprint the phone checks.
		"**The consumer key lives in Cloud KMS, and the phone checks its fingerprint (O16, O17).**",
		"private half never leaves Cloud KMS",
		"hashes to the fingerprint the QR carried",
		"forging a reply needs the public service and a second system",
		// The synced list, K1's contents and what the sync tells the identity
		// project.
		"**The synced list holds opaque ids and endpoints, and nothing else (K1).**",
		"the project's opaque id, the endpoint, which of the person's identities paired it, and the fingerprint of that project's consumer key",
		"sealed with a symmetric Cloud KMS key whose material never leaves KMS",
		"with the uid bound in as additional authenticated data",
		"**No workspace session token is stored**",
		"**The identity project also holds each person's sign-in account.**",
		"**A person deletes that account themselves**",
		"**A project keeps what it recorded about them until its admin removes them**",
		"which endpoints a person pairs with",
		"the identity project stores no entry",
		"an entry stored before is removed when a phone paired with the project next hears the setting; one held with another address or key stays until the person forgets it in the app, and a phone that still has that project can save it again",
		"at the platform's this-device-only keychain level, so no backup carries it to another phone",
		// The O14 last-grant revocation, and the off switch.
		"**Revoking a person's last roster grant ends their mobile access (O14).**",
		"deletes the member record, every device node of that address and every refresh family",
		"and any invitation still open for it",
		"An account deleted and made again under the same address is a new identity",
		"`fugaro user revoke user:EMAIL --role ROLE --scope SCOPE` for each pair of theirs that `fugaro user ls` shows, then `fugaro invite EMAIL --role ROLE`",
		"**`mobile.enabled`** switch is off",
		"`mobile_disabled`",
		"**Turning phone access off pauses every phone and deletes nothing of theirs.**",
		"**A tampered phone loses the database too**",
		"the database rules admit a phone only while the switch is on",
		// The strict switch, which is the per-project answer to F8.
		"**The strict switch, and what it does not close.**",
		"`mobile.strict_new_device`",
		"refuses every silent restore",
		"every device pairs again with a QR code, one the project knows included",
		// Residual risk, every item of the acceptance's list named.
		"**Residual risk.**",
		"a single point of compromise for every project that accepts its assertions",
		"a stolen phone keeps its session until",
		"exactly as strong as its operating system",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("the `%s` section never says %q: the identity project signs every pairing and restore, and this section is where SECURITY.md states what each surface reaches", miSecurityHeading, want)
		}
	}

	// The overclaims a rewrite drifts into, read out of the whole document.
	for _, banned := range []string{
		"the identity project is not a runtime dependency",
		"revocation is immediate",
		"the public service can be reached only by a paired phone",
		"IAM limits which claims the signer signs",
		"the device key is hardware-backed",
		"the synced list keeps the endpoints off Fugaro's side",
		// The four the code is narrower than: a prior device is retired only for
		// its own person, sign-out reaches
		// this phone's own sessions with no live session needed, the strict
		// switch refuses every restore, and sync off leaves the phone's own list
		// where the platform's backup can carry it.
		"the service verifies it and deletes the old device node",
		"only while the app holds a live session",
		"requires a device the project has not seen",
		"keeps the list on the phone",
	} {
		if strings.Contains(flattenDoc(s), banned) {
			t.Errorf("SECURITY.md says %q: that is wider than the design and wider than the tree", banned)
		}
	}
}

// TestDocsMobileIdentitySecurityAmendsTheCloudCopy is O6's half: the pairing
// key's section states the MAC-era pairing's three homes, its readers and what
// its destroy does, and a phone paired by identity has none of them. Without
// the amendment the section tells a reader a phone that never had a MAC key has
// one in a laptop keychain and in a Secret Manager container, which is false
// from the day the identity flow lands.
func TestDocsMobileIdentitySecurityAmendsTheCloudCopy(t *testing.T) {
	s := readDoc(t, "SECURITY.md")
	const heading = "### The pairing key's cloud copy, and who can read it"
	section := flattenDoc(docSection(t, "SECURITY.md", s, heading))
	for _, want := range []string{
		"**A phone paired by identity has no pairing key, so none of this applies to it (O6).**",
		"accepts a device signature and refuses a MAC",
		"no keychain item, no Secret Manager version and no local config item for it",
		"the old device's Firebase ID token",
		"deletes that device's node and refresh family only when the device belongs to the same person, and refuses the pairing otherwise",
		"the old device's node standing",
		"`fugaro pair revoke`",
		"the MAC key items of any uid left with no device node",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("SECURITY.md's `%s` section does not state %q: the section's three homes and its destroy are the MAC-era pairing's, and a phone paired by identity has none of them (O6)", heading, want)
		}
	}
}

// TestDocsMobileIdentitySecurityClaimsFile is D2798's third file: the website's
// claims file carries the identity project as a runtime dependency of pairing
// and restore, and what the synced list holds. Both are `planned`, because
// neither is in a released app, and a row marked `shipped` here would be the
// false present tense the file exists to prevent.
func TestDocsMobileIdentitySecurityClaimsFile(t *testing.T) {
	const path = "website/data/mobile-claims.yaml"
	doc := readDoc(t, path)
	for _, row := range []struct{ state, text string }{
		{"planned", "Sign in with your email address: pairing and restore depend on an identity service the Fugaro project runs."},
		{"planned", "A synced list of your paired projects — ids, addresses and key fingerprints — so a new phone can bring them back."},
	} {
		block := "  - state: " + row.state + "\n    text: \"" + row.text + "\""
		if !strings.Contains(doc, block) {
			t.Errorf("%s has no %s row %q: the identity project is a runtime dependency of pairing and restore and the synced list holds the paired projects, and D2798 puts both on the page", path, row.state, row.text)
		}
	}
}
