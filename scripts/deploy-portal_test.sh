#!/usr/bin/env bash
# Tests for scripts/deploy-portal.sh, with node, npm, gcloud, firebase, git and
# go stubbed on PATH. Nothing here builds the real SPA, builds an image, deploys
# anything or reaches the network: the script is copied into a temporary
# repository layout whose stub `npm run build` writes a dist/.
#
# Usage: bash scripts/deploy-portal_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(cd "$here/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

failures=0
fail() {
  echo "FAIL: $*" >&2
  failures=$((failures + 1))
}

# The four values a build has to have, and the only ones the script insists on:
# a bundle without them is a portal nobody can sign into.
readonly BUNDLE_ENV=(
  VITE_FIREBASE_API_KEY=test-api-key
  VITE_FIREBASE_AUTH_DOMAIN=app.example.test
  VITE_FIREBASE_PROJECT_ID=example-project
  VITE_FIREBASE_APP_ID=1:2:web:3
)

# The names the script refuses a session by. This suite runs from an agent's own
# session, so every case below clears them and case 6 sets one on purpose.
readonly AGENT_MARKERS=(CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT)
readonly CLEAR_MARKERS=(-u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT)

# A fresh fake repository: the script, the portal's directory with the files the
# build reads, and one stub per tool the script calls.
#
# The portal's own configuration and the infrastructure's variables are COPIED
# rather than written here, so the tree the cases drive the script in holds the
# files the repository ships: a hand-written configuration would be a second one,
# free to drift from the file that is deployed, and the region and the service
# names below are read out of that copy rather than out of the checkout.
setup() {
  rm -rf "${work:?}/repo" "${work:?}/bin" "${work:?}/calls"
  mkdir -p "$work/repo/scripts" "$work/repo/ee/portal" "$work/repo/ee/keyservice" \
    "$work/repo/ee/keyservice/terraform/services" "$work/bin"
  cp "$here/deploy-portal.sh" "$work/repo/scripts/"
  cp "$root/ee/portal/firebase.json" "$work/repo/ee/portal/firebase.json"
  cp "$root/ee/portal/firebase.staging.json" "$work/repo/ee/portal/firebase.staging.json"
  cp "$root/ee/portal/.env.staging" "$work/repo/ee/portal/.env.staging"
  cp "$root/ee/keyservice/terraform/services/variables.tf" \
    "$work/repo/ee/keyservice/terraform/services/variables.tf"
  # A second configuration, naming another region: --region is only accepted
  # where the --config it is given points, so the cases that deploy elsewhere
  # need a configuration that says so.
  echo '{"hosting":{"site":"fugaro-portal","public":"dist","rewrites":[{"source":"/api/**","run":{"serviceId":"fugaro-portal-api","region":"europe-west1"}}]}}' >"$work/repo/ee/portal/firebase-staging.json"
  echo '{"name":"fugaro-portal","scripts":{"build":"vite build"}}' >"$work/repo/ee/portal/package.json"
  : >"$work/repo/ee/keyservice/cloudbuild.yaml"
  # P1.7's two programs, which the script checks for before it builds anything:
  # neither is in the tree yet, so a tree without them is what the refusal below
  # is for.
  mkdir -p "$work/repo/ee/keyservice/cmd/portal-api" "$work/repo/ee/keyservice/cmd/minter"
  : >"$work/repo/ee/keyservice/cmd/portal-api/main.go"
  : >"$work/repo/ee/keyservice/cmd/minter/main.go"
  : >"$work/calls"
  for tool in gcloud firebase node; do
    printf '#!/usr/bin/env bash\necho "%s $*" >>"%s"\n' "$tool" "$work/calls" >"$work/bin/$tool"
  done
  # firebase also answers a web app's sdkconfig, which is where the script reads the
  # web API key when the env file names the app and the key is not exported.
  cat >"$work/bin/firebase" <<EOF2
#!/usr/bin/env bash
echo "firebase \$*" >>"$work/calls"
if [[ "\$1 \$2" == "apps:sdkconfig WEB" ]]; then
  echo '{ "projectId": "example", "apiKey": "key-from-firebase", "appId": "'"\$3"'" }'
fi
EOF2
  # git answers the two questions the script asks it: HEAD's sha, and whether the
  # tree is clean. STUB_DIRTY makes the second one say it is not.
  cat >"$work/bin/git" <<EOF
#!/usr/bin/env bash
echo "git \$*" >>"$work/calls"
if [[ "\$*" == "status --porcelain" ]]; then
  [[ -z \${STUB_DIRTY:-} ]] || echo " M ee/portal/firebase.json"
  exit 0
fi
echo abc1234
EOF
  printf '#!/usr/bin/env bash\necho "go $*" >>"%s"\necho "go-env GOOGLE_CLOUD_PROJECT=${GOOGLE_CLOUD_PROJECT:-}" >>"%s"\n' \
    "$work/calls" "$work/calls" >"$work/bin/go"
  # The stub npm records its arguments, and `npm run build` writes the bundle.
  cat >"$work/bin/npm" <<EOF
#!/usr/bin/env bash
echo "npm \$*" >>"$work/calls"
if [[ "\$*" == "run build"* && -z "\${STUB_EMPTY_DIST:-}" ]]; then
  mkdir -p dist && echo '<!doctype html>' >dist/index.html
fi
EOF
  chmod +x "$work/bin/"*
}

