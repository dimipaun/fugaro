# The project's catalog check job (PIC4, D1148 task (ii)) against a mock
# provider: no credentials, no network beyond the provider download.
#
# What this file is for is the job's WHOLE grant surface, and it is the reason
# the job exists at all: a scheduled job that decides every entry of a
# project's image catalog and submits a build per entry that fires is a job
# that can move every repository's images, so the set of things its account may
# reach is the thing to read. The second run below pins what the plan carries,
# grant by grant: the five grants this module makes — role, member and
# condition title — the argv the job runs, the account it runs as, the spec in
# its environment, the schedule's state and the account Scheduler calls it as,
# and the alert's filter. One of the five is in the Firebase project and not
# this one: the job's own database role, whose build leases are written there
# (D1554). The sixth grant, the actAs that let a build of an entry run as the
# entry's own repository's account, went with the per-repository root
# (ground-rules UO6, D3451): a catalog build runs as the installation's build
# identity now, and no repository root is applied at all.
#
# The exact-set half is NOT here, and cannot be: a tftest cannot enumerate a
# module's resources, so an extra grant resource beside these five is
# invisible to it. That gate is internal/infra/managed's scan, which pins every
# grant to a member that is not a set of people whole (runAccountGrants) and
# reports both a grant no row holds and a row no module grants any more;
# TestTheModuleScanCatchesTheMutations adds a further grant to this account and
# drops one of the reviewed ones, so both halves of that gate are shown firing
# rather than assumed.
#
# The names, the argv, the condition titles and the alert filter are the ones
# internal/infra writes (gcp.CatalogReadConditionTitle for the definitions
# condition, and the build identity's own records title, which the module takes
# from its input because it is the identity's grant: the check job's own records
# condition is the module's local, built from the bucket's layout because the
# job writes its check state beside the records too — D3812): the run that
# asserts them is the run that would have to move if any of those changed, and
# the Go tests beside them pin the same bytes from the side that builds them.

mock_provider "google" {}

variables {
  project        = "proj-1234"
  fugaro_project = "aurora"
  region         = "us-east5"
  runs_bucket    = "fugaro-runs-proj-1234"
  state_bucket   = "fugaro-tfstate-proj-1234"
  names = {
    legacy_registry              = "fugaro"
    base_registry                = "fugaro-base"
    ghcr_registry                = "fugaro-ghcr"
    scheduler_service_account_id = "fugaro-scheduler"
    role_ids = {
      launcher        = "fugaroLauncher"
      job_runner      = "fugaroJobRunner"
      build_submitter = "fugaroBuildSubmitter"
      tag_mover       = "fugaroTagMover"
    }
    log = {
      bucket    = "fugaro"
      view      = "fugaro-runs"
      sink      = "fugaro-jobs"
      exclusion = "fugaro-jobs-from-default"
    }
  }
  log_bucket_description = "Fugaro job logs (managed by fugaro)"
  launchers              = ["user:launcher@example.com"]
  operators              = ["user:operator@example.com"]
  launcher_bucket_condition = {
    title      = "fugaro-launchers-runs-tokens-issues-briefs"
    expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/runs/\") || resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/tokens/\") || resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/issues/\") || resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/briefs/\")"
  }
  alert_email = "ops@example.com"
}

run "no_catalog_check_job_without_one" {
  command = plan

  module {
    source = "../../modules/installation"
  }

  # An installation whose tfvars carry no catalog_check is byte for byte the
  # installation it was: no account, no job, no grant, no alert. This is what
  # keeps the change unplannable for a project that publishes no catalog.
  assert {
    condition = (
      length(google_service_account.catalog_check) == 0 && length(google_cloud_run_v2_job.catalog_check) == 0 &&
      length(google_cloud_scheduler_job.catalog_check) == 0 &&
      length(google_project_iam_member.catalog_check_build_submitter) == 0 &&
      length(google_project_iam_custom_role.catalog_lease) == 0 &&
      length(google_project_iam_member.catalog_lease) == 0 &&
      length(google_storage_bucket_iam_member.catalog_check_definitions) == 0 &&
      length(google_storage_bucket_iam_member.catalog_check_records) == 0 &&
      length(google_cloud_run_v2_job_iam_member.catalog_check_invoker) == 0
    )
    error_message = "without catalog_check the installation must declare no catalog check resource at all"
  }
  assert {
    condition     = output.catalog_check_service_account == null
    error_message = "without catalog_check the output must be null, which is what a repository root reads as `grant nobody actAs`"
  }
  assert {
    condition     = toset(keys(google_monitoring_alert_policy.image)) == toset(["check", "job"])
    error_message = "without catalog_check the alert policies must be the two image check ones, and no catalog check one"
  }
}

