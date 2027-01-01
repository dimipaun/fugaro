# The installation's image registries. None of them carries prevent_destroy:
# an Artifact Registry repository is recreatable (D3430,
# docs/ground-rules/delete-classes.md) -- an apply writes the repository
# again, and the images it held are rebuilt by a build or pulled from ghcr.io
# -- so a removal the managed gate admits has to be one this configuration can
# apply. A lifecycle block on one of these would abort the very apply the
# gate let through (reconciliation F40).

# The legacy registry holds the images the bootstrap built. It is declared
# only when fugaro update adopts one, so a fresh project never gets an empty
# one. Nothing writes it after migration, and it has no cleanup policy: its
# images are what a rollback runs.
resource "google_artifact_registry_repository" "legacy" {
  count = var.adopt_legacy_registry ? 1 : 0

  project       = var.project
  location      = var.region
  repository_id = var.names.legacy_registry
  format        = "DOCKER"
  labels        = { fugaro = "managed" }

  depends_on = [google_project_service.this]
}

# The base images, which only operators push. Cleanup deletes versions, not
# tags, and a keep policy wins over a delete, so no version tagged latest or
# dev-* (and none of the newest few) can be deleted.
resource "google_artifact_registry_repository" "base" {
  project       = var.project
  location      = var.region
  repository_id = var.names.base_registry
  format        = "DOCKER"
  labels        = { fugaro = "managed" }

  cleanup_policy_dry_run = var.registry_cleanup.dry_run

  dynamic "cleanup_policies" {
    for_each = var.registry_cleanup.enabled ? [1] : []
    content {
      id     = "keep-tagged"
      action = "KEEP"
      condition {
        tag_state    = "TAGGED"
        tag_prefixes = ["dev-", "latest"]
      }
    }
  }

  dynamic "cleanup_policies" {
    for_each = var.registry_cleanup.enabled ? [1] : []
    content {
      id     = "keep-recent"
      action = "KEEP"
      most_recent_versions {
        keep_count = var.registry_cleanup.keep_versions
      }
    }
  }

  dynamic "cleanup_policies" {
    for_each = var.registry_cleanup.enabled ? [1] : []
    content {
      id     = "delete-untagged"
      action = "DELETE"
      condition {
        tag_state  = "UNTAGGED"
        older_than = "${var.registry_cleanup.untagged_days * 86400}s"
      }
    }
  }

  depends_on = [google_project_service.this]
}

# The shared image registry: one repository per installation, holding the
# images every repository's builds share (design
# docs/forge-authorship-images/shared-images.md §2.6). Its writers, who can push and
# move tags, are the installation's build identity (build_identity.tf, B6) and
# the listed operators (iam.tf); only the build identity can delete a tag. A
# per-repository account granted here would reach every repository's shared images at once, so none is granted at all, and a
# job needs no reader — Cloud Run's own infrastructure pulls a job's image,
# not the account the container runs as (modules/compute/reaper.tf). The
# launchers are its readers (shared_launchers below): a local run pulls the
# image to the launcher's own machine.
#
# It holds the same kind of object the base registry does — a derived image
# tagged latest or candidate- — so it carries that registry's cleanup
# posture: cleanup deletes
# versions, not tags, a keep policy wins over a delete, so no version tagged
# latest (and none of the 3 newest) is ever deleted. Its policies are declared
# only while registry cleanup is on, as fugaro-base's are: --registry-cleanup
# off means this installation declares no cleanup policy at all, and it is the
# switch the plan and the console read. Its days and keep count are
# var.registry_cleanup's, the same two numbers fugaro-base's carry.
resource "google_artifact_registry_repository" "shared" {
  project       = var.project
  location      = var.region
  repository_id = "fugaro-shared-images-0829826e4aa4"
  format        = "DOCKER"
  labels        = { fugaro = "managed" }

  cleanup_policy_dry_run = var.registry_cleanup.dry_run

  dynamic "cleanup_policies" {
    for_each = var.registry_cleanup.enabled ? [1] : []
    content {
      id     = "keep-latest"
      action = "KEEP"
      condition {
        tag_state    = "TAGGED"
        tag_prefixes = ["latest"]
      }
    }
  }

  dynamic "cleanup_policies" {
    for_each = var.registry_cleanup.enabled ? [1] : []
    content {
      id     = "keep-recent"
      action = "KEEP"
      most_recent_versions {
        keep_count = 3
      }
    }
  }

  dynamic "cleanup_policies" {
    for_each = var.registry_cleanup.enabled ? [1] : []
    content {
      id     = "delete-untagged"
      action = "DELETE"
      condition {
        tag_state  = "UNTAGGED"
        older_than = "${14 * 86400}s"
      }
    }
  }

  dynamic "cleanup_policies" {
    for_each = var.registry_cleanup.enabled ? [1] : []
    content {
      id     = "delete-candidates"
      action = "DELETE"
      condition {
        tag_state    = "TAGGED"
        tag_prefixes = ["candidate-"]
        older_than   = "${2 * 86400}s"
      }
    }
  }

  depends_on = [google_project_service.this]
}

# A local run pulls the job's image to the launcher's machine
# (docs/local-runs). Read only, and on this repository alone.
resource "google_artifact_registry_repository_iam_member" "shared_launchers" {
  for_each = local.launcher_grantees

  project    = var.project
  location   = var.region
  repository = google_artifact_registry_repository.shared.repository_id
  role       = "roles/artifactregistry.reader"
  member     = each.value

  depends_on = [google_service_account.person_operator]
}

# The public Fugaro images from ghcr.io, cached for this installation's
# builds and jobs. It is a remote (pull-through) repository, not a copy:
# nothing writes it, the packages are public so it is unauthenticated, and
# it carries no cleanup policies — an eviction during an upstream outage
# would turn a warm pull into a 504 (design registry-remote-repository.md
# §2.3, §7). Upstream validation is left at its default (on), so a typo'd
# upstream URI fails the apply rather than a job's first pull (§2.3).
resource "google_artifact_registry_repository" "ghcr" {
  project       = var.project
  location      = var.region
  repository_id = var.names.ghcr_registry
  description   = "Public Fugaro images from ghcr.io, cached for this installation's builds and jobs"
  format        = "DOCKER"
  mode          = "REMOTE_REPOSITORY"
  labels        = { fugaro = "managed" }
  remote_repository_config {
    description = "ghcr.io"
    docker_repository {
      custom_repository {
        uri = "https://ghcr.io"
      }
    }
  }

  depends_on = [google_project_service.this]
}
