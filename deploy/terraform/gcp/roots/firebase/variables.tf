# The same inputs as the firebase module, which checks their shapes. See its
# variables.tf for what each one means. There is no remote state to read:
# fugaro update passes the installation's outputs as tfvars.

variable "project" {
  type = string
}

variable "database_region" {
  type = string
}

variable "fugaro_project" {
  type = string
}

variable "names" {
  type = object({
    signer_account_id = string
    minter_role_id    = string
    api_key           = string
  })
}

variable "manage_apis" {
  type     = bool
  default  = true
  nullable = false
}

variable "skip_apis" {
  type     = list(string)
  default  = []
  nullable = false
}

# Whether the FP's Firestore (default) database is there, as `fugaro update`
# reads it before this root is applied; the module's variables.tf states what it
# gates (the run index's composite indexes, RI2) and why its default is false.
variable "firestore_database_exists" {
  type     = bool
  default  = false
  nullable = false
}

variable "launchers" {
  type     = list(string)
  default  = []
  nullable = false
}

variable "operators" {
  type     = list(string)
  default  = []
  nullable = false
}

variable "viewers" {
  type     = list(string)
  default  = []
  nullable = false
}

variable "admins" {
  type     = list(string)
  default  = []
  nullable = false
}

variable "budget_admins" {
  type     = list(string)
  default  = []
  nullable = false
}

variable "history_account" {
  type = string
}

variable "coordinator_account" {
  type    = string
  default = ""
}

# The issuer's own account (launcher-does-not-mint plan task LM11): `fugaro
# update` writes the credentials service's account here once the installation
# root has created it; the people's row the switch beside it used to gate is
# gone (LM18). The module's variables.tf states what this one does; the default
# is what an installation that has not been updated carries.
variable "issuer_account" {
  type    = string
  default = ""
}

# The public mobile service's runtime account (mobile plan task P5; D2782 as
# amended by F31, O1, O8): the account the installation root creates, handed
# over here because the signer it signs AS is created here. `fugaro update`
# passes the installation root's own output; empty, while that service is off,
# creates neither the device-only signer nor a grant naming anyone.
variable "mobile_account" {
  type    = string
  default = ""
}

variable "mobile_signer_held" {
  type    = bool
  default = false
}

variable "workspace_service_account" {
  type    = string
  default = ""
}

variable "person_operator_account" {
  type     = string
  default  = ""
  nullable = false
}

variable "person_viewer_account" {
  type     = string
  default  = ""
  nullable = false
}