# run ARGS...: runs the script with the stubs first on PATH and the bundle's
# configuration in the environment; sets $status and $out.
run() {
  set +e
  out=$(env "${CLEAR_MARKERS[@]}" "${BUNDLE_ENV[@]}" PATH="$work/bin:/usr/bin:/bin" \
    bash "$work/repo/scripts/deploy-portal.sh" "$@" 2>&1)
  status=$?
  set -e
}

called() { grep -qF -- "$1" "$work/calls"; }

# The seed job's name, read out of the Terraform root that declares it rather than
# written here a second time: the deploy executes the job that root applies, so a
# name the two spell differently is an execution of nothing -- and the failure it
# produces is a deploy that has already built, deployed and revised everything.
# Case 10 reads the two services' names the same way.
SEED_JOB=$(sed -n '/^variable "seed_job"/,/^}/p' "$root/ee/keyservice/terraform/services/variables.tf" |
  sed -n 's/.*default *= *"\(.*\)".*/\1/p' | head -1)
if [[ -z $SEED_JOB ]]; then
  echo "FAIL: ee/keyservice/terraform/services/variables.tf gives seed_job no default, and scripts/deploy-portal.sh's seed step executes that job by name" >&2
  exit 1
fi

# 1. --dry-run with no arguments: the defaults, the SPA built, nothing deployed.
setup
run --dry-run
[[ $status -eq 0 ]] || fail "dry run exited $status: $out"
[[ $out == *"project fugaro-prod"* ]] || fail "dry run does not print the default project id: $out"
[[ $out == *"region us-east5"* ]] || fail "dry run does not print the default region: $out"
called "npm run build" || fail "dry run did not build the SPA"
called "gcloud" && fail "dry run called gcloud: $(cat "$work/calls")"
called "firebase" && fail "dry run called firebase: $(cat "$work/calls")"
called "go " && fail "dry run called go: $(cat "$work/calls")"

# 2. The dry run prints every command it would run, the hosting one included and
#    with the portal's own configuration.
setup
run --dry-run --project my-portal-1
[[ $status -eq 0 ]] || fail "dry run exited $status: $out"
[[ $out == *"would run: gcloud builds submit"* ]] || fail "dry run does not print the Cloud Build: $out"
[[ $out == *"would run: gcloud run deploy fugaro-portal-api"* ]] || fail "dry run does not print the API's deploy: $out"
[[ $out == *"would run: gcloud run deploy fugaro-key-minter"* ]] || fail "dry run does not print the minter's deploy: $out"
[[ $out == *"would run: firebase deploy --only hosting,firestore:rules --project my-portal-1 --config ee/portal/firebase.json"* ]] ||
  fail "dry run does not print the hosting and rules deploy with the portal's config: $out"
