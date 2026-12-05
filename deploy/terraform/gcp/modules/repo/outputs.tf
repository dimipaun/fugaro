output "jobs" {
  description = "Each workflow's job name, or null while its job isn't deployed."
  value       = { for k, w in module.workflow : k => w.job }
}

output "service_accounts" {
  description = "Each workflow's job account email."
  value       = { for k, w in module.workflow : k => w.service_account }
}

output "build_service_account" {
  description = "The build account's email, or null for a repository the catalog covers."
  value       = var.repo.derived_image ? google_service_account.build[0].email : null
}

output "registry" {
  description = "The repository's image registry ID, or null for a repository the catalog covers."
  value       = var.repo.derived_image ? google_artifact_registry_repository.images[0].repository_id : null
}

output "check_job" {
  description = "The check job's name, or null when every workflow's check is off or the check job isn't deployed yet."
  value       = local.deploy_check ? google_cloud_run_v2_job.check[0].name : null
}
