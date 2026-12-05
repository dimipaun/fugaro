# The repository's build account: fugaro image build and the daily check
# submit builds as it, and the check job runs as it. Every grant is a
# member resource, scoped to this repository where the resource allows.

locals {
  # The classes of secret the credentials service SERVES to this repository's
  # builds (B4.9, the S4 flip; D2076, D2077): a class named here is served, so
  # a switched repository's build request names none of that class's secrets
  # and its build account keeps no secretAccessor on them — the credential step
  # asks the installation's credentials service for the git credential and,
  # with it, for the workflow's own build secrets (B4.5's fetch).
  #
  # The members are config.BuildSecretClassGit and
  # config.BuildSecretClassBuild, and this literal is held to
  # config.BuildServedSecretClasses by deploy/terraform's
  # TestBuildServedClassesMatchTheModule, the way the module's other flip lists
  # are held to theirs: Terraform cannot ask Go.
  #
  # It carries "git" alone: "build" was withdrawn (2026-12-05) because the
  # build account cannot mint the ID token the service asks for, so the build
  # mounts its credentials again. The empty list is the inert state, and
  # it is what the release before this one planned: with it empty both gates
  # below are false whatever Go wrote, so this file plans exactly what it
  # planned before it knew about the service. Filled, what it moves is one
  # accessor list and one check mount, and only for a repository the block is
  # present for — the gate below reads credentials_service, whose presence is
  # the service's address, so a `vertex` repository's build fetches both
  # credentials at that address too (G9, D147, D3326): the container its
  # request would otherwise name is the installation's fugaro_p_<name> copy,
  # which Go stopped deriving (D3324) and the next update retires, so a
  # request still naming it is one Cloud Build refuses.
  build_served_secret_classes = ["git"]

  # The build's own mounts leave with the class "build" (D2077): the build
  # account's accessor list, the request's availableSecrets and the build
  # step's secrets all go together, and the request carries no secret ID the
  # account may no longer read.
  build_mounts_served = var.installation.credentials_service != null && contains(local.build_served_secret_classes, "build")

  # The check job's mount leaves with EITHER class: the job runs as the build
  # account and mounts the repository's git credential (the class "git"), and
  # that credential's accessor is the build account's own, which the class
  # "build" takes away with the rest of the list — a job that mounted a secret
  # its account may not read is a job Cloud Run refuses to create (C2.3).
  check_mount_served = var.installation.credentials_service != null && length(local.build_served_secret_classes) > 0
}

resource "google_service_account" "build" {
  count = var.repo.derived_image ? 1 : 0

  project      = var.project
  account_id   = var.repo.build_service_account.account_id
  display_name = var.repo.build_service_account.display_name
}

# The provider credential and the workflows' build secrets, each at the
# secret level. local.secrets, not google_secret_manager_secret.this, so a
# name Readiness resolved to a project-wide container grants the build
# account access to that same container (design §5).
#
# The list goes whole once this repository's builds carry the service's address
# (B4.9, D2076, D2077): the request names none of these secrets any more, so an
# accessor kept here would be one nothing reads, and the check job's own mount
# leaves with it (check.tf).
resource "google_secret_manager_secret_iam_member" "build" {
  for_each = toset(var.repo.derived_image && !local.build_mounts_served ? var.repo.build_secrets : [])

  project   = var.project
  secret_id = local.secrets[each.value]
  role      = "roles/secretmanager.secretAccessor"
  member    = google_service_account.build[0].member
}

# Writer on its own registry only; no admin role is ever granted.
resource "google_artifact_registry_repository_iam_member" "build_images" {
  count = var.repo.derived_image ? 1 : 0

  project    = var.project
  location   = google_artifact_registry_repository.images[0].location
  repository = google_artifact_registry_repository.images[0].repository_id
  role       = "roles/artifactregistry.writer"
  member     = google_service_account.build[0].member
}

# The installation's tag mover role (tags.delete only), on its own registry
# only: writer lacks tags.delete, which the build's promote needs to move an
# existing :latest, and its untag to remove the candidate tag.
resource "google_artifact_registry_repository_iam_member" "build_tag_mover" {
  count = var.repo.derived_image ? 1 : 0

  project    = var.project
  location   = google_artifact_registry_repository.images[0].location
  repository = google_artifact_registry_repository.images[0].repository_id
  role       = var.installation.role_ids.tag_mover
  member     = google_service_account.build[0].member
}

# Only operators write the base images, which every repository's build
# runs while holding that repository's credential.
resource "google_artifact_registry_repository_iam_member" "build_base" {
  count = var.repo.derived_image ? 1 : 0

  project    = var.project
  location   = var.region
  repository = var.installation.base_registry
  role       = "roles/artifactregistry.reader"
  member     = google_service_account.build[0].member
}

# The remote repository holds the ghcr.io images the derived build pulls
# through it: its own step image and the FROM it builds on (design §6). It
# is a reader there like it is on fugaro-base, which stays for custom
# bases (design §5.2).
resource "google_artifact_registry_repository_iam_member" "build_ghcr" {
  count = var.repo.derived_image ? 1 : 0

  project    = var.project
  location   = var.region
  repository = var.installation.ghcr_registry
  role       = "roles/artifactregistry.reader"
  member     = google_service_account.build[0].member
}

