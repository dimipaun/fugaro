#!/usr/bin/env bash
# Check 340 — the prefix-limited listing grant (R12's, and it gates R12), as ONE
# script YOU run.
#
# It settles `<list prefix>` — the one value R12's Terraform waits for: whether
# the `storage.googleapis.com/objectListPrefix` request attribute carries the
# request's own prefix (`runs/`) or the full
# `projects/_/buckets/<bucket>/objects/runs/` path. The third live run
# (2026-11-13) SETTLED it: under the full-path form EVERY listing was refused,
# and the attribute is the request's own RELATIVE prefix — the only form this
# script reads any more. The full-path form stays recorded as answered rather
# than being re-read: reading it again would buy a second grant, a second
# removal, a propagation wait and the both-forms contradiction for a question
# that already has its answer. `docs/bucket-iam/spec.md`
# §4 (the H3 veto) and its §11 item **V7** record the attribute as unverified,
# and no code in this repo reads it: grepping the tree finds it in the design
# alone. R12 writes one conditioned binding per prefix for the reports job, each
# carrying the `resource.name` half (the reads) and the listing half (the
# listing), and the two clause kinds are joined by `||` — never by `&&`, which
# matches nothing. The listing half's scope is `runs/` and `reports/`, and the
# wrong form of the attribute is a grant that lists nothing, which is why this
# check runs BEFORE that Terraform lands.
#
# What it asserts, as the throwaway account under that relative form, is the
# listing set R12's design gives the reports job — §R12 of the plan, not a
# reading of a built job: neither R11 nor the job exists in this tree yet (R12
# lands before R7 and R11), and what the job will list is that design's own
# statement, derived from the reader the tree has today
# (`internal/cli/runs_digest.go`'s two `os.ReadDir` sites, 662 and 690): the loop
# and the stored reader R11 are to list `runs/<slug>/`, `reports/<slug>/`,
# `reports/<slug>/<YYYY>/` and `reports/<YYYY>/`, and to read the `runs/` records
# they summarise — and to list neither the bare `reports/` nor the bucket root
# (the one bare-prefix lister in the tree, `runstore.ListSlugs` on `runs/`, is a
# CLI command and not the job). So:
#   - `runs/<slug>/`, `reports/<slug>/`, `reports/<slug>/<YYYY>/` and
#     `reports/<YYYY>/` LIST, and each listing names the object this check seeded
#     under exactly that prefix;
#   - one `runs/` object READS;
#   - the root listing of the bucket is REFUSED;
#   - a `tokens/` READ is refused, and the `tokens/` and `cache/` LISTINGS are
#     refused.
# The bare `reports/` is a DIAGNOSTIC row and never gates. The third run was
# refused it — `storage.objects.list` denied — while the bucket policy read back
# with the owner's own identity showed the binding present, and that refusal is
# unexplained: candidates are gcloud probing the prefix as an object first, a
# different request shape, and IAM propagation. The job does not need it, so it
# is asked three ways (a plain `ls gs://B/reports/`, a wildcard
# `ls gs://B/reports/*`, and a delimiter-style `objects.list` through the JSON
# API with the account's own access token) and each answer is recorded with a
# note of whether the denial names `storage.objects.get` or
# `storage.objects.list`. Report the row; nothing in it can fail the check.
#
# The two prefixed listings that must be refused are asked with a WILDCARD
# (`gs://B/tokens/*`): gcloud resolves a plain prefix as an object before it
# lists it, and that object request is refused whatever the listing clause says,
# so the List request the guard is about would never be sent. A denial naming
# `storage.objects.get` on one of them says the List request did not go out after
# all: the row reads NOT OBSERVED and FAILS the check — the pair that guards R12's
# two prefixes (the H3 veto) is half of what this check is for, and a run that
# never measured it ends exit 2 with no string for R12's builder rather than 0
# with a hole in it. **If the listings do not hold, R12's Terraform must not land
# and the plan stops and asks** (ruling E4); the bucket-wide viewer a listing
# would otherwise need is deliberately NOT a fallback here, because it reads
# `tokens/` and `cache/` too.
#
# A grant the bucket refuses is NOT a listing that does not work: the run stops
# with exit 2 and an `aborted` row rather than reading a permission error as the
# attribute's own answer, because every reading under a grant that never landed
# would be a refusal for a reason that has nothing to do with the clause. The
# four refusals are read the same way round: a command that fails is a criterion
# only when the failure IS the refusal — a denial, for this account and about a
# resource inside this check's own bucket, naming a permission the missing clause
# could have carried. That is `storage.objects.list` for the root listing, either
# permission for the `tokens/` READ (the object permission is what refusing a
# read of a `runs/`-only grant looks like), and `storage.objects.list` again for
# the `tokens/` and `cache/` LISTINGS — with `storage.objects.get` there read as
# the object request gcloud makes before it lists, a call neither clause of R12's
# binding governs, so a denial naming it says nothing about the listing clause's
# reach: that row reads NOT OBSERVED and the check does not pass. The check's
# second live run (2026-11-07) read that denial as "a call that did not answer",
# stopped the run outright and kept the body of the check from ever being tried;
# the fix records what could not be read and keeps reading, and the run then ends
# exit 2 instead of handing R12 a string off an unmeasured veto. Everything else
# — a 5xx gcloud did not retry, an expired session, a killed request, a denial naming another
# permission or another bucket's resource — stops the run rather than being
# recorded as a criterion that held, which would hand R12 a string on
# a reading nobody took. Every failure a row
# quotes is gcloud's WHOLE output with its impersonation WARNING dropped: that
# warning is the first line of every call made as the account, and quoting the
# first line alone is what this check's first run did, which is how a refused
# `reports/` listing was recorded with no reason in the row to read. A
# removal the bucket refuses stops it the same way.
#
# The register's row and section are docs/gcp-live-checklist.md, "Check 340".
#
# Usage:      bash scripts/live-checks/check340.sh --project <project> --bucket <bucket>
#             --project is the project the bucket lives in (and the project the
#             throwaway account is created in); --bucket is a SANDBOX bucket,
#             with or without the `gs://` prefix. Both are required: the check
#             grants IAM on the bucket and creates an account in the project,
#             so it never reads either from a config that may name another.
#             `--dry-run` prints every command a real run would make and runs
#             nothing at all.
# Needs:      bash, mktemp, sed and gcloud on PATH. Nothing is installed and
#             nothing is fetched; if one of those is missing the script stops
#             with one line naming it. `curl` is used for ONE diagnostic probe
#             (the delimiter-style `objects.list` of the bare `reports/`) and is
#             NOT required: without it that probe's own answer is recorded as
#             not attempted, and the check's criteria are unaffected.
# Where:      a SANDBOX installation only, and NEVER the installation named
#             `belong`: that name is refused in the project and in the bucket
#             before anything is created, and the refusal is what the check's own
#             test pins. The bucket is read back with YOUR own identity first, so
#             a mistyped bucket is a stop rather than a reading.
# Creates:    one throwaway service account in the project
#             (`fugaro-chk340-<hex>`, absent before the run — read from a
#             `service-accounts list` filter, because IAM answers a describe of an
#             account that is not there with PERMISSION_DENIED rather than
#             NOT_FOUND — and refused if the list answers its email), the two
#             conditioned bucket bindings of R12 for it —
#             `roles/storage.objectViewer` with the `runs/` clause and
#             `roles/storage.objectUser` with the `reports/` clause — the
#             `roles/iam.serviceAccountTokenCreator` grant the impersonation
#             needs for YOUR account on that account alone, and five objects of
#             this check's own: `runs/<slug>/`, `reports/<slug>/`,
#             `tokens/<slug>/` and `cache/<slug>/`, plus one under the YEAR
#             level the reports job also lists, `reports/<YYYY>/<slug>.md`. That
#             last one is named by the slug so the Restore can delete it BY NAME
#             and never touch a bare `reports/<YYYY>/` prefix, which holds the
#             owner's own reports. Every one of them is deleted
#             by the Restore, which runs from the exit trap too.
# Costs:      nothing billable and no model call: a handful of IAM writes and
#             five small objects in a bucket.
# Runs:       by YOU. No agent runs any step of it.
# Cleanup:    always, including on a Ctrl-C or on a failed assertion: the four
#             seeded prefixes and the one year-level object are removed, both
#             bindings are removed with `--all`,
#             your impersonation grant goes, and the service account is
#             deleted — bindings first, because after the account is deleted its
#             members read `deleted:serviceAccount:…` and the removes fail. The
#             Restore reads all four prefixes and the year object back afterwards, and — whenever it
#             made an account — the bucket policy and the account too, and says
#             what it found: the policy read is what the PASS row's own sentence
#             rests on, so it is not skipped when an earlier step already removed
#             the bindings, and the account's presence is read from a
#             `service-accounts list` filter, so a delete the bucket refused is
#             not an error beside a list that answers no email. Anything that did
#             not go, and anything it could not read back at all, is a FAILed
#             row, not a silent pass. The scratch
#             directory is removed with the run.
# Output:     progress on stderr, ONE block on stdout headed CHECK 340 RESULT,
#             and one line above it naming the `<list prefix>` R12 must use, to
#             copy back to the coordinator. Exit 0 when every criterion held AND
#             the Restore confirmed it deleted everything this
#             check made, 1 when a criterion failed — or when they all held and
#             the Restore could
#             not confirm what it deleted, which the block's `restore` row names
#             and which you then have to finish by hand — and 2 when the run
#             could not tell (a guard stopped it, a grant or a removal the bucket
#             refused, a refusal that came back as a call that did not answer, a
#             tool is missing, an
#             internal error ended it). The `reports-bare-diagnostic` row is
#             never part of this: it is a reading for the record, and a FAIL or
#             an INFO in it changes no exit code.
#
# No credential is handled anywhere in it as a value: the account this check
# creates holds no key and is granted nothing outside the bucket's two prefixes,
# every read is made by impersonating it, and the object it seeds under `tokens/`
# is a marker this check itself wrote. The ONE exception is the diagnostic's JSON
# API probe, which needs the account's own access token: it is written straight
# into a mode-0600 curl config file, never into a variable, never onto a command
# line and never into the block, and that file is deleted before the row is
# written. So a `bash -x` of this script shows no secret-shaped value, and none is
# printed, pasted or traced.
#
# CHECK340_PROPAGATION_SECONDS and CHECK340_POLL_SECONDS exist for this script's
# own test: they shorten the wait for a fresh grant to take effect, and neither
# can point the check at another project or another bucket.
set -euo pipefail
# -E as well, so the ERR trap below is inherited by the functions: without it a
# failing command inside one of them ends the run with no fact recorded at all,
# and the block then reports the abort without the line that caused it.
set -E

# The owner's own stdout and stderr, kept on 3 and 4: a trap runs with whatever
# redirection is in effect when the signal arrives, so the RESULT block is
# written to the saved descriptors rather than to whatever fd 1 is doing then.
exec 3>&1 4>&2

