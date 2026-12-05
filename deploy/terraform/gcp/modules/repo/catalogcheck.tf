# The project's catalog check job may act as THIS repository's build account.
#
# Nothing uses that reach since B6 (D2301): every build the check submits runs
# as the project's build identity, and the actAs it needs is the installation's
# own (modules/installation/catalogcheck.tf's catalog_check_build_identity),
# while internal/backend/gcp/catalog.go's CatalogBuildSpec.check refuses every
# other account — so this member is a reach no caller can exercise.
#
# It stays because deleting a grant is an IAM change and those the owner
# decides (.claude/rules/terraform.md), not because the design still wants it:
# M2 retires the repository roots, and this grant dies with them (B6's own note
# in internal/infra/build_identity_test.go).
#
# The managed gate already names it — this resource is the finding
# `module.repo.google_service_account_iam_member.catalog_check_build[0]`, a
# roles/iam.serviceAccountUser grant whose member, the check job's account, is
# a kind of principal internal/infra/tf/cover.go's grantRules row does not
# carry (that row is toPeople|toAccounts). The warning is the record; widening
# the row would hide a real over-grant, and deleting the resource is the
# owner's call.
#
# Gated as before: the installation root applies before this root creates its
# build account, so this counts on the account the installation has deployed.
resource "google_service_account_iam_member" "catalog_check_build" {
  count = var.repo.derived_image && var.installation.catalog_check_service_account != "" ? 1 : 0

  service_account_id = google_service_account.build[0].name
  role               = "roles/iam.serviceAccountUser"
  member             = "serviceAccount:${var.installation.catalog_check_service_account}"
}
