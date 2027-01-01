# Invitation links and self-service codes: the rules

**Owner: Dimi Paun. Settled 2026-12-28; account deletion added 2026-12-29.** This settles [pairing-addendum.md](pairing-addendum.md), the owner's text, against the code. Where the two disagree, this page wins. On who can pair a phone, both win over [spec.md](spec.md) and [reconciliation.md](reconciliation.md).

## What the owner decided

| Question | Answer |
| --- | --- |
| Who sends the invitation? | The admin, by email or chat. Fugaro runs no mail service. |
| Where do links live? | `join.fugaro.dev`: a separate static page with no analytics. |
| What does strict mode mean? | An admin approves every phone. Self-service codes are off. |
| Which service gives a member a code? | The public mobile service, against the live roster. The private service admits only launchers and operators, through Terraform. |
| Does `fugaro invite` go through a server? | No. It writes with the admin's own database rights, as `fugaro user grant` does, so no public route can add a person or a role. This departs from the addendum. |
| When do they ship? | Both together, in the first mobile release. |
| How does a person delete their account? | Themselves, in the app or on a page that needs no app (R17). Both stores require it. |

## Rules

- **R1. Two slots per address.** One holds what an admin issued, a link or a code; the other holds the member's own code. Issuing replaces what is in the same slot and never touches the other, so nobody can void an admin's link by asking for a code. The slot is what says who issued it.
- **R2. Lifetimes.** A link lasts 7 days and a code 10 minutes. The node carries the expiry, and the service reads it there.
- **R3. Only a hash is stored.** The node holds the SHA-256 of the nonce, never the nonce. No log line, error or audit line carries the nonce.
- **R4. A refusal never uses an invitation up.** Checks run in this order: the assertion, that its address is verified, that it is the invited address, used, expired, strict mode, the project's policy. Only then is the invitation marked used, just before the service's first write.
- **R5. Exactly one phone wins.** The mark is a compare-and-set on that one node, and carries a random id for the attempt. The loser gets `invite_used`. If anything fails after the mark, the service restores the invitation only by compare-and-set against its own mark. A node that was replaced, cancelled, removed or marked by another attempt is left alone. A lost compare-and-set re-reads and judges again.
- **R6. A used or expired invitation stays on record** until the next one replaces it or the person is removed, so the phone can say which happened. Cancelled, replaced and never issued are one answer, `invite_void`.
- **R7. Only the invited account learns anything.** For an invitation on record, any other account gets `invite_wrong_account`, whatever its state. An unverified address is refused before it is compared.
- **R8. The role is the roster's when the phone pairs.** The link and the code carry none. The accept screen reads it from `/mobile/v1/invite`, which makes every check a pairing makes and marks nothing. The lookup and the pairing each need an assertion of their own.
- **R9. Removing a person ends everything.** Removal deletes the grant, then both slots, then the computers signed in with `fugaro login`, then the devices. A pairing reads the roster again after it writes the device, and undoes it if the person is gone, so a removal in the middle of one leaves no phone behind, and no record of the person either. A role that changed meanwhile is the one the phone gets.
- **R10. A self-service code is for the caller's own address.** The request names nobody. The address comes from the caller's verified Google sign-in, which must be on the roster at that moment. Someone whose address is not a Google account uses a link.
- **R11. Strict mode is checked** when a self-service code is issued, when it is presented, and again once the phone is written. An admin's link or code works in strict mode.
- **R12. An unconfirmed email uses nothing up.** The identity service signs nothing for an unconfirmed password account. The project refuses every other unverified address.
- **R13. Cancelling undoes only what inviting did.** The admin's slot records that the invitation added the person, and a replacement keeps that record. Cancelling removes the person only if it is set and no phone or computer of theirs has ever joined; a sign-in on their member record or an admin's disconnect counts as one. A link one of them used still admits the other, so it stays listed and can be cancelled.
- **R14. An address is one person whatever its case.** `Alice@corp.com` on the roster and `alice@corp.com` in an assertion match. An owner the installation lists and a grant spells another way is one person, under the grant's spelling.
- **R15. A lost refresh answer costs nothing (the owner's ruling, 2026-12-28).** The refresh token just replaced still works until its successor has been used once, with no time limit of its own. It needs the phone's signature, which covers the token alone: a recorded refresh request can be sent again until then, without the key. Using it again issues a new successor and voids the unused one. Used means one refresh with the successor that the service stored; a sign-out ends the family anyway. Any older token, a voided one included, ends the family. The change is a compare-and-set, so two instances never leave two live tokens. The 30-day idle limit still applies.
- **R16. An admin's disconnect needs a new code (the owner's ruling, 2026-12-28).** After `fugaro pair revoke`, the person cannot restore the project on any phone until one of their phones pairs, with an admin's invitation or their own code. Their other paired phones keep working, their computers are signed out until a new link, and an admin's link sent before the disconnect stops working. The refusal is `restore_needs_code`. Signing out, or removing the project from one's own phone, does not close restore. The CLI writes the mark together with the device's deletion. A pairing clears only the mark it saw before it started, so a disconnect made meanwhile stands.
- **R17. A person deletes their own account.** The order is fixed: each project ends this phone's access, then the saved project list goes, then the account, then the phone's copy. The list goes before the account because only the account's token can delete it. A project that does not confirm is named and stops nothing. Nothing says "deleted" until it is, and a second try goes on from what is left. Projects and their data are never deleted: a project keeps what it recorded about the person until its admin removes them (R9), so an account made again under the same address is refused until an admin removes and invites them again. While an account is deleted, no pairing or restore starts on that phone. The page can end no phone's access.
- **R18. One switch turns phone access on and off (the owner's ruling, 2026-12-29; amended 2026-12-31).** It governs phones only. `fugaro settings set mobile.enabled true` or `false`, off by default, is one value in the project's database (`EnabledPath`). The mobile service reads it on every call.
  - **Off** refuses pairings, codes, invitation lookups, restores and refreshes with `mobile_disabled`. The database rules refuse every phone while it is not `true`, a changed app too. It deletes nothing: the app stops within about an hour at most, and the same session works once it is on again, within the 30-day idle limit. Revoke-self and an admin's disconnect still work.
  - **Unreadable** refuses new phones and answers a refresh with a fault, not a refusal: no paired phone is ended.
  - **The public service runs either way.** `fugaro update` runs it on every installation, for `fugaro login`; the switch neither starts nor removes it. Where an organisation's policy refuses a public service, the update says so and goes on, and people keep their own cloud access.
  - **An update never turns phones on.** Where nobody chose, it writes the switch once: off where an older policy or tfvars said off, else on where an older release's public service already runs, else off, before it starts the service. Then it deletes the older records.
  - Turning it on is the owner's own step; an agent's session may turn it off.

## The link

`https://join.fugaro.dev/#<document>`, where the document is `InviteLink` in [contract.md](contract.md) as base64url JSON. A browser never sends the part after the `#`, so the page's server sees no invitation. The page loads no third-party script. It opens the app, or points to the store and asks the person to open the link again.

The document is unauthenticated text, and a forged link can name any service. So the app sends nothing when a link opens: it shows the invited address and the service's host, and looks the invitation up only after a tap. An assertion made for one endpoint is refused by every other, so a forged link cannot spend a real project's invitation.

## Why a Google token is safe on a public route

A computer proves who the member is with the Google ID token `gcloud` gives it, and that token is not scoped to this service. Someone who stole one could ask for a code, but could not use it: the phone must also be signed in as that address. The route grants no role and writes only that address's self-service slot (R1), so the most a thief can do is void a 10-minute code. It accepts the two audiences `gcloud` mints for people (its own login and application default credentials) and refuses service accounts. It is the only mobile route that takes a bearer token.

## Tasks

Each is one pull request with one independent review. **R** marks a security review.

| Task | What | After |
| --- | --- | --- |
| S0 **R** | These rules, and the shapes, codes and lifetimes in the contract | |
| S0a **R** | Redeeming: R1 to R9, R11 and R12 in the pair route, the invitation's new shape and store in the contract, and the `/mobile/v1/invite` route | S0 |
| S0b **R** | `fugaro invite`: add the person, print the link, replace, cancel; R1, R9, R13 and R14 | S0a |
| S0c **R** | Self-service codes: the `/mobile/v1/self-code` route and `fugaro pair`; R10, R11 and R14 | S0a |
| S0d **R** | `join.fugaro.dev`: the page and the iPhone and Android link files. The owner adds the DNS record | S0 |
| S1 **R** | The app's identity service client | |
| S2 **R** | Email and password sign-in | S1 |
| S3 | Register the iPhone and Android apps with the identity project. The owner applies it | |
| S4 | Accounts screen | |
| S5 **R** | Google, Microsoft and Apple sign-in sheets, with separate messages for a cancel, a duplicate account and a different person | Check 733 |
| S6 **R** | Pairing screens: open a link and accept, or scan a code | S0a, S2 or S5 |
| S7 | Projects list and relaunch | S6 |
| S8 **R** | Restore on a new phone | S7 |
| S9 | First-screen text, permission text, store privacy answers and website claims | S8 |
| S10 **R** | Account deletion in the app and on `join.fugaro.dev/delete-account/`; R17. S5 adds each provider's own way in | S9 |

Until S0a, the pair route answers `nonce_expired` for an invitation. After it, that code is only for a restore's challenge.