run "exact_grants" {
  command = plan

  module {
    source = "../../modules/installation"
  }

  override_resource {
    target          = google_service_account.catalog_check[0]
    override_during = plan
    values = {
      name   = "projects/proj-1234/serviceAccounts/fugaro-catalog-check@proj-1234.iam.gserviceaccount.com"
      email  = "fugaro-catalog-check@proj-1234.iam.gserviceaccount.com"
      member = "serviceAccount:fugaro-catalog-check@proj-1234.iam.gserviceaccount.com"
    }
  }

  override_resource {
    target          = google_service_account.scheduler
    override_during = plan
    values = {
      email  = "fugaro-scheduler@proj-1234.iam.gserviceaccount.com"
      member = "serviceAccount:fugaro-scheduler@proj-1234.iam.gserviceaccount.com"
    }
  }

  variables {
    catalog_check = {
      account_id       = "fugaro-catalog-check"
      job              = "fugarochk-catalog-1a2b3c4d"
      image            = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/base:0.18.0"
      scheduler_job    = "fugarochk-catalog"
      scheduler_region = "us-east5"
      schedule         = "17 4 * * *"
      # paused is left unset, so this run pins the module's own default, the
      # running schedule (D3444).
      # The installation's Firebase project and not this one: the job's build
      # leases are written into that project's database, so that is where its
      # own database role is created and bound (D1554). The value is
      # deliberately not the installation's project — a run that handed the job
      # one value for both would pass over a module that never read the field.
      firebase_project = "aurora-fp"
      env = {
        FUGARO_PROJECT            = "aurora"
        FUGARO_GCP_PROJECT        = "proj-1234"
        FUGARO_REGION             = "us-east5"
        FUGARO_BUCKET             = "gs://fugaro-runs-proj-1234"
        FUGARO_CATALOG_CHECK_SPEC = "{\"version\":1,\"repositories\":[]}"
      }
      definitions_condition = {
        title      = "fugaro-catalog-read-fugaro-catalog-check"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/builds/catalog/\")"
      }
      records_condition = {
        title      = "fugaro-catalog-records-fugaro-build-identity"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/builds/catalog/\") && resource.name.endsWith(\"/image.json\")"
      }
      repositories = [{
        slug = "acme-app-0123456789abcdef"
      }]
    }
  }

  assert {
    condition = toset(concat(
      [for r in google_project_iam_member.catalog_check_build_submitter : "google_project_iam_member ${r.role} ${r.member}"],
      [for r in google_project_iam_member.catalog_lease : "google_project_iam_member ${r.project} ${r.role} ${r.member}"],
      [for r in google_storage_bucket_iam_member.catalog_check_definitions : "google_storage_bucket_iam_member ${r.role} ${one(r.condition).title} ${r.member}"],
      [for r in google_storage_bucket_iam_member.catalog_check_records : "google_storage_bucket_iam_member ${r.role} ${one(r.condition).title} ${r.member}"],
      [for r in google_cloud_run_v2_job_iam_member.catalog_check_invoker : "google_cloud_run_v2_job_iam_member ${r.role} ${r.member}"],
      )) == toset([
      "google_project_iam_member projects/proj-1234/roles/fugaroBuildSubmitter serviceAccount:fugaro-catalog-check@proj-1234.iam.gserviceaccount.com",
      "google_project_iam_member aurora-fp projects/aurora-fp/roles/fugaroCatalogLease serviceAccount:fugaro-catalog-check@proj-1234.iam.gserviceaccount.com",
      "google_storage_bucket_iam_member roles/storage.objectViewer fugaro-catalog-read-fugaro-catalog-check serviceAccount:fugaro-catalog-check@proj-1234.iam.gserviceaccount.com",
      "google_storage_bucket_iam_member roles/storage.objectUser fugaro-catalog-records-fugaro-catalog-check serviceAccount:fugaro-catalog-check@proj-1234.iam.gserviceaccount.com",
      "google_cloud_run_v2_job_iam_member roles/run.invoker serviceAccount:fugaro-scheduler@proj-1234.iam.gserviceaccount.com",
    ])
    error_message = "the catalog check job's grants must be exactly these five: the build submissions on the project, its own database role in the Firebase project (the leases every build's cost is reserved with, D1554), the copied definitions read-only, the catalog's build records and check state, and run.invoker on its own job for the scheduler account. A further grant — any role, on any of these types — fails this assertion, and there is no secret accessor, no log writer, no actAs and no key here: the actAs on a repository's build account is the repository root's grant, and the build reads the secrets."
  }

  # The job's database role holds the instance's two DATA permissions and
  # nothing else: get is the only read there is and update the only write, so
  # no lifecycle permission (create, delete, disable, reenable, undelete) and
  # no list reaches an unattended nightly job. The role is created in the
  # Firebase project and named as the literal path the binding carries, so a
  # plan can read which role it is (internal/infra/tf's cover).
  assert {
    condition = (
      length(google_project_iam_custom_role.catalog_lease) == 1 &&
      google_project_iam_custom_role.catalog_lease[0].project == "aurora-fp" &&
      google_project_iam_custom_role.catalog_lease[0].role_id == "fugaroCatalogLease" &&
      toset(google_project_iam_custom_role.catalog_lease[0].permissions) == toset([
        "firebasedatabase.instances.get",
        "firebasedatabase.instances.update",
      ])
    )
    error_message = "the catalog check job's database role must be fugaroCatalogLease in the Firebase project, holding the instance's two data permissions and nothing else"
  }

  assert {
    condition     = google_cloud_run_v2_job.catalog_check[0].template[0].template[0].containers[0].args == tolist(["image", "check", "--job", "--catalog"])
    error_message = "the job's argv must be the mode D1148 task (i) added: --catalog without --job is refused by the CLI, and vice versa"
  }
  assert {
    condition = (
      google_cloud_run_v2_job.catalog_check[0].template[0].template[0].service_account == google_service_account.catalog_check[0].email &&
      google_cloud_run_v2_job.catalog_check[0].template[0].template[0].service_account != "serviceAccount:${google_service_account.scheduler.email}"
    )
    error_message = "the job must run as its own account and never as the scheduler's or a build account's"
  }
  assert {
    condition     = length([for e in google_cloud_run_v2_job.catalog_check[0].template[0].template[0].containers[0].env : e.name if e.name == "FUGARO_CATALOG_CHECK_SPEC"]) == 1
    error_message = "the job's environment must carry the run's assignment: without it the mode refuses to start, so the job could only fail"
  }
  assert {
    condition = (
      google_cloud_scheduler_job.catalog_check[0].paused == false &&
      google_cloud_scheduler_job.catalog_check[0].http_target[0].oauth_token[0].service_account_email == google_service_account.scheduler.email
    )
    error_message = "the catalog check schedule must run by default (a project that publishes a catalog deploys the schedule running, and the installation that wants it stopped writes a true) and Scheduler must call it as the installation's scheduler account, which is the account the invoker grant names"
  }
  assert {
    condition     = one(one(google_monitoring_alert_policy.image["catalog_check"].conditions).condition_matched_log).filter == "resource.type=\"cloud_run_job\" AND resource.labels.job_name=~\"^fugarochk-\" AND jsonPayload.event=\"catalog-check\" AND severity>=ERROR"
    error_message = "the catalog check's alert must match the job's own event (task (i)'s catalog-check line) under the fugarochk- job-name pattern the image check alerts use"
  }
}

