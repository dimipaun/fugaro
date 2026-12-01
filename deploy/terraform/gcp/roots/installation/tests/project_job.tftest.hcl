# The shared project job's module (design project-centric §4.1, plan tasks
# 3.2 and 3.5), planned against a mock provider: no credentials, no network
# beyond the provider download.
#
# It pins the four things phase 3's security review reads here — the job's
# whole grant surface:
#   1. the launcher's job-runner grant on the job (modules/project/iam.tf),
#      the surface `fugaro doctor`'s launcher-jobs check reports (task 3.5
#      step 1) — with no condition, because the job's name is the limit;
#   2. the job account's bucket condition on the whole of runs/, cache/ and
#      locks/ (modules/project/sa.tf, D4/D13, accepted by the owner on
#      2026-10-17) — the widening SECURITY.md states, pinned here as the
#      widened condition rather than as the per-slug one;
#   3. FUGARO_GITHUB_APP_ID in the job's environment, with its precondition
#      (owner ruling of 2026-10-17, task 3.5 step 4);
#   4. the credentials service's invoker grant for a profile it serves, the
#      mounts such a job KEEPS (B5.2, G17: the grant is the whole of what the
#      switch adds here) and the model mount its container gives up with the
#      accessor beside it while the App key stays (B5.7, the S5 flip: the
#      class list and the switch together, and config.ServiceHeldSecretNames
#      still empty, so nothing here moves the App key).
# Nothing here derives a name: the job name, the account id and the two
# condition titles are what internal/infra wrote into the tfvars, and the
# assertions read the module's own resources. The two names below are the
# literals gcp.ProjectJobName/ProjectServiceAccountID produce for (standard,
# github, personal) and (standard, github, ""), and each condition title is
# gcp.BucketConditionTitle / gcp.ProjectTokenBucketConditionTitle of the
# account id in its own block — the pairing deploy/terraform's
# TestProjectJobTftestTitlesAreTheOnesInternalInfraWrites derives and checks,
# so a title internal/infra would never write cannot sit here unchallenged.

mock_provider "google" {}

variables {
  project         = "proj-1234"
  fugaro_project  = "aurora"
  region          = "us-east5"
  runs_bucket     = "fugaro-runs-proj-1234"
  secrets         = {}
  job_runner_role = "projects/proj-1234/roles/fugaroJobRunner"
  launchers       = ["user:launcher@example.com"]
  operators       = ["user:operator@example.com"]
  job = {
    profile  = "standard"
    provider = "github"
    account  = "personal"
    job      = "fugaro-p-standard-github-personal-63f23ec61b6d"
    service_account = {
      account_id   = "fugaro-p-standard-git-63f23ec6"
      display_name = "Fugaro project job standard/github/personal"
    }
    image          = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/base:0.9.0"
    cpu            = "4"
    memory         = "8Gi"
    task_timeout_s = 2820
    env = {
      FUGARO_GITHUB_APP_ID = "123456789"
      FUGARO_PROJECT       = "aurora"
      FUGARO_GCP_PROJECT   = "proj-1234"
      FUGARO_REGION        = "us-east5"
    }
    secret_env = {}
    bucket_condition = {
      title = "fugaro-fugaro-p-standard-git-63f23ec6"
      expression = join(" || ", [
        "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/runs/\")",
        "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/cache/\")",
        "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/locks/\")",
      ])
    }
    token_condition = {
      title      = "fugaro-project-tokens-fugaro-p-standard-git-63f23ec6"
      expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/tokens/\")"
    }
    vertex = false
  }
}

