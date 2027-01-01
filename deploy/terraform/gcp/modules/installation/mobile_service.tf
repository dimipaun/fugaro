# The public mobile service (mobile plan task P5; D2782 as amended by F31, O8):
# a SECOND Cloud Run service of the credentials service's own image, running
# beside it and reached by anybody, which is where the mobile pairing, refresh
# and restore endpoints live. credentials.tf's service stays private and its
# invoker grant is untouched.
#
# WHY A SECOND SERVICE AT ALL, AND NOT ROUTES ON THE FIRST. F31 is the finding:
# credentials.tf's service requires IAM and grants the invoker to named classes
# alone, and it never grants it to allUsers — that is the shape every run's call
# passes through, with every model credential of the installation behind it. A
# phone has no Google IAM identity to present (it holds a Firebase ID token, an
# identity of the Firebase project, which the front end cannot check), so the
# only way a device reaches a Cloud Run service is an unauthenticated invoker
# binding — and that binding on the credentials service would put the bundle
# behind a URL anyone may call. So the endpoints are served by the same image,
# the same pin and the same code, from a service whose ONLY grant is the reach
# they need. There is no mobile image of its own: this is the binary the
# credentials service runs, started in its `mobile` mode (the args below), which
# mounts the allowlisted mobile routes and none of the existing ones (I1 owns
# what that mode mounts, and its cross-class test is the other half of this
# file's promise).
#
# WHAT THE TWO CALLER CLASSES ARE, and why the fence is not IAM. The private
# service's callers are the installation's own jobs, operators and launchers:
# named Google identities, and IAM is the fence. This service's caller is a
# PHONE: it presents a Firebase ID token or a K3-signed assertion, and the first
# thing the process does with a request is verify it (the Verifier of C1/P1 for
# pairing and restore, the Firebase ID token for the mobile routes' own reads)
# before any route acts. So the invoker binding admits a caller to the
# CONTAINER, and the process is the gate — the front door's own arrangement
# (coordinator.tf) and the hop's (voice.tf).
#
# THE COST, STATED PLAINLY. Any host on the internet can reach this service and
# make it do work: a call with no token, a forged one or an expired one all
# reach the container, and each costs a Cloud Run request plus, on the paths
# that get as far as a database read, an RTDB read. What it must never reach is
# a model credential: this process holds no bundle read (the container below
# carries no Secret Manager grant, and the account holds none), so the worst an
# unauthenticated flood costs is a cold start and three instances' money. That is the trade the
# owner weighed and confirmed (O8), and the reviewer tier of this task exists to
# re-weigh it.
#
# TWO SWITCHES. var.credentials_service null means there is no service to run and
# nothing here is created. var.enable_mobile_service (D2782 as amended by F31,
# O8) is the second: `fugaro update` sets it once it can carry the service, on every
# installation. The phone-access switch is not it: the service reads that one from
# the database on every call. The process refuses to start without its deployment node in the
# database, so `fugaro update` publishes that node before the apply that creates
# the service (internal/cli/update_mobile.go, UP1).
#
# ITS OWN APPLY. The update applies this service last and on its own, so one an
# organisation policy refuses, or one that never gets healthy, costs a warning
# and not the upgrade. Every other apply of this root must then leave
# the service alone: var.mobile_service_held names the parts an unfinished apply
# left, which stay as they are, and var.mobile_service_config is what the
# running service was last given, so an image move reaches it in its own apply.
#
# NOTHING TURNS IT OFF: with phones off it still signs people's computers in.
#
# ITS GRANTS, and the whole of them. The runtime account (below) holds
# roles/iam.serviceAccountTokenCreator on the two shared accounts signed-in
# people act as, on those accounts and never on the project (person_accounts.tf),
# and iam.serviceAccounts.signJwt on
# the DEVICE-ONLY signer account of the Firebase project — a second signer
# created beside the runs' own (modules/firebase/iam.tf), because Firebase
# accepts a custom token only from an account of the Firebase project and an
# installation can span two. That signJwt is NOT written here: it is written in
# the file that creates the signer and the account it signs as, handed over as
# var.mobile_account, because `fugaro update` applies this root BEFORE the
# Firebase stage (internal/cli/init_stages.go) and a plan that bound a role on
# an account of another root would fail the update that first carried it
# (mobile_token_minter's comment in iam.tf states the ordering and what closing
# it cost). O8's correction is what a reader of this file has to take away:
# signJwt is the widest grant in this tree, it signs ANY claim set for ANY uid,
# and IAM cannot limit which claims a signer signs. What makes this account's
# reach the devices' is the process's route allowlist (no route takes a
# caller-chosen uid or claim) and the tests over it; the account's own
# separation buys a key that can be disabled alone and an audit trail of its
# own, and nothing more. SECURITY.md states the residual risk (D1).
#
# NO DATABASE ROLE. It reaches the database with a Firebase token it signs for its
# own identity, and the database's rules give that identity its session nodes alone
# (internal/budget/rules, PublicServiceUID). An IAM role there bypasses the rules,
# so a break-in would write the roster. credentials.tf keeps an earlier release's
# binding until the revision that needs none serves.