run "job_name_must_be_fugarochk" {
  command = plan

  module {
    source = "../../modules/installation"
  }

  variables {
    catalog_check = {
      account_id       = "fugaro-catalog-check"
      job              = "catalog-check"
      image            = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/base:0.18.0"
      scheduler_job    = "fugarochk-catalog"
      scheduler_region = "us-east5"
      env = {
        FUGARO_CATALOG_CHECK_SPEC = "{\"version\":1}"
      }
      definitions_condition = {
        title      = "fugaro-catalog-read-fugaro-catalog-check"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/builds/catalog/\")"
      }
      records_condition = {
        title      = "fugaro-catalog-records-fugaro-build-identity"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/builds/catalog/\") && resource.name.endsWith(\"/image.json\")"
      }
      repositories = [{
        slug = "acme-app-0123456789abcdef"
      }]
    }
  }

  # The prefix is load-bearing both ways: fugaro runs ls and max_parallel count
  # the fugaro- jobs, so a fugaro-catalog-check job would be counted as a
  # repository's workflow job, and the alert policies match ^fugarochk-.
  expect_failures = [var.catalog_check]
}

run "account_id_must_be_the_one_the_cover_knows" {
  command = plan

  module {
    source = "../../modules/installation"
  }

  variables {
    catalog_check = {
      # A job-account-shaped id, which is exactly the dangerous one: the
      # cover's job-account pattern is fugaro-<readable>-<8 hex>, so an id in
      # that shape would be read as one of the project's job accounts and
      # every toAccounts row would accept the account — including the
      # repository root's roles/iam.serviceAccountUser on the build account,
      # which is a grant the owner's typed confirmation is supposed to ask
      # about.
      account_id       = "fugaro-catalog-check-01234567"
      job              = "fugarochk-catalog-1a2b3c4d"
      image            = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/base:0.18.0"
      scheduler_job    = "fugarochk-catalog"
      scheduler_region = "us-east5"
      env = {
        FUGARO_PROJECT            = "aurora"
        FUGARO_GCP_PROJECT        = "proj-1234"
        FUGARO_CATALOG_CHECK_SPEC = "{\"version\":1}"
      }
      definitions_condition = {
        title      = "fugaro-catalog-read-fugaro-catalog-check"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/builds/catalog/\")"
      }
      records_condition = {
        title      = "fugaro-catalog-records-fugaro-build-identity"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/builds/catalog/\") && resource.name.endsWith(\"/image.json\")"
      }
      repositories = [{
        slug = "acme-app-0123456789abcdef"
      }]
    }
  }

  expect_failures = [var.catalog_check]
}