run "project_job" {
  command = plan

  module {
    source = "../../modules/project"
  }

  # The account's computed identity, fixed at plan time, so the grants below
  # can be pinned to *this* account rather than to whatever member they name.
  override_resource {
    target          = google_service_account.job
    override_during = plan
    values = {
      name   = "projects/proj-1234/serviceAccounts/fugaro-p-standard-git-63f23ec6@proj-1234.iam.gserviceaccount.com"
      member = "serviceAccount:fugaro-p-standard-git-63f23ec6@proj-1234.iam.gserviceaccount.com"
    }
  }

  # Every grant to the job's account is to this account, and the operator's
  # actAs is on this account: none may name another (a launcher, a wildcard,
  # a neighbour's account).
  assert {
    condition     = google_storage_bucket_iam_member.job.member == "serviceAccount:fugaro-p-standard-git-63f23ec6@proj-1234.iam.gserviceaccount.com"
    error_message = "the runs-bucket grant must be to the job's own account"
  }
  assert {
    condition = alltrue([for m in google_service_account_iam_member.operator :
    m.service_account_id == "projects/proj-1234/serviceAccounts/fugaro-p-standard-git-63f23ec6@proj-1234.iam.gserviceaccount.com"])
    error_message = "an operator's serviceAccountUser must be on the job's own account and no other"
  }

  # The launcher grant: exactly the launchers, the job-runner role, on this
  # job alone, and no condition — a job's name is the whole of what limits it.
  assert {
    condition = toset([for m in google_cloud_run_v2_job_iam_member.launcher :
      "${m.name} ${m.role} ${m.member}"]) == toset([
      "fugaro-p-standard-github-personal-63f23ec61b6d projects/proj-1234/roles/fugaroJobRunner user:launcher@example.com",
    ])
    error_message = "every launcher must hold the job-runner role on the project job, and nobody else may"
  }
  assert {
    condition     = alltrue([for m in google_cloud_run_v2_job_iam_member.launcher : length(m.condition) == 0])
    error_message = "a launcher's grant on the job must carry no condition: the job's own name is what it reaches"
  }

  # The operator may act as the job's account, which deploying it needs. The
  # account resource's own `name` is not known until apply, so the binding is
  # pinned by role and member and the account it binds to is pinned separately.
  assert {
    condition = toset([for m in google_service_account_iam_member.operator :
      "${m.role} ${m.member}"]) == toset([
      "roles/iam.serviceAccountUser user:operator@example.com",
    ])
    error_message = "an operator must hold serviceAccountUser on the job's own account"
  }
  assert {
    condition     = google_service_account.job.account_id == "fugaro-p-standard-git-63f23ec6"
    error_message = "the job's account must be gcp.ProjectServiceAccountID of the (profile, provider, account) it serves"
  }

  # The bucket grant: objectUser, and the whole of runs/, cache/ and locks/ —
  # no slug, and the same condition for every profile's account (D4).
  assert {
    condition     = google_storage_bucket_iam_member.job.role == "roles/storage.objectUser"
    error_message = "a project job's account holds objectUser on the runs bucket"
  }
  assert {
    condition = alltrue([for p in ["runs", "cache", "locks"] :
      strcontains(google_storage_bucket_iam_member.job.condition[0].expression,
    "projects/_/buckets/fugaro-runs-proj-1234/objects/${p}/")])
    error_message = "a project job's bucket condition must cover the whole of runs/, cache/ and locks/ (D4, accepted 2026-10-17)"
  }
  # And exactly that condition, byte for byte: three prefix clauses and
  # nothing else, so no clause can widen it (an `|| true`, another prefix,
  # the bucket root) and none can be dropped.
  assert {
    condition = google_storage_bucket_iam_member.job.condition[0].expression == join(" || ", [
      "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/runs/\")",
      "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/cache/\")",
      "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/locks/\")",
    ])
    error_message = "a project job's bucket condition must be exactly the three prefix clauses gcp.ProjectBucketCondition writes"
  }
  assert {
    condition     = google_storage_bucket_iam_member.job.bucket == "fugaro-runs-proj-1234" && google_storage_bucket_iam_member.job.condition[0].title == "fugaro-fugaro-p-standard-git-63f23ec6"
    error_message = "a project job's bucket grant must be on the runs bucket, under the title internal/infra gave it"
  }
  # The tokens/ grant (the seal, #563): objectViewer, never objectUser, so the
  # account can read a queued run's sealed token and can neither delete nor
  # replace it; the whole of tokens/ in one clause, to this account alone.
  assert {
    condition     = google_storage_bucket_iam_member.job_tokens.role == "roles/storage.objectViewer" && google_storage_bucket_iam_member.job_tokens.bucket == "fugaro-runs-proj-1234"
    error_message = "a project job's tokens/ grant must be read-only (objectViewer) on the runs bucket"
  }
  assert {
    condition     = google_storage_bucket_iam_member.job_tokens.member == "serviceAccount:fugaro-p-standard-git-63f23ec6@proj-1234.iam.gserviceaccount.com"
    error_message = "the tokens/ grant must be to the job's own account"
  }
  assert {
    condition     = google_storage_bucket_iam_member.job_tokens.condition[0].expression == "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/tokens/\")" && google_storage_bucket_iam_member.job_tokens.condition[0].title == "fugaro-project-tokens-fugaro-p-standard-git-63f23ec6"
    error_message = "a project job's tokens/ condition must be exactly gcp.ProjectTokenBucketCondition, under the title internal/infra gave it"
  }
  # The rest of the job account's grant surface, for a profile that mounts no
  # secret, uses no Vertex AI and is one the credentials service does not
  # serve (job.credentials_service absent, which is what a profile of a
  # repository that never opted in looks like): nothing.
  assert {
    condition     = length(google_secret_manager_secret_iam_member.job) == 0 && length(google_project_iam_member.vertex) == 0
    error_message = "a profile with no secrets and no Vertex AI grants its account no secret and no project role"
  }
  assert {
    condition     = length(google_cloud_run_v2_service_iam_member.credentials) == 0
    error_message = "a profile the credentials service does not serve must make no invoker grant on it (B5.2): roles/run.invoker for a job account whose runs the service serves none of is a reach nothing asks for"
  }
  assert {
    condition     = !strcontains(google_storage_bucket_iam_member.job.condition[0].expression, "runs/fugaro-")
    error_message = "a project job's bucket condition must name no slug: it serves every repository admitted to its profile"
  }

  # The App's ID, non-secret, in the job's environment (task 3.5 step 4). The
  # private key travels as a mounted secret, never here.
  assert {
    condition = length([for e in google_cloud_run_v2_job.this.template[0].template[0].containers[0].env :
    e if e.name == "FUGARO_GITHUB_APP_ID" && e.value == "123456789"]) == 1
    error_message = "a github project job must carry FUGARO_GITHUB_APP_ID (owner ruling 2026-10-17)"
  }
  assert {
    # A plain env entry is one with no value_source block at all: an empty
    # value_source is a list, so it is neither null nor absent, and testing
    # for null here would make this assertion true of every entry.
    condition = !anytrue([for e in google_cloud_run_v2_job.this.template[0].template[0].containers[0].env :
    strcontains(lower(e.name), "key") && length(e.value_source) == 0 && e.value != ""])
    error_message = "no key material may travel in the job's plain environment: the App's key is a mounted secret"
  }
}

