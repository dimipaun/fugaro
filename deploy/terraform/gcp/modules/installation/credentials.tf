# The credentials service (D146): the one place a model credential lives once
# an installation opts in. It is Fugaro's own infrastructure, in the
# installation root — `fugaro managed apply` never deploys it (Global
# Constraint 7) — and it is OFF by default: with var.credentials_service null
# this file creates nothing, and every job keeps the model-secret accessors
# it has today (D147).
#
# Q6 (the owner's ruling, 2026-10-19). The service's reach in Secret Manager
# is ONE secret container and ONE accessor grant on it (Global Constraint 12):
# every credential it needs is one YAML document, read in one go by the loader
# (C1.11), and there is no per-credential grant and no `condition` over the
# model secrets — no secretmanager.googleapis.com/secretId filter, no
# name-prefix fence. TestCredentialsServiceGrantsAreTheOneBundle below is what
# keeps that true.
#
# D1931 (the owner's ruling of 2026-11-09, DS2.2) puts a SECOND class of
# credential beside the bundle and reverses Q6 for that class alone: a
# credential a user supplies for themselves lives in a container of its own,
# named by the internal/secretname grammar (fugaro_u_<sub>_<name> per person,
# fugaro_p_<name> for the project), the intake writes it, and this service reads
# it through the name-prefix accessor granted below — the fence Q6 took off the
# MODEL secrets, kept to the dynamic names by the one expression the intake's
# own writes are conditioned by (intake.tf's dynamic_secret_names_condition).
# The bundle is untouched: one container, one unconditioned grant.
# TestCredentialsServiceGrantsAreTheOneBundle holds the two apart — Q6's half
# unconditioned, the dynamic half conditioned, and no third way into Secret
# Manager — and the list beside them (F30: no name condition can fence
# secretmanager.secrets.list, so it is its own role, unconditioned, holding
# that permission alone) is the role the intake's lister binding shares.
#
# Its reach in the realtime database is the OTHER thing this file grants, and it
# is granted Q6's way — one unconditioned binding, to the service's own account
# — with the permissions spelled out at the role.