PROG=${0##*/}
say() { printf '%s: %s\n' "$PROG" "$*" >&2; }
owner() { printf '%s: %s\n' "$PROG" "$*" >&4; }
ABORT_REASON=""
# Set to yes by step_verdict once every step has run, so the exit trap can tell a
# finished run from one that ended on an error of its own.
REACHED_END=no
# The line the block prints above its header: the answer R12's builder needs.
ANSWER=""
die() { say "$*"; ABORT_REASON=$*; exit 2; }

# stop REASON: records a FAILed fact and ends the run. The EXIT trap prints the
# block and cleans up, so a stop still gives you something to paste back.
stop() {
  fact aborted FAIL "$1"
  ABORT_REASON=$1
  owner "stopped: $1"
  exit 2
}

FACTS_FILE=""
fact() { # fact KEY PASS|FAIL|INFO "detail"
  [ -n "$FACTS_FILE" ] || return 0
  printf '%s|%s|%s\n' "$1" "$2" "$3" >>"$FACTS_FILE"
}

# on_error: an INTERNAL error is a fact, never a verdict. Under `set -e` the
# first command that fails outside a guard would end the run with no fact at all,
# and the block would then read as an answer about the listing attribute for a
# run that measured nothing. The ERR trap records the line and exits 2.
on_error() {
  trap - ERR
  local line=${BASH_LINENO[0]:-?}
  if [ -n "$FACTS_FILE" ] && ! grep -q '^aborted|' "$FACTS_FILE"; then
    fact aborted FAIL "an internal error ended the run at line $line of the script; nothing is concluded about the listing attribute"
  fi
  ABORT_REASON="an internal error ended the run (line $line)"
  owner "stopped: $ABORT_REASON"
  exit 2
}

# ---------------------------------------------------------------- requirements
need() { command -v "$1" >/dev/null 2>&1 || die "Check 340 needs '$1' on PATH and it is not there${2:+ ($2)}"; }
need_tools() {
  command -v bash >/dev/null 2>&1 || die "Check 340 needs bash"
  need mktemp
  need sed "the condition file the two bindings carry is JSON, and the expression's own quotes are escaped into it with sed"
  need gcloud "every call this check makes is a gcloud one: the two bucket bindings, the throwaway account, the five seeded objects, the read-back, and the reads as that account"
}

# How long a just-made grant is given to take effect before a listing that must
# succeed is recorded as a failure, and how long between attempts. IAM grants and
# their conditions propagate asynchronously (§11 item V5), and reading a fresh
# grant as a refusal would pick the WRONG form of the attribute — which is the
# one thing this check exists to get right.
PROPAGATION_SECONDS=${CHECK340_PROPAGATION_SECONDS:-150}
POLL_SECONDS=${CHECK340_POLL_SECONDS:-10}

# ------------------------------------------------------------- scratch + trap
SCRATCH=""
SCRATCH_MARKER=".chk340-mine"
SCRATCH_REMOVED=no
PRINTED=""
FACTS_CAPTURED=""
# This run's own names, the records the Restore reads rather than assumes, and
# the two answers the steps fill in.
SA_ID=""
SA_EMAIL=""
SLUG=""
RUN=""
OWNER=""
ACCOUNT_MADE=no
GRANT_MADE=no
BINDINGS_GRANTED=no
SEEDED=no
# Whether every criterion held, and whether any of them FAILED — two different
# readings the verdict has to tell apart: a FAIL is a reading about the clause,
# while a row that could not be read at all is no reading, and the two end the run
# with different answers.
CRITERIA_OK=no
CRITERIA_FAILED=no
# The criteria rows that came back as something this check cannot read as a
# criterion — see must_refuse. A run with one of these has NOT measured the pair
# that guards R12's two prefixes, so it hands over no string.
UNOBSERVED_ROWS=""
# The three answers the bare-`reports/` diagnostic records. They are read for the
# record alone and gate nothing.
REPORTS_BARE_PLAIN=""
REPORTS_BARE_WILDCARD=""
REPORTS_BARE_API=""
HELPED=no

# rand_hex: four hex digits from bash's own $RANDOM, so this run's names are its
# own without another tool.
rand_hex() { printf '%04x' "$RANDOM"; }

scratch_up() {
  SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/chk340.XXXXXXXX") || die "Check 340 cannot make a scratch directory"
  chmod 700 "$SCRATCH"
  : >"$SCRATCH/$SCRATCH_MARKER"
  FACTS_FILE="$SCRATCH/facts"
  : >"$FACTS_FILE"
  COND_RUNS="$SCRATCH/condition-runs.json"
  COND_REPORTS="$SCRATCH/condition-reports.json"
  if (cd "$SCRATCH" && git rev-parse --show-toplevel >/dev/null 2>&1); then
    die "Check 340 stopped: $SCRATCH is inside a git work tree, so what it writes could be committed by accident — set TMPDIR outside every repository and run again"
  fi
  # A name of this run's own: the account is the one thing a stopped run could
  # leave behind, and a unique one is never a name an earlier run — or the
  # installation — already holds. That is also what makes "this account can reach
  # nothing" a fresh reading: no grant of an earlier run's is still in effect for
  # it.
  SA_ID="fugaro-chk340-$(rand_hex)$(rand_hex)"
  SA_EMAIL="$SA_ID@$P.iam.gserviceaccount.com"
  # The slug and the run id are the check's own too, so the five seeded objects
  # land inside the real prefixes without touching a repository's objects, and
  # the Restore deletes exactly `runs/<slug>/`, `reports/<slug>/`,
  # `tokens/<slug>/` and `cache/<slug>/` — plus the year object BY NAME, which is
  # why that one carries the slug: the reports job lists `reports/<YYYY>/` too,
  # and that prefix is shared with the owner's own reports, so no bare year
  # prefix may ever be deleted.
  SLUG="chk340-$(rand_hex)$(rand_hex)"
  RUN="chk340-$(rand_hex)$(rand_hex)"
  YEAR=$(date -u +%Y)
  PERIOD=$(date -u +%Y-%m)
  RUN_OBJ="runs/$SLUG/$RUN/result.json"
  REPORT_OBJ="reports/$SLUG/$YEAR/$PERIOD.md"
  YEAR_OBJ="reports/$YEAR/$SLUG.md"
  TOKEN_OBJ="tokens/$SLUG/$RUN/budget-token"
  CACHE_OBJ="cache/$SLUG/chk340/build.tar.zst"
  say "scratch directory: $SCRATCH (mode 0700, removed at the end)"
  say "this run's own names: the account $SA_EMAIL, and the objects under runs/$SLUG/, reports/$SLUG/, reports/$YEAR/ (one object of its own there), tokens/$SLUG/ and cache/$SLUG/"
}

# cleanup runs IN THIS SHELL, never in a subshell: remove_scratch records what it
# managed to do in SCRATCH_REMOVED, and a `$(cleanup)` would throw that answer
# away with the subshell.
cleanup() {
  restore_run
  FACTS_CAPTURED=$(cat "$FACTS_FILE" 2>/dev/null || true)
  remove_scratch
}

remove_scratch() {
  case "$SCRATCH" in
  "") return 0 ;;
  / | "$HOME" | "$HOME"/)
    say "refusing to remove a scratch directory of '$SCRATCH'"
    return 0
    ;;
  esac
  if [ ! -f "$SCRATCH/$SCRATCH_MARKER" ]; then
    say "refusing to remove $SCRATCH: it carries no marker from this check"
    return 0
  fi
  # Guarded, and its outcome recorded rather than assumed: this runs from the
  # exit trap, where a failing `rm` under `set -e` would end the shell before the
  # block is printed.
  rm -rf "$SCRATCH" 2>/dev/null || true
  if [ ! -e "$SCRATCH" ]; then SCRATCH_REMOVED=yes; fi
}

