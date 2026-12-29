# Fugaro Mobile Pairing Addendum

December 28, 2026. Amends the Fugaro Mobile App Identity, Pairing and Text Interface Spec. Where the two disagree on who can pair a phone, this one wins. Everything else in that spec stands.

This was written from the mobile screens page and earlier decisions, not from the code. Check the items under "Verify first" before building.

## Why

Pairing a phone currently needs an admin to issue a code that lasts 10 minutes. Both people have to be available at once, which doesn't work for remote teams. An admin should decide once who is on a project, and never have to handle phones.

## Decided

1. New people join through an invitation link sent to their email. It lasts 7 days.
2. People already on a project run `fugaro pair` on their own computer and scan the code. No admin is involved.
3. Both ship together in the first mobile release.
4. Unchanged: a new phone restores its projects after sign-in, except projects in strict mode.

## Rules for both

- A link or code only works for a signed-in account whose verified email matches the one it was issued to. Holding the link or code is never enough.
- Each one works once. Using it is atomic, so two phones can't both redeem it.
- The role comes from the project's allowlist at the moment of pairing. It is never stored in the link or code.
- Store only a hash of the token. Never log the token.
- Removing someone from the allowlist invalidates their unused links and codes.
- Links and codes are issued and redeemed by a server endpoint. Members get no direct database access and never need Terraform or project-owner rights.

## Invitation links

**Admin side**
- `fugaro invite <email> --role <viewer|operator|admin>` adds the person to the allowlist and creates the link. The command name is a proposal; reuse an existing one if it fits.
- Inviting the same email again replaces the earlier link.
- An admin can cancel an unused invitation. If the person was added by that invitation and has never paired, this also removes them from the allowlist.

**Link format**
- iOS and Android only open an app from web domains fixed when the app is built. Links therefore need one Fugaro-owned domain, not one per project.
- The page at that domain is static. The project ID and token go in the URL fragment (after `#`), so they never reach that server.

**Phone side**
1. The link opens the app on "Join <project>", showing the role and the invited email.
2. The person signs in, or picks an account already signed in.
3. They tap to accept. Only this tap uses up the link. Opening it must not, because mail scanners open links automatically.
4. The phone is paired. There is no code to scan.

If the app isn't installed, the page points to the app store and asks the person to open the link again afterwards.

## Self-service codes

- `fugaro pair`, run by any member, shows a QR code for that member's own account only. A member can't issue a code for anyone else.
- The endpoint identifies the caller from their Fugaro sign-in and checks the allowlist before issuing.
- The code lasts 10 minutes, as today.
- Admins keep their current ability to issue a code for someone else.

## Strict mode

Strict mode means an admin approves every phone:

- Self-service codes are off. `fugaro pair` tells the member to ask an admin.
- An invitation link works, because an admin issued it and it pairs one phone.
- Each further phone needs a new code or link from an admin.

## Messages

Say what happened and what to do, in one or two short sentences. Keep the existing wording for codes, except that "wrong account" now covers links too.

| Case | Message |
|---|---|
| Wrong account | This invitation or code is for an account you're not signed in to. Add that account, then try again. |
| Link expired | This invitation has expired. Ask your admin for a new one. |
| Link already used | This invitation has already been used. If that wasn't you, tell your admin. |
| Link cancelled or replaced | This invitation no longer works. Ask your admin for a new one. |
| Email not confirmed | Confirm your email address first, then open the invitation again. |
| Member not on the project (CLI) | You're not on this project. Ask an admin to invite you. |
| Strict mode (CLI) | This project needs an admin to approve each phone. Ask your admin for a code. |

## Done when

- A new person far from the admin goes from invitation to paired phone without a QR code.
- A viewer with no admin rights pairs their own phone with `fugaro pair`, and the phone gets the viewer role.
- That viewer can't get a code for another email, even by calling the endpoint directly.
- A link opened by a different account is refused and still works for the right one.
- Fetching a link without accepting it doesn't use it up.
- Two phones redeeming the same link or code at once: exactly one succeeds.
- A role changed after a link was sent is the role the phone gets.
- Someone removed from the allowlist can't use a link or code issued earlier.
- In strict mode, a member's `fugaro pair` is refused and an admin's code works.
- Expiry is tested on both sides of 7 days and 10 minutes.

## Verify first

- How the CLI identifies a member today, and whether that sign-in can authenticate them to the new endpoint.
- Which existing service should host the endpoint. Prefer extending one over adding another.
- Whether the current code format already binds to an email and can be reused for links.

If any of these forces a design change, stop and report it.

## Questions for Dimi

1. **Who sends the invitation email?** Proposed: the CLI prints the link and the admin sends it from their own email. This needs no mail service in each project. Automatic sending can come later.
2. **Which domain carries the links?** It must be chosen before the first app store build.
3. **Is strict mode as described above right?** The alternative is to let members issue their own codes there too, which is easier but means no admin approves the phone.

## Not in this change

Inviting several people at once, self-service requests to join, and any change to sign-in methods.