# An account job's one secret, and the whole of it: CLAUDE_CODE_OAUTH_TOKEN
# mounted from its own account's project-wide copy, the account's
# secretAccessor member on that copy, and nothing else (design
# project-named-oauth-tokens §4.3 and D2; plan task 2).
#
# This is the carrier the credentials service replaces, so what the review
# reads here is the complete surface: one secret_env entry, one member, on
# this job's own account. The three copies are in var.secrets, exactly as the
# installation passes every project-wide container it holds — a neighbour's
# token among them — so the assertions below are about what this job's account
# may reach, not about what exists.
#
# Mutation (run, restore): add the other accounts' logical names to
# job.secret_env (the plan's red step, one level up from the deployer's):
# the member and the mount assertions both fail.
run "account_job_reads_only_own_secret" {
  command = plan

  module {
    source = "../../modules/project"
  }

  variables {
    secrets = {
      claude-oauth-token               = "fugaro-project-aurora-claude-oauth-token-b2904480b41a631b"
      claude-oauth-token-acme-personal = "fugaro-project-aurora-claude-oauth-token-acme-personal-93bc900e5b996e65"
      claude-oauth-token-acme-work     = "fugaro-project-aurora-claude-oauth-token-acme-work-ac0b8ecc6c56414f"
    }
    job = {
      profile  = "standard"
      provider = "github"
      account  = "acme-personal"
      job      = "fugaro-p-standard-github-acme-person-1c8f9d6ace37"
      service_account = {
        account_id   = "fugaro-p-standard-git-1c8f9d6a"
        display_name = "Fugaro project job standard/github/acme-personal"
      }
      image          = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/base:0.9.0"
      cpu            = "4"
      memory         = "8Gi"
      task_timeout_s = 2820
      env = {
        FUGARO_GITHUB_APP_ID = "123456789"
        FUGARO_PROJECT       = "aurora"
        FUGARO_GCP_PROJECT   = "proj-1234"
        FUGARO_REGION        = "us-east5"
      }
      secret_env = {
        CLAUDE_CODE_OAUTH_TOKEN = "claude-oauth-token-acme-personal"
      }
      bucket_condition = {
        title = "fugaro-fugaro-p-standard-git-1c8f9d6a"
        expression = join(" || ", [
          "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/runs/\")",
          "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/cache/\")",
          "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/locks/\")",
        ])
      }
      token_condition = {
        title      = "fugaro-project-tokens-fugaro-p-standard-git-1c8f9d6a"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/tokens/\")"
      }
      vertex = false
    }
  }

  override_resource {
    target          = google_service_account.job
    override_during = plan
    values = {
      name   = "projects/proj-1234/serviceAccounts/fugaro-p-standard-git-1c8f9d6a@proj-1234.iam.gserviceaccount.com"
      member = "serviceAccount:fugaro-p-standard-git-1c8f9d6a@proj-1234.iam.gserviceaccount.com"
    }
  }

  # Exactly one member, secretAccessor, on this account's copy, to this job's
  # own account. One token, one job, one service account: the account's token
  # is readable by the runs in that account's job and by no other job's.
  assert {
    condition = toset([for m in google_secret_manager_secret_iam_member.job :
      "${m.role} ${m.secret_id} ${m.member}"]) == toset([
      "roles/secretmanager.secretAccessor fugaro-project-aurora-claude-oauth-token-acme-personal-93bc900e5b996e65 serviceAccount:fugaro-p-standard-git-1c8f9d6a@proj-1234.iam.gserviceaccount.com",
    ])
    error_message = "an account job's account must hold secretAccessor on its own account's token and on nothing else"
  }
  # The neighbouring accounts' copies are in var.secrets and this job's
  # account reaches none of them: a job that could read another account's
  # token would make the account segment of its name a label rather than a
  # boundary.
  assert {
    condition = !anytrue([for m in google_secret_manager_secret_iam_member.job :
      contains([
        "fugaro-project-aurora-claude-oauth-token-b2904480b41a631b",
        "fugaro-project-aurora-claude-oauth-token-acme-work-ac0b8ecc6c56414f",
    ], m.secret_id)])
    error_message = "an account job's account must not reach another account's token, nor the default account's"
  }

  # The mount: one secret variable, CLAUDE_CODE_OAUTH_TOKEN, from this
  # account's own copy at version latest — and no other secret variable at
  # all, which is what makes the removal of this entry the whole of the swap.
  assert {
    condition = toset([for e in google_cloud_run_v2_job.this.template[0].template[0].containers[0].env :
    e.name if length(e.value_source) > 0]) == toset(["CLAUDE_CODE_OAUTH_TOKEN"])
    error_message = "an account job must mount exactly one secret variable: its own account's token"
  }
  assert {
    condition = length([for e in google_cloud_run_v2_job.this.template[0].template[0].containers[0].env :
      e if e.name == "CLAUDE_CODE_OAUTH_TOKEN" &&
      e.value_source[0].secret_key_ref[0].secret == "fugaro-project-aurora-claude-oauth-token-acme-personal-93bc900e5b996e65" &&
    e.value_source[0].secret_key_ref[0].version == "latest"]) == 1
    error_message = "CLAUDE_CODE_OAUTH_TOKEN must be mounted from this account's own project-wide copy, at version latest"
  }
  # The token travels as a mounted secret and never as a plain value.
  assert {
    condition = !anytrue([for e in google_cloud_run_v2_job.this.template[0].template[0].containers[0].env :
    strcontains(upper(e.name), "OAUTH") && length(e.value_source) == 0 && e.value != ""])
    error_message = "no token may travel in the job's plain environment: the mount is the only carrier"
  }

  # The job is the account's own, name and account id together: the name is
  # what the runner matches, and the account segment of it is what separates
  # one account's job from another's.
  assert {
    condition     = google_cloud_run_v2_job.this.name == "fugaro-p-standard-github-acme-person-1c8f9d6ace37"
    error_message = "an account job's name must be gcp.ProjectJobName of its (profile, provider, account)"
  }
  assert {
    condition     = google_service_account.job.account_id == "fugaro-p-standard-git-1c8f9d6a"
    error_message = "an account job's account must be gcp.ProjectServiceAccountID of the (profile, provider, account) it serves"
  }
  # The job says which account it serves, in the label the log sink and
  # exclusion select on: an account's logs must be attributable to it.
  assert {
    condition     = google_cloud_run_v2_job.this.labels["fugaro_account"] == "acme-personal"
    error_message = "an account job's fugaro_account label must name the account it serves"
  }
}

