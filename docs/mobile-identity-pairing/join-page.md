# The invitation page and the account page, `join.fugaro.dev`

**Status: built, not deployed.** Every step below is the owner's. The page is [`join/`](../../join/): one HTML file with no script, on its own Firebase Hosting site in `fugaro-prod`, apart from the website's. The same site serves [the page that deletes an account](#the-account-page).

A browser never sends the part of a link after the `#`, so Hosting's request logs cannot hold an invitation. With no script, nothing on the page can read it either. The page's button only opens the app: the invitation reaches the app when the person opens the link again.

## Once

1. Create the site:

   ```sh
   firebase hosting:sites:create fugaro-join --project fugaro-prod
   ```

   If the name is taken, choose another and change `site` in `join/firebase.json`.
2. In the Firebase console, open `fugaro-prod`, Hosting, the site `fugaro-join`, **Add custom domain**, and enter `join.fugaro.dev`. Do not choose a redirect.
3. Where `fugaro.dev`'s DNS is kept, add the records the console shows. For a subdomain that is normally one:

   | Type | Name | Value |
   | --- | --- | --- |
   | `CNAME` | `join` | `fugaro-join.web.app` |

   If the zone has `CAA` records, they must allow the authorities the console names. Wait until the console says **Connected**.

## The five values

None is a secret, and none is committed. The build refuses a missing or malformed one.

| Variable | Where it is |
| --- | --- |
| `FUGARO_APPLE_TEAM_ID` | developer.apple.com, Membership details, Team ID |
| `FUGARO_IOS_BUNDLE_ID` | the value the app's builds use ([`mobile/README.md`](../../mobile/README.md)) |
| `FUGARO_ANDROID_PACKAGE` | the same |
| `FUGARO_ANDROID_CERT_SHA256` | the SHA-256 fingerprint of each key the app is signed with, comma-separated and with no spaces: Play Console's app signing key, and for builds installed outside Play the one `eas credentials --platform android` shows |
| `EXPO_PUBLIC_FUGARO_IDENTITY_API_KEY` | the key the app's builds use: `terraform -chdir=ee/identitysvc/terraform output -raw web_api_key` ([key-ceremony.md](key-ceremony.md), step 7) |

## Deploy

From the repository root, with `firebase login` done and the five values exported in the shell:

```sh
firebase deploy --only hosting --config join/firebase.json --project fugaro-prod
```

It runs the page's tests and the build first, and stops if either fails. Run it again whenever the page or a value changes. Phones may keep an old link file for days, so deploy before the first app build that names this host is installed.

## Check

```sh
curl -sSi https://join.fugaro.dev/
curl -sSi https://join.fugaro.dev/.well-known/apple-app-site-association
curl -sSi https://join.fugaro.dev/.well-known/assetlinks.json
curl -sSi https://join.fugaro.dev/delete-account/
```

- Each answers `200` with no redirect, and carries the `Content-Security-Policy` in `join/firebase.json`.
- The two `.well-known` files are `application/json` and hold the real identifiers.
- With the app installed, opening `https://join.fugaro.dev/#test` from a message opens the app. The app does not read the invitation until task S6.

## The account page

`https://join.fugaro.dev/delete-account/` signs a person in with their email address and password, asks once, then deletes their saved project list and their account ([R17](pairing-rules.md#rules)). It keeps the session in memory only. Its own `Content-Security-Policy` lets its script reach two addresses: Google's sign-in API, and the identity service's `/paired-list`. The invitation page keeps its policy, which allows no script. The app opens only `/` on this host, so the page opens in a browser on a phone too.

**Before the first deploy of it**, in this order:

1. Build and push the identity service's image and apply its Terraform with the new `image` ([key-ceremony.md](key-ceremony.md)). Expect `0 to add, 1 to change, 0 to destroy`. The service as it is refuses the page, and keeps an empty sealed node where a list was.
2. In the Google Cloud console, project `fugaro-identity`, **Identity Platform → Settings → User actions**, check that **Enable delete** is on. Terraform leaves it at Google's default, which is on.
3. Under **APIs & Services → Credentials**, the key must allow the Identity Toolkit API. A restriction to apps or websites would refuse the page.
4. Export the five values and deploy, as above.

**Check it**, with an account made for this in the app:

- `curl -sSi` on the page shows one `Content-Security-Policy`, the one with `script-src 'self'`. Google does not document which of two matching header rules wins. If the page shows the invitation page's policy instead, it does nothing: move its rule first in `join/firebase.json`.
- A wrong password, and an address with no account, get the same sentence.
- Delete the account. In the Firebase console it is gone from **Authentication**, and `paired/<its uid>` is gone from the Realtime Database.

**Known limit.** Another phone of the same account can save its list again for up to an hour, until its ID token ends. The list is sealed, and nobody can read it afterwards.

## Still to do

- **Accounts from Google, Microsoft or Apple** (task S5) need their own sign-in on the account page, at `signIn` in `join/site/delete-account/page.js`, and in the app, at `deletable` in `mobile/src/accounts-screen/controller.js`. Apple also requires its token to be revoked.

- **Store links.** The page says the app is in neither store. When it is, replace that sentence in `join/site/index.html` with the two links. They must carry nothing from the invitation.
- **The app's builds.** The next iOS build needs the Associated Domains capability on the app's identifier. EAS adds it when it manages the credentials; otherwise turn it on at developer.apple.com and make a new provisioning profile.