[[ $out == *"re-apply"* ]] && fail "the dry run names images to apply the services with, and nothing was pushed: $out"

# 2b. --config and --region are honoured together where they agree: the staging
#     installation's configuration names another region, and the deploy runs
#     both the build and the two services there.
setup
run --dry-run --project my-portal-1 --config ee/portal/firebase-staging.json --region europe-west1
[[ $status -eq 0 ]] || fail "the staging dry run exited $status: $out"
[[ $out == *"would run: gcloud builds submit --config ee/keyservice/cloudbuild.yaml --substitutions=_REPOSITORY=europe-west1-docker.pkg.dev/my-portal-1/fugaro-portal,_TAG=abc1234 --project my-portal-1 --region europe-west1 ."* ]] ||
  fail "the dry run did not build in the region it was given, with the images it will name: $out"
[[ $out == *"would run: firebase deploy --only hosting,firestore:rules --project my-portal-1 --config ee/portal/firebase-staging.json"* ]] ||
  fail "the dry run did not deploy the configuration it was given: $out"

# 2b-ii. The two projects' Hosting sites are two ids -- a site id is globally
#        unique, so `fugaro-portal` belongs to fugaro-prod and fugaro-staging
#        holds `fugaro-portal-staging` -- and the two shipped configurations
#        differ in that name alone. A staging deploy that read the prod file, or
#        the two files drifting apart in anything else, would put one project's
#        bundle on the other's domain.
setup
run --dry-run --project fugaro-staging
[[ $status -eq 0 ]] || fail "the staging dry run exited $status: $out"
[[ $out == *"would run: firebase deploy --only hosting,firestore:rules --project fugaro-staging --config ee/portal/firebase.staging.json"* ]] ||
  fail "the staging project does not deploy the staging configuration: $out"
sed 's/"fugaro-portal-staging"/"fugaro-portal"/' "$root/ee/portal/firebase.staging.json" >"$work/staging-as-prod.json"
diff -q "$work/staging-as-prod.json" "$root/ee/portal/firebase.json" >/dev/null ||
  fail "ee/portal/firebase.staging.json is not ee/portal/firebase.json with the site name alone changed: the two projects' configurations are one file and one site id, and anything else that differs is a deploy difference nobody reads"
grep -qF '"site": "fugaro-portal"' "$root/ee/portal/firebase.staging.json" &&
  fail "ee/portal/firebase.staging.json names fugaro-portal, which is fugaro-prod's site"

# 2b-iii. A --config naming the other project's site is refused before anything
#         runs: a site id is globally unique, so that deploy is one Firebase
#         refuses at best and one that lands this project's bundle on a site it
#         does not own at worst. The refusal names the site, the project's own
#         and the file to pass instead.
setup
run --dry-run --project fugaro-staging --config ee/portal/firebase.json
[[ $status -ne 0 ]] || fail "the staging project was deployed with the prod configuration"
[[ $out == *"fugaro-portal-staging"* && $out == *"ee/portal/firebase.staging.json"* ]] ||
  fail "the refusal does not name the staging site and the file to pass: $out"
[[ ! -s $work/calls ]] || fail "a crossed-site deploy ran tools first: $(cat "$work/calls")"

setup
run --dry-run --project fugaro-prod --config ee/portal/firebase.staging.json
[[ $status -ne 0 ]] || fail "the prod project was deployed with the staging configuration"
[[ $out == *"fugaro-portal"* && $out == *"ee/portal/firebase.json"* ]] ||
  fail "the refusal does not name the prod site and the file to pass: $out"
[[ ! -s $work/calls ]] || fail "a crossed-site deploy ran tools first: $(cat "$work/calls")"

# 2c. --image-repository reaches the build as well as the two deploys: the build
#     pushes what the deploys name, so a repository only one of them saw would
#     leave both services pointing at an image nobody pushed.
setup
run --dry-run --project my-portal-1 --image-repository us-east5-docker.pkg.dev/my-portal-1/portal-images
[[ $status -eq 0 ]] || fail "the image-repository dry run exited $status: $out"
[[ $out == *"--substitutions=_REPOSITORY=us-east5-docker.pkg.dev/my-portal-1/portal-images,_TAG=abc1234"* ]] ||
  fail "the build was not told the repository to push to: $out"