# A SHARED profile job's account keeps its secretAccessor on the App key, and
# this run pins that it does. Since B5.2 the module HAS a credentials-service
# variable — a profile the service serves makes this job's account an invoker
# on it — and the mounts are still untouched by it: the drop is B5.7's flip,
# behind the owner's check (G17). So the job account here is granted whatever
# the profile mounts, the App key among them (internal/infra's projectJobSecrets
# admits every project-wide container a profile names, and the App key's copy is
# one), and what this run pins is that neither the variable's presence nor its
# absence moves that grant or that mount.
#
# The retention is deliberate and the plan records it as open, not as an
# oversight: C2.3's own section closes with "The shared (profile) job account
# is NOT closed here, and the plan says why" — D131 and C3.9 own the
# shared-job case, Global Constraint 6 keeps per-repository jobs only until the
# phase-3 shared-job rules are on main, and C2.3's file list is
# modules/workflow/sa.tf. The 2026-10-21 code review flagged it again ([low])
# on the grounds that the credentials-service runs sit in roots/repo's tftest
# and none of them reaches modules/project — which is the gap this run closes:
# the retention is now a pinned fact rather than a paragraph, so B5.7's flip
# cannot take the grant away without a test saying so.
#
# Mutation (run, restore): drop the App key from this job's grants — the flip's
# change, one task early — and the member assertion below fails, and the mount
# assertion with it: the run asserts the retention, so it cannot be satisfied by
# a module that has stopped granting it.
run "shared_job_mounting_the_app_key_keeps_the_accessor" {
  command = plan

  module {
    source = "../../modules/project"
  }

  variables {
    secrets = {
      github-app-key = "fugaro-project-aurora-github-app-key-440b21d6e639db12"
    }
    job = {
      profile  = "standard"
      provider = "github"
      account  = ""
      job      = "fugaro-p-standard-github-0ca96e64b636"
      service_account = {
        account_id   = "fugaro-p-standard-git-0ca96e64"
        display_name = "Fugaro project job standard/github"
      }
      image          = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/base:0.9.0"
      cpu            = "4"
      memory         = "8Gi"
      task_timeout_s = 2820
      env = {
        FUGARO_GITHUB_APP_ID = "123456789"
        FUGARO_PROJECT       = "aurora"
        FUGARO_GCP_PROJECT   = "proj-1234"
        FUGARO_REGION        = "us-east5"
      }
      secret_env = {
        FUGARO_GITHUB_APP_PRIVATE_KEY = "github-app-key"
      }
      bucket_condition = {
        title      = "fugaro-fugaro-p-standard-git-0ca96e64"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/runs/\")"
      }
      token_condition = {
        title      = "fugaro-project-tokens-fugaro-p-standard-git-0ca96e64"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/tokens/\")"
      }
      vertex = false
    }
  }

  override_resource {
    target          = google_service_account.job
    override_during = plan
    values = {
      name   = "projects/proj-1234/serviceAccounts/fugaro-p-standard-git-0ca96e64@proj-1234.iam.gserviceaccount.com"
      member = "serviceAccount:fugaro-p-standard-git-0ca96e64@proj-1234.iam.gserviceaccount.com"
    }
  }

  # One member, secretAccessor, on the App key's project-wide copy, to this
  # job's own account — the retention C3.9 will revisit.
  assert {
    condition = toset([for m in google_secret_manager_secret_iam_member.job :
      "${m.role} ${m.secret_id} ${m.member}"]) == toset([
      "roles/secretmanager.secretAccessor fugaro-project-aurora-github-app-key-440b21d6e639db12 serviceAccount:fugaro-p-standard-git-0ca96e64@proj-1234.iam.gserviceaccount.com",
    ])
    error_message = "a shared job's account must still hold secretAccessor on the App key: modules/project has no credentials-service awareness, and the plan records this retention as open (D131/C3.9, Global Constraint 6)"
  }
  # And the account is granted nothing else: the App key alone, on the copy the
  # installation's own secrets map holds, never the project's other secrets.
  assert {
    condition = !anytrue([for m in google_secret_manager_secret_iam_member.job :
    m.secret_id != var.secrets["github-app-key"]])
    error_message = "a shared job's account must reach the secret its profile mounts and no other"
  }

  # The mount the accessor belongs to is in the same plan: the grant is on a
  # key this container declares, at version latest, and it travels as a mount
  # and never as a plain value.
  assert {
    condition = length([for e in google_cloud_run_v2_job.this.template[0].template[0].containers[0].env :
      e if e.name == "FUGARO_GITHUB_APP_PRIVATE_KEY" &&
      e.value_source[0].secret_key_ref[0].secret == var.secrets["github-app-key"] &&
    e.value_source[0].secret_key_ref[0].version == "latest"]) == 1
    error_message = "a shared job mounting the App key must mount it from the installation's project-wide copy at version latest"
  }
  assert {
    condition = !anytrue([for e in google_cloud_run_v2_job.this.template[0].template[0].containers[0].env :
    e.name == "FUGARO_GITHUB_APP_PRIVATE_KEY" && length(e.value_source) == 0])
    error_message = "the App key must never travel in the job's plain environment"
  }
}

