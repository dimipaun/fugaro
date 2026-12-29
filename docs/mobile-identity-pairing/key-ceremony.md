# Key ceremony: Checks 730 and 737

Owner-run, in this order, in your own terminal, from a clean checkout of `main` at its root. **No agent runs
any step of it.** The projects are new and hold nothing else.

Two terminals. **A** is your everyday login. **B** is the separate root identity (O15). Whoever creates the
root key project is its Owner, and an Owner can sign, so B creates it and A never gets a role on it.

## 1. Before the first apply

Register the sign-in clients (the console half of Check 731). Redirect URI for all three:
`https://fugaro-identity.firebaseapp.com/__/auth/handler`. Apple's client secret is a signed token that lasts
six months at most: note its end date.

Create the root identity's Google account, with a hardware key or passkey. Create it **outside your Workspace
organization**: an administrator there could reset its password and sign. Sign in to
`https://console.cloud.google.com` with it once and accept the terms.

## 2. Terminal A: the identity project

```sh
export IDP=fugaro-identity ROOTP=fugaro-root-key REGION=us-east5
export TF_DATA_DIR="$HOME/.fugaro-ceremony/tf-identity"
mkdir -p "$HOME/.fugaro-ceremony" && chmod 700 "$HOME/.fugaro-ceremony"
BILLING=$(gcloud billing projects describe fugaro-prod --format='value(billingAccountName.basename())')

gcloud projects create "$IDP" --name="Fugaro Identity"
gcloud billing projects link "$IDP" --billing-account="$BILLING"
gcloud services enable serviceusage.googleapis.com cloudresourcemanager.googleapis.com storage.googleapis.com artifactregistry.googleapis.com --project="$IDP"
gcloud storage buckets create "gs://$IDP-tfstate" --project="$IDP" --location="$REGION" --uniform-bucket-level-access --public-access-prevention
gcloud storage buckets update "gs://$IDP-tfstate" --versioning
gcloud artifacts repositories create identity --project="$IDP" --location="$REGION" --repository-format=docker
gcloud auth configure-docker "$REGION-docker.pkg.dev" --quiet

IMAGE="$REGION-docker.pkg.dev/$IDP/identity/identitysvc:$(git rev-parse --short=12 HEAD)"
docker build --platform linux/amd64 -f ee/identitysvc/cmd/identitysvc/Dockerfile -t "$IMAGE" . && docker push "$IMAGE"
```

If a project name is taken, change it in the first line and in the two checks' commands.

Export the app's two store identities first, as [mobile/README.md](../../mobile/README.md) has them. Write the
inputs, then fill in the three client ids and the alert address in the file:

```sh
cat > "$HOME/.fugaro-ceremony/identity.tfvars" <<EOF_VARS
project             = "$IDP"
region              = "$REGION"
image               = "$IMAGE"
alert_email         = ""
google_client_id    = ""
microsoft_client_id = ""
apple_client_id     = ""
ios_bundle_id       = "$FUGARO_IOS_BUNDLE_ID"
android_package     = "$FUGARO_ANDROID_PACKAGE"
signing_keys = [
  { kid = "identity-1", version = 1, not_before = "$(date -u +%Y-%m-%dT%H:%M:%SZ)" },
]
EOF_VARS
```

The three secrets are typed, not stored in a file. Terraform keeps them in its state, which is why the state
bucket is private:

```sh
printf 'Google secret: '; read -rs TF_VAR_google_client_secret; echo
printf 'Microsoft secret: '; read -rs TF_VAR_microsoft_client_secret; echo
printf 'Apple secret: '; read -rs TF_VAR_apple_client_secret; echo
export TF_VAR_google_client_secret TF_VAR_microsoft_client_secret TF_VAR_apple_client_secret
export GOOGLE_OAUTH_ACCESS_TOKEN=$(gcloud auth print-access-token)

terraform -chdir=ee/identitysvc/terraform init -backend-config="bucket=$IDP-tfstate"
terraform -chdir=ee/identitysvc/terraform apply -var-file="$HOME/.fugaro-ceremony/identity.tfvars"
```

The access token lasts an hour: export it again before any later `terraform` command, in either terminal. An
apply that fails because an API was only just enabled, or a grant had not taken effect yet, is run again.

**Now run Check 730's command.** One key, `identity-1`, and `private: false`.

## 3. Terminal B: the root key project

In terminal A, let the root identity use the billing account, with its real address:

```sh
export ROOT_ID=the-root-identity@example.com
gcloud billing accounts add-iam-policy-binding "$BILLING" --member="user:$ROOT_ID" --role=roles/billing.user
echo "$BILLING"
```