[[ $out == *"would run: gcloud run deploy fugaro-portal-api --image us-east5-docker.pkg.dev/my-portal-1/portal-images/fugaro-portal-api:abc1234"* ]] ||
  fail "the API's deploy does not name the image the build was told to push: $out"
[[ $out == *"would run: gcloud run deploy fugaro-key-minter --image us-east5-docker.pkg.dev/my-portal-1/portal-images/fugaro-key-minter:abc1234"* ]] ||
  fail "the minter's deploy does not name the image the build was told to push: $out"

# 2d. A dirty working tree is refused: the tag names HEAD and Cloud Build uploads
#     the tree, so the image would be one the tag does not describe.
setup
STUB_DIRTY=1 run --dry-run --project my-portal-1
[[ $status -ne 0 ]] || fail "a run from a dirty tree was accepted"
[[ $out == *"uncommitted changes"* && $out == *"abc1234"* ]] || fail "the refusal does not name the tree and the tag it would carry: $out"
called "npm run build" && fail "a run from a dirty tree built the SPA first: $(cat "$work/calls")"
called "gcloud" && fail "a run from a dirty tree called gcloud: $(cat "$work/calls")"

# 3. A real run (stubbed) runs exactly those commands, in the deploy's order: the
#    build, then the two services, then the hosting site and its rules.
setup
run --project my-portal-1
[[ $status -eq 0 ]] || fail "deploy exited $status: $out"
for want in \
  "gcloud builds submit --config ee/keyservice/cloudbuild.yaml --substitutions=_REPOSITORY=us-east5-docker.pkg.dev/my-portal-1/fugaro-portal,_TAG=abc1234 --project my-portal-1 --region us-east5 ." \
  "gcloud run deploy fugaro-portal-api --image us-east5-docker.pkg.dev/my-portal-1/fugaro-portal/fugaro-portal-api:abc1234 --project my-portal-1 --region us-east5" \
  "gcloud run deploy fugaro-key-minter --image us-east5-docker.pkg.dev/my-portal-1/fugaro-portal/fugaro-key-minter:abc1234 --project my-portal-1 --region us-east5" \
  "firebase deploy --only hosting,firestore:rules --project my-portal-1 --config ee/portal/firebase.json"; do
  called "$want" || fail "the deploy did not call: $want ($(cat "$work/calls"))"
done
[[ $(grep -n "firebase deploy" "$work/calls" | cut -d: -f1) -gt $(grep -n "gcloud run deploy fugaro-portal-api" "$work/calls" | cut -d: -f1) ]] ||
  fail "the hosting site was deployed before the API it rewrites to: $(cat "$work/calls")"
# The services are Terraform's and the images are this script's, so the deploy
# says which images to apply that root with: without it the owner's next apply
# writes its own two over what was just revised.
[[ $out == *"re-apply ee/keyservice/terraform/services with -var api_image=us-east5-docker.pkg.dev/my-portal-1/fugaro-portal/fugaro-portal-api:abc1234 -var minter_image=us-east5-docker.pkg.dev/my-portal-1/fugaro-portal/fugaro-key-minter:abc1234"* ]] ||
  fail "the deploy does not name the images to apply the services with: $out"

# 4. --seed-operations executes the services root's seed job with the address,
#    after the deploy, against the project the deploy named. It is never run from
#    this shell: the program's loader requires the whole environment a revision
#    runs in, which no terminal has (see the script's header), so a `go run` here
#    would be a seed that refuses after the site and both services are deployed.
setup
run --project my-portal-1 --seed-operations owner@example.test
[[ $status -eq 0 ]] || fail "the seeded run exited $status: $out"
called "go " && fail "the seed was run from this machine, which cannot start it: $(cat "$work/calls")"
called "gcloud run jobs execute $SEED_JOB --args=seed-operations,owner@example.test --project my-portal-1 --region us-east5 --wait" ||
  fail "the seed job was not executed with the address, in the project the deploy named: $(cat "$work/calls")"