# The credentials service, for a profile it serves (B5.2, D505, D2078): the
# job account's ONE grant on it — roles/run.invoker, on that one service, in
# its own region, to this job's own account, with no condition — and the two
# halves of the mount set B5.7's flip decides, on the same job the run above
# pins with no credentials_service at all: the two runs differ in that one
# attribute, and this one's secret_env carries a model credential beside the
# App key so that the difference is visible where it matters.
#
# The job MOUNTS the App key and keeps the accessor that belongs to it (G17,
# G22: the App key is config.ServiceHeldSecretNames' own name and that list is
# still empty, so nothing here moves it), and it gives up the model credential
# entirely — no secretAccessor on the container and no env in the container —
# because its profile is one the service serves and the class list carries
# "model" (B5.7). The two clauses are one local
# (local.is_shared_job_served_model), so an accessor without its mount and a
# mount without its accessor are both refusals at Cloud Run create time (C2.3).
#
# What the service then serves this account is the service's own decision and
# not this grant's (B5.1, G21: a shared caller is admitted for the identity's
# repository when it is one of its profile's), which is why the grant is pinned
# as the front door it is and nothing wider: no second member, no project-level
# role, no condition that could name another service.
#
# Mutation (run, restore): give the resource a second member (the profile's
# other job, an operator, a whole project) or drop the count's null check so
# every job gets it — the member assertion fails, and the run above's
# no-grant assertion fails with it. Drop the switch (`var.job.credentials_service
# != null`) or the class check from local.is_shared_job_served_model, or read
# the accessor from the job's own mounts — the model credential comes back in
# one of the three places and the assertions below fail.
run "switched_job_gets_the_invoker_grant_and_drops_a_model_mount" {
  command = plan

  module {
    source = "../../modules/project"
  }

  variables {
    secrets = {
      github-app-key     = "fugaro-project-aurora-github-app-key-440b21d6e639db12"
      anthropic-api-key  = "fugaro-project-aurora-anthropic-api-key-c07a73f5c7ccc211"
      openrouter-api-key = "fugaro-project-aurora-openrouter-api-key-3f9c1a7b2d4e6058"
    }
    job = {
      profile  = "standard"
      provider = "github"
      account  = ""
      job      = "fugaro-p-standard-github-0ca96e64b636"
      service_account = {
        account_id   = "fugaro-p-standard-git-0ca96e64"
        display_name = "Fugaro project job standard/github"
      }
      image          = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/base:0.9.0"
      cpu            = "4"
      memory         = "8Gi"
      task_timeout_s = 2820
      env = {
        FUGARO_GITHUB_APP_ID = "123456789"
        FUGARO_PROJECT       = "aurora"
        FUGARO_GCP_PROJECT   = "proj-1234"
        FUGARO_REGION        = "us-east5"
      }
      # Every mount the flip has to tell apart: the model class goes — the named
      # Anthropic key and a provider's key, which joined it in KS16 — and the App
      # key stays. internal/infra drops the model entries from the tfvars it
      # writes (projectJobMounts), so a tfvars from a released deployer arrives
      # without them — this run pins the module's own rule for the case where one
      # does not, which is the same rule read twice (job_secret_names,
      # job_mounts).
      secret_env = {
        FUGARO_GITHUB_APP_PRIVATE_KEY          = "github-app-key"
        ANTHROPIC_API_KEY                      = "anthropic-api-key"
        FUGARO_PROVIDER_KEY_OPENROUTER_API_KEY = "openrouter-api-key"
      }
      bucket_condition = {
        title      = "fugaro-fugaro-p-standard-git-0ca96e64"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/runs/\")"
      }
      token_condition = {
        title      = "fugaro-project-tokens-fugaro-p-standard-git-0ca96e64"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/tokens/\")"
      }
      vertex = false
      # The name the installation root creates the service under
      # (infra.CredentialsServiceName) and the installation's region: the two
      # values internal/infra writes, and the URL is deliberately not among
      # them (Cloud Run assigns it; a job is told it at launch).
      credentials_service = {
        name   = "fugaro-credentials"
        region = "us-east5"
      }
    }
  }

  override_resource {
    target          = google_service_account.job
    override_during = plan
    values = {
      name   = "projects/proj-1234/serviceAccounts/fugaro-p-standard-git-0ca96e64@proj-1234.iam.gserviceaccount.com"
      member = "serviceAccount:fugaro-p-standard-git-0ca96e64@proj-1234.iam.gserviceaccount.com"
    }
  }

  # Exactly one member, and the whole of it: roles/run.invoker, on
  # fugaro-credentials in us-east5, to this job's own account and no other.
  assert {
    condition     = length(google_cloud_run_v2_service_iam_member.credentials) == 1
    error_message = "a profile the credentials service serves makes exactly one invoker grant on it (B5.2)"
  }
  assert {
    condition = toset([for m in google_cloud_run_v2_service_iam_member.credentials :
      "${m.role} ${m.location} ${m.name} ${m.member}"]) == toset([
      "roles/run.invoker us-east5 fugaro-credentials serviceAccount:fugaro-p-standard-git-0ca96e64@proj-1234.iam.gserviceaccount.com",
    ])
    error_message = "the invoker grant must be the job's own account on the installation's service, in the service's region, and no other role or member may appear"
  }
  assert {
    condition     = alltrue([for m in google_cloud_run_v2_service_iam_member.credentials : length(m.condition) == 0])
    error_message = "the invoker grant must carry no IAM condition: the service's own name is what it reaches, and a condition is a second thing to get wrong"
  }

  # The App key stays, whole: its accessor on the installation's own
  # project-wide copy, and the mount it belongs to (G22 — config.
  # ServiceHeldSecretNames is that name's own flip and it is still empty).
  assert {
    condition = toset([for m in google_secret_manager_secret_iam_member.job :
      "${m.role} ${m.secret_id} ${m.member}"]) == toset([
      "roles/secretmanager.secretAccessor fugaro-project-aurora-github-app-key-440b21d6e639db12 serviceAccount:fugaro-p-standard-git-0ca96e64@proj-1234.iam.gserviceaccount.com",
    ])
    error_message = "a switched shared job's account must still hold secretAccessor on the App key: B5.7's flip takes the model class away and leaves the App key to config.ServiceHeldSecretNames' own flip (G17, G22)"
  }
  assert {
    condition = length([for e in google_cloud_run_v2_job.this.template[0].template[0].containers[0].env :
      e if e.name == "FUGARO_GITHUB_APP_PRIVATE_KEY" &&
      e.value_source[0].secret_key_ref[0].secret == var.secrets["github-app-key"] &&
    e.value_source[0].secret_key_ref[0].version == "latest"]) == 1
    error_message = "a switched shared job must still mount the App key: B5.7's flip takes the model class away and leaves the App key to config.ServiceHeldSecretNames' own flip (G17, G22)"
  }

  # And the model credential is gone from both sides at once: no accessor on
  # the installation's own container for it, and no env in the job's container
  # — not as a mount and not as a plain value. The class list carries "model"
  # (config.SharedJobServedClasses) and this profile's switch is on, which are
  # the two clauses local.is_shared_job_served_model reads.
  assert {
    condition = !anytrue([for m in google_secret_manager_secret_iam_member.job :
    m.secret_id == var.secrets["anthropic-api-key"]])
    error_message = "a switched shared job's account must hold no secretAccessor on a served model credential: the service serves its runs' model calls, so the container that mounts one would be a second copy of the credential the flip just took away (B5.7, D2078)"
  }
  assert {
    condition = !anytrue([for e in google_cloud_run_v2_job.this.template[0].template[0].containers[0].env :
    e.name == "ANTHROPIC_API_KEY"])
    error_message = "a switched shared job's container must declare no served model credential, mounted or plain: its profile's repositories are served by the credentials service (B5.7, D2078)"
  }

  # A provider's key is a model credential of the same class, and since KS16
  # the service serves one to a profile's shared job: it goes with the two
  # named ones, from the accessor and from the container alike, because the
  # class list carries "model" whole and the module's clause reaches the
  # namespace Go's predicate reaches (config.IsSharedJobServedModelEnv).
  assert {
    condition = !anytrue([for m in google_secret_manager_secret_iam_member.job :
    m.secret_id == var.secrets["openrouter-api-key"]])
    error_message = "a switched shared job's account must hold no secretAccessor on a provider's key either: the service serves its runs' provider calls, so the container that mounts one would be a second copy of a credential the flip took away (KS16, R6, D1634 read backwards)"
  }
  assert {
    condition = !anytrue([for e in google_cloud_run_v2_job.this.template[0].template[0].containers[0].env :
    e.name == "FUGARO_PROVIDER_KEY_OPENROUTER_API_KEY"])
    error_message = "a switched shared job's container must declare no provider's key, mounted or plain: a provider's key is a model credential of the class the service serves this profile (KS16, R6)"
  }
}

