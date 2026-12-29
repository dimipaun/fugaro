# The invitation page, `join.fugaro.dev`

**Status: built, not deployed.** Every step below is the owner's. The page is [`join/`](../../join/): one HTML file with no script, on its own Firebase Hosting site in `fugaro-prod`, apart from the website's.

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

## The four values

None is a secret, and none is committed. The build refuses a missing or malformed one.

| Variable | Where it is |
| --- | --- |
| `FUGARO_APPLE_TEAM_ID` | developer.apple.com, Membership details, Team ID |
| `FUGARO_IOS_BUNDLE_ID` | the value the app's builds use ([`mobile/README.md`](../../mobile/README.md)) |
| `FUGARO_ANDROID_PACKAGE` | the same |
| `FUGARO_ANDROID_CERT_SHA256` | the SHA-256 fingerprint of each key the app is signed with, comma-separated and with no spaces: Play Console's app signing key, and for builds installed outside Play the one `eas credentials --platform android` shows |

## Deploy

From the repository root, with `firebase login` done and the four values exported in the shell:

```sh
firebase deploy --only hosting --config join/firebase.json --project fugaro-prod
```

It runs the page's tests and the build first, and stops if either fails. Run it again whenever the page or a value changes. Phones may keep an old link file for days, so deploy before the first app build that names this host is installed.

## Check

```sh
curl -sSi https://join.fugaro.dev/
curl -sSi https://join.fugaro.dev/.well-known/apple-app-site-association
curl -sSi https://join.fugaro.dev/.well-known/assetlinks.json
```

- Each answers `200` with no redirect, and carries the `Content-Security-Policy` in `join/firebase.json`.
- The last two are `application/json` and hold the real identifiers.
- With the app installed, opening `https://join.fugaro.dev/#test` from a message opens the app. The app does not read the invitation until task S6.

## Still to do

- **Store links.** The page says the app is in neither store. When it is, replace that sentence in `join/site/index.html` with the two links. They must carry nothing from the invitation.
- **The app's builds.** The next iOS build needs the Associated Domains capability on the app's identifier. EAS adds it when it manages the credentials; otherwise turn it on at developer.apple.com and make a new provisioning profile.
