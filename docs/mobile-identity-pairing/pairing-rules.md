# Invitation links and self-service codes: the rules

**Owner: Dimi Paun. Settled 2026-12-28.** This settles [pairing-addendum.md](pairing-addendum.md), the owner's text, against the code. Where the two disagree, this page wins. On who can pair a phone, both win over [spec.md](spec.md) and [reconciliation.md](reconciliation.md).

## What the owner decided

| Question | Answer |
| --- | --- |
| Who sends the invitation? | The admin, by email or chat. Fugaro runs no mail service. |
| Where do links live? | `join.fugaro.dev`: a separate static page with no analytics. |
| What does strict mode mean? | An admin approves every phone. Self-service codes are off. |
| Which service gives a member a code? | The public mobile service, against the live roster. The private service admits only launchers and operators, through Terraform. |
| Does `fugaro invite` go through a server? | No. It writes with the admin's own database rights, as `fugaro user grant` does, so no public route can add a person or a role. This departs from the addendum. |
| When do they ship? | Both together, in the first mobile release. |

## Rules

- **R1. One invitation per address.** A link, an admin's code and a self-service code share one node, so issuing any of them replaces the last.
- **R2. Lifetimes.** A link lasts 7 days and a code 10 minutes. The node carries the expiry, and the service reads it there.
- **R3. Only a hash is stored.** The node holds the SHA-256 of the nonce, never the nonce. No log line, error or audit line carries the nonce.
- **R4. A refusal never uses an invitation up.** The service checks the assertion, the address, the expiry, strict mode and the project's policy first. It marks the invitation used last, just before its first write.
- **R5. Exactly one phone wins.** That mark is a compare-and-set. The loser gets `invite_used`. If the service itself fails after the mark, it puts the invitation back, unless a newer one has replaced it.
- **R6. A used or expired invitation stays on record** until the next one replaces it or the person is removed, so the phone can say which happened. Cancelled, replaced and never issued are one answer, `invite_void`.
- **R7. Only the invited account learns anything.** Any other account gets `invite_wrong_account`, whatever state the invitation is in.
- **R8. The role is the roster's when the phone pairs.** The link and the code carry none. The accept screen reads it from `/mobile/v1/invite`, which uses nothing up.
- **R9. Removing a person deletes their invitation.** Pairing reads the roster again anyway, so one left behind admits nobody.
- **R10. A self-service code is for the caller's own address.** The request names nobody. The address comes from the caller's verified Google sign-in, which must be on the roster at that moment. Someone whose address is not a Google account uses a link.
- **R11. Strict mode is checked twice:** when a self-service code is issued and when it is presented. The node therefore records whether an admin or the member issued it. An admin's link or code works in strict mode.
- **R12. An unconfirmed email never reaches a project.** The identity service signs nothing for one, so the invitation is untouched.

## The link

`https://join.fugaro.dev/#<document>`, where the document is `InviteLink` in [contract.md](contract.md) as base64url JSON. A browser never sends the part after the `#`, so the page's server sees no invitation. The page loads no third-party script. It opens the app, or points to the store and asks the person to open the link again.

The document is unauthenticated text. The app shows its project and address as "this invitation is for", and shows a role only after the project's own service has answered. The service refuses an assertion made for another endpoint, so a forged link cannot spend another project's invitation.

## Why a Google token is safe on a public route

A computer proves who the member is with the Google ID token `gcloud` gives it, and that token is not scoped to this service. Someone who stole one could ask for a code, but could not use it: the phone must also be signed in as that address. The route grants no role and writes nothing but that address's own invitation. It is the only mobile route that takes a bearer token.

## Tasks

Each is one pull request with one independent review. **R** marks a security review.

| Task | What | After |
| --- | --- | --- |
| S0 **R** | These rules, and the shapes, codes and lifetimes in the contract | |
| S0a **R** | Redeeming: R2 to R8, R11 and R12 in the pair route, and the `/mobile/v1/invite` route | S0 |
| S0b **R** | `fugaro invite`: add the person, print the link, replace, cancel; R1 and R9 | S0a |
| S0c **R** | Self-service codes: the `/mobile/v1/self-code` route and `fugaro pair` | S0a |
| S0d **R** | `join.fugaro.dev`: the page and the iPhone and Android link files. The owner adds the DNS record | S0 |
| S1 **R** | The app's identity service client | |
| S2 **R** | Email and password sign-in | S1 |
| S3 | Register the iPhone and Android apps with the identity project. The owner applies it | |
| S4 | Accounts screen | |
| S5 **R** | Google, Microsoft and Apple sign-in sheets | Check 733 |
| S6 **R** | Pairing screens: open a link and accept, or scan a code | S0a, S2 or S5 |
| S7 | Projects list and relaunch | S6 |
| S8 **R** | Restore on a new phone | S7 |
| S9 | First-screen text, permission text, store privacy answers and website claims | S8 |

Until S0a, the pair route answers `nonce_expired` for an invitation. After it, that code is only for a restore's challenge.
