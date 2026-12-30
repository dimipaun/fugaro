# The consumer's signing key (mobile-identity-pairing plan task J6; O17 of
# docs/mobile-identity-pairing/reconciliation.md): ONE Ed25519 key in the
# installation's project whose private half never leaves Cloud KMS, and the
# project's admins' grant to sign with it.
#
# WHY A MANAGED KEY AT ALL, AND WHY IT IS THE ONLY COPY. O6 replaced the
# mailbox's symmetric tag with a per-message signature: the phone verifies the
# consumer's replies and heartbeats with a consumer public key it pinned at
# pairing, so the consumer must hold a private key. A key file on the
# consumer's host is a key that can be copied, backed up, mailed and read by
# anything that reaches the disk, and there is no revocation for it beyond
# re-pairing every phone. O17 puts the private half in Cloud KMS instead,
# non-exportable: the signature is an API call made as the consumer's own
# identity, no copy of the material exists — not in a fixture, not in a state
# file, not in a process's memory — and disabling the key version is what
# revokes it. internal/mailbox's KMSSigner is the Go half of that sentence: it
# holds a key version's NAME and calls the signing API, and nothing in this
# tree holds private key material.
#
# ONE KEY, AND TWO KINDS OF SIGNER: WHOEVER MAY BE THE CONSUMER. One is the
# installation's resident orchestrator (P5.1; docs/mobile/
# design/always-on-orchestrator.md §4.2-§4.3, which the reconciliation pins —
# "it signs its replies through J6's KMS signer"). The other is the project's
# admins (the owner, 2026-12-29), whose own computer runs `fugaro mailbox`:
# mailbox_admin_signer below. The orchestrator's binding is NOT here: section 4.3's
# table is orchestrator.tf's alone (orchestrator_test.go's
# TestOrchestratorIsNeverALauncher refuses the account's address as a member in
# any other file, and is right to — a grant written beside this key is one no
# reader of that table would look for), so the grant lives there under
# orchestrator_mailbox_signer and this file holds the key, the ring and the
# role it signs with. It is a custom role rather than a predefined one for the
# reason ee/keyservice/terraform/keyring's signer role gives: the nearest
# predefined role carries the verify half and the metadata reads beside
# useToSign (roles/cloudkms.signerVerifier), and a consumer signs and does
# nothing else with the key. The role holds cloudkms.cryptoKeyVersions.useToSign
# alone; RolePermissions pins the list in internal/infra/tf/cover.go and
# TestRolePinsAreTheModules holds the two to each other, so a later revision
# that widened the signer's reach would have to widen this file and that pin in
# the same change.
#
# THE SWITCH, AND WHY THE KEY IS NOT BEHIND THE ORCHESTRATOR'S ALONE. The key
# belongs to an installation that has either end of the conversation: the
# public mobile service (mobile_service.tf), whose pairing response carries
# C1's SessionResponse.ConsumerPublicKey and whose pairing QR carries that
# key's fingerprint (O16), or the resident orchestrator, which IS the consumer
# and signs with it. An installation with neither pairs no phone and signs
# nothing, so it plans exactly what it planned before this file existed — which
# is what every golden but installation-mobile holds, and what a
# previous-version installation converges to on the update that carries this
# file (docs/design/update-in-flight.md). An installation that has the pairing
# front end and no consumer yet is a real state — the mobile service's own
# switch is what brings the front end up, and the owner's go for the consumer
# is P5.1's — and it gets the key, the role and the admins' grants, and no
# orchestrator's binding. That is why the key and the role are counted on
# local.mailbox_key_on and the orchestrator's binding, in orchestrator.tf, on
# local.orchestrator_on.
#
# NOTHING HERE HOLDS DATA EXCEPT THE KEY ITSELF, and the key is the one
# resource of this tree whose loss cannot be repaired: destroy it and every
# phone that pinned its public half verifies nothing the installation ever
# signs again, with no error anywhere until someone re-pairs by hand. So it
# carries prevent_destroy (deploy/terraform's TestPreventDestroy), and
# internal/infra/tf classifies google_kms_crypto_key as data-bearing (D1551),
# which is what refuses a plan that would delete or replace it.
#
# TURNING THE SWITCH OFF IS NOT A PLAN THIS ROOT MAY MAKE, and the first
# lesson of the opt-out is that. Both switches off drops local.mailbox_key_on
# to false and the key's count to zero, and the key carries prevent_destroy —
# so Terraform refuses the WHOLE plan ("Instance cannot be destroyed") and
# applies nothing, and the ring, the role and the bindings cannot
# be removed in that plan either. Taking the key out for good is two owner
# steps, the credentials bundle's and the voice hop's shape (credentials.tf,
# voice.tf; each is pinned by its own test in deploy/terraform), in this order:
#
#   1. terraform state rm 'module.installation.google_kms_crypto_key.mailbox_consumer[0]'
#      — forgets the key. It deletes nothing in GCP, destroys no material and
#      leaves every public half a phone has pinned exactly as it was. The
#      address is the installation ROOT's (the resource is inside
#      `module "installation"`, so the bare address names nothing in that state
#      and `terraform state rm` refuses it), and the single quotes are: `[0]`
#      is a glob to zsh, which would refuse the command before terraform ran.
#   2. an ordinary plan and apply with the switches off, which removes the
#      ring, the role and the bindings and touches no key.
#
# A plan that typed that removal without these steps would meet D1551's guard
# instead, which asks its owner by name (tf.Guard) — but it never gets the
# chance, because Terraform refuses first. `fugaro update` does not do step 1
# itself: a key it forgot is one a later apply cannot create again. It names the
# key in var.mobile_service_held instead, so its own runs with the mobile
# service off keep the key and are never refused over it.
#
# THE API IS ENABLED HERE OR NOT AT ALL (apis.tf): a key cannot be created in a
# project whose Cloud KMS API is off, and enabling it is free.

