# fugaro update reads these with terraform output -json and passes them to
# each repository root.

output "project_name" {
  value = module.installation.project_name
}

output "runs_bucket" {
  value = module.installation.runs_bucket
}

output "registry_host" {
  value = module.installation.registry_host
}

output "base_registry" {
  value = module.installation.base_registry
}

output "ghcr_registry" {
  value = module.installation.ghcr_registry
}

output "shared_registry" {
  value = module.installation.shared_registry
}

output "legacy_registry" {
  value = module.installation.legacy_registry
}

output "scheduler_service_account" {
  value = module.installation.scheduler_service_account
}

output "role_ids" {
  value = module.installation.role_ids
}

output "launchers" {
  value = module.installation.launchers
}

output "operators" {
  value = module.installation.operators
}

output "viewers" {
  value = module.installation.viewers
}

output "log_view" {
  value = module.installation.log_view
}

output "registry_cleanup_dry_run" {
  value = module.installation.registry_cleanup_dry_run
}

output "history_service_account" {
  value = module.installation.history_service_account
}

output "history_job" {
  value = module.installation.history_job
}

output "coordinator_service_account" {
  value = module.installation.coordinator_service_account
}

output "coordinator_job" {
  value = module.installation.coordinator_job
}

output "credentials_service" {
  value = module.installation.credentials_service
}

output "intake" {
  value = module.installation.intake
}

output "voice_service" {
  value = module.installation.voice_service
}

output "catalog_check_service_account" {
  value = module.installation.catalog_check_service_account
}

output "mobile_service_account" {
  value = module.installation.mobile_service_account
}

output "person_operator_account" {
  value = module.installation.person_operator_account
}

output "person_viewer_account" {
  value = module.installation.person_viewer_account
}

output "mobile_service_config" {
  value = module.installation.mobile_service_config
}
