# The repository's own image registry. Its build account is its only
# writer, so another repository's leaked build token can't overwrite this
# one's images.
#
# Cleanup deletes versions, not tags, and a keep policy wins over a delete,
# so no version tagged latest (and none of the 3 newest) is ever deleted.
# The build's removal of the candidate- tag after promoting is best-effort
# and normally refused, so the candidate- rule is what clears old candidates
# once they are neither latest nor among the newest.
resource "google_artifact_registry_repository" "images" {
  count = var.repo.derived_image ? 1 : 0

  project       = var.project
  location      = var.region
  repository_id = var.repo.registry.repository_id
  format        = "DOCKER"
  labels = {
    fugaro      = "managed"
    fugaro_repo = var.repo.label
  }

  cleanup_policy_dry_run = var.repo.registry.cleanup_dry_run

  cleanup_policies {
    id     = "keep-latest"
    action = "KEEP"
    condition {
      tag_state    = "TAGGED"
      tag_prefixes = ["latest"]
    }
  }

  cleanup_policies {
    id     = "keep-recent"
    action = "KEEP"
    most_recent_versions {
      keep_count = 3
    }
  }

  cleanup_policies {
    id     = "delete-untagged"
    action = "DELETE"
    condition {
      tag_state  = "UNTAGGED"
      older_than = "${14 * 86400}s"
    }
  }

  cleanup_policies {
    id     = "delete-candidates"
    action = "DELETE"
    condition {
      tag_state    = "TAGGED"
      tag_prefixes = ["candidate-"]
      older_than   = "${2 * 86400}s"
    }
  }

  # No prevent_destroy, and none on any registry of this tree: an Artifact
  # Registry repository is recreatable (D3430,
  # docs/ground-rules/delete-classes.md) -- the same apply writes the repository
  # again and a build puts its images back -- so a removal the managed gate
  # admits has to be one this configuration can apply. A lifecycle block here
  # would abort the very apply the gate let through (reconciliation F40).
}

# Operators pull the repository's images, to inspect or smoke them by hand.
# There is no such registry on a repository the catalog covers, so the grant
# leaves with it.
resource "google_artifact_registry_repository_iam_member" "operator_images" {
  for_each = var.repo.derived_image ? toset(var.installation.operators) : toset([])

  project    = var.project
  location   = google_artifact_registry_repository.images[0].location
  repository = google_artifact_registry_repository.images[0].repository_id
  role       = "roles/artifactregistry.reader"
  member     = each.value
}

# Writer on the installation's shared image registry, and on nothing else: a
# shared image is built by this repository's own build, from this repository's
# own checkout, and pushed into the one repository every repository's shared
# images live in (design docs/forge-authorship-images/shared-images.md §2.6,
# §11). Writer and not admin, exactly as on this repository's own registry:
# the build creates versions and pushes them, and deleting one is a permission
# it does not hold. Moving a tag is the grant below.
resource "google_artifact_registry_repository_iam_member" "build_shared" {
  count = var.repo.derived_image ? 1 : 0

  project    = var.project
  location   = var.region
  repository = var.installation.shared_registry
  role       = "roles/artifactregistry.writer"
  member     = google_service_account.build[0].member
}

# The installation's tag mover role (artifactregistry.tags.delete and nothing
# else), on the shared registry beside the writer above: writer lacks
# tags.delete, and moving a tag there needs it — gcloud artifacts docker tags
# add deletes the old tag before it creates the new one. A shared image's
# promote moves latest, and a catalog image (D1152) moves latest and its
# content tag, which is the definition's own sha256 and so is moved again by
# every rebuild of an unchanged definition. It is the same grant the build
# account holds on its own registry (modules/repo/build.tf's build_tag_mover),
# on the one other repository it writes. No version or package delete: a build
# can remove a tag there, never an image.
resource "google_artifact_registry_repository_iam_member" "build_shared_tag_mover" {
  count = var.repo.derived_image ? 1 : 0

  project    = var.project
  location   = var.region
  repository = var.installation.shared_registry
  role       = var.installation.role_ids.tag_mover
  member     = google_service_account.build[0].member
}

# Each of this repository's job accounts reads the shared registry, and reads
# it only: a job on a shared image pulls it from there, and the build is the
# one writer (design §11). The check job is not here: it runs as the build
# account, which the writer grant above already covers.
resource "google_artifact_registry_repository_iam_member" "job_shared" {
  for_each = { for name, w in module.workflow : name => "serviceAccount:${w.service_account}" }

  project    = var.project
  location   = var.region
  repository = var.installation.shared_registry
  role       = "roles/artifactregistry.reader"
  member     = each.value
}

# IM3 gave the registry and its grants on the shared registry a count
# (var.repo.derived_image), which moves each address from name to name[0].
# These blocks re-identify the objects a state written before it holds, so the
# update after that release moves them instead of planning their destroy. A
# repository that runs no image of its own has no instance under either
# address, and there the blocks are inert -- the count is 0, and nothing is in
# the state to move.
moved {
  from = google_artifact_registry_repository.images
  to   = google_artifact_registry_repository.images[0]
}

moved {
  from = google_artifact_registry_repository_iam_member.build_shared
  to   = google_artifact_registry_repository_iam_member.build_shared[0]
}

moved {
  from = google_artifact_registry_repository_iam_member.build_shared_tag_mover
  to   = google_artifact_registry_repository_iam_member.build_shared_tag_mover[0]
}