called "gcloud run jobs update $SEED_JOB --image us-east5-docker.pkg.dev/my-portal-1/fugaro-portal/fugaro-portal-api:abc1234 --project my-portal-1 --region us-east5" ||
  fail "the seed job was not revised to the image just pushed, so the seed may run the previous revision: $(cat "$work/calls")"
[[ $(grep -n "seed-operations" "$work/calls" | cut -d: -f1) -gt $(grep -n "firebase deploy" "$work/calls" | cut -d: -f1) ]] ||
  fail "the seed ran before the deploy: $(cat "$work/calls")"

setup
run --dry-run --project my-portal-1 --seed-operations owner@example.test
[[ $status -eq 0 ]] || fail "the seeded dry run exited $status: $out"
[[ $out == *"would run: gcloud run jobs execute $SEED_JOB --args=seed-operations,owner@example.test --project my-portal-1 --region us-east5 --wait"* ]] ||
  fail "the dry run does not print the seed's execution: $out"
called "gcloud" && fail "the dry run ran the seed: $(cat "$work/calls")"
[[ $out == *"seeding the operations organisation"* ]] && fail "the dry run says it is seeding, and nothing was seeded: $out"

# 5. A build with no Firebase configuration is refused before anything runs: it
#    would deploy a portal nobody can sign into.
for missing in "${BUNDLE_ENV[@]%%=*}"; do
  setup
  env_args=()
  for value in "${BUNDLE_ENV[@]}"; do
    [[ ${value%%=*} == "$missing" ]] || env_args+=("$value")
  done
  set +e
  out=$(env "${CLEAR_MARKERS[@]}" "${env_args[@]}" PATH="$work/bin:/usr/bin:/bin" \
    bash "$work/repo/scripts/deploy-portal.sh" --project my-portal-1 2>&1)
  status=$?
  set -e
  [[ $status -ne 0 ]] || fail "a run without $missing was accepted"
  [[ $out == *"$missing"* ]] || fail "the refusal does not name $missing: $out"
  [[ ! -s $work/calls ]] || fail "a run without $missing ran tools first: $(cat "$work/calls")"
done

# 5a. The staging project builds from the committed ee/portal/.env.staging with
#     nothing exported: the web API key is read from Firebase for the app the file
#     names, and the build runs in the staging mode.
setup
set +e
out=$(env "${CLEAR_MARKERS[@]}" PATH="$work/bin:/usr/bin:/bin" \
  bash "$work/repo/scripts/deploy-portal.sh" --project fugaro-staging --dry-run 2>&1)
status=$?
set -e
[[ $status -eq 0 ]] || fail "a staging dry run with no exports exited $status: $out"
called "npm run build -- --mode staging" || fail "the staging build did not run in the staging mode: $(cat "$work/calls")"
app_id=$(sed -n 's/^VITE_FIREBASE_APP_ID=//p' "$root/ee/portal/.env.staging")
called "firebase apps:sdkconfig WEB $app_id --project fugaro-staging" ||
  fail "the web API key was not read from the app the env file names: $(cat "$work/calls")"

# 5b-. An exported web API key wins, and Firebase is not asked for it.
setup
set +e
out=$(env "${CLEAR_MARKERS[@]}" VITE_FIREBASE_API_KEY=exported-key PATH="$work/bin:/usr/bin:/bin" \
  bash "$work/repo/scripts/deploy-portal.sh" --project fugaro-staging --dry-run 2>&1)
status=$?
set -e
[[ $status -eq 0 ]] || fail "a staging dry run with the key exported exited $status: $out"
called "apps:sdkconfig" && fail "the script asked Firebase for a key that was exported: $(cat "$work/calls")"

# 5b--. A value the env file lacks is still refused, naming it.
setup
perl -ni -e 'print unless /^VITE_FIREBASE_AUTH_DOMAIN=/' "$work/repo/ee/portal/.env.staging"
set +e
out=$(env "${CLEAR_MARKERS[@]}" PATH="$work/bin:/usr/bin:/bin" \
  bash "$work/repo/scripts/deploy-portal.sh" --project fugaro-staging --dry-run 2>&1)