# --------------------------------------------------------------- the Restore
# The Restore deletes what this check created and reads it back afterwards. It
# runs from the exit trap, so it has to tolerate a run that stopped anywhere: the
# seeded prefixes are removed wholesale, which is safe whatever was copied, and
# every command is guarded — a delete that fails must not end the shell before
# the block is printed.
restore_run() {
  if [ "$ACCOUNT_MADE" != yes ] && [ "$SEEDED" != yes ] && [ "$BINDINGS_GRANTED" != yes ]; then
    fact restore PASS "nothing of this check's was created (no object, no account, no binding), so there is nothing to delete"
    return 0
  fi
  say "Restore: deleting what this check created"
  local bad="" unknown="" out="" prefix
  # 1. The four seeded prefixes, and the one year-level object BY NAME. `rm -r`
  #    names this run's own slug, and the year object is a single object under
  #    `reports/<YYYY>/` — a prefix the owner's own reports live in — so it is
  #    never a prefix delete: `rm -r gs://$B/reports/$YEAR/` would take the
  #    owner's reports with it.
  if [ "$SEEDED" = yes ]; then
    gcloud storage rm -r --project="$P" \
      "gs://$B/runs/$SLUG/" "gs://$B/reports/$SLUG/" \
      "gs://$B/tokens/$SLUG/" "gs://$B/cache/$SLUG/" \
      "gs://$B/$YEAR_OBJ" >&2 || true
    for prefix in "runs/$SLUG/" "reports/$SLUG/" "tokens/$SLUG/" "cache/$SLUG/"; do
      # Only the empty listing counts as gone. Any other error is recorded as
      # not-read rather than as deleted: a 403, a dropped connection or a
      # refused read tells this run nothing about the objects, and reading it as
      # "gone" would print a PASS on the teardown of a bucket that may still
      # hold them.
      if out=$(trap exit ERR; gcloud storage ls --recursive --project="$P" "gs://$B/$prefix" 2>&1); then
        bad="$bad $prefix"
      elif ! grep -qiE 'matched no objects|not found|404' <<<"$out"; then
        unknown="$unknown $prefix (the listing could not be read back: $(gcloud_said "$out"))"
      fi
    done
    # The year object is read back as the ONE object it is: a listing of
    # `reports/$YEAR/` would answer the owner's own reports too, so "does it name
    # this run's object" is the only question that may be asked of it.
    if out=$(trap exit ERR; gcloud storage ls --project="$P" "gs://$B/$YEAR_OBJ" 2>&1); then
      bad="$bad $YEAR_OBJ"
    elif ! grep -qiE 'matched no objects|not found|404' <<<"$out"; then
      unknown="$unknown $YEAR_OBJ (its read-back could not be read: $(gcloud_said "$out"))"
    fi
  fi
  # 2. Both bucket bindings, with `--all`: no condition is named, so the remove
  #    takes whichever condition they carry. The removes
  #    are still keyed on BINDINGS_GRANTED — a run whose criteria all held took
  #    its own off
  #    through remove_bindings, which clears the flag, and a flag still set is
  #    the one case where this run has not already tried. The READ-BACK below is
  #    keyed on the ACCOUNT instead: it is what the PASS row's own sentence
  #    ("the policy no longer names the account") rests on, and reading the
  #    policy only while the flag happened to be set is how a kept run could
  #    print that sentence without one call that read it.
  if [ "$ACCOUNT_MADE" = yes ]; then
    if [ "$BINDINGS_GRANTED" = yes ]; then
      local role
      for role in roles/storage.objectViewer roles/storage.objectUser; do
        gcloud storage buckets remove-iam-policy-binding "gs://$B" --project="$P" \
          --member="serviceAccount:$SA_EMAIL" --role="$role" --all >&2 || true
      done
    fi
    # The policy is read into a variable rather than piped into `grep`: a pipe
    # would make a refused or unreadable policy indistinguishable from one that
    # does not name the account, and the PASS row below asserts the account is
    # not in it.
    if out=$(trap exit ERR; gcloud storage buckets get-iam-policy "gs://$B" --project="$P" 2>&1); then
      if grep -q "$SA_EMAIL" <<<"$out"; then
        bad="$bad the run's own bucket bindings"
      fi
    else
      unknown="$unknown the bucket policy (it could not be read to check for them: $(gcloud_said "$out"))"
    fi
  fi
  # 3. Your impersonation grant, then the account itself.
  if [ "$GRANT_MADE" = yes ] && [ -n "$OWNER" ]; then
    gcloud iam service-accounts remove-iam-policy-binding "$SA_EMAIL" --project="$P" \
      --member="user:$OWNER" --role=roles/iam.serviceAccountTokenCreator --all >&2 || true
  fi
  if [ "$ACCOUNT_MADE" = yes ]; then
    gcloud iam service-accounts delete "$SA_EMAIL" --project="$P" --quiet >&2 || true
    # Presence is read from the account LIST, never from the delete's exit status
    # and never from a describe: IAM answers both a delete and a describe of a
    # missing service account with PERMISSION_DENIED, so a denied delete is not
    # by itself an error — the account may be exactly where it should be, gone —
    # and a denied describe says nothing either way. The list is a different
    # permission and answers plainly: the email is the account being there, and
    # nothing at all is the account being gone.
    account_presence
    case "$ACCOUNT_STATE" in
    present)
      bad="$bad the service account $SA_EMAIL is still present (the account list answers its email; delete it and its bindings by hand with: gcloud iam service-accounts delete $SA_EMAIL --project=$P --quiet)"
      ;;
    unknown)
      unknown="$unknown the service account $SA_EMAIL (its presence could not be read back: the account list did not answer: $(gcloud_said "$ACCOUNT_SAID"))"
      ;;
    esac
  fi
  if [ -n "$bad" ] || [ -n "$unknown" ]; then
    fact restore FAIL "this check's Restore could not confirm that it deleted everything.${bad:+ Still there:$bad.}${unknown:+ Not readable, so not confirmed:$unknown.} Do this by hand before running any other check on this bucket: the four seeded prefixes are under the slug $SLUG, the one object this check put under the year level is $YEAR_OBJ (delete that object, NEVER the prefix — the owner's own reports are under reports/$YEAR/), and the account is $SA_EMAIL, holding a conditioned objectViewer on runs/ and a conditioned objectUser on reports/. Whatever is not named here was deleted"
    return 0
  fi
  # The PASS row says only what was READ: an account this run made is listed and
  # its policy read above (a read that failed is a FAILed row, not this one),
  # while a run that never got as far as an account has no binding and no policy
  # clause of its own to read back, and saying otherwise is the claim this row
  # exists to stop being a claim.
  local read_back
  if [ "$ACCOUNT_MADE" = yes ]; then
    read_back=", and all four prefixes, the year object, the bucket policy and the account were read back: the policy no longer names the account, and the account is gone (confirmed by list)"
  else
    read_back=", and all four prefixes and the year object were read back (this run never made an account, so it left no binding and no policy clause of its own behind)"
  fi
  fact restore PASS "this check's own four prefixes (runs/$SLUG/, reports/$SLUG/, tokens/$SLUG/, cache/$SLUG/), the one object it seeded under the year level ($YEAR_OBJ), its two conditioned bindings and its service account $SA_EMAIL are gone${read_back}"
}

# ------------------------------------------------------------------ the guards
# guard_belong: the installation named `belong` is the owner's own, and this
# check grants IAM on a bucket and writes objects into it — so the name is
# refused in the project and in the bucket, before anything is created. It is a
# substring test on purpose: a project or bucket that merely contains the name is
# refused too, and the message says which one matched.
guard_belong() {
  local name
  for name in "$P" "$B"; do
    case "$(printf '%s' "$name" | tr '[:upper:]' '[:lower:]')" in
    *belong*)
      fact belong FAIL "'$name' names the owner's own installation: Check 340 creates an account, grants bucket IAM and writes five objects, and it is a SANDBOX check"
      stop "the name '$name' matches the installation 'belong', which this check must never touch"
      ;;
    esac
  done
  fact belong PASS "neither the project ($P) nor the bucket ($B) names the owner's own installation (nothing typed contains 'belong')"
}

# bucket_missing OUTPUT: whether gcloud's own words say the BUCKET is not there
# at all. It is not the same stop as a bucket this identity may not list: a
# bucket that does not exist is created — by the operator, never by this check —
# and one whose permission is refused is a matter of the name or of who is signed
# in. gcloud answers the first with a 404 on the bucket itself (`BucketNotFound`,
# "bucket does not exist"), which is what this reads; a 403 names a permission
# instead and does not match.
bucket_missing() {
  grep -qiE '404|bucket does not exist|no such bucket|BucketNotFound' <<<"$1"
}

# guard_bucket_reachable: the bucket is read back with YOUR identity first. A
# mistyped or unreadable bucket answers 403 to every step below, and a bucket-wide
# denial is not what this check measures — it would read as "the listing clause is
# refused" and the run would end with a verdict about a bucket that is not there.
guard_bucket_reachable() {
  local out why
  if ! out=$(trap exit ERR; gcloud storage ls --project="$P" "gs://$B/" 2>&1); then
    if bucket_missing "$out"; then
      # A bucket that is not there is its own stop, with its own answer: the
      # check grants IAM on the bucket it is given and creates none, so this is
      # the one failure the reader can fix on the spot — and the row says how.
      why="gs://$B/ does not exist: gcloud answers that the bucket is not there (gcloud's own words: $(gcloud_said "$out")). This check never creates the bucket — it grants IAM on it and writes five objects into it — so create it yourself on a SANDBOX project and run the check again: gcloud storage buckets create gs://$B --project=$P --location=us-central1 --uniform-bucket-level-access"
    else
      why="gs://$B/ is not listable by your own identity, so this check has nothing to measure: every reading below would be a refusal about a bucket that is not there rather than about the listing attribute (gcloud's own words: $(gcloud_said "$out")). Check the bucket name, and that you are signed in as an operator of $P"
    fi
    # The FAIL is recorded before the stop: this guard RAN and decided, and the
    # block's "not reached" row is reserved for a step that was never measured.
    # The row and the stop carry the same words, so a paste-back of the block
    # carries everything the stop said.
    fact bucket-reachable FAIL "$why"
    stop "$why"
  fi
  # IAM conditions, which both bindings below carry, are refused with a 412 on a
  # bucket that still has fine-grained object ACLs, and the run would stop only
  # after the account and the seeded objects were made. The attribute is read
  # here so that stop comes before anything is created.
  local ubla
  ubla=$(gcloud storage buckets describe "gs://$B" --project="$P" \
    --format="value(uniform_bucket_level_access)" 2>/dev/null || true)
  if [ "$ubla" = "False" ]; then
    why="gs://$B/ does not have uniform bucket-level access, and the two conditioned bindings this check grants are refused on such a bucket (HTTP 412). Nothing was created. Enable it on this SANDBOX bucket and run the check again: gcloud storage buckets update gs://$B --project=$P --uniform-bucket-level-access"
    fact bucket-reachable FAIL "$why"
    stop "$why"
  fi
  fact bucket-reachable PASS "gs://$B/ is there and listable by your own identity, so every reading below is about the throwaway account and not about a bucket that cannot be reached ($(printf '%s' "$out" | grep -c . || true) entries at the root)"
}

# account_presence: whether the throwaway account is there, decided by the LIST
# and never by a describe. IAM answers a describe — and a delete — of a service
# account that is NOT there with PERMISSION_DENIED, "denied on resource (or it
# may not exist)", even to a project owner, so neither answer means "absent" or
# "present": on this check's first run (2026-11-07) the Restore's describe was
# denied because the account it had just deleted was gone, and the run reported
# it could not confirm the deletion of an account that was not there. The list is
# a different permission and its answer is unambiguous — the email it prints
# means present, no output at all means gone — so it is the one call presence is
# read from. A list that does not ANSWER is neither, and the caller has to say so
# rather than pick one; ACCOUNT_STATE carries that and ACCOUNT_SAID its words —
# and ACCOUNT_SAID is the call's STDERR, which is never an answer: see below.
ACCOUNT_STATE=""
ACCOUNT_SAID=""
account_presence() {
  local out status=0 err="$SCRATCH/account-list-error"
  ACCOUNT_STATE=""
  ACCOUNT_SAID=""
  out=$(trap exit ERR; gcloud iam service-accounts list --project="$P" \
    --filter="email=$SA_EMAIL" --format="value(email)" 2>"$err") || status=$?
  ACCOUNT_SAID=$(cat "$err" 2>/dev/null || true)
  if [ "$status" -ne 0 ]; then
    ACCOUNT_STATE=unknown
    return 0
  fi
  # The ANSWER is stdout, and only a line that IS the email means present. stderr
  # is read separately, into ACCOUNT_SAID, and never as an answer: gcloud writes
  # its own messages there — the impersonation warning of a configured
  # `auth/impersonate_service_account`, a config or update notice — and a list
  # whose stderr was merged in would read one of those lines as the email. That
  # reports a free name as taken (the guard stops and the check never runs) and a
  # deleted account as still there (the Restore's row says it failed to delete
  # what it deleted), which are the two wrong answers this function exists to
  # prevent. A listing filtered on this email can only answer this email, so
  # stdout without it is the account being gone.
  # A here-string rather than a pipe: `grep -q` exits at the first match, and a
  # printer still writing would then die of SIGPIPE — which `pipefail` would turn
  # into a failed test and read as the account being gone.
  if grep -qixF -- "$SA_EMAIL" <<<"$out"; then
    ACCOUNT_STATE=present
  else
    ACCOUNT_STATE=gone
  fi
}

guard_account_absent() {
  account_presence
  case "$ACCOUNT_STATE" in
  present)
    fact account FAIL "the name this run drew, $SA_EMAIL, is already taken in $P (the account list answers its email): Check 340 never adopts an account it did not create, so it stops rather than reading an account whose grants are somebody else's. Delete that account and its bindings, or run the check again, which picks a fresh name"
    stop "$SA_EMAIL already exists in $P. Check 340 never adopts an account it did not create: delete it and its bindings, or run the check again, which picks a fresh name"
    ;;
  unknown)
    # A list that did not answer is a could-not-tell about the NAME, and the run
    # stops before it creates anything: adopting a name whose holder nobody could
    # read is exactly what this guard exists to prevent.
    fact account FAIL "whether the name this run drew is free could not be decided: the account list of $P did not answer, so neither the account this run would make nor the grants it would carry can be read as its own (gcloud said: $(gcloud_said "$ACCOUNT_SAID")). Nothing was created"
    stop "the account list of $P did not answer, so whether $SA_EMAIL is free could not be told: nothing was created, and this is a could-not-tell rather than a reading about that name"
    ;;
  *)
    fact account PASS "the throwaway account $SA_EMAIL is absent from $P (the account list answers no email for it), so the one this run makes is its own"
    ;;
  esac
}

