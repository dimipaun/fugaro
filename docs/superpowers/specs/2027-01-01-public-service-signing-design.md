# The credentials service signs for the public service

Issue #7696. Date: 2027-01-01. Size: small, one pull request. Status: for the owner's approval.

## Why

`fugaro-mobile` is the installation's public service: anyone can call it. It may sign Firebase tokens, and that right covers any identity. Whoever breaks into it can sign as a run and so use up the daily cap, release live runs' reservations and mark live runs ended. After this change it cannot.

## Goals

- `fugaro-mobile` holds no right to sign.
- No route it can call answers a token with a run's, a message consumer's or a pairing's claims.
- `fugaro update` does the whole move. Paired phones and signed-in computers notice nothing.

## Not goals

- A break-in can still read the whole database and act as any operator, launching runs included. It can still write phones' and computers' own records.
- `fugaro-identity`, the database rules, the phone app and `fugaro login` do not change.

## Approaches

1. **The credentials service signs (picked by the owner).** One route and one grant. Sign-ins and refreshes need that service up.
2. **A third service that only signs.** Independent of the credentials service, but a new service, account and update steps.
3. **Accept the risk.** Documentation only; the forging stays possible.

Rules alone cannot close it: they do not see who signed a token, and a per-run secret in the database is readable through the operator account.

Approach 1 lets the public service's account call the credentials service, which D2782 avoided. That fence is already gone: since #7732 `fugaro-mobile` can borrow the shared operator account, which may call it.

## Design

**The route.** `POST /v1/identity/session` on the credentials service, beside the two that already mint phone tokens (`internal/credsvc/identity_pair.go`).

- It admits one caller: the `fugaro-mobile` account, by its Google ID token with this service's URL as the audience. The address is built from the project, not configured.
- The body is `{"kind": "device", "uid": "m~…", "role": "operator"}` or `{"kind": "service"}`.
- `device` goes through `token.MintDeviceForUID`, which already refuses any other form of uid. `service` signs the fixed `s~mobile` identity; the service fills in the project.
- No field carries a claim, and an unknown field is refused. The update always moves the credentials service first, so the reader is never the older side.
- It signs with the runs' signer, which this service already holds. Each token is one log line with its kind and uid.

**The public service.** Its device minter and its database login call the route instead of IAM. Nothing else in it changes. It has no fallback to signing itself: a revision that cannot use the route does not start, and the earlier one keeps serving.

**Terraform.** `fugaro-mobile` gets `run.invoker` on the credentials service. The device signer account and the grant on it go away.

**The update,** in this order:

1. The credentials service moves to the new image, as today. If it did not, the public service is left alone, as today.
2. The invoker grant is added.
3. The new public revision starts. Its first login to the database goes through the route, and it leaves its mark.
4. Once every serving revision runs this image and has left its mark, the old grant and the device signer are deleted. This is the check that already guards the removal of the database role.

If step 3 or 4 fails, the old grant stays, one line says why, and a later update finishes. Runs in flight are not touched: their signer and their tokens stay the same.

The deployment node keeps its `signer_account` key while an earlier revision may still start from it.

**When the credentials service is down,** a phone or a computer cannot sign in or renew until it is back. It is told to try again, and its refresh token is not spent.

## Tests

- The route refuses every other caller: a person, a run's job account, the shared operator account, a signed-in computer.
- It refuses a run, consumer or pairing uid, and any extra field.
- A failed signing during a refresh leaves the refresh token usable.
- Terraform: `fugaro-mobile` has no `signJwt` grant in either root.
- Update: an installation at the previous version converges; the old grant stays when the new revision did not start.
- The rules emulator's forged-token test keeps its cases, now for the credentials service's signer.

## Documents

`SECURITY.md` (the signer paragraph and the list of what a break-in can do) and the website's security page lose "forge a run's records" and say the signer moved. The owner reads that wording before it lands. The release's operator note is "run `fugaro update`".

## Left to the builder

- Whether today's refresh already leaves the token usable after a failed signing, or needs a reordering.
- How Terraform's guard admits deleting the grant and the account, and nothing else.
- Names inside the code.