In terminal B, with `BILLING` and `ROOT_ID` set to the same two values:

```sh
export IDP=fugaro-identity ROOTP=fugaro-root-key REGION=us-east5
export CLOUDSDK_CONFIG="$HOME/.fugaro-ceremony/gcloud-root"
export GOOGLE_APPLICATION_CREDENTIALS="$CLOUDSDK_CONFIG/application_default_credentials.json"
export TF_DATA_DIR="$HOME/.fugaro-ceremony/tf-root"
gcloud auth login "$ROOT_ID"

gcloud projects create "$ROOTP" --name="Fugaro Root Key"
gcloud billing projects link "$ROOTP" --billing-account="$BILLING"
gcloud services enable serviceusage.googleapis.com cloudresourcemanager.googleapis.com storage.googleapis.com --project="$ROOTP"
gcloud storage buckets create "gs://$ROOTP-tfstate" --project="$ROOTP" --location="$REGION" --uniform-bucket-level-access --public-access-prevention
gcloud storage buckets update "gs://$ROOTP-tfstate" --versioning

export GOOGLE_OAUTH_ACCESS_TOKEN=$(gcloud auth print-access-token)
terraform -chdir=ee/identitysvc/rootkey/terraform init -backend-config="bucket=$ROOTP-tfstate"
terraform -chdir=ee/identitysvc/rootkey/terraform apply -var="project=$ROOTP" -var="region=$REGION" -var="owner_member=user:$ROOT_ID"
```

**In terminal A, run Check 737's command.** It must print `PERMISSION_DENIED`, then `refused, as O7 asks`.

## 4. Sign the first set

In terminal A, let the root identity write the signed set, and take the keys to sign:

```sh
gcloud storage buckets add-iam-policy-binding "gs://$IDP-keyset" --member="user:$ROOT_ID" --role=roles/storage.objectUser
curl -fsS "$(terraform -chdir=ee/identitysvc/terraform output -raw plain_jwks_url)" -o "$HOME/.fugaro-ceremony/jwks-1.json"
```

In terminal B:

```sh
gcloud auth application-default login
gcloud auth application-default set-quota-project "$ROOTP"
go run ./ee/identitysvc/cmd/keyset-sign \
  -key-version "$(terraform -chdir=ee/identitysvc/rootkey/terraform output -raw key_version)" \
  -root-kid root-1 -seq 1 \
  -jwks "$HOME/.fugaro-ceremony/jwks-1.json" -out "gs://$IDP-keyset/keyset.json"
```

Keep what it prints: P8 pins the root public key and the `seq`. Read the served set back in terminal A:

```sh
curl -fsS "$(terraform -chdir=ee/identitysvc/terraform output -raw jwks_url)" | jq -Rc 'split(".")[1] | gsub("-";"+") | gsub("_";"/") | @base64d | fromjson | {seq, iat, exp, kids: [.jwks.keys[].kid]}'
```

## 5. Rehearse a rotation

The set carrying the new key is signed **before** the service signs with it: the service refuses to sign with
a key the served set omits.

In terminal A, make version 2 and add its public half to the keys:

```sh
gcloud kms keys versions create --key=fugaro-identity-assertion --keyring=fugaro-identity --location="$REGION" --project="$IDP"
gcloud kms keys versions get-public-key 2 --key=fugaro-identity-assertion --keyring=fugaro-identity --location="$REGION" --project="$IDP" --output-file="$HOME/.fugaro-ceremony/identity-2.pem"
X=$(grep -v -- '-----' "$HOME/.fugaro-ceremony/identity-2.pem" | base64 -d | tail -c 32 | base64 | tr '+/' '-_' | tr -d '=')
jq --arg x "$X" '.keys += [{kty: "OKP", crv: "Ed25519", kid: "identity-2", x: $x}]' "$HOME/.fugaro-ceremony/jwks-1.json" > "$HOME/.fugaro-ceremony/jwks-2.json"
```

In terminal B, run step 4's `keyset-sign` again with `-seq 2` and `jwks-2.json`.

In terminal A, add this line to `signing_keys` in `identity.tfvars`, with the current UTC time, and run step
2's `export GOOGLE_OAUTH_ACCESS_TOKEN` and `apply` again:

```hcl
  { kid = "identity-2", version = 2, not_before = "2027-01-01T00:00:00Z" },
```

**Run Check 730's command again.** It now prints two keys. This is the reading P8 pins.

## 6. Hand over and clean up

P8 needs, all public: the `jwks_url` output, the root public key and `seq` that `keyset-sign`
printed last, `identity.tfvars`'s `signing_keys`, and Check 730's second output.