# ------------------------------------------------------------- the definitions
# The two clause kinds, byte for byte the shapes R12 writes. `clause_read` is
# `gcp.projectBucketPrefixClause`'s expression (internal/backend/gcp/names.go),
# and `clause_list` is the listing half whose value form this check settles:
# `startsWith("<list prefix>")` over the request attribute, with the empty-string
# default the `api.getAttribute` call needs for a request that carries no
# attribute at all.
clause_read() { printf 'resource.name.startsWith("projects/_/buckets/%s/objects/%s/")' "$B" "$1"; }
clause_list() {
  printf "api.getAttribute('storage.googleapis.com/objectListPrefix', '').startsWith(\"%s\")" "$1"
}

# The one form of `<list prefix>` this check still reads: the request's own
# RELATIVE prefix, which the third live run (2026-11-13) settled. It is a
# function so that the value is spelled in one place and never hand-typed into an
# expression.
relative_prefix() { printf '%s/' "$1"; }

# condition_json FILE EXPRESSION TITLE — the condition as the JSON
# `--condition-from-file` reads. A file rather than `--condition KEY=VALUE`
# because the listing clause carries a comma inside `api.getAttribute(name, '')`
# and gcloud splits a KEY=VALUE list on commas (its documented way out is a
# custom delimiter, which a file makes unnecessary). The expression keeps the
# product's own double-quoted bytes, escaped into the JSON here rather than
# switched to single quotes.
condition_json() {
  local file=$1 expression=$2 title=$3 escaped
  escaped=$(printf '%s' "$expression" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g')
  printf '{"title": "%s", "expression": "%s"}\n' "$title" "$escaped" >"$file"
}

# grant_bindings — R12's two conditioned bindings for the throwaway account, one
# per prefix, never one binding carrying two prefixes: the objectViewer on `runs/`
# carries the read clause and the listing clause, and so does the objectUser on
# `reports/`, and in each the two clause kinds are joined by `||`. A conjunction
# matches nothing — a `get` carries no `objectListPrefix` and a `list` names no
# object — which is why a `&&` shape fails every request this check makes. Both
# listing clauses carry the RELATIVE prefix the third run settled.
grant_bindings() {
  local out
  condition_json "$COND_RUNS" "$(clause_read runs) || $(clause_list "$(relative_prefix runs)")" "fugaro-chk340-runs"
  condition_json "$COND_REPORTS" "$(clause_read reports) || $(clause_list "$(relative_prefix reports)")" "fugaro-chk340-reports"
  say "granting roles/storage.objectViewer on runs/ and roles/storage.objectUser on reports/, each with its own listing clause"
  # Recorded BEFORE the first grant: a first binding that landed and a second
  # that did not still leaves a binding of this run's on the bucket, and the
  # Restore has to remove it. Setting this after both calls would leave exactly
  # that case behind.
  BINDINGS_GRANTED=yes
  # A grant that is REFUSED is a could-not-tell and never a verdict: the run has
  # measured nothing about the attribute, and every reading below it would be a
  # refusal for a reason that is not the listing clause. It stops here, by name,
  # and the Restore still runs from the exit trap. Each call's own output is
  # captured rather than streamed, so the `aborted` row carries gcloud's whole
  # message and not a pointer to a line the paste-back of the block leaves behind.
  if ! out=$(trap exit ERR; gcloud storage buckets add-iam-policy-binding "gs://$B" --project="$P" \
    --member="serviceAccount:$SA_EMAIL" --role=roles/storage.objectViewer \
    --condition-from-file="$COND_RUNS" 2>&1); then
    stop "the bucket refused the roles/storage.objectViewer binding on the runs/ prefix (gcloud said: $(gcloud_said "$out")), so nothing below it was measured: the account has no grant to read with, and a refusal recorded under it would say nothing about the listing attribute"
  fi
  printf '%s\n' "$out" >&2
  if ! out=$(trap exit ERR; gcloud storage buckets add-iam-policy-binding "gs://$B" --project="$P" \
    --member="serviceAccount:$SA_EMAIL" --role=roles/storage.objectUser \
    --condition-from-file="$COND_REPORTS" 2>&1); then
    stop "the bucket refused the roles/storage.objectUser binding on the reports/ prefix (gcloud said: $(gcloud_said "$out")), so nothing below it was measured: the account has no grant to read with, and a refusal recorded under it would say nothing about the listing attribute"
  fi
  printf '%s\n' "$out" >&2
}

# remove_bindings: both of them, and whichever condition they carry. A REFUSED
# removal is a stop and not a `|| true`: a binding still on the bucket is a grant
# that outlives the run, and a teardown that failed silently is exactly the thing
# this check must not leave behind. It stops as could-not-tell and leaves
# BINDINGS_GRANTED set, so the trap's Restore retries and reads the bucket policy
# back into its own FAIL row.
remove_bindings() {
  local role out
  for role in roles/storage.objectViewer roles/storage.objectUser; do
    if ! out=$(trap exit ERR; gcloud storage buckets remove-iam-policy-binding "gs://$B" --project="$P" \
      --member="serviceAccount:$SA_EMAIL" --role="$role" --all 2>&1); then
      stop "the bucket refused to remove the $role binding this run granted (gcloud said: $(gcloud_said "$out")), so a conditioned grant of this check's is still on the bucket. The Restore below tries again and reads the bucket policy back"
    fi
    printf '%s\n' "$out" >&2
  done
  BINDINGS_GRANTED=no
}

# ------------------------------------------------------------- the criteria
# Every read below is made by IMPERSONATING the throwaway account, so what it
# answers is that account's reach and never yours.

LAST_ERROR=""
LIST_OUT=""
list_as_sa() { # list_as_sa URL — the recursive listing, as the account
  gcloud storage ls --recursive --project="$P" \
    --impersonate-service-account="$SA_EMAIL" "$1" 2>&1
}

# cat_as_sa URL — the object's bytes go to /dev/null (the seeded marker is this
# check's own, and nothing a grant reads is worth printing anyway) while gcloud's
# own words reach the caller, which is what must_refuse records, and the exit
# status is gcloud's.
cat_as_sa() {
  gcloud storage cat --project="$P" \
    --impersonate-service-account="$SA_EMAIL" "$1" >/dev/null
}

# poll_list URL: the listing, retried for up to PROPAGATION_SECONDS. A grant that
# has not taken effect yet answers 403, and a 403 read as a refusal would fail
# the form that is really the right one — so a listing that MUST succeed is
# waited for. The listing is left in LIST_OUT on success and the last refusal's
# own words in LAST_ERROR, both in the CALLER's shell: this is never called
# through `$( )`, because a command substitution runs in a subshell and an
# assignment made in one dies with it — which is how a FAIL whose detail is
# supposed to quote gcloud ends up quoting nothing.
poll_list() {
  local url=$1 out deadline
  LIST_OUT=""
  LAST_ERROR=""
  deadline=$((SECONDS + PROPAGATION_SECONDS))
  while :; do
    if out=$(trap exit ERR; list_as_sa "$url"); then
      LIST_OUT=$out
      return 0
    fi
    LAST_ERROR=$out
    if [ "$SECONDS" -ge "$deadline" ]; then return 1; fi
    sleep "$POLL_SECONDS"
  done
}

# poll_read URL: the read half of the same grant, waited for the same way. It has
# to be waited for as well: the read clause and the listing clause ride the same
# fresh binding, and a read refused because the grant has not arrived yet is the
# same wrong answer a listing refused too early would be.
poll_read() {
  local url=$1 err="$SCRATCH/last-error" deadline
  LAST_ERROR=""
  deadline=$((SECONDS + PROPAGATION_SECONDS))
  while :; do
    if cat_as_sa "$url" 2>"$err"; then
      return 0
    fi
    LAST_ERROR=$(cat "$err" 2>/dev/null || true)
    if [ "$SECONDS" -ge "$deadline" ]; then return 1; fi
    sleep "$POLL_SECONDS"
  done
}

# The two permissions a refusal of a prefixed listing may name: the List request
# itself, and the object request gcloud makes first when a plain prefix is
# resolved before it is listed. The `tokens/` READ criterion accepts either
# because the read IS the object request; the two LISTING criteria accept only
# the first, and read the second as the probe — see must_refuse.
PREFIX_LISTING_REFUSALS="storage.objects.get storage.objects.list"

# gcloud_said OUTPUT: what a failed call's own words are, as the ONE line a FACT
# row can carry. Every call this check makes as the throwaway account opens with
# gcloud's impersonation WARNING, and a warning is never the reason a call
# failed: quoting the first line WITHOUT dropping it is what this check's first
# run (2026-11-07) did, and it is why the real error behind a refused `reports/`
# listing was nowhere in the row and the failure could not be read. Every other
# line is kept — a gcloud failure runs past its first line often enough that the
# reason is usually not in the first one — joined with `; ` so the block keeps its
# one-line-per-fact shape, and the whole is bounded, because one long message
# must not swallow the block it is quoted into.
GCLOUD_SAID_CHARS=600
gcloud_said() {
  local said
  said=$(printf '%s\n' "$1" | awk '
    /^[[:space:]]*WARNING:/ { next }
    /^[[:space:]]*$/ { next }
    { if (out != "") out = out "; "; out = out $0 }
    END { print out }')
  if [ "${#said}" -gt "$GCLOUD_SAID_CHARS" ]; then
    said="${said:0:$GCLOUD_SAID_CHARS} … (cut at ${GCLOUD_SAID_CHARS} characters)"
  fi
  # A call that printed nothing but its own warnings still has to be quotable: an
  # empty quote beside `gcloud said:` is a row that recorded no reason at all.
  [ -n "$said" ] || said="(gcloud printed nothing but its own warnings)"
  printf '%s' "$said"
}

# missing_permission REFUSAL — the storage permissions gcloud's own refusal
# names, when it names any. It is here because a refusal that names something
# OTHER than the permission the criterion's missing clause would have carried is
# not this check's answer: an account holding the two conditioned object roles
# holds no bucket-level permission, so a command that asks for one is refused
# whatever the listing clause says, and that reading must not be taken for "this
# form does not work".
missing_permission() {
  printf '%s' "$1" | grep -oE 'storage\.[a-zA-Z.]+' | sort -u | tr '\n' ' ' || true
}

# permission_words "PERM[ PERM...]": the permissions as one English clause, for
# the rows and the stop messages — "storage.objects.list", or "storage.objects.get
# or storage.objects.list" where a criterion accepts either.
permission_words() {
  local out="" perm
  for perm in $1; do
    if [ -z "$out" ]; then out=$perm; else out="$out or $perm"; fi
  done
  printf '%s' "$out"
}

# other_bucket_named OUTPUT: whether a failure's own words put its denial on a
# bucket other than this check's. A refusal is only this criterion's when it is
# about a resource inside THIS bucket — and the account is the call's own, since
# every reading below is made impersonating the throwaway account against a URL
# that names no other bucket. A message naming another bucket is a denial about
# something else, and taking it for this criterion's refusal would record a
# criterion nobody observed. gcloud spells the resource both ways — the URL it was
# handed (`gs://<bucket>/…`) and IAM's own path
# (`//storage.googleapis.com/projects/_/buckets/<bucket>/objects/…`) — so both
# shapes are read. A message that names no bucket names no other one.
#
# What the split leaves after the name is not part of it: gcloud quotes the
# resource in some of its own sentences — IAM's bucket-level denial reads
# `denied on resource (e.g. 'projects/_/buckets/<bucket>')` — so the token is cut
# at the first character a bucket name cannot carry. Without that cut this
# check's OWN bucket extracts as `<bucket>')`, which is a different string, and
# the guard would stop the run on a denial about this very bucket.
other_bucket_named() {
  local names name
  names=$(printf '%s\n' "$1" |
    grep -oE 'gs://[^/[:space:]]+|buckets/[^/[:space:]]+' |
    sed -e 's|^gs://||' -e 's|^buckets/||' -e 's/[^A-Za-z0-9._-].*$//' | sort -u || true)
  for name in $names; do
    [ "$name" = "$B" ] || return 0
  done
  return 1
}

# policy_names_binding MEMBER ROLE: whether the bucket policy names a binding for
# MEMBER under ROLE, read out of gcloud's own YAML for the policy — one binding
# per line beginning `- `, its `members` and its `role` under it, and a binding
# that carries a condition putting `condition:` first. The member and the role
# have to be in the SAME block: a mention of the account somewhere in the policy
# is not the binding this asks about.
policy_names_binding() { # member role
  awk -v member="$1" -v role="$2" '
    /^- / { if (m && r) found = 1; m = 0; r = 0; next }
    { if (index($0, member)) m = 1
      if ($0 ~ ("^[[:space:]]*role:[[:space:]]*" role "[[:space:]]*$")) r = 1 }
    END { if (m && r) found = 1; exit (found ? 0 : 1) }
  '
}

# reports_binding_state: whether R12's reports binding for the throwaway account
# is in the bucket policy AT THIS MOMENT, read back with YOUR OWN identity. It is
# what tells two very different failures apart: a listing clause that does not
# match the request (the grant is there and this form's string is the wrong one)
# and a binding that never landed (nothing about the clause was measured at all).
# A policy that cannot be read is neither, and is recorded as neither.
REPORTS_BINDING=""
REPORTS_BINDING_SAID=""
reports_binding_state() {
  local out status=0 err="$SCRATCH/policy-read-error"
  REPORTS_BINDING=""
  REPORTS_BINDING_SAID=""
  out=$(trap exit ERR; gcloud storage buckets get-iam-policy "gs://$B" --project="$P" 2>"$err") || status=$?
  REPORTS_BINDING_SAID=$(cat "$err" 2>/dev/null || true)
  if [ "$status" -ne 0 ]; then
    REPORTS_BINDING=unknown
    return 0
  fi
  # The policy is read out of stdout alone: stderr is gcloud's own messages, and
  # a line of them merged into the YAML would be parsed as if it were part of the
  # policy — the same reason account_presence keeps them apart. REPORTS_BINDING_SAID
  # carries them, so a refusal is still quoted in full when the read fails.
  if printf '%s\n' "$out" | policy_names_binding "serviceAccount:$SA_EMAIL" roles/storage.objectUser; then
    REPORTS_BINDING=present
  else
    REPORTS_BINDING=absent
  fi
}

# must_list KEY POLICY_ROLE WANT URL [WANT URL...]: the listing half of the grant,
# read at every URL the criterion asks for and only holding when EVERY one of them
# listed AND the listing names the object this check seeded under exactly that
# prefix. A prefix that lists but does not name its own seeded object is not the
# reading the reports job needs — the job lists a prefix to find the records under
# it — so the object is the criterion, and a listing of some other prefix that
# happens to succeed is not.
#
# Each URL carries its own WANT, because the reports criterion asks prefixes at
# three depths (`reports/<slug>/`, `reports/<slug>/<YYYY>/` and `reports/<YYYY>/`)
# and no single string is under all three. Each answer goes into the row's detail:
# a clause that covers the slug level and not the year level has to be readable as
# exactly that, not folded into one FAIL that says nothing about which of the four
# the clause failed to match.
#
# POLICY_ROLE is the role whose binding the row has to say was or was not in the
# bucket policy at that moment — given for the `reports/` criterion alone, and
# empty for the others; see reports_binding_state.
must_list() { # must_list KEY POLICY_ROLE WANT URL [WANT URL...]
  local key=$1 policy_role=$2 want url named extra="" policy="" answers="" listed="" subject="the listing" failed=no
  shift 2
  while [ $# -gt 0 ]; do
    want=$1
    url=$2
    shift 2
    if poll_list "$url"; then
      case "$LIST_OUT" in
      *"$want"*)
        answers="${answers}${answers:+; }$url listed and names $want"
        listed="${listed}${listed:+ and }$url"
        ;;
      *)
        answers="${answers}${answers:+; }$url listed but does not name $want (it answered: $(gcloud_said "$LIST_OUT"))"
        failed=yes
        ;;
      esac
      continue
    fi
    # Only a refusal naming the permission the clause would have carried says
    # anything about this form; a denial of another kind is flagged here, and the
    # same reading stops the criteria that must be refused (see must_refuse).
    named=$(missing_permission "$LAST_ERROR")
    case "$named" in
    "" | *storage.objects.list*) ;;
    *) extra=" — NOTE: the refusal of $url names ${named}and not storage.objects.list, so this listing was refused for a reason other than the clause this check settles: read it before taking it as 'this clause does not work'" ;;
    esac
    answers="${answers}${answers:+; }$url was refused within ${PROPAGATION_SECONDS}s (gcloud said: $(gcloud_said "$LAST_ERROR"))"
    failed=yes
  done
  if [ "$failed" = no ]; then
    case "$listed" in *" and "*) subject="every one of those listings" ;; esac
    fact "$key" PASS "the account listed $listed and $subject names the object this check seeded under it, so the listing clause covers the prefixes the reports job lists"
    return 0
  fi
  if [ -n "$policy_role" ]; then
    reports_binding_state
    case "$REPORTS_BINDING" in
    present) policy=" — the bucket policy was read back with your own identity at that moment and it DOES name the reports binding ($policy_role for $SA_EMAIL), so this failure is the listing clause not matching the request and NOT a binding that never landed" ;;
    absent) policy=" — the bucket policy was read back with your own identity at that moment and it does NOT name the reports binding ($policy_role for $SA_EMAIL): the grant was accepted and never landed, so this failure says nothing about the listing clause, and no string for R12 can be read from it" ;;
    unknown) policy=" — the bucket policy could not be read back with your own identity, so whether the reports binding was there at that moment is not known (gcloud said: $(gcloud_said "$REPORTS_BINDING_SAID"))" ;;
    esac
  fi
  CRITERIA_FAILED=yes
  fact "$key" FAIL "the account could not list every prefix this criterion asks for and name the object seeded under each, and every answer is its own: ${answers} — the prefix is not covered by this listing clause, or the grant had not taken effect within ${PROPAGATION_SECONDS}s${extra}${policy}"
  return 1
}