# A github job with no App ID fails the plan, and the message says how to
# record one: the runner refuses to build its github provider without it, so
# such a job would halt every run it starts, at run time, in the credential
# (owner ruling of 2026-10-17, task 3.5 step 4).
run "github_job_without_the_app_id_fails_the_plan" {
  command = plan

  module {
    source = "../../modules/project"
  }

  variables {
    job = {
      profile  = "standard"
      provider = "github"
      account  = ""
      job      = "fugaro-p-standard-github-0ca96e64b636"
      service_account = {
        account_id   = "fugaro-p-standard-git-0ca96e64"
        display_name = "Fugaro project job standard/github"
      }
      image          = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/base:0.9.0"
      cpu            = "4"
      memory         = "8Gi"
      task_timeout_s = 2820
      env = {
        FUGARO_PROJECT     = "aurora"
        FUGARO_GCP_PROJECT = "proj-1234"
        FUGARO_REGION      = "us-east5"
      }
      secret_env = {}
      bucket_condition = {
        title      = "fugaro-fugaro-p-standard-git-0ca96e64"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/runs/\")"
      }
      token_condition = {
        title      = "fugaro-project-tokens-fugaro-p-standard-git-0ca96e64"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/tokens/\")"
      }
      vertex = false
    }
  }

  expect_failures = [google_cloud_run_v2_job.this]
}