run "env_must_carry_the_spec" {
  command = plan

  module {
    source = "../../modules/installation"
  }

  variables {
    catalog_check = {
      account_id       = "fugaro-catalog-check"
      job              = "fugarochk-catalog-1a2b3c4d"
      image            = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/base:0.18.0"
      scheduler_job    = "fugarochk-catalog"
      scheduler_region = "us-east5"
      env = {
        FUGARO_PROJECT = "aurora"
      }
      definitions_condition = {
        title      = "fugaro-catalog-read-fugaro-catalog-check"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/builds/catalog/\")"
      }
      records_condition = {
        title      = "fugaro-catalog-records-fugaro-build-identity"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/builds/catalog/\") && resource.name.endsWith(\"/image.json\")"
      }
      repositories = [{
        slug = "acme-app-0123456789abcdef"
      }]
    }
  }

  expect_failures = [var.catalog_check]
}

run "no_lease_role_without_a_firebase_project" {
  command = plan

  module {
    source = "../../modules/installation"
  }

  variables {
    catalog_check = {
      account_id       = "fugaro-catalog-check"
      job              = "fugarochk-catalog-1a2b3c4d"
      image            = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/base:0.18.0"
      scheduler_job    = "fugarochk-catalog"
      scheduler_region = "us-east5"
      env = {
        FUGARO_PROJECT            = "aurora"
        FUGARO_GCP_PROJECT        = "proj-1234"
        FUGARO_CATALOG_CHECK_SPEC = "{\"version\":2,\"firebase_project\":\"\"}"
      }
      definitions_condition = {
        title      = "fugaro-catalog-read-fugaro-catalog-check"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/builds/catalog/\")"
      }
      records_condition = {
        title      = "fugaro-catalog-records-fugaro-build-identity"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/builds/catalog/\") && resource.name.endsWith(\"/image.json\")"
      }
      repositories = [{
        slug = "acme-app-0123456789abcdef"
      }]
    }
  }

  # An installation with no Firebase backend (a config that names no
  # firebase_project) gets the job and its four other grants and no database
  # role: there is no database for the job to lease against, so it submits its
  # builds unleased and says so in one line, and a role granted on a project
  # nobody named would be a grant on a guess.
  assert {
    condition = (
      length(google_cloud_run_v2_job.catalog_check) == 1 &&
      length(google_project_iam_member.catalog_check_build_submitter) == 1 &&
      length(google_project_iam_custom_role.catalog_lease) == 0 &&
      length(google_project_iam_member.catalog_lease) == 0
    )
    error_message = "without a firebase_project the job must still be planned, with its project and bucket grants and no database role at all"
  }
}