# must_read KEY URL: the read half of the same grant, and it is retried too.
must_read() {
  local key=$1 url=$2 named extra=""
  if poll_read "$url"; then
    fact "$key" PASS "the account read $url, so this resource.name clause covers the reads the reports job makes"
    return 0
  fi
  named=$(missing_permission "$LAST_ERROR")
  case "$named" in
  "" | *storage.objects.get*) ;;
  *) extra=" — NOTE: the refusal names ${named}and not storage.objects.get, so this read was refused for a reason other than the clause this check settles: read it before taking it as 'this clause does not work'" ;;
  esac
  CRITERIA_FAILED=yes
  fact "$key" FAIL "the account could not read $url within ${PROPAGATION_SECONDS}s, which its resource.name clause has to cover: the reports job reads the records it summarises, and a binding that cannot read an object is not the grant R12 is written against (gcloud said: $(gcloud_said "$LAST_ERROR"))${extra}"
  return 1
}

# must_refuse KEY WHAT "PERM[ PERM...]" PROBE_PERM CMD...: the four refusals. A
# refusal is the criterion, so a command that SUCCEEDS here is the failure — and
# its own words are what the detail carries, because a grant that is too wide has
# to say what it opened.
#
# A command that FAILS is not the reading yet: the failure has to BE the refusal,
# a denial naming a permission the missing clause could have carried, on a
# resource inside this check's bucket. A call that did not answer — a 5xx gcloud
# did not retry, an expired session, a killed request, a denial naming another
# permission or another bucket's resource — says nothing about the clause, and
# recording it as "refused" would report a criterion that held when it was never
# observed. Those stop the run instead, which is the same reading the wait between
# the earlier reading gives a listing that did not answer.
#
# PROBE_PERM is the permission gcloud asks for when it resolves a prefix as an
# OBJECT before it lists it, and it is what keeps the two prefixed LISTINGS
# honest. Those two are asked with a wildcard so that the List request goes out —
# `ls gs://B/tokens/` names a prefix, gcloud reads `tokens/` as an object first,
# and since the read clause never covers `tokens/` that object request is refused
# whatever the listing clause says, leaving the List request unsent (the reading
# this check's second live run, 2026-11-07, died on). `gs://B/tokens/*` names a
# pattern, so gcloud goes straight to listing with prefix `tokens/`, which is the
# request the H3 veto is about. A denial naming the probe permission anyway says
# the List request still did not go out, and then nothing about the listing
# clause can be read from the call: accepting that name as the criterion would
# record a PASS on a listing that was never requested — the row would hold
# whatever the listing clause allows, including a clause wider than R12's two
# prefixes, which is the one thing these two rows exist to catch. So a denial
# naming the probe permission AND NOTHING ELSE is recorded as INFO — not observed
# — and FAILS the check: the run reads on to the end of its criteria and then ends
# exit 2 with no string for R12's builder, because a grant whose guard was never
# measured is not a grant R12 may land. The root listing and the `tokens/` read
# pass an empty PROBE_PERM: the root is one request (a listing of the bucket,
# which no prefix probe precedes), and the read IS the object request, so for it
# either name is the refusal itself.
#
# These are read after a listing that must succeed already did, so "refused" can
# never be the grant simply not being in effect yet: by this point the account has
# listed, with the same two bindings.
must_refuse() {
  local key=$1 what=$2 perms=$3 probe=$4 out named perm matched=""
  shift 4
  if out=$(trap exit ERR; "$@" 2>&1); then
    CRITERIA_FAILED=yes
    fact "$key" FAIL "$what was ALLOWED to the account, which is wider than R12's two prefixes: a grant that opens it is not the grant the reports job is written against (what came back: $(gcloud_said "$out"))"
    return 1
  fi
  named=$(missing_permission "$out")
  for perm in $perms; do
    case " $named " in *" $perm "*) matched=$perm ;; esac
  done
  if [ -z "$matched" ] && [ -n "$probe" ] && [ "$named" = "$probe " ]; then
    UNOBSERVED_ROWS="${UNOBSERVED_ROWS}${UNOBSERVED_ROWS:+, }${key}"
    fact "$key" INFO "not observed: $what was refused by a denial naming $probe and not $(permission_words "$perms") — a denial naming the object permission is the prefix PROBE gcloud makes before it sends a listing, and the URL this criterion lists is a wildcard precisely so that the List request goes out instead. Nothing about the listing CLAUSE can be read from what came back: whether the List request was ever sent cannot be told from it, and the clause's reach over this prefix is NOT measured. The row is neither a criterion that held nor one that failed, and it fails the check — a run that did not measure this pair cannot be an answer about R12's grant (gcloud said: $(gcloud_said "$out"))"
    return 1
  fi
  if [ -z "$matched" ]; then
    stop "$what could not be read as a refusal: the call failed without naming $(permission_words "$perms"), the permissions the clause this criterion is about would have carried, so it is a call that did not answer — an expired session, a 5xx gcloud did not retry, a killed request or a denial naming another permission all read like this, and none of them is a reading about this clause (gcloud said: $(gcloud_said "$out")). This criterion is neither PASSing nor failing here: nothing was measured, so run the check again"
  fi
  if other_bucket_named "$out"; then
    stop "$what could not be read as a refusal: the denial names a resource outside gs://$B, and this criterion is about this check's own bucket — a refusal about another bucket's object is a call about something else, and recording it as this criterion holding would report a reading nobody took of this bucket (gcloud said: $(gcloud_said "$out")). This criterion is neither PASSing nor failing here: nothing was measured, so run the check again"
  fi
  fact "$key" PASS "$what is refused to the account, and refused for the reason the criterion is about — the denial names $matched (gcloud: $(gcloud_said "$out"))"
  return 0
}

