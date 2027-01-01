# The two shared accounts a signed-in person's commands act as: one for
# operators, one for viewers, however many people sign in. The public service
# lends 10-minute tokens of them. Each is one more member of the grants its
# role's people hold, and the grants themselves stay in the files of what they
# are on.

locals {
  # Literals, not the accounts' own attributes: a for_each needs them known at plan time.
  person_operator_members = local.credentials_service_on ? toset(["serviceAccount:fugaro-person-operator@${var.project}.iam.gserviceaccount.com"]) : toset([])
  person_viewer_members   = local.credentials_service_on ? toset(["serviceAccount:fugaro-person-viewer@${var.project}.iam.gserviceaccount.com"]) : toset([])

  # Never the source of a list of people: those read var.launchers and var.viewers.
  launcher_grantees = setunion(toset(var.launchers), local.person_operator_members)
  viewer_grantees   = setunion(toset(var.viewers), local.person_viewer_members)
}

resource "google_service_account" "person_operator" {
  count = local.credentials_service_on ? 1 : 0

  project      = var.project
  account_id   = "fugaro-person-operator"
  display_name = "Fugaro signed-in operators"

  depends_on = [google_project_service.this]
}

resource "google_service_account" "person_viewer" {
  count = local.credentials_service_on ? 1 : 0

  project      = var.project
  account_id   = "fugaro-person-viewer"
  display_name = "Fugaro signed-in viewers"

  depends_on = [google_project_service.this]
}

# The launchers' write, on a row of its own: iam.tf's runs_launcher stays people only.
resource "google_storage_bucket_iam_member" "person_operator_runs" {
  count = local.credentials_service_on ? 1 : 0

  bucket = google_storage_bucket.runs.name
  role   = "roles/storage.objectUser"
  member = google_service_account.person_operator[0].member

  condition {
    title      = var.launcher_bucket_condition.title
    expression = var.launcher_bucket_condition.expression
  }
}

# The public service mints for these two accounts and for no other, never on the
# project: it is the one caller anybody on the internet can reach.
resource "google_service_account_iam_member" "person_operator_token_creator" {
  count = local.mobile_on["account"] ? 1 : 0

  service_account_id = "projects/${var.project}/serviceAccounts/fugaro-person-operator@${var.project}.iam.gserviceaccount.com"
  role               = "roles/iam.serviceAccountTokenCreator"
  member             = google_service_account.mobile[0].member

  depends_on = [google_service_account.person_operator]
}

resource "google_service_account_iam_member" "person_viewer_token_creator" {
  count = local.mobile_on["account"] ? 1 : 0

  service_account_id = "projects/${var.project}/serviceAccounts/fugaro-person-viewer@${var.project}.iam.gserviceaccount.com"
  role               = "roles/iam.serviceAccountTokenCreator"
  member             = google_service_account.mobile[0].member

  depends_on = [google_service_account.person_viewer]
}