run "lease_role_needs_a_project_id" {
  command = plan

  module {
    source = "../../modules/installation"
  }

  variables {
    catalog_check = {
      account_id       = "fugaro-catalog-check"
      job              = "fugarochk-catalog-1a2b3c4d"
      image            = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/base:0.18.0"
      scheduler_job    = "fugarochk-catalog"
      scheduler_region = "us-east5"
      # Empty rather than unset: unset is an installation with no budget
      # backend, and a hand-edited tfvars that wrote "" would otherwise drop
      # the grant an installation with a database needs — quietly, since the
      # job would deploy and then fail every lease at run time.
      firebase_project = ""
      env = {
        FUGARO_PROJECT            = "aurora"
        FUGARO_GCP_PROJECT        = "proj-1234"
        FUGARO_CATALOG_CHECK_SPEC = "{\"version\":2,\"firebase_project\":\"\"}"
      }
      definitions_condition = {
        title      = "fugaro-catalog-read-fugaro-catalog-check"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/builds/catalog/\")"
      }
      records_condition = {
        title      = "fugaro-catalog-records-fugaro-build-identity"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/builds/catalog/\") && resource.name.endsWith(\"/image.json\")"
      }
      repositories = [{
        slug = "acme-app-0123456789abcdef"
      }]
    }
  }

  expect_failures = [var.catalog_check]
}

run "build_identity_mirror_grant" {
  command = plan

  module {
    source = "../../modules/installation"
  }

  override_resource {
    target          = google_service_account.build_identity[0]
    override_during = plan
    values = {
      name   = "projects/proj-1234/serviceAccounts/fugaro-build-identity@proj-1234.iam.gserviceaccount.com"
      email  = "fugaro-build-identity@proj-1234.iam.gserviceaccount.com"
      member = "serviceAccount:fugaro-build-identity@proj-1234.iam.gserviceaccount.com"
    }
  }

  variables {
    credentials_service = {
      account_id       = "fugaro-credentials"
      service          = "fugaro-credentials"
      image            = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-credentials@sha256:9f2c7b1e4d6a8305c1b7e9f2a4d6c8b0e3f5a7c9d1b3e5f7a9c1e3d5b7f9a1c3"
      bundle_secret    = "fugaro-project-aurora-creds-bundle-6b0e9a4c7d21f358"
      firebase_project = "aurora-fp"
      rtdb_url         = "https://aurora-fp-default-rtdb.firebaseio.com"
      job_accounts = [{
        provider = "github"
        repo     = "acme/webapp"
        workflow = "web"
      }]
    }
    catalog_check = {
      account_id       = "fugaro-catalog-check"
      job              = "fugarochk-catalog-1a2b3c4d"
      image            = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/base:0.18.0"
      scheduler_job    = "fugarochk-catalog"
      scheduler_region = "us-east5"
      env = {
        FUGARO_PROJECT            = "aurora"
        FUGARO_GCP_PROJECT        = "proj-1234"
        FUGARO_REGION             = "us-east5"
        FUGARO_BUCKET             = "gs://fugaro-runs-proj-1234"
        FUGARO_CATALOG_CHECK_SPEC = "{\"version\":1,\"repositories\":[]}"
      }
      definitions_condition = {
        title      = "fugaro-catalog-read-fugaro-catalog-check"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/builds/catalog/\")"
      }
      records_condition = {
        title      = "fugaro-catalog-records-fugaro-build-identity"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/builds/catalog/\") && resource.name.endsWith(\"/image.json\")"
      }
      mirror_condition = {
        title      = "fugaro-mirror-fugaro-build-identity"
        expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/mirror/\")"
      }
      repositories = [{
        slug = "acme-app-0123456789abcdef"
      }]
    }
  }

  assert {
    condition = (
      google_storage_bucket_iam_member.build_identity_mirror_read[0].role == "roles/storage.objectViewer" &&
      google_storage_bucket_iam_member.build_identity_mirror_create[0].role == "roles/storage.objectCreator" &&
      alltrue([for r in [google_storage_bucket_iam_member.build_identity_mirror_read[0], google_storage_bucket_iam_member.build_identity_mirror_create[0]] :
        r.member == "serviceAccount:fugaro-build-identity@proj-1234.iam.gserviceaccount.com" &&
        one(r.condition).title == "fugaro-mirror-fugaro-build-identity" &&
        one(r.condition).expression == "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/mirror/\")"
      ])
    )
    error_message = "the build identity holds objectViewer and objectCreator under the mirror/ condition: a copy is created once and never deleted or overwritten (R3, D4077)"
  }
}
