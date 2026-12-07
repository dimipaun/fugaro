//go:build terraform

package infra

// The provider and backend overrides the terraform-tagged rigs plan with:
// no credential, no state bucket, no API call (mcpauth_store_terraform_test.go,
// firebase_region_terraform_test.go).
//
// This file also held the generator of internal/infra/testdata's
// repo_root_*_addresses.golden, and ground-rules UO6 (D3451) took it with the
// tree it planned: it copied the embedded gcp/ tree into a temp dir and ran
// terraform over deploy/terraform/gcp/roots/repo, and that root and its module
// are gone from this repository. The goldens are frozen evidence of the tree
// the release behind wrote, RepoSpec.Addresses mirrors them, and the untagged
// TestRepoAddressesMatchTheRealPlanGolden and ...MatchTheVertexGolden are what
// CI reads them with. Nothing regenerates them any more.

// providerOverride skips everything the google provider would otherwise
// ask Google about before it can plan: the credential's validity, the
// caller's account ID and the provider registry. A root's own provider
// block sets project, region, billing_project and user_project_override;
// an override file merges into it, so those survive.
//
// access_token is what makes the tagged rigs runnable with no credentials at
// all: the provider insists on finding one before it will even load, and
// any non-empty string satisfies it. Nothing sends it anywhere: the plans
// read no data source, so the provider never calls the API, and the token
// is never a real one.
const providerOverride = `
provider "google" {
  access_token                = "no-credentials-the-plan-makes-no-api-call"
  skip_credentials_validation = true
  skip_requesting_account_id  = true
  skip_provider_registry      = true
}
`

// backendOverride replaces a root's `backend "gcs" {}` with a local one:
// the fixtures plan a copy in a temp directory, with no state bucket and no
// state to read.
const backendOverride = `
terraform {
  backend "local" {}
}
`