locals {
  # Both switches, and the reason it is a local rather than a repeat of the
  # condition: this service IS the credentials service's image, its sibling and
  # its second face, so an installation that turns the credentials service off
  # turns this off with it, whatever its own switch says. One spelling, three
  # resources (the account, the service and the public binding here).
  mobile_service_on = local.credentials_service_on && var.enable_mobile_service && var.mobile_service_held == null

  # The parts one by one: all of them where the switch decides, and otherwise the
  # ones the state already holds.
  mobile_on = {
    for part in ["account", "service", "public", "ring", "key", "role"] :
    part => local.mobile_service_on || (local.credentials_service_on && contains(coalesce(var.mobile_service_held, []), part))
  }

  mobile_config = var.mobile_service_config != null ? var.mobile_service_config : try({
    image            = var.credentials_service.image
    firebase_project = var.credentials_service.firebase_project
    rtdb_url         = var.credentials_service.rtdb_url
    url              = var.credentials_service.url
    job_accounts     = var.credentials_service.job_accounts
    implicit_admins  = var.credentials_service.implicit_admins
    firebase_api_key = null
    attempt          = null
  }, null)
}

# The runtime account. It holds no bundle read and no project role of its own:
# its grants are the ones listed above, and that is the whole of its reach. Nobody
# is granted actAs on it
# (history.tf's rule, and credentials.tf's for the same reason): whoever could
# deploy a revision as this account could mint a device token for any uid.
resource "google_service_account" "mobile" {
  count = local.mobile_on["account"] ? 1 : 0

  project      = var.project
  account_id   = "fugaro-mobile"
  display_name = "Fugaro mobile service"

  lifecycle {
    precondition {
      condition     = var.credentials_service != null
      error_message = "the mobile service's account needs var.credentials_service"
    }
  }

  depends_on = [google_project_service.this]
}

