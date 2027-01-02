# The pages of `join.fugaro.dev`

**Status: live since 2026-12-29.** Every step below is the owner's. The page is [`join/`](../../join/): one HTML file with no script, on its own Firebase Hosting site in `fugaro-identity`, the project that holds the accounts: Google signs nobody in on a Firebase site of another project (`INVALID_CONTINUE_URI`). The same site serves [the page that deletes an account](#the-account-page) and [the page that signs a computer in](#the-computer-page), live since 2027-01-01.

A browser never sends the part of a link after the `#`, so Hosting's request logs cannot hold an invitation. With no script, nothing on the page can read it either. The page's button only opens the app: the invitation reaches the app when the person opens the link again.

## Once

1. Create the site:

   ```sh
   firebase hosting:sites:create fugaro-identity-join --project fugaro-identity
   ```

   If the name is taken, choose another and change `site` in `join/firebase.json`.
2. In the Firebase console, open `fugaro-identity`, Hosting, the site `fugaro-identity-join`, **Add custom domain**, and enter `join.fugaro.dev`. Do not choose a redirect.
3. Where `fugaro.dev`'s DNS is kept, add the records the console shows. For a subdomain that is normally one:

   | Type | Name | Value |
   | --- | --- | --- |
   | `CNAME` | `join` | `fugaro-identity-join.web.app` |

   If the zone has `CAA` records, they must allow the authorities the console names. Wait until the console says **Connected**.