# The precondition is the github provider's alone: a profile on another
# provider mounts no GitHub App and must plan without the variable.
run "bitbucket_job_needs_no_app_id" {
  command = plan

  module {
    source = "../../modules/project"
  }

  variables {
    job = {
      profile  = "standard"
      provider = "bitbucket"
      account  = ""
      job      = "fugaro-p-standard-bitbucket-31e1bbd30202"
      service_account = {
        account_id   = "fugaro-p-standard-bit-31e1bbd3"
        display_name = "Fugaro project job standard/bitbucket"
      }
      image          = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/base:0.9.0"
      cpu            = "4"
      memory         = "8Gi"
      task_timeout_s = 2820
      env = {
        FUGARO_PROJECT     = "aurora"
        FUGARO_GCP_PROJECT = "proj-1234"
        FUGARO_REGION      = "us-east5"
      }
      secret_env = {}
      bucket_condition = {
        title      = "fugaro-fugaro-p-standard-bit-31e1bbd3"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/runs/\")"
      }
      token_condition = {
        title      = "fugaro-project-tokens-fugaro-p-standard-bit-31e1bbd3"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/tokens/\")"
      }
      vertex = false
    }
  }

  assert {
    condition     = google_cloud_run_v2_job.this.name == "fugaro-p-standard-bitbucket-31e1bbd30202"
    error_message = "a non-github project job plans without FUGARO_GITHUB_APP_ID"
  }
}