# The service itself: the credentials image, this time in its mobile mode, and
# the ONE public service of this installation.
#
# The name and the account are literals of this file rather than members of
# var.credentials_service. The account is the one that may mint a device token
# for any uid, and a name an operator's hand-edited tfvars could move is a name
# a review screen cannot read; the service follows the same rule so that a
# reader of a plan knows which public endpoint they are looking at.
resource "google_cloud_run_v2_service" "mobile" {
  count = local.mobile_on["service"] ? 1 : 0

  project  = var.project
  location = var.region
  name     = "fugaro-mobile"
  labels = {
    fugaro      = "managed"
    fugaro_role = "mobile"
  }
  ingress = "INGRESS_TRAFFIC_ALL"

  # IAM is required and stated, exactly as on every other service of this tree:
  # the reachability of this one is the PUBLIC BINDING BELOW and not the flag's
  # default, so a later change of the provider's default cannot open it
  # silently, and the grant that admits everyone is a resource a reviewer reads
  # in the plan. Setting this flag true instead would be the same reachability
  # carried by an attribute nobody looks for — the direction voice.tf and
  # coordinator.tf both refuse.
  invoker_iam_disabled = false

  # The service-level scaling, written out beside the template's for the reason
  # credentials.tf states: a managed project's gate prices a Cloud Run service
  # by its minimum instance count at BOTH levels, and an attribute the provider
  # computes is unknown at plan time, so a service that states only one is
  # refused as unpriceable. Zero is also the shape this service has: a device's
  # pairing is a rare call, and nothing here keeps an instance warm.
  scaling {
    scaling_mode       = "AUTOMATIC"
    min_instance_count = 0
  }

  deletion_protection = false

  template {
    # A revision that never started is in the state as if it had, so only a
    # template that differs makes Cloud Run try again; the old one serves meanwhile.
    labels = merge({
      fugaro      = "managed"
      fugaro_role = "mobile"
    }, local.mobile_config.attempt == null ? {} : { fugaro_attempt = tostring(local.mobile_config.attempt) })
    service_account = google_service_account.mobile[0].email
    timeout         = "300s"

    # Anyone can call this service, so the maximum is what bounds a flood's
    # cost; three instances serve far more pairings than one installation has.
    scaling {
      min_instance_count = 0
      max_instance_count = 3
    }

    containers {
      image = local.mobile_config.image

      # The mode, and the one thing that tells this service from the private one
      # running the same pin: that image's default command is the credentials
      # service, so without these args a public URL would serve the credentials
      # routes as this account — the outcome F31 exists to prevent. `args`
      # replaces the image's command and no part of its entrypoint, so the
      # process is `fugaro credentials serve --mobile`
      # (internal/cli/credentials_serve.go, whose mobile mode mounts the
      # allowlisted mobile routes and none of the existing ones — I1).
      args = ["credentials", "serve", "--mobile"]

      resources {
        limits = {
          cpu    = "1"
          memory = "512Mi"
        }
      }

      # The process's whole configuration (internal/cli's
      # credentialsServiceConfig), and it is the SAME seven names the private
      # service carries — the service is the same binary, and the seven are what
      # it refuses to bind a port without, whatever mode it is in. They are read
      # from the same block for that reason: a second set of names, or a second
      # spelling of a value, would be a public service configured from
      # something other than the installation's own document.
      #
      # What the mobile routes use of them is a subset — the Firebase project
      # whose identity project signs a device's assertion, the database the
      # device nodes live in, and the project the signer belongs to — and FUGARO_CREDENTIALS_SERVICE_URL is deliberately the
      # PRIVATE service's URL rather than this one: it is the audience the
      # private routes' Google ID tokens are minted for, nothing on the mobile
      # routes reads it, and this service's own URL cannot be written here (a
      # resource cannot read its own uri). The mobile routes derive their
      # audience from the caller's own assertion instead (P3).
      #
      # No name here is a credential, and no entry takes its value from a source
      # (a secret_key_ref or the like): internal/infra/tf's mobileServiceEnv is
      # the allow-list init's cover applies to this container, and the plan
      # refuses anything else.
      env {
        name  = "FUGARO_PROJECT"
        value = var.fugaro_project
      }
      env {
        name  = "FUGARO_GCP_PROJECT"
        value = var.project
      }
      env {
        name  = "FUGARO_REGION"
        value = var.region
      }
      env {
        name  = "FUGARO_RTDB_URL"
        value = local.mobile_config.rtdb_url
      }
      env {
        name  = "FUGARO_FIREBASE_PROJECT"
        value = local.mobile_config.firebase_project
      }
      env {
        name  = "FUGARO_CREDENTIALS_SERVICE_URL"
        value = coalesce(local.mobile_config.url, local.credentials_service_url_unassigned)
      }
      env {
        name  = "FUGARO_JOB_ACCOUNTS"
        value = jsonencode(local.mobile_config.job_accounts)
      }
      # credentials.tf's own row: an owner the roster names nowhere is an admin
      # on the mobile routes too.
      dynamic "env" {
        for_each = length(local.mobile_config.implicit_admins) == 0 ? [] : [jsonencode(local.mobile_config.implicit_admins)]
        content {
          name  = "FUGARO_IMPLICIT_ADMINS"
          value = env.value
        }
      }
      # The web API key, which every client of the project carries and is no
      # secret: what the process exchanges its own database token with. Absent
      # from a revision of an earlier release, which another step must not move.
      dynamic "env" {
        for_each = local.mobile_config.firebase_api_key == null ? [] : [local.mobile_config.firebase_api_key]
        content {
          name  = "FUGARO_FIREBASE_API_KEY"
          value = env.value
        }
      }
    }
  }

  traffic {
    type    = "TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST"
    percent = 100
  }

  lifecycle {
    ignore_changes = [client, client_version]

    # Every name above is var.credentials_service's own, so a hand-written or
    # stale tfvars that carries this file's switch and no such block has no
    # database, no Firebase project and no account to run as. That is a refusal
    # with a sentence rather than "attempt to get attribute from null value",
    # and it is the plan's and not the revision's: a public service that came up
    # without them would be an endpoint that admits a device and can verify
    # nothing.
    precondition {
      condition     = var.credentials_service != null
      error_message = "the mobile service is the credentials image in its mobile mode, and every name it is configured with — the Firebase project, the database URL, the image and the job table — is var.credentials_service's own members: write this service's block beside var.credentials_service, which every 'fugaro update' writes, and apply again."
    }
  }
}