status=$?
set -e
[[ $status -ne 0 && $out == *VITE_FIREBASE_AUTH_DOMAIN* ]] ||
  fail "an env file without VITE_FIREBASE_AUTH_DOMAIN was accepted or the refusal does not name it ($status): $out"

# The env file holds nothing a secret scanner would take for a credential: the web
# API key is read from Firebase instead.
grep -qE 'AIza|sk-ant-|ghp_|github_pat_' "$root/ee/portal/.env.staging" &&
  fail "ee/portal/.env.staging holds a credential-shaped value"

# 5b. P1.7's files are refused when they are missing, before anything is built:
#     the build definition and the two programs are that task's, none of them is
#     in the tree yet, and the deploy would otherwise find them gone at its first
#     cloud command -- after the SPA was built and with the site half-deployed.
for path in ee/keyservice/cloudbuild.yaml ee/keyservice/cmd/portal-api ee/keyservice/cmd/minter; do
  setup
  rm -rf "${work:?}/repo/$path"
  run --project my-portal-1
  [[ $status -ne 0 ]] || fail "a tree without $path was deployed from"
  [[ $out == *"$path is missing"* && $out == *"P1.7"* ]] || fail "the refusal does not name $path and the task that writes it: $out"
  [[ ! -s $work/calls ]] || fail "a tree without $path ran tools first: $(cat "$work/calls")"
done

# 6. An agent's session is refused: this script deploys the service that signs
#    licence keys, and no agent deploys or operates it.
for marker in "${AGENT_MARKERS[@]}"; do
  setup
  # env wants every option before every assignment, so the unsets and the one
  # marker under test are built in that order.
  marker_opts=()
  marker_assigns=()
  for name in "${AGENT_MARKERS[@]}"; do
    if [[ $name == "$marker" ]]; then marker_assigns+=("$name=1"); else marker_opts+=(-u "$name"); fi
  done
  set +e
  out=$(env "${marker_opts[@]}" "${marker_assigns[@]}" "${BUNDLE_ENV[@]}" PATH="$work/bin:/usr/bin:/bin" \
    bash "$work/repo/scripts/deploy-portal.sh" --project my-portal-1 2>&1)
  status=$?
  set -e
  [[ $status -ne 0 ]] || fail "a session with $marker set was accepted"
  [[ $out == *"$marker"* ]] || fail "the refusal does not name $marker: $out"
  [[ ! -s $work/calls ]] || fail "a session with $marker set ran tools first: $(cat "$work/calls")"
done

# 7. Bad arguments are refused before anything runs.
for args in \
  "--project" \
  "--project --dry-run" \
  "--project Bad_Id --dry-run" \
  "--region" \
  "--region nowhere --dry-run" \
  "--config" \
  "--config /nonexistent/firebase.json" \
  "--seed-operations" \
  "--dry-run --token abc"; do
  setup
  # shellcheck disable=SC2086 # word splitting is the point
  run $args
  [[ $status -ne 0 ]] || fail "'$args' was accepted"
  [[ ! -s $work/calls ]] || fail "'$args' ran tools before refusing: $(cat "$work/calls")"
done

# 7b. A region the configuration does not name is refused before anything runs:
#     the SPA reaches the API through the /api/** rewrite it uploads, so a
#     deploy to another region would put the service where that rewrite is not
#     looking, and no command line would say so.
for args in \
  "--region us-central1 --dry-run" \
  "--config ee/portal/firebase-staging.json --region us-east5 --dry-run"; do
  setup
  # shellcheck disable=SC2086 # word splitting is the point
  run $args
  [[ $status -ne 0 ]] || fail "'$args' was accepted: a region the configuration does not name is a service the SPA cannot reach"
  [[ $out == *"not the region"* ]] || fail "'$args' was refused without naming the mismatch: $out"
  [[ ! -s $work/calls ]] || fail "'$args' ran tools before refusing: $(cat "$work/calls")"
