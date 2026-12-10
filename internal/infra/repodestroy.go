package infra

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	terraform "github.com/dimipaun/fugaro/deploy/terraform"
)

// The destroy-only root a repository's own root is retired from on a machine
// that holds no copy of the tree its state was applied with (issue #5124).
//
// ground-rules UO6 (D3451) deleted gcp/roots/repo and gcp/modules/repo from the
// binary, so the retirement of the root a release behind applied can no longer
// open the configuration that root was planned with unless the machine still
// holds the copy that release wrote into its own workdir (ReuseWorkdir). The
// state in the bucket is the other half of what the update can read, and it is
// the half the retirement decides from: RootRetirements names every address the
// repository's own root manages, and a destroy plan takes exactly that set apart
// whatever the configuration says -- Terraform destroys what the state holds,
// and reads lifecycle.prevent_destroy from the CONFIGURATION, of which this root
// carries none. No repository root's resource kind has such a block (DG3, D3430:
// deploy/terraform's TestPreventDestroy lists every one that does, and none is
// in the repository module), so the root written here is the provider the
// installation pins and nothing else, and a machine's missing copy of the old
// tree stops being the manual removal D3457 accepted: the HARD RULE of CLAUDE.md
// is that `fugaro update` is the whole upgrade, with no deletion left to a
// person.
//
// The root is written to a directory of its own, destroy/ under the
// repository's workdir, and never to gcp/roots/repo: ReuseWorkdir owns "the tree
// the release behind left", and a copy this binary wrote must never be opened
// as if that release had written it -- --forget reads the same seam for its own
// rollback, and the release notes' by-hand removal describes the OTHER path.
const (
	// RepoDestroyDir is the subdirectory of a repository's workdir the
	// destroy-only root lives in.
	RepoDestroyDir = "destroy"
	// repoDestroyRoot is the root's own directory below it. It is not a name
	// terraformRoots holds: no embedded tree carries this root, and
	// PrepareWorkdir never writes it.
	repoDestroyRoot = "repo"
	// repoDestroyLock is the dependency lock the root is written with: the
	// installation root's own, whose only provider is hashicorp/google --
	// exactly the provider set a repository root's state names, so init
	// resolves nothing and the version is the one this release applies
	// everywhere else.
	repoDestroyLock = "gcp/roots/installation/.terraform.lock.hcl"
)

// repoDestroyMain is the destroy-only root: the installation root's own terraform
// and provider blocks, with no module below them. The provider constraint's floor
// is the modules' (>= 8.4.0, < 9.0.0) rather than a root's exact pin, because the
// version is settled by the lock file written beside it: a second exact pin here
// would be a copy to keep in step for nothing.
const repoDestroyMain = `# Written by fugaro update for the retirement of this repository's own root
# on a machine that holds no copy of the tree its state was applied with
# (#5124). It declares no resource: the destroy plan takes the state apart and
# the state is the whole configuration it needs.
terraform {
  required_version = ">= 1.9.0, < 2.0.0"

  required_providers {
    google = {
      source  = "hashicorp/google"
      version = ">= 8.4.0, < 9.0.0"
    }
  }

  backend "gcs" {}
}

provider "google" {
  project               = var.project
  region                = var.region
  billing_project       = var.project
  user_project_override = true
}
`

// repoDestroyVariables is the two provider inputs the root reads. Nothing else
// may be declared here: a tfvars key of no variable is one terraform refuses.
const repoDestroyVariables = `variable "project" {
  type = string
}

variable "region" {
  type = string
}
`

// PrepareRepoDestroyWorkdir writes the destroy-only root for a repository's own
// state and returns it: repoWorkdir/destroy, holding the provider the
// installation pins, the project and region its provider block needs, and the
// installation root's dependency lock. It is prepare-then-plan's own shape for a
// root this binary writes rather than one the embedded tree holds, and it is
// whole and idempotent: a second update that reaches it writes the same files
// again.
//
// repoWorkdir is a repository's workdir (RepoWorkdir), which is where the
// release behind left the tree this stands in for.
func PrepareRepoDestroyWorkdir(repoWorkdir, project, region string) (*Workdir, error) {
	if !filepath.IsAbs(repoWorkdir) {
		return nil, fmt.Errorf("the workdir %s is not an absolute path", repoWorkdir)
	}
	dir := filepath.Join(repoWorkdir, RepoDestroyDir)
	root := filepath.Join(dir, "roots", repoDestroyRoot)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	vars, err := sortedJSON(map[string]any{"project": project, "region": region})
	if err != nil {
		return nil, err
	}
	lock, err := fs.ReadFile(terraform.FS, repoDestroyLock)
	if err != nil {
		return nil, fmt.Errorf("reading the installation root's dependency lock: %w", err)
	}
	for name, body := range map[string][]byte{
		"main.tf":             []byte(repoDestroyMain),
		"variables.tf":        []byte(repoDestroyVariables),
		VarsFile:              vars,
		".terraform.lock.hcl": lock,
	} {
		if err := os.WriteFile(filepath.Join(root, name), body, 0o600); err != nil {
			return nil, err
		}
	}
	return &Workdir{Dir: dir, Root: root}, nil
}