locals {
  # Both switches, for the reason the header gives: the key is the pairing front
  # end's and the consumer's, so either one of them being on is enough, and an
  # installation that has neither plans nothing here. Each resource below also
  # stays where var.mobile_service_held names it.
  mailbox_key_on = local.mobile_service_on || local.orchestrator_on

  # The key ring's and the key's names, written out rather than derived from
  # var.fugaro_project: the pair is the installation's one signing key, and
  # internal/mailbox's KMSSigner and the update step that publishes the public
  # half both name it by these literals (ConsumerKeyRingName,
  # ConsumerCryptoKeyPath). A name derived from a variable is a name a
  # hand-edited tfvars moves, and a moved name is a second key beside the one
  # every paired phone pinned.
  mailbox_key_ring   = "fugaro-mailbox"
  mailbox_crypto_key = "fugaro-mailbox-consumer"

  # The key's own resource name, which orchestrator.tf's signing grant writes
  # as a literal for that file's launcher row's reason — a reference to a
  # resource's computed name reaches the plan as UNKNOWN, and the cover could
  # then admit a grant of this role on any key of the project — so the literal
  # is composed once here from the two names above and pinned by
  # internal/infra's TestMailboxKeyNamesAreTheGoSpellings.
  mailbox_crypto_key_id = "projects/${var.project}/locations/${var.region}/keyRings/${local.mailbox_key_ring}/cryptoKeys/${local.mailbox_crypto_key}"

  # The admins who may sign: people and groups of them, never a whole domain or
  # a service account, and only where the key and the role both exist.
  mailbox_admin_signers = local.mailbox_key_on || (local.mobile_on["key"] && local.mobile_on["role"]) ? [for m in var.operators : m if startswith(m, "user:") || startswith(m, "group:")] : []
}

# The ring the key lives in. A ring holds no material and cannot be deleted
# once it holds a key, which is why nothing here carries a lifecycle setting:
# the thing worth keeping is the key below, and it refuses its own removal.
resource "google_kms_key_ring" "mailbox" {
  count = local.mailbox_key_on || local.mobile_on["ring"] ? 1 : 0

  project  = var.project
  name     = local.mailbox_key_ring
  location = var.region

  depends_on = [google_project_service.this]
}

# The key itself: ONE version, Ed25519, asymmetric signing, and a private half
# that cannot be exported — the whole of O17's first sentence. version_template
# is what creates the first version, so no google_kms_crypto_key_version block
# stands beside it and no version is ever created by hand.
#
# SOFTWARE and not HSM, and it is not a preference: Cloud KMS offers Ed25519 at
# SOFTWARE alone — HSM does not carry the algorithm — which is the fact
# ee/keyservice/terraform/keyring's own key states. What the protection level
# buys the phone is the same either way: the material is in the managed store,
# the API is the only way to use it, and the account's useToSign is the only
# grant that reaches it.
resource "google_kms_crypto_key" "mailbox_consumer" {
  count = local.mailbox_key_on || local.mobile_on["key"] ? 1 : 0

  # No project argument: the crypto key's project is the key ring's, which the
  # provider takes from key_ring's own id (the resource has no project field at
  # this pin), and the ring below names it.
  name     = local.mailbox_crypto_key
  key_ring = google_kms_key_ring.mailbox[0].id
  purpose  = "ASYMMETRIC_SIGN"

  version_template {
    algorithm        = "EC_SIGN_ED25519"
    protection_level = "SOFTWARE"
  }

  lifecycle {
    prevent_destroy = true
  }

  depends_on = [google_project_service.this]
}

# The signer's role: cloudkms.cryptoKeyVersions.useToSign, and nothing else.
# It is the project's role rather than a key-level binding of a wider one, so
# that the reach a plan grants is a permission list internal/infra/tf pins by
# role ID and not an inherited role's whole surface.
resource "google_project_iam_custom_role" "mailbox_signer" {
  count = local.mailbox_key_on || local.mobile_on["role"] ? 1 : 0

  project     = var.project
  role_id     = "fugaroMailboxSigner"
  title       = "Fugaro mailbox signer"
  description = "Signs with the installation's consumer key and does nothing else with it: the private half is in Cloud KMS and this is the account's only way to reach it."
  permissions = ["cloudkms.cryptoKeyVersions.useToSign"]

  depends_on = [google_project_service.this]
}

# The project's admins may sign too (the owner, 2026-12-29): var.operators is
# the roster's admin role, so a `fugaro update` after a grant or a revoke adds or
# removes exactly that person's row. It is not the Firebase root's admins list,
# which is the project's GCP owners and editors, nor its budget_admins. Every
# admin can therefore sign answers to phones as the project; SECURITY.md says so.
# The key and the role are literals for the orchestrator's binding's reason.
resource "google_kms_crypto_key_iam_member" "mailbox_admin_signer" {
  for_each = toset(local.mailbox_admin_signers)

  crypto_key_id = local.mailbox_crypto_key_id
  role          = "projects/${var.project}/roles/fugaroMailboxSigner"
  member        = each.value

  depends_on = [google_kms_crypto_key.mailbox_consumer, google_project_iam_custom_role.mailbox_signer]
}