# ------------------------------------------------------------------- the steps
step_owner() {
  OWNER=$(gcloud auth list --filter=status:ACTIVE --format='value(account)' | head -1)
  if [ -z "$OWNER" ]; then
    stop "no active gcloud account, so there is nobody to give the impersonation grant to and nobody to impersonate as. Run 'gcloud auth login' first"
  fi
  say "your own account, which the impersonation grant is made to: $OWNER"
}

step_account() {
  say "creating the throwaway account $SA_EMAIL"
  gcloud iam service-accounts create "$SA_ID" --project="$P" \
    --display-name="Check 340 throwaway (safe to delete)" >&2
  ACCOUNT_MADE=yes
  # The impersonation grant goes to YOU on this account alone, and the Restore
  # removes it: an installation's own grants do not give operators TokenCreator on
  # an account, and this check impersonates nothing else.
  gcloud iam service-accounts add-iam-policy-binding "$SA_EMAIL" --project="$P" \
    --member="user:$OWNER" --role=roles/iam.serviceAccountTokenCreator >&2
  GRANT_MADE=yes
}

# step_seed: five small objects of this check's own, inside the four real
# prefixes and at the year level under reports/, written with YOUR identity. They
# are what makes the listings mean something — a listing of an empty prefix
# proves nothing — and each is named so that the Restore deletes exactly this
# run's slug and its own year object, never a bare year prefix.
step_seed() {
  printf '{"check": "340", "kind": "a seeded run record"}\n' >"$SCRATCH/runs.json"
  printf '# a seeded report\n' >"$SCRATCH/reports.md"
  printf 'chk340-token-marker\n' >"$SCRATCH/budget-token"
  printf 'chk340-cache-marker\n' >"$SCRATCH/cache-blob"
  # Recorded BEFORE the first copy: a copy that fails half way still leaves
  # objects the Restore has to remove, and it removes the four prefixes wholesale
  # and the year object by name.
  SEEDED=yes
  say "seeding five objects of this check's own under runs/, reports/ (at two depths), tokens/ and cache/"
  gcloud storage cp --project="$P" "$SCRATCH/runs.json" "gs://$B/$RUN_OBJ" >&2
  gcloud storage cp --project="$P" "$SCRATCH/reports.md" "gs://$B/$REPORT_OBJ" >&2
  gcloud storage cp --project="$P" "$SCRATCH/reports.md" "gs://$B/$YEAR_OBJ" >&2
  gcloud storage cp --project="$P" "$SCRATCH/budget-token" "gs://$B/$TOKEN_OBJ" >&2
  gcloud storage cp --project="$P" "$SCRATCH/cache-blob" "gs://$B/$CACHE_OBJ" >&2
  fact seed PASS "five objects of this check's own are in the bucket: gs://$B/$RUN_OBJ, gs://$B/$REPORT_OBJ, gs://$B/$YEAR_OBJ, gs://$B/$TOKEN_OBJ and gs://$B/$CACHE_OBJ. The Restore deletes the four slug prefixes and the year object BY NAME, so nothing else in the bucket is named — never the reports/$YEAR/ prefix, which holds the owner's own reports"
}

# bare_probe STATUS OUTPUT — one probe's answer as the phrase the diagnostic row
# carries. The two names it has to tell apart are the List request the criterion
# would be about and the object request gcloud makes when it resolves a prefix
# before listing it, which is why both are named here rather than one.
bare_probe() {
  local status=$1 out=$2 named perm perms=""
  if [ "$status" -eq 0 ]; then
    printf 'LISTED (%s)' "$(gcloud_said "$out")"
    return 0
  fi
  named=$(missing_permission "$out")
  for perm in storage.objects.get storage.objects.list; do
    case " $named " in *" $perm "*) perms="${perms}${perms:+ and }$perm" ;; esac
  done
  if [ -n "$perms" ]; then
    printf 'REFUSED, and the denial names %s (%s)' "$perms" "$(gcloud_said "$out")"
  else
    printf 'FAILED without naming storage.objects.get or storage.objects.list (%s)' "$(gcloud_said "$out")"
  fi
}

# reports_bare_api: the bare prefix asked the third way — a delimiter-style
# `objects.list` through the JSON API with the account's own access token. It is
# the one probe that can separate the two open explanations: `?prefix=reports/&
# delimiter=/` is exactly the request a delimiter listing makes, so a 200 here
# beside a gcloud refusal says gcloud's own call is what failed and not the
# clause, while a 403 naming storage.objects.list says the grant really does not
# reach the bare prefix and the third run's reading was the grant's.
#
# The access token is the ONE credential-shaped value this script ever touches,
# and it is never a value here: `gcloud auth print-access-token` writes it
# straight into a mode-0600 curl config file (umask 077 in a subshell), the
# Authorization header is appended into that same file, and the file is deleted
# before this returns — so the token is never in a variable, never on a command
# line, never in the block and never in a `bash -x` trace. `curl` is optional and
# is used by this probe alone: without it the row says the probe was not made and
# nothing else about the check changes.
reports_bare_api() {
  local url="https://storage.googleapis.com/storage/v1/b/$B/o?prefix=reports/&delimiter=/&maxResults=1"
  local cfg="$SCRATCH/curl-config" tokens="$SCRATCH/access-token" body="$SCRATCH/api-body" code
  if ! command -v curl >/dev/null 2>&1; then
    printf 'NOT ATTEMPTED: curl is not on PATH, and this probe is the only thing this check uses it for'
    return 0
  fi
  rm -f "$cfg" "$tokens"
  if ! (umask 077
    gcloud auth print-access-token --project="$P" --impersonate-service-account="$SA_EMAIL" \
      >"$tokens" 2>"$SCRATCH/token-error"); then
    printf 'NOT ATTEMPTED: the account could not be given an access token to make the call with (%s)' \
      "$(gcloud_said "$(cat "$SCRATCH/token-error" 2>/dev/null || true)")"
    return 0
  fi
  (
    umask 077
    printf 'url = "%s"\nheader = "Authorization: Bearer ' "$url" >"$cfg"
    tr -d '\n' <"$tokens" >>"$cfg"
    printf '"\n' >>"$cfg"
  )
  rm -f "$tokens"
  if ! code=$(trap exit ERR; curl --silent --show-error --config "$cfg" --output "$body" --write-out '%{http_code}' 2>&1); then
    code="the call itself failed: $(gcloud_said "$code")"
  fi
  rm -f "$cfg"
  case "$code" in
  200)
    printf 'ANSWERED 200: the JSON API DOES list the bare prefix with delimiter=/, so the grant reaches it and the gcloud answer beside this one is gcloud'"'"'s own call rather than the clause (%s)' \
      "$(gcloud_said "$(cat "$body" 2>/dev/null || true)")"
    ;;
  403)
    printf 'REFUSED with HTTP 403 — %s' "$(bare_probe 1 "$(cat "$body" 2>/dev/null || true)")"
    ;;
  *)
    printf 'answered HTTP %s (%s)' "$code" "$(gcloud_said "$(cat "$body" 2>/dev/null || true)")"
    ;;
  esac
}

# diagnose_reports_bare: the bare `reports/` prefix, asked three ways. It is a
# DIAGNOSTIC and never a criterion — the reports job does not list this prefix
# (its four are the ones this check's criteria hold), the third run's refusal of
# it is unexplained, and a row that gated on it would fail R12 on a request
# nobody makes. It runs only once a listing has already held, because before that
# a refusal here would be the fresh grant not being in effect and would say
# nothing about the clause.
diagnose_reports_bare() {
  local out status
  # `|| status=$?` rather than a bare assignment: a failing command substitution
  # in an assignment ends the shell under `set -e`, and a refusal here is this
  # row's own reading rather than an error.
  status=0
  out=$(trap exit ERR; list_as_sa "gs://$B/reports/") || status=$?
  REPORTS_BARE_PLAIN=$(bare_probe "$status" "$out")
  status=0
  out=$(trap exit ERR; list_as_sa "gs://$B/reports/*") || status=$?
  REPORTS_BARE_WILDCARD=$(bare_probe "$status" "$out")
  REPORTS_BARE_API=$(reports_bare_api)
  fact reports-bare-diagnostic INFO "DIAGNOSTIC ONLY: no criterion of this check is read from this row, it changes no PASS, no FAIL and no exit code. R12's design has the reports job list runs/<slug>/, reports/<slug>/, reports/<slug>/<YYYY>/ and reports/<YYYY>/ and NEVER this bare prefix, so the job does not need it (that set is the design's, not a reading of a built job: R11 does not exist in this tree yet). It is asked because the third live run (2026-11-13) was refused it — the denial named storage.objects.list — while the bucket policy read back with the owner's own identity showed the reports binding present, and that refusal is still unexplained: gcloud resolving the prefix as an object before listing it, a different request shape, and IAM propagation are all open. Asked three ways: (1) a plain ls gs://$B/reports/ — $REPORTS_BARE_PLAIN; (2) a wildcard ls gs://$B/reports/* — $REPORTS_BARE_WILDCARD; (3) a delimiter-style objects.list (prefix=reports/&delimiter=/) through the JSON API with this account's own access token — $REPORTS_BARE_API. Paste this row back: it is what the next revision of this check reads"
}