locals {
  # The whole file is gated on the one variable: null creates nothing, and a
  # single boolean keeps the 13 resources of this file in step (the account,
  # the bundle container, the accessor grant on it, the dynamic class's
  # conditioned accessor and its lister binding — D1931 — the runs bucket's
  # object access for the storage token route (D3613) and its read-only config read, the database role and
  # its two bindings, this service's account's and the mobile service's own, the
  # Vertex role and its binding under local.credentials_vertex_on, and the
  # service — TestCredentialsServiceResourcesAreCounted is what holds this
  # number and the file's own resources together, in both directions). The
  # mobile service's account and the mobile service itself are NOT among them:
  # they are the file beside this one, gated on local.mobile_service_on — which
  # this boolean is the first half of (mobile_service.tf), so a null
  # var.credentials_service leaves the mobile service's row below uncreated
  # too, and its own switch narrows it further.
  credentials_service_on = var.credentials_service != null

  # What the service's account is held to in the runs bucket (RS3, D3613,
  # F18): the bucket's four run roots and NO repository, which is the same set
  # internal/credsvc's storagePrefixRoots spells. It is the condition of the
  # one bucket grant below, and it is what keeps the account that holds every
  # model credential off the bucket's root, where fugaro/managed.json and the
  # delete list live — an unconditioned objectAdmin would be the whole bucket.
  # It names no repository on purpose: the account serves every repository of
  # the installation, and the per-repository cut is the Credential Access
  # Boundary token the storage token route mints per call, whose own condition
  # adds the run's slug and the trailing slash that refuses a sibling
  # (internal/credsvc/storagetoken.go, TestStorageTokenBoundary).
  #
  # The four roots are the ones a run's own data lives under, plus the two
  # roots no old job holds any grant on: runs/ and locks/ (a run's records and
  # its locks), tokens/ (the budget tokens) and cache2/ (the cache root the
  # run-scope contract moves the cache to, D3601). cache/ is deliberately NOT
  # here: it is the old cache root every job's own grants already cover, so a
  # run needs no downscoped token for it, and the storage answer's promise is
  # exactly these four prefixes (credsvc.StorageTokenResponse.Prefixes).
  #
  # Each root is named TWICE, and the second half is the whole reason this
  # grant is worth reading: `resource.name` is the OBJECT an operation names,
  # and a LIST names none — GCS carries the prefix being listed in
  # `storage.googleapis.com/objectListPrefix` instead. So an object-name clause
  # alone is an account that can read and write a run's objects and cannot LIST
  # them, and since a boundary token reaches only what its subject reaches, the
  # run's token would inherit exactly that: reads work and every listing comes
  # back empty. Both halves are this file's, spelled as RS0's spike spells them
  # (scripts/spike-run-scope.sh), and the trailing slash is what keeps a
  # listing of `runs/` off `runs-acme/`.
  credentials_runs_condition = "resource.name.startsWith(\"projects/_/buckets/${var.runs_bucket}/objects/runs/\") || api.getAttribute('storage.googleapis.com/objectListPrefix', '').startsWith('runs/') || resource.name.startsWith(\"projects/_/buckets/${var.runs_bucket}/objects/locks/\") || api.getAttribute('storage.googleapis.com/objectListPrefix', '').startsWith('locks/') || resource.name.startsWith(\"projects/_/buckets/${var.runs_bucket}/objects/tokens/\") || api.getAttribute('storage.googleapis.com/objectListPrefix', '').startsWith('tokens/') || resource.name.startsWith(\"projects/_/buckets/${var.runs_bucket}/objects/cache2/\") || api.getAttribute('storage.googleapis.com/objectListPrefix', '').startsWith('cache2/')"

  # The config-mirror act reads the two published config documents, by exact
  # object name and nothing else. Read-only: objectViewer's list permission is
  # inert here, since a LIST names no object and the condition has no list half.
  credentials_config_condition = "resource.name == \"projects/_/buckets/${var.runs_bucket}/objects/fugaro/project-layer.yaml\" || resource.name == \"projects/_/buckets/${var.runs_bucket}/objects/fugaro/project-config.yaml\""

  # The release the image pin names, or "" when the reference carries no
  # released version. The digest says nothing about which process is inside it,
  # and the version beside it is the only thing that does: `fugaro update`'s
  # deploy resolves the release's own image and writes both (`mirror.RemoteRef`, so
  # `…/fugaro-credentials:<version>@sha256:<digest>`), and a reference an
  # operator wrote by hand, a digest alone, or a version that is not
  # three numbers reads as "" — the direction that claims nothing.
  credentials_image_release = local.credentials_service_on ? try(regex(":([0-9]+\\.[0-9]+\\.[0-9]+)@sha256:", var.credentials_service.image)[0], "") : ""

  # Whether that process serves HTTP/2 cleartext, which is what the port's name
  # below is read as by Cloud Run's front end. The two MUST move together, and
  # what makes them is that the image is pinned by the run that plans this root:
  # every `fugaro update` resolves this release's image and re-pins its digest
  # before planning the root (internal/cli/init_stages.go's pinCredentialsImage),
  # whether the service is being deployed or an installation that already has it
  # is being carried forward. So the apply that moves the image onto this release
  # is the one that renames the port. The direction of the name is the other
  # half: h2c in front of a process that answers HTTP/1.1 only serves nothing
  # at all — the front end reads the HTTP/2 preface as a malformed request line
  # and halts every call the installation makes — while an unnamed port in
  # front of an HTTP/2 process is merely slower than it could be. So the name is
  # read out of the image rather than assumed, and an image this release did not
  # write reads as not-h2c: an older CLI's update carries the reference forward
  # (infra.CarriedCredentialsService), and an operator's own tfvars may carry no
  # version at all. That is why the release the h2c support first ships in
  # (internal/cli/credentials_serve.go, 0.15.0, the release the plan puts B1.0
  # in) is a FLOOR: at or above it the port is named, below it — and where no
  # version can be read — today's HTTP/1.1 port stays.
  #
  # That release number is written in three places and they move together: this
  # threshold, the image run "credentials_service_on" pins in
  # roots/installation/tests/installation.tftest.hcl (asserting the port is
  # named h2c), and the image run
  # "credentials_service_port_follows_the_image" pins there — the release just
  # before this one, asserting no port at all. The pair is what holds the
  # threshold: a release that changes it changes both fixtures and this local.
  credentials_image_serves_h2c = local.credentials_image_release == "" ? false : (
    tonumber(split(".", local.credentials_image_release)[0]) > 0 ||
    tonumber(split(".", local.credentials_image_release)[1]) >= 15
  )

  # The people the read mint admits (BB4): the installation's operators' USER
  # members. The class verifies the `email` claim of a caller's own Google ID
  # token against this list (G4), so IAM's other spellings are not people at
  # all — a `group:` or `domain:` member has no address of its own to compare,
  # and admitting a `serviceAccount:` one would admit exactly the non-person
  # caller the class exists to refuse (the coordinator's resident service, G4).
  # The addresses go into the service's environment below, which internal/cli
  # reads as the admitted list (envPersonAccounts).
  #
  # The INVOKER grant is the other half of BB4 and it is deliberately not this
  # list any more: it is local.launcher_invoker_members (intake.tf), the roster's
  # launchers as well as its operators, because a launcher asks the service for
  # secrets and was refused at IAM before any class could decide (F31). The
  # person class stays the operators' — a launcher is served as a launcher
  # (FUGARO_LAUNCHER_ACCOUNTS), and the read mint is the operators' route.
  credentials_read_members = [for m in var.operators : m if startswith(m, "user:")]
  credentials_read_people  = [for m in local.credentials_read_members : trimprefix(m, "user:")]

  # The audience for the first apply of an installation whose tfvars carry no
  # credentials_service.url yet (C1.14's `fugaro credentials serve` refuses to
  # bind a port, by name, without one).
  #
  # Why a placeholder rather than an empty value or a guess. Cloud Run's front
  # end checks a caller's Google ID token against the service's OWN URL, so the
  # audience has to be that URL and cannot be a constant, and nothing in this
  # file may read google_cloud_run_v2_service.credentials[0].uri from inside
  # that resource (Terraform refuses a self-referential block). The URL also
  # carries the project NUMBER, which this module never learns offline. An
  # empty value is not the answer: the revision would refuse to serve, the
  # container would exit, and the create this plan is making would have to
  # finish before the owner could read the URL it needs — a deadlock, whose
  # re-run would then plan "no changes" and report an installation whose
  # service never answered. So the first revision starts and is healthy with an
  # audience no ID token can carry: this host is under the reserved .invalid
  # TLD (RFC 2606), it is not a run.app URL, and nothing is ever minted for it.
  # The service admits no caller until the owner-run init stage reads the real
  # URL back from this module's own output (outputs.tf) and applies again —
  # inside the same stage, so an installation init reports is one that serves.
  credentials_service_url_unassigned = "https://credentials-service-url-unassigned.invalid"
}

# The service's own account. It reads the bundle and nothing else: no project
# role, no bucket, and — the rule history.tf states — nobody is granted actAs
# on it, operators included, because anyone who could deploy a revision as it
# could read every model credential the installation holds.
resource "google_service_account" "credentials" {
  count = local.credentials_service_on ? 1 : 0

  project      = var.project
  account_id   = var.credentials_service.account_id
  display_name = "Fugaro credentials service"

  lifecycle {
    precondition {
      condition     = var.credentials_service != null
      error_message = "the credentials service's account needs var.credentials_service"
    }
  }

  depends_on = [google_project_service.this]
}

