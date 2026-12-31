# The two shared accounts signed-in people act as (person_accounts.tf), against
# a mock provider. var.viewers is empty throughout: that is the installation at
# the previous version, and the viewer role must come with the account.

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
  launcher_accounts      = ["launcher@example.com"]
  operators              = ["user:operator@example.com"]
  launcher_bucket_condition = {
    title      = "fugaro-launchers-runs-tokens-issues-briefs"
    expression = "resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/runs/\") || resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/tokens/\") || resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/issues/\") || resource.name.startsWith(\"projects/_/buckets/fugaro-runs-proj-1234/objects/briefs/\")"
  }
  alert_email = "ops@example.com"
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
}

run "no_accounts_without_the_credentials_service" {
  command = plan

  module {
    source = "../../modules/installation"
  }

  variables {
    credentials_service = null
  }

  assert {
    condition     = length(google_service_account.person_operator) + length(google_service_account.person_viewer) + length(google_storage_bucket_iam_member.person_operator_runs) == 0
    error_message = "the accounts exist only where the credentials service does"
  }

  assert {
    condition     = keys(google_project_iam_member.launcher) == ["user:launcher@example.com"] && length(google_project_iam_custom_role.fugaro_viewer) == 0
    error_message = "without the service nothing is granted to a shared account"
  }
}

run "the_operator_account_holds_every_launcher_grant_and_no_admin_one" {
  command = plan

  module {
    source = "../../modules/installation"
  }

  override_resource {
    target          = google_service_account.person_operator[0]
    override_during = plan
    values = {
      email  = "fugaro-person-operator@proj-1234.iam.gserviceaccount.com"
      member = "serviceAccount:fugaro-person-operator@proj-1234.iam.gserviceaccount.com"
    }
  }
  override_resource {
    target          = google_service_account.person_viewer[0]
    override_during = plan
    values = {
      email  = "fugaro-person-viewer@proj-1234.iam.gserviceaccount.com"
      member = "serviceAccount:fugaro-person-viewer@proj-1234.iam.gserviceaccount.com"
    }
  }

  variables {
    enable_mobile_service = true
    log_isolation         = true
    intake = {
      account_id = "fugaro-intake"
      service    = "fugaro-intake"
      image      = "us-east5-docker.pkg.dev/proj-1234/fugaro-ghcr/dimipaun/fugaro-credentials:0.15.0@sha256:9f2c7b1e4d6a8305c1b7e9f2a4d6c8b0e3f5a7c9d1b3e5f7a9c1e3d5b7f9a1c3"
    }
  }

  assert {
    condition = (
      contains([for m in google_project_iam_member.launcher : m.member], "serviceAccount:fugaro-person-operator@proj-1234.iam.gserviceaccount.com") &&
      contains([for m in google_storage_bucket_iam_member.runs_reader : m.member], "serviceAccount:fugaro-person-operator@proj-1234.iam.gserviceaccount.com") &&
      contains([for m in google_artifact_registry_repository_iam_member.shared_launchers : m.member], "serviceAccount:fugaro-person-operator@proj-1234.iam.gserviceaccount.com") &&
      contains([for m in google_logging_log_view_iam_member.runs : m.member], "serviceAccount:fugaro-person-operator@proj-1234.iam.gserviceaccount.com") &&
      contains([for m in google_cloud_run_v2_service_iam_member.credentials_invoker : m.member], "serviceAccount:fugaro-person-operator@proj-1234.iam.gserviceaccount.com") &&
      contains([for m in google_cloud_run_v2_service_iam_member.intake_invoker : m.member], "serviceAccount:fugaro-person-operator@proj-1234.iam.gserviceaccount.com")
    )
    error_message = "the shared operators' account holds every grant a project-wide launcher holds"
  }

  assert {
    condition     = google_storage_bucket_iam_member.person_operator_runs[0].member == "serviceAccount:fugaro-person-operator@proj-1234.iam.gserviceaccount.com" && google_storage_bucket_iam_member.person_operator_runs[0].role == "roles/storage.objectUser" && google_storage_bucket_iam_member.person_operator_runs[0].condition[0].expression == google_storage_bucket_iam_member.runs_launcher["user:launcher@example.com"].condition[0].expression
    error_message = "its write on the runs bucket is the launchers' own, under their condition"
  }

  # Every people-keyed grant of an operator (an admin) in the module.
  assert {
    condition = !anytrue([for m in flatten([for grants in [
      google_project_iam_member.operator_build_submitter,
      google_project_iam_member.operator_cloud_asset_reader,
      google_storage_bucket_iam_member.runs,
      google_storage_bucket_iam_member.state,
      google_artifact_registry_repository_iam_member.base_writer,
      google_artifact_registry_repository_iam_member.shared_writer,
      google_artifact_registry_repository_iam_member.ghcr_reader,
      google_service_account_iam_member.fugaro_deployer_token_creator,
      google_service_account_iam_member.fugaro_verifier_token_creator,
      google_service_account_iam_member.operator_build_identity,
      google_service_account_iam_member.scheduler_user,
    ] : values(grants)]) : startswith(m.member, "serviceAccount:fugaro-person-")])
    error_message = "no grant of an operator (an admin) reaches a shared account"
  }

  assert {
    condition = [for s in concat(google_cloud_run_v2_service.credentials, google_cloud_run_v2_service.intake) :
    one([for e in s.template[0].containers[0].env : e.value if e.name == "FUGARO_LAUNCHER_ACCOUNTS"])] == ["[\"launcher@example.com\"]", "[\"launcher@example.com\"]"]
    error_message = "the launcher class a process reads is people, never a shared account"
  }

  # The intake asks the credentials service who a signed-in caller is.
  assert {
    condition = (
      google_service_account.intake[0].account_id == "fugaro-intake" &&
      google_cloud_run_v2_service_iam_member.credentials_intake[0].name == "fugaro-credentials" &&
      google_cloud_run_v2_service_iam_member.credentials_intake[0].role == "roles/run.invoker"
    )
    error_message = "the intake's own account may invoke the credentials service"
  }
}