# step_criteria: grant R12's two conditioned bindings, read every criterion as the
# throwaway account, and take the bindings away again. The result is left in
# CRITERIA_OK and NOT in the exit status: this is called from an `if` NOWHERE,
# because a function called as a condition has `set -e` and the ERR trap switched
# off for its whole dynamic extent — and the two bindings it GRANTS are commands
# that must not be swallowed. A refused `add-iam-policy-binding` swallowed that way
# would leave every reading below refused for a reason that has nothing to do with
# the clause, and the run would then answer "R12's Terraform must NOT land" — the
# strongest claim this check can make — when it should say "I could not tell"
# (exit 2). The criteria calls below do handle their own status, so they are the
# only place where a failure is a reading rather than an error.
step_criteria() {
  local ok=yes held=no key
  CRITERIA_OK=no
  CRITERIA_FAILED=no
  UNOBSERVED_ROWS=""
  say "the listing clauses name \"$(relative_prefix runs)\" and \"$(relative_prefix reports)\""
  grant_bindings
  # Order matters: the four listings and the read that MUST succeed are polled,
  # and the four refusals come after, so a "refused" reading cannot be a grant that
  # has not arrived yet.
  if ! must_list lists-runs "" \
    "$RUN_OBJ" "gs://$B/runs/$SLUG/"; then ok=no; else held=yes; fi
  # The reports criterion is read at the three prefixes the reports job lists, and
  # it is the one row whose failure has two readings that look alike, so it carries
  # the role its own binding would have: see must_list.
  if ! must_list lists-reports roles/storage.objectUser \
    "$REPORT_OBJ" "gs://$B/reports/$SLUG/" \
    "$REPORT_OBJ" "gs://$B/reports/$SLUG/$YEAR/" \
    "$YEAR_OBJ" "gs://$B/reports/$YEAR/"; then ok=no; else held=yes; fi
  if ! must_read reads-runs "gs://$B/$RUN_OBJ"; then ok=no; else held=yes; fi
  if [ "$held" = yes ]; then
    # The root listing is the one the two prefixes must NOT reach: a listing of
    # `gs://$B/` carries an empty prefix (or the bucket's own path), and the
    # relative form may not match it. It is refused by storage.objects.list alone:
    # a root listing probes no object, so any other permission in the denial is a
    # refusal of another kind.
    if ! must_refuse root-refused "the root listing of gs://$B/" storage.objects.list "" \
      list_as_sa "gs://$B/"; then ok=no; fi
    # The read is an object request, so a denial naming either permission is the
    # refusal itself and there is no probe to tell it from — see must_refuse.
    if ! must_refuse tokens-read-refused "the read of the seeded tokens/ object gs://$B/$TOKEN_OBJ" \
      "$PREFIX_LISTING_REFUSALS" "" \
      cat_as_sa "gs://$B/$TOKEN_OBJ"; then ok=no; fi
    # These two are the listings of a prefix R12's grant must not reach, and the
    # URL is a WILDCARD on purpose: `ls gs://B/tokens/` is refused at the object
    # request gcloud makes before it lists — the read clause never covers
    # `tokens/` — so the List request this criterion is about would never be sent
    # and the row would say nothing about the listing clause. `gs://B/tokens/*`
    # is a pattern, so gcloud goes straight to listing with prefix `tokens/`, and
    # that request is the one the H3 veto is about. The LISTING permission is
    # then the only name that makes the row a criterion: a denial naming
    # storage.objects.get says the List request did not go out after all, and
    # that row fails the check rather than passing it — see must_refuse.
    if ! must_refuse tokens-list-refused "the listing of gs://$B/tokens/* (a wildcard, so the List request is the one that is sent)" \
      storage.objects.list storage.objects.get \
      list_as_sa "gs://$B/tokens/*"; then ok=no; fi
    if ! must_refuse cache-list-refused "the listing of gs://$B/cache/* (a wildcard, so the List request is the one that is sent)" \
      storage.objects.list storage.objects.get \
      list_as_sa "gs://$B/cache/*"; then ok=no; fi
    diagnose_reports_bare
  else
    # Nothing held, so the grant is either not in effect or not the grant this
    # check describes — and a "refused" read now would be the former read as the
    # latter. The four rows are recorded as not read rather than as passes, which
    # is what keeps "the grant is narrow" an observation and not an assumption.
    for key in root-refused tokens-read-refused tokens-list-refused cache-list-refused; do
      fact "$key" INFO "not read: no listing and not the read held, so a refusal here could be the fresh grant not being in effect yet rather than the clause refusing it — the criterion's own failure is the reading, and this row is not one"
    done
    fact reports-bare-diagnostic INFO "not read: no listing and not the read held, so the grant this row would be read under was not in effect and an answer here would be about that rather than about the bare prefix — the criterion's own failure is the reading, and this row is not one"
  fi
  remove_bindings
  if [ "$ok" = yes ]; then CRITERIA_OK=yes; fi
  return 0
}

# step_verdict: the answer, in one row and one line. Everything R12's builder
# needs is the string the relative form's clauses must carry; it is printed above
# the block as well, so a paste-back carries it even to a reader who skims the
# facts.
step_verdict() {
  # A run that did not reach CRITERIA_OK did so in one of two ways, and they are
  # different readings: a criterion FAILED (a reading about the clause), or a row
  # could not be READ at all (no reading taken). The second is why a run whose
  # every readable criterion held is still not an answer: the two prefixed
  # listings guard the H3 veto, and a run that never measured them must not hand
  # R12 its string — see the UNREAD branch below.
  local UNREAD_ROWS=""
  if [ -n "$UNOBSERVED_ROWS" ] && [ "$CRITERIA_FAILED" = no ]; then
    UNREAD_ROWS=$UNOBSERVED_ROWS
  fi
  case "$CRITERIA_OK" in
  yes)
    ANSWER="runs/ on the runs binding and reports/ on the reports binding (the request's own prefix, not the bucket's object path)"
    fact list-prefix PASS "every criterion held under the relative form, so the attribute carries the request's own prefix: R12's builder must pass \"runs/\" for the runs binding and \"reports/\" for the reports binding, each in api.getAttribute('storage.googleapis.com/objectListPrefix', '').startsWith(\"<prefix>/\")"
    ;;
  *)
    if [ -n "$UNREAD_ROWS" ]; then
      # Not exit 0 and not the E4 row either: every criterion that could be read
      # held, but the pair that guards R12's two prefixes was not read, and a
      # check whose whole reason to run before R12 is that guard cannot hand over
      # a string off half a reading.
      fact list-prefix INFO "not settled: every criterion of this run that could be read held, but the two listings that guard R12's two prefixes could not be read — ${UNREAD_ROWS} came back as a denial naming the object permission, which is the request gcloud makes before it ever sends a List, so the listing clause's reach over tokens/ and cache/ is NOT measured by this run. R12's two prefixes are the whole point of the guard (the H3 veto), so this run answers it for neither clause and hands no string over"
      stop "the tokens/ and cache/ listings could not be read (${UNREAD_ROWS}), so this run is a could-not-tell about the guard R12's two prefixes exist for — nothing measured it, and R12's Terraform must NOT land on this reading. The block above still carries every row of this run, including the bare-reports/ diagnostic; paste it back, and run the check again. If it repeats, the rows say why: a wildcard listing refused by a denial naming storage.objects.get means gcloud refused before the List request, and no reading of the listing clause can be had this way"
    fi
    fact list-prefix FAIL "the listings did not hold: the account could not list runs/$SLUG/, or the three reports prefixes the reports job lists (reports/$SLUG/, reports/$SLUG/$YEAR/ and reports/$YEAR/) and name the object seeded under each, or read a runs/ object. The root listing and the tokens/ and cache/ listings carry their own answer in their own rows above — a row that says NOT OBSERVED is not one of them, and a row that was ALLOWED is a failure of the grant being too wide. R12's Terraform must NOT land on this reading — the plan stops and asks the owner (ruling E4) — and the bucket-wide objectViewer a listing would otherwise need is deliberately not planned here, because it would also read tokens/ and cache/. Read the rows above: a listing that failed only after ${PROPAGATION_SECONDS}s of retries says the attribute does not carry the relative prefix, and a refusal that was ALLOWED says the grant is wider than R12's two prefixes. The bare-reports/ row is a DIAGNOSTIC and is not part of this verdict"
    ;;
  esac
  REACHED_END=yes
  if [ -n "$ANSWER" ]; then
    owner "the <list prefix> R12 must use: $ANSWER"
  else
    owner "no string for R12: the block's rows say which criterion failed and which of them this run could not read at all"
  fi
  case "$ANSWER" in
  "") exit 1 ;;
  *) exit 0 ;;
  esac
}