# The one container, and the only Secret Manager secret this service ever
# reads. Terraform creates the container and never a version: the document is
# written by the owner-run `fugaro creds set` (C1.25) with the owner's own
# identity, so no credential value ever reaches Terraform or its state
# (TestNoSecretVersionsInTerraform). A container with no document yet is fine:
# the loader fails closed on a missing or unparseable bundle (C1.11), so the
# service answers a named refusal rather than an empty credential set.
#
# The labels are `fugaro=managed` and the installation's name, and
# deliberately NOT fugaro_secret: that label is what `fugaro update`'s discovery
# and `fugaro secrets ls --project-wide` read to decide which *logical secret*
# of the project's secret set a container holds (internal/infra/discover.go's
# liveProjectSecrets, internal/cli/doctor.go), and this container is not one of
# those — it is one document with one writer. Carrying it would make discovery
# union the container into repo.project_secrets beside this resource, and the
# apply would then plan the same secret ID twice. The two ownership marks are
# what make it recognizably this installation's.
#
# prevent_destroy is secrets.tf's rule for the same reason: a config edit that
# drops the container must be a hard plan failure, not a deletion of every
# credential in it.
resource "google_secret_manager_secret" "credentials_bundle" {
  count = local.credentials_service_on ? 1 : 0

  project   = var.project
  secret_id = var.credentials_service.bundle_secret
  labels = {
    fugaro         = "managed"
    fugaro_project = var.fugaro_project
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

  depends_on = [google_project_service.this]
}

# The ONE grant (Q6): roles/secretmanager.secretAccessor, to the service's own
# account, on that one container. No condition block at all — a condition here
# would be the name-prefix fence the ruling replaced — and no second member
# anywhere. The member is the account this module creates, which cover.go's
# grant rules already bound.
resource "google_secret_manager_secret_iam_member" "credentials_bundle" {
  count = local.credentials_service_on ? 1 : 0

  project   = var.project
  secret_id = google_secret_manager_secret.credentials_bundle[0].secret_id
  role      = "roles/secretmanager.secretAccessor"
  member    = google_service_account.credentials[0].member
}

# The service's reach in the realtime database, and why it is a custom role
# rather than one of the two predefined ones.
#
# What the service does there (internal/credsvc, internal/creds,
# internal/projectpolicy, internal/budget). It READS the kill switches
# (config/kill/global, config/kill/repos/$slug), the project policy
# (config/policy/shared, config/policy/repos/$slug), a run's outcome node
# (outcomes/$day/$slug/$run — how it decides a caller is a real run) and the
# credential state it did not write itself (creds/, whose marks, current nodes,
# run leases, probe leases and per-member usage every other revision of the
# service also reads).
# It WRITES the credential state it owns — creds/marks/$name,
# creds/current/$slug/$run, creds/leases/..., creds/probes/$name and
# creds/usage/$name — by compare-and-set, and deletes the leases it finds
# lapsed. Nothing else in the
# installation writes any of those nodes (the repository jobs read their own
# node through the service, never directly).
#
# Why these two permissions are the narrowest expression of that. Realtime
# Database IAM has NO path-level scope: a binding is per instance and reaches
# the whole database, so what the role says is which OPERATIONS the account may
# make, and the two predefined roles are the only other choice:
#
#   firebasedatabase.instances.get    — read any node of the instance. The
#     only read permission there is: get is both the instance read and the
#     data read (modules/firebase/iam.tf grants roles/firebasedatabase.viewer,
#     which is exactly get+list, for "read the database").
#   firebasedatabase.instances.update — write any node of the instance. The
#     only write permission: RTDB has no separate create/delete of a node —
#     a write is an update — and update is what roles/firebasedatabase.admin
#     carries for the budget admins who "write /config over IAM".
#
# roles/firebasedatabase.viewer is too narrow: it cannot write creds/ at all,
# so every run would be refused. roles/firebasedatabase.admin is broader than
# the service needs in the one direction that matters — it adds
# instances.list, and the instance LIFECYCLE the service never touches:
# firebasedatabase.instances.create, delete, disable, reenable and undelete
# (deploy/terraform/testdata/custom-role-permissions.txt is the whole set
# Google allows in a custom role, and those five are the difference). So the
# service would hold the ability to disable or DELETE the installation's
# database, which is the opposite of what a component that holds every model
# credential should be able to do to the installation.
#
# The role is declared in the FIREBASE project, not in var.project, and the
# distinction is a two-project installation's whole point: the account is
# created in the installation's project (the resource above), but the database
# belongs to the Firebase root's project (D6), which is
# var.credentials_service.firebase_project. A binding of a role declared in
# one project to a member of another is what cross-project IAM is, and it is
# the shape the existing history account's database grant has. The role is a
# plain role_id with no condition: a custom role carries no scope of its own,
# and this file's one condition stays the account's precondition.
#
# TestCredentialsServiceDatabaseRoleIsTheTwoDataPermissions is what holds every
# part of this comment together: the exact two permissions and no third, the
# Firebase project, the account as the only member, and no condition.
resource "google_project_iam_custom_role" "credentials_database" {
  count = local.credentials_service_on ? 1 : 0

  project = var.credentials_service.firebase_project
  role_id = "fugaroCredentialsDatabase"
  title   = "Fugaro credentials service (database data only)"
  permissions = [
    "firebasedatabase.instances.get",    # read: the kill switches, the policy, a run's outcome node, and the credential state another revision wrote
    "firebasedatabase.instances.update", # write: the service's own creds/ nodes, by compare-and-set
  ]
}

# ... and the one binding, on that role, to the service's own account. No
# condition: RTDB cannot express a path prefix in IAM, so a condition here
# would be a fence that looks like one and is not — the same reasoning Q6 used
# to replace the name-prefix fence in Secret Manager. No second member: no
# operator and no job account reads the database through this role, and in
# particular nobody is granted actAs on the account (the rule at the account
# above).
#
# The role is spelled LITERALLY, not read from the role resource's own name
# attribute — the rule deployer.tf's nine bindings state, and here it is not
# about a condition but about what a plan can be read as. google_project_iam_
# custom_role's name is computed (the provider fills it during apply), so
# `google_project_iam_custom_role.credentials_database[0].name` reaches the
# plan as an UNKNOWN role, and internal/infra/tf's cover then cannot say which
# role this grant is: it accepts any custom role of the plan that some row
# admits for this account (checkGrant's unknown-role arm). Writing the path out
# keeps the role a plain plan-time string, so the confirmation that covers this
# apply covers exactly firebasedatabase.instances.get+update on the Firebase
# project, and a widened role is refused rather than invisible.
# var.credentials_service.firebase_project is known at plan time (the variable's
# validation), so the literal is.
resource "google_project_iam_member" "credentials_database" {
  count = local.credentials_service_on ? 1 : 0

  project = var.credentials_service.firebase_project
  role    = "projects/${var.credentials_service.firebase_project}/roles/fugaroCredentialsDatabase"
  member  = google_service_account.credentials[0].member

  depends_on = [google_project_iam_custom_role.credentials_database]
}

# ... and the SAME role, unconditioned, to the public mobile service's account
# (mobile plan task P5; O1's go, 2026-11-18). The mobile routes read the kill
# switches and the pairing policy and write the device nodes, all of it under
# the same prefix this service's own writes use — so they need exactly the two
# permissions above and nothing more, and this account is the second and last
# member the role is bound to.
#
# It is created exactly when the service is and not merely when the private one
# is (local.mobile_service_on, mobile_service.tf's local): a binding to an
# account that no switch created would be a plan bound on a member nothing
# makes, which IAM accepts and the apply fails on.
#
# It is a row of ITS OWN rather than a second member in the binding above: one
# binding carrying two members is the same reachability, but a plan cannot say
# which of them a widening was for, and internal/infra/tf's grant dispatch reads
# a grant's member to know whose principal it is (isCredentialsMember beside
# isMobileMember). Two accounts, two rows, two readings.
#
# It is in this file, beside the role's declaration and the private service's own
# binding, so that the whole of the database role's reach is one screen — a
# reader of a plan sees the one custom role and the two accounts bound to it —
# and deploy/terraform/terraform_test.go's tree walk counts every project grant
# whose body names either account, which is what keeps a third one from being
# written somewhere else.
resource "google_project_iam_member" "mobile_database" {
  count = local.mobile_service_on ? 1 : 0

  project = var.credentials_service.firebase_project
  role    = "projects/${var.credentials_service.firebase_project}/roles/fugaroCredentialsDatabase"
  member  = google_service_account.mobile[0].member

  depends_on = [google_project_iam_custom_role.credentials_database]
}

# The dynamic class's two reaches (D1931), beside the bundle's one. The first is
# the prefix accessor: the service reads a user's own credential from the
# container the intake wrote, and it reads it by the SAME expression the intake's
# writes are conditioned by (intake.tf's local), because a reader fenced by one
# prefix and a writer by another would leave the names the intake writes
# unreadable, or readable by a shape nobody granted. The grant is on the project
# rather than on a container because the names are the callers' own and an
# installation does not know them when it plans — a condition on
# resource.name is what makes one grant cover exactly the dynamic names.
#
# The second is the list (F30): the owner's sub and verified email are
# ANNOTATIONS on the container (R10 — label values cannot hold an email), and
# finding a person's prefix by one is a metadata read no name condition can
# carry (Check 510 refused it under the fence). It is the same role the intake's
# lister binding uses, unconditioned, holding nothing but
# secretmanager.secrets.list.
resource "google_project_iam_member" "credentials_prefix_accessor" {
  count = local.credentials_service_on ? 1 : 0

  project = var.project
  role    = "roles/secretmanager.secretAccessor"
  member  = google_service_account.credentials[0].member

  condition {
    title      = local.dynamic_secret_names_condition.title
    expression = local.dynamic_secret_names_condition.expression
  }
}

resource "google_project_iam_member" "credentials_lister" {
  count = local.credentials_service_on ? 1 : 0

  project = var.project
  role    = "projects/${var.project}/roles/fugaroSecretLister"
  member  = google_service_account.credentials[0].member

  depends_on = [google_project_iam_custom_role.secret_lister]
}

# The service's reach in the RUNS BUCKET (D3613): the object access the storage
# token route cuts a run's token down from. This grant is why the exchange can
# happen at all: a Credential Access Boundary token is a SUBSET of its
# subject's permissions, so an account with no object access on the bucket
# would mint a token that reaches nothing.
#
# The condition is the bucket's four run roots and NO repository slug — the
# same four internal/credsvc's storagePrefixRoots spells — because the account
# serves every repository of the installation and the per-repository cut is
# made somewhere else: on the boundary token the service mints per call, where
# each rule's condition names one repository's four prefixes and the trailing
# slash after its slug (internal/credsvc/storagetoken.go,
# TestStorageTokenBoundary). So this row hands the account exactly the reach a
# run's token is cut down from and keeps it off the bucket's root, where
# fugaro/managed.json lives (SECURITY.md:56).
#
# One grant, and it does not scale with the number of repositories or runs
# (Global Constraint 12's shape): the service is the one identity that holds
# the bucket, and what a run is answered is a token over one repository and
# nothing else.
resource "google_storage_bucket_iam_member" "credentials_runs" {
  count = local.credentials_service_on ? 1 : 0

  bucket = google_storage_bucket.runs.name
  role   = "roles/storage.objectAdmin"
  member = google_service_account.credentials[0].member
  condition {
    title      = "fugaro-credentials-run-roots"
    expression = local.credentials_runs_condition
  }
}

# Read of the two published config documents, which the config-mirror act
# carries to the code host. Read-only (objectViewer, two exact object names, no
# list half, no write or delete), and a second binding so the objectAdmin grant
# above never reaches fugaro/, where managed.json and the delete list live.
resource "google_storage_bucket_iam_member" "credentials_config" {
  count = local.credentials_service_on ? 1 : 0

  bucket = google_storage_bucket.runs.name
  role   = "roles/storage.objectViewer"
  member = google_service_account.credentials[0].member
  condition {
    title      = "fugaro-credentials-config-read"
    expression = local.credentials_config_condition
  }
}

# The service's reach in Vertex AI, which is the third thing this file grants
# and the first one a MODEL call needs (CS11, docs/model-credentials-routing):
# where a project's routing table names Vertex anywhere, the service is what
# calls it, on the installation's own identity rather than on a credential it
# holds (D3174 — Vertex is the project's own GCP service, so no bundle entry
# could carry it).
#
# It is a custom role and never roles/aiplatform.user, which is the rule
# .claude/rules/credentials-service.md states for this file: the predefined
# role carries every aiplatform permission of the project — models, jobs,
# datasets, endpoints, tuning, everything a person building on Vertex needs —
# and the service makes exactly one kind of call. A README's worth of
# permission is what the narrowest custom role exists to avoid, and the
# asymmetry the fee is on: a component holding every model credential should
# be able to do as little as possible with them.
#
# aiplatform.endpoints.predict is the whole of what it needs. The Claude models
# on Vertex are served through the endpoint's :rawPredict (internal/credsvc's
# Vertex call), and a predict on an endpoint is exactly this permission, on the
# project's own endpoints, in the region the installation is in. Nothing here
# grants endpoints.get, models.* or anything of the platform: the model id and
# the region are the request's own, and a call this permission does not cover
# fails closed rather than reaching something wider.
#
# The role is declared in var.project (Vertex is the installation's own
# project's API, enabled by var.enable_vertex in apis.tf) and spelled literally
# in the binding for credentials_database's reason: a custom role's name is
# computed, so reading it here would reach a plan as an unknown role and
# internal/infra/tf's cover could not say which role the grant is. The gate is
# the service's own boolean AND the Vertex fact (local.credentials_vertex_on):
# a role and a binding in a project whose API is not enabled, and in a project
# whose table names Vertex nowhere, are resources nothing asked for.
locals {
  # Strictly narrower than local.credentials_service_on, the way
  # local.mobile_service_on is: var.enable_vertex is what the API's own
  # enablement is gated on, so a Vertex grant planned without it would be a
  # permission on a service the project does not have turned on.
  credentials_vertex_on = local.credentials_service_on && var.enable_vertex
}

# TestTheServiceVertexRoleIsItsOwn is what holds this resource and its binding
# together: the one permission and no second, either project, the account as
# the only member, no condition, and TestCredentialsServiceResourcesAreCounted
# counts the two rows into the file's own number.
resource "google_project_iam_custom_role" "credentials_vertex" {
  count = local.credentials_vertex_on ? 1 : 0

  project = var.project
  role_id = "fugaroCredentialsVertex"
  title   = "Fugaro credentials service (Vertex predict only)"
  permissions = [
    "aiplatform.endpoints.predict", # the one call: a :rawPredict on a Claude endpoint of this project
  ]
}

resource "google_project_iam_member" "credentials_vertex" {
  count = local.credentials_vertex_on ? 1 : 0

  project = var.project
  role    = "projects/${var.project}/roles/fugaroCredentialsVertex"
  member  = google_service_account.credentials[0].member

  depends_on = [google_project_iam_custom_role.credentials_vertex]
}

# The service itself. It requires IAM: nothing here grants roles/run.invoker to
# allUsers or allAuthenticatedUsers, and invoker_iam_disabled is set to false
# explicitly rather than left to the provider's default, so the front end
# refuses an unauthenticated request before the container runs and a later
# change of that default cannot open the service silently. The ingress is ALL
# because the caller is a Cloud Run *job* of this project, which reaches the
# service over its public run.app URL (a job is not on a VPC network); the
# fence is the IAM check, not the network — and the members of that check are
# three kinds: each job account's own invoker grant (modules/workflow/sa.tf),
# the installation's operators' person class, and — since F31, DS2.2 — the
# roster's launchers (iam.tf's credentials_invoker, made from the same list the
# intake's is). Cloud Run grants the invoker per service and not per route, so
# every one of them passes IAM on every route of this service: the class check
# inside the process (FUGARO_PERSON_ACCOUNTS, FUGARO_LAUNCHER_ACCOUNTS) is the
# fence that decides who is served, and it is the finer of the two (F36).
# INGRESS_TRAFFIC_INTERNAL_ONLY
# would refuse every caller there is today (independent security review of this
# file, n3, which agreed with ALL): revisit it the day a job reaches the
# service over Direct VPC egress instead, because then the network is a fence
# that costs nothing.
#
# The image is a variable (C1.20's init stage fills it with the released
# image's reference, as it fills var.history.image) and it is pinned BY DIGEST:
# var.credentials_service's validation refuses a tag. That is a security rule,
# not a preference — the registry grants roles/artifactregistry.writer to every
# operator (iam.tf), so a mutable tag would let an operator push the code this
# account runs, and this account reads every credential in the bundle
# (independent security review of this file, M1). No command or args are set:
# the image's own entrypoint is the service (C1.14). The timeout is the
# longest Cloud Run allows, because a proxied streaming call is long-lived
# (Check 91 measures what a Cloud Run front end does with one).
resource "google_cloud_run_v2_service" "credentials" {
  count = local.credentials_service_on ? 1 : 0

  project  = var.project
  location = var.region
  name     = var.credentials_service.service
  labels = {
    fugaro      = "managed"
    fugaro_role = "credentials"
  }
  ingress = "INGRESS_TRAFFIC_ALL"

  # IAM is required, stated rather than implied: this is the fence every
  # caller passes through, and the service's own ID-token check (Q6) is
  # layered on top of it, never instead of it.
  invoker_iam_disabled = false

  # The service-level scaling, written out beside the template's: the managed
  # gate prices a Cloud Run service by its minimum instance count at BOTH
  # levels, and an attribute the provider computes is unknown at plan time, so
  # a service that states only one is refused as unpriceable at the other.
  scaling {
    scaling_mode       = "AUTOMATIC"
    min_instance_count = 0
  }

  # The service holds no data of its own: what is worth keeping is the bundle
  # container, and that one carries prevent_destroy above. So dropping the
  # block from the tfvars is NOT a removal a plan may make: with the container in state the
  # plan fails ("Instance cannot be destroyed") and applies nothing — the
  # service, this account and the grant above cannot be removed in that plan
  # either (independent security review of this file, M2, whose first version
  # of this comment claimed the opposite). Turning the service off is two
  # owner steps, in this order, and C1.22's runbook carries them — together
  # with a third that this file cannot do for itself: every repository root is
  # re-applied too, and before these two steps. The `run.invoker` grants and
  # the model-secret accessors this service displaced live in the REPOSITORY
  # roots, so a repository root that is not re-applied keeps declaring a
  # service that step 2 is about to remove, and its own apply then plans an
  # invoker grant on a resource that no longer exists (independent security
  # review of this file, re-review N2):
  #
  #   1. terraform state rm 'module.installation.google_secret_manager_secret.credentials_bundle[0]'
  #      — forgets the container. It deletes nothing in GCP and leaves every
  #      credential in it alone. The address is the installation ROOT's: this
  #      resource is inside `module "installation"`, so the prefix is not
  #      optional (the bare address names nothing in that state and
  #      `terraform state rm` refuses it), and the single quotes are: `[0]` is
  #      a glob to zsh, which would refuse the command before terraform ran
  #      (independent security review of this file, re-review N1).
  #   2. an ordinary plan and apply, with credentials_service unset, which
  #      removes this service, its account and the grant, and touches no
  #      secret.
  #
  # deletion_protection stays false so step 2 can do its work; the container's
  # prevent_destroy, not this flag, is what keeps a credential from being
  # deleted by a plan.
  deletion_protection = false

  template {
    labels = {
      fugaro      = "managed"
      fugaro_role = "credentials"
    }
    service_account = google_service_account.credentials[0].email
    timeout         = "3600s"

    # Scale to zero, written out: a managed project's gate prices a Cloud Run
    # service by its minimum instance count, and an attribute the provider
    # computes is unknown at plan time, so a service that does not state it is
    # refused as unpriceable ("write it out literally"). Zero is also the shape
    # this service has: nothing keeps an instance warm, and a caller waits on a
    # cold start rather than the installation paying around the clock.
    scaling {
      min_instance_count = 0
    }

    containers {
      image = var.credentials_service.image

      # The port the container listens on, and its name is the whole point of
      # this block: Cloud Run reads that name and talks to the container the way
      # it spells. `h2c` is HTTP/2 cleartext, which is what B1.0 is for — the
      # plan made that task conditional on the owner's Check 190 failing a large
      # push, because the hop in front of this process buffers an HTTP/1 request
      # body and refuses one a large git pack exceeds (413). The register now
      # records that run, and it is the FAIL: a 33 MiB pack on HTTP/1.1 was
      # answered 413, so refusing an oversized HTTP/1 body is measured. The
      # other half is not — the reconciliation still marks it (U2: that HTTP/2
      # streaming keeps the pack off that buffer) unverified, and no live step
      # has read it. So the name is what the plan expects to turn that hop's
      # HTTP/2 on, not a result. The service's own server speaks both protocols
      # on its one listener (internal/cli/credentials_serve.go), so the HTTP/1.1
      # callers it has today keep working. 8080 is the number the process itself
      # falls back to when Cloud Run's PORT is unset (servePort), and it is
      # Cloud Run's own default.
      #
      # The name follows the image: an unnamed port is HTTP/1.1, and a front end
      # told h2c in front of a process that cannot answer it serves nothing at
      # all, so only an image whose own server speaks h2c gets the name (the
      # local above says why the two cannot be assumed to have moved together).
      # An installation that has not re-pinned its image yet keeps today's
      # unnamed port and today's working HTTP/1.1 service.
      dynamic "ports" {
        for_each = local.credentials_image_serves_h2c ? [8080] : []
        content {
          name           = "h2c"
          container_port = ports.value
        }
      }

      resources {
        limits = {
          cpu    = "1"
          memory = "512Mi"
        }
      }

      # The service's whole configuration (C1.14's `fugaro credentials serve`
      # reads exactly these names, and internal/infra/tf's
      # credentialsServiceEnv is the allow-list that refuses anything else at
      # plan time). Seven of them are always set and the process REQUIRES
      # them; the rest are read as optional values, and — the verifier list
      # alone excepted, which is rendered in every state of its own list
      # (CSR14) — are rendered only when the installation names the accounts
      # they carry. No credential is among them: it reads the one bundle
      # secret as its own account, by the name it derives from FUGARO_PROJECT
      # (the project-wide container of the logical name "creds-bundle",
      # internal/backend/gcp's ProjectSecretID — the same value
      # var.credentials_service.bundle_secret carries, which is what the
      # container above is created with), so no secret ID and no secret value
      # is ever an environment variable here.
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
      # The installation's database and the Firebase project a run's identity
      # is verified against: the history job's own two names (history.tf),
      # taken from this variable rather than from var.history so an
      # installation that runs this service without a budget job can still
      # state them (the database belongs to the Firebase root, not to the
      # history job).
      env {
        name  = "FUGARO_RTDB_URL"
        value = var.credentials_service.rtdb_url
      }
      env {
        name  = "FUGARO_FIREBASE_PROJECT"
        value = var.credentials_service.firebase_project
      }
      # The service's own URL: the audience every caller's Google ID token is
      # minted for, and the one thing that binds such a token to THIS service.
      # Cloud Run assigns it, so it is a variable the init stage fills from
      # this module's output (outputs.tf) rather than anything read here; the
      # unassigned case is local.credentials_service_url_unassigned above.
      # Fail-closed either way: a revision that guessed its own audience would
      # accept a token minted for another service, and one that served with no
      # audience would halt every run (D143) while looking healthy.
      env {
        name  = "FUGARO_CREDENTIALS_SERVICE_URL"
        value = coalesce(var.credentials_service.url, local.credentials_service_url_unassigned)
      }
      # The installation's per-repository jobs, as the triples the service
      # derives the job accounts from (credsvc.JobAccountsFor over
      # task.Slug and the job service account ID): the emails themselves are derived
      # there rather than passed, because an account's name and the
      # repository's slug are both hashes of these three fields, and a list of
      # emails here would be a second derivation that can drift from the
      # accounts the deployer created. This is the one name whose value is a
      # document, and it is the installation's own shape rather than a
      # credential.
      env {
        name  = "FUGARO_JOB_ACCOUNTS"
        value = jsonencode(var.credentials_service.job_accounts)
      }
      # The runs bucket the storage token route downscopes over (RS3, D3601,
      # F18): the service cuts a run's token down to that repository's four
      # prefixes of THIS bucket, out of the object access the grant above gives
      # it. It is the bucket's own name and never a credential, and it is
      # always set: the bucket is the installation's and its name is a variable
      # of this module, so there is no state in which this service runs beside
      # no bucket.
      env {
        name  = "FUGARO_RUNS_BUCKET"
        value = google_storage_bucket.runs.name
      }
      # The review class's admitted set (C3.9a): the installation's
      # review-only job variants, as the same kind of document — the
      # {profile, provider, account} triple each variant's job and service
      # account are derived from, plus the value of the account axis the
      # variant's calls are served by. It is the same rule as the table above and the same
      # reason: the emails are that derivation's output, so a list of them
      # here would be a second spelling that can drift from the accounts the
      # deployer creates. The one thing the triple cannot carry is the value
      # of the account axis the pairing serves a review call by, and the service cannot
      # read the published policy for it (D143: a revision's start-up depends
      # on no installation state), so it travels here.
      #
      # It is rendered only on an installation that deploys a variant, for the
      # reason the three lists below are: the process reads the name as an
      # optional value, so an installation with no review job starts with an
      # EMPTY review set — a service that admits no review caller, which is the
      # fail-closed state — rather than refusing to bind a port.
      dynamic "env" {
        for_each = length(var.credentials_service.review_job_accounts) == 0 ? [] : [jsonencode(var.credentials_service.review_job_accounts)]
        content {
          name  = "FUGARO_REVIEW_JOB_ACCOUNTS"
          value = env.value
        }
      }
      # The shared coding class (B5.1): the installation's SHARED project jobs,
      # as the same kind of document one axis over — the
      # {profile, provider, account, repos} row each shared job's service
      # account is derived from (credsvc.SharedJobAccountFor over
      # the shared job service account ID) plus the repositories the profile serves,
      # which is what a call of this class is admitted against
      # (projectpolicy.AdmitRepo on the canonical repository the run identity
      # resolves to). Emails are not carried, for the reason the review table
      # above states.
      #
      # It is the entry a shared caller is served by and it is the ONE that was
      # missing (Check 580 of 2026-11-24: a run on a shared Bitbucket job came
      # back 403 at its first clone, because the service fell through to the
      # per-repository table and refused the identity whole). The account is
      # the axis's OWN spelling and never the review table's mapping: the
      # caller here holds the profile's coding job, whose no-account value is
      # the empty string.
      #
      # It is rendered only on an installation that deploys a shared job, for
      # the reason the review table is: the process reads the name as an
      # optional value, so an installation with none starts with an EMPTY
      # shared set — a service that admits no shared caller, which is the
      # fail-closed state — rather than refusing to bind a port.
      dynamic "env" {
        for_each = length(var.credentials_service.shared_job_accounts) == 0 ? [] : [jsonencode(var.credentials_service.shared_job_accounts)]
        content {
          name  = "FUGARO_SHARED_JOB_ACCOUNTS"
          value = env.value
        }
      }
      # The GitHub App ID the project records for each of its repositories
      # (D3813), as {repo, app_id} rows: what a read mint that names no App ID
      # of its own is signed as, keyed by the repository's path. It is not a
      # secret — the platform hands the same number to a job as
      # FUGARO_GITHUB_APP_ID — and it is ONE variable holding every row rather
      # than a member per repository, so adding a repository is never a
      # Terraform change (Global Constraint 12).
      #
      # It is rendered only where the table has a row, for the reason the three
      # lists above are: the process reads the name as an optional value, so an
      # installation whose project records none starts with an EMPTY table and
      # refuses a read that names no App ID by name — the fail-closed
      # direction, and the state of a project whose repositories are all on
      # Bitbucket or which has not onboarded yet — rather than refusing to bind
      # a port.
      dynamic "env" {
        for_each = length(var.credentials_service.github_app_ids) == 0 ? [] : [jsonencode(var.credentials_service.github_app_ids)]
        content {
          name  = "FUGARO_GITHUB_APP_IDS"
          value = env.value
        }
      }
      # The verifier list: the addresses that may ask the verify route whether
      # a verdict's signature is this service's (C3.9g1, D1068).
      #
      # Three states, and the account this module creates is the DEFAULT — the
      # case where the block names nothing:
      #
      #   - verifier_accounts absent (null): the address of the verifier
      #     account THIS apply creates (verifier.tf). It is the shape the
      #     coordinator's own entry has below (the module rendering an account
      #     it creates, conditionally), and it is what makes the account
      #     reachable by the apply that creates it rather than by a later run
      #     nobody was told to make.
      #   - the owner's list: rendered exactly as it is. The account is NOT
      #     added to it — the account is a default and never an addition, so an
      #     owner who writes their own verifier keeps the service admitting
      #     that one alone, and a union would admit an identity the owner
      #     cannot remove with `[]`.
      #   - an explicit empty list: rendered as `[]`, which is the owner
      #     switching the route off (a service that admits nobody). The
      #     distinction from the absent case is the whole reason
      #     internal/infra's verifier_accounts is three-state.
      #
      # The process reads the name as an optional value, so a service deployed
      # with no verifier at all still starts with an empty list rather than
      # refusing to bind a port. It is a JSON ARRAY in every state — the account
      # alone in the default one included: internal/cli's credentialsServiceVerifiers
      # decodes this value with json.Unmarshal and refuses anything that is not a
      # list, so a bare address here would be a service that will not bind a port.
      dynamic "env" {
        for_each = var.credentials_service.verifier_accounts == null ? [jsonencode([google_service_account.fugaro_verifier[0].email])] : [jsonencode(var.credentials_service.verifier_accounts)]
        content {
          name  = "FUGARO_VERIFIER_ACCOUNTS"
          value = env.value
        }
      }
      # The build class (B1, B5, D2301): the identities that may ask the build
      # route for the one credential a catalog build runs on. The value is the
      # address of the build identity THIS apply creates (build_identity.tf),
      # which is the coordinator's shape above — the module rendering an
      # account it creates rather than a value the owner wrote — and it is one
      # project's identity and not a list of jobs: a catalog build bakes a
      # project's entry, so the account it runs as is the project's, and
      # FUGARO_JOB_ACCOUNTS' per-repository accounts are not it.
      #
      # The address comes from the resource and never from a second spelling of
      # the literal: the identity that may knock and the identity that is
      # served are one value read twice, the property the coordinator's own
      # entry has.
      #
      # It is a JSON ARRAY holding that one address — the shape
      # internal/cli's credentialsServiceBuildAccounts decodes with
      # json.Unmarshal, which refuses anything that is not a list — and it is
      # rendered whenever this service is: the account is created on the same
      # switch (local.credentials_service_on, build_identity.tf), so there is
      # no state in which the container exists and the identity does not.
      env {
        name  = "FUGARO_BUILD_ACCOUNTS"
        value = jsonencode([google_service_account.build_identity[0].email])
      }
      # The read mint's admitted people (BB4), rendered the same way and for the
      # same reason: an installation that names no operator renders the seven
      # names above and nothing else, and the process reads this one as an
      # optional value, so a service deployed without it starts with an EMPTY
      # list — a read mint that admits nobody — rather than refusing to bind a
      # port. The addresses are the operators' own, already on the review
      # screen and on the invoker grant beside this service (iam.tf): this name
      # carries no address the installation did not already hold.
      dynamic "env" {
        for_each = length(local.credentials_read_people) == 0 ? [] : [jsonencode(local.credentials_read_people)]
        content {
          name  = "FUGARO_PERSON_ACCOUNTS"
          value = env.value
        }
      }
      # ... and the launcher class (F36, D1938/F25): the identities that may
      # ask this service for a slip, which are the roster's launchers and its
      # operators — the same people the invoker grant admits (iam.tf's
      # credentials_invoker, F31). Without this name the service fails closed
      # and issues no slip at all, which is the gap the plan carries (F36); with
      # it, a member the roster dropped is refused from the next update on.
      #
      # It is var.launcher_accounts rather than a list written here: the
      # addresses come from the roster (internal/infra/launchers.go), rendered
      # only when there are any — an installation whose roster names no launcher
      # starts with a class that admits nobody rather than refusing to bind a
      # port, the same rule the person class above follows.
      dynamic "env" {
        for_each = length(var.launcher_accounts) == 0 ? [] : [jsonencode(var.launcher_accounts)]
        content {
          name  = "FUGARO_LAUNCHER_ACCOUNTS"
          value = env.value
        }
      }
      # The read mint's SECOND class (BB5): the coordinator's own service
      # account, which is the identity the scheduled sweep calls with — the
      # class the coordinator's job holds no run identity for and therefore
      # cannot present anything else as. It is rendered only on an installation
      # whose coordinator is on, for the reason the two lists above are rendered
      # conditionally: the process reads it as an optional value, so an
      # installation that runs no coordinator starts with an EMPTY coordinator
      # class — a read mint that admits no coordinator — rather than refusing to
      # bind a port.
      #
      # The value is the account this module creates and one address, which is
      # what internal/cli's credentialsServiceCoordinator reads. It is the same
      # account iam.tf grants roles/run.invoker to on this service, so the
      # identity that may knock and the identity that may be served are one
      # value read twice.
      dynamic "env" {
        for_each = local.coordinator_on ? [google_service_account.coordinator[0].email] : []
        content {
          name  = "FUGARO_COORDINATOR_ACCOUNT"
          value = env.value
        }
      }
      # The orchestrator daemon's own class (F19 and O2 of docs/forge-labels;
      # E16 of docs/outer-loop-escalation, D2049): the accounts that may ask
      # this service for a label write and for the gated merge mint, and the
      # daemon's own identity rather than a person's. It is what
      # OrchestratorAccounts is set from, and before this entry nothing in
      # production set it — the class admitted nobody and both routes were
      # inert on every installation (SECURITY.md, "the route ships inert").
      #
      # The value is the account orchestrator.tf creates, and it is the same
      # account that file grants roles/run.invoker to ON THIS SERVICE: the
      # identity that may knock and the identity that may be served are one
      # value read twice, the property every class list here has.
      #
      # It is a JSON ARRAY holding that one address, which is the shape
      # internal/cli's credentialsServiceOrchestrators decodes with
      # json.Unmarshal and refuses anything that is not a list (the build
      # class's rule one block up); and it is rendered only on an installation
      # that runs a resident orchestrator, for the reason the four lists above
      # are rendered conditionally: the process reads the name as an OPTIONAL
      # value, so a service deployed by a release before this one — or one on
      # an installation that never opted in — starts with an EMPTY class and
      # answers every caller of it with the class's own refusal, which is the
      # fail-closed state rather than a service that will not bind a port.
      dynamic "env" {
        for_each = local.orchestrator_on ? [jsonencode([google_service_account.orchestrator[0].email])] : []
        content {
          name  = "FUGARO_ORCHESTRATOR_ACCOUNTS"
          value = env.value
        }
      }
      # The identity half's names (LM12; the readers are LM22's, under the same
      # names: internal/cli's credentialsServiceSigner,
      # credentialsServiceRosterServiceAccounts and credentialsServiceImplicitAdmins).
      # The first is the account a run's identity is signed as (D3121): the
      # runs' signer the FIREBASE root creates, which the update hands over
      # once that root has created it — one bare address, the spelling the
      # launcher's signJwt call already names it by, so the entry is the
      # address the issuer's own minter row is bound on rather than a second
      # spelling that could drift from it. Whether it is there at all is the
      # ONE value that says whether this installation has an issuer: absent is
      # an installation whose identity routes answer the contract's "not
      # served" (R7, I1), and the process reads the name as an OPTIONAL value
      # so a service deployed before this release keeps starting.
      #
      # It is not a credential: the service holds the minter ROLE on this
      # account (LM11's row, in the Firebase root, where the signer exists),
      # and the account's own keys are nobody's. An installation with no
      # signer named renders no entry, which is the fail-closed direction.
      dynamic "env" {
        for_each = var.credentials_service.signer_account == "" ? [] : [var.credentials_service.signer_account]
        content {
          name  = "FUGARO_SIGNER_ACCOUNT"
          value = env.value
        }
      }
      # ... and the roster's service accounts (D3123), as the JSON array the
      # process decodes: the `serviceAccount:` entries of the installation's
      # roster, which is the class a person's list cannot hold — the address
      # presents a service account's token rather than a person's, and D3137
      # admits it without a scope judgement. It is the SAME list iam.tf makes
      # the invoker grant from (local.roster_service_account_members): the
      # identity that may knock and the identity that may be served are one
      # value read twice, which is the property every class list here has.
      #
      # Rendered only when the roster names one, the four lists above's rule: a
      # service started with no entry has an EMPTY service-account class (a
      # class that admits nobody) rather than refusing to bind a port.
      dynamic "env" {
        for_each = length(var.credentials_service.roster_service_accounts) == 0 ? [] : [jsonencode(var.credentials_service.roster_service_accounts)]
        content {
          name  = "FUGARO_ROSTER_SERVICE_ACCOUNTS"
          value = env.value
        }
      }
      # ... and the implicit admins (F29, R16), the same way: the addresses the
      # CLI's own launch gate reads out of the updating machine's
      # terraform.budget_admins, which the update renders here so that the
      # issuer's scope check gives the gate's answer and an owner is not
      # refused a launch that works today. Read as an optional value like the
      # class lists above, and used by nothing until LM23 judges with it.
      dynamic "env" {
        for_each = length(var.credentials_service.implicit_admins) == 0 ? [] : [jsonencode(var.credentials_service.implicit_admins)]
        content {
          name  = "FUGARO_IMPLICIT_ADMINS"
          value = env.value
        }
      }
      # The Batch opt-in fact (R17, D3112, BR22): whether this installation
      # launches runs on Cloud Batch, which is the one input that turns the
      # service's ticket route and its registration on for an ask that names a
      # job. It is written by the update that deploys this service, out of the
      # published block's own fact (`batch_on`, internal/infra's
      # RefreshCredentialsServiceBatchSwitch), and its value is the spelling
      # the service's own BatchEnabledEnv names: "1" for on, and anything
      # else — nothing included — for off.
      #
      # Rendered only where the fact says on, and the absence is the OFF state
      # rather than a name the process reads as anything else: an installation
      # that never opted in (or withdrew) keeps the seven names above and this
      # one absent, the service reads BatchEnabledEnv as off, and its two
      # routes refuse an ask that names a job and a registration with the
      # launcher's own refusal. The claim route reads none of it, so a run in
      # flight is served as before (R16).
      #
      # The value is a literal and not a credential: it is the installation's
      # own statement about a backend it selected.
      dynamic "env" {
        for_each = var.credentials_service.batch_on ? ["1"] : []
        content {
          name  = "FUGARO_BATCH_ON"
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
  }

  depends_on = [google_secret_manager_secret_iam_member.credentials_bundle]
}