run "the_viewer_account_reads_and_cannot_cancel" {
  command = plan

  module {
    source = "../../modules/installation"
  }

  variables {
    log_isolation = true
  }

  assert {
    condition     = length(google_project_iam_custom_role.fugaro_viewer) == 1 && !contains(google_project_iam_custom_role.fugaro_viewer[0].permissions, "run.executions.cancel")
    error_message = "with no viewers list the read-only role still exists, and it cannot cancel"
  }

  assert {
    condition = (
      keys(google_project_iam_member.viewer) == ["serviceAccount:fugaro-person-viewer@proj-1234.iam.gserviceaccount.com"] &&
      contains([for m in google_storage_bucket_iam_member.runs_reader : m.member], "serviceAccount:fugaro-person-viewer@proj-1234.iam.gserviceaccount.com") &&
      contains([for m in google_logging_log_view_iam_member.runs : m.member], "serviceAccount:fugaro-person-viewer@proj-1234.iam.gserviceaccount.com")
    )
    error_message = "the shared viewers' account holds the viewer's three grants"
  }

  assert {
    condition = (
      !contains([for m in google_project_iam_member.launcher : m.member], "serviceAccount:fugaro-person-viewer@proj-1234.iam.gserviceaccount.com") &&
      !contains([for m in google_cloud_run_v2_service_iam_member.credentials_invoker : m.member], "serviceAccount:fugaro-person-viewer@proj-1234.iam.gserviceaccount.com") &&
      !contains([for m in google_artifact_registry_repository_iam_member.shared_launchers : m.member], "serviceAccount:fugaro-person-viewer@proj-1234.iam.gserviceaccount.com")
    )
    error_message = "the shared viewers' account holds no launcher grant"
  }
}

run "the_public_service_mints_for_these_two_accounts" {
  command = plan

  module {
    source = "../../modules/installation"
  }

  override_resource {
    target          = google_service_account.mobile[0]
    override_during = plan
    values = {
      email  = "fugaro-mobile@proj-1234.iam.gserviceaccount.com"
      member = "serviceAccount:fugaro-mobile@proj-1234.iam.gserviceaccount.com"
    }
  }

  variables {
    enable_mobile_service = true
  }

  assert {
    condition = [for m in concat(google_service_account_iam_member.person_operator_token_creator, google_service_account_iam_member.person_viewer_token_creator) : "${m.member} ${m.role} ${m.service_account_id}"] == [
      "serviceAccount:fugaro-mobile@proj-1234.iam.gserviceaccount.com roles/iam.serviceAccountTokenCreator projects/proj-1234/serviceAccounts/fugaro-person-operator@proj-1234.iam.gserviceaccount.com",
      "serviceAccount:fugaro-mobile@proj-1234.iam.gserviceaccount.com roles/iam.serviceAccountTokenCreator projects/proj-1234/serviceAccounts/fugaro-person-viewer@proj-1234.iam.gserviceaccount.com",
    ]
    error_message = "the public service holds token creator on the two shared accounts and on nothing else"
  }
}

run "no_public_service_no_minter" {
  command = plan

  module {
    source = "../../modules/installation"
  }

  assert {
    condition     = length(google_service_account_iam_member.person_operator_token_creator) + length(google_service_account_iam_member.person_viewer_token_creator) == 0
    error_message = "with the public service absent nobody may mint for the shared accounts"
  }
}