# The review-only variant of a project job (design docs/cloud-senior-review,
# CSR7): the container a project's own senior review runs on, so it holds no
# credential of the installation's — and this run is where that is a plan-level
# fact rather than a promise.
#
# The variant plans the module exactly as roots/installation/main.tf's
# module.project_review invokes it, with one difference in the variant's favour:
# var.secrets below holds the App key's container, which the root does NOT hand
# this instance (it passes `secrets = {}`). Every assertion would therefore
# still hold with the containers handed in, which is the point — the empty
# secret_env is what makes sa.tf's for_each grant nothing, and a plan that set
# one entry would show up here as a secretAccessor member and a mounted
# variable.
#
# What the variant is given instead of credentials is the credentials service's
# address in its plain environment (internal/infra's ProjectReviewJobs, from
# the local config's credentials_service block): its git provider is then the
# keyless one, which fetches the run's read-only installation token from the
# service by name when it is needed (D893(c)), and the App's ID — the only
# thing the request carries — stays in the environment beside it.
#
# Mutation (run, restore): put the App key (or the account's Claude token) into
# job.secret_env — the member, the mount and the "no secret variable at all"
# assertions all fail, which is TestReviewJobVariantServiceAccountHasNoAppKeyAccessor
# read from the Terraform side.
run "review_variant_mounts_no_secret_and_is_told_the_service" {
  command = plan

  module {
    source = "../../modules/project"
  }

  variables {
    secrets = {
      github-app-key = "fugaro-project-aurora-github-app-key-440b21d6e639db12"
    }
    job = {
      profile  = "standard"
      provider = "github"
      account  = "personal"
      job      = "fugaro-p-standard-github-personal-re-e415ffc5d9e1"
      service_account = {
        account_id   = "fugaro-p-standard-git-e415ffc5"
        display_name = "Fugaro project job standard github personal-review"
      }
      image          = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/base:0.9.0"
      cpu            = "4"
      memory         = "8Gi"
      task_timeout_s = 2820
      env = {
        FUGARO_CREDENTIALS_SERVICE_URL = "https://fugaro-creds-abc123-ue.a.run.app"
        FUGARO_GITHUB_APP_ID           = "123456789"
        FUGARO_PROJECT                 = "aurora"
        FUGARO_GCP_PROJECT             = "proj-1234"
        FUGARO_REGION                  = "us-east5"
      }
      secret_env = {}
      bucket_condition = {
        title = "fugaro-fugaro-p-standard-git-e415ffc5"
        expression = join(" || ", [
          "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/runs/\")",
          "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/cache/\")",
          "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/locks/\")",
        ])
      }
      token_condition = {
        title      = "fugaro-project-tokens-fugaro-p-standard-git-e415ffc5"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/tokens/\")"
      }
      vertex = false
    }
  }

  override_resource {
    target          = google_service_account.job
    override_during = plan
    values = {
      name   = "projects/proj-1234/serviceAccounts/fugaro-p-standard-git-e415ffc5@proj-1234.iam.gserviceaccount.com"
      member = "serviceAccount:fugaro-p-standard-git-e415ffc5@proj-1234.iam.gserviceaccount.com"
    }
  }

  # The App key's container is in var.secrets and this account reaches no
  # secret at all: the accessor list is the job's own secret_env (sa.tf), and
  # the variant's is empty. This is the assertion
  # shared_job_mounting_the_app_key_keeps_the_accessor makes the other way
  # round, and it is the one that has to fail if the variant is ever given a
  # mount again.
  assert {
    condition     = length(google_secret_manager_secret_iam_member.job) == 0
    error_message = "the review variant's account must hold no secretAccessor: it mounts no secret, and the App key's container must be unreadable from the container that runs the head under review"
  }
  # Nothing is mounted, so no variable of the container carries a
  # value_source: the variant's environment is plain values only.
  assert {
    condition = !anytrue([for e in google_cloud_run_v2_job.this.template[0].template[0].containers[0].env :
    length(e.value_source) > 0])
    error_message = "the review variant must mount no secret at all (O1, 2026-11-01)"
  }
  assert {
    condition = !anytrue([for e in google_cloud_run_v2_job.this.template[0].template[0].containers[0].env :
    contains(["CLAUDE_CODE_OAUTH_TOKEN", "FUGARO_GITHUB_APP_PRIVATE_KEY"], e.name)])
    error_message = "no Claude token and no App key may be named in the review variant's environment, mounted or plain"
  }

  # The service's address, plain — the one thing that names the credentials
  # service, and the keyless git path's switch (providers.EnvCredentialsServiceURL).
  assert {
    condition = length([for e in google_cloud_run_v2_job.this.template[0].template[0].containers[0].env :
    e if e.name == "FUGARO_CREDENTIALS_SERVICE_URL" && e.value == "https://fugaro-creds-abc123-ue.a.run.app" && length(e.value_source) == 0]) == 1
    error_message = "a review variant must carry the credentials service's URL in its plain environment: its read-only installation token is fetched from there (D893(c))"
  }
  # No key material travels in plain environment either: a variable named for a
  # key or a token, with a value and no value_source, is a credential in the
  # container the head under review runs in.
  assert {
    condition = !anytrue([for e in google_cloud_run_v2_job.this.template[0].template[0].containers[0].env :
    (strcontains(lower(e.name), "key") || strcontains(lower(e.name), "token")) && length(e.value_source) == 0 && e.value != ""])
    error_message = "no key material may travel in the review variant's plain environment"
  }

  # The variant is the job of its own (profile, provider, account) triple and
  # of no other: the name the runner matches, the account it runs as, and the
  # account segment the log label carries.
  assert {
    condition     = google_cloud_run_v2_job.this.name == "fugaro-p-standard-github-personal-re-e415ffc5d9e1"
    error_message = "the review variant's name must be credsvc.ReviewJobName of its (profile, provider, account)"
  }
  assert {
    condition     = google_service_account.job.account_id == "fugaro-p-standard-git-e415ffc5"
    error_message = "the review variant's account must be credsvc.ReviewServiceAccountID of the (profile, provider, account) it serves"
  }
  # The label is the axis's own spelling of the account, not the suffixed one:
  # the variant's entry carries the account as the policy writes it and the
  # module labels a job by that field (local.account_label), which is what the
  # log sink selects an account's runs by. The review identity is in the name
  # and the account id above, and a label carrying the suffix would be the sign
  # of an entry built over the wrong spelling.
  assert {
    condition     = google_cloud_run_v2_job.this.labels["fugaro_account"] == "personal"
    error_message = "the review variant's fugaro_account label must be the account segment its entry carries (the policy's spelling, unsuffixed)"
  }

  # The reach it does keep: the runs bucket, to its own account, under the two
  # conditions internal/infra gave it (F15: a review job writes one run's
  # record and artifact, and the whole of runs/ is more than it needs — the
  # owner accepted the reach on 2026-10-17, and narrowing it is a
  # bucket-layout change this design does not make).
  assert {
    condition     = google_storage_bucket_iam_member.job.member == "serviceAccount:fugaro-p-standard-git-e415ffc5@proj-1234.iam.gserviceaccount.com"
    error_message = "the review variant's bucket grant must be to its own account"
  }
  assert {
    condition     = google_storage_bucket_iam_member.job.condition[0].title == "fugaro-fugaro-p-standard-git-e415ffc5" && google_storage_bucket_iam_member.job_tokens.condition[0].title == "fugaro-project-tokens-fugaro-p-standard-git-e415ffc5"
    error_message = "the review variant's two condition titles must be gcp's own derivation over its account id"
  }

  # And no aiplatform member: the entry above is the one internal/infra writes
  # for a review variant (vertex = false, whatever the coding job of the same
  # triple carries — the owner's ruling of 2026-11-04, held by
  # TestReviewJobVariantCarriesNoVertexGrant). The grant list of a review
  # account is its two conditions and its own bucket reach and nothing else:
  # under O1 its model calls are served by the credentials service, so a
  # member here would be a reach the design does not name. sa.tf's one vertex
  # member is what job.vertex drives, so this is the plan-level half of the
  # Go test's assertion.
  assert {
    condition     = length(google_project_iam_member.vertex) == 0
    error_message = "the review variant's account must hold no roles/aiplatform.user: the design's grant list does not name it (O1 serves the reviewer's model calls through the credentials service)"
  }
}