resource "google_project_iam_member" "build" {
  for_each = var.repo.derived_image ? {
    log_writer      = "roles/logging.logWriter"
    build_submitter = var.installation.role_ids.build_submitter
  } : {}

  project = var.project
  role    = each.value
  member  = google_service_account.build[0].member
}

# The installation's credentials service, once it has one (D2076, D2077): the
# build account may invoke it, and this module's own files give no other Cloud
# Run service a member — one member, the build account, roles/run.invoker, on
# that one service. B4.5 moves the build's git credential and its secret fetch
# there, and an account that cannot invoke the service is a build whose clone
# step has no credential left at all.
#
# Inert until B4.5 reads from it: today the credential comes from the secret
# accessor above and from the request's own secrets, so this grant changes
# nothing a build does. Which of the accounts allowed to call the service are
# served, and with what, is the service's own ID-token check (Q6): IAM says who
# may call it, the service says who is answered.
#
# It is granted on the ADDRESS (credentials_service present) and not on the
# serves fact: a build fetches the credentials from the service exactly where
# this file took its accessors away, and the accessors go with the address —
# the `vertex` repository included, whose build fetches where a served one's
# does (IS6). An account that could not invoke the service is a build whose
# clone step has no credential left at all. The serves fact gates what the
# SERVICE holds for this repository's job (D2074), which is not this resource.
# The workflow module's own invoker grant reads the address too, and every
# other account allowed to call the service is judged by the service's own
# ID-token check.
resource "google_cloud_run_v2_service_iam_member" "build_credentials" {
  count = var.repo.derived_image && var.installation.credentials_service != null ? 1 : 0

  project  = var.project
  location = var.installation.credentials_service.region
  name     = var.installation.credentials_service.name
  role     = "roles/run.invoker"
  member   = google_service_account.build[0].member
}

# A build that names this account needs actAs on it, and on nothing else.
resource "google_service_account_iam_member" "build_self" {
  count = var.repo.derived_image ? 1 : 0

  service_account_id = google_service_account.build[0].name
  role               = "roles/iam.serviceAccountUser"
  member             = google_service_account.build[0].member
}

# Operators submit the repository's builds, so they act as its account,
# which amounts to reading its secrets.
resource "google_service_account_iam_member" "operator_build" {
  for_each = var.repo.derived_image ? toset(var.installation.operators) : toset([])

  service_account_id = google_service_account.build[0].name
  role               = "roles/iam.serviceAccountUser"
  member             = each.value
}

# The copied catalog definitions (builds/catalog/), read-only: a build reads
# the definition PIC3 copied for the entry it is building, and never writes
# one. The condition is computed here from the bucket's own name rather than
# passed in, because it has no slug: every repository's build account reads
# the same project-wide copy, so the prefix is the constant
# gcp.CatalogBucketPrefix and the clause gcp.CatalogReadCondition builds (the
# roots/repo test pins this expression, and internal/infra/tf refuses the
# binding if it changes). objectViewer and not objectUser is the property
# that matters: a build account that could write a definition could make
# every other repository's jobs run an image of its choosing.
resource "google_storage_bucket_iam_member" "catalog_read" {
  count = var.repo.derived_image ? 1 : 0

  bucket = var.installation.runs_bucket
  role   = "roles/storage.objectViewer"
  member = google_service_account.build[0].member

  condition {
    title      = "fugaro-catalog-read-${google_service_account.build[0].account_id}"
    expression = "resource.name.startsWith(\"projects/_/buckets/${var.installation.runs_bucket}/objects/builds/catalog/\")"
  }
}

# builds/<slug>/ only: the build records and the check's decisions. The
# condition is the input byte for byte.
resource "google_storage_bucket_iam_member" "build" {
  count = var.repo.derived_image ? 1 : 0

  bucket = var.installation.runs_bucket
  role   = "roles/storage.objectUser"
  member = google_service_account.build[0].member

  condition {
    title      = var.repo.build_bucket_condition.title
    expression = var.repo.build_bucket_condition.expression
  }
}

# IM3 gave the build account and its grants a count (var.repo.derived_image),
# which moves each address from name to name[0]. These blocks re-identify the
# objects a state written before it holds, so the update after that release
# moves them instead of planning their destroy. A repository that runs no image
# of its own has no instance under either address, and there the blocks are
# inert -- the count is 0, and nothing is in the state to move.
moved {
  from = google_service_account.build
  to   = google_service_account.build[0]
}

moved {
  from = google_service_account_iam_member.build_self
  to   = google_service_account_iam_member.build_self[0]
}

moved {
  from = google_artifact_registry_repository_iam_member.build_images
  to   = google_artifact_registry_repository_iam_member.build_images[0]
}

moved {
  from = google_artifact_registry_repository_iam_member.build_tag_mover
  to   = google_artifact_registry_repository_iam_member.build_tag_mover[0]
}

moved {
  from = google_artifact_registry_repository_iam_member.build_base
  to   = google_artifact_registry_repository_iam_member.build_base[0]
}

moved {
  from = google_artifact_registry_repository_iam_member.build_ghcr
  to   = google_artifact_registry_repository_iam_member.build_ghcr[0]
}

moved {
  from = google_storage_bucket_iam_member.build
  to   = google_storage_bucket_iam_member.build[0]
}

moved {
  from = google_storage_bucket_iam_member.catalog_read
  to   = google_storage_bucket_iam_member.catalog_read[0]
}