# The public reach, and the whole of it: roles/run.invoker to allUsers, on this
# service and no other. It is the front door's arrangement (coordinator.tf) and
# the hop's (voice.tf), and it is written beside the service rather than inside
# it for the same reason: a public reach is an act a reviewer reads on the
# plan's own screen, and deploy/terraform/terraform_test.go names the three
# bindings of this tree an allUsers member is admitted on, by path and by block,
# so neither copying this resource under another name nor writing the member
# into another file passes. internal/infra/tf's cover carries no allUsers member
# — exactly as it carries none for the front door — so the update whose plan
# holds this binding is a step the run's confirmation does not cover: it shows
# the finding and is applied (D1545's content class), rather than passing as a
# plan somebody had already classified.
resource "google_cloud_run_v2_service_iam_member" "mobile_public" {
  count = local.mobile_on["public"] ? 1 : 0

  project  = var.project
  location = google_cloud_run_v2_service.mobile[0].location
  name     = google_cloud_run_v2_service.mobile[0].name
  role     = "roles/run.invoker"
  member   = "allUsers"
}

# WHERE THE RUNTIME ACCOUNT'S OWN signJwt IS. Not here. The role and the
# account it is bound on both belong to the FIREBASE root, and this root is
# applied BEFORE that one on every `fugaro update` (internal/cli/init_stages.go:
# preflight, installation, Firebase, images, ...), so a plan written here would
# name an account the Firebase root had not created yet on the first update that
# carried it, and the IAM call would 404 and fail the apply. The row therefore
# lives in modules/firebase/iam.tf, beside the device-only signer it is on and
# the account of the installation it admits — handed over as var.mobile_account,
# which that root's tfvars carry exactly when this switch is on. What the
# account may do with that grant, and the sentence the task's acceptance
# requires, is stated there (mobile_token_minter in iam.tf); nothing in this
# file reaches the Firebase project's signer, and that is the property
# internal/infra's TestCredentialsMobileIsOneServiceAcrossTwoRoots reads off
# both plans.
