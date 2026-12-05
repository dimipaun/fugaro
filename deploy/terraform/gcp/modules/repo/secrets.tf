# The repository's secret containers. They hold no value here: values are
# added with fugaro secrets set, so none ever reaches Terraform or its
# state. The labels are the marks fugaro secrets set checks.
#
# No per-job mount is here (those are the workflow module's, workflows.tf), so
# nothing of this file goes with the per-repository jobs (J5c): a profile job
# fetches a workflow secret's value from the service at bootstrap, so the
# container it is read from stays.
resource "google_secret_manager_secret" "this" {
  for_each = var.repo.secrets

  project   = var.project
  secret_id = each.value
  labels = {
    fugaro        = "managed"
    fugaro_repo   = var.repo.label
    fugaro_secret = each.key
  }

  # A container the CLI created is replicated in the installation's region, and
  # replication is creation-time only: a differing value here would plan a
  # replacement, which prevent_destroy refuses and which deletes every version
  # first. So the field is ignored below, and this block decides only a
  # container Terraform itself creates.
  replication {
    user_managed {
      replicas {
        location = var.region
      }
    }
  }

  lifecycle {
    prevent_destroy = true
    ignore_changes  = [replication]
  }
}

locals {
  # Every (secret, operator) pair, for the operator grants below.
  operator_secrets = { for p in setproduct(keys(var.repo.secrets), var.installation.operators) : "${p[0]} ${p[1]}" => { secret = p[0], member = p[1] } }
}

# Operators store values and read the secrets' metadata, never their values.
resource "google_secret_manager_secret_iam_member" "operator" {
  for_each = merge(
    { for k, v in local.operator_secrets : "${k} secretVersionAdder" => merge(v, { role = "roles/secretmanager.secretVersionAdder" }) },
    { for k, v in local.operator_secrets : "${k} viewer" => merge(v, { role = "roles/secretmanager.viewer" }) },
  )

  project   = var.project
  secret_id = google_secret_manager_secret.this[each.value.secret].secret_id
  role      = each.value.role
  member    = each.value.member
}