done

# 7c. A configuration that names no region, or more than one, is refused too:
#     the check has to have one region to hold the flag to.
setup
echo '{"hosting":{"site":"fugaro-portal","public":"dist"}}' >"$work/repo/ee/portal/firebase.json"
run --dry-run
[[ $status -ne 0 && $out == *"exactly one region"* ]] || fail "a configuration with no region was accepted: $out"
[[ ! -s $work/calls ]] || fail "a configuration with no region ran tools first: $(cat "$work/calls")"
setup
echo '{"hosting":{"public":"dist","rewrites":[{"source":"/api/**","run":{"region":"us-east5"}},{"source":"/**","run":{"region":"us-east5"}}]}}' >"$work/repo/ee/portal/firebase.json"
run --dry-run
[[ $status -ne 0 && $out == *"exactly one region"* ]] || fail "a configuration naming two regions was accepted: $out"
[[ ! -s $work/calls ]] || fail "a configuration naming two regions ran tools first: $(cat "$work/calls")"

# 8. A missing tool is refused before anything runs.
for tool in gcloud firebase; do
  setup
  rm "$work/bin/$tool"
  run --dry-run
  [[ $status -ne 0 && $out == *"$tool is not installed"* ]] || fail "a missing $tool was not reported: $out"
done

# 9. A build that produced nothing stops the deploy.
setup
STUB_EMPTY_DIST=1 run --project my-portal-1
[[ $status -ne 0 ]] || fail "a missing dist/ was deployed"
called "gcloud" && fail "gcloud was called without a build: $(cat "$work/calls")"

# 10. The services and the region are the infrastructure's, not the script's: the
#     two names are the defaults ee/keyservice/terraform/services' variables give
#     them, and the region is the one ee/portal/firebase.json's /api/** rewrite
#     names, so a deploy cannot put a service where the hosting configuration is
#     not looking.
#
#     Both are read from the tree this suite built -- setup copies the two shipped
#     files into it -- and the deploy's own dry run is what is asked to name them:
#     a line the script no longer runs cannot satisfy this case.
setup
tf=$work/repo/ee/keyservice/terraform/services/variables.tf
config=$work/repo/ee/portal/firebase.json
services=()
for pair in "api_service fugaro-portal-api" "minter_service fugaro-key-minter"; do
  # shellcheck disable=SC2086 # word splitting is the point
  set -- $pair
  want=$(grep -A 3 "variable \"$1\"" "$tf" | sed -n 's/.*default *= *"\(.*\)".*/\1/p' | head -1)
  [[ -n $want ]] || fail "$tf no longer gives $1 a default: this check reads it to keep the deploy and the infrastructure together"
  services+=("$want")
done
run --dry-run
[[ $status -eq 0 ]] || fail "the dry run over the tree's own configuration exited $status: $out"
for want in "${services[@]}"; do
  [[ $out == *"would run: gcloud run deploy $want "* ]] ||
    fail "the deploy does not run $want, which $tf names as a default: $out"
done
# The region is read as text, the way the script reads it, so this case needs no
# tool the suite does not put on PATH.
rewrite_region=$(sed -n 's/.*"region"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$config" | head -1)
script_region=$(sed -n 's/^DEFAULT_REGION=\(.*\)$/\1/p' "$work/repo/scripts/deploy-portal.sh")
[[ -n $rewrite_region && $script_region == "$rewrite_region" ]] ||
  fail "scripts/deploy-portal.sh's default region ($script_region) is not the region ee/portal/firebase.json's /api/** rewrite names ($rewrite_region): a deploy in one region and a rewrite in another is an API the SPA cannot reach"

# 11. The script never names a token or a key.
if grep -nEi 'token|GOOGLE_APPLICATION_CREDENTIALS|--key|credentials_json' "$here/deploy-portal.sh" | grep -vE '^[0-9]+:#'; then
  fail "deploy-portal.sh names a credential outside its comments"
fi

if [[ $failures -gt 0 ]]; then
  echo "$failures failure(s)" >&2
  exit 1
fi
echo "deploy-portal_test: ok"
