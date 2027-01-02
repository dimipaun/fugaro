# One job-shape job (design docs/job-model/spec.md items 2 and 5; plan task
# J2b): the installation root calls this module once per (job shape,
# catalog entry) with its slice of terraform.tfvars.json's profile_jobs. The
# validation blocks check shapes only; nothing here derives a name, and
# nothing here reads a repository — a job-shape job serves every repository
# the project admits, so the repository arrives at launch, with the rest
# of the run identity, never at deploy (F25).

variable "project" {
  description = "The project ID."
  type        = string

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", var.project))
    error_message = "project must be a project ID: 6-30 characters of a-z, 0-9 and -, starting with a letter."
  }
}

variable "fugaro_project" {
  description = "The Fugaro project's name (not the GCP project ID, which is `project`). Every job's FUGARO_PROJECT must equal it, and its FUGARO_GCP_PROJECT must equal `project`."
  type        = string

  validation {
    condition     = can(regex("^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$", var.fugaro_project))
    error_message = "fugaro_project must be a project name: 1-40 characters of a-z, 0-9 and -, starting and ending with a letter or digit."
  }
}

variable "region" {
  description = "The region the job runs in."
  type        = string

  validation {
    condition     = can(regex("^[a-z]+-[a-z]+[0-9]+$", var.region))
    error_message = "region must be a region name such as us-east5."
  }
}

# The one service account every job-shape job runs as (J2a), as its email. It is
# a variable rather than a literal here because the account is the
# installation root's resource: this module creates none, and a second
# spelling of the address would be a second thing to keep in step with
# internal/infra/tf.ProfileJobAccountID and identitywire.ProfileJobAccountID,
# which the Terraform suite holds to each other
# (TestSharedAccountHasNoGrants).
variable "service_account" {
  description = "The email of the one service account every job-shape job runs as (the installation root's fugaro-profile-job account)."
  type        = string

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]@[a-z][a-z0-9-]{4,28}[a-z0-9]\\.iam\\.gserviceaccount\\.com$", var.service_account))
    error_message = "service_account must be a service account email, <account-id>@<project>.iam.gserviceaccount.com."
  }
}

# The credentials service's account as an IAM member, or "" while the service
# is off: the one principal that may start the job.
variable "launch_member" {
  description = "The member that may start every job-shape job (the credentials service's account), or an empty string when the service is off."
  type        = string
  default     = ""

  validation {
    condition     = var.launch_member == "" || can(regex("^serviceAccount:[a-z][a-z0-9-]{4,28}[a-z0-9]@[a-z][a-z0-9-]{4,28}[a-z0-9]\\.iam\\.gserviceaccount\\.com$", var.launch_member))
    error_message = "launch_member must be empty or a serviceAccount: member."
  }
}

# The same account again where the installation opted in to Cloud Batch, or "".
# It is a switch of its own, so an installation that did not opt in plans nothing.
variable "read_member" {
  description = "The member that may read every job-shape job (the credentials service's account, for a Batch launch), or an empty string without the Batch opt-in."
  type        = string
  default     = ""

  validation {
    condition     = var.read_member == "" || can(regex("^serviceAccount:[a-z][a-z0-9-]{4,28}[a-z0-9]@[a-z][a-z0-9-]{4,28}[a-z0-9]\\.iam\\.gserviceaccount\\.com$", var.read_member))
    error_message = "read_member must be empty or a serviceAccount: member."
  }
}

variable "job" {
  description = "One job-shape job: one entry of the installation tfvars' profile_jobs, keyed by its Cloud Run job name. It carries no repository, no forge, no account, no secret mount and no timeout of its own (design docs/job-model/spec.md items 2, 5 and 6)."
  type = object({
    profile = string
    entry   = string
    job     = string
    image   = string
    cpu     = string
    memory  = string
    # Cloud Run's maximum task timeout (internal/backend/gcp's
    # MaxTaskTimeout): the run's own timeout is written on the execution at
    # launch and is always shorter, so this one decides nothing.
    task_timeout_s = number
    env            = map(string)
  })

  validation {
    condition     = can(regex("^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$", var.job.job))
    error_message = "job.job must be a job name: 1-63 characters of a-z, 0-9 and -, starting with a letter."
  }

  validation {
    condition     = can(regex("^fugaro-p-[a-z0-9-]+$", var.job.job)) && length(var.job.profile) > 0 && length(var.job.entry) > 0
    error_message = "job.job must be a job-shape job name (fugaro-p-<profile>-<entry>-<hash>), with its profile and its catalog entry set: every job name carries an entry, the catalog's default one included (F13)."
  }

  validation {
    condition     = length(var.job.image) > 0 && length(var.job.cpu) > 0 && length(var.job.memory) > 0
    error_message = "job.image, cpu and memory must be set."
  }

  validation {
    condition     = var.job.task_timeout_s >= 1 && floor(var.job.task_timeout_s) == var.job.task_timeout_s
    error_message = "job.task_timeout_s must be a whole number of seconds, at least 1."
  }

  # The entry is a Cloud Run label value (job.tf writes it as fugaro_entry),
  # and a label value is at most 63 characters of a-z, 0-9, '_' and '-'. A
  # catalog entry's name is held to config.ValidCatalogName by the reader that
  # built this entry; this is the fence that keeps a hand-edited tfvars from
  # planning a job Cloud Run refuses.
  validation {
    condition     = can(regex("^[a-z0-9_-]{1,63}$", var.job.entry))
    error_message = "job.entry must be a Cloud Run label value: 1-63 characters of a-z, 0-9, _ and -."
  }
}