# print_plan: every command a real run would make, in order, and its Restore's.
# Printed by --dry-run INSTEAD of running anything: this check's own test pins
# that a dry run makes no gcloud call at all, so the plan names the shape of each
# command and never evaluates one.
print_plan() {
  say "dry run: NOTHING below was run. A real run would run, in this order:"
  say "  [network, reads] gcloud storage ls --project=$P gs://$B/ — the bucket, with YOUR identity (a bucket that is not there is a stop whose row and message name the command to create it — this check creates no bucket — and a bucket this identity cannot list is a stop too)"
  say "  [network, reads] gcloud iam service-accounts list --project=$P --filter=email=<the account this run drew> --format=value(email) — the account guard, and again in the Restore: presence is read from THIS and never from a describe, which IAM answers with PERMISSION_DENIED for an account that is not there"
  say "  [network, writes] gcloud iam service-accounts create ${SA_ID%????}XXXX --project=$P --display-name='Check 340 throwaway (safe to delete)' — the suffix is drawn per run"
  say "  [network, writes] gcloud iam service-accounts add-iam-policy-binding $SA_EMAIL --project=$P --member=user:<you> --role=roles/iam.serviceAccountTokenCreator"
  say "  [local, writes] the three seeded files in \$SCRATCH (the reports file is copied twice, to the slug level and to the year level)"
  say "  [network, writes] gcloud storage cp --project=$P <file> gs://$B/$RUN_OBJ, and the same for gs://$B/$REPORT_OBJ, gs://$B/$YEAR_OBJ (the one object of this check's own under the year level), gs://$B/$TOKEN_OBJ and gs://$B/$CACHE_OBJ"
  say "  [network, writes] the two JSON condition files, then"
  say "      gcloud storage buckets add-iam-policy-binding gs://$B --project=$P --member=serviceAccount:$SA_EMAIL --role=roles/storage.objectViewer --condition-from-file=<the runs/ condition>"
  say "      gcloud storage buckets add-iam-policy-binding gs://$B --project=$P --member=serviceAccount:$SA_EMAIL --role=roles/storage.objectUser --condition-from-file=<the reports/ condition>"
  say "    the first carrying $(clause_read runs) || $(clause_list "runs/") and the second $(clause_read reports) || $(clause_list "reports/") — the RELATIVE form the third live run (2026-11-13) settled, and the only form this check reads"
  say "  [network, reads, as the account] gcloud storage ls --recursive --impersonate-service-account=$SA_EMAIL --project=$P at gs://$B/runs/$SLUG/, gs://$B/reports/$SLUG/, gs://$B/reports/$SLUG/$YEAR/ and gs://$B/reports/$YEAR/ (each must list AND the listing must name the object seeded under exactly that prefix; retried for up to ${PROPAGATION_SECONDS}s for the grant to take effect, and each URL's own answer goes into the row); gcloud storage cat of the seeded runs/ object (must read, and retried the same way); then, only if one of those held, the four refusals: ls gs://$B/, cat the seeded tokens/ object, ls gs://$B/tokens/* and ls gs://$B/cache/* (each has to be REFUSED, and refused by a denial for this account about a resource inside this bucket naming a permission the clause it is about would carry — storage.objects.list for the root listing, either permission for the tokens/ read, and storage.objects.list for the two listings, which are asked with a WILDCARD so gcloud sends the List request instead of refusing the prefix at the object request it makes first; a denial naming storage.objects.get on one of those two is that object request, so the row is recorded NOT OBSERVED and FAILS the check — a run that did not measure the pair that guards R12's two prefixes ends exit 2 and hands R12 no string; a call that did not answer, or a denial naming another permission or another bucket, stops the run instead of counting as one of them)"
  say "  [network, reads, with YOUR identity] whenever the reports criterion fails: gcloud storage buckets get-iam-policy gs://$B --project=$P, to say whether the reports binding ($SA_EMAIL under roles/storage.objectUser) was in the bucket policy at that moment — a clause that does not match the request and a binding that never landed are two different failures and the row has to say which one it is"
  say "  [network, reads, as the account, DIAGNOSTIC ONLY] the bare reports/ prefix asked three ways, none of which can fail the check: ls gs://$B/reports/, ls gs://$B/reports/*, and — if curl is on PATH — a delimiter-style objects.list (prefix=reports/&delimiter=/) through the JSON API at https://storage.googleapis.com/storage/v1/b/$B/o with this account's own access token, which gcloud auth print-access-token writes straight into a mode-0600 curl --config file that is deleted again before the row is written"
  say "  [network, writes] gcloud storage buckets remove-iam-policy-binding ... --all for both roles, once the criteria are read and again in the Restore"
  say "and its Restore (also from the exit trap) would run:"
  say "  [network, deletes] gcloud storage rm -r --project=$P gs://$B/runs/$SLUG/ gs://$B/reports/$SLUG/ gs://$B/tokens/$SLUG/ gs://$B/cache/$SLUG/ gs://$B/$YEAR_OBJ — the year object goes BY NAME: reports/$YEAR/ holds the owner's own reports and a prefix delete there would take them"
  say "  [network, deletes] gcloud storage buckets remove-iam-policy-binding gs://$B --member=serviceAccount:$SA_EMAIL --role=roles/storage.objectViewer --all, and the same for roles/storage.objectUser"
  say "  [network, deletes] gcloud iam service-accounts remove-iam-policy-binding $SA_EMAIL --project=$P --member=user:<you> --role=roles/iam.serviceAccountTokenCreator --all"
  say "  [network, deletes] gcloud iam service-accounts delete $SA_EMAIL --project=$P --quiet"
  say "  [network, reads] the four lists, the year object by name, and — whenever this run made an account — the bucket policy and the account list, that read it all back as gone (only an empty listing and the list answering no email count as gone; any other error is a FAILed Restore row, not a silent pass)"
  say "Nothing was created, granted, written or deleted: this dry run made no gcloud call at all."
}

# ------------------------------------------------------------- the block
# The block's shape does not depend on how far the run got: the keys below are
# printed in this order whatever happened, one that was never reached reads FAIL
# — not reached, and any other recorded key follows, in the order the run
# recorded it. That is what makes the block safe to diff between two runs.
BLOCK_KEYS=(project bucket belong bucket-reachable account seed
  lists-runs lists-reports reads-runs
  root-refused tokens-read-refused tokens-list-refused cache-list-refused
  reports-bare-diagnostic list-prefix restore)

print_block() { # print_block FACTS STATUS — always on the owner's own stdout
  local facts=$1 status=$2
  local key printed=""
  printf '\nCHECK 340 RESULT\n' >&3
  for key in "${BLOCK_KEYS[@]}"; do
    local line
    line=$(printf '%s\n' "$facts" | grep -m1 "^$key|" || true)
    if [ -n "$line" ]; then
      printf 'FACT %s: %s — %s\n' "$key" \
        "$(printf '%s' "$line" | cut -d'|' -f2)" \
        "$(printf '%s' "$line" | cut -d'|' -f3-)" >&3
    else
      printf 'FACT %s: FAIL — not reached (the run stopped before this step)\n' "$key" >&3
    fi
    printed="$printed"$'\n'"$key"
  done
  printed="$printed"$'\n'
  printf '%s\n' "$facts" | while IFS='|' read -r key verdict detail; do
    [ -n "$key" ] || continue
    case $'\n'"$printed" in *$'\n'"$key"$'\n'*) continue ;; esac
    printf 'FACT %s: %s — %s\n' "$key" "$verdict" "$detail" >&3
  done
  printf 'CHECK 340 RESULT END (exit %s)\n' "$status" >&3
}

finish() {
  local status=$?
  trap - EXIT ERR
  cleanup
  local facts=$FACTS_CAPTURED
  # --help printed the usage on its own and made nothing: it is not a run, so it
  # gets no block and no verdict.
  if [ "$HELPED" = yes ]; then exit 0; fi
  if [ -n "$ABORT_REASON" ] && ! grep -q '^aborted|' <<<"$facts"; then
    facts="${facts}"$'\n'"aborted|FAIL|$ABORT_REASON"
  fi
  # A run that never reached its verdict ends honestly, whatever stopped it: bash
  # exits by itself for an error the ERR trap does not see (an unbound variable, a
  # bad substitution), and a block that then read as a finished run would offer a
  # FAILed list-prefix row as an answer about the attribute when the steps that
  # would have filled it never ran. Any such ending is an abort, and 2 says so.
  if [ "$REACHED_END" = no ]; then
    if ! grep -q '^aborted|' <<<"$facts"; then
      facts="${facts}"$'\n'"aborted|FAIL|the run ended before it reached its verdict (exit ${status}): the rows that read 'not reached' were NOT measured, which is this script ending on an error rather than an answer about the listing attribute"
    fi
    if [ "$status" -eq 0 ] || [ "$status" -eq 1 ]; then status=2; fi
  fi
  if [ -z "$SCRATCH" ]; then
    facts="${facts}"$'\n'"restore|PASS|nothing was created: the run stopped before it made a scratch directory, so there is nothing to remove and no cloud state of this check's to undo"
  elif ! grep -q '^restore|' <<<"$facts"; then
    facts="${facts}"$'\n'"restore|FAIL|the Restore recorded nothing, so this run's account, its two conditioned bindings, its four seeded prefixes and its one year-level object may still be there. Remove them by hand: the account is $SA_EMAIL, the prefixes are runs/, reports/, tokens/ and cache/ under the slug $SLUG, and the year object is $YEAR_OBJ — delete THAT OBJECT and never the reports/$YEAR/ prefix, which holds the owner's own reports"
  fi
  # The verdict is taken from the facts, not from the exit path: an exit 0 beside
  # a FAILed list-prefix row, or beside a Restore that did not finish, would read
  # as a pass. The diagnostic's own row is deliberately not part of this — the bare
  # reports/ prefix is not a listing the reports job makes, so a refusal there is
  # not a criterion and cannot turn a reading into a failure.
  if [ "$status" -eq 0 ] && grep -qE '^(list-prefix|restore)\|FAIL\|' <<<"$facts"; then
    status=1
  fi
  if [ -n "$SCRATCH" ] && [ "$SCRATCH_REMOVED" != yes ]; then
    facts="${facts}"$'\n'"scratch|FAIL|the scratch directory is STILL THERE at $SCRATCH — remove it yourself"
  fi
  if [ -z "$PRINTED" ]; then
    PRINTED=1
    if [ -n "$ANSWER" ]; then
      printf '\nTHE LIST PREFIX R12 MUST USE: %s\n' "$ANSWER" >&3
    fi
    print_block "$facts" "$status"
  fi
  exit "$status"
}

on_signal() {
  owner "interrupted: printing what was measured and cleaning up"
  exit 2
}

# -------------------------------------------------------------------- main
USAGE="check340.sh --project <project> --bucket <bucket> [--dry-run]"

parse_args() {
  P=""
  B=""
  DRY_RUN=${CHECK340_DRY_RUN:-}
  while [ $# -gt 0 ]; do
    case "$1" in
    --project)
      [ $# -ge 2 ] || die "--project needs a project ID. usage: $USAGE"
      P=$2
      shift 2
      ;;
    --bucket)
      [ $# -ge 2 ] || die "--bucket needs a bucket name (with or without gs://). usage: $USAGE"
      B=$2
      shift 2
      ;;
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    -h | --help)
      printf 'usage: %s\n' "$USAGE"
      HELPED=yes
      PRINTED=1
      exit 0
      ;;
    *)
      die "unknown argument '$1'. usage: $USAGE"
      ;;
    esac
  done
  case "$B" in gs://*) B=${B#gs://} ;; esac
  case "$B" in */) B=${B%/} ;; esac
  [ -n "$B" ] || die "--bucket is required, and it has to be a SANDBOX bucket: this check grants IAM on it, writes five objects into it and deletes them again. usage: $USAGE"
  [ -n "$P" ] || die "--project is required, and it has to be the project that bucket lives in: this check creates a service account there, and it never reads the project from a config that may name another. usage: $USAGE"
}

main() {
  need_tools
  parse_args "$@"
  scratch_up
  fact project PASS "$P (typed by the owner, and the project the throwaway account is made in)"
  fact bucket PASS "$B (typed by the owner, and the bucket the two bindings and the five seeded objects are on)"
  guard_belong
  if [ -n "$DRY_RUN" ]; then
    fact dry-run PASS "guards and the plan only: nothing was created, granted, written or deleted, and no gcloud call was made at all"
    print_plan
    # A dry run measured nothing, so its block carries only what it did settle:
    # the two arguments, the belong guard, and the dry-run row itself. It reached
    # its end -- the plan IS the end of a dry run -- so the exit trap must not
    # read it as a run that stopped on an error.
    REACHED_END=yes
    BLOCK_KEYS=(project bucket belong dry-run)
    return 0
  fi
  guard_bucket_reachable
  guard_account_absent
  step_owner
  step_account
  step_seed
  step_criteria
  step_verdict
}

trap finish EXIT
trap on_error ERR
trap on_signal INT TERM HUP
main "$@"
