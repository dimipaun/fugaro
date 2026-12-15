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
  intake                    = var.intake
  voice_service             = var.voice_service
  project_secrets           = var.project_secrets
  managed_deployer_scoped   = var.managed_deployer_scoped
  orchestrator              = var.orchestrator
  people_minter             = var.people_minter
}

# The shared project jobs (design docs/project-centric/spec.md §4.1): one
# Cloud Run job and one job service account per (profile, provider,
# account), from the local config's profiles. The key is absent for an
# installation that names no profile, and the module then creates nothing.
#
# Once the job model's switch is on, `fugaro update` drops this key from the
# document it plans (J5a): the profile jobs below are what launches run on, and
# the instance of a key the document no longer names is what its retirement
# takes down — the job through the Cloud Run API, its account and its grants
# through the ordinary apply. Nothing here refuses a leftover key: the job of a
# triple a run is still on goes back into the document by the CLI's carry, and
# the module protects it from that apply until the next update owns nothing of
# it.
#
# They belong to the installation, not to a repository root: a project job
# serves every repository admitted to its profile, and its account must
# outlive any one repository's root. fugaro update computes every name, env
# and condition of each entry (internal/infra.ProjectJobs); nothing here
# derives one.
module "project" {
  source   = "../../modules/project"
  for_each = var.project_jobs

  project         = var.project
  fugaro_project  = var.fugaro_project
  region          = var.region
  job             = each.value
  runs_bucket     = var.runs_bucket
  secrets         = module.installation.project_secrets
  job_runner_role = module.installation.role_ids.job_runner
  launchers       = var.launchers
  operators       = var.operators

  # The runs bucket arrives as a name, and every other grant in this tree
  # references the bucket resource itself — which is what orders them. On a
  # fresh installation the bucket is created in this same apply, and a
  # bucket grant created before it would fail with a 404, so this module
  # waits for the installation that creates it (internal/cli's init note:
  # "the apply may just have created the runs bucket").
  depends_on = [module.installation]
}

# The review-only variants of those jobs (design docs/cloud-senior-review,
# CSR7): one job and one job service account per (profile, provider, account)
# the coding set deploys, named with credsvc's review suffix. They are the
# containers the project's own senior review runs on, so they hold no
# credential of the installation's: their secret_env is empty and the
# installation's secret containers are deliberately NOT handed to this module
# (`secrets = {}` below), which is the O1 ruling of 2026-11-01 as a plan-level
# fact — a variant offered no container cannot be granted one, whatever a later
# edit writes into project_review_jobs. What such a job is given instead is the
# credentials service's address in its own environment (internal/infra's
# ProjectReviewJobs), from which it fetches the run's read-only installation
# token by name.
#
# A module instance of its own rather than entries in the coding set: the
# coding set is the account axis every consumer computes the job set with, and
# the credentials service's admitted accounts are derived from that axis rather
# than from a second job set (credsvc.ReviewJobAccountsFor). ProjectJobs and
# ProjectReviewJobs are both computed by fugaro update, and nothing here derives
# a name, an env or a condition.
#
# The review twins retire with the coding jobs they are named after (J5a): a
# senior review is a run on an ordinary profile job now, so the switch drops
# this key too and the same retirement takes the instance down.
module "project_review" {
  source   = "../../modules/project"
  for_each = var.project_review_jobs

  project         = var.project
  fugaro_project  = var.fugaro_project
  region          = var.region
  job             = each.value
  runs_bucket     = var.runs_bucket
  secrets         = {}
  job_runner_role = module.installation.role_ids.job_runner
  launchers       = var.launchers
  operators       = var.operators

  # As module.project above: the bucket grant waits for the installation that
  # creates the bucket it names.
  depends_on = [module.installation]
}

# The job model's own jobs (design docs/job-model/spec.md items 2 and 5; plan
# task J2b): one Cloud Run job per (profile, catalog entry), all of them on the
# one account below. They stand beside the per-account jobs above, which the
# next release retires (J5a); nothing launches on them until the switch (J4),
# so an installation that updates to this release runs exactly what it ran
# before and holds the jobs its next release switches to.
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

  # As module.project above: the bucket grant waits for the installation that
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
}

# A profile job reaches the credentials service the way every other job does,
# because a call to it is served with run.invoker whatever the caller is: the
# per-account jobs' own grant is modules/project's, and this is the same
# binding for the one account that has no module of its own yet. Nothing else
# is offered the account, and nothing wider: the service decides what a call is
# admitted for from the claims, and the invoker bit is the whole of what gets
# the call to it.
#
# The member is written out rather than read off the account resource, for
# orchestrator_runner's reason below: a computed member reaches the plan
# unknown, and internal/infra/tf's cover then cannot name the principal's kind,
# which is what keeps this account out of every toAccounts row.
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

# The resident orchestrator's launch grant (mobile plan task P5.1b; the
# design's section 4.3, the run.jobs.run and run.jobs.runWithOverrides row).
# It is the only row of that table this root can carry and the installation
# module cannot: the account starts the installation's own project jobs, which
# this root creates and the module never sees. The role is the same
# names.role_ids.job_runner the project module hands each job's launchers
# above, so the two grants of that role name one role.
#
# The two attributes are written out rather than read off the resources they
# name, and for the reason orchestrator.tf's header gives at length:
# module.installation.role_ids.job_runner and module.installation.orchestrator
# are both COMPUTED (a custom role's name and a service account's email), so
# reading them would reach the plan as unknown, and internal/infra/tf's cover
# reads a grant's role and its principal off the plan — unknown, the role is one
# no reader can name and the member is one whose kind is unknowable, which is
# what the design's eleventh never-rule exists to keep this account out of. The
# role is the ID literal and not `${var.names.role_ids.job_runner}` for the
# reason state_read.tf's and orchestrator.tf's own role literals give: a
# project's custom role named in a binding is named by its ID, and
# internal/infra's TestOrchestratorGrantsAreTheDesignsTableRows pins the literal
# to the role_id of the role the same plan creates, so a drift between this
# spelling and the tfvars' fails rather than binding a role that does not exist.
#
# for_each is empty for an installation that has not opted in, which is what
# keeps the whole table off: a null var.orchestrator creates no account, no
# binding in this file and nothing in the module, so the plan of an
# installation that never asked for a resident orchestrator is byte for byte
# the plan it had before this block existed.
#
# Nothing narrower than the job is offered, and nothing wider: the design's
# table grants this role on the installation's jobs and the account may start
# any of them, which is what a launch is — the env, the mounts and the
# credential are the job's own. What the role withholds is the job's
# lifecycle: it can neither create, update nor delete one, so the account
# cannot change what a launch would run.
resource "google_cloud_run_v2_job_iam_member" "orchestrator_runner" {
  for_each = var.orchestrator == null ? {} : var.project_jobs

  project  = var.project
  location = var.region
  name     = module.project[each.key].job
  role     = "projects/${var.project}/roles/fugaroJobRunner"
  member   = "serviceAccount:${var.orchestrator.account_id}@${var.project}.iam.gserviceaccount.com"

  depends_on = [module.installation]
}