**Moving it from `fugaro-prod`**, where it was until this change: do step 1 and [deploy](#deploy) first, and check that `https://fugaro-identity-join.web.app/` answers `200`. Then remove `join.fugaro.dev` from the site `fugaro-join`, do step 2, and in step 3 change the `join` record instead of adding one. The host may not answer until its new certificate is issued, which Firebase says can take up to 24 hours. Delete the site `fugaro-join` once [the checks](#check) pass.

## The two values

None is a secret, and none is committed. The build refuses a missing or malformed one.

| Variable | Where it is |
| --- | --- |
| `FUGARO_APPLE_TEAM_ID` | developer.apple.com, Membership details, Team ID |
| `FUGARO_ANDROID_CERT_SHA256` | the SHA-256 fingerprint of each key the app is signed with, comma-separated and with no spaces: Play Console's app signing key, and for builds installed outside Play the one `eas credentials --platform android` shows |

The identity project's API key is committed, in `mobile/src/identity/config.js`. `EXPO_PUBLIC_FUGARO_IDENTITY_API_KEY` overrides it.

## Deploy

From the repository root, with `firebase login` done and the two values exported in the shell:

```sh
firebase deploy --only hosting --config join/firebase.json --project fugaro-identity
```

It runs the page's tests and the build first, and stops if either fails. Run it again whenever the page or a value changes. Phones may keep an old link file for days, so deploy before the first app build that names this host is installed.

## Check

```sh
curl -sSi https://join.fugaro.dev/
curl -sSi https://join.fugaro.dev/.well-known/apple-app-site-association
curl -sSi https://join.fugaro.dev/.well-known/assetlinks.json
curl -sSi https://join.fugaro.dev/delete-account/
curl -sSi https://join.fugaro.dev/computer/
```

- Each answers `200` with no redirect, and carries the `Content-Security-Policy` in `join/firebase.json`.
- Google accepts the host: this prints an `authUri`, not `INVALID_CONTINUE_URI`. The key is the public one in `mobile/src/identity/config.js`.

  ```sh
  key=$(curl -sS https://join.fugaro.dev/computer/main.js | sed -n 's/.*apiKey: "\([^"]*\)".*/\1/p')
  curl -sS "https://identitytoolkit.googleapis.com/v1/accounts:createAuthUri?key=$key" \
    -H 'Content-Type: application/json' \
    -d '{"providerId":"google.com","continueUri":"https://join.fugaro.dev/computer/","authFlowType":"CODE_FLOW"}'
  ```
- The two `.well-known` files are `application/json` and hold the real identifiers.
- With the app installed, opening `https://join.fugaro.dev/#test` from a message opens the app. The app does not read the invitation until task S6.

## The account page

`https://join.fugaro.dev/delete-account/` signs a person in with Google, or with their email address and password, asks once, then deletes their saved project list and their account ([R17](pairing-rules.md#rules)). It keeps the session in memory only. Its own `Content-Security-Policy` lets its script reach two addresses: Google's sign-in API, and the identity service's `/paired-list`. The invitation page keeps its policy, which allows no script. The app opens only `/` on this host, so the page opens in a browser on a phone too.

**Sign in with Google** is for an account made by `fugaro login`, which has no password. It goes to Google and back as [the computer page](#the-computer-page) does, and keeps only the session id in `sessionStorage`, until the page next opens in that tab. Coming back deletes nothing: the person still presses **Delete account**. The page asks Firebase to make no account (`autoCreate: false`, described only in Google's reference of the method's older version). If one is made all the same, the page deletes it at once and says there was none. An address whose account has a password is told to use it. For an address Google itself runs, such as `@gmail.com`, signing in with Google can replace a password that was never confirmed, even if the person then cancels.

**Before the next deploy**, which adds **Sign in with Google**:

1. In the Google Cloud console, project `fugaro-identity`, **Google Auth Platform → Clients**, open the **Web** client whose id is `google_client_id` in `identity.tfvars`. Under **Authorized redirect URIs**, add exactly `https://join.fugaro.dev/delete-account/`, with the last slash. Keep the others. Google says a change can take from five minutes to a few hours.
2. Check that steps 2 to 5 of [the computer page](#the-computer-page) are done: both pages need them.
3. Export the two values and [deploy](#deploy). Do it before the website is next promoted: its privacy page names this button.

**Before the first deploy of it**, in this order:

1. Build and push the identity service's image and apply its Terraform with the new `image` ([key-ceremony.md](key-ceremony.md)). Expect `0 to add, 1 to change, 0 to destroy`. The service as it is refuses the page, and keeps an empty sealed node where a list was.
2. In the Google Cloud console, project `fugaro-identity`, **Identity Platform → Settings → User actions**, check that **Enable delete** is on. Terraform leaves it at Google's default, which is on.
3. Under **APIs & Services → Credentials**, the key must allow the Identity Toolkit API. A restriction to apps or websites would refuse the page.
4. Export the two values and deploy, as above.

**Check it**, with an account made for this in the app:

- `curl -sSi` on the page shows one `Content-Security-Policy`, the one with `script-src 'self'`. Checked live on 2026-12-29: the later of two matching header rules wins, which Google does not document. If the page ever shows the invitation page's policy instead, it does nothing: move its rule first in `join/firebase.json`.
- A wrong password, and an address with no account, get the same sentence.
- **Sign in with Google**, with an account made by `fugaro login`, comes back to the question naming it. If Google shows `redirect_uri_mismatch`, the redirect URI is wrong.
- **Sign in with Google**, with an address that has no account, says so, and the Firebase console shows no new account.
- **Sign in with Google**, with a throwaway `@gmail.com` account made in the app with a confirmed password, then **Cancel** on the page: the account is still in the Firebase console.
- **Cancel** at Google, and Back from Google, each give one sentence and **Back to sign-in**, without the form.
- Delete the account. In the Firebase console it is gone from **Authentication**, and `paired/<its uid>` is gone from the Realtime Database.

**Known limit.** Another phone of the same account can save its list again for up to an hour, until its ID token ends. The list is sealed, and nobody can read it afterwards.

## The computer page

`fugaro login` opens `https://join.fugaro.dev/computer/#…`. The page names the project's service and sends nothing until the person presses **Sign in with Google**. It then goes to Google, trades Google's answer for a session of `fugaro-identity`, asks the identity service for an assertion, and hands that to the CLI at `http://127.0.0.1:<port>/done`. It builds that address itself, and takes only the port from the link.

Between the two halves it keeps the link's values and a session id in `sessionStorage`, and clears them when Google answers or the page opens again in that tab. Google's answer is a single-use code. Firebase trades it for anyone who has the public API key and that session id, so what protects it is the session id, which stays in the tab, and the single use; the page takes it out of the address bar first. Hosting's request logs may hold that code. No token is ever in an address, except the assertion on the loopback one.

Its `Content-Security-Policy` lets its script reach Google's sign-in API and the identity service's `/assertion`. `upgrade-insecure-requests` stays: it changes no navigation to another host, so the loopback address still opens.

When a sign-in fails after the click, the CLI gets `error` in place of `assertion`: `cancelled`, `refused`, `unavailable` or `other_sign_in`. A `refused` may come with `reason`, Google's code for it.

`other_sign_in` means the address already has an account with another sign-in, such as the phone app's password. Accounts are never linked. The person has two ways on:

- An admin invites another Google address of theirs.
- They delete the old account on [the account page](#the-account-page), which needs its password. Its saved project list is lost. Phones already paired keep working, but pairing one again under that address needs an admin to remove and invite the person again ([R17](pairing-rules.md#rules)).

Only a person who has just signed in to Google as that address is told.

**Before the first deploy of it**, in this order, in project `fugaro-identity`:

1. In the Google Cloud console, **Google Auth Platform → Clients**, open the **Web** client whose id is `google_client_id` in `identity.tfvars`. Under **Authorized redirect URIs**, add exactly `https://join.fugaro.dev/computer/`, with the last slash. Keep the `firebaseapp.com` one. Google says a change can take from five minutes to a few hours.
2. Under **Google Auth Platform → Branding**, check that `fugaro.dev` is among the **Authorized domains**. Under **Audience**, check that the user type is **External** and the status **In production**: in **Testing**, only listed test users can sign in.
3. In the Firebase console, **Authentication → Settings → Authorized domains**, add `join.fugaro.dev`. Google's reference for `createAuthUri` says only that `continueUri` must be a valid URL with no fragment and no `state`; it does not say whether this list is checked, so add it.
4. In **Authentication → Sign-in method**, check that **Google** is enabled.
5. Under **APIs & Services → Credentials**, the web API key must allow the Identity Toolkit API and carry no website restriction: the page sends no referrer, so one would refuse it.
6. Build and push the identity service's image and apply its Terraform with the new `image` ([key-ceremony.md](key-ceremony.md)). Expect `0 to add, 1 to change, 0 to destroy`. If the plan also changes `authorized_domains`, stop: it would undo step 3. The service as it is refuses the page.
7. Export the two values and [deploy](#deploy).

**Check it:**

- `https://join.fugaro.dev/computer/` with nothing after it says to run `fugaro login` again, and shows no button.
- `curl -sSi` on it shows one `Content-Security-Policy`, the one that names `/assertion`.
- `fugaro login`, once a release has it, ends in the terminal with `Signed in to …`. If Google shows `redirect_uri_mismatch`, step 1 is wrong. If the page answers `refused` before Google opens, look at steps 3 to 5.

## Still to do

- **Accounts from Microsoft or Apple** (task S5) need their own sign-in on the account page, at `signIn` in `join/site/delete-account/page.js`. Those and Google's need one in the app, at `deletable` in `mobile/src/accounts-screen/controller.js`. Apple also requires its token to be revoked. The sign-in sheets need separate messages for a cancel, a duplicate account and a different person.

- **Store links.** The page says the app is in neither store. When it is, replace that sentence in `join/site/index.html` with the two links. They must carry nothing from the invitation.
- **The app's builds.** The next iOS build needs the Associated Domains capability on the app's identifier. EAS adds it when it manages the credentials; otherwise turn it on at developer.apple.com and make a new provisioning profile.
