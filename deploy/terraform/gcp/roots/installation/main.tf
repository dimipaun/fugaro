# The installation root: the resources every repository shares. fugaro update
# writes it into a workdir with terraform.tfvars.json and a backend config
# naming the state bucket, and plans and applies it there.
terraform {
  required_version = ">= 1.9.0, < 2.0.0"

  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "= 8.4.0"
    }
  }

  backend "gcs" {}
}

# The project is always explicit, and API quota is billed to it, as it is
# with user credentials and a quota project.
provider "google" {
  project               = var.project
  region                = var.region
  billing_project       = var.project
  user_project_override = true
}

module "installation" {
  source = "../../modules/installation"

  project                   = var.project
  fugaro_project            = var.fugaro_project
  region                    = var.region
  runs_bucket               = var.runs_bucket
  state_bucket              = var.state_bucket
  names                     = var.names
  log_bucket_description    = var.log_bucket_description
  log_bucket_location       = var.log_bucket_location
  bucket_lifecycle          = var.bucket_lifecycle
  enable_vertex             = var.enable_vertex
  manage_apis               = var.manage_apis
  launchers                 = var.launchers
  launcher_accounts         = var.launcher_accounts
  operators                 = var.operators
  viewers                   = var.viewers
  launcher_bucket_condition = var.launcher_bucket_condition
  budget                    = var.budget
  alert_email               = var.alert_email
  registry_cleanup          = var.registry_cleanup
  adopt_legacy_registry     = var.adopt_legacy_registry
  log_isolation             = var.log_isolation
  enable_budget             = var.enable_budget
  history                   = var.history
  coordinator               = var.coordinator
  mcp_server                = var.mcp_server
  catalog_check             = var.catalog_check
  reports                   = var.reports
  licence                   = var.licence
  credentials_service       = var.credentials_service
  enable_mobile_service     = var.enable_mobile_service
  mobile_service_held       = var.mobile_service_held
  mobile_service_config     = var.mobile_service_config
  intake                    = var.intake
  voice_service             = var.voice_service
  project_secrets           = var.project_secrets
  managed_deployer_scoped   = var.managed_deployer_scoped
  orchestrator              = var.orchestrator
  people_minter             = var.people_minter
}

# The job model's own jobs (design docs/job-model/spec.md items 2 and 5; plan
# task J2b): one Cloud Run job per (profile, catalog entry), all of them on the
# one account below.
#
# The key is absent for an installation that names no profile, and the module
# then creates nothing. fugaro update computes every name, image and env of
# each entry (internal/infra.ProfileJobs); nothing here derives one. No
# secrets are handed in: a profile job mounts none, and the module has no
# input for one.
module "profile_job" {
  source   = "../../modules/profilejob"
  for_each = var.profile_jobs

  project        = var.project
  fugaro_project = var.fugaro_project
  region         = var.region
  job            = each.value
  # The one account every profile job runs as, read off its own resource so
  # the jobs are created after it. The account holds no secret grant and no
  # bucket grant: what a run may read is decided by the identity it claims,
  # and this account proves only that a Fugaro job called (F25).
  service_account = google_service_account.profile_job.email
  # The credentials service starts the job for a launcher (the launch route).
  # Written out like profile_job_invoker's member, so the cover names its kind.
  launch_member = var.credentials_service == null ? "" : "serviceAccount:${var.credentials_service.account_id}@${var.project}.iam.gserviceaccount.com"

  # The bucket grant waits for the installation that
  # creates the bucket this job's environment names.
  depends_on = [module.installation]
}

# The one service account every profile job runs as (design
# docs/job-model/spec.md item 5; plan task J2a). A profile job serves every
# repository admitted to its profile, so its identity cannot be per repository
# or per account: what a call is admitted FOR comes wholly from the run's claim
# set, and the account proves only that a Fugaro job called (F25). It is
# identitywire.ProfileJobAccountID, the address the credentials service admits
# a claim by (RS1), and the Terraform suite's TestSharedAccountHasNoGrants holds
# this literal to that spelling.
#
# Its whole reach is the one binding below: no secret grant and no bucket grant,
# because a run claims its identity before it reads anything and then opens the
# bucket on a token of its own (contract-run-scope.md, "The storage answer").
# The account is inert until J4's switch moves launches onto the profile jobs.
resource "google_service_account" "profile_job" {
  project      = var.project
  account_id   = "fugaro-profile-job"
  display_name = "Fugaro profile job"

  # A fresh project has no IAM API until the installation enables it.
  depends_on = [module.installation]
}

# A profile job reaches the credentials service the way every other job does,
# because a call to it is served with run.invoker whatever the caller is: the
# per-account jobs' own grant was modules/project's, and this is the same
# binding for the one account that has no module of its own. Nothing else
# is offered the account, and nothing wider: the service decides what a call is
# admitted for from the claims, and the invoker bit is the whole of what gets
# the call to it.
#
# The member is written out rather than read off the account resource: a
# computed member reaches the plan unknown, and internal/infra/tf's cover then
# cannot name the principal's kind, which is what keeps this account out of
# every toAccounts row.
resource "google_cloud_run_v2_service_iam_member" "profile_job_invoker" {
  count = var.credentials_service == null ? 0 : 1

  project  = var.project
  location = var.region
  name     = var.credentials_service.service
  role     = "roles/run.invoker"
  member   = "serviceAccount:fugaro-profile-job@${var.project}.iam.gserviceaccount.com"

  # The member is a string, so the account it names is ordered here by hand:
  # nothing else in the block references it, and a grant applied before its own
  # account fails with notFound.
  depends_on = [module.installation, google_service_account.profile_job]
}