In terminal B, `gcloud auth application-default revoke --quiet` and `gcloud auth revoke --all`. In terminal A,
remove the billing grant:

```sh
gcloud billing accounts remove-iam-policy-binding "$BILLING" --member="user:$ROOT_ID" --role=roles/billing.user
```

**Rotate at least every 90 days.** A build refuses its pinned key 120 days after that key started, even while
it is published. `identity-2` started on 2026-12-29, so sign and switch to `identity-3` before **2027-03-29**
(step 5). Fetch `jwks-1.json` again first with step 4's `curl`, then use version 3, `identity-3` and `-seq 3`:
the old file lacks `identity-2`, and the service stops signing if the set omits its key. The alert address gets
a daily mail from 14 days before the 90 are up. If the app is not registered yet, do step 7 first.

The root identity's grant on the key-set bucket stays: the next rotation needs it. A signed set lasts 180
days, and the alert address hears 30 days before it ends.

## 7. Register the app

For a project applied before the app was registered. In terminal A, with `FUGARO_IOS_BUNDLE_ID` and
`FUGARO_ANDROID_PACKAGE` exported as [mobile/README.md](../../mobile/README.md) has them. Add the two inputs,
once:

```sh
cat >> "$HOME/.fugaro-ceremony/identity.tfvars" <<EOF_VARS
ios_bundle_id   = "$FUGARO_IOS_BUNDLE_ID"
android_package = "$FUGARO_ANDROID_PACKAGE"
EOF_VARS
```

Then plan:

```sh
export IDP=fugaro-identity TF_DATA_DIR="$HOME/.fugaro-ceremony/tf-identity"
printf 'Google secret: '; read -rs TF_VAR_google_client_secret; echo
printf 'Microsoft secret: '; read -rs TF_VAR_microsoft_client_secret; echo
printf 'Apple secret: '; read -rs TF_VAR_apple_client_secret; echo
export TF_VAR_google_client_secret TF_VAR_microsoft_client_secret TF_VAR_apple_client_secret
export GOOGLE_OAUTH_ACCESS_TOKEN=$(gcloud auth print-access-token)

terraform -chdir=ee/identitysvc/terraform init -backend-config="bucket=$IDP-tfstate"
terraform -chdir=ee/identitysvc/terraform plan -var-file="$HOME/.fugaro-ceremony/identity.tfvars" -out="$HOME/.fugaro-ceremony/app.tfplan"
```

Expect `Plan: 2 to add, 0 to change, 0 to destroy`: `google_firebase_apple_app.fugaro` and
`google_firebase_android_app.fugaro`, plus the new output `web_api_key`. A new `image` is one more change.

**Check `bundle_id` and `package_name` in the plan letter by letter.** Neither can be changed after the apply: a
mistyped one makes every later plan fail, the key rotation's included.

Anything else, or any destroy, means stop, and delete the plan (it holds the secrets):
`rm "$HOME/.fugaro-ceremony/app.tfplan"`. Otherwise apply it, delete it and read the app's public API key:

```sh
terraform -chdir=ee/identitysvc/terraform apply "$HOME/.fugaro-ceremony/app.tfplan"
rm "$HOME/.fugaro-ceremony/app.tfplan"
terraform -chdir=ee/identitysvc/terraform output -raw web_api_key
```

In the Google Cloud console, under **APIs & Services → Credentials** in `fugaro-identity`, check that this key is
restricted to Firebase's APIs. If the output is empty, that page has the key too.

**The Android signing fingerprint** comes later: `npx eas-cli credentials --platform android`, run in `mobile/`,
prints it. Add it to `identity.tfvars` as `android_sha1_fingerprints = ["AA:BB:..."]` (and
`android_sha256_fingerprints`), then plan and apply again: `0 to add, 1 to change, 0 to destroy`.
If Google Play signs the store build with its own key, add that SHA-1 as well: Play Console, **App integrity →
App signing**. Google refuses a package and SHA-1 pair that another project's OAuth client already uses.

**What registration does for each provider:**

- **Apple:** should be enough: the native sheet's token names the bundle id. Check 733 confirms it.
- **Google:** not enough. The token's audience is an OAuth client id. In project `fugaro-identity`, under
  **Google Auth Platform → Clients**, check for an iOS client with the bundle id and an Android client with the
  package and SHA-1, and create what is missing. The app also needs the **Web** client's id. A client from another project works only once its id is in the
  Firebase console, under **Authentication → Sign-in method → Google**, in the list of client IDs from external
  projects. Terraform has no field for that list.
- **Microsoft:** changes nothing. Firebase does not document taking a Microsoft token from a native sign-in;
  Check 733 measures it.
