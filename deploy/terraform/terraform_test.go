package terraform

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/secretname"
)

// TestProjectJobTftestTitlesAreTheOnesInternalInfraWrites: the project job's
// tftest supplies the two IAM condition titles as input variables and asserts
// the module passes them through, so a title internal/infra never writes is
// nothing but consistent with itself. The 2026-10-19 review found exactly that
// there: the bucket condition's title read "fugaro-project-job-runs", a string
// that occurs nowhere else in the repository, while internal/infra writes
// gcp.BucketConditionTitle(saID) = "fugaro-" + saID (the golden tfvars carry
// "fugaro-fugaro-p-standard-git-0ca96e64",
// internal/infra/testdata/installation-budget-job.tfvars.json) and
// internal/infra/tf's own plan review requires title ==
// BucketConditionTitlePrefix + <account id>, so a plan carrying the literal
// would have been rejected by it. Each title is derived here instead, from the
// account id of the block it sits in, through the two functions internal/infra
// builds them with.
func TestProjectJobTftestTitlesAreTheOnesInternalInfraWrites(t *testing.T) {
	const path = "gcp/roots/installation/tests/project_job.tftest.hcl"
	data, err := fs.ReadFile(FS, path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	text := string(data)
	// An assignment, not a comparison: the same file asserts on
	// google_service_account.job.account_id == "..." and on a condition's own
	// title == "...", and those are the module's values read back, not the
	// variables this test is about.
	reAccount := regexp.MustCompile(`account_id\s*=\s*"([^"]+)"`)
	reBucketTitle := regexp.MustCompile(`bucket_condition\s*=\s*\{[^}]*?title\s*=\s*"([^"]+)"`)
	reTokenTitle := regexp.MustCompile(`token_condition\s*=\s*\{[^}]*?title\s*=\s*"([^"]+)"`)

	accounts := reAccount.FindAllStringSubmatchIndex(text, -1)
	if len(accounts) == 0 {
		t.Fatalf("%s declares no job account: the test file this checks is gone or reworded", path)
	}
	for n, a := range accounts {
		// Each block's own account id, its titles following it and the next
		// block's account id the boundary.
		end := len(text)
		if n+1 < len(accounts) {
			end = accounts[n+1][0]
		}
		sec := text[a[0]:end]
		id := text[a[2]:a[3]]
		bucket := reBucketTitle.FindStringSubmatch(sec)
		token := reTokenTitle.FindStringSubmatch(sec)
		if bucket == nil || token == nil {
			t.Errorf("%s: the block whose account id is %q declares no bucket_condition/token_condition title of its own (bucket %v, token %v): this test pairs each account with the titles that follow it, so a reworded block must not leave it pairing the wrong two", path, id, bucket, token)
			continue
		}
		if want := gcp.BucketConditionTitle(id); bucket[1] != want {
			t.Errorf("%s: the block whose account id is %q gives its bucket condition the title %q, want %q (gcp.BucketConditionTitle, the title internal/infra writes into the tfvars and its plan review requires): a plan carrying the other would be rejected by internal/infra/tf/cover.go, and nothing else in the repository spells that string", path, id, bucket[1], want)
		}
		if want := gcp.ProjectTokenBucketConditionTitle(id); token[1] != want {
			t.Errorf("%s: the block whose account id is %q gives its tokens/ condition the title %q, want %q (gcp.ProjectTokenBucketConditionTitle)", path, id, token[1], want)
		}
	}
}

// TestProjectJobTftestAppKeyNameIsTheOneInternalInfraWrites: the tftest run
// shared_job_mounting_the_app_key_keeps_the_accessor asserts the module's
// secretAccessor member by the App key's project-wide container name, exactly
// like the job names and condition titles above — and a name spelled here that
// internal/infra never writes would make that assertion consistent with itself
// and with nothing else. The installation's secrets map is where that name
// comes from (internal/infra/testdata/installation-accounts.tfvars.json's
// "github-app-key" entry), and internal/infra builds it with
// gcp.ProjectSecretID from the Fugaro project name.
//
// Mutation (run, restore): change one hex digit of the name in the tftest and
// this fails; change internal/infra's naming and the tftest's run fails at
// terraform test time, since the module would grant the name the map holds
// while the run asserts the literal.
func TestProjectJobTftestAppKeyNameIsTheOneInternalInfraWrites(t *testing.T) {
	const path = "gcp/roots/installation/tests/project_job.tftest.hcl"
	data, err := fs.ReadFile(FS, path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	// The run's own secrets map, so this pairs the literal with the run that
	// asserts it rather than with any other name in the file.
	re := regexp.MustCompile(`github-app-key\s*=\s*"([^"]+)"`)
	matches := re.FindAllStringSubmatch(string(data), -1)
	if len(matches) == 0 {
		t.Fatalf("%s spells no github-app-key container: the run this test checks is gone or reworded, and the review's [low] item — the shared job account's retention, pinned by a run and not only by a plan paragraph — would be unguarded again", path)
	}
	want := gcp.ProjectSecretID("aurora", config.GitHubAppKeySecret)
	for _, m := range matches {
		if m[1] != want {
			t.Errorf("%s: the App key's project-wide container is %q, want %q (gcp.ProjectSecretID for the tftest's fugaro_project and config.GitHubAppKeySecret): the installation's secrets map holds the latter, so a member asserted by the former is a grant the plan would never create", path, m[1], want)
		}
	}
}

// The embedded tree is what fugaro update writes into its workdir, so every
// root, module and lock file it needs must be in it. Each task that adds a
// root or module adds its paths here.
func TestEmbeddedTree(t *testing.T) {
	for _, p := range []string{
		"gcp/.tflint.hcl",
		"gcp/modules/installation/versions.tf",
		"gcp/modules/installation/variables.tf",
		"gcp/modules/installation/outputs.tf",
		"gcp/roots/installation/main.tf",
		"gcp/roots/installation/variables.tf",
		"gcp/roots/installation/outputs.tf",
		"gcp/roots/installation/.terraform.lock.hcl",
		"gcp/roots/installation/tests/installation.tftest.hcl",
		"gcp/modules/project/versions.tf",
		"gcp/modules/project/variables.tf",
		"gcp/modules/project/sa.tf",
		"gcp/modules/project/job.tf",
		"gcp/modules/project/iam.tf",
		"gcp/modules/project/outputs.tf",
		// The job model's own job (design docs/job-model/spec.md items 2 and
		// 5; plan task J2b): one Cloud Run job per (profile, catalog entry),
		// on the one account the installation root creates (J2a).
		"gcp/modules/profilejob/versions.tf",
		"gcp/modules/profilejob/variables.tf",
		"gcp/modules/profilejob/job.tf",
		"gcp/modules/repo/versions.tf",
		"gcp/modules/repo/variables.tf",
		"gcp/modules/repo/secrets.tf",
		"gcp/modules/repo/registry.tf",
		"gcp/modules/repo/build.tf",
		"gcp/modules/repo/check.tf",
		"gcp/modules/repo/workflows.tf",
		"gcp/modules/repo/outputs.tf",
		"gcp/modules/workflow/versions.tf",
		"gcp/modules/workflow/variables.tf",
		"gcp/modules/workflow/sa.tf",
		"gcp/modules/workflow/job.tf",
		"gcp/modules/workflow/outputs.tf",
		"gcp/roots/repo/main.tf",
		"gcp/roots/repo/variables.tf",
		"gcp/roots/repo/outputs.tf",
		"gcp/roots/repo/.terraform.lock.hcl",
		"gcp/roots/repo/tests/repo.tftest.hcl",
		"gcp/roots/repo/tests/testdata/bitbucket-oauth.tfvars.json",
		// The shared project job's plan test (design project-centric §4.1,
		// plan tasks 3.2 and 3.5), in the installation root's own test
		// directory beside installation.tftest.hcl: what a task that adds a
		// root's test file owes this list.
		"gcp/roots/installation/tests/project_job.tftest.hcl",
		"gcp/roots/repo/tests/testdata/github-vertex.tfvars.json",
		"gcp/modules/installation/history.tf",
		"gcp/modules/installation/coordinator.tf",
		"gcp/modules/firebase/versions.tf",
		"gcp/modules/firebase/variables.tf",
		"gcp/modules/firebase/apis.tf",
		"gcp/modules/firebase/firebase.tf",
		"gcp/modules/firebase/iam.tf",
		// The member's read of this project's database (W7): the one grant
		// `fugaro update` makes to a workspace, in the file that holds the
		// role, the binding and the variable the pin travels under.
		"gcp/modules/firebase/workspace_access.tf",
		"gcp/modules/firebase/outputs.tf",
		"gcp/roots/firebase/main.tf",
		"gcp/roots/firebase/variables.tf",
		"gcp/roots/firebase/outputs.tf",
		"gcp/roots/firebase/.terraform.lock.hcl",
		"gcp/roots/firebase/tests/firebase.tftest.hcl",
		// The Batch backend's installation-level provisioning (design
		// compute-backend §8.1 task 6). Its build is a script, not HCL: the
		// wait in the middle of it has no Terraform resource.
		"gcp/modules/compute/versions.tf",
		"gcp/modules/compute/variables.tf",
		"gcp/modules/compute/apis.tf",
		"gcp/modules/compute/iam.tf",
		"gcp/modules/compute/network.tf",
		"gcp/modules/compute/preload.tf",
		"gcp/modules/compute/preload.sh",
		// The reaper's invocation (design compute-backend §8.1 task 11): the
		// module file with it, the way history.tf is listed above.
		"gcp/modules/compute/reaper.tf",
		"gcp/modules/compute/outputs.tf",
		"gcp/roots/compute/main.tf",
		"gcp/roots/compute/variables.tf",
		"gcp/roots/compute/outputs.tf",
		"gcp/roots/compute/.terraform.lock.hcl",
		"gcp/roots/compute/tests/compute.tftest.hcl",
		// The workspace root (workspaces plan W3; WU3 of the
		// workspace-projects-users plan added its second account): the
		// workspace's own service, the SA fallback's IAM account that Terraform
		// grants nothing, and the one grant that reaches the workspace's own
		// database, and nothing else — a job, a bucket or a repository here
		// would be a workspace holding a member's work (spec §9).
		"gcp/roots/workspace/main.tf",
		"gcp/roots/workspace/variables.tf",
		"gcp/roots/workspace/outputs.tf",
		"gcp/roots/workspace/.terraform.lock.hcl",
		"gcp/roots/workspace/tests/workspace.tftest.hcl",
	} {
		if _, err := fs.Stat(FS, p); err != nil {
			t.Errorf("embedded tree lacks %s: %v", p, err)
		}
	}
	// Nothing a local terraform init leaves behind may be embedded.
	walk(t, func(path string, _ []byte) {
		if strings.Contains(path, "/.terraform/") || strings.HasSuffix(path, ".tfstate") {
			t.Errorf("embedded tree holds %s, a local terraform artifact", path)
		}
	})
}

// No secret value may ever reach Terraform or its state: secrets are
// containers only, and values are added with fugaro secrets set.
func TestNoSecretVersionsInTerraform(t *testing.T) {
	walk(t, func(path string, b []byte) {
		for _, bad := range []string{"google_secret_manager_secret_version", "google_secret_manager_regional_secret_version", "secret_data"} {
			if strings.Contains(string(b), bad) {
				t.Errorf("%s mentions %s", path, bad)
			}
		}
	})
}

// Shared things are only ever granted on additively, never with a resource
// that owns the whole policy or binding, whatever the resource type
// (project, folder, organization, service account, bucket, registry, job...).
func TestNoAuthoritativeIAM(t *testing.T) {
	walk(t, func(path string, b []byte) {
		for _, blk := range allResourceBlocks(t, path, b) {
			if authoritativeIAMRE.MatchString(blk.typ) {
				t.Errorf("%s: %s is authoritative IAM (binding, policy or audit config)", path, blk.name)
			}
		}
	})
}

// Secret access is granted per secret, never on the whole project. A plan
// assertion can't enumerate every resource, so this is a text check.
//
// TWO grants of this tree are project-level secretAccessors, and each is a
// decision rather than an oversight. The first is the dynamic class's prefix
// accessor (D1931, DS2.2, credentials.tf): its containers are named by the
// callers' own subjects (fugaro_u_<sub>_<name>), so an installation cannot name
// them when it plans and there is no per-secret grant to write; what bounds the
// read is the class's one name-prefix condition, which the module takes from the
// local that the intake's own write binding takes it from
// (TestServicePrefixAccessorIsConditioned resolves both and holds them byte for
// byte). The member is the credentials service's own account and the reader is
// listed (secret_readers_test.go, E23).
//
// The second is the workspace root's person-token accessor (WC2, D2971, R6):
// the same impossibility and the same answer — the container is one per person
// and carries the verified token's own subject (fugaro_u_<sub>_claude-oauth-token,
// internal/secretname), so the workspace's own account reads it through one
// conditioned project grant, whose expression is stricter than the installation's
// (the per-person prefix AND the one name the workspace serves, never the shared
// fugaro_p_ class the intake's fence admits too), and whose reader is listed
// (secret_readers_test.go, E32).
//
// Each is admitted here BY ADDRESS and not by shape: a third project-level
// secretAccessor, one of these renamed, or either moved to another file is
// refused, and so is either one once it stops carrying its own condition. The
// workspace's is read out of its own block and compared to the Go constant that
// internal/infra/tf's cover holds the plan to, so the two spellings of the fence
// cannot drift.
func TestNoProjectLevelSecretAccessor(t *testing.T) {
	const allowedPath = "gcp/modules/installation/credentials.tf"
	const allowedName = "google_project_iam_member.credentials_prefix_accessor"
	const personPath = "gcp/roots/workspace/main.tf"
	const personName = "google_project_iam_member.workspace_person_token"
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_project_iam_member") {
			if !strings.Contains(blk.body, "secretmanager.secretAccessor") {
				continue
			}
			if path == allowedPath && blk.name == allowedName && strings.Contains(blk.body, "local.dynamic_secret_names_condition.expression") {
				continue
			}
			if path == personPath && blk.name == personName &&
				hasAttr(blk.body, "title", strconv.Quote(gcp.WorkspacePersonTokenConditionTitle)) &&
				hasAttr(blk.body, "expression", strconv.Quote(gcp.WorkspacePersonTokenCondition())) {
				continue
			}
			t.Errorf("%s: %s grants secretmanager.secretAccessor on the project, which only the dynamic class's conditioned prefix accessor (%s's %s) and the workspace's conditioned person-token accessor (%s's %s) may do", path, blk.name, allowedPath, allowedName, personPath, personName)
		}
	})
}

// The tag mover role lets a build move an existing tag, which needs
// artifactregistry.tags.delete, and nothing more: no version or package
// delete. It is granted on a registry and nowhere else — a repository's build
// account on its own and on the installation's shared one, where a shared
// image is promoted and a catalog image's content tag (the definition's own
// sha256) is moved again on a rebuild, and, since B6, the project's build
// identity on that same shared registry, because the catalog build that moves
// a content tag runs as the project and not as a repository whose root may be
// gone (D2301) — never on the project.
func TestTagMoverRoleIsTagsDeleteOnly(t *testing.T) {
	roles, grants := 0, 0
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_project_iam_custom_role") {
			if blk.name != "google_project_iam_custom_role.tag_mover" {
				continue
			}
			roles++
			m := regexp.MustCompile(`(?s)\n\s*permissions\s*=\s*\[(.*?)\]`).FindStringSubmatch(blk.body)
			if m == nil {
				t.Errorf("%s: %s has no literal permissions list", path, blk.name)
				continue
			}
			var perms []string
			for _, p := range regexp.MustCompile(`"([^"]*)"`).FindAllStringSubmatch(m[1], -1) {
				perms = append(perms, p[1])
			}
			if fmt.Sprint(perms) != "[artifactregistry.tags.delete]" {
				t.Errorf("%s: %s holds %v, want exactly artifactregistry.tags.delete", path, blk.name, perms)
			}
		}
		for _, typ := range []string{"google_project_iam_member", "google_artifact_registry_repository_iam_member"} {
			for _, blk := range resourceBlocks(t, path, b, typ) {
				// The role is named two ways: the repository module reads it
				// from the installation's own role_ids, and the installation
				// module spells the literal path its own apply is planned
				// against (a computed role reaches the plan as unknown).
				if !strings.Contains(blk.body, "tag_mover") && !strings.Contains(blk.body, "fugaroTagMover") {
					continue
				}
				grants++
				if typ != "google_artifact_registry_repository_iam_member" {
					t.Errorf("%s: %s grants the tag mover role through %s: it is a registry-level grant, on the build account's own registries", path, blk.name, typ)
					continue
				}
				switch path {
				case "gcp/modules/installation/build_identity.tf":
					// B6: the project's build identity holds it on the shared
					// registry, which is the role the per-repository build
					// account held there until this task — a catalog build
					// moves the moving latest and the definition's sha256 tag
					// of an entry whose repository root may be gone (D2301).
					if blk.name != "google_artifact_registry_repository_iam_member.build_identity_shared_tag_mover" {
						t.Errorf("%s: %s grants the tag mover in the installation module and is not B6's one grant of it (build_identity_shared_tag_mover)", path, blk.name)
					}
					if !hasAttr(blk.body, "member", "google_service_account.build_identity[0].member") {
						t.Errorf("%s: %s grants the tag mover to a member that is not the project's build identity", path, blk.name)
					}
					if !hasAttr(blk.body, "repository", "google_artifact_registry_repository.shared.repository_id") {
						t.Errorf("%s: %s must grant the tag mover on the installation's shared registry", path, blk.name)
					}
				default:
					// The member is the repository's own build account: an
					// account the module creates, never a person, a job
					// account or another repository's build.
					if !hasAttr(blk.body, "member", "google_service_account.build.member") {
						t.Errorf("%s: %s grants the tag mover to a member that is not the repository's own build account", path, blk.name)
					}
					switch path {
					case "gcp/modules/repo/build.tf":
						if !hasAttr(blk.body, "repository", "google_artifact_registry_repository.images.repository_id") {
							t.Errorf("%s: %s must grant the tag mover on the repository's own registry", path, blk.name)
						}
					case "gcp/modules/repo/registry.tf":
						if !hasAttr(blk.body, "repository", "var.installation.shared_registry") {
							t.Errorf("%s: %s must grant the tag mover on the installation's shared registry", path, blk.name)
						}
					default:
						t.Errorf("%s: %s grants the tag mover role on neither the repository's own registry nor the installation's shared one", path, blk.name)
					}
				}
			}
		}
	})
	if roles != 1 || grants != 3 {
		t.Errorf("found %d tag mover roles and %d grants, want 1 role and 3 grants (the repository's own registry, modules/repo/build.tf; the installation's shared one, modules/repo/registry.tf; and, since B6, the project's build identity on that same shared registry, modules/installation/build_identity.tf)", roles, grants)
	}
}

// The base images are copied into fugaro-base by fugaro update, as the person running
// it (design m11 §3.3): a build account must never be able to write that
// registry, since the image every repository's credential step runs comes
// from it. So the only grant on the base registry that is not a reader's is
// the operators' writer role, and no grant of any kind to a service account
// writes it.
func TestMirrorRunsAsUserNotBuildAccount(t *testing.T) {
	writers := 0
	walk(t, func(path string, b []byte) {
		// Nor may anything grant a registry write role on the whole project,
		// which would cover fugaro-base.
		for _, typ := range []string{"google_project_iam_member", "google_project_iam_binding"} {
			for _, blk := range resourceBlocks(t, path, b, typ) {
				if regexp.MustCompile(`roles/artifactregistry\.(writer|admin|repoAdmin)`).MatchString(blk.body) {
					t.Errorf("%s: %s grants an Artifact Registry write role on the whole project", path, blk.name)
				}
			}
		}
		for _, typ := range []string{"google_artifact_registry_repository_iam_member", "google_artifact_registry_repository_iam_binding", "google_artifact_registry_repository_iam_policy"} {
			for _, blk := range resourceBlocks(t, path, b, typ) {
				onBase := strings.Contains(blk.body, "repository.base.") || strings.Contains(blk.body, "base_registry") || strings.Contains(blk.body, `"fugaro-base"`)
				if !onBase {
					continue
				}
				switch {
				case hasAttr(blk.body, "role", `"roles/artifactregistry.reader"`):
				case blk.name == typ+".base_writer" && path == "gcp/modules/installation/iam.tf" && typ == "google_artifact_registry_repository_iam_member" &&
					strings.Contains(blk.body, "toset(var.operators)") && hasAttr(blk.body, "member", "each.value"):
					writers++
				default:
					t.Errorf("%s: %s grants something other than reader on the base registry to something other than the operators", path, blk.name)
				}
			}
		}
	})
	if writers != 1 {
		t.Errorf("found %d operator writer grants on the base registry, want exactly 1", writers)
	}
}

// TestRemoteRepositoryIsARemotePullThroughProxyOfGhcr: the installation
// owns a Docker remote repository over https://ghcr.io, in the project it
// installs into, named like every other fugaro registry, unauthenticated
// (the packages are public), without cleanup policies (design §7), without
// prevent_destroy (DG3: a registry repository is recreatable, D3430, and a
// pull-through cache holds nothing of its own), and with upstream
// validation left on (design §2.3) so a typo fails the apply.
//
// Assertions use this file's own helpers, resourceBlocks and hasAttr —
// there is no HCL decoder here, and adding one would be a new dependency
// in a test that only needs to read our own HCL (TestResourceBlocks at
// :288 is the model).
func TestRemoteRepositoryIsARemotePullThroughProxyOfGhcr(t *testing.T) {
	found := 0
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_artifact_registry_repository") {
			if blk.name != "google_artifact_registry_repository.ghcr" {
				continue
			}
			found++
			if !hasAttr(blk.body, "mode", `"REMOTE_REPOSITORY"`) ||
				!hasAttr(blk.body, "format", `"DOCKER"`) ||
				!hasAttr(blk.body, "repository_id", "var.names.ghcr_registry") ||
				!hasAttr(blk.body, "uri", `"https://ghcr.io"`) {
				t.Errorf("%s: %s is not the remote repository (design §3.1)", path, blk.name)
			}
			if strings.Contains(blk.body, "cleanup_policies") {
				t.Errorf("%s: %s must carry no cleanup policies (design §7)", path, blk.name)
			}
			// Validation is left at its default: an unset attribute, so
			// assert the absence of the escape hatch, not its value.
			if strings.Contains(blk.body, "disable_upstream_validation") {
				t.Errorf("%s: %s must not disable upstream validation (design §2.3)", path, blk.name)
			}
			if !hasAttr(blk.body, "labels", `{ fugaro = "managed" }`) {
				t.Errorf("%s: %s must carry fugaro=managed", path, blk.name)
			}
		}
	})
	if found != 1 {
		t.Errorf("found %d google_artifact_registry_repository.ghcr blocks, want exactly 1", found)
	}
}

// TestRemoteRepositoryReaderGrants: exactly three reader grants on the new
// remote repository, and nothing else. The operators' (the run that pins
// reads the verified digest back through the proxy with their own
// credentials, design §3.2), each repository's build account's (Cloud
// Build pulls the derived build's step image and its FROM through it,
// design §6) and — since B6 — the project's build identity's, which is what
// a catalog build pulls those same images as once its repository's root is
// retired (modules/installation/build_identity.tf). None writes it: the
// packages are public, so nothing in the repository is ever written
// (§2.3, §5.2).
//
// All three must name the remote repository and nothing that matches
// TestMirrorRunsAsUserNotBuildAccount's own substring test for "on the
// base registry" — that test reads a grant as being on fugaro-base when
// its body contains "base_registry" or "repository.base.".
// The count is the whole point, so it is taken over EVERY iam_member whose
// body names ghcr rather than over the blocks by name: a fourth grant added
// anywhere — a writer, another reader, a grant on another resource that
// happens to name the repository — is a failure here.
func TestRemoteRepositoryReaderGrants(t *testing.T) {
	// "path|resource" -> the member it must grant.
	const identityGhcr = "gcp/modules/installation/build_identity.tf|" +
		"google_artifact_registry_repository_iam_member.build_identity_ghcr_reader"
	want := map[string]string{
		"gcp/modules/installation/iam.tf|google_artifact_registry_repository_iam_member.ghcr_reader": "toset(var.operators)",
		"gcp/modules/repo/build.tf|google_artifact_registry_repository_iam_member.build_ghcr":        "google_service_account.build.member",
		identityGhcr: "google_service_account.build_identity[0].member",
	}
	seen := map[string]bool{}
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_artifact_registry_repository_iam_member") {
			if !strings.Contains(blk.body, "ghcr") {
				continue
			}
			id := path + "|" + blk.name
			member, known := want[id]
			if !known {
				t.Errorf("%s: %s grants on the remote repository and is not one of the two known grants: the remote repository is read-only (design §5.2)", path, blk.name)
				continue
			}
			seen[id] = true
			switch {
			case !hasAttr(blk.body, "role", `"roles/artifactregistry.reader"`):
				t.Errorf("%s: %s must be a reader grant: neither the operator's read-back nor the build account writes the remote repository (design §5.2)", path, blk.name)
			case !strings.Contains(blk.body, member):
				t.Errorf("%s: %s must grant %s", path, blk.name, member)
			case strings.Contains(blk.body, "base_registry") || strings.Contains(blk.body, "repository.base.") || strings.Contains(blk.body, `"fugaro-base"`):
				t.Errorf("%s: %s names the base registry: the remote repository's grant must name ghcr_registry and nothing else", path, blk.name)
			}
		}
	})
	for id := range want {
		if !seen[id] {
			t.Errorf("%s: no such grant", id)
		}
	}
}

// TestSharedRegistryRepoIDMatchesTheModule: the installation module declares
// the shared image registry's ID as a literal — Terraform cannot call Go —
// and this is the only place the two spellings meet (design
// docs/forge-authorship-images/shared-images.md §2.6). A rename on either side
// fails here rather than shipping an installation whose repositories grant
// their build and job accounts on a repository nobody created, or whose
// builds push into a repository their readers do not hold.
func TestSharedRegistryRepoIDMatchesTheModule(t *testing.T) {
	const path = "gcp/modules/installation/registry.tf"
	b, err := fs.ReadFile(FS, path)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, blk := range resourceBlocks(t, path, b, "google_artifact_registry_repository") {
		if blk.name != "google_artifact_registry_repository.shared" {
			continue
		}
		found++
		if want := gcp.SharedRegistryRepoID(); !hasAttr(blk.body, "repository_id", `"`+want+`"`) {
			t.Errorf("%s: %s does not set repository_id = %q (gcp.SharedRegistryRepoID, the name internal/infra passes to each repository root and internal/backend/gcp will build the shared image's path from): a literal on one side and the other side's name are the same string or the installation is broken", path, blk.name, want)
		}
		if !hasAttr(blk.body, "format", `"DOCKER"`) || !hasAttr(blk.body, "location", "var.region") {
			t.Errorf("%s: %s must be a Docker registry in the installation's region", path, blk.name)
		}
		if !hasAttr(blk.body, "labels", `{ fugaro = "managed" }`) {
			t.Errorf("%s: %s must carry fugaro=managed", path, blk.name)
		}
		for _, wide := range []string{`"allUsers"`, `"allAuthenticatedUsers"`} {
			if strings.Contains(blk.body, wide) {
				t.Errorf("%s: %s names %s: the shared registry holds every repository's images and is readable by the accounts the grants name and by nobody else", path, blk.name, wide)
			}
		}
	}
	if found != 1 {
		t.Errorf("found %d google_artifact_registry_repository.shared blocks in %s, want exactly 1", found, path)
	}

	// The installation module grants exactly ONE principal on it, and that is
	// B6's move: the project's build identity, which a catalog build runs as
	// and which no repository's root creates (it outlives them all, D2301).
	// Two grants and no third, and the member of both is that account.
	//
	// The rule the assertion used to state whole is unchanged for everybody
	// else: a per-repository principal here — a repository's build account, or
	// its job accounts — would be a grant to it on every repository's shared
	// images at once, which is why its writer and readers are granted by that
	// repository's own root (modules/repo/registry.tf).
	installGrants := 0
	walk(t, func(p string, b []byte) {
		if !strings.HasPrefix(p, "gcp/modules/installation/") {
			return
		}
		for _, blk := range resourceBlocks(t, p, b, "google_artifact_registry_repository_iam_member") {
			if !strings.Contains(blk.body, "repository.shared") && !strings.Contains(blk.body, gcp.SharedRegistryRepoID()) {
				continue
			}
			installGrants++
			if !hasAttr(blk.body, "member", "google_service_account.build_identity[0].member") {
				t.Errorf("%s: %s grants a member on the shared registry that is not the project's build identity: the per-repository principals are granted there by their own repository's root (modules/repo/registry.tf), and a grant to one of them here would reach every repository's shared images at once", p, blk.name)
			}
			if !hasAttr(blk.body, "count", "local.credentials_service_on ? 1 : 0") {
				t.Errorf("%s: %s is not gated on the credentials service: the registry reach belongs to the account a catalog build runs as, and an installation that runs none plans neither", p, blk.name)
			}
		}
	})
	if installGrants != 2 {
		t.Errorf("found %d grants on the shared registry in the installation module, want 2 (the project's build identity's writer and tag mover, B6): a third is a reach nobody classified", installGrants)
	}
}

// Destroying the Terraform config must never turn off an API the project
// (or someone else in it) still uses.
func TestProjectServicesKeepOnDestroy(t *testing.T) {
	n := 0
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_project_service") {
			n++
			for _, attr := range []string{"disable_on_destroy", "disable_dependent_services"} {
				if !hasAttr(blk.body, attr, "false") {
					t.Errorf("%s: %s lacks %s = false", path, blk.name, attr)
				}
			}
		}
	})
	if n == 0 {
		t.Error("no google_project_service block found")
	}
}

// TestPreventDestroy is DG3: prevent_destroy follows the delete classes
// (docs/ground-rules/delete-classes.md, D3430; reconciliation F40). What a
// removal takes away is one directory -- internal/infra/tf's removalClasses,
// which tf.RemovalClass answers a whole change from -- and a lifecycle block
// that contradicts it is a plan the managed gate admits and Terraform aborts:
// the step would fail at the apply, which is the loss F40 names.
//
// Two directions, and the second is why the task exists:
//
//   - a block whose TYPE the table calls recreatable carries no
//     prevent_destroy. The gate admits a recreatable delete on its own
//     (D3430), and a block refusing that same plan fails the whole apply for
//     a removal fugaro has already decided it may make. The registry
//     repositories were the case -- an Artifact Registry repository is
//     recreatable and its images are rebuilt beside it (DG6) -- and every
//     one of them lost the block in DG3.
//   - a resource whose contents an apply cannot put back keeps it, named one
//     by one below. The list is the modules' promise and is held against the
//     table, so a type reclassified under D3430 cannot keep a block its class
//     no longer justifies; and it is per resource rather than per type,
//     because not every irreplaceable thing of this tree is pinned: the web
//     API key, the log bucket, its view and the project marker object are
//     irreplaceable by class and pinned by nothing, and rightly so -- an
//     ordinary plan replaces the key and rewrites the marker, and turning an
//     installation's log isolation off removes the bucket and the view, so a
//     lifecycle block on any of them would abort a plan the product makes.
//
// The member types (the IAM grants) and the service account appear in neither
// direction: their class is decided per change (D3454, D3456) by the member
// the plan removes, which a static block cannot follow. Any block of one that
// started carrying prevent_destroy fails below as a block this test does not
// list.
func TestPreventDestroy(t *testing.T) {
	// The resources that keep it, as the walk names them: path, then the
	// block's type.name.
	keep := []string{
		"gcp/modules/firebase/firebase.tf google_firebase_database_instance.this",
		"gcp/modules/installation/bucket.tf google_storage_bucket.runs",
		"gcp/modules/installation/credentials.tf google_secret_manager_secret.credentials_bundle",
		"gcp/modules/installation/licence.tf google_secret_manager_secret.licence_renewal",
		"gcp/modules/installation/mailbox_key.tf google_kms_crypto_key.mailbox_consumer",
		"gcp/modules/installation/mcpauth_store.tf google_storage_bucket.mcpauth_store",
		"gcp/modules/installation/orchestrator.tf google_secret_manager_secret.pairing_key",
		"gcp/modules/installation/push_key.tf google_kms_crypto_key.push_sender",
		"gcp/modules/installation/secrets.tf google_secret_manager_secret.project",
		"gcp/modules/installation/secrets.tf google_secret_manager_secret.voice_provider_keys",
		"gcp/modules/repo/secrets.tf google_secret_manager_secret.this",
	}
	got := map[string]bool{}
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "") {
			if !hasAttr(blk.body, "prevent_destroy", "true") {
				continue
			}
			got[path+" "+blk.name] = true
			if class := tf.RemovalClass(tf.ResourceChange{Type: blk.typ}, nil); class != tf.ClassIrreplaceable {
				t.Errorf("%s: %s carries prevent_destroy and DG0's table calls %s %s (D3430): the gate admits that removal and this block would abort the apply carrying it, so the block has to go", path, blk.name, blk.typ, class)
			}
		}
	})
	for _, name := range keep {
		if !got[name] {
			t.Errorf("%s no longer carries prevent_destroy = true: it holds what an apply cannot put back, and the block is that promise", name)
		}
		delete(got, name)
	}
	for _, name := range slices.Sorted(maps.Keys(got)) {
		t.Errorf("%s carries prevent_destroy = true and this test does not list it: a resource that must refuse its own removal is pinned here on purpose, and one that must not is a plan the gate admitted and Terraform refused (F40)", name)
	}
}

// The consumer's signing key is the second resource of this tree with the
// opt-out shape credentials.tf's bundle has, and the first version of
// mailbox_key.tf's comment claimed the opposite of what happens: that turning
// the switches off "removes the role and the binding and leaves the key", with
// the key's own removal meeting the guard. It does not — the key carries
// prevent_destroy and is counted on local.mailbox_key_on, so with the key in
// state the whole plan fails ("Instance cannot be destroyed") and applies
// nothing, and the ring, the role and orchestrator.tf's binding cannot be
// removed in it either. Opting out is two owner steps, the bundle's order:
// forget the key with `terraform state rm` (which deletes nothing in GCP and
// leaves every pinned public half alone), then an ordinary plan with the
// switches off. This test pins that account, as
// TestCredentialsServiceOptOutIsTwoSteps does for the bundle and
// TestVoiceProviderKeyOptOutIsTwoSteps for the hop — nothing else in the tree
// states the order, and a reader left with the plan failure has no path.
func TestMailboxKeyOptOutIsTwoSteps(t *testing.T) {
	const path = "gcp/modules/installation/mailbox_key.tf"
	data, err := fs.ReadFile(FS, path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	text := string(data)
	// The address as an owner types it: module-prefixed, because the key is a
	// resource of `module "installation"` and the bare address names nothing in
	// the root's state (terraform state rm refuses it), and single-quoted,
	// because `[0]` is a glob to zsh, which fails the command with "no matches
	// found" before terraform runs (re-review N1 in credentials.tf's test).
	const step = "terraform state rm 'module.installation.google_kms_crypto_key.mailbox_consumer[0]'"
	if !strings.Contains(text, step) {
		t.Errorf("%s does not document the opt-out's first step (%q): without it a reader is left with the plan failure and no path", path, step)
	}
	for _, wrong := range []string{
		"terraform state rm google_kms_crypto_key.mailbox_consumer[0]",
		"terraform state rm module.installation.google_kms_crypto_key.mailbox_consumer[0]",
	} {
		if strings.Contains(text, wrong) {
			t.Errorf("%s carries the opt-out's first step as %q: the address needs the module prefix and single quotes, %q", path, wrong, step)
		}
	}
	// The claim that was wrong: a plan may not make this removal.
	if strings.Contains(text, "removes the role and the binding and leaves the key") {
		t.Errorf("%s still claims the opt-out is a plan this root may make: the key's prevent_destroy refuses the whole plan, and the role and the binding go with it", path)
	}
	// The two facts the two steps rest on: the key is counted on both switches
	// (so the opt-out is reachable at all), and it carries prevent_destroy.
	keys := resourceBlocks(t, path, data, "google_kms_crypto_key")
	if len(keys) != 1 || !hasAttr(keys[0].body, "prevent_destroy", "true") {
		t.Errorf("%s: the signing key must be exactly one crypto key with prevent_destroy = true (got %d blocks), which is what makes the state rm step necessary", path, len(keys))
	}
	if !strings.Contains(keys[0].body, "local.mailbox_key_on") {
		t.Errorf("%s: the key's count must be local.mailbox_key_on, so that an installation with neither end plans nothing here — and so that the opt-out is a count of zero rather than nothing to remove", path)
	}
}

// The service holds no data of its own, and the container beside it is the
// one thing worth keeping, so turning the opt-in off is NOT "a removal a plan
// may make": with the container in state, `credentials_service = null` fails
// the whole plan ("Instance cannot be destroyed") and applies nothing, and the
// service, its account and its grant cannot be removed in that plan either.
// Opting out is two owner steps — forget the container with `terraform state
// rm` (which deletes nothing in GCP), then an ordinary plan that removes the
// service — and C1.22's runbook carries them. This test pins the file's
// account of that, because the first version of the comment claimed the
// opposite (independent security review of this file, M2) and nothing else in
// the tree states the order. deletion_protection = false is what makes step
// two possible; the container's prevent_destroy is what keeps a credential
// from being deleted by a plan. The first step's address is pinned exactly as
// an owner types it — module-prefixed and quoted (re-review N1), because the
// first version of it named a resource the root's state does not hold.
func TestCredentialsServiceOptOutIsTwoSteps(t *testing.T) {
	const path = "gcp/modules/installation/credentials.tf"
	data, err := fs.ReadFile(FS, path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	text := string(data)
	// The address carries the module prefix, because the container is a
	// resource of `module "installation"` (roots/installation/main.tf) and not
	// of the root: `terraform state rm` on the bare address names nothing in
	// the root's state and is refused. internal/infra/forget.go's
	// LogBucketAddress and TagMoverRoleAddress are the same shape for the same
	// root. It is single-quoted because `[0]` is a glob to zsh, which fails the
	// command with "no matches found" rather than passing it through
	// (independent security review of this file, re-review N1).
	const step = "terraform state rm 'module.installation.google_secret_manager_secret.credentials_bundle[0]'"
	if !strings.Contains(text, step) {
		t.Errorf("%s does not document the opt-out's first step (%q): without it a reader is left with the plan failure and no path", path, step)
	}
	// The two forms that must not come back: the unprefixed address (the
	// review's N1 — it names nothing in the root), and the prefixed one
	// unquoted (zsh refuses it before terraform ever sees it).
	for _, wrong := range []string{
		"terraform state rm google_secret_manager_secret.credentials_bundle[0]",
		"terraform state rm module.installation.google_secret_manager_secret.credentials_bundle[0]",
	} {
		if strings.Contains(text, wrong) {
			t.Errorf("%s carries the opt-out's first step as %q: the address needs the module prefix and single quotes, %q", path, wrong, step)
		}
	}
	if strings.Contains(text, "is therefore a removal a plan may make") || strings.Contains(text, "removal a plan may make, not a refusal") {
		t.Errorf("%s still claims the opt-out is a removal a plan may make: it is not, the container's prevent_destroy refuses the whole plan", path)
	}
	// The two installation steps are not the whole opt-out: the invoker grants
	// and the dropped model-secret accessors are in the REPOSITORY roots, so a
	// reader who stops here leaves every one of them declaring a service that
	// is gone (re-review N2). The file has to say so.
	const repoStep = "re-applied too, and before these two steps"
	if !strings.Contains(text, repoStep) {
		t.Errorf("%s does not say that every repository root is re-applied as part of the opt-out (%q): the invoker grants and the dropped model-secret accessors live in the repository roots, and one left declaring a service that is gone cannot apply", path, repoStep)
	}
	// The two lifecycle settings the two steps depend on.
	containers := resourceBlocks(t, path, data, "google_secret_manager_secret")
	if len(containers) != 1 || !hasAttr(containers[0].body, "prevent_destroy", "true") {
		t.Errorf("%s: the bundle container must be exactly one secret with prevent_destroy = true (got %d blocks), which is what makes the state rm step necessary", path, len(containers))
	}
	services := resourceBlocks(t, path, data, "google_cloud_run_v2_service")
	if len(services) != 1 || !hasAttr(services[0].body, "deletion_protection", "false") {
		t.Errorf("%s: the service must be exactly one Cloud Run service with deletion_protection = false (got %d blocks), so the second step can remove it", path, len(services))
	}
}

// The token signer holds no roles, and no run's job or build account is
// granted anything on the Firebase project — the one account of a job's that
// is, the coordinator's writer, is granted the FP's database admin by name,
// and only once coordinator_account is set (coordinator plan task P3; the
// account is created in P5). The plan assertions check the values;
// this text check catches a grant written to either by reference, which no
// input could ever reveal.
func TestFirebaseModuleGrantsNothingToSignerOrJobs(t *testing.T) {
	n := 0
	walk(t, func(path string, b []byte) {
		if !strings.HasPrefix(path, "gcp/modules/firebase/") {
			return
		}
		n++
		code := stripComments(string(b))
		for _, typ := range []string{"google_project_iam_member", "google_service_account_iam_member", "google_project_iam_custom_role"} {
			for _, blk := range resourceBlocks(t, path, b, typ) {
				for _, bad := range []string{"google_service_account.signer.member", "google_service_account.signer.email", "serviceAccount:", "roles/storage", "roles/run."} {
					// The five names whose blocks may name a serviceAccount:
					// the history and coordinator accounts (the FP's own
					// sweeper and its writer), the member's pinned workspace
					// account (workspace_access.tf, W7), which is the one
					// principal from outside this installation, the public
					// mobile service (mobile plan task P5, mobile_token_minter
					// below) — the installation root creates that account and
					// hands it over as var.mobile_account, so the row is the
					// Firebase module's and the principal is the installation's
					// — and the issuer (launcher-does-not-mint plan task LM11,
					// issuer_minter), which is the credentials service's own
					// account, created by the installation root the same way
					// and handed over as var.issuer_account.
					// The workspace's exception is its exact address and not a
					// name prefix, so no later block whose name merely
					// contains workspace_ can borrow it; the mobile and issuer
					// ones are their exact block names for the same reason.
					if strings.Contains(blk.body, bad) && !(bad == "serviceAccount:" && (strings.Contains(blk.name, "history_") || strings.Contains(blk.name, "coordinator_") || blk.name == "google_project_iam_member.workspace_read" || blk.name == "google_service_account_iam_member.mobile_token_minter" || blk.name == "google_service_account_iam_member.issuer_minter")) {
						t.Errorf("%s: %s mentions %s", path, blk.name, bad)
					}
				}
			}
		}
		for _, bad := range []string{"fugaro-b-", "google_service_account.job", "google_service_account.build", "google_service_account.scheduler"} {
			if strings.Contains(code, bad) {
				t.Errorf("%s mentions %s: job, build and scheduler accounts hold nothing on the FP", path, bad)
			}
		}
	})
	if n == 0 {
		t.Error("no file under gcp/modules/firebase")
	}
}

// The Firebase root's own half of W7's grant. What the binding IS — the one
// read-only role and the one member — is pinned by the module's runs in
// roots/firebase/tests/firebase.tftest.hcl, but a root run's assertions cannot
// reach into a child module (that file says so), so the line that carries the
// member's pinned workspace account from the root's variable to the module's is
// pinned here. A root that dropped it would leave every one of those runs green
// and the member in no workspace.
func TestFirebaseRootPassesTheWorkspacePinToTheModule(t *testing.T) {
	const path = "gcp/roots/firebase/main.tf"
	b, err := fs.ReadFile(FS, path)
	if err != nil {
		t.Fatal(err)
	}
	body, ok := moduleBody(path, stripComments(string(b)), "firebase")
	if !ok {
		t.Fatalf("%s: no module \"firebase\" block", path)
	}
	if !hasAttr(body, "workspace_service_account", "var.workspace_service_account") {
		t.Errorf("%s: the module \"firebase\" block does not pass workspace_service_account, so the account a member's own config pins never reaches the read-only role (W7)", path)
	}

	// And the root declares the variable the pass-through reads: one without the
	// other is a plan that fails, or a pin nothing acts on.
	vb, err := fs.ReadFile(FS, "gcp/roots/firebase/variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?m)^variable\s+"workspace_service_account"\s*\{`).MatchString(stripComments(string(vb))) {
		t.Error("gcp/roots/firebase/variables.tf does not declare workspace_service_account, which roots/firebase/main.tf passes to the module")
	}
}

// moduleBody is the body of a `module "<name>" { ... }` block, or false when
// the source declares none. It is the module-call twin of resourceBlocks: same
// comment stripping, same brace matching.
func moduleBody(path, code, name string) (string, bool) {
	m := regexp.MustCompile(`(?m)^\s*module\s+"` + regexp.QuoteMeta(name) + `"\s*\{`).FindStringIndex(code)
	if m == nil {
		return "", false
	}
	open := m[1] - 1
	end := matchBrace(code, open)
	if end < 0 {
		return "", false
	}
	return code[open+1 : end], true
}

// Nobody may act as the history account (it holds firebasedatabase.admin on
// the FP): no iam member in the installation module names it, and none grants
// serviceAccountUser or serviceAccountTokenCreator on it.
func TestNoActAsOnHistoryAccount(t *testing.T) {
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_service_account_iam_member") {
			if strings.Contains(blk.body, "google_service_account.history") || strings.Contains(blk.name, "history") {
				t.Errorf("%s: %s grants on the history account", path, blk.name)
			}
		}
		for _, blk := range resourceBlocks(t, path, b, "google_project_iam_member") {
			for _, bad := range []string{"serviceAccountUser", "serviceAccountTokenCreator"} {
				if strings.Contains(blk.body, bad) {
					t.Errorf("%s: %s grants %s on the project", path, blk.name, bad)
				}
			}
		}
	})
}

func TestResourceBlocks(t *testing.T) {
	src := `
# resource "google_storage_bucket" "commented" { }
resource "google_storage_bucket" "a" {
  name = "x-${var.y}-}" # a brace } in a comment
  /* resource "google_storage_bucket" "nested" { */
  lifecycle {
    prevent_destroy = true
  }
}
resource "google_storage_bucket" "b" {
  name = format("%s", "{")
}
resource "google_storage_bucket_iam_member" "c" {
  role = "x"
}
`
	blks := resourceBlocks(t, "src.tf", []byte(src), "google_storage_bucket")
	if len(blks) != 2 || blks[0].name != "google_storage_bucket.a" || blks[1].name != "google_storage_bucket.b" {
		t.Fatalf("blocks = %+v", blks)
	}
	if !hasAttr(blks[0].body, "prevent_destroy", "true") || hasAttr(blks[1].body, "prevent_destroy", "true") {
		t.Errorf("prevent_destroy detection is wrong: %+v", blks)
	}
}

// walk calls fn with every Terraform source file in the embedded tree.
func walk(t *testing.T, fn func(path string, b []byte)) {
	t.Helper()
	n := 0
	err := fs.WalkDir(FS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !strings.HasSuffix(path, ".tf") && !strings.HasSuffix(path, ".hcl") {
			return nil
		}
		b, err := fs.ReadFile(FS, path)
		if err != nil {
			return err
		}
		n++
		fn(path, b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("the embedded tree holds no Terraform files")
	}
}

type block struct {
	typ  string
	name string // type.name
	body string // the text between the block's braces, comments removed
}

var resourceHeader = regexp.MustCompile(`(?m)^\s*resource\s+"([a-z0-9_]+)"\s+"([A-Za-z0-9_-]+)"\s*\{`)

// resourceBlocks returns the resource blocks of type typ in src, or of every
// type when typ is empty. It removes comments, then matches braces while
// skipping string literals (and the interpolations inside them), which is
// enough for our own HCL.
func resourceBlocks(t *testing.T, path string, src []byte, typ string) []block {
	t.Helper()
	code := stripComments(string(src))
	var out []block
	for _, m := range resourceHeader.FindAllStringSubmatchIndex(code, -1) {
		if typ != "" && code[m[2]:m[3]] != typ {
			continue
		}
		open := m[1] - 1
		declared := code[m[2]:m[3]]
		end := matchBrace(code, open)
		if end < 0 {
			t.Fatalf("%s: unbalanced braces in %s.%s", path, declared, code[m[4]:m[5]])
		}
		out = append(out, block{typ: declared, name: declared + "." + code[m[4]:m[5]], body: code[open+1 : end]})
	}
	return out
}

// hasAttr reports whether body sets attr to the literal value val.
func hasAttr(body, attr, val string) bool {
	return regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(attr) + `\s*=\s*` + regexp.QuoteMeta(val) + `\s*$`).MatchString(body)
}

// stripComments blanks out #, // and /* */ comments outside strings,
// keeping newlines so line anchors still work.
func stripComments(s string) string {
	var b strings.Builder
	inStr, depth := false, 0 // depth counts open ${ inside a string
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inStr && c == '\\' && i+1 < len(s):
			b.WriteByte(c)
			b.WriteByte(s[i+1])
			i++
			continue
		case inStr && depth == 0 && c == '"':
			inStr = false
		case inStr && c == '$' && i+1 < len(s) && s[i+1] == '{':
			depth++
			b.WriteString("${")
			i++
			continue
		case inStr && depth > 0 && c == '}':
			depth--
		case !inStr && c == '"':
			inStr = true
		case !inStr && (c == '#' || (c == '/' && i+1 < len(s) && s[i+1] == '/')):
			for i < len(s) && s[i] != '\n' {
				i++
			}
			if i < len(s) {
				b.WriteByte('\n')
			}
			continue
		case !inStr && c == '/' && i+1 < len(s) && s[i+1] == '*':
			i += 2
			for i+1 < len(s) && !(s[i] == '*' && s[i+1] == '/') {
				if s[i] == '\n' {
					b.WriteByte('\n')
				}
				i++
			}
			i++
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// matchBrace returns the index of the brace closing the one at open, in
// comment-free code, skipping string literals.
func matchBrace(code string, open int) int {
	depth := 0
	for i := open; i < len(code); i++ {
		switch code[i] {
		case '"':
			i = skipString(code, i)
			if i < 0 {
				return -1
			}
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// skipString returns the index of the quote closing the string opening at
// i, stepping over escapes and ${ } interpolations (which may hold strings).
func skipString(code string, i int) int {
	for j := i + 1; j < len(code); j++ {
		switch code[j] {
		case '\\':
			j++
		case '"':
			return j
		case '$':
			if j+1 < len(code) && code[j+1] == '{' {
				depth := 0
				for k := j + 1; k < len(code); k++ {
					if code[k] == '"' {
						if k = skipString(code, k); k < 0 {
							return -1
						}
						continue
					}
					if code[k] == '{' {
						depth++
					} else if code[k] == '}' {
						if depth--; depth == 0 {
							j = k
							break
						}
					}
				}
			}
		}
	}
	return -1
}

// The alert and the log exclusion pick out the check jobs by a name
// prefix, which must be the one gcp.CheckJobName gives them.
//
// The reports job's alert (reports.tf, slice P) filters on a prefix of its own,
// which is not a check job's and must not be read as one: gcp.CheckJobName's
// names are the repository checks', and the reports job's Go name is
// internal/infra's (R7) rather than this package's, so the one thing this test
// can hold about that filter is that it is exactly the prefix the installation
// module's own validation pins the job's name to.
func TestCheckJobPrefixMatchesGo(t *testing.T) {
	re := regexp.MustCompile(`job_name=~\\"\^([a-z0-9-]+)\\"`)
	seen, reports, licences := 0, 0, 0
	walk(t, func(path string, b []byte) {
		for _, m := range re.FindAllSubmatch(b, -1) {
			seen++
			switch prefix := string(m[1]); prefix {
			case reportsJobPrefix:
				reports++
				continue
			case licenceJobPrefix:
				licences++
				continue
			}
			for _, slug := range []string{"bitbucket-acme-sandbox", strings.Repeat("a", 80)} {
				if name := gcp.CheckJobName(slug); !strings.HasPrefix(name, string(m[1])) {
					t.Errorf("%s matches check jobs by %q, but the check job of %s is %s", path, m[1], slug, name)
				}
			}
		}
	})
	if seen < 3 {
		t.Errorf("found %d check-job name filters, want the alert's two and the exclusion's", seen)
	}
	if reports != 1 {
		t.Errorf("found %d reports-job name filters, want the reports alert's one", reports)
	}
	if licences != 1 {
		t.Errorf("found %d licence-renewal name filters, want the licence job's alert and no other", licences)
	}
	// ... and that prefix is the one the module's own validation pins the job's
	// name to, which is the line this test can read while the job's Go name is
	// internal/infra's (R7): a filter matching a prefix the module would not
	// accept as a job name watches for a job nobody can deploy.
	vars, err := fs.ReadFile(FS, "gcp/modules/installation/variables.tf")
	if err != nil {
		t.Fatalf("reading the installation module's variables: %v", err)
	}
	if !strings.Contains(string(vars), `startswith(var.reports.job, "`+reportsJobPrefix+`")`) {
		t.Errorf("the reports alert filters on %q, which is not the prefix the module's own validation pins the job's name to", reportsJobPrefix)
	}
	// The licence job's filter is held to the name the update WRITES instead:
	// its job name is not pinned in variables.tf (the block's `job` is the
	// input, and the validation refuses only the fugaro- prefix `fugaro runs
	// ls` counts as a workflow job), so the one line that says what the job is
	// called is the fixture the installation root's golden plan is made from —
	// internal/infra's own installation-coordinator.tfvars.json, the document
	// `fugaro update` plans with on an installation whose coordinator's job is
	// deployed, which is every installation this alert exists for.
	var fixture struct {
		Licence struct {
			Job string `json:"job"`
		} `json:"licence"`
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "internal", "infra", "testdata", "installation-coordinator.tfvars.json"))
	if err != nil {
		t.Fatalf("reading the licence job's tfvars fixture: %v", err)
	}
	if err := json.Unmarshal(b, &fixture); err != nil {
		t.Fatalf("parsing the licence job's tfvars fixture: %v", err)
	}
	if fixture.Licence.Job != licenceJobPrefix {
		t.Errorf("the licence alert filters on %q, but the job `fugaro update` plans is %q (internal/infra/testdata/installation-coordinator.tfvars.json): a filter matching a name no update writes watches for a job nobody creates", licenceJobPrefix, fixture.Licence.Job)
	}
}

// The installation's log sink and its _Default exclusion carry one arm per
// platform a Fugaro-managed job's lines can come from (design
// docs/compute-backend/spec.md §1.5, §8.1 task 4): Cloud Run's
// cloud_run_job, which every installation's sink and exclusion already
// filter on, and Cloud Batch's batch.googleapis.com/Job, without which a
// Batch run's lines sit in _Default where every project viewer reads them.
//
// Four things this pins, none of which a plan test can see as a string:
//
//   - the Cloud Run arm is byte-for-byte what it was before the Batch arm
//     existed. An installation's live sink filters on that text, and an arm
//     that drifted by a byte would move lines the installation never meant
//     to route (or stop routing its own);
//   - the Batch arm is exactly the documented one -- the resource type Batch
//     gives a job's entries, pinned to the installation's own marker;
//   - the rendered sink and exclusion filters, exactly, parenthesis for
//     parenthesis;
//   - and that neither filter mixes AND with OR at one parenthesis level.
//     Cloud Logging's query language does not group them the way most
//     languages do -- NOT has the highest precedence, "followed by OR and
//     AND in that order" (Logging query language, "Boolean operators"), so
//     AND binds *loosest* -- and a filter that mixes them at one level then
//     means something its author probably did not intend: `A1 AND A2 OR B1
//     AND B2` is `A1 AND (A2 OR B1) AND B2`, which matches only the Cloud Run
//     arm, so the Batch arm would route and exclude nothing and a Batch run's
//     task lines would sit in _Default where every project viewer reads them.
//     A filter where every level is all-AND or all-OR means the same thing
//     under either precedence, which is the property pinned here.
//
// Who can read the lines does NOT change: the arm routes into the same
// bucket, and the view's IAM member is pinned here to the launchers and
// operators it already named, so a second arm cannot widen the audience.
func TestLogSinkRoutesBothPlatforms(t *testing.T) {
	b, err := fs.ReadFile(FS, "gcp/modules/installation/logging.tf")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	arm := func(name string) string {
		t.Helper()
		m := regexp.MustCompile(`(?m)^\s*` + name + `\s*=\s*"((?:[^"\\]|\\.)*)"\s*$`).FindStringSubmatch(src)
		if m == nil {
			t.Fatalf("logging.tf has no %s local", name)
		}
		return m[1]
	}
	// The Cloud Run arm, byte for byte. This string is the one every
	// installation's sink and exclusion already carries; it is written out
	// here rather than derived, so that a change to it fails this test.
	const cloudRunArm = `resource.type=\"cloud_run_job\" AND labels.\"fugaro\"=\"managed\"`
	const batchArm = `resource.type=\"batch.googleapis.com/Job\" AND labels.\"fugaro\"=\"managed\"`
	if got := arm("fugaro_cloud_run_logs"); got != cloudRunArm {
		t.Errorf("the Cloud Run arm = %s\nwant                  %s\nthe Cloud Run arm must stay byte-for-byte unchanged", got, cloudRunArm)
	}
	if got := arm("fugaro_batch_logs"); got != batchArm {
		t.Errorf("the Batch arm = %s\nwant            %s", got, batchArm)
	}
	// How the arms are joined, in the source.
	if got, want := arm("fugaro_logs"), "((${local.fugaro_cloud_run_logs}) OR (${local.fugaro_batch_logs}))"; got != want {
		t.Errorf("the combined filter = %s\nwant                  %s\nthe arms must be one group with each arm parenthesized: Cloud Logging binds AND loosest (NOT, then OR, then AND)", got, want)
	}
	// The two rendered filters, as Cloud Logging receives them: the local
	// substituted in, and the HCL's \" unescaped back to the " the API sees.
	// Written out rather than derived, so any change to either filter fails
	// here.
	unescape := func(s string) string { return strings.ReplaceAll(s, `\"`, `"`) }
	render := func(s string) string {
		s = strings.ReplaceAll(s, "${local.fugaro_cloud_run_logs}", cloudRunArm)
		return strings.ReplaceAll(s, "${local.fugaro_batch_logs}", batchArm)
	}
	sinkFilter := unescape(render(arm("fugaro_logs")))
	wantSink := "((" + unescape(cloudRunArm) + ") OR (" + unescape(batchArm) + "))"
	if sinkFilter != wantSink {
		t.Errorf("the sink's filter renders as %s\nwant                        %s", sinkFilter, wantSink)
	}
	// The exclusion's own literal, with the file's own combined local
	// substituted in, so that a change to either (or to what hangs off the
	// group) fails here too.
	m := regexp.MustCompile(`(?m)^\s*filter\s*=\s*"((?:[^"\\]|\\.)*)"\s*$`).FindStringSubmatch(src)
	if m == nil {
		t.Fatal("logging.tf's exclusion has no quoted filter")
	}
	exclusionFilter := unescape(strings.ReplaceAll(m[1], "${local.fugaro_logs}", render(arm("fugaro_logs"))))
	wantExclusion := wantSink + ` AND NOT (resource.labels.job_name=~"^fugarochk-" AND jsonPayload.event="image-check") AND NOT logName:"run.googleapis.com%2Fvarlog%2Fsystem"`
	if exclusionFilter != wantExclusion {
		t.Errorf("the exclusion's filter renders as %s\nwant                             %s", exclusionFilter, wantExclusion)
	}
	// And the grouping itself: no group may mix AND with OR, which is what
	// makes the filter mean the same thing under Cloud Logging's precedence
	// (NOT, then OR, then AND) and the usual one.
	for _, c := range []struct{ what, filter string }{
		{"the sink's filter", sinkFilter},
		{"the exclusion's filter", exclusionFilter},
	} {
		if mixedAndOr(c.filter) {
			t.Errorf("%s mixes AND with OR in one group: %s\nCloud Logging binds AND loosest, so this does not group the way it reads", c.what, c.filter)
		}
	}
	// Both the sink and the exclusion carry both arms; the view's IAM member
	// names the launchers, the operators and the viewers — the viewer list is
	// RS4's, and a viewer reads a run's own output (D684).
	for _, want := range []string{
		"filter                 = local.fugaro_logs",
		"filter  = \"${local.fugaro_logs} AND NOT",
		"for_each = var.log_isolation ? toset(concat(var.launchers, var.operators, var.viewers)) : toset([])",
		"role     = \"roles/logging.viewAccessor\"",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("logging.tf does not contain %q", want)
		}
	}
}

// mixedAndOr reports whether filter uses AND and OR in the same group -- one
// parenthesis span, or the whole expression -- outside quoted values. Cloud
// Logging's query language is not the usual one (NOT, then OR, then AND, so
// AND binds loosest), which makes a mixed group mean something other than
// what it reads as: `A1 AND A2 OR B1 AND B2` is `A1 AND (A2 OR B1) AND B2`.
// A filter with no mixed group means the same thing under either precedence.
// Sibling groups do not count as one group: `(a OR b) AND NOT (c AND d)` has
// an OR and an AND in different spans.
func mixedAndOr(filter string) bool {
	word := func(c byte) bool {
		return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
	}
	stack := []int{0} // the innermost span is the current group; the whole expression is group 0
	next := 1
	and, or := map[int]bool{}, map[int]bool{}
	for i := 0; i < len(filter); i++ {
		switch c := filter[i]; {
		case c == '"': // a value: operators inside it are text
			for i++; i < len(filter) && filter[i] != '"'; i++ {
				if filter[i] == '\\' {
					i++
				}
			}
		case c == '(':
			stack = append(stack, next)
			next++
		case c == ')':
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		case word(c):
			j := i
			for j < len(filter) && word(filter[j]) {
				j++
			}
			group := stack[len(stack)-1]
			switch filter[i:j] {
			case "AND":
				and[group] = true
			case "OR":
				or[group] = true
			}
			i = j - 1
		}
	}
	for g := range and {
		if or[g] {
			return true
		}
	}
	return false
}

// TestMixedAndOr pins the check the sink test relies on, on the filter that
// was actually written once (an unparenthesized pair of arms) and on the ones
// that are correct, so that a checker that never fires cannot pass for a pin.
func TestMixedAndOr(t *testing.T) {
	for _, c := range []struct {
		filter string
		want   bool
	}{
		// The bug: the arms' AND clauses and the OR between them at one level.
		{`resource.type="cloud_run_job" AND labels."fugaro"="managed" OR resource.type="batch.googleapis.com/Job" AND labels."fugaro"="managed"`, true},
		{`a OR b AND c`, true},
		{`(a AND b) OR (c AND d)`, false},
		{`((a AND b) OR (c AND d)) AND NOT e`, false},
		{`((a AND b) OR (c AND d)) AND NOT (e AND f) AND NOT g`, false},
		{`resource.type="cloud_run_job" AND labels."fugaro"="managed"`, false},
		{`textPayload:"AND OR" AND severity="INFO"`, false},
	} {
		if got := mixedAndOr(c.filter); got != c.want {
			t.Errorf("mixedAndOr(%q) = %v, want %v", c.filter, got, c.want)
		}
	}
}

// Cloud Monitoring refuses an alert policy with a log-match condition and
// any other condition ("Alert policies with a log matching condition can
// only have a single condition"), and a mock-provider plan can't see that.
// So each policy with a condition_matched_log has exactly one, static,
// conditions block.
func TestLogMatchAlertPolicySingleCondition(t *testing.T) {
	n := 0
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_monitoring_alert_policy") {
			n++
			for _, v := range logMatchViolations(blk) {
				t.Errorf("%s: %s", path, v)
			}
		}
	})
	if n == 0 {
		t.Error("no google_monitoring_alert_policy block found")
	}
}

func TestLogMatchViolations(t *testing.T) {
	for _, c := range []struct {
		src  string
		want int
	}{
		{`conditions {
    condition_matched_log { filter = "a" }
  }
  conditions {
    condition_threshold { filter = "b" }
  }`, 1},
		{`conditions {
    condition_matched_log { filter = "a" }
  }
  conditions {
    condition_matched_log { filter = "b" }
  }`, 2},
		{`dynamic "conditions" {
    for_each = local.x
    content {
      condition_matched_log { filter = conditions.value }
    }
  }`, 1},
		{`conditions {
    condition_matched_log { filter = "a" }
  }`, 0},
		{`conditions {
    condition_threshold { filter = "a" }
  }
  conditions {
    condition_absent { filter = "b" }
  }`, 0},
	} {
		src := "resource \"google_monitoring_alert_policy\" \"p\" {\n  " + c.src + "\n}\n"
		blks := resourceBlocks(t, "src.tf", []byte(src), "google_monitoring_alert_policy")
		if len(blks) != 1 {
			t.Fatalf("blocks = %+v", blks)
		}
		if got := logMatchViolations(blks[0]); len(got) != c.want {
			t.Errorf("violations of\n%s\n= %q, want %d", c.src, got, c.want)
		}
	}
}

var (
	conditionsBlock = regexp.MustCompile(`(?m)^\s*(conditions|dynamic\s+"conditions")\s*\{`)
	dynamicCond     = regexp.MustCompile(`(?m)^\s*dynamic\s+"conditions"\s*\{`)
	logMatchBlock   = regexp.MustCompile(`(?m)^\s*condition_matched_log\s*\{`)
)

// logMatchViolations says how an alert policy breaks the log-match rule:
// at most one condition_matched_log, and none beside any other condition
// (a dynamic conditions block counts as several).
func logMatchViolations(blk block) []string {
	logs := len(logMatchBlock.FindAllString(blk.body, -1))
	if logs == 0 {
		return nil
	}
	var out []string
	if logs > 1 {
		out = append(out, fmt.Sprintf("%s has %d log-match conditions, want at most 1", blk.name, logs))
	}
	if n := len(conditionsBlock.FindAllString(blk.body, -1)); n != 1 || dynamicCond.MatchString(blk.body) {
		out = append(out, fmt.Sprintf("%s has a log-match condition beside other conditions (%d conditions blocks, dynamic: %v); the API allows it only alone",
			blk.name, n, dynamicCond.MatchString(blk.body)))
	}
	return out
}

// The history account gets its own narrow role, never fugaroLauncher (which
// can cancel executions and list secret metadata).
func TestHistoryAccountDoesNotHoldTheLauncherRole(t *testing.T) {
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_project_iam_member") {
			if strings.Contains(blk.body, "google_service_account.history") && strings.Contains(blk.body, "custom_role.launcher") {
				t.Errorf("%s: %s grants the launcher role to the history account", path, blk.name)
			}
		}
	})
}

// M9d: the history account writes Firestore documents with roles/datastore.user
// and holds no other datastore role (owner would let it manage databases and
// indexes). Only datastore.user and datastore.viewer exist in the tree, and
// a datastore role never lands on a service account except the history
// account's user grant.
func TestHistoryNoDatastoreAdmin(t *testing.T) {
	granted := map[string]int{}
	walk(t, func(path string, b []byte) {
		for _, typ := range []string{"google_project_iam_member", "google_storage_bucket_iam_member"} {
			for _, blk := range resourceBlocks(t, path, b, typ) {
				for _, role := range regexp.MustCompile(`roles/datastore\.[A-Za-z]+`).FindAllString(blk.body, -1) {
					granted[role]++
					switch role {
					case "roles/datastore.user":
						if blk.name != "google_project_iam_member.history_firestore" {
							t.Errorf("%s: %s grants datastore.user; only history_firestore may", path, blk.name)
						}
					case "roles/datastore.viewer":
						if strings.Contains(blk.body, "history") || strings.Contains(blk.body, "serviceAccount:") {
							t.Errorf("%s: %s grants datastore.viewer to a service account", path, blk.name)
						}
					default:
						t.Errorf("%s: %s grants %s", path, blk.name, role)
					}
				}
			}
		}
	})
	if granted["roles/datastore.user"] != 1 || granted["roles/datastore.viewer"] != 1 {
		t.Errorf("want one datastore.user and one datastore.viewer resource, got %v", granted)
	}
}

// H8: the Firestore database is an idempotent REST ensure step (a Terraform
// create of a singleton does not adopt), and the rules are REST too: no
// Terraform resource for either.
//
// The database, not the whole service: `google_firestore_index` IS Terraform
// (docs/console-fixes/contract-index.md, C-INDEX; plan task RI2), because an
// index is not a singleton the ensure step adopts — Firestore creates one from
// its fields, the provider names the resource after them, and the role the
// history job holds (datastore.user) cannot change one, so the owner-run
// Firebase root is the only place it can be declared (iam.tf). The type is
// therefore allowed by name and nothing else of the service is.
func TestNoFirestoreDatabaseResource(t *testing.T) {
	// The service's names are held by their PREFIX and not by a list of the
	// types that were Terraform at the time: a fourth declaration
	// (google_firestore_backup_schedule, or a name Google adds) is the same
	// mistake as the database, and an enumeration is what would let it in. The
	// index is the one name of the service that is Terraform, and where it may
	// be declared is the loop below. A second one is a decision rather than a
	// slip — the orchestrator's session TTL policy is the candidate the spec
	// already names (docs/central-orchestrator/reconciliation.md, D11) — and
	// this line is where it is made in the open.
	firestoreType := regexp.MustCompile(`google_firestore_[a-z0-9_]*`)
	walk(t, func(path string, b []byte) {
		code := stripComments(string(b))
		for _, m := range firestoreType.FindAllString(code, -1) {
			if m != "google_firestore_index" {
				t.Errorf("%s names %s: the Firestore database and its rules are fugaro update's REST steps, and the index is the service's only Terraform type here (RI2)", path, m)
			}
		}
		if strings.Contains(code, `"google_firebase_rules_`) {
			t.Errorf("%s declares a google_firebase_rules_ resource: the rules are fugaro update's REST step", path)
		}
	})
	// A google_firestore_index anywhere but the Firebase module is a second
	// owner of a read the installation's one Firebase project serves, and the
	// type's permit above is what the loop below holds to the module: every
	// declaration of it is in modules/firebase, and none is in a root or
	// another module.
	n := 0
	walk(t, func(path string, b []byte) {
		for range resourceBlocks(t, path, b, "google_firestore_index") {
			n++
			if !strings.HasPrefix(path, "gcp/modules/firebase/") {
				t.Errorf("%s declares a google_firestore_index: the run index's composite indexes belong to the Firebase module alone (RI2), whose root is the one `fugaro update` applies against the Firebase project", path)
			}
		}
	})
	if n == 0 {
		t.Errorf("no google_firestore_index is declared anywhere: the run index's reads need their composite indexes (contract-index.md, RI2)")
	}
}

// The history account may read the runs bucket (objectViewer) and nothing
// more there, and the Firebase module (which has no bucket) never names one.
func TestHistoryRunsBucketIsReadOnly(t *testing.T) {
	n := 0
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_storage_bucket_iam_member") {
			if strings.Contains(blk.body, "google_service_account.history") {
				n++
				if !hasAttr(blk.body, "role", `"roles/storage.objectViewer"`) {
					t.Errorf("%s: %s grants the history account more than objectViewer", path, blk.name)
				}
			}
		}
	})
	if n != 1 {
		t.Errorf("want one bucket grant to the history account, got %d", n)
	}
}

// M9d: serviceusage.services.use (serviceUsageConsumer) is granted on the
// Firebase project only, in the firebase module, to the readers set (the
// people and the viewer list, exactly as datastore.viewer is: the spend
// history is one of the reads a viewer is for, and a datastore.viewer
// without the quota project is a Firestore call that is refused) and the
// history account; never to job accounts, never with a domain or wildcard
// member.
func TestUsageConsumerOnlyInFirebaseModule(t *testing.T) {
	seen := map[string]bool{}
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_project_iam_member") {
			if !strings.Contains(blk.body, "serviceusage.serviceUsageConsumer") {
				continue
			}
			seen[blk.name] = true
			if !strings.Contains(path, "modules/firebase/") {
				t.Errorf("%s: %s grants serviceUsageConsumer outside the firebase module", path, blk.name)
			}
			if strings.Contains(blk.body, "domain:") || strings.Contains(blk.body, `"*"`) || strings.Contains(blk.body, "allUsers") {
				t.Errorf("%s: %s grants serviceUsageConsumer to a domain or wildcard", path, blk.name)
			}
			if blk.name == "google_project_iam_member.history_usage" {
				if !strings.Contains(blk.body, "var.history_account") {
					t.Errorf("%s: history_usage does not name the history account", path)
				}
			} else if blk.name != "google_project_iam_member.usage_consumer" || !strings.Contains(blk.body, "setunion(local.readers, local.admins)") {
				t.Errorf("%s: %s: only usage_consumer (the readers and the admins, as datastore_viewer grants it) and history_usage may grant it", path, blk.name)
			}
		}
	})
	if len(seen) != 2 {
		t.Errorf("want exactly usage_consumer and history_usage, got %v", seen)
	}
}

// The rollover Scheduler job is created paused and Terraform never touches
// that again, so an apply neither pauses nor resumes it behind a person's back
// (the first rollover prunes RTDB days). ignore_changes is not visible in a
// plan test, so the source is pinned.
func TestRolloverJobPausedAndIgnored(t *testing.T) {
	found := false
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_cloud_scheduler_job") {
			if blk.name != "google_cloud_scheduler_job.history_rollover" {
				continue
			}
			found = true
			if !regexp.MustCompile(`paused\s*=\s*true`).MatchString(blk.body) {
				t.Errorf("%s: the rollover job is not created paused", path)
			}
			if !regexp.MustCompile(`ignore_changes\s*=\s*\[\s*paused\s*\]`).MatchString(blk.body) {
				t.Errorf("%s: the rollover job does not ignore changes to paused", path)
			}
		}
	})
	if !found {
		t.Fatal("no rollover scheduler job found")
	}
}

// A secret container is created before Terraform sees it — by `fugaro secrets
// set`, or by the enrolment's secrets stage, which runs before the root that
// imports the container — and since LP5b the CLI replicates it in the
// installation's region rather than automatically. Replication is a
// creation-time field, so a container that exists beside a config naming
// another value is a plan to replace it: prevent_destroy refuses that plan,
// which fails the whole update and the import before it, and a replacement
// that got past it would delete every version first. Every secret resource
// therefore ignores the field. ignore_changes is not visible in a plan test,
// so the source is pinned, as TestRolloverJobPausedAndIgnored pins the same
// thing for a job's paused.
func TestAnAdoptedSecretKeepsItsOwnReplication(t *testing.T) {
	want := []string{
		"gcp/modules/installation/credentials.tf google_secret_manager_secret.credentials_bundle",
		"gcp/modules/installation/licence.tf google_secret_manager_secret.licence_renewal",
		"gcp/modules/installation/orchestrator.tf google_secret_manager_secret.pairing_key",
		"gcp/modules/installation/secrets.tf google_secret_manager_secret.project",
		"gcp/modules/installation/secrets.tf google_secret_manager_secret.voice_provider_keys",
		"gcp/modules/repo/secrets.tf google_secret_manager_secret.this",
	}
	var seen []string
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_secret_manager_secret") {
			seen = append(seen, path+" "+blk.name)
			if !regexp.MustCompile(`ignore_changes\s*=\s*\[\s*replication\s*\]`).MatchString(blk.body) {
				t.Errorf("%s: %s does not ignore changes to replication, so a container the CLI created in the installation's region would plan a replacement", path, blk.name)
			}
			if !hasAttr(blk.body, "prevent_destroy", "true") {
				t.Errorf("%s: %s no longer prevents destroy", path, blk.name)
			}
		}
	})
	slices.Sort(seen)
	if !slices.Equal(seen, want) {
		t.Errorf("the secret resources are %v, want %v", seen, want)
	}
}

// REGRESSION (live, Check 23 step 8, 2026-10-05): a Scheduler call that carries
// overrides in its body needs run.jobs.runWithOverrides, which roles/run.invoker
// lacks (Cloud Run answered 403). The rollover job's body does carry overrides,
// so the scheduler account holds fugaroJobRunner on the history job, never
// roles/run.invoker. The binding stays job-scoped (a job IAM member).
func TestHistorySchedulerHoldsJobRunnerOnTheJob(t *testing.T) {
	found := false
	walk(t, func(path string, b []byte) {
		for _, blk := range allResourceBlocks(t, path, b) {
			if blk.typ != "google_cloud_run_v2_job_iam_member" || !strings.HasPrefix(blk.name, "google_cloud_run_v2_job_iam_member.history_") {
				continue
			}
			found = true
			if r := firstAttr(blk.body, "role"); r != "google_project_iam_custom_role.job_runner.name" {
				t.Errorf("%s: %s role is %s, want the job_runner custom role", path, blk.name, r)
			}
			if m := firstAttr(blk.body, "member"); m != "google_service_account.scheduler.member" {
				t.Errorf("%s: %s member is %s, want the scheduler account", path, blk.name, m)
			}
			if strings.Contains(blk.body, "run.invoker") {
				t.Errorf("%s: %s grants run.invoker, which cannot start a run with overrides", path, blk.name)
			}
		}
	})
	if !found {
		t.Fatal("no history job IAM member found")
	}
}

// TestTheCoordinatorJobTakesItsCredentialFromASecretAndNothingElse is P5's
// third red step ("the plan's generated diff carries no credential material in
// the job's environment"). The aggregation job's environment is the one place
// its credential could reach a plan, a `terraform show` and a log line, and
// the App key is the one credential it holds: its GitHub read is P2's
// read-only installation token, minted from this key, and its database write
// is its own account (D194). So the key is a secret_key_ref to the
// project-wide container and never a value, every other entry is the plain
// environment ee/coordinator/cli/coordinator.go's sweep requires, and the job runs
// as the account the Firebase root grants the FP's database admin to — the
// account and no default Compute account.
//
// Three of those entries are conditional, and the two facts behind them are
// what the conditions below pin. The App's ID and the App's key arrive
// together and only where the sweep reads a GitHub repository (F24): where it
// reconciles Bitbucket only, it reads through the credentials service's read
// mint and needs neither — an installation with no GitHub repository has no
// App to name, and internal/cli/init_firebase.go deploys its job all the same.
// The service's URL arrives with the service, and it is the coordinator's own
// variable, never the run path's (F23): a run's environment must not be able
// to move the root a sweep's token is minted at.
//
// Mutation (run, restore): replace the value_source with a literal value — a
// plan, a `terraform show` and the job's own describe would then carry the
// App's private key, and this fails on the entry that has no value_source.
func TestTheCoordinatorJobTakesItsCredentialFromASecretAndNothingElse(t *testing.T) {
	const path = "gcp/modules/installation/coordinator.tf"
	b, err := fs.ReadFile(FS, path)
	if err != nil {
		t.Fatalf("%s: %v (P5's aggregation job is declared there)", path, err)
	}
	jobs := resourceBlocks(t, path, b, "google_cloud_run_v2_job")
	if len(jobs) != 1 || jobs[0].name != "google_cloud_run_v2_job.coordinator" {
		t.Fatalf("%s declares %d google_cloud_run_v2_job blocks (%v), want the coordinator's one", path, len(jobs), blockNames(jobs))
	}
	job := jobs[0]
	if !hasAttr(job.body, "service_account", "google_service_account.coordinator[0].email") {
		t.Errorf("%s: the aggregation job does not run as the coordinator account. Unset it runs as the default Compute Engine account, which is not the account the Firebase root grants the database admin to, and the sweep would then write nothing at all.", job.name)
	}
	for _, want := range [][2]string{
		{"command", `["/usr/local/bin/fugaro"]`},
		{"args", `["coordinator", "sweep"]`},
		// One tick is bounded and a failure is the next tick's job: nothing
		// retries a sweep into a second pass of its own (the plan's security
		// review asks for exactly this).
		{"max_retries", "0"},
		{"timeout", `"600s"`},
		{"deletion_protection", "true"},
	} {
		if !hasAttr(job.body, want[0], want[1]) {
			t.Errorf("%s: %s does not set %s = %s", path, job.name, want[0], want[1])
		}
	}

	// Every env entry of the container, in both spellings: the plain entries
	// every installation's job carries, and the dynamic ones, which is how an
	// entry that only some installations need arrives (F24, F23).
	static := nestedBlocks(job.body, "env")
	dynamic := dynamicBlocks(job.body, "env")
	if len(static) == 0 || len(dynamic) == 0 {
		t.Fatalf("%s: %s declares %d plain and %d conditional env blocks, want both", path, job.name, len(static), len(dynamic))
	}
	names := map[string]bool{}
	plain := map[string]string{}
	for _, env := range static {
		name := strings.Trim(firstAttr(env, "name"), `"`)
		names[name] = true
		// A mount in an entry every installation gets would give a job that
		// reads no GitHub an App key it has no container for (F24).
		if strings.Contains(env, "value_source") {
			t.Errorf("%s: %s mounts %s through a secret in an entry every installation gets: the App key arrives only where the sweep reads GitHub (F24)", path, job.name, name)
			continue
		}
		if name == "FUGARO_GITHUB_APP_PRIVATE_KEY" {
			t.Errorf("%s: %s carries the App's private key as a plain environment value:\n%s", path, job.name, env)
		}
		plain[name] = firstAttr(env, "value")
	}
	mounted := map[string]string{}
	conditional := map[string]string{}
	for _, env := range dynamic {
		name := strings.Trim(firstAttr(env, "name"), `"`)
		names[name] = true
		forEach := firstAttr(env, "for_each")
		if forEach == "" {
			t.Errorf("%s: %s declares the conditional entry %s with no for_each, which is the only thing that makes it conditional", path, job.name, name)
		}
		conditional[name] = forEach
		if strings.Contains(env, "value_source") {
			mounted[name] = env
			continue
		}
		if name == "FUGARO_GITHUB_APP_PRIVATE_KEY" {
			t.Errorf("%s: %s carries the App's private key as a plain environment value:\n%s", path, job.name, env)
		}
	}
	if len(mounted) != 1 {
		t.Errorf("%s: %s mounts %d entries through a secret (%v), want the App key's one", path, job.name, len(mounted), slices.Sorted(maps.Keys(mounted)))
	}
	for name, env := range mounted {
		if name != "FUGARO_GITHUB_APP_PRIVATE_KEY" {
			t.Errorf("%s: %s mounts %s through a secret: the App key is the one credential this job holds", path, job.name, name)
		}
		for _, want := range []string{
			`(?m)^\s*secret_key_ref\s*\{`,
			// The project-wide container of the logical name the local
			// config records (config.GitHubAppKeySecret) — the value the
			// dynamic block iterates over, never a path.
			`(?m)^\s*secret\s*=\s*var\.project_secrets\[env\.value\]\s*$`,
			`(?m)^\s*version\s*=\s*"latest"\s*$`,
		} {
			if !regexp.MustCompile(want).MatchString(env) {
				t.Errorf("%s: %s mounts the App key without %s:\n%s", path, job.name, want, env)
			}
		}
	}
	for _, want := range []string{
		"FUGARO_PROJECT", "FUGARO_FIREBASE_PROJECT", "FUGARO_RTDB_URL",
		"FUGARO_RUNS_BUCKET", "FUGARO_COORDINATOR_REPOS",
	} {
		if _, ok := plain[want]; !ok {
			t.Errorf("%s: %s does not set %s, which the sweep refuses to run without (ee/coordinator/cli/coordinator.go's runCoordinatorSweep)", path, job.name, want)
		}
	}
	if len(plain) != 5 {
		t.Errorf("%s: %s sets %d plain environment values every installation gets (%v), want the five the command reads whatever it reconciles", path, job.name, len(plain), slices.Sorted(maps.Keys(plain)))
	}
	// F24: the App's ID and the App's key arrive together, and only where the
	// sweep reads a GitHub repository. A job whose Bitbucket reads go through
	// the credentials service and whose repositories are all Bitbucket has
	// nothing to sign with, so an entry that arrived anyway would mount a
	// container the installation may not have.
	for name, want := range map[string]string{
		"FUGARO_GITHUB_APP_ID":          `local.coordinator_github ? [var.coordinator.github_app_id] : []`,
		"FUGARO_GITHUB_APP_PRIVATE_KEY": `local.coordinator_github ? [var.coordinator.app_key_secret] : []`,
	} {
		if conditional[name] != want {
			t.Errorf("%s: %s's %s arrives on `for_each = %s`, want `%s`: the App is the sweep's GitHub read's, and an installation with no GitHub repository has no App to name (F24)", path, job.name, name, conditional[name], want)
		}
	}
	// And the condition behind them is asked of the repositories, not of the
	// config: "does the sweep read GitHub" is exactly "is there a github entry
	// in the list the job reconciles".
	code := stripComments(string(b))
	if !strings.Contains(code, "coordinator_github = local.deploy_coordinator && anytrue([") ||
		!strings.Contains(code, `for r in var.coordinator.repos : r.provider == "github"`) {
		t.Errorf("%s: whether the App credential arrives is not asked of the repositories the sweep reconciles (F24)", path)
	}
	// F23: the read mint is the coordinator's own variable, and the run path's
	// is never on this job, conditional or not.
	if names["FUGARO_CREDENTIALS_SERVICE_URL"] {
		t.Errorf("%s: %s sets FUGARO_CREDENTIALS_SERVICE_URL, which is the RUN path's variable: a run's environment must not be able to move the root a sweep's token is minted at (F23)", path, job.name)
	}
	if !strings.Contains(conditional["FUGARO_COORDINATOR_CREDENTIALS_SERVICE_URL"], "local.credentials_service_on") {
		t.Errorf("%s: %s does not point its Bitbucket reads at the credentials service (BB5, F23): the entry arrives on `for_each = %s`", path, job.name, conditional["FUGARO_COORDINATOR_CREDENTIALS_SERVICE_URL"])
	}
	// And no value is key material, whatever its entry is called: a PEM in a
	// plan is the leak this test exists for.
	for name, value := range plain {
		if strings.Contains(value, "PRIVATE KEY") || strings.Contains(value, "BEGIN ") {
			t.Errorf("%s: %s's value looks like key material: %s", path, name, value)
		}
	}
}

// nestedBlocks returns the bodies of the blocks of type typ at any depth of
// body: resourceBlocks reads resource headers only, and a job's env blocks sit
// inside its container.
func nestedBlocks(body, typ string) []string {
	return blocksMatching(body, regexp.MustCompile(`(?m)^\s*`+typ+`\s*\{`))
}

// dynamicBlocks returns the bodies of body's `dynamic "<typ>" {` blocks, which
// nestedBlocks does not see: a dynamic block is the only way an HCL block
// arrives conditionally, so an entry only some installations get — the
// coordinator's App credential (F24) — is written as one and read here.
func dynamicBlocks(body, typ string) []string {
	return blocksMatching(body, regexp.MustCompile(`(?m)^\s*dynamic\s+"`+regexp.QuoteMeta(typ)+`"\s*\{`))
}

func blocksMatching(body string, re *regexp.Regexp) []string {
	var out []string
	for _, m := range re.FindAllStringIndex(body, -1) {
		open := strings.LastIndex(body[m[0]:m[1]], "{") + m[0]
		end := matchBrace(body, open)
		if end < 0 {
			return out
		}
		out = append(out, body[open+1:end])
	}
	return out
}

// The same-project layout (design D3, revised 2026-10-04): the installation
// and the Firebase budget backend can live in one GCP project, so the budget
// backend's separation from the jobs rests on the IAM in this tree (and on
// what people grant by hand, which no test here can see). The tests below pin
// what THIS repository's Terraform grants, as text, because a plan assertion
// sees only the inputs it is given and could never notice a new grant written
// by reference. They are deliberately strict: every IAM resource of every
// type must use a role and a member expression from an explicit allowlist, so
// a grant routed through a local, a variable or format() fails here and has to
// be reviewed and added knowingly.

var (
	quotedRoleRE = regexp.MustCompile(`"(roles/[A-Za-z0-9_.]+)"`)
	roleRefRE    = regexp.MustCompile(`var\.installation\.role_ids\.[a-z_]+|google_project_iam_custom_role\.[a-z_]+(?:\[0\])?\.name`)
	jobAccountRE = regexp.MustCompile(`google_service_account\.(job|build|scheduler)\b`)

	// Every IAM resource type: google_<scope>_iam_member|binding|policy|audit_config.
	anyIAMRE           = regexp.MustCompile(`^google_[a-z0-9_]+_iam_(member|binding|policy|audit_config)$`)
	authoritativeIAMRE = regexp.MustCompile(`^google_[a-z0-9_]+_iam_(binding|policy|audit_config)$`)
	attrRE             = func(name string) *regexp.Regexp {
		return regexp.MustCompile(`(?m)^\s*` + name + `\s*=\s*(.+?)\s*$`)
	}

	// The role expressions an IAM member may use. A literal "roles/..." is
	// checked against backendRoleRE; each.value (and each.value.role) takes
	// its roles from literals and references elsewhere in the file, which are
	// scanned the same way.
	// The compute module's two roles and its build-submitter reference are on
	// the allowlist knowingly: each is created by that module with a pinned
	// permission list (TestComputeReaperRoleIsExactlyFive and
	// TestComputePreloadBuilderRoleAreExactlyTheBuild), and the
	// build-submitter id is the installation's own role.
	allowedRoleExprs = regexp.MustCompile(`^(each\.value(\.role)?|var\.job_runner_role|var\.installation\.role_ids\.(tag_mover|build_submitter)|var\.build_submitter_role|google_project_iam_custom_role\.(launcher|build_submitter|token_minter|job_runner|reaper|preload_builder)\.name|google_project_iam_custom_role\.history\[0\]\.name)$`)
	// The member expressions an IAM member may use. google_service_account
	// .credentials[0] is the credentials service's own account (C1.18): the
	// one member its bundle's secretAccessor grant names.
	// google_service_account.coordinator[0] is the coordinator's writer (P5):
	// the aggregation job's account, whose own grants are objectViewer on the
	// runs bucket and secretAccessor on the App key's one container, both on
	// the account and nothing wider. var.coordinator_account is the same
	// account as the Firebase root reads it (P3): the installation root
	// outputs it and that root grants it the FP's database admin, as it grants
	// var.history_account's.
	// google_service_account.catalog_check[0] is the project's catalog check
	// job (D1148): the account its own five installation grants name, and
	// var.installation.catalog_check_service_account is the same account as a
	// repository root reads it — the member of the actAs that root makes on its
	// own build account, which is why it is a variable there and not a
	// reference: the repository root never sees the installation module.
	// google_service_account.mcp_server[0] is the coordinator's front door
	// (M4): the account D920's public endpoint runs as, whose own grant list is
	// one row long — the runs bucket's read (D932, modules/installation/
	// coordinator.tf).
	// google_service_account.workspace is the workspace root's own service
	// (W3 of the workspaces plan): the workspace's own bundle's identity, the
	// one member its one database grant names, and — unlike every account
	// above — an account no module creates. The expression is admitted for
	// what it IS rather than for a path: the attribute only resolves in a root
	// that declares that account, and the grant itself is refused unless it is
	// that root's (internal/infra/tf's WorkspaceNotCovered, which reads the
	// member out of the plan, and the runAccountGrants row in
	// internal/infra/managed, which pins the whole grant).
	// google_service_account.workspace_iam — the SA fallback's IAM account, the
	// second account the same root creates (WU3 of the workspace-projects-users
	// plan, D2803) — is deliberately ABSENT from the expression list below, and
	// the absence is a decision rather than an omission: Terraform grants that
	// account nothing anywhere in the tree. Its reach on a member is the member
	// owner's `roles/owner` grant and its token creators are the workspace
	// admins, both written live by the CLI (D2818, WU20), so a member
	// expression naming it would be a plan granting an identity that already
	// holds `roles/owner` on every linked member some further reach — and the
	// add has to be a reviewed one.
	// TestTheWorkspaceIAMAccountIsGrantedNowhere pins both halves: the
	// expression is refused here, and no .tf file outside the root names the
	// account at all.
	// CI's `terraform` job does not reach this root yet — its loop names
	// `installation firebase repo compute`, and the `workspace` root is staged
	// as docs/pending-workflows/ci.yml for the owner to copy in
	// (docs/pending-workflows/README.md, `## ci.yml`) — so what holds the
	// expression here is the plan-shaped half of the suite and
	// internal/infra/tf/workspace_test.go, which reads main.tf's own grant,
	// rather than a `terraform validate` of this root.
	// google_service_account.intake[0] is the secrets intake's own account
	// (D1931, DS2.2): the account intake.tf creates and the service runs as,
	// whose own grant list is three rows — the class's conditioned write role,
	// the shared lister and objectViewer on the derived admin list's one object
	// — and which holds no secretAccessor, no accessor of any kind and no
	// secrets.get, so it cannot read a value back (R3).
	// google_service_account.fugaro_verifier[0] is the installation's verifier
	// (CSR14, D1068): the one account the credentials service's verify route
	// admits, and the only grant that names it is roles/run.invoker on that
	// service (iam.tf). Its own reach is that row and the operators'
	// token-creator grant on the account, which is what makes it a member
	// expression worth admitting by name here rather than by shape.
	// google_service_account.build_identity[0] is the project's build identity
	// (B5, D2301): the one account a shared repository's catalog build runs as,
	// created beside the credentials service. Its reach is the credentials
	// service's invoker bit, the writer and tag mover on the ONE shared
	// registry, the reader on the two registries a build's own steps pull
	// from, the definitions read, one record write and one provider-credential
	// accessor per repository of the catalog check's input, and the one
	// project-level role a build's own step logs need (roles/logging.logWriter,
	// B6) — no role on any repository's own registry, and nothing wider. The
	// module also renders its email into the service's build class rather than
	// spelling an address in Go.
	// var.workspace_service_account is the member's own workspace_pin's
	// account, and the Firebase root's one grant to it is the read-only
	// database role (modules/firebase/workspace_access.tf, W7). It is the ONE
	// member expression here that is a principal outside this installation:
	// the pin names a workspace, which is another project's Fugaro
	// installation, so it is admitted by name and readable in the plan rather
	// than by shape. The binding itself is not covered — the managed cover
	// admits no project-level IAM — so it is the member's own typed
	// confirmation that admits it.
	// google_service_account.voice[0] is the voice hop's own account
	// (P5.3.3, modules/installation/voice.tf): the account the service the
	// installation's phones call runs as, created on the same one switch
	// (var.voice_service) as that service. Its own reach in this tree is TWO
	// rows and no more — the get-only state-reader role on the Firebase
	// project's database, bound in state_read.tf beside the front door's own
	// binding of the same role, and (P5.3.5) the secretAccessor on the
	// installation's provider-key container alone, bound in secrets.tf — and it
	// is a member here for the same reason the credentials service's account
	// is: the account is created by a module and named by a grant. It is the
	// one account of this tree behind an endpoint anyone on the internet may
	// call (voice.tf's allUsers binding), so the second of those two rows is
	// narrowed in internal/infra/tf (voiceProviderKeyGrant, which reads the
	// plan's secret_id) and the two spellings of the container's ID are held
	// together by TestVoiceProviderKeysContainerIsTheGoSpelling below.
	// google_service_account.mobile[0] is the public mobile service's own
	// account (mobile plan task P5, modules/installation/mobile_service.tf): the
	// account the second public endpoint runs as, created on the same one switch
	// (var.credentials_service) as that service, and named by two grants of the
	// installation module — the unchanged database role in credentials.tf and
	// the signJwt on the Firebase project's device-only signer in
	// mobile_service.tf. It is a member here for the voice account's reason: the
	// account is created by a module and named by a grant. It is the ONE account
	// of this tree that both sits behind an endpoint anyone may call and may
	// mint an identity for any uid, so the second of those two grants is
	// narrowed in internal/infra/tf (mobileMinterGrant, which reads the plan's
	// service_account_id) and TestDeviceSignerIsOneSpelling below holds the
	// module's two spellings of the signer to tf.DeviceSignerAccountID.
	//
	// "allUsers" is deliberately NOT on this list, and the absence is the
	// point: a member expression admitted here is admitted for every IAM
	// resource of every module and root — a `member = "allUsers"` on the runs
	// bucket's reader, on the credentials service or on a project binding would
	// have passed this whole suite while it was written that way. The resources
	// that may carry it are named one by one in publicMembers, and memberAllowed
	// is what every IAM block is held to
	// (TestAllUsersIsRefusedOnEveryOtherResource is its own mutation proof).
	// The narrowing is not what makes the plan covered either:
	// internal/infra/tf's grant rules do NOT accept an allUsers member, so the
	// update whose plan carries one of these grants asks its own typed
	// confirmation.
	// The resident orchestrator's own account (mobile plan task P5.1b) is the
	// one member this tree writes out in full rather than reading off the
	// account resource it names: google_service_account.orchestrator[0].member
	// is computed, so reading it reaches the plan as an UNKNOWN member, and
	// internal/infra/tf's cover reads a principal's KIND off the plan's member
	// string — unknown beside the account the same module creates, it reads as
	// an ordinary account, which is the one thing the design's eleventh
	// never-rule keeps this account out of. Both halves are checked where they
	// enter: the module's variable holds account_id to a service account id,
	// and the project is var.project. The same expression is the row the
	// installation root's own job-runner grant carries.
	//
	// var.credentials_service.account is D2074's member: the credentials
	// service's OWN account, which a workflow module grants
	// roles/secretmanager.secretAccessor on each container its job mounts. It
	// reaches the module as a string in the repository root's installation
	// object, so it is read as the email it is rather than as a reference to a
	// resource: the account belongs to the installation, and the repository
	// root is a different apply of a different directory.
	//
	// var.mobile_account is the same shape one plan earlier (mobile plan task
	// P5): the public mobile service's runtime account is created by the
	// INSTALLATION root and reaches the Firebase root as this string, because
	// the one grant on it — iam.serviceAccounts.signJwt on the device-only
	// signer — is written where that signer is
	// (modules/firebase/iam.tf's mobile_token_minter, and its comment states
	// why the grant cannot live in the root that creates the account).
	//
	// var.issuer_account is the third of those shapes (launcher-does-not-mint
	// plan task LM11; D3121): the credentials service's own account, created
	// by the installation root and read here as the member of the one row that
	// mints a run's identity. It is admitted beside the two above because it
	// is the same kind of fact — an installation's account reaching a root
	// through the tfvars — and because the row it lands in is the one the
	// whole design turns on: the Firebase root's variable validates the shape,
	// and TestIssuerMinterIsOneSpelling holds the row to the signer it is on.
	// The cover rule that will refuse a plan whose issuer's row is not on this
	// installation's roster of signers is LM13's (issuerMinterGrant), beside
	// mobileMinterGrant; it does not exist yet, and nothing here depends on it.
	//
	// "serviceAccount:${each.value}" is the workspace root's invoker binding
	// (WS6, D2980): the member table's job accounts arrive as bare addresses —
	// internal/localcfg's WorkspaceMember.JobServiceAccounts holds an "IAM
	// service account address" and `fugaro workspace project add` writes that
	// shape into the workspace's own config, which is what this root's tfvars
	// carries — so the resource writes the prefix the table does not. It is
	// admitted by shape for the reason each.value is: what bounds the member is
	// the root rather than the expression, the variable's own validation holds
	// every entry to a service account address, and internal/infra/tf's
	// WorkspaceNotCovered refuses an invoke grant whose member is not one of
	// the table's accounts.
	//
	// "user:${each.value}" is that same root's PERSON invoke binding (WC2,
	// D2971, R6): the workspace's roster arrives as the addresses the roster
	// names — `fugaro update` renders each `human` of the workspace's own
	// workspaceRosters/<name> node into this root's people list
	// (internal/cli's workspace_create.go) — so the resource writes the `user:`
	// prefix the roster does not. It is admitted by shape for the same reason:
	// what bounds the member is the root rather than the expression, the
	// variable's own validation holds every entry to an address, and
	// internal/infra/tf's WorkspaceNotCovered refuses an invoke grant whose
	// member is not one of the roster's own people.
	//
	// local.credentials_account is the compute module's (BR5, D3102 as amended):
	// the credentials service's account by value, because that root never sees
	// the installation module that creates it, and the member of the link's two
	// reads and of no other grant of that module — which
	// internal/infra's TestTheComputeModulesCredentialsAccount pins, value and
	// count together, since a name-based entry is only as narrow as the local
	// it names.
	allowedMemberExprs = regexp.MustCompile(`^(each\.(value|key)(\.member)?|each\.value\.member|google_service_account\.(job|build|scheduler|reaper|preload|fugaro_deployer)\.member|google_service_account\.(history|credentials|coordinator|mcp_server|fugaro_verifier|intake|build_identity|mobile)\[0\]\.member|google_service_account\.(catalog_check|reports|licence|voice)\[0\]\.member|google_service_account\.workspace\.member|local\.cloud_(build|scheduler)_agent|local\.credentials_account|"serviceAccount:\$\{each\.value\}"|"user:\$\{each\.value\}"|"serviceAccount:\$\{var\.(history_account|coordinator_account|mobile_account|workspace_service_account|installation\.scheduler_service_account|installation\.catalog_check_service_account|credentials_service\.account|issuer_account)\}"|"serviceAccount:\$\{var\.orchestrator\.account_id\}@\$\{var\.project\}\.iam\.gserviceaccount\.com"|"serviceAccount:` + identitywire.ProfileJobAccountID + `@\$\{var\.project\}\.iam\.gserviceaccount\.com")$`)

	// workspaceRolePath and workspaceRoleType name the ONE custom role in this
	// tree no module creates: the workspace root's own (W3 of the workspaces
	// plan), which is the workspace's own service's reach over the workspace's
	// own database. It is named here by file AND id — the same shape
	// publicMemberPath uses for allUsers — so neither copying the role under
	// another name nor naming it from another file passes. Its permissions are
	// pinned by TestWorkspaceDatabaseRoleIsTheTwoDataPermissions below and in
	// the plan by internal/infra/tf's WorkspaceNotCovered, which is what keeps
	// tf.FugaroRoles the installation's roles alone (RolePermissions, and
	// cover.go's grantRules, are about an installation's plan).
	workspaceRolePath = "gcp/roots/workspace/main.tf"
	workspaceRoleType = "google_project_iam_custom_role"

	// workspaceIAMResource is the resource label of the SA fallback's account
	// in the workspace root (WU3): the second account that root creates
	// (D2803), which Terraform grants nothing and writes no key for. It is
	// named here so the tests below read the root by one spelling.
	workspaceIAMResource = "workspace_iam"

	// A custom role of one of this run's projects, spelled as the literal path
	// "projects/${var.<project>}/roles/<id>" rather than read from the role
	// resource's own name attribute. Task 1.5 step 5: the creating apply plans
	// the deployer's eight roles, and a project grant whose role is computed
	// cannot be told from a conditioned one, whose IAM condition is the whole
	// fence around the account — so the project grants planned by that same
	// apply (the deployer's eight, the launchers', the build submitters' and
	// the history account's) name their role literally instead. All five
	// project variables are accepted because the Firebase project is where
	// three of the installation's own roles live: the credentials service's
	// database role (credentials.tf), the catalog check job's
	// (catalogcheck.tf, D1554) and the state readers' (state_read.tf), each for
	// the same reason — an unknown role is a grant the cover cannot read — and,
	// since mobile plan task P5.1b, the resident orchestrator's token-minter
	// row (orchestrator.tf), which binds the FP's signer account inside the
	// installation module for the same reason. The state readers' role names
	// its project through a LOCAL rather than through one of the five
	// variables, because it is created when ANY of the three readers is on (the
	// resident orchestrator, whose own binding is orchestrator.tf's, is the
	// third) and an installation that turned the voice hop on and asked for no
	// front door has no var.coordinator at all: the local is the same
	// plan-time-known string
	// (state_read.tf's own comment says which variable wins), so the plan still
	// carries a literal role path and the cover can still read it. All of them
	// are known at plan time, and the ID must be one the modules create
	// (tf.FugaroRoles), checked below.
	//
	// The ID itself has two admitted spellings: written out, or taken from a
	// root's own names object (var.names.<attr>), which is the compute root's
	// (BR5, D3102 as amended): its two link roles are ids the ROOT is fed — the
	// engine writes them (internal/infra's ComputeNames) and tf/cover.go pins
	// the same constants — so the module names the id through var.names exactly
	// as it takes the job prefix and its account ids, and namesRoleIDs resolves
	// the attribute to the constant the Go side writes. An attribute that map
	// does not hold is refused rather than admitted by shape.
	projectRoleLiteralRE = regexp.MustCompile(`^"projects/\$\{(?:var\.(?:project|credentials_service\.firebase_project|catalog_check\.firebase_project|coordinator\.firebase_project|orchestrator\.firebase_project)|local\.state_read_firebase_project)\}/roles/([A-Za-z0-9_.]+|\$\{var\.names\.([a-z_]+)\})"$`)

	// Roles that reach the budget backend (RTDB, Firestore, Identity
	// Platform, API keys, the token signer, IAM or project policy), or that
	// would let an account grant itself such a role, or run code as a
	// default account that holds one (Cloud Build, Cloud Run admin,
	// Functions). Only the Firebase module may grant the first group.
	backendRoleRE = regexp.MustCompile(`^roles/(firebase[A-Za-z.]*|datastore\.[A-Za-z]+|identitytoolkit\.[A-Za-z]+|serviceusage\.[A-Za-z]+|apikeys\.[A-Za-z]+|owner|editor|viewer|resourcemanager\.[A-Za-z]+|iam\.(admin|roleAdmin|securityAdmin|securityReviewer|serviceAccount[A-Za-z]*|workloadIdentity[A-Za-z]*|organizationRoleAdmin|denyAdmin)|run\.(admin|developer)|cloudfunctions\.[A-Za-z]+|aiplatform\.admin|cloudbuild\.[A-Za-z.]+|appengine\.[A-Za-z]+|compute\.[A-Za-z]*[aA]dmin|logging\.admin|secretmanager\.admin)$`)
)

// publicMemberPath and publicMemberBlock name the FRONT DOOR's entry of
// publicMembers below, and they keep their names because the mutation fixtures
// and their messages read them; the voice hop's pair is the two consts beside
// them.
const (
	publicMemberPath  = "gcp/modules/installation/coordinator.tf"
	publicMemberBlock = "google_cloud_run_v2_service_iam_member.coordinator_front_door_public"

	voiceMemberPath  = "gcp/modules/installation/voice.tf"
	voiceMemberBlock = "google_cloud_run_v2_service_iam_member.voice_public"

	mobileMemberPath  = "gcp/modules/installation/mobile_service.tf"
	mobileMemberBlock = "google_cloud_run_v2_service_iam_member.mobile_public"
)

// publicMember is one resource in this tree an allUsers member is reviewed on:
// the file, the block, and the reason — so that a second public endpoint is an
// entry somebody writes and a reviewer reads, rather than a bound somebody
// widens.
type publicMember struct {
	path  string
	block string
	why   string
}

// publicMembers is every one of them, and there are exactly three. Each is a
// public endpoint whose handler is the gate, and none is an ordinary grant:
//
//   - the front door's (D920, decided by the owner on 2026-11-04): the endpoint
//     is public, the handler is the gate, and a standard MCP client reaches it
//     with no Google identity.
//   - the voice hop's (P5.3.3, modules/installation/voice.tf). The caller is a
//     phone holding a Firebase Auth ID token, whose subject is a Firebase uid
//     (D165's `m~` family, D166's node) and not a Google identity, so there is
//     no member an invoker binding could name: `user:` and `serviceAccount:`
//     admit a Google identity rather than a device, and an installation-issued
//     credential compiled into the app is the third credential item on a device
//     the owner's ruling of 2026-10-19 refused (the design's §4.4). Here too the
//     endpoint is public and the handler is the gate — the first thing the
//     process does with a request is VerifyDevice (internal/voicesvc/auth.go),
//     which is why voice.tf's own header states the reach and its cost.
//   - the public mobile service's (mobile plan task P5; D2782 as amended by
//     F31, O8). The caller is the same phone and the same reason, one identity
//     system over: the device presents a Firebase ID token or an assertion its
//     own device key signed (K3), neither of which is a Google identity, and
//     the process verifies whichever it was given before any route acts
//     (internal/credsvc's mobile routes, I1). This service is a SECOND Cloud Run
//     service of the credentials service's own image in its mobile mode rather
//     than routes on that service, because that one requires IAM and holds
//     every model credential of the installation — which is F31's whole finding
//     and O8's confirmation.
//
// All three resources are literals in the module, because a public grant must be
// readable in the plan, and each is named here by path AND block: the member is
// admitted for exactly these pairs, so copying the resource under another name
// or writing the same member into another file is refused.
// TestAllUsersIsRefusedOnEveryOtherResource runs its fixtures against every
// entry, so that property holds for all of them and not for a set's size.
var publicMembers = []publicMember{
	{publicMemberPath, publicMemberBlock, "D920's public invoker binding"},
	{voiceMemberPath, voiceMemberBlock, "the voice hop's public invoker binding (P5.3.3)"},
	{mobileMemberPath, mobileMemberBlock, "the public mobile service's invoker binding (P5, D2782 as amended by F31)"},
}

// publicMemberReviews names the reviewed pairs as one sentence, for the refusal
// a reader meets when the member is written on anything else.
func publicMemberReviews() string {
	parts := make([]string, 0, len(publicMembers))
	for _, m := range publicMembers {
		parts = append(parts, m.path+"'s "+m.block)
	}
	return strings.Join(parts, ", or on ")
}

// reportsJobPrefix is the name prefix the installation module requires of the
// reports job (reports.tf, slice P): its alert filters on it, and the prefix
// the module's own validation pins the job's name to is what
// TestCheckJobPrefixMatchesGo holds that filter to. The job's Go name is
// internal/infra's (R7), which is why the literal lives here and not in
// internal/backend/gcp beside CheckJobName's.
const reportsJobPrefix = "fugarorpt-"

// licenceJobPrefix is the name prefix the installation module's own licence
// job carries (licence.tf, plan K4.2 of docs/licence-key-v2): the job's alert
// filters on it, and TestCheckJobPrefixMatchesGo reads the name back off the
// fixture `fugaro update` writes, so a filter watching a job no update creates
// fails there. The job's Go name is internal/infra's (LicenceJob), for the
// reports job's reason, which is why the literal lives here.
const licenceJobPrefix = "fugarolicence"

// memberAllowed is allowedMemberExprs plus the reviewed exceptions above, and
// it is the single decision every IAM block of this tree is held to.
func memberAllowed(path, name, member string) bool {
	if member == `"allUsers"` {
		for _, m := range publicMembers {
			if path == m.path && name == m.block {
				return true
			}
		}
		return false
	}
	return member != "" && allowedMemberExprs.MatchString(member)
}

// projectRoles are the roles (literal or by reference) a block grants.
func projectRoles(body string) []string {
	var out []string
	for _, m := range quotedRoleRE.FindAllStringSubmatch(body, -1) {
		out = append(out, m[1])
	}
	return append(out, roleRefRE.FindAllString(body, -1)...)
}

// TestIAMResourcesUseKnownExpressions fails on any IAM resource (any type, in
// any root or module) whose role or member is an expression nobody has
// reviewed: a local, a variable, format(), a conditional. The allowlist is
// the set this tree uses today. A literal role must also not be a backend
// role outside the Firebase module, nor a primitive role anywhere.
func TestIAMResourcesUseKnownExpressions(t *testing.T) {
	n := 0
	walk(t, func(path string, b []byte) {
		if !strings.HasSuffix(path, ".tf") {
			return
		}
		inFirebase := strings.HasPrefix(path, "gcp/modules/firebase/")
		for _, blk := range allResourceBlocks(t, path, b) {
			if !anyIAMRE.MatchString(blk.typ) {
				continue
			}
			n++
			role, member := firstAttr(blk.body, "role"), firstAttr(blk.body, "member")
			switch {
			case role == "":
				t.Errorf("%s: %s has no role attribute the scan can read", path, blk.name)
			case strings.HasPrefix(role, `"`):
				if m := projectRoleLiteralRE.FindStringSubmatch(role); m != nil {
					id := roleLiteralID(m)
					if id == "" {
						t.Errorf("%s: %s: role %s takes its id from var.names.%s, which this tree does not pin: a names object is a spelling of ids the engine writes, and a root of its own is a decision somebody writes into namesRoleIDs", path, blk.name, role, m[2])
						break
					}
					if !slices.Contains(tf.FugaroRoles, id) && !(path == workspaceRolePath && id == tf.WorkspaceDatabaseRoleID) {
						t.Errorf("%s: %s: role %s names the custom role %s, which the modules do not create (the one role outside them is the workspace root's own, %s in %s)", path, blk.name, role, id, tf.WorkspaceDatabaseRoleID, workspaceRolePath)
					}
					break
				}
				m := quotedRoleRE.FindStringSubmatch(role)
				if m == nil || `"`+m[1]+`"` != role {
					t.Errorf("%s: %s: role %s is not a plain literal \"roles/...\" (no interpolation, format() or concatenation)", path, blk.name, role)
				}
			case !allowedRoleExprs.MatchString(role):
				t.Errorf("%s: %s: role expression %s is not on the allowlist (route it through a reviewed reference)", path, blk.name, role)
			}
			switch {
			case member == `"allUsers"` && !memberAllowed(path, blk.name, member):
				t.Errorf("%s: %s: an allUsers member is reviewed on %s and nowhere else: each reviewed entry is one public endpoint whose handler is the gate, and a public member is admitted for those pairs alone", path, blk.name, publicMemberReviews())
			case !memberAllowed(path, blk.name, member):
				t.Errorf("%s: %s: member expression %q is not on the allowlist", path, blk.name, member)
			}
			for _, r := range quotedRoleRE.FindAllStringSubmatch(blk.body, -1) {
				checkLiteralRole(t, path, blk.name, r[1], blk.typ, inFirebase)
			}
		}
		// A role may arrive through each.value from a local: every literal role
		// in the file is held to the same rule.
		for _, r := range quotedRoleRE.FindAllStringSubmatch(stripComments(string(b)), -1) {
			checkLiteralRole(t, path, "(file)", r[1], "", inFirebase)
		}
	})
	if n < 30 {
		t.Errorf("found only %d IAM resources: the scan is not seeing the tree", n)
	}
}

func checkLiteralRole(t *testing.T, path, where, role, typ string, inFirebase bool) {
	t.Helper()
	if slices.Contains(tf.PrimitiveRoles(), role) {
		t.Errorf("%s: %s grants or names the primitive role %s", path, where, role)
		return
	}
	if !backendRoleRE.MatchString(role) || inFirebase {
		return
	}
	// serviceAccountUser (actAs, for the operators who deploy a job or a
	// build) on a service account is one allowed shape, and
	// serviceAccountTokenCreator is the other: D75's impersonation grant,
	// which lets the owner assume the deployer account and nothing else
	// (installation/deployer.tf, one grant on that account, for var.operators).
	// Neither may be granted on the project or on another type.
	if (role == "roles/iam.serviceAccountUser" || role == "roles/iam.serviceAccountTokenCreator") && (typ == "google_service_account_iam_member" || typ == "") {
		return
	}
	// roles/iam.serviceAccountOpenIdTokenCreator is the build identity's own
	// ID-token minting on itself (installation/build_identity.tf's
	// build_identity_openid_token, which Cloud Build requires before it serves
	// a build an identity token): one file, on a service account.
	if role == "roles/iam.serviceAccountOpenIdTokenCreator" && path == "gcp/modules/installation/build_identity.tf" && (typ == "google_service_account_iam_member" || typ == "") {
		return
	}
	t.Errorf("%s: %s names %s, a role that reaches the budget backend or IAM, outside the Firebase module", path, where, role)
}

func firstAttr(body, name string) string {
	m := attrRE(name).FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	return m[1]
}

// withPublicMember returns src with the member attribute of one block rewritten
// to allUsers: the edit a person makes by hand, applied to the file as it is
// rather than written out beside it, so a fixture below cannot go on passing
// after the block it names has been renamed or deleted.
func withPublicMember(t *testing.T, path, src, block string) string {
	t.Helper()
	typ, name, ok := strings.Cut(block, ".")
	if !ok {
		t.Fatalf("%s is not a type.name block reference", block)
	}
	header := `resource "` + typ + `" "` + name + `"`
	i := strings.Index(src, header)
	if i < 0 {
		t.Fatalf("%s declares no %s: this fixture is not reading the block it means to mutate", path, block)
	}
	rest := src[i:]
	if j := strings.Index(rest, "\nresource "); j >= 0 {
		rest = rest[:j]
	}
	line := attrRE("member").FindString(rest)
	if line == "" {
		t.Fatalf("%s: %s sets no member, so there is nothing to mutate", path, block)
	}
	return src[:i] + strings.Replace(rest, line, `member = "allUsers"`, 1) + src[i+len(rest):]
}

// TestAllUsersIsRefusedOnEveryOtherResource is finding 2's mutation proof, and
// it exists because the allowlist used to carry a bare "allUsers": that
// admitted the member for every IAM resource of every module and root, and a
// `member = "allUsers"` on the runs bucket's reader — a public read of every
// run's artefacts — passed this package's whole suite.
//
// Every fixture is the tree's OWN file with exactly that edit, read back
// through the same parser the scan uses, and each must be refused. The
// property is per ENTRY and not a set's size: each reviewed binding is admitted
// where it is and refused under another path, and each reviewed binding's
// member is refused under the OTHER entry's path and under another block name — a
// second entry must be as narrow as the first, or committing one would have
// loosened this rule for everybody.
func TestAllUsersIsRefusedOnEveryOtherResource(t *testing.T) {
	// Non-vacuity first, over every reviewed entry: each binding is admitted
	// exactly where it is, or the fixtures below would pass on a rule that
	// refuses allUsers everywhere.
	for _, reviewed := range publicMembers {
		file, err := fs.ReadFile(FS, reviewed.path)
		if err != nil {
			t.Fatal(err)
		}
		var sawPublic bool
		for _, blk := range allResourceBlocks(t, reviewed.path, file) {
			if blk.name != reviewed.block {
				continue
			}
			sawPublic = true
			if member := firstAttr(blk.body, "member"); member != `"allUsers"` {
				t.Fatalf("%s: %s sets member = %s, want the literal allUsers %s is for", reviewed.path, reviewed.block, member, reviewed.why)
			}
		}
		if !sawPublic {
			t.Fatalf("%s declares no %s: this test read the wrong file", reviewed.path, reviewed.block)
		}
		if !memberAllowed(reviewed.path, reviewed.block, `"allUsers"`) {
			t.Fatalf("%s's %s is refused, so the exception this rule carries no longer admits the grant it was reviewed for", reviewed.path, reviewed.block)
		}
	}
	if len(publicMembers) != 3 {
		t.Fatalf("this tree has %d reviewed allUsers entries, and this test's fixtures cover three (the front door's, the voice hop's and the public mobile service's): a further one is a public endpoint nobody has mutation-proved", len(publicMembers))
	}

	for name, m := range map[string]struct {
		file   string // the file read and mutated
		path   string // the path the scan is told it is — not the file's, for two fixtures
		block  string
		rename string // "old=new", when the edit is the resource copied under another name
	}{
		// The review's own mutation: the runs bucket's reader, a public read of
		// every run's artefacts.
		"the coordinator's runs-bucket reader": {file: "gcp/modules/installation/coordinator.tf", path: "gcp/modules/installation/coordinator.tf", block: "google_storage_bucket_iam_member.coordinator_runs_reader"},
		// The front door's own account's one grant, made public one line away
		// from the account whose reach this rule exists to bound.
		"the front door account's runs-bucket read": {file: "gcp/modules/installation/coordinator.tf", path: "gcp/modules/installation/coordinator.tf", block: "google_storage_bucket_iam_member.mcp_server_runs_reader"},
		// The account's other grant, and the worse one to make public: the
		// store D935 moves the token records, the client registrations and the
		// audit into, where an allUsers read is every record of the front door
		// rather than one run's artefacts.
		"the front door account's store": {file: "gcp/modules/installation/mcpauth_store.tf", path: "gcp/modules/installation/mcpauth_store.tf", block: "google_storage_bucket_iam_member.mcpauth_store"},
		// Another module: a run account's write grant on the runs bucket.
		"a run account's runs-bucket grant": {file: "gcp/modules/workflow/sa.tf", path: "gcp/modules/workflow/sa.tf", block: "google_storage_bucket_iam_member.job"},
		// The credentials bundle, which is every model credential the
		// installation holds.
		"the credentials bundle's reader": {file: "gcp/modules/installation/credentials.tf", path: "gcp/modules/installation/credentials.tf", block: "google_secret_manager_secret_iam_member.credentials_bundle"},
		// And the resource NAME is not the rule: the same binding, read as a
		// path another file's, is refused.
		"the public binding under another path": {file: publicMemberPath, path: "gcp/modules/installation/iam.tf", block: publicMemberBlock},
		// ... and each of the two halves of that property is run against the
		// SECOND entry as well, or committing it would have been the act that
		// loosened this rule for the first: the hop's binding under the front
		// door's path...
		"the hop's binding under the front door's path": {file: voiceMemberPath, path: publicMemberPath, block: voiceMemberBlock},
		// ... and the hop's own file with the resource copied under another
		// name, which is the edit this rule exists to refuse.
		"the hop's binding under another name": {file: voiceMemberPath, path: voiceMemberPath, block: "google_cloud_run_v2_service_iam_member.voice", rename: "voice_public=voice"},
		// Both halves a third time, for the mobile service's binding (P5):
		// committed without these, the entry would be the one of the three this
		// rule had not been proved against.
		"the mobile binding under the front door's path": {file: mobileMemberPath, path: publicMemberPath, block: mobileMemberBlock},
		"the mobile binding under another name":          {file: mobileMemberPath, path: mobileMemberPath, block: "google_cloud_run_v2_service_iam_member.mobile", rename: "mobile_public=mobile"},
	} {
		t.Run(name, func(t *testing.T) {
			src, err := fs.ReadFile(FS, m.file)
			if err != nil {
				t.Fatal(err)
			}
			body := string(src)
			if m.rename != "" {
				old, new, ok := strings.Cut(m.rename, "=")
				if !ok {
					t.Fatalf("%q is not an old=new rename", m.rename)
				}
				if !strings.Contains(body, old) {
					t.Fatalf("%s does not name %s, so this fixture's rename would be a no-op and it would assert nothing", m.file, old)
				}
				body = strings.ReplaceAll(body, old, new)
			}
			mutated := withPublicMember(t, m.path, body, m.block)
			var hit bool
			for _, blk := range allResourceBlocks(t, m.path, []byte(mutated)) {
				if blk.name != m.block {
					continue
				}
				hit = true
				member := firstAttr(blk.body, "member")
				if member != `"allUsers"` {
					t.Fatalf("the mutation did not take: %s.%s reads member = %s", m.path, m.block, member)
				}
				if memberAllowed(m.path, blk.name, member) {
					t.Errorf("%s: %s admits member = \"allUsers\": a public member is reviewed on %s and nowhere else, and this grant reaches what those bindings never do", m.path, m.block, publicMemberReviews())
				}
			}
			if !hit {
				t.Fatalf("the mutated file no longer declares %s, so this fixture asserts nothing", m.block)
			}
		})
	}
}

// TestServiceAccountTokenCreatorIsTheDeployersImpersonationGrant pins the
// claim D75 makes in prose — serviceAccountTokenCreator is "one grant on that
// account, for var.operators" — as a property of the whole tree, because the
// role scanner does not hold it. checkLiteralRole exempts
// roles/iam.serviceAccountTokenCreator beside roles/iam.serviceAccountUser so
// the deployer's impersonation grant is allowed at all, and an exemption
// cannot tell an operator impersonating the deployer from the same role on a
// job account, which is a credential that runs as that account. A literal
// token-creator grant is therefore allowed in exactly two places, and they are
// the two impersonations this installation deliberately has (CSR14): the
// deployer's own block — the deployer account, written as a literal path, for
// var.operators — and the verifier account's, iam.tf, the same shape on the
// installation's own verifier account, which is the one caller the credentials
// service's verify route admits. Each is written the way the other is: a
// literal account path of this project, for var.operators, member = each.value.
//
// Its members are people on the review screen (internal/infra/tf's grantRules)
// and the plan itself is screened again by Cover.deployerTokenCreator, so what
// this test is the file-level half of is: no third block anywhere grants the
// role, none of the two reads its account from a resource, and each is the one
// its site describes.
func TestServiceAccountTokenCreatorIsTheDeployersImpersonationGrant(t *testing.T) {
	const role = "roles/iam.serviceAccountTokenCreator"
	// The two sites, in walk order. The verifier's grant is gated on the
	// credentials service: with the service off the account is not created,
	// and a grant on an account that does not exist would be a plan of its
	// own.
	sites := []struct {
		file    string
		block   string
		account string
		forEach string
	}{
		{
			file:    "gcp/modules/installation/deployer.tf",
			block:   "google_service_account_iam_member.fugaro_deployer_token_creator",
			account: `"projects/${var.project}/serviceAccounts/fugaro-deployer@${var.project}.iam.gserviceaccount.com"`,
			forEach: "toset(var.operators)",
		},
		{
			file:    "gcp/modules/installation/iam.tf",
			block:   "google_service_account_iam_member.fugaro_verifier_token_creator",
			account: `"projects/${var.project}/serviceAccounts/fugaro-verifier@${var.project}.iam.gserviceaccount.com"`,
			forEach: "local.credentials_service_on ? toset(var.operators) : toset([])",
		},
		{
			file:    "gcp/modules/installation/orchestrator.tf",
			block:   "google_service_account_iam_member.fugaro_orchestrator_token_creator",
			account: `"projects/${var.project}/serviceAccounts/fugaro-orch@${var.project}.iam.gserviceaccount.com"`,
			forEach: "local.orchestrator_on ? toset(var.operators) : toset([])",
		},
	}
	want := make([]string, 0, len(sites))
	for _, s := range sites {
		want = append(want, s.file)
	}

	var found []string
	walk(t, func(path string, b []byte) {
		// The tests beside the roots are not sites of the role: a tftest
		// asserts what a plan HOLDS, and every one of them names the roles its
		// runs read — installation.tftest.hcl names half a dozen, and
		// verifier.tftest.hcl names this one, in the assertion that reads the
		// verifier account's grant. What this walk counts is the
		// configuration's grants, so the assertions are skipped by directory
		// rather than by loosening the role itself.
		if strings.Contains(path, "/tests/") {
			return
		}
		code := stripComments(string(b))
		for _, m := range quotedRoleRE.FindAllStringSubmatch(code, -1) {
			if m[1] == role {
				found = append(found, path)
			}
		}
	})
	if !slices.Equal(found, want) {
		t.Errorf("the literal %s appears in %v; want exactly %v — the deployer's impersonation (D75), the verifier account's (CSR14) and the resident orchestrator's, and nothing else in the tree", role, found, want)
	}

	for _, s := range sites {
		blocks := 0
		walk(t, func(path string, b []byte) {
			if path != s.file {
				return
			}
			for _, blk := range allResourceBlocks(t, path, b) {
				if blk.name != s.block {
					continue
				}
				blocks++
				if !hasAttr(blk.body, "service_account_id", s.account) {
					t.Errorf("%s: %s does not name its account as the literal %s: a grant whose account is computed is a grant nobody can check, and this is an account an operator is impersonating", path, blk.name, s.account)
				}
				if !hasAttr(blk.body, "for_each", s.forEach) {
					t.Errorf("%s: %s is not for %s, the people the owner names at setup", path, blk.name, s.forEach)
				}
				if !hasAttr(blk.body, "member", "each.value") {
					t.Errorf("%s: %s does not grant the role to each.value", path, blk.name)
				}
			}
		})
		if blocks != 1 {
			t.Errorf("%s has %d %s blocks; want one", s.file, blocks, s.block)
		}
	}
}

// TestInstallationServiceAccountGrantsNameTheirAccount pins the one shape the
// installation module's service-account grants have to have: the account is a
// literal path built from var.project, never read from the account resource's
// own name attribute.
//
// Why it is a rule and not a preference. The installation module is the one
// that creates the deployer account (D75), and the review that screens the
// apply — internal/infra/tf's Cover.onDeployer — refuses every
// service-account grant in a deployer-creating module whose account is
// computed, because a computed account there could be the deployer, and actAs
// on the deployer is a job that runs as the deployer. A grant written as
// google_service_account.<x>.name is therefore not merely unreadable: it makes
// the installation apply stop riding the run's one confirmation and ask for
// its own, printing a reason that is false about the module's own grant. The
// operators' actAs on the scheduler account did exactly that (scheduler.tf),
// which is what this test was added for.
//
// deployer.tf's token-creator grant gives the same reason for the same choice
// in its own comment; this holds the whole module to it. The other modules are
// not held to it: none of them creates the deployer, so a grant there may read
// its account from the resource, and most of them do.
func TestInstallationServiceAccountGrantsNameTheirAccount(t *testing.T) {
	const dir = "gcp/modules/installation/"
	// The literal form: the account's project, then the account's ID — either
	// written out or read from a variable the module validates as a service
	// account ID — and the same project again in the account's own domain.
	// What the pattern is here to refuse is an account read from the account
	// RESOURCE's own name attribute (google_service_account.<x>.name), which
	// is the shape that is unknown at plan time.
	//
	// The project is var.project, or var.orchestrator.firebase_project for the
	// one grant this module makes on the Firebase project's own signer account
	// (mobile plan task P5.1b's token-minter row, as state_read.tf's role and
	// credentials.tf's database role are the FP's), or
	// var.credentials_service.firebase_project for the public mobile service's
	// grant on the devices' signer (mobile plan task P5): the mobile service is
	// the credentials service's own image and is created on that block's switch,
	// so the Firebase project its signer lives in is that block's — the same
	// project its database role is declared in. It is the SAME expression
	// twice: a path and a domain naming two projects are not a service account.
	// Go's RE2 has no backreference, so the two groups are compared below.
	projectExpr := `(project|orchestrator\.firebase_project|credentials_service\.firebase_project)`
	literalSA := regexp.MustCompile(`^"projects/\$\{var\.` + projectExpr + `\}/serviceAccounts/([a-z][a-z0-9-]*|\$\{var\.[A-Za-z0-9_.\[\]]+\})@\$\{var\.` + projectExpr + `\}\.iam\.gserviceaccount\.com"$`)
	n := 0
	walk(t, func(path string, b []byte) {
		if !strings.HasPrefix(path, dir) {
			return
		}
		for _, blk := range allResourceBlocks(t, path, b) {
			if blk.typ != "google_service_account_iam_member" {
				continue
			}
			n++
			id := firstAttr(blk.body, "service_account_id")
			m := literalSA.FindStringSubmatch(id)
			// A mismatch is its own error and not the one below: the pattern
			// did match, and what it caught is the account path and its own
			// domain naming two different projects.
			if m != nil && m[1] != m[3] {
				t.Errorf("%s: %s names its account as %q: the project in the account's path and the project in its own domain are two expressions, and they are one project", path, blk.name, id)
				continue
			}
			switch {
			case m == nil:
				t.Errorf("%s: %s names its account as %q: a service-account grant in the installation module must name its account as a literal path, because this module creates the deployer account and cover.onDeployer refuses a computed account beside it — the apply then asks its own confirmation and refuses the module's own grant", path, blk.name, id)
			// Only deployer.tf grants on the deployer (the token-creator
			// rule); another file's grant naming it is actAs on the deployer.
			case m[2] == "fugaro-deployer" && !strings.HasSuffix(path, "/deployer.tf"):
				t.Errorf("%s: %s grants on the deployer account outside deployer.tf (%q)", path, blk.name, id)
			}
		}
	})
	if n < 2 {
		t.Errorf("found only %d service-account grants in %s: the scan is not seeing the module's own grants", n, dir)
	}
}

// TestStringNamedResourcesAreWaitedFor: a resource that names another resource
// of its own module or root by a string — a literal, or an expression built
// from the same inputs the named resource is built from — carries no reference
// to it, so Terraform has no edge between the two and applies them in
// parallel. Where the naming call's API resolves the name, the resource that
// runs first fails with notFound: the first `fugaro update` of an installation
// that gains an account failed exactly that way on the grants that ran before
// it existed (0.25.0 -> 0.26.0, the build identity — the incident this test
// grew out of, when it covered the installation module's service accounts
// alone).
//
// Every resource whose body spells such an identity must therefore name the
// resource it spells, in depends_on or otherwise, in every module and root
// under this tree. The unit is the DIRECTORY: a module's resource is named by a
// root that calls the module through an output, which is a reference and not a
// string, so a resource is held to the resources created beside it.
//
// A name a plan can read is why these strings exist at all (the installation
// module's account grants must be literals — cover.onDeployer refuses a
// computed one), so the spelling is a deliberate choice and not an oversight;
// what it must never lose is the edge that the reference would have carried.
//
// What the guard does not see is a name a local builds: logging.tf's
// local.log_bucket_path, which the log view's own bucket attribute takes, is a
// path wrapped around the identity and not the identity expression itself.
// Those are few and each carries its own depends_on; a new one has to be
// written with the same care rather than caught here.
func TestStringNamedResourcesAreWaitedFor(t *testing.T) {
	type nameable struct {
		idAttr string   // the attribute holding the created resource's identity
		named  []string // the attributes a naming resource spells that identity in
	}
	// Every type whose instances a sibling can name by a string, and the
	// attribute that holds the identity. A service account is the one whose
	// spelling is not an attribute value but an address inside one (an email,
	// in member, service_account_id or service_account_email), so it carries
	// no `named`; the two types with a path form of their own — a secret and a
	// custom role — are handled in namesByIdentity beside their bare id.
	nameableByType := map[string]nameable{
		"google_service_account":               {idAttr: "account_id"},
		"google_secret_manager_secret":         {idAttr: "secret_id", named: []string{"secret_id", "secret"}},
		"google_storage_bucket":                {idAttr: "name", named: []string{"bucket"}},
		"google_project_iam_custom_role":       {idAttr: "role_id", named: []string{"role"}},
		"google_artifact_registry_repository":  {idAttr: "repository_id", named: []string{"repository"}},
		"google_cloud_run_v2_job":              {idAttr: "name", named: []string{"name"}},
		"google_cloud_run_v2_service":          {idAttr: "name", named: []string{"name"}},
		"google_logging_project_bucket_config": {idAttr: "bucket_id", named: []string{"bucket"}},
		"google_logging_log_view":              {idAttr: "name", named: []string{"name"}},
		"google_firebase_database_instance":    {idAttr: "instance_id", named: []string{"instance", "name"}},
		"google_apikeys_key":                   {idAttr: "name", named: []string{"name"}},
	}
	type unit struct {
		path  string
		block block
	}
	byDir := map[string][]unit{}
	seen := map[string]bool{}
	var dirs []string
	walk(t, func(path string, b []byte) {
		if !strings.HasSuffix(path, ".tf") {
			return
		}
		dir := filepath.Dir(path)
		if !seen[dir] {
			seen[dir] = true
			dirs = append(dirs, dir)
		}
		for _, blk := range allResourceBlocks(t, path, b) {
			byDir[dir] = append(byDir[dir], unit{path, blk})
		}
	})
	slices.Sort(dirs)

	created, spelled := 0, 0
	for _, dir := range dirs {
		units := byDir[dir]
		for _, u := range units {
			spec, ok := nameableByType[u.block.typ]
			if !ok {
				continue
			}
			idExpr := firstAttr(u.block.body, spec.idAttr)
			// A resource created per instance of a set spells itself
			// each.value: there is no one address a sibling could name, and a
			// sibling that reaches one of them does it through the collection.
			if idExpr == "" || strings.HasPrefix(idExpr, "each.") || strings.HasPrefix(idExpr, "count.") {
				continue
			}
			created++
			// The identity as it reads inside a "${...}" string: a literal
			// stays itself, an expression (var.x.account_id) is interpolated.
			id := strings.Trim(idExpr, `"`)
			if !strings.HasPrefix(idExpr, `"`) {
				id = "${" + id + "}"
			}
			for _, u2 := range units {
				if u2.block.name == u.block.name {
					continue
				}
				if !namesByIdentity(u.block.typ, spec.named, idExpr, id, u2.block.body) {
					continue
				}
				spelled++
				if strings.Contains(u2.block.body, u.block.name) {
					continue
				}
				t.Errorf("%s: %s names %s by the string %s and never references it, so Terraform applies the two in parallel and this one fails with notFound when it runs before the resource exists; add depends_on = [%s]", u2.path, u2.block.name, u.block.name, id, u.block.name)
			}
		}
	}
	if created < 40 {
		t.Errorf("found only %d resources a string can name across %d directories: the scan is not seeing the tree", created, len(dirs))
	}
	if spelled < 25 {
		t.Errorf("found only %d resources that spell a module-created resource by string: the scan is not seeing the grants it exists for", spelled)
	}
}

// namesByIdentity reports whether body names a resource of typ whose identity
// attribute reads idExpr (its raw text, quotes and all), the way a string names
// it: inside the path or address form the named resource's own API spells it
// with, or as the whole value of one of the attributes that carry its identity.
func namesByIdentity(typ string, named []string, idExpr, id, body string) bool {
	switch typ {
	// A service account is named inside an email address, in whatever
	// attribute holds one (member, service_account_id, service_account_email),
	// as serviceAccount:<id>@, <path>/serviceAccounts/<id>@ or the bare
	// address.
	case "google_service_account":
		return strings.Contains(body, ":"+id+"@") || strings.Contains(body, "/"+id+"@") || strings.Contains(body, `"`+id+"@")
	// A secret and a custom role are named by the path their API takes as
	// well as by the bare id: projects/<p>/secrets/<id> and
	// projects/<p>/roles/<id>.
	case "google_secret_manager_secret":
		if strings.Contains(body, "secrets/"+id+`"`) {
			return true
		}
	case "google_project_iam_custom_role":
		if strings.Contains(body, "roles/"+id+`"`) {
			return true
		}
	}
	for _, attr := range named {
		if firstAttr(body, attr) == idExpr {
			return true
		}
	}
	return false
}

// REGRESSION (same-project layout): the project-level roles any job, build or
// scheduler account holds are exactly these, in every module and IAM resource
// type. None gives access to the RTDB, Firestore, Identity Platform or the
// token signer, and no primitive role is among them. A new project-level
// grant to one of these accounts must be added here knowingly. (Members are
// held to the allowlist above, so a grant cannot hide behind a local.)
func TestJobAccountsProjectRolesAreExactly(t *testing.T) {
	want := []string{
		"roles/aiplatform.user",                     // a Vertex workflow's job account
		"roles/logging.logWriter",                   // a repository's build account
		"var.installation.role_ids.build_submitter", // fugaroBuildSubmitter: cloudbuild.builds.create/get
	}
	got := map[string]bool{}
	walk(t, func(path string, b []byte) {
		for _, blk := range allResourceBlocks(t, path, b) {
			if !anyIAMRE.MatchString(blk.typ) || !strings.HasPrefix(blk.typ, "google_project_") || !jobAccountRE.MatchString(blk.body) {
				continue
			}
			for _, r := range projectRoles(blk.body) {
				got[r] = true
			}
		}
	})
	var have []string
	for r := range got {
		have = append(have, r)
	}
	slices.Sort(have)
	if !slices.Equal(have, want) {
		t.Errorf("job, build and scheduler accounts hold project roles %v, want exactly %v", have, want)
	}
}

// Only the token minter role carries signJwt, and it is never granted on the
// project: only on the signer account. Every custom role's permission list
// must be a plain literal list (a variable, local or concat could carry
// anything), and none but the minter may hold a permission on the budget
// backend, identities, IAM or the project policy.
func TestCustomRolesNeverReachTheBackend(t *testing.T) {
	banned := regexp.MustCompile(`^(firebase[a-z]*\.|datastore\.|identitytoolkit\.|iam\.|resourcemanager\.|serviceusage\.|apikeys\.|cloudbuild\.builds\.(update|approve)|cloudfunctions\.|run\.(services|jobs)\.(create|update|setIamPolicy)|run\.[a-z]+\.setIamPolicy|compute\.|appengine\.)`)
	listRE := regexp.MustCompile(`(?s)permissions\s*=\s*\[([^\]]*)\]`)
	permRE := regexp.MustCompile(`^\s*(?:"[a-z0-9]+(?:\.[A-Za-z0-9]+)+"\s*,?\s*)*$`)
	n := 0
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_project_iam_custom_role") {
			n++
			m := listRE.FindStringSubmatch(blk.body)
			if m == nil || !permRE.MatchString(strings.ReplaceAll(m[1], "\n", " ")) {
				// Comments are stripped; what is left must be quoted strings only.
				t.Errorf("%s: %s: permissions is not a literal list of quoted permissions (a variable, local or concat is refused)", path, blk.name)
				continue
			}
			// The compute module's roles are the one knowing exception to the
			// compute ban: the reaper and the preload builder (each pinned to
			// its exact permission list by TestComputeReaperRoleIsExactlyFive
			// and TestComputePreloadBuilderRoleAreExactlyTheBuild — the reaper
			// ends Batch jobs and VMs and creates nothing, and the builder
			// boots, reads, stops, images and deletes one VM), and, since BR5
			// (D3102 as amended), the link's two: link_job holds batch.jobs.get
			// alone, the read of the job a launch registered under the Fugaro
			// job-name condition, and link_instance holds compute.instances.get
			// alone, the cross-check on the VM the token names (Check 830, O1).
			// The link's two are one permission each and are pinned by
			// internal/infra/tf's RolePermissions, which TestRolePinsAreTheModules
			// holds against these same lists. None of the four reaches the
			// budget backend, identities or IAM in any other way.
			switch blk.name {
			case "google_project_iam_custom_role.reaper", "google_project_iam_custom_role.preload_builder",
				"google_project_iam_custom_role.link_job", "google_project_iam_custom_role.link_instance":
				if !strings.HasPrefix(path, "gcp/modules/compute/") {
					t.Errorf("%s: %s is not in the compute module", path, blk.name)
				}
				for _, p := range quotedPerm.FindAllStringSubmatch(m[1], -1) {
					if !strings.HasPrefix(p[1], "compute.") && !strings.HasPrefix(p[1], "batch.jobs.") {
						t.Errorf("%s: %s holds %s, which is neither a compute nor a Batch job permission", path, blk.name, p[1])
					}
				}
				continue
			}
			// The deployer's roles (installation/deployer.tf, D75) hold
			// permissions this ban exists to keep out of Fugaro's own custom
			// roles: IAM, serviceusage and apikeys permissions, and a
			// resource-level setIamPolicy. That is the owner's answer of
			// 2026-10-16, and the bound on them is elsewhere and is exact:
			// tf.RolePermissions pins every list permission for permission
			// (internal/infra/tf/cover_test.go) with a fixture that refuses a
			// widening, and each of the eight is bound to one account, the
			// seven conditioned ones only under the managed-prefix fence of
			// their own service (docs/managed-deployer-fence/spec.md). The
			// deployer is not an installation role: it holds nothing
			// project-wide but creation and reads.
			if strings.HasPrefix(blk.name, "google_project_iam_custom_role.fugaro_deployer") {
				continue
			}
			// The credentials service's database role (installation/
			// credentials.tf, 0.10.1, ledger #903): the one knowing exception
			// that holds a firebasedatabase permission, because the service
			// reads the kill switches, the project policy, a run's outcome node
			// and the credential state another revision wrote, and writes the
			// creds/ nodes it owns. Realtime Database IAM has no path-level
			// scope, so the two instance DATA permissions are the whole of the
			// narrowest grant that can do that — nothing else is allowed here,
			// so no lifecycle permission (create, delete, disable, reenable,
			// undelete) and no list may appear, and the role is bound to the
			// service's own account alone (tf's toCredentials rows). The exact
			// list is pinned by TestCredentialsDatabaseRoleIsTheTwoDataPermissions
			// below; the ban this continues past is about roles whose
			// permissions reach further than the account's work needs.
			if blk.name == "google_project_iam_custom_role.credentials_database" {
				if !strings.HasPrefix(path, "gcp/modules/installation/credentials") {
					t.Errorf("%s: %s is not in the installation module's credentials.tf", path, blk.name)
				}
				for _, p := range quotedPerm.FindAllStringSubmatch(m[1], -1) {
					if !slices.Contains(credentialsDatabasePermissions, p[1]) {
						t.Errorf("%s: %s holds %s: the service's database role is its two data permissions and nothing else (no lifecycle, no list)", path, blk.name, p[1])
					}
				}
				continue
			}
			// The catalog check job's database role (installation/
			// catalogcheck.tf, D1554): the second knowing exception that holds
			// a firebasedatabase permission, and the same two the credentials
			// service's role holds. The job reserves each build's estimated
			// cost before Cloud Build is asked for it, and that reservation is
			// a lease under buildleases/<slug>/<id> in the installation's
			// Firebase database (internal/budget/lease_build.go) — a family the
			// rules deny whole to every client token, so the writer is an IAM
			// identity and this role is what that identity is. Nothing else is
			// allowed here: no lifecycle permission (create, delete, disable,
			// reenable, undelete) and no list, so the unattended nightly job
			// cannot delete the installation's database or lift the caps it is
			// held to. The exact list is pinned by
			// TestCatalogCheckLeaseRoleIsTheTwoDataPermissions below, and the
			// binding to the job's own account alone by the same test.
			if blk.name == "google_project_iam_custom_role.catalog_lease" {
				if path != catalogCheckPath {
					t.Errorf("%s: %s is not the catalog check job's own file (%s): this role is that job's reach and belongs beside its account", path, blk.name, catalogCheckPath)
				}
				for _, p := range quotedPerm.FindAllStringSubmatch(m[1], -1) {
					if !slices.Contains(catalogLeasePermissions, p[1]) {
						t.Errorf("%s: %s holds %s: the job's database role is the two data permissions and nothing else (no lifecycle, no list)", path, blk.name, p[1])
					}
				}
				continue
			}
			// The member's workspace read role (modules/firebase/
			// workspace_access.tf, W7): the one knowing exception that holds a
			// firebasedatabase permission in the Firebase module, and it holds
			// exactly ONE — the instance's read. It is the read half of the
			// credentials service's own role, split out rather than reused so
			// that the write (instances.update, a lifecycle-free but
			// whole-database write) is not bound to the workspace's account at
			// all. TestMemberUpdateBindsNoWriteOnTheMembersDatabase is the
			// exact pin.
			// The state readers' read of the installation's database
			// (installation/state_read.tf, O16b, D2020 (a) for the front door
			// and P5.3.3 for the voice hop; P5.1c's finding A for the resident
			// orchestrator, whose binding lives in orchestrator.tf): the third
			// knowing exception, and the narrowest of the three — the instance's
			// read and no write at all. The state group's two tools answer
			// get_state and get_events as the front door's own account, the hop
			// reads the device node and the project's voice policy as its own,
			// and the resident orchestrator's tick reads
			// orchestrator/<id>/{state,lease} as its own — without it every tick
			// answered 503 with the store's own "401: Unauthorized request." and
			// no pull request was ever labelled. apply_patch is served by
			// nothing (D2021), so the write (instances.update, the only one RTDB
			// has) is withheld by its absence from this list rather than by a
			// handler: a later revision of any reader has none to reach for. The
			// exact list is pinned by tf.RolePermissions and by the module's own
			// TestFrontDoorStateRoleHoldsNoDatabaseWrite; this ban continues
			// past it because the role reaches further than "read one node" —
			// no path-level scope exists — and it is bound to those three
			// accounts alone (the module's own
			// TestTheStateReadGrantIsTheThreeReadersOwnAccountsAndNoOneElses is
			// the pin on the three bindings).
			if blk.name == "google_project_iam_custom_role.state_read" {
				if !strings.HasPrefix(path, "gcp/modules/installation/state_read") {
					t.Errorf("%s: %s is not in the installation module's state_read.tf", path, blk.name)
				}
				for _, p := range quotedPerm.FindAllStringSubmatch(m[1], -1) {
					if !slices.Contains(tf.MCPStateReadPermissions, p[1]) {
						t.Errorf("%s: %s holds %s: the state readers' database role is the instance's read and nothing else", path, blk.name, p[1])
					}
				}
				continue
			}
			if blk.name == "google_project_iam_custom_role.workspace_read" {
				if !strings.HasPrefix(path, "gcp/modules/firebase/") {
					t.Errorf("%s: %s is not in the Firebase module", path, blk.name)
				}
				for _, p := range quotedPerm.FindAllStringSubmatch(m[1], -1) {
					if !slices.Contains(tf.WorkspaceReadPermissions, p[1]) {
						t.Errorf("%s: %s holds %s: the member's workspace read role is the instance's read and nothing else", path, blk.name, p[1])
					}
				}
				continue
			}
			// The workspace root's own database role (W3 of the workspaces
			// plan): the second knowing exception to the firebasedatabase ban,
			// for the credentials role's own reason and with the same two
			// permissions. The workspace's own service reads the record at
			// workspaces/<name>, keeps the admitted-token hashes and writes
			// the meter, and Realtime Database IAM has no path-level scope, so
			// the two instance DATA permissions are the narrowest grant that
			// can — no lifecycle (create, delete, disable, reenable, undelete)
			// and no list, which is what makes it narrower than the
			// predefined admin role that was refused here before. It is bound
			// to the workspace's own account alone (internal/infra/tf's
			// WorkspaceNotCovered, over the plan). The exact list is pinned by
			// TestWorkspaceDatabaseRoleIsTheTwoDataPermissions below.
			if blk.name == "google_project_iam_custom_role.workspace_database" {
				if path != workspaceRolePath {
					t.Errorf("%s: %s is not the workspace root's own role: a database role belongs in %s", path, blk.name, workspaceRolePath)
				}
				for _, p := range quotedPerm.FindAllStringSubmatch(m[1], -1) {
					if !slices.Contains(tf.WorkspaceDatabasePermissions, p[1]) {
						t.Errorf("%s: %s holds %s: the workspace's database role is its two data permissions and nothing else (no lifecycle, no list)", path, blk.name, p[1])
					}
				}
				continue
			}
			if blk.name == "google_project_iam_custom_role.token_minter" {
				if !strings.HasPrefix(path, "gcp/modules/firebase/") || strings.TrimSpace(strings.Trim(strings.TrimSpace(m[1]), ",")) != `"iam.serviceAccounts.signJwt"` {
					t.Errorf("%s: %s is not the signJwt-only role in the Firebase module", path, blk.name)
				}
				continue
			}
			for _, p := range quotedPerm.FindAllStringSubmatch(m[1], -1) {
				if banned.MatchString(p[1]) {
					t.Errorf("%s: %s holds %s, a permission on the budget backend, identities, IAM or code execution", path, blk.name, p[1])
				}
			}
		}
		for _, blk := range allResourceBlocks(t, path, b) {
			if strings.HasPrefix(blk.typ, "google_project_iam_") && strings.Contains(blk.body, "token_minter") {
				t.Errorf("%s: %s grants the token minter role on the project", path, blk.name)
			}
		}
	})
	if n < 6 {
		t.Errorf("found %d custom roles, want at least 6", n)
	}
}

var quotedPerm = regexp.MustCompile(`"([^"]+)"`)

// The compute module's provisioning, held to what the design says it must be
// (docs/compute-backend/spec.md §3.2, §3.7, §8.1 task 6). These are text
// checks because the values that matter -- which role, on what, narrowed by
// what condition -- are what a reviewer has to read, and a plan assertion
// only ever sees the inputs a test hands it.

// The socket gid's round trip, file by file (design §2.2, C2; the plan's
// Task 9 step 3). A run reaches the VM's Docker socket through
// `--group-add <gid>` and the gid belongs to the boot image, so the one place
// it can come from is the image itself: the build reads it off the builder VM
// and labels every generation it makes with it, and the module publishes the
// label's name for whatever reads it back (Check 57b today, `doctor` later).
//
// It is a text test because no plan can see it: the image is built out of
// band by a script, so terraform's refresh covers none of it and no resource
// holds the value. What the test can hold is that the three files agree on the
// chain rather than merely each looking right -- and that no gid is a literal
// anywhere in this tree, because a gid written here would be a guess about
// whatever boot image an installation runs. The value the fake in
// internal/cli/init_compute_test.go uses stands in for one: `testSocketGID`
// (998) is internal/backend/batch's, and 412 -- the gid Check 57a-6 measured
// on the COS image it used -- appears in no file this test reads.
func TestComputeModuleRecordsTheSocketGID(t *testing.T) {
	const (
		script  = "gcp/modules/compute/preload.sh"
		preload = "gcp/modules/compute/preload.tf"
		outputs = "gcp/modules/compute/outputs.tf"
	)
	read := func(path string) string {
		t.Helper()
		b, err := fs.ReadFile(FS, path)
		if err != nil {
			t.Fatalf("reading %s: %v", path, err)
		}
		return string(b)
	}
	sh := read(script)
	for _, want := range []struct{ what, text string }{
		{"the read off the builder VM", "stat -c %g /var/run/docker.sock"},
		{"the marker the build parses it back out of", "GID_MARKER="},
		{"the label written onto the image the build creates", `"${SOCKET_GID_LABEL}=${SOCKET_GID}"`},
		{"the refusal of a gid that is not one", "*[!0-9]*"},
		{"the refusal of gid 0, which no container can be added to", "socket gid is 0"},
		{"the label's name taken from the build rather than spelled here", "${SOCKET_GID_LABEL:?}"},
	} {
		if !strings.Contains(sh, want.text) {
			t.Errorf("%s no longer carries %s (%q): the gid is read off the VM, recorded on the image the build makes, and the label it is recorded under is the build's to name", script, want.what, want.text)
		}
	}
	// The read has to happen ON the VM (the build step cannot reach the
	// socket), so it sits in the builder's own startup script, and the label
	// has to be written by the create that makes the generation (an image
	// labelled afterwards is an image a run can reach a socket through with a
	// gid nothing recorded).
	// LastIndex, not Index: the header comment above quotes the same command,
	// and a check that read the comment would pass on a file whose script no
	// longer reads the socket at all.
	if i, j := strings.LastIndex(sh, "stat -c %g /var/run/docker.sock"), strings.Index(sh, "--metadata=startup-script="); i < 0 || j < 0 || i < j {
		t.Errorf("%s reads the gid outside the builder VM's startup script: the build step runs in Cloud Build and has no socket to stat", script)
	}
	if i, j := strings.Index(sh, `"${SOCKET_GID_LABEL}=${SOCKET_GID}"`), strings.Index(sh, "gcloud compute images create"); i < 0 || j < 0 || i < j {
		t.Errorf("%s writes the gid's label before the image it belongs to is created", script)
	}
	tf := read(preload)
	// One name for the label, and both ends of the chain reading it: the
	// build's substitution carries it into the step, and the output publishes
	// the same local.
	for _, want := range []struct{ what, text string }{
		{"the single local the label's name is written in", `socket_gid_label = "socket-gid"`},
		{"the build substitution the step reads it from", "_SOCKET_GID_LABEL = local.socket_gid_label"},
		// `$${` is the escape terraform needs: `${` alone is terraform reading
		// a variable, and the build config is what has to carry the
		// substitution's name (terraform validate refuses the unescaped form).
		{"the step's own environment", "SOCKET_GID_LABEL=$${_SOCKET_GID_LABEL}"},
	} {
		if !strings.Contains(tf, want.text) {
			t.Errorf("%s no longer carries %s (%q): the writer and the reader would then be two spellings of one name", preload, want.what, want.text)
		}
	}
	if n := strings.Count(tf, `"socket-gid"`); n != 1 {
		t.Errorf("%s spells the label's name %d times, want once (in the local): a second literal is a name that can drift from the output below", preload, n)
	}
	if !strings.Contains(read(outputs), "preload_socket_gid_label") {
		t.Errorf("%s publishes no preload_socket_gid_label: the stage and a later doctor check read the label's name from the root's outputs, together with the image's family (infra.ComputeOutputs)", outputs)
	}
	// And no gid is a literal in any of the three, in the root the stage reads
	// back, or in the Go struct that decodes it.
	for _, path := range []string{script, preload, outputs,
		"gcp/roots/compute/outputs.tf", "gcp/roots/compute/main.tf"} {
		for _, gid := range []string{"412", "998"} {
			if strings.Contains(read(path), gid) {
				t.Errorf("%s carries the literal %s: a gid written into this tree is a guess about whatever boot image an installation runs -- the build reads it off the VM it builds the image on", path, gid)
			}
		}
	}
}

// permissionsOf returns the literal permissions a custom role block holds.
func permissionsOf(t *testing.T, path string, blk block) []string {
	t.Helper()
	m := regexp.MustCompile(`(?s)permissions\s*=\s*\[(.*?)\]`).FindStringSubmatch(blk.body)
	if m == nil {
		t.Fatalf("%s: %s has no literal permissions list", path, blk.name)
	}
	var perms []string
	for _, p := range quotedPerm.FindAllStringSubmatch(m[1], -1) {
		perms = append(perms, p[1])
	}
	slices.Sort(perms)
	return perms
}

// The reaper's role is the FIVE permissions the reaper's code uses, and
// nothing else: list, get and delete a job, and list and delete an instance.
// It carries no create permission of any kind, and the two built-in roles
// Google's own pages name for the same calls -- batch.jobsEditor (which also
// carries batch.jobs.create) and compute.instanceAdmin.v1 (which carries the
// whole instance lifecycle, setMetadata included) -- are granted nowhere in
// the tree.
//
// It named six until 0.9.5, the sixth being batch.jobs.cancel. That is not a
// permission Google defines -- the Batch API has jobs.create, jobs.delete,
// jobs.get and jobs.list, which is what TestCustomRolePermissionsAreAllowed-
// ByGoogle's snapshot says -- so the role could not be created at all and
// --provision-batch was refused for it. It must not come back: the reaper's
// package has no cancel action to emit either
// (internal/backend/batch/reap.go), because a permission nothing uses is a
// permission someone re-adds.
func TestComputeReaperRoleIsExactlyFive(t *testing.T) {
	want := []string{
		"batch.jobs.delete",
		"batch.jobs.get",
		"batch.jobs.list",
		"compute.instances.delete",
		"compute.instances.list",
	}
	roles, grants := 0, 0
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_project_iam_custom_role") {
			if blk.name != "google_project_iam_custom_role.reaper" {
				continue
			}
			roles++
			if path != "gcp/modules/compute/iam.tf" {
				t.Errorf("%s: the reaper's role is the compute module's", path)
			}
			if got := permissionsOf(t, path, blk); !slices.Equal(got, want) {
				t.Errorf("%s: the reaper holds %v, want exactly %v (design §3.7)", path, got, want)
			}
		}
		// The project-level grant, and only it: what this test is about is
		// what the reaper account is GRANTED on the project. Task 11's
		// reaper.tf holds three grants the other way round -- the account is
		// the member of a job-scoped roles/run.invoker and of two actAs
		// bindings (the Scheduler agent's, so the schedule can mint the job's
		// token, and the operators', so applying this root can create it) --
		// and none of those is a project role. They are not counted here
		// because they say nothing about this: a reaper that could reach more
		// of the project would reach it through a project role, which is what
		// the scan below still refuses, whatever type carries it.
		for _, blk := range resourceBlocks(t, path, b, "google_project_iam_member") {
			if !strings.Contains(blk.body, "google_service_account.reaper") {
				continue
			}
			grants++
			if blk.name != "google_project_iam_member.reaper" ||
				firstAttr(blk.body, "role") != "google_project_iam_custom_role.reaper.name" {
				t.Errorf("%s: %s grants the reaper something other than its own five-permission role", path, blk.name)
			}
		}
	})
	if roles != 1 || grants != 1 {
		t.Errorf("found %d reaper roles and %d reaper grants, want 1 of each", roles, grants)
	}
}

// TestTheReaperJobRunsAsTheReaperAccountOnASchedule pins Task 11's invocation
// (design §8.1 Task 11, steps 2 and 3): the Cloud Run job that runs
// `fugaro reaper`, the invoker grant it is started with, and the Scheduler job
// that starts it every ReapMargin -- in the scheduler region and not the
// installation's, which is the one attribute of it a plan cannot check and a
// wrong value cannot be seen from (a Scheduler job in a region Cloud Scheduler
// does not serve fails the apply).
//
// It is the task's red step, and it was written against a reaper.tf whose job
// left `service_account` unset: a Cloud Run job with no service account runs as
// the project's default Compute Engine account, which holds the editor role by
// default -- far wider than the five permissions iam.tf narrowed for this job,
// and the exact shape the module refuses for a run's VM
// (internal/infra/compute.go's checkServiceAccount). The assertion below is
// what makes that unset job impossible to merge.
//
// The sibling tftest run (gcp/roots/compute/tests/compute.tftest.hcl,
// TestTheReaperRunsAsTheReaperAccountOnASchedule) asserts the same three
// resources against a plan, where the URI's parts and the account's member are
// values rather than text. This test is the text: a plan cannot see that the
// name in front of it is the reaper's, and this scan is what keeps the two
// files' literals from drifting apart.
func TestTheReaperJobRunsAsTheReaperAccountOnASchedule(t *testing.T) {
	const path = "gcp/modules/compute/reaper.tf"
	b, err := fs.ReadFile(FS, path)
	if err != nil {
		t.Fatalf("%s: %v (Task 11's invocation lives there)", path, err)
	}
	jobs := resourceBlocks(t, path, b, "google_cloud_run_v2_job")
	if len(jobs) != 1 || jobs[0].name != "google_cloud_run_v2_job.reaper" {
		t.Fatalf("%s declares %d google_cloud_run_v2_job blocks (%v), want the reaper's one", path, len(jobs), blockNames(jobs))
	}
	job := jobs[0]
	// The pin the task was written against.
	if !hasAttr(job.body, "service_account", "google_service_account.reaper.email") {
		t.Errorf("%s: the reaper's job does not run as the reaper account. Unset it runs as the default Compute Engine account, whose editor role is far wider than the five permissions this job is meant to hold.", job.name)
	}
	if strings.Contains(job.body, "developer.gserviceaccount.com") {
		t.Errorf("%s: the reaper's job names a default Compute account: %s", path, job.name)
	}
	for _, want := range [][2]string{
		{"name", "local.reaper_job"},
		{"image", "var.base_image"},
		{"command", `["/usr/local/bin/fugaro"]`},
		{"args", `["reaper"]`},
		// The one pass over every job and VM is bounded: inside the cadence,
		// and never retried into a second pass of its own.
		{"max_retries", "0"},
		{"timeout", `"600s"`},
		{"deletion_protection", "true"},
	} {
		if !hasAttr(job.body, want[0], want[1]) {
			t.Errorf("%s: %s does not set %s = %s", path, job.name, want[0], want[1])
		}
	}
	// The job's whole configuration is the project and the region: a Cloud Run
	// job has no project config file and no checkout, and the timeouts the
	// pass judges by come from a run's own ceiling (internal/cli/reaper.go's
	// reaperEnvOptions).
	for _, want := range [][2]string{
		{"name", `"FUGARO_GCP_PROJECT"`},
		{"name", `"FUGARO_REGION"`},
		// The marker that tells the command it is the job and not a shell:
		// without it the environment path is a dry run
		// (internal/cli/reaper.go's reaperEnvOptions), and the two variables
		// above are the history job's.
		{"name", `"FUGARO_REAPER_JOB"`},
		{"value", `"1"`},
	} {
		if !hasAttr(job.body, want[0], want[1]) {
			t.Errorf("%s: %s does not set %s = %s", path, job.name, want[0], want[1])
		}
	}
	// And both are filled from this root's own project and region, which is
	// what makes the module the Batch provisioning rather than a second
	// config: two env values, one per variable.
	for _, want := range []string{"var.project", "var.region"} {
		if !regexp.MustCompile(`(?m)^\s*value\s*=\s*` + regexp.QuoteMeta(want) + `\s*$`).MatchString(job.body) {
			t.Errorf("%s: %s does not fill an environment value from %s", path, job.name, want)
		}
	}
	// The name must not look like a workflow's: ls and max_parallel count the
	// `fugaro-` jobs as runs (internal/infra/firebase.go's HistoryJob says why).
	if m := regexp.MustCompile(`(?m)^\s*reaper_job\s*=\s*"([^"]+)"`).FindStringSubmatch(string(b)); m == nil {
		t.Errorf("%s: no literal reaper_job name: the job's name is a local, and this test is what reads it back", path)
	} else if strings.HasPrefix(m[1], "fugaro-") {
		t.Errorf("%s: the reaper's job is named %q, which `fugaro ls` and max_parallel read as a workflow's job", path, m[1])
	}

	runners := resourceBlocks(t, path, b, "google_cloud_run_v2_job_iam_member")
	if len(runners) != 1 || runners[0].name != "google_cloud_run_v2_job_iam_member.reaper_runner" {
		t.Fatalf("%s declares %d google_cloud_run_v2_job_iam_member blocks (%v), want the invoker's one", path, len(runners), blockNames(runners))
	}
	if !hasAttr(runners[0].body, "role", `"roles/run.invoker"`) ||
		!hasAttr(runners[0].body, "member", "google_service_account.reaper.member") ||
		// On this job and no other: the name is the resource's, not a literal.
		!hasAttr(runners[0].body, "name", "google_cloud_run_v2_job.reaper.name") {
		t.Errorf("%s: %s must grant roles/run.invoker on the reaper's own job to the reaper account, which is the account the schedule mints the token from", path, runners[0].name)
	}

	schedules := resourceBlocks(t, path, b, "google_cloud_scheduler_job")
	if len(schedules) != 1 || schedules[0].name != "google_cloud_scheduler_job.reaper_sweep" {
		t.Fatalf("%s declares %d google_cloud_scheduler_job blocks (%v), want the sweep's one", path, len(schedules), blockNames(schedules))
	}
	sweep := schedules[0]
	for _, want := range [][2]string{
		// ReapMargin is 15 minutes: a run that should have ended is swept at
		// most one margin late, and a slower schedule would leave a stuck
		// job's VM alive for its own period PLUS the margin.
		{"schedule", `"*/15 * * * *"`},
		{"time_zone", `"Etc/UTC"`},
		{"retry_count", "0"},
		{"http_method", `"POST"`},
		// The SCHEDULER region and never var.region. Cloud Scheduler does not
		// serve every Cloud Run region -- us-east5, this module's own
		// variables block and its tfvars testdata, is one it does not -- and a
		// Scheduler job created in a region it does not serve fails the whole
		// apply, so the sweep would not merely be unscheduled: it would not
		// exist, and the leaked VMs it is here to delete would be swept by
		// nothing. The URI below is the other half of the split and stays the
		// Cloud Run job's own location.
		{"region", "var.scheduler_region"},
	} {
		if !hasAttr(sweep.body, want[0], want[1]) {
			t.Errorf("%s: %s does not set %s = %s", path, sweep.name, want[0], want[1])
		}
	}
	uri := "https://run.googleapis.com/v2/projects/${var.project}/locations/${google_cloud_run_v2_job.reaper.location}/jobs/${google_cloud_run_v2_job.reaper.name}:run"
	if !strings.Contains(sweep.body, uri) {
		t.Errorf("%s: %s does not start the reaper's own job: want the URI %s", path, sweep.name, uri)
	}
	if !regexp.MustCompile(`(?s)oauth_token\s*\{[^}]*service_account_email\s*=\s*google_service_account\.reaper\.email`).MatchString(sweep.body) {
		t.Errorf("%s: %s does not call the job as the reaper account", path, sweep.name)
	}
	// The token is minted by Cloud Scheduler's own agent, which needs actAs on
	// the account: without the grant the schedule fails with PERMISSION_DENIED
	// before the job is ever started.
	agents := resourceBlocks(t, path, b, "google_service_account_iam_member")
	found := false
	for _, blk := range agents {
		if blk.name == "google_service_account_iam_member.reaper_scheduler_agent" &&
			hasAttr(blk.body, "member", "local.cloud_scheduler_agent") &&
			hasAttr(blk.body, "role", `"roles/iam.serviceAccountUser"`) {
			found = true
		}
	}
	if !found {
		t.Errorf("%s: no actAs grant for Cloud Scheduler's agent on the reaper account: minting the job's OAuth token needs it", path)
	}
}

// blockNames lists the addresses of blocks, for a failure message that says
// which one the scan found.
func blockNames(blks []block) []string {
	out := make([]string, 0, len(blks))
	for _, b := range blks {
		out = append(out, b.name)
	}
	return out
}

// The preload builder's role is the build's own calls and nothing more, and
// it is granted on the project to the preload account only.
//
// The list is longer than the build's four calls because a create is checked
// argument by argument: the boot disk (compute.disks.create), the interface on
// the named subnetwork (compute.subnetworks.use), the startup script
// (compute.instances.setMetadata), the labels (compute.instances.setLabels),
// the run account the VM runs as (compute.instances.setServiceAccount) and the
// image it boots from (compute.images.useReadOnly) are each their own
// permission. What it does NOT carry is the point: no instance or image admin
// role, no compute.disks.delete (the boot disk is the instance's own and goes
// with it), and nothing that could create a job or a second VM.
//
// The two *Operations.get permissions are the ones a list like this is easy to
// get wrong, because nothing in the build's own names suggests them: a create
// call is authorized by its own permission and then WAITS on an operation, and
// polling that operation is checked against compute.zoneOperations.get (zonal:
// the instance, its disk) or compute.globalOperations.get (global: images are
// global resources, so images.create and images.delete both wait on a global
// operation — cloud.google.com/compute/docs/reference/rest/v1/images/insert,
// checked 2026-10-16). Missing the global one leaves images.create authorized
// and the call still failing, which is every pass that makes a generation; the
// sweep's delete fails the same way and is swallowed by its `|| true`, so a
// stale generation would never be removed and C19's stale-image half would
// never happen.
//
// setMetadata is the one permission here wider than the build's own use of it
// -- it is also how SSH keys reach a VM -- and it is pinned as an exception
// rather than forbidden, because the build has no version of itself without
// it: a builder VM with no startup script pulls nothing (design §1.2). What
// bounds it is the holder: exactly one account, the preload builder's, which
// nothing but the scheduled rebuild and its Cloud Build step runs as.
func TestComputePreloadBuilderRoleAreExactlyTheBuild(t *testing.T) {
	want := []string{
		"compute.disks.create",
		"compute.disks.useReadOnly",
		"compute.globalOperations.get",
		"compute.images.create",
		"compute.images.delete",
		"compute.images.get",
		"compute.images.getFromFamily",
		"compute.images.list",
		"compute.images.setLabels",
		"compute.images.useReadOnly",
		"compute.instances.create",
		"compute.instances.delete",
		"compute.instances.get",
		"compute.instances.getSerialPortOutput",
		"compute.instances.list",
		"compute.instances.setLabels",
		"compute.instances.setMetadata",
		"compute.instances.setServiceAccount",
		"compute.instances.stop",
		"compute.subnetworks.use",
		"compute.zoneOperations.get",
	}
	found := 0
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_project_iam_custom_role") {
			if blk.name != "google_project_iam_custom_role.preload_builder" {
				continue
			}
			found++
			if got := permissionsOf(t, path, blk); !slices.Equal(got, want) {
				t.Errorf("%s: the preload builder holds %v, want exactly %v", path, got, want)
			}
		}
	})
	if found != 1 {
		t.Errorf("found %d preload builder roles, want 1", found)
	}
}

// The builder VM is placed on the network and the subnetwork the module
// creates its NAT on, and on no other: the VM has no external IP, so a
// placement anywhere else is a VM with no egress, and the pull the whole
// preload exists for would never finish (design §1.7).
func TestComputePreloadBuildsOnTheNATsNetwork(t *testing.T) {
	b, err := fs.ReadFile(FS, "gcp/modules/compute/preload.sh")
	if err != nil {
		t.Fatal(err)
	}
	// The create command itself -- its line and its continuation lines -- and
	// not the script: a comment that mentions a flag is not the flag.
	create := shellCommand(t, string(b), `gcloud compute instances create "$BUILDER"`)
	for _, want := range []string{`--network="$NETWORK"`, `--subnet="$SUBNETWORK"`, "--no-address"} {
		if !slices.Contains(strings.Fields(create), want) {
			t.Errorf("the builder VM's create does not name %s: %s", want, create)
		}
	}
	// And the two it names are the module's own inputs, passed to the step.
	tf, err := fs.ReadFile(FS, "gcp/modules/compute/preload.tf")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"NETWORK=${var.network}", "SUBNETWORK=${var.subnetwork}"} {
		if !strings.Contains(string(tf), want) {
			t.Errorf("the preload build's environment does not pass %s to the script", want)
		}
	}
}

// shellCommand is the shell command in script that starts with start: its
// line and every continuation line after it, comments excluded.
func shellCommand(t *testing.T, script, start string) string {
	t.Helper()
	var cmd []string
	in := false
	for _, line := range strings.Split(script, "\n") {
		l := strings.TrimSpace(line)
		if !in {
			if !strings.HasPrefix(l, start) {
				continue
			}
			in = true
		}
		cmd = append(cmd, strings.TrimSuffix(l, "\\"))
		if !strings.HasSuffix(l, "\\") {
			break
		}
	}
	if !in {
		t.Fatalf("the script no longer runs %s", start)
	}
	return strings.Join(cmd, " ")
}

// The built-in roles the design forbids are granted nowhere, and the one
// batch.jobsEditor binding is narrowed by the Condition 57a-9 read back as
// written (2026-10-15): a resource-name prefix, never the bare project-wide
// grant. An unconditioned jobsEditor is the launcher-shaped power to run any
// container in the project with any image (design §3.7).
func TestComputeLauncherJobsEditorIsConditioned(t *testing.T) {
	for _, bad := range []string{"roles/batch.jobsEditor.limited", "roles/compute.instanceAdmin.v1", "roles/compute.admin", "roles/editor", "roles/owner"} {
		walk(t, func(path string, b []byte) {
			for _, blk := range allResourceBlocks(t, path, b) {
				if anyIAMRE.MatchString(blk.typ) && strings.Contains(blk.body, `"`+bad+`"`) {
					t.Errorf("%s: %s grants %s", path, blk.name, bad)
				}
			}
		})
	}
	launchers, conditioned := 0, 0
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_project_iam_member") {
			if !hasAttr(blk.body, "role", `"roles/batch.jobsEditor"`) {
				continue
			}
			launchers++
			if path != "gcp/modules/compute/iam.tf" || blk.name != "google_project_iam_member.launcher_jobs_editor" {
				t.Errorf("%s: %s grants Batch Job Editor and is not the compute module's launcher binding", path, blk.name)
				continue
			}
			if !strings.Contains(blk.body, "condition {") || !strings.Contains(blk.body, "${local.job_name_prefix}") {
				t.Errorf("%s: %s grants Batch Job Editor with no Condition on the job-name prefix", path, blk.name)
				continue
			}
			conditioned++
		}
	})
	if launchers != 1 || conditioned != 1 {
		t.Errorf("found %d batch.jobsEditor bindings, %d of them conditioned, want 1 and 1", launchers, conditioned)
	}
}

// The run-class accounts hold the two roles Batch requires of a job's service
// account (agentReporter, logWriter) plus the reader grant on the repository
// the PIN names -- and the pin's repository is a variable, never a constant:
// on 2026-10-15 it was the remote fugaro-ghcr, not fugaro-base (§7.2).
func TestComputeRunAccountsHoldTheRunRoles(t *testing.T) {
	// each is the list the binding is made for. The reporter's is
	// local.batch_grant_accounts and not var.run_accounts since BR5: its role is
	// the Batch role R16's withdrawal takes back from the SHARED project job
	// accounts, and only from them (the local's own line is pinned below).
	want := map[string]struct{ role, each string }{
		"google_project_iam_member.run_agent_reporter": {"roles/batch.agentReporter", "local.batch_grant_accounts"},
		"google_project_iam_member.run_log_writer":     {"roles/logging.logWriter", "var.run_accounts"},
	}
	seen := map[string]bool{}
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_project_iam_member") {
			w, ok := want[blk.name]
			if !ok {
				continue
			}
			seen[blk.name] = true
			if !hasAttr(blk.body, "role", `"`+w.role+`"`) {
				t.Errorf("%s: %s must grant %s", path, blk.name, w.role)
			}
			if !hasAttr(blk.body, "for_each", w.each) || !hasAttr(blk.body, "member", "each.value") {
				t.Errorf("%s: %s must grant the role to each account of %s", path, blk.name, w.each)
			}
		}
		for _, blk := range resourceBlocks(t, path, b, "google_artifact_registry_repository_iam_member") {
			if !strings.Contains(blk.name, "registry_reader") {
				continue
			}
			if !hasAttr(blk.body, "repository", "var.registry_repository") {
				t.Errorf("%s: %s must name the repository the pin names, never a constant (§7.2)", path, blk.name)
			}
			if strings.Contains(blk.body, `"fugaro-base"`) || strings.Contains(blk.body, `"fugaro-ghcr"`) {
				t.Errorf("%s: %s writes the repository out by hand", path, blk.name)
			}
		}
	})
	for name := range want {
		if !seen[name] {
			t.Errorf("no %s grant found", name)
		}
	}

	// The list itself, and its meaning (R16): every run-class account, or — with
	// the withdrawal's switch on — the per-repository ones alone. The set is
	// subtracted from the accounts the root was fed rather than built from the
	// per-repository ones, so an account travelled into run_accounts without
	// being marked shares the Batch grants with the rest.
	b, err := fs.ReadFile(FS, "gcp/modules/compute/iam.tf")
	if err != nil {
		t.Fatal(err)
	}
	const local = "batch_grant_accounts = var.skip_batch_grants ? setsubtract(var.run_accounts, var.project_job_accounts) : var.run_accounts"
	if !strings.Contains(stripComments(string(b)), local) {
		t.Errorf("iam.tf no longer derives the Batch grants' accounts as %s: the withdrawal R16 takes the Batch role back from the shared project job accounts, and only from them", local)
	}
}

// Creating the builder VM names a run-class account, and the caller is the
// build STEP -- which runs as the preload account. So the preload account
// holds actAs on each run account, and nothing holds it on a run account
// directly: no grant here names Cloud Build's own agent.
//
// That is the shorter path this binding closes, not a claim that a build
// cannot reach a run account: naming the preload account as a build's
// serviceAccount takes actAs on that account (which the operators hold, and
// the account holds on itself for the scheduled call), and such a build boots
// a builder VM as a run account. The chain is operator -> build -> run
// account, one reviewed step at a time, and the agent -- which any principal
// who can submit a build in this project drives -- holds no run account.
func TestComputeThePreloadBuildActsAsTheRunAccountsOnly(t *testing.T) {
	users := 0
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_service_account_iam_member") {
			if !strings.Contains(blk.name, "run_account") {
				continue
			}
			users++
			if path != "gcp/modules/compute/iam.tf" || blk.name != "google_service_account_iam_member.preload_run_account_user" {
				t.Errorf("%s: %s grants actAs on a run account", path, blk.name)
				continue
			}
			if !hasAttr(blk.body, "for_each", "var.run_accounts") || !hasAttr(blk.body, "member", "google_service_account.preload.member") {
				t.Errorf("%s: %s must grant the run accounts' actAs to the preload account", path, blk.name)
			}
			if strings.Contains(blk.body, "cloud_build_agent") {
				t.Errorf("%s: %s grants Cloud Build's agent actAs on a run account", path, blk.name)
			}
		}
	})
	if users != 1 {
		t.Errorf("found %d actAs grants on the run accounts, want 1", users)
	}
}

// The job's no-external-IP posture needs BOTH the network and the subnetwork
// named (measured 2026-10-15: Batch refuses the field without them), so both
// are required variables with a shape check and neither has a default, and
// the NAT is created on exactly those two.
func TestComputeNetworkAndSubnetworkAreExplicit(t *testing.T) {
	vars, err := fs.ReadFile(FS, "gcp/modules/compute/variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"network", "subnetwork"} {
		blk := regexp.MustCompile(`(?s)variable "` + v + `" \{(.*?)\n\}`).FindStringSubmatch(string(vars))
		if blk == nil {
			t.Fatalf("variable %q is not declared", v)
		}
		if strings.Contains(blk[1], "default") {
			t.Errorf("variable %q has a default: Batch refuses noExternalIpAddress unless both are named explicitly (design §1.7, §7.2)", v)
		}
		if !strings.Contains(blk[1], "validation {") {
			t.Errorf("variable %q has no shape check", v)
		}
	}
	nats, subnetworks := 0, 0
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_compute_router_nat") {
			nats++
			if !strings.Contains(blk.body, "subnetwork {") || !hasAttr(blk.body, "name", "var.subnetwork") {
				t.Errorf("%s: %s must NAT the subnetwork the job's VMs are placed in", path, blk.name)
			}
			subnetworks++
		}
		for _, blk := range resourceBlocks(t, path, b, "google_compute_router") {
			if !hasAttr(blk.body, "network", "var.network") {
				t.Errorf("%s: %s must sit on the network the job's VMs are placed on", path, blk.name)
			}
		}
	})
	if nats != 1 || subnetworks != 1 {
		t.Errorf("found %d NATs over %d subnetworks, want 1 and 1", nats, subnetworks)
	}
}

// streaming's API is NOT enabled: the design takes the preloaded boot image,
// and containerfilesystem is streaming's prerequisite only (§1.2, C4). A run
// that needs no socket could stream one day; nothing here does.
func TestComputeDoesNotEnableImageStreaming(t *testing.T) {
	b, err := fs.ReadFile(FS, "gcp/modules/compute/apis.tf")
	if err != nil {
		t.Fatal(err)
	}
	code := stripComments(string(b))
	if strings.Contains(code, "containerfilesystem.googleapis.com") {
		t.Error("the compute module enables containerfilesystem.googleapis.com: the design takes the preload, not streaming")
	}
	for _, want := range []string{"compute.googleapis.com", "batch.googleapis.com"} {
		if !strings.Contains(code, want) {
			t.Errorf("the compute module does not enable %s", want)
		}
	}
}

// The preload build is a job on a schedule, and the script it runs is the one
// measured procedure: Google's own base family, a pull into the VM's Docker
// data root, the serial-port marker, then the image. The build must never
// delete a VM or an image that is not its own, so every delete in the script
// is guarded by the fugaro=managed label.
func TestComputePreloadBuildFollowsTheMeasuredProcedure(t *testing.T) {
	b, err := fs.ReadFile(FS, "gcp/modules/compute/preload.sh")
	if err != nil {
		t.Fatal(err)
	}
	sh := string(b)
	for _, want := range []string{
		"describe-from-family",   // the family is resolved in Google's project
		"docker pull",            // the pull is what fills the Docker data root
		"get-serial-port-output", // the wait, because the VM has no external IP
		"instances stop",         // the disk must be detached before imaging
		"images create",          // --source-disk
		"instances delete",       // the builder always goes
		"fugaro=managed",         // the ownership mark on both
	} {
		if !strings.Contains(sh, want) {
			t.Errorf("preload.sh does not %q: it is not 57a-3b's procedure", want)
		}
	}
	if n := strings.Count(sh, "--labels=fugaro=managed"); n < 2 {
		t.Errorf("preload.sh marks its own VM and image %d times, want at least 2", n)
	}
	for _, line := range strings.Split(sh, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.Contains(line, "delete") || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "say ") {
			continue
		}
		if !strings.Contains(line, `"$BUILDER"`) && !strings.Contains(line, `"$img"`) {
			t.Errorf("preload.sh deletes something that is not its builder VM or a fugaro-labelled image of its own prefix: %s", trimmed)
		}
	}
	j, err := fs.ReadFile(FS, "gcp/modules/compute/preload.tf")
	if err != nil {
		t.Fatal(err)
	}
	tf := string(j)
	if !strings.Contains(tf, `file("${path.module}/preload.sh")`) {
		t.Error("the build does not run the committed script")
	}
	if !strings.Contains(tf, "google_cloud_scheduler_job") || !strings.Contains(tf, "cloudbuild.googleapis.com/v1/projects/") {
		t.Error("the preload has no scheduled rebuild calling Cloud Build")
	}
	if !strings.Contains(tf, "sha256(var.base_image)") {
		t.Error("the preload image's name must carry the pinned base version: one image per pin")
	}
}

// The rebuild replaces what is stale, or the schedule is decoration. The
// image's FAMILY carries the pin's hash and the pin does not move when Google
// rolls the base family, so the family name cannot say which release is inside
// its newest generation and an image that is already there is not
// automatically current: what it was built from is recorded on it (its
// base-release label) and how old it is is its creation date, both read back
// from the API, and a generation that is stale or past the refresh window is
// replaced by a NEW generation in the same family. The window is an input with
// a ceiling below the 60 days Batch documents for a custom image (§1.2, C19),
// because a window at or past the lifetime would leave the image unsupported
// before anything replaced it.
func TestComputePreloadRebuildsAStaleImage(t *testing.T) {
	b, err := fs.ReadFile(FS, "gcp/modules/compute/preload.sh")
	if err != nil {
		t.Fatal(err)
	}
	sh := string(b)
	for _, want := range []string{
		// The five answers the decision reads: the release it was built from,
		// its age, and the socket gid it recorded (Task 9 -- a generation with
		// no gid recorded is replaced whatever its age, so a run's
		// `--group-add` is never a guess).
		"csv[no-heading](name,labels.fugaro,labels.base-release,creationTimestamp,labels.${SOCKET_GID_LABEL})",
		"IFS=, read -r",                         // and read as columns, not one joined line
		"REFRESH_DAYS:?",                        // the window is an input, not a literal
		`--labels=fugaro=managed,base-release=`, // what the generation was built from is recorded on it
		`--family="$IMAGE_FAMILY"`,              // the new generation joins the family the runs boot
		`describe-from-family "$IMAGE_FAMILY"`,  // and the decision is read from that family
	} {
		if !strings.Contains(sh, want) {
			t.Errorf("preload.sh does not name %q: the scheduled rebuild would leave a stale image in place", want)
		}
	}
	// The decision is made from the API's answers, and it is the api's: the
	// newest generation in the family, the release it holds, how old it is.
	describe := strings.Index(sh, `describe-from-family "$IMAGE_FAMILY"`)
	release := strings.Index(sh, "labels.base-release")
	create := strings.Index(sh, "gcloud compute images create")
	if describe < 0 || release < describe || create < release {
		t.Errorf("the new generation is not created after the describe that decides it (describe %d, release %d, create %d)", describe, release, create)
	}
	// The replacement needs nothing of the previous generation, so the new one
	// exists BEFORE any image is deleted: a delete first would leave the
	// installation with no image at all if the create then failed, and the one
	// delete the script makes outside its own prefix sweep is the sweep's.
	if del := strings.Index(sh, `gcloud compute images delete "$img"`); del < create {
		t.Errorf("an image is deleted before the new generation exists (create %d, delete %d)", create, del)
	}
	if n := strings.Count(sh, "compute images delete"); n != 1 {
		t.Errorf("preload.sh deletes images in %d places, want 1 (the sweep, which never deletes the family's newest)", n)
	}
	// The generation is only created once the pull has finished: an image
	// taken from a disk whose pull has not finished is an image with nothing
	// in it, and the runs would silently pay the pull the preload exists to
	// remove.
	pull := strings.Index(sh, "for _ in $(seq 1 60)")
	keep := strings.Index(sh, `if [ -n "$BUILT" ]; then`)
	if pull < 0 || keep < pull || create < keep {
		t.Errorf("the new generation is not created inside the guard that follows the pull (pull %d, guard %d, create %d)", pull, keep, create)
	}
	// An image under this family that this build did not make is left alone:
	// the refusal names the label, and it comes before anything is created.
	refuse := strings.Index(sh, "is not fugaro=managed; refusing to touch it")
	if refuse < describe || refuse > create {
		t.Errorf("preload.sh does not refuse an image that is not its own before replacing it (describe %d, refusal %d, create %d)", describe, refuse, create)
	}
	// A newest generation that is its own, current and inside the window is
	// the only thing left alone, and that is said, not assumed: both outcomes
	// are inside the conditional, so an unconditional "nothing to build" --
	// the bug this test exists for, a scheduled rebuild that never refreshed
	// anything -- fails here.
	if !strings.Contains(sh, "nothing to build") {
		t.Error("preload.sh never reports the one case it leaves an image alone in")
	}
	decide := regexp.MustCompile(`(?s)if \[ "\$IMG_RELEASE" = "\$RELEASE_LABEL" \].*?\nfi`).FindString(sh)
	if decide == "" {
		t.Fatal("preload.sh does not decide the rebuild from the release the image holds")
	}
	for _, want := range []string{`[ "$IMG_AGE_DAYS" -lt "$REFRESH_DAYS" ]`, `BUILD=""`} {
		if !strings.Contains(decide, want) {
			t.Errorf("the rebuild's decision does not hold %q: an image is only left alone when it is current AND inside the window", want)
		}
	}

	// The window arrives from the module, and the module's and the root's
	// defaults are inside the lifetime Batch documents.
	tf, err := fs.ReadFile(FS, "gcp/modules/compute/preload.tf")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tf), "REFRESH_DAYS=${var.preload_refresh_days}") {
		t.Error("the build's environment does not pass the refresh window to the script")
	}
	if !strings.Contains(string(tf), "retry_config") {
		t.Error("the scheduled rebuild has no retry: a failed replacement would wait a week")
	}
	for _, path := range []string{"gcp/modules/compute/variables.tf", "gcp/roots/compute/variables.tf"} {
		vars, err := fs.ReadFile(FS, path)
		if err != nil {
			t.Fatal(err)
		}
		blk := regexp.MustCompile(`(?s)variable "preload_refresh_days" \{(.*?)\n\}`).FindStringSubmatch(string(vars))
		if blk == nil {
			t.Errorf("%s does not declare preload_refresh_days", path)
			continue
		}
		if !regexp.MustCompile(`(?m)^\s*default\s*=\s*30\s*$`).MatchString(blk[1]) {
			t.Errorf("%s's preload_refresh_days default is not the 30 days the Go side sends", path)
		}
	}
	moduleVars, err := fs.ReadFile(FS, "gcp/modules/compute/variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(moduleVars), "var.preload_refresh_days < 60") {
		t.Error("the module does not refuse a refresh window at or past the 60-day supported lifetime")
	}
}

// The run accounts are the only holders of a reader grant on the installation's
// registry, and the preload's own pull is one of them: the builder VM boots as
// a run-class account (preload.sh's --service-account) and the docker pull runs
// in its startup script, so the preload ACCOUNT reads nothing from that
// repository -- the build step's own image is Google's, from gcr.io. A grant to
// it would be a binding with no reader: the project hands out a role whose
// permissions nothing in the installation ever exercises.
func TestComputeTheRegistryReaderHasOneHolder(t *testing.T) {
	grants := 0
	walk(t, func(path string, b []byte) {
		if !strings.HasPrefix(path, "gcp/modules/compute/") {
			return
		}
		for _, blk := range resourceBlocks(t, path, b, "google_artifact_registry_repository_iam_member") {
			grants++
			if blk.name != "google_artifact_registry_repository_iam_member.run_registry_reader" {
				t.Errorf("%s: %s grants a registry role in the compute module, and every reader grant there is the run accounts'", path, blk.name)
				continue
			}
			if !hasAttr(blk.body, "for_each", "var.run_accounts") || !hasAttr(blk.body, "member", "each.value") {
				t.Errorf("%s: %s must grant the reader role to each run account", path, blk.name)
			}
			if strings.Contains(blk.body, "google_service_account.preload") {
				t.Errorf("%s: %s grants the reader role to the preload account, which pulls nothing from this repository", path, blk.name)
			}
		}
	})
	if grants != 1 {
		t.Errorf("found %d registry grants in the compute module, want 1 (the run accounts' reader)", grants)
	}
}

// Cloud Build's own agent is the SERVICE AGENT
// service-<project number>@gcp-sa-cloudbuild.iam.gserviceaccount.com
// (cloud.google.com/build/docs/securing-builds/configure-access-for-cloud-build-service-account,
// checked 2026-10-16). service-<number>@cloudbuild.gserviceaccount.com is no
// principal at all -- nothing holds that address -- and the form that does
// exist, the bare <number>@cloudbuild.gserviceaccount.com, is the LEGACY
// default BUILD account, a build identity an organization may choose; granting
// it actAs on the preload account would hand a build identity this module never
// uses the power to run as the preload account
// (cloud.google.com/build/docs/cloud-build-service-account, checked
// 2026-10-16). The repo's own tokensigners.go draws the same line: the
// service- form is recognised only under gcp-sa-* domains, and cloudbuild's
// legacy domain only in the bare-number form.
func TestComputePreloadCloudBuildAgentIsTheServiceAgent(t *testing.T) {
	iam, err := fs.ReadFile(FS, "gcp/modules/compute/iam.tf")
	if err != nil {
		t.Fatal(err)
	}
	want := `cloud_build_agent     = "serviceAccount:service-${var.project_number}@gcp-sa-cloudbuild.iam.gserviceaccount.com"`
	if !strings.Contains(string(iam), want) {
		t.Errorf("the Cloud Build principal is not the service agent:\n  want %s", want)
	}
	if strings.Contains(string(iam), `service-${var.project_number}@cloudbuild.gserviceaccount.com`) {
		t.Error("the module names service-<number>@cloudbuild.gserviceaccount.com, which is not a principal")
	}
	// And no file in the tree grants anything to that address.
	walk(t, func(path string, b []byte) {
		if !strings.Contains(string(b), "cloudbuild.gserviceaccount.com") {
			return
		}
		for _, m := range regexp.MustCompile(`serviceAccount:[^"\s]*cloudbuild\.gserviceaccount\.com`).FindAllString(string(b), -1) {
			if !strings.Contains(m, "gcp-sa-cloudbuild") && !regexp.MustCompile(`^serviceAccount:[0-9]+@cloudbuild`).MatchString(m) {
				t.Errorf("%s: %s is not a Cloud Build principal: the service agent carries the gcp-sa- prefix, and the only other form is the legacy bare-number build account", path, m)
			}
		}
	})
}

// The build config is substitution-processed before any step runs, so every
// `$` in the inlined script has to be doubled: one unescaped `$VAR` that is
// not a built-in substitution makes the Cloud Build API reject the build with
// INVALID_ARGUMENT before a step starts
// (cloud.google.com/build/docs/configuring-builds/substitute-variable-values,
// checked 2026-10-16: "To use an expression starting with $ you must use $$",
// and $FOO "is invalid since it is not a built-in substitution"). The script
// is shell, so it is full of them: every $PROJECT, ${...:?} and $(...) in
// preload.sh is Cloud Build's to reject.
func TestComputePreloadEscapesItsScriptForCloudBuild(t *testing.T) {
	b, err := fs.ReadFile(FS, "gcp/modules/compute/preload.tf")
	if err != nil {
		t.Fatal(err)
	}
	tf := string(b)
	if !strings.Contains(tf, `preload_script = replace(file("${path.module}/preload.sh"), "$", "$$")`) {
		t.Error(`the inlined script is not escaped: it must be replace(file("${path.module}/preload.sh"), "$", "$$")`)
	}
	if !strings.Contains(tf, `args       = ["-c", local.preload_script]`) {
		t.Error("the build step does not run the escaped script: args must use local.preload_script, not file(...)")
	}
	sh, err := fs.ReadFile(FS, "gcp/modules/compute/preload.sh")
	if err != nil {
		t.Fatal(err)
	}
	// The escape is load-bearing: the raw script DOES carry unescaped
	// substitutions, so escaping it is not a formality.
	raw := unescapedSubstitutions(string(sh))
	if len(raw) == 0 {
		t.Fatal("preload.sh holds no $ at all: this test no longer says anything about the escape")
	}
	escaped := unescapedSubstitutions(strings.ReplaceAll(string(sh), "$", "$$"))
	if len(escaped) != 0 {
		t.Errorf("the escaped script still holds %d unescaped substitutions, starting at %q: Cloud Build would reject the build", len(escaped), escaped[0])
	}
}

// unescapedSubstitutions returns the `$`-expressions of a Cloud Build config
// that its substitution pass would read as substitutions: every `$` except the
// `$$` escape. A built-in substitution ($BUILD_ID and friends) would be a
// false positive here; the build config uses none.
func unescapedSubstitutions(s string) []string {
	var out []string
	for i := 0; i < len(s); i++ {
		if s[i] != '$' {
			continue
		}
		if i+1 < len(s) && s[i+1] == '$' {
			i++
			continue
		}
		if i+1 >= len(s) {
			continue
		}
		if c := s[i+1]; c == '{' || c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
			end := i + 2
			for end < len(s) && (s[end] == '_' || (s[end] >= '0' && s[end] <= '9') || (s[end] >= 'A' && s[end] <= 'Z') || (s[end] >= 'a' && s[end] <= 'z')) {
				end++
			}
			out = append(out, s[i:end])
		}
	}
	return out
}

// With a user-specified service account the build's logs must go to a Cloud
// Storage bucket or a Cloud Logging bucket in the project, and the value that
// names the latter is CLOUD_LOGGING_ONLY. CLOUD_LOGGING is not a value of that
// enum at all, so the API rejects the build
// (cloud.google.com/build/docs/securing-builds/configure-user-specified-service-accounts,
// checked 2026-10-16).
func TestComputePreloadLogsWithAValueTheAPIHas(t *testing.T) {
	b, err := fs.ReadFile(FS, "gcp/modules/compute/preload.tf")
	if err != nil {
		t.Fatal(err)
	}
	tf := string(b)
	if !strings.Contains(tf, `options = { logging = "CLOUD_LOGGING_ONLY" }`) {
		t.Error("the build's logging option is not CLOUD_LOGGING_ONLY: a build run as a user-specified service account must log to Cloud Logging, and CLOUD_LOGGING is not a value of the enum")
	}
	if regexp.MustCompile(`logging\s*=\s*"CLOUD_LOGGING"`).MatchString(tf) {
		t.Error("the build's logging option is CLOUD_LOGGING, which the Cloud Build API does not have")
	}
}

// The scheduled call and the build it creates are the same account: Cloud
// Scheduler calls the Cloud Build API with an OAuth token minted from the
// preload account (preload.tf), and the build it creates names that account as
// its serviceAccount. Google's note on that case is that the account "must
// still have the iam.serviceAccounts.actAs permission"
// (cloud.google.com/build/docs/cloud-build-service-account, checked
// 2026-10-16), and a service account does not hold actAs on itself by default:
// without this binding both the weekly rebuild and the first build the stage
// starts fail with PERMISSION_DENIED before any step runs.
func TestComputeThePreloadAccountActsAsItself(t *testing.T) {
	found := 0
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_service_account_iam_member") {
			if path != "gcp/modules/compute/iam.tf" {
				continue
			}
			if !hasAttr(blk.body, "member", "google_service_account.preload.member") {
				continue
			}
			// Both sides name the preload account: the run accounts' binding
			// has the same member and a run account as its target, so it is
			// not this one.
			if !hasAttr(blk.body, "service_account_id", "google_service_account.preload.name") {
				continue
			}
			found++
			if blk.name != "google_service_account_iam_member.preload_self_user" ||
				!hasAttr(blk.body, "role", `"roles/iam.serviceAccountUser"`) {
				t.Errorf("%s: %s must be actAs on the preload account, held by the preload account", path, blk.name)
			}
		}
	})
	if found != 1 {
		t.Errorf("found %d self-actAs bindings on the preload account, want 1", found)
	}
}

// A run's VM is a Docker HOST: its container talks to the host's daemon over
// the socket, and the host has the run's secrets in its environment. The
// installation's network is therefore not a boundary, and a default network
// arrives with default-allow-internal (priority 65534, 10.128.0.0/9, all
// protocols): without this rule any VM in the project could open every port on
// a run's VM. The rule matches first, and it is targeted by the run accounts
// themselves -- a network tag would have to be written by the launcher
// (Task 7), and a rule that silently matches nothing is worse than no rule.
func TestComputeRunVMsTakeNoIngress(t *testing.T) {
	rules := 0
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_compute_firewall") {
			if path != "gcp/modules/compute/network.tf" {
				continue
			}
			rules++
			if !hasAttr(blk.body, "direction", `"INGRESS"`) || !hasAttr(blk.body, "network", "var.network") {
				t.Errorf("%s: %s must be an ingress rule on the network the runs are placed on", path, blk.name)
			}
			if !hasAttr(blk.body, "target_service_accounts", `[for a in var.run_accounts : trimprefix(a, "serviceAccount:")]`) {
				t.Errorf("%s: %s must target the run accounts themselves", path, blk.name)
			}
			if !strings.Contains(blk.body, "deny {") || !strings.Contains(blk.body, `protocol = "all"`) {
				t.Errorf("%s: %s must deny every protocol, not just ssh", path, blk.name)
			}
			// Every source, not the network's internal range: a deny wins
			// over an allow of a higher priority number, and this rule is
			// what stops a project-level allow (default-allow-ssh, or one a
			// launcher added) reaching a run's VM. Narrowing the source
			// ranges to 10.128.0.0/9 is the fallback the module's comment
			// reserves for 57b-1's answer, and it is a change of the §3.2
			// control: it must be made here, in the open, and in the tftest's
			// TestTheRunVMsTakeNoIngress with it.
			if !hasAttr(blk.body, "source_ranges", `["0.0.0.0/0"]`) {
				t.Errorf("%s: %s must deny ingress from every source, not from a range of them", path, blk.name)
			}
			// A lower number wins, and default-allow-internal is 65534.
			m := regexp.MustCompile(`(?m)^\s*priority\s*=\s*([0-9]+)\s*$`).FindStringSubmatch(blk.body)
			if m == nil {
				t.Fatalf("%s: %s sets no priority, so it would be appended after the default rules", path, blk.name)
			}
			p, err := strconv.Atoi(m[1])
			if err != nil || p >= 65534 {
				t.Errorf("%s: %s has priority %s, which is not lower than default-allow-internal's 65534 and would therefore not win", path, blk.name, m[1])
			}
		}
	})
	if rules != 1 {
		t.Errorf("found %d firewall rules in the compute module, want 1 (the run VMs' deny-ingress)", rules)
	}
}

// The runs boot a FAMILY, and a rebuild adds a generation to it: the previous
// generation keeps serving until the new one exists, so no build ever leaves
// the installation without an image, and a job's reference never moves
// (cloud.google.com/compute/docs/images/image-families-best-practices, checked
// 2026-10-16). The script's own sweep deletes only what it must: images of its
// own prefix that are neither the generation it just made nor the newest of
// the family the runs boot.
func TestComputePreloadKeepsAFamilyAndSweepsGenerations(t *testing.T) {
	b, err := fs.ReadFile(FS, "gcp/modules/compute/preload.sh")
	if err != nil {
		t.Fatal(err)
	}
	sh := string(b)
	// The builder VM does not outlive the build, whatever ends it: the trap is
	// the backstop for an abort between the create and step 7.
	if !strings.Contains(sh, "trap cleanup EXIT") {
		t.Error("preload.sh sets no EXIT trap: an abort after the builder VM is created leaks the VM and its disk")
	}
	create := strings.Index(sh, "gcloud compute instances create")
	up := strings.Index(sh, `BUILDER_UP=yes`)
	if create < 0 || up < create {
		t.Error("preload.sh does not raise the flag the trap reads when it creates the builder VM")
	}
	// The sweep's rule: the newest of the family the runs boot, and the
	// generation this build just made, are never victims.
	for _, want := range []string{`-v keep="$NEW_IMAGE"`, `-v fam="$IMAGE_FAMILY"`, "gcloud compute images delete"} {
		if !strings.Contains(sh, want) {
			t.Errorf("the sweep does not name %q", want)
		}
	}
	sweep := regexp.MustCompile(`(?s)awk -F, -v keep=.*?print name\[i\]`).FindString(sh)
	if sweep == "" {
		t.Fatal("preload.sh has no sweep over the images it might replace")
	}
	if !strings.Contains(sweep, "name[i] == keep") || !strings.Contains(sweep, "family[i] == fam") {
		t.Error("the sweep does not keep the image it just created and the newest of the family")
	}
}

// The preload's pull is a run account's, so the image it pulls is one a run
// could pull: the pin's host, project and repository are the installation's
// own, and the module refuses a pin that disagrees with region, project or
// registry_repository rather than failing the build that pulls it.
func TestComputeBaseImageIsInTheInstallationsRegistry(t *testing.T) {
	b, err := fs.ReadFile(FS, "gcp/modules/compute/variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	blk := regexp.MustCompile(`(?s)variable "base_image" \{(.*?)\n\}`).FindStringSubmatch(string(b))
	if blk == nil {
		t.Fatal("the compute module does not declare base_image")
	}
	// The cross-check names the three variables the path has to agree with,
	// not a constant: a literal host or repository here would drift from the
	// root the same way.
	for _, want := range []string{"${var.region}-docker", "${var.project}", "${var.registry_repository}"} {
		if !strings.Contains(blk[1], want) {
			t.Errorf("the base_image validation does not check the image against %s", want)
		}
	}
}

// The signer's own IAM is the launchers' and operators' minter grant on the
// signer account, and nothing else: no role on the project names it, and no
// other service account IAM resource grants on it.
// Every grant on the runs' signer is the token-minter role: the two rows the
// account may carry — the people's, `local.people` behind LM11's switch, and
// the issuer's own (LM11; D3121) — and no project-level role reaches it at
// all. The people's row's own exclusions (a viewer is never among them, and
// neither is the signer itself) are asserted in
// roots/firebase/tests/firebase.tftest.hcl, where the plan can read them.
func TestSignerIAMIsMinterOnly(t *testing.T) {
	grants := 0
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_service_account_iam_member") {
			if !strings.Contains(blk.body, "google_service_account.signer") {
				continue
			}
			grants++
			if blk.name != "google_service_account_iam_member.minter" && blk.name != "google_service_account_iam_member.issuer_minter" {
				t.Errorf("%s: %s grants on the signer and is neither of its two rows: the people's minter (`local.people`) or the issuer's (LM11's issuer_minter, the credentials service's own account)", path, blk.name)
			}
			if sq := squash(blk.body); !strings.Contains(sq, "google_project_iam_custom_role.token_minter.name") && !strings.Contains(sq, `role = "projects/${var.project}/roles/fugaroTokenMinter"`) {
				t.Errorf("%s: %s grants on the signer something other than the minter role", path, blk.name)
			}
		}
		for _, blk := range resourceBlocks(t, path, b, "google_project_iam_member") {
			if strings.Contains(blk.body, "google_service_account.signer") {
				t.Errorf("%s: %s grants a project role to the signer", path, blk.name)
			}
		}
	})
	if grants != 2 {
		t.Errorf("want two grants on the signer (the people's minter and the issuer's), got %d", grants)
	}
}

// TestIssuerMinterIsOneSpelling holds the issuer's row on the runs' signer
// (launcher-does-not-mint plan task LM11; D3121, F7) to the facts it is made
// of: the account this module creates as that signer, the role the file
// declares for it, the member the installation hands over, and the switch
// that names the row into existence.
//
// Why the row is spelled out, and why that is not a smell to remove. The two
// resources it is on are COMPUTED, so a row written with
// google_service_account.signer.name or
// google_project_iam_custom_role.token_minter.name reaches a plan as an
// unknown string — a principal and a role no review screen can read, and no
// table in the tree refuses that yet: the cover's fugaroTokenMinter cell
// admits people, the resident orchestrator and the mobile service, and the
// rule that names the account an issuer's row may be on is LM13's
// (issuerMinterGrant, beside mobileMinterGrant). That the shape matters more
// here than anywhere else is not in doubt — signJwt on an account IS that
// account, and the design's table says so (orchestrator.tf, section 4.3) — so
// this test is what holds the literals until that rule lands. The account is
// therefore spelled the one way this module creates it (the signer's own
// account_id, read back below) and the role is the literal the role's ID
// resolves to. One fact, one spelling; this test is what keeps the literal
// from drifting off the resources it stands for, and the failure it makes
// impossible is a row on an account or a role nothing creates, which IAM
// accepts and the first launch through the issuer then fails on.
//
// Mutation (verified, run and restored): renaming the signer's account_id
// fails here; so does dropping the count (an installation with no issuer
// named would plan a row for a member that does not exist).
func TestIssuerMinterIsOneSpelling(t *testing.T) {
	const path = "gcp/modules/firebase/iam.tf"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	signer := ""
	for _, blk := range resourceBlocks(t, path, b, "google_service_account") {
		if blk.name == "google_service_account.signer" {
			signer = blk.body
		}
	}
	if signer == "" {
		t.Fatalf("%s declares no google_service_account.signer: it is the runs' token signer, and the row below is the one identity that mints a run's token through it (D3121)", path)
	}
	accountID := firstAttr(signer, "account_id")
	if accountID != "var.names.signer_account_id" {
		t.Errorf("%s: the runs' signer's account_id is %s, want var.names.signer_account_id: internal/infra writes that variable, and the issuer's row below is required to spell the same expression — a signer renamed in one place alone would leave the row on an account nothing creates", path, accountID)
	}
	role := ""
	for _, blk := range resourceBlocks(t, path, b, "google_project_iam_custom_role") {
		if blk.name == "google_project_iam_custom_role.token_minter" {
			role = firstAttr(blk.body, "role_id")
		}
	}
	if role != "var.names.minter_role_id" {
		t.Errorf("%s: google_project_iam_custom_role.token_minter declares role_id %s, want var.names.minter_role_id: the issuer's row names the role as a literal of this file, and this is the ID that literal stands for", path, role)
	}

	row := ""
	for _, blk := range resourceBlocks(t, path, b, "google_service_account_iam_member") {
		if blk.name == "google_service_account_iam_member.issuer_minter" {
			row = squash(blk.body)
		}
	}
	if row == "" {
		t.Fatalf("%s declares no google_service_account_iam_member.issuer_minter: without it the credentials service holds no way to sign a run's identity, which is what lets the people's row go (LM14)", path)
	}
	for _, want := range []string{
		`count = var.issuer_account == "" ? 0 : 1`,
		`service_account_id = "projects/${var.project}/serviceAccounts/${` + accountID + `}@${var.project}.iam.gserviceaccount.com"`,
		`role = "projects/${var.project}/roles/fugaroTokenMinter"`,
		`member = "serviceAccount:${var.issuer_account}"`,
	} {
		if !strings.Contains(row, want) {
			t.Errorf("%s: the issuer's row on the runs' signer does not hold %q:\n%s", path, want, row)
		}
	}
	// The literal `fugaroTokenMinter` is the ID the custom role above is
	// declared with, one fact the two attributes spell apart: role_id is the
	// variable internal/infra writes (MinterRoleID) and the row is the literal
	// that variable resolves to, exactly as the devices' row spells it. What
	// holds the ID itself to a role the modules create is
	// TestIAMResourcesUseKnownExpressions (tf.FugaroRoles), and the spells
	// named here are the ones a rename in one place alone would break.
	if strings.Contains(row, "condition") {
		t.Errorf("%s: the issuer's row carries a condition. iam.serviceAccounts.signJwt cannot be limited to a claim set, and a condition here would read as one that could:\n%s", path, row)
	}
	if !strings.Contains(row, "depends_on = [google_service_account.signer, google_project_iam_custom_role.token_minter]") {
		t.Errorf("%s: the issuer's row names the signer and the role by strings, so it must wait for both: without the edge Terraform applies the grant and the account in parallel, and the first update carrying it fails with notFound (TestStringNamedResourcesAreWaitedFor's incident):\n%s", path, row)
	}
}

// TestPeopleMinterIsBehindTheSwitch (launcher-does-not-mint plan task LM11;
// D3121): the row that lets a launcher or an operator sign a run's identity is
// behind one switch, the switch is ON at its default, and both the switch and
// the issuer's account reach the module from the root — an input the root
// drops is a switch nothing can turn and a row nobody can enable, which no
// root run can see (a run's assertions cannot reach into a child module, the
// same reason TestFirebaseRootPassesTheWorkspacePinToTheModule exists).
//
// Why the default is the load-bearing half: with it off, the first `fugaro
// update` carrying this change would remove every launcher's and every
// operator's way to mint while the issuer's row is not yet in the installation
// — every launch of an installation that had not been told to update would
// fail. The switch is what makes the row's removal a step the update takes in
// the one plan that has the issuer answering (LM14, R8), and not a
// consequence of taking the release.
func TestPeopleMinterIsBehindTheSwitch(t *testing.T) {
	const path = "gcp/modules/firebase/iam.tf"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	row := ""
	for _, blk := range resourceBlocks(t, path, b, "google_service_account_iam_member") {
		if blk.name == "google_service_account_iam_member.minter" {
			row = squash(blk.body)
		}
	}
	if row == "" {
		t.Fatalf("%s declares no google_service_account_iam_member.minter: it is the people's row this switch gates", path)
	}
	if !strings.Contains(row, "for_each = var.people_minter ? local.people : toset([])") {
		t.Errorf("%s: the people's minter is not gated by var.people_minter, so `fugaro update` has no switch to turn off in the plan that moves the grant (LM14):\n%s", path, row)
	}

	vb, err := os.ReadFile("gcp/modules/firebase/variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	vars := stripComments(string(vb))
	if !regexp.MustCompile(`(?s)variable\s+"people_minter"\s*\{[^}]*default\s*=\s*true`).MatchString(vars) {
		t.Error("gcp/modules/firebase/variables.tf does not declare people_minter with default = true: a switch that is off at its default removes the people's row the moment the release carrying it is taken, before the issuer answers")
	}
	if !regexp.MustCompile(`(?s)variable\s+"people_minter"\s*\{[^}]*nullable\s*=\s*false`).MatchString(vars) {
		t.Error("gcp/modules/firebase/variables.tf does not hold people_minter non-nullable: a null would make the ternary above an error at plan time rather than a switch")
	}
	if !regexp.MustCompile(`(?s)variable\s+"issuer_account"\s*\{[^}]*default\s*=\s*""`).MatchString(vars) {
		t.Error("gcp/modules/firebase/variables.tf does not default issuer_account to empty: with any other default the first update carrying this change plans a row for an account nobody named")
	}

	// The root's half: both variables declared, both passed to the module.
	rvb, err := os.ReadFile("gcp/roots/firebase/variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	rvars := stripComments(string(rvb))
	for _, name := range []string{"issuer_account", "people_minter"} {
		if !regexp.MustCompile(`(?m)^variable\s+"` + name + `"\s*\{`).MatchString(rvars) {
			t.Errorf("gcp/roots/firebase/variables.tf does not declare %s, which roots/firebase/main.tf passes to the module", name)
		}
	}
	rm, err := os.ReadFile("gcp/roots/firebase/main.tf")
	if err != nil {
		t.Fatal(err)
	}
	body, ok := moduleBody("gcp/roots/firebase/main.tf", stripComments(string(rm)), "firebase")
	if !ok {
		t.Fatal("gcp/roots/firebase/main.tf: no module \"firebase\" block")
	}
	for _, pass := range []string{"issuer_account = var.issuer_account", "people_minter = var.people_minter"} {
		if !strings.Contains(squash(body), pass) {
			t.Errorf("gcp/roots/firebase/main.tf: the module \"firebase\" block does not pass %q: the root's own variables would be inputs nothing reads", strings.SplitN(pass, "=", 2)[0])
		}
	}
}

// The history account's project roles are the installation's narrow Cloud Run
// role plus, on the Firebase project, exactly the four the sweep and the
// rollover need. In one project these are the only grants a Fugaro service
// account holds on the backend.
func TestHistoryAccountBackendRolesAreExactly(t *testing.T) {
	want := []string{"roles/datastore.user", "roles/firebaseauth.admin", "roles/firebasedatabase.admin", "roles/serviceusage.serviceUsageConsumer"}
	var got []string
	walk(t, func(path string, b []byte) {
		if !strings.HasPrefix(path, "gcp/modules/firebase/") {
			return
		}
		for _, blk := range resourceBlocks(t, path, b, "google_project_iam_member") {
			if strings.Contains(blk.body, "var.history_account") {
				ms := quotedRoleRE.FindAllStringSubmatch(blk.body, -1)
				if len(ms) != 1 {
					t.Errorf("%s: %s grants the history account %d literal roles, want exactly 1", path, blk.name, len(ms))
					continue
				}
				got = append(got, ms[0][1])
			}
		}
	})
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("the history account holds %v on the Firebase project, want %v", got, want)
	}
}

// Two roots apply to one project in the same-project layout, and they must
// never own one address twice: the only resource types both could create are
// project services, and the Firebase module takes the shared ones out through
// skip_apis. Every other project-scoped singleton has a name of its own in
// each root (the Go side pins the names).
func TestFirebaseModuleSkipsSharedAPIs(t *testing.T) {
	b, err := fs.ReadFile(FS, "gcp/modules/firebase/apis.tf")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "setsubtract(local.apis, var.skip_apis)") {
		t.Error("the Firebase module does not subtract skip_apis from the APIs it enables")
	}
	for _, p := range []string{"gcp/modules/firebase/variables.tf", "gcp/roots/firebase/variables.tf"} {
		v, err := fs.ReadFile(FS, p)
		if err != nil || !strings.Contains(string(v), `variable "skip_apis"`) {
			t.Errorf("%s declares no skip_apis: %v", p, err)
		}
	}
}

// preloadFixture runs preload.sh against a fake gcloud and returns what the
// script printed, whether it exited cleanly, and every gcloud call it made.
//
// The fake answers the API the way the real one does and records the calls, so
// the script's DECISIONS run for real: its csv parsing, its comparison of the
// release the API reports against the one the family is on, its awk sweep, and
// its EXIT trap. The alternative -- asserting on the script's text -- cannot
// see the bug this exists for: a `read` without IFS split the comma-joined csv
// line into one variable, so every existing image looked like one that is not
// fugaro=managed and the build refused to touch it.
func preloadFixture(t *testing.T, env map[string]string) (out string, err error, calls []string) {
	t.Helper()
	script, err := fs.ReadFile(FS, "gcp/modules/compute/preload.sh")
	if err != nil {
		t.Fatal(err)
	}
	// preload.sh reads the API's timestamps with `date -d`, which is GNU: it
	// runs in Cloud Build's Debian image, and this test needs the same of its
	// own host to say anything.
	if exec.Command("date", "-u", "-d", "2020-01-01T00:00:00Z", "+%s").Run() != nil {
		t.Skip("no GNU date: preload.sh parses the API's creation timestamps with `date -d`")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash: preload.sh is a bash script")
	}
	dir := t.TempDir()
	sh := filepath.Join(dir, "preload.sh")
	if err := os.WriteFile(sh, script, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	callLog := filepath.Join(dir, "calls")
	if err := os.WriteFile(callLog, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	created := filepath.Join(dir, "created")
	if err := os.WriteFile(filepath.Join(bin, "gcloud"), []byte(fakeGcloud), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", sh)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"CALLS="+callLog,
		"CREATED="+created,
		// The preload's own inputs, as the module passes them (preload.tf).
		"PROJECT=proj-1234",
		"ZONE=us-east5-a",
		"IMAGE_FAMILY=fugaro-preload-a0b6aca0",
		"IMAGE_PREFIX=fugaro-preload",
		"BASE_IMAGE=us-east5-docker.pkg.dev/proj-1234/fugaro-ghcr/acme/fugaro-base:1.2.3",
		"BASE_PROJECT=batch-custom-image",
		"BASE_FAMILY=batch-cos-stable-official",
		"BASE_RELEASE=batch-cos-stable-official-2026-10-01-00-00-00",
		"REGISTRY_HOST=us-east5-docker.pkg.dev",
		"RUN_ACCOUNT=fugaro-acme-web@proj-1234.iam.gserviceaccount.com",
		"MACHINE_TYPE=e2-medium",
		"NETWORK=projects/proj-1234/global/networks/default",
		"SUBNETWORK=projects/proj-1234/regions/us-east5/subnetworks/default",
		"REFRESH_DAYS=30",
		// The socket gid's label, as the build's substitution carries it
		// (preload.tf). preload.sh refuses to run without it.
		"SOCKET_GID_LABEL=socket-gid",
	)
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	b, err := cmd.CombinedOutput()
	raw, rerr := os.ReadFile(callLog)
	if rerr != nil {
		t.Fatal(rerr)
	}
	for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if l != "" {
			calls = append(calls, l)
		}
	}
	return string(b), err, calls
}

// fakeGcloud is the API the script talks to, as far as it talks to one: the two
// families, the instance calls, and the image calls. Every call is logged
// first, so a test can assert on their order as well as their set.
const fakeGcloud = `#!/bin/bash
printf '%s\n' "$*" >> "$CALLS"
args="$*"
case "$args" in
  *"images describe-from-family $BASE_FAMILY "*) printf '%s\n' "$BASE_RELEASE"; exit 0;;
esac
case "$args" in
  *"images describe-from-family "*)
      case "$args" in
        *"--format="*) printf '%s\n' "$IMAGE_ROW";;
      esac
      exit 0;;
  *"instances describe "*)
      # A leftover builder VM from an interrupted build, when the test names
      # one: its fugaro label is LEFTOVER_LABEL.
      [ -n "$LEFTOVER" ] || exit 1
      case "$args" in
        *"--format="*) printf '%s\n' "$LEFTOVER_LABEL";;
      esac
      exit 0;;
  *"instances create "*) exit 0;;
  *"instances get-serial-port-output "*)
      # The builder VM's serial output, as its startup script writes it: the
      # gid it read off its own socket, then the marker the build waits for.
      # NO_SOCKET_GID drops the first line, which is a build whose VM never
      # printed a gid. SERIAL_CRLF ends the lines the way the real serial
      # console does (a tty, so CRLF), which is the shape the gid parse has to
      # survive -- see the carriage-return case in the rebuild test.
      crlf=""
      if [ -n "$SERIAL_CRLF" ]; then crlf="$(printf '\r')"; fi
      if [ -z "$NO_SOCKET_GID" ]; then printf '%s%s\n' "${SOCKET_GID_LINE:-fugaro-preload-socket-gid=998}" "$crlf"; fi
      printf '%s%s\n' "$MARKER" "$crlf"; exit 0;;
  *"instances stop "*) exit 0;;
  *"instances delete "*)
      # A delete that will not go: step 7 tolerates it, and the flag it reads
      # is what decides whether the trap tries once more.
      if [ -n "$FAIL_INSTANCE_DELETE" ]; then printf 'the delete failed\n' >&2; exit 1; fi
      exit 0;;
  *"images create "*)
      if [ -n "$FAIL_CREATE" ]; then printf 'the create failed\n' >&2; exit 1; fi
      name="$(printf '%s\n' "$args" | awk '{print $4}')"
      printf '%s,%s\n' "$name" "$IMAGE_FAMILY" >> "$CREATED"
      exit 0;;
  *"images delete "*) exit 0;;
  *"images list "*)
      # The ownership filter is the SERVER's: gcloud applies --filter, so an
      # image without fugaro=managed is simply not in the answer to a filtered
      # list. The fake applies it too, out of IMAGE_LIST_UNMANAGED -- what a
      # list WITHOUT that filter would hand back -- so a script that stopped
      # asking for managed-only is given foreign images, and sweeps them.
      printf '%s\n' "$IMAGE_LIST"
      case "$args" in
        *labels.fugaro=managed*) ;;
        *) printf '%s\n' "$IMAGE_LIST_UNMANAGED";;
      esac
      [ -f "$CREATED" ] && cat "$CREATED"
      exit 0;;
esac
printf 'unexpected gcloud call: %s\n' "$args" >&2
exit 9
`

// gcloudCalls returns the calls in calls that ran the subcommand sub (as in
// "images create"), as their fields.
func gcloudCalls(t *testing.T, calls []string, sub string) [][]string {
	t.Helper()
	var out [][]string
	for _, c := range calls {
		f := strings.Fields(c)
		if len(f) >= 3 && strings.Join(f[1:3], " ") == sub {
			out = append(out, f)
		}
	}
	return out
}

// staleRow and currentRow are the API's answers about the family's newest
// generation, as csv[no-heading]: name, the ownership label, the release it was
// built from, its creation stamp, and the socket gid the generation recorded.
// The release is the fixture's, and the stamps are computed here rather than by
// the host's date, so the age the script reads is the age this test means.
//
// The gid column is preloadSocketGID and never 412: 412 is what Check 57a-6
// measured on the COS image it used, and a gid written into this tree would be
// a guess about whatever boot image an installation runs
// (TestComputeModuleRecordsTheSocketGID refuses both numbers in the module's
// files). A row without it stands for a generation built before the label
// existed, which the build replaces rather than keeps.
func preloadRow(t *testing.T, release string, age time.Duration) string {
	t.Helper()
	return preloadRowOwned(t, "managed", release, age)
}

// preloadRowOwned is preloadRow with the ownership label spelled out, for the
// rows that are NOT this module's: an image someone else built, or one from
// before the label existed.
func preloadRowOwned(t *testing.T, owner, release string, age time.Duration) string {
	t.Helper()
	return preloadRowGID(t, owner, release, age, preloadSocketGID)
}

// preloadSocketGID is the gid the fake VM's socket reports, and the one a
// generation's label carries back: any positive integer but 412, which is the
// measurement's and not an installation's (see preloadRow).
const preloadSocketGID = "998"

// preloadRowGID is preloadRowOwned with the gid column spelled out, for a row
// that records none.
func preloadRowGID(t *testing.T, owner, release string, age time.Duration, gid string) string {
	t.Helper()
	now := time.Now().UTC()
	return fmt.Sprintf("%s-%s,%s,%s,%s,%s", "fugaro-preload-a0b6aca0",
		now.Add(-age).Format("20060102T150405"), owner, release, now.Add(-age).Format(time.RFC3339), gid)
}

// imageListCall is the one `gcloud compute images list` the sweep makes, as
// the shell logged it (gcloud's own field splitting is not the script's).
func imageListCall(t *testing.T, calls []string) string {
	t.Helper()
	var got []string
	for _, c := range calls {
		if strings.Contains(c, "compute images list") {
			got = append(got, c)
		}
	}
	if len(got) != 1 {
		t.Fatalf("the sweep listed images %d times, want once:\n%s", len(got), strings.Join(calls, "\n"))
	}
	return got[0]
}

// The preload's family holds generations, and what the scheduled rebuild does
// with them decides whether a run boots the image the pin asks for: a newest
// generation that is its own, built from the release the base family is on, and
// younger than the refresh window is left alone; anything else is replaced by a
// NEW generation in the same family, created before anything is deleted, with
// the builder VM deleted even when the build fails.
func TestComputePreloadShellDecidesAndReplaces(t *testing.T) {
	baseRelease := "batch-cos-stable-official-2026-10-01-00-00-00"

	t.Run("a current generation is left alone", func(t *testing.T) {
		out, err, calls := preloadFixture(t, map[string]string{
			"IMAGE_ROW":  preloadRow(t, baseRelease, 48*time.Hour),
			"IMAGE_LIST": "fugaro-preload-a0b6aca0-20200101T030000,fugaro-preload-a0b6aca0\n",
			"MARKER":     "fugaro-preload-built",
		})
		if err != nil {
			t.Fatalf("preload.sh exited %v, and it should have left the family alone:\n%s", err, out)
		}
		if !strings.Contains(out, "nothing to build") {
			t.Errorf("preload.sh did not report the generation as current:\n%s", out)
		}
		if strings.Contains(out, "refusing to touch it") {
			t.Errorf("preload.sh refused an image that is its own: the csv it read was not split into columns:\n%s", out)
		}
		if len(gcloudCalls(t, calls, "instances create")) != 0 || len(gcloudCalls(t, calls, "images create")) != 0 {
			t.Errorf("a current generation was rebuilt anyway:\n%s", strings.Join(calls, "\n"))
		}
	})

	t.Run("a stale generation is replaced in the same family", func(t *testing.T) {
		out, err, calls := preloadFixture(t, map[string]string{
			"IMAGE_ROW": preloadRow(t, "batch-cos-stable-official-2020-01-01-00-00-00", 200*24*time.Hour),
			// The old generation of the family the runs boot, a generation a
			// concurrent build left behind (newer than anything this build
			// makes, so only the keep-rule saves it), and the family of a pin
			// that has moved on.
			"IMAGE_LIST": "fugaro-preload-a0b6aca0-20200101T030000,fugaro-preload-a0b6aca0\n" +
				"fugaro-preload-a0b6aca0-20990101T000000,fugaro-preload-a0b6aca0\n" +
				"fugaro-preload-deadbeef-20200101T030000,fugaro-preload-deadbeef\n",
			"MARKER": "fugaro-preload-built",
		})
		if err != nil {
			t.Fatalf("preload.sh exited %v on a stale generation:\n%s", err, out)
		}
		created := gcloudCalls(t, calls, "images create")
		if len(created) != 1 || !strings.HasPrefix(created[0][3], "fugaro-preload-a0b6aca0-") {
			t.Fatalf("the rebuild made %d new generations, want 1 in the family the runs boot:\n%s", len(created), strings.Join(calls, "\n"))
		}
		if !strings.Contains(strings.Join(created[0], " "), "--family=fugaro-preload-a0b6aca0") {
			t.Errorf("the new generation does not join the family the runs boot: %s", strings.Join(created[0], " "))
		}
		// Created before anything is deleted: the family keeps serving if the
		// create failed.
		firstDelete := -1
		for i, c := range calls {
			if strings.Contains(c, "compute images delete") || strings.Contains(c, "compute instances delete") {
				firstDelete = i
				break
			}
		}
		createIdx := slices.IndexFunc(calls, func(c string) bool { return strings.Contains(c, "compute images create") })
		if createIdx < 0 || firstDelete < 0 || createIdx > firstDelete {
			t.Errorf("the new generation is created after something was deleted (create %d, first delete %d)", createIdx, firstDelete)
		}
		deleted := map[string]bool{}
		for _, d := range gcloudCalls(t, calls, "images delete") {
			deleted[d[3]] = true
		}
		if want := map[string]bool{
			"fugaro-preload-a0b6aca0-20200101T030000": true, // the previous generation
			"fugaro-preload-deadbeef-20200101T030000": true, // the family of a pin that has moved on
		}; !slices.Equal(slices.Sorted(maps.Keys(deleted)), slices.Sorted(maps.Keys(want))) {
			t.Errorf("the sweep deleted %v, want %v: it must never delete the newest of the family the runs boot or the generation it just made", slices.Sorted(maps.Keys(deleted)), slices.Sorted(maps.Keys(want)))
		}
		// And the builder VM goes, after the image it was imaged into exists.
		il := len(gcloudCalls(t, calls, "instances delete"))
		if il == 0 {
			t.Error("the rebuild left its builder VM behind")
		}
	})

	t.Run("a generation that records no socket gid is replaced", func(t *testing.T) {
		// Current by release and by age, and still replaced: an image built
		// before this label existed records no gid, and a run's `--group-add`
		// against it would be a guess. This is the half of "every rebuild
		// re-reads it" that a build deciding from the age alone would miss.
		out, err, calls := preloadFixture(t, map[string]string{
			"IMAGE_ROW":  preloadRowGID(t, "managed", baseRelease, 48*time.Hour, ""),
			"IMAGE_LIST": "fugaro-preload-a0b6aca0-20200101T030000,fugaro-preload-a0b6aca0\n",
			"MARKER":     "fugaro-preload-built",
		})
		if err != nil {
			t.Fatalf("preload.sh exited %v:\n%s", err, out)
		}
		if !strings.Contains(out, "records no socket-gid label") {
			t.Errorf("preload.sh did not say why a current generation is being replaced:\n%s", out)
		}
		created := gcloudCalls(t, calls, "images create")
		if len(created) != 1 {
			t.Fatalf("the rebuild made %d generations, want 1: an image with no recorded gid is not one to keep\n%s", len(created), strings.Join(calls, "\n"))
		}
		// And the generation it makes carries the gid the VM reported, under
		// the label the build was given.
		if !slices.Contains(created[0], "--labels=fugaro=managed,base-release="+baseRelease+",socket-gid="+preloadSocketGID) {
			t.Errorf("the new generation does not record the socket gid it read: %s", strings.Join(created[0], " "))
		}
	})

	t.Run("a builder VM that prints no gid makes no image", func(t *testing.T) {
		out, err, calls := preloadFixture(t, map[string]string{
			"IMAGE_ROW":     preloadRow(t, "batch-cos-stable-official-2020-01-01-00-00-00", 200*24*time.Hour),
			"IMAGE_LIST":    "",
			"MARKER":        "fugaro-preload-built",
			"NO_SOCKET_GID": "1",
		})
		if err == nil {
			t.Fatalf("preload.sh succeeded with no socket gid to record:\n%s", out)
		}
		if !strings.Contains(out, "printed no usable socket gid") {
			t.Errorf("the refusal was not reported:\n%s", out)
		}
		if c := gcloudCalls(t, calls, "images create"); len(c) != 0 {
			t.Errorf("an image was created with no gid recorded on it:\n%s", strings.Join(calls, "\n"))
		}
		// The family keeps serving the generation it has, and the builder VM
		// still goes: the build failed, and a failed build is not a leak.
		if d := gcloudCalls(t, calls, "instances delete"); len(d) == 0 {
			t.Errorf("the builder VM was left behind by a build that made no image:\n%s", strings.Join(calls, "\n"))
		}
	})

	t.Run("a gid line ending CRLF is still a gid", func(t *testing.T) {
		// The serial console is a tty: its lines end CRLF, so the marker
		// match's last line is "998\r", and a parse that does not strip the
		// carriage return reads that as "not a number" and refuses -- on a
		// real GCP build, every time, while a fixture printing LF stays green.
		// This is the fixture printing what the console prints.
		out, err, calls := preloadFixture(t, map[string]string{
			"IMAGE_ROW":   preloadRow(t, "batch-cos-stable-official-2020-01-01-00-00-00", 200*24*time.Hour),
			"IMAGE_LIST":  "",
			"MARKER":      "fugaro-preload-built",
			"SERIAL_CRLF": "1",
		})
		if err != nil {
			t.Fatalf("preload.sh exited %v on CRLF serial output:\n%s", err, out)
		}
		if strings.Contains(out, "no usable socket gid") {
			t.Errorf("preload.sh read the carriage return as part of the gid:\n%s", out)
		}
		created := gcloudCalls(t, calls, "images create")
		if len(created) != 1 {
			t.Fatalf("the rebuild made %d generations on CRLF serial output, want 1:\n%s", len(created), strings.Join(calls, "\n"))
		}
		if !slices.Contains(created[0], "--labels=fugaro=managed,base-release="+baseRelease+",socket-gid="+preloadSocketGID) {
			t.Errorf("the generation built from CRLF serial output does not record the gid: %s", strings.Join(created[0], " "))
		}
	})

	t.Run("a builder VM that prints a gid that is not one makes no image", func(t *testing.T) {
		for _, gid := range []string{"socket-gid: no such file", "0"} {
			out, err, calls := preloadFixture(t, map[string]string{
				"IMAGE_ROW":       preloadRow(t, "batch-cos-stable-official-2020-01-01-00-00-00", 200*24*time.Hour),
				"IMAGE_LIST":      "",
				"MARKER":          "fugaro-preload-built",
				"SOCKET_GID_LINE": "fugaro-preload-socket-gid=" + gid,
			})
			if err == nil {
				t.Fatalf("preload.sh accepted the socket gid %q:\n%s", gid, out)
			}
			if c := gcloudCalls(t, calls, "images create"); len(c) != 0 {
				t.Errorf("an image was created for the socket gid %q:\n%s", gid, strings.Join(calls, "\n"))
			}
		}
	})

	t.Run("the builder VM is created with no external address", func(t *testing.T) {
		out, err, calls := preloadFixture(t, map[string]string{
			"IMAGE_ROW":  preloadRow(t, "batch-cos-stable-official-2020-01-01-00-00-00", 200*24*time.Hour),
			"IMAGE_LIST": "",
			"MARKER":     "fugaro-preload-built",
		})
		if err != nil {
			t.Fatalf("preload.sh exited %v:\n%s", err, out)
		}
		created := gcloudCalls(t, calls, "instances create")
		if len(created) != 1 {
			t.Fatalf("the builder VM was created %d times, want 1:\n%s", len(created), strings.Join(calls, "\n"))
		}
		// The call gcloud received, not the script's text: the VM's egress is
		// the module's NAT, and an external address would be a second path
		// around it.
		for _, want := range []string{"--no-address", "--network=projects/proj-1234/global/networks/default",
			"--subnet=projects/proj-1234/regions/us-east5/subnetworks/default", "--labels=fugaro=managed"} {
			if !slices.Contains(created[0], want) {
				t.Errorf("the builder VM's create lacks %s: %s", want, strings.Join(created[0], " "))
			}
		}
	})

	t.Run("a leftover builder VM that is not ours is refused, not deleted", func(t *testing.T) {
		out, err, calls := preloadFixture(t, map[string]string{
			"IMAGE_ROW":      preloadRow(t, "batch-cos-stable-official-2020-01-01-00-00-00", 200*24*time.Hour),
			"IMAGE_LIST":     "",
			"MARKER":         "fugaro-preload-built",
			"LEFTOVER":       "1",
			"LEFTOVER_LABEL": "someone-else",
		})
		if err == nil {
			t.Fatalf("preload.sh went on beside a VM of its builder's name that is not fugaro=managed:\n%s", out)
		}
		if !strings.Contains(out, "is not fugaro=managed; refusing to touch it") {
			t.Errorf("the refusal was not reported:\n%s", out)
		}
		if d := gcloudCalls(t, calls, "instances delete"); len(d) != 0 {
			t.Errorf("a VM that is not fugaro=managed was deleted:\n%s", strings.Join(calls, "\n"))
		}
		if c := gcloudCalls(t, calls, "instances create"); len(c) != 0 {
			t.Errorf("a builder VM was created beside a foreign one:\n%s", strings.Join(calls, "\n"))
		}
	})

	t.Run("a leftover builder VM of ours is deleted before the new one", func(t *testing.T) {
		out, err, calls := preloadFixture(t, map[string]string{
			"IMAGE_ROW":      preloadRow(t, "batch-cos-stable-official-2020-01-01-00-00-00", 200*24*time.Hour),
			"IMAGE_LIST":     "",
			"MARKER":         "fugaro-preload-built",
			"LEFTOVER":       "1",
			"LEFTOVER_LABEL": "managed",
		})
		if err != nil {
			t.Fatalf("preload.sh exited %v:\n%s", err, out)
		}
		del := slices.IndexFunc(calls, func(c string) bool { return strings.Contains(c, "compute instances delete") })
		create := slices.IndexFunc(calls, func(c string) bool { return strings.Contains(c, "compute instances create") })
		if del < 0 || create < 0 || del > create {
			t.Errorf("the leftover builder was not deleted before the new one was created (delete %d, create %d):\n%s", del, create, strings.Join(calls, "\n"))
		}
	})

	t.Run("a failed build still deletes its builder VM", func(t *testing.T) {
		out, err, calls := preloadFixture(t, map[string]string{
			"IMAGE_ROW":   preloadRow(t, "batch-cos-stable-official-2020-01-01-00-00-00", 200*24*time.Hour),
			"IMAGE_LIST":  "",
			"MARKER":      "fugaro-preload-built",
			"FAIL_CREATE": "1",
		})
		if err == nil {
			t.Fatalf("preload.sh exited 0 although the image was never created:\n%s", out)
		}
		if len(gcloudCalls(t, calls, "instances create")) != 1 {
			t.Fatalf("the fixture did not reach the builder VM:\n%s", strings.Join(calls, "\n"))
		}
		// The trap is the backstop: the VM is deleted even though the script
		// aborted at the create, before its own step 7.
		if len(gcloudCalls(t, calls, "instances delete")) == 0 {
			t.Errorf("the build aborted and leaked its builder VM and its disk:\n%s", strings.Join(calls, "\n"))
		}
		if len(gcloudCalls(t, calls, "images delete")) != 0 {
			t.Errorf("a failed build deleted an image:\n%s", strings.Join(calls, "\n"))
		}
	})

	t.Run("a builder VM whose delete fails is tried once more by the trap", func(t *testing.T) {
		out, err, calls := preloadFixture(t, map[string]string{
			"IMAGE_ROW":            preloadRow(t, "batch-cos-stable-official-2020-01-01-00-00-00", 200*24*time.Hour),
			"IMAGE_LIST":           "",
			"MARKER":               "fugaro-preload-built",
			"FAIL_INSTANCE_DELETE": "1",
		})
		// The build itself is not failed by a VM that will not go: the image it
		// made exists and the sweep is not its business.
		if err != nil {
			t.Fatalf("preload.sh exited %v although the generation was created:\n%s", err, out)
		}
		if len(gcloudCalls(t, calls, "images create")) != 1 {
			t.Fatalf("the fixture did not reach the image create:\n%s", strings.Join(calls, "\n"))
		}
		if !strings.Contains(out, "could not be deleted; the trap tries once more") {
			t.Errorf("step 7 did not report the delete it lost:\n%s", out)
		}
		// Two: step 7's own attempt, and the trap's, which only runs because
		// step 7 left the flag raised. Clearing the flag unconditionally after
		// a failed delete leaks the VM and its disk to the next build's step 3.
		if got := len(gcloudCalls(t, calls, "instances delete")); got < 2 {
			t.Errorf("the failed delete was attempted %d time(s), want a second attempt by the EXIT trap:\n%s", got, strings.Join(calls, "\n"))
		}
		if !strings.Contains(out, "the build exited") {
			t.Errorf("the trap did not run for the builder VM it was told is still up:\n%s", out)
		}
	})

	// The two ways an image under this installation's own name prefix could
	// still not be the build's to touch. Both are the same rule -- delete only
	// what you created -- and neither is covered by the counts above: an
	// unmanaged image is refused before anything is built, and an unmanaged
	// image is never handed to the sweep to begin with.
	t.Run("the family's newest generation is refused when it is not fugaro=managed", func(t *testing.T) {
		out, err, calls := preloadFixture(t, map[string]string{
			// The family's newest, built by someone else -- no ownership
			// label -- and old enough that a build which never read the label
			// would replace it.
			"IMAGE_ROW":  preloadRowOwned(t, "not-fugaro", "batch-cos-stable-official-2020-01-01-00-00-00", 200*24*time.Hour),
			"IMAGE_LIST": "",
			"MARKER":     "fugaro-preload-built",
		})
		if err == nil {
			t.Fatalf("preload.sh exited 0 with a foreign image as the family's newest generation:\n%s", out)
		}
		if !strings.Contains(out, "refusing to touch it") {
			t.Errorf("the refusal was not reported:\n%s", out)
		}
		if n := len(gcloudCalls(t, calls, "instances create")) + len(gcloudCalls(t, calls, "images create")); n != 0 {
			t.Errorf("a build ran beside an image that is not this module's (%d create call(s)):\n%s", n, strings.Join(calls, "\n"))
		}
		if n := len(gcloudCalls(t, calls, "images delete")); n != 0 {
			t.Errorf("an image that is not this module's was deleted (%d delete call(s)):\n%s", n, strings.Join(calls, "\n"))
		}
	})

	t.Run("an image under the prefix that is not fugaro=managed is never swept", func(t *testing.T) {
		out, err, calls := preloadFixture(t, map[string]string{
			"IMAGE_ROW":  preloadRow(t, baseRelease, 48*time.Hour),
			"IMAGE_LIST": "",
			// What a list WITHOUT the ownership filter would return: an image
			// under this installation's prefix that this module did not make.
			// It is the sweep's worst case, because the name prefix alone
			// matches it and the sweep deletes everything it is handed that is
			// neither this build's generation nor the newest of the family.
			"IMAGE_LIST_UNMANAGED": "fugaro-preload-operator-20200101T030000,fugaro-preload-operator\n",
			"MARKER":               "fugaro-preload-built",
		})
		if err != nil {
			t.Fatalf("preload.sh exited %v:\n%s", err, out)
		}
		list := imageListCall(t, calls)
		for _, want := range []string{"--filter=labels.fugaro=managed", "name~^fugaro-preload-"} {
			if !strings.Contains(list, want) {
				t.Errorf("the sweep listed images with %q, which does not ask for %s: the answer to an unfiltered list is every image under the prefix, and the sweep deletes what it is handed:\n%s", list, want, list)
			}
		}
		for _, d := range gcloudCalls(t, calls, "images delete") {
			if strings.Contains(strings.Join(d, " "), "fugaro-preload-operator-") {
				t.Errorf("the sweep deleted an image this module did not create: %s", strings.Join(d, " "))
			}
		}
		if len(gcloudCalls(t, calls, "images delete")) != 0 {
			t.Errorf("a current generation's sweep deleted something:\n%s", strings.Join(calls, "\n"))
		}
	})
}

// allResourceBlocks returns every resource block in src, of any type.
func allResourceBlocks(t *testing.T, path string, src []byte) []block {
	t.Helper()
	code := stripComments(string(src))
	var out []block
	for _, m := range resourceHeader.FindAllStringSubmatchIndex(code, -1) {
		open := m[1] - 1
		end := matchBrace(code, open)
		typ := code[m[2]:m[3]]
		if end < 0 {
			t.Fatalf("%s: unbalanced braces in %s.%s", path, typ, code[m[4]:m[5]])
		}
		out = append(out, block{typ: typ, name: typ + "." + code[m[4]:m[5]], body: code[open+1 : end]})
	}
	return out
}

// TestLauncherConditionPreconditionMatchesGo pins the installation module's
// runs_launcher precondition to gcp.LauncherBucketCondition and its title:
// the launchers' write is widened to tokens/ (the budget token's move,
// docs/budget-token-channel/spec.md §7.2, D16) and to issues/ (the shared
// issue store, docs/troubleshoot-issue/reconciliation.md D1727) in the Go
// that writes the tfvars, the install guard and the plan cover, and in this
// precondition, and
// a change that moved one without the other would refuse every installation
// or, worse, let a different condition through. The precondition is rendered
// for a bucket and compared with Go's own strings.
func TestLauncherConditionPreconditionMatchesGo(t *testing.T) {
	const bucket = "fugaro-runs-proj-1234"
	b, err := os.ReadFile("gcp/modules/installation/iam.tf")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`condition\s*=\s*var\.launcher_bucket_condition\.title == "([^"]*)" && var\.launcher_bucket_condition\.expression == "((?:[^"\\]|\\.)*)"\n`).FindSubmatch(b)
	if m == nil {
		t.Fatal("no runs_launcher precondition of the expected shape in modules/installation/iam.tf")
	}
	title := string(m[1])
	expr := strings.ReplaceAll(strings.ReplaceAll(string(m[2]), `\"`, `"`), "${var.runs_bucket}", bucket)
	if title != gcp.LauncherBucketConditionTitle || expr != gcp.LauncherBucketCondition(bucket) {
		t.Fatalf("the precondition pins\n  %q / %q\nand Go writes\n  %q / %q", title, expr, gcp.LauncherBucketConditionTitle, gcp.LauncherBucketCondition(bucket))
	}
}

// TestJobTokenGrantIsReadOnlyOnTokens pins both job modules' job_tokens
// grants — the per-repository job's (modules/workflow, gcp.TokenBucketCondition)
// and the shared project job's (modules/project,
// gcp.ProjectTokenBucketCondition) — to objectViewer (no create, no delete: a
// peer run cannot remove or replace a queued run's token, D16), with a
// precondition on tokens/ of this runs bucket in one clause, and the jobs'
// objectUser grants never naming tokens/. The project module's grant is
// otherwise pinned only by the recorded installation golden plan, which a
// change to the module does not regenerate, so without this a role widened to
// objectUser there passed every test.
func TestJobTokenGrantIsReadOnlyOnTokens(t *testing.T) {
	for _, tc := range []struct{ file, variable string }{
		{"gcp/modules/workflow/sa.tf", "var.workflow"},
		{"gcp/modules/project/sa.tf", "var.job"},
	} {
		b, err := os.ReadFile(tc.file)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		i := strings.Index(src, `resource "google_storage_bucket_iam_member" "job_tokens" {`)
		if i < 0 {
			t.Errorf("no job_tokens grant in %s", tc.file)
			continue
		}
		block := src[i:]
		block = block[:strings.Index(block, "\n}\n")]
		if !strings.Contains(block, `role   = "roles/storage.objectViewer"`) {
			t.Errorf("%s: the job's tokens/ grant is not objectViewer:\n%s", tc.file, block)
		}
		if !strings.Contains(block, `objects/`+gcp.TokenBucketPrefix+`/")`) || !strings.Contains(block, `!strcontains(`+tc.variable+`.token_condition.expression, "||")`) {
			t.Errorf("%s: the job's tokens/ grant has no precondition on one tokens/ clause:\n%s", tc.file, block)
		}
	}
	if strings.Contains(gcp.BucketCondition("b", gcp.JobBucketPrefixes, "s"), "/"+gcp.TokenBucketPrefix+"/") {
		t.Error("the job's objectUser condition reaches tokens/")
	}
	if strings.Contains(gcp.ProjectBucketCondition("b", gcp.JobBucketPrefixes), "/"+gcp.TokenBucketPrefix+"/") {
		t.Error("the project job's objectUser condition reaches tokens/")
	}
}

// TestProjectJobSecretGrantFollowsTheMount pins the one property that makes a
// project job's account axis a credential boundary rather than a label: the
// module grants secretmanager.secretAccessor on each secret the job's *own*
// secret_env names, to that job's own account, at the secret level — one
// member per (job, mounted secret), never a project-wide role, never another
// job's secret — and the container mounts exactly those entries through
// secret_key_ref (design project-named-oauth-tokens §4.3 and D2, plan task 2).
//
// The grant and the mount are one list, which is what makes the credentials
// service a clean swap (§4.6): removing an account's one secret_env entry
// removes its member with it and moves nothing else — not the job's name, not
// its account, not its profile.
//
// Since B5.7 the list is one step removed from var.job.secret_env on both
// sides: each side reads its own local (local.job_secret_names here,
// local.job_mounts in job.tf), and both locals are the same comprehension over
// var.job.secret_env — every entry except a model credential a profile the
// service serves gives up — so the two still describe one set and cannot drift
// apart. That derivation and the class list it reads are pinned where they live
// (TestSharedJobServedClassesMatchTheModule): this test is the pair of
// for_eaches, and a side that read anything else — a literal, var.secrets,
// another variable, or the other local's shape — is the failure it is here for.
//
// Mutation (run, restore): iterate anything but the local in either for_each, or
// give one side its own comprehension of var.job.secret_env — the member and
// the mount then describe different secrets, and this fails.
func TestProjectJobSecretGrantFollowsTheMount(t *testing.T) {
	path := "gcp/modules/project/sa.tf"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	blocks := resourceBlocks(t, path, b, "google_secret_manager_secret_iam_member")
	if len(blocks) != 1 {
		t.Fatalf("%s has %d secretAccessor resources, want the one the project job's mounts drive", path, len(blocks))
	}
	body := blocks[0].body
	for _, want := range []string{
		// One member per secret this job mounts, and none for a secret it
		// does not: the list is the job's own secret_env less the served
		// class, not the installation's secrets and not another job's.
		"for_each = local.job_secret_names",
		// The secret's own ID, at the secret level: never the project.
		"secret_id = var.secrets[each.value]",
		"role      = \"roles/secretmanager.secretAccessor\"",
		// The job's own account and no other member, ever.
		"member    = google_service_account.job.member",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("%s: google_secret_manager_secret_iam_member.job does not hold %q:\n%s", path, want, body)
		}
	}
	if strings.Contains(body, "var.project_number") || strings.Contains(body, `"allUsers"`) || strings.Contains(body, `"allAuthenticatedUsers"`) {
		t.Errorf("%s: the job's secret grant names something wider than the job's own account:\n%s", path, body)
	}

	// And the container mounts each of those entries, as a secret_key_ref to
	// the same container: the mount is the carrier, so a secret_env entry the
	// job does not mount would be a grant with no reader, and a mount with no
	// entry would be a variable the job's account cannot read.
	jobPath := "gcp/modules/project/job.tf"
	jb, err := os.ReadFile(jobPath)
	if err != nil {
		t.Fatal(err)
	}
	jobs := resourceBlocks(t, jobPath, jb, "google_cloud_run_v2_job")
	if len(jobs) != 1 {
		t.Fatalf("%s has %d jobs, want the one shared project job", jobPath, len(jobs))
	}
	for _, want := range []string{
		"for_each = local.job_mounts",
		"secret  = var.secrets[env.value]",
		`version = "latest"`,
	} {
		if !strings.Contains(jobs[0].body, want) {
			t.Errorf("%s: the job's container does not mount its secret_env through %q:\n%s", jobPath, want, jobs[0].body)
		}
	}
	// The values never travel in the plain environment: every secret the job
	// mounts is a value_source, and the plain env is the profile's own.
	if strings.Contains(jobs[0].body, "value = var.secrets") {
		t.Errorf("%s: a secret's value is written into the job's plain environment", jobPath)
	}
}

// TestTheProfileJobHoldsNothingAndProtectsItself pins the module the job
// model's jobs are made of (J2b, spec items 2, 5 and 6) to the promises the
// plan states: one Cloud Run job per (profile, catalog entry), on the one
// account the installation root creates, holding nothing at all and protected
// from deletion.
//
// Holding nothing is the whole of what a profile job is (F18): a run claims
// its identity before it reads anything, so there is no secret mount, no forge
// credential and no environment beyond the installation's own — and no account
// and no grant of the module's own either, which is why the module declares
// exactly one resource. Deletion protection is what keeps the two paths to a
// dropped (profile, entry) from disagreeing: the retirement reads it out of
// the job's state row and state-removes only a protected job
// (internal/infra/retire.go's Removals), so a module writing `false` would
// leave the ordinary apply deleting a job this run's retirement set does not
// cover. The three labels are the marks the retirement's own API delete checks
// before it deletes a live job.
//
// Mutation (run, restore): set deletion_protection = false, or add a
// secret_key_ref mount — caught here, and the golden plan of this module, which
// describes the same job from the deployed side, is J2c's to regenerate.
func TestTheProfileJobHoldsNothingAndProtectsItself(t *testing.T) {
	files, err := fs.Glob(FS, "gcp/modules/profilejob/*.tf")
	if err != nil {
		t.Fatal(err)
	}
	var all []block
	for _, f := range files {
		b, err := fs.ReadFile(FS, f)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, allResourceBlocks(t, f, b)...)
	}
	if len(all) != 1 || all[0].typ != "google_cloud_run_v2_job" {
		t.Fatalf("the module declares %d resources (%v), want the job alone: the account every profile job runs as is the installation root's (J2a), and a job holds no grant of its own", len(all), blockNames(all))
	}

	const path = "gcp/modules/profilejob/job.tf"
	b, err := fs.ReadFile(FS, path)
	if err != nil {
		t.Fatal(err)
	}
	jobs := resourceBlocks(t, path, b, "google_cloud_run_v2_job")
	if len(jobs) != 1 || jobs[0].name != "google_cloud_run_v2_job.this" {
		t.Fatalf("%s declares %d google_cloud_run_v2_job blocks (%v), want the module's one", path, len(jobs), blockNames(jobs))
	}
	job := jobs[0]
	for _, want := range [][2]string{
		{"deletion_protection", "true"},
		// The one account, read off the root's own resource: a job with no
		// service account runs as the project's default Compute account.
		{"service_account", "var.service_account"},
		// A run is never retried behind the launcher's back, and the job's
		// timeout is Cloud Run's maximum because the run's own is written on
		// the execution at launch (spec item 6).
		{"max_retries", "0"},
		{"timeout", `"${var.job.task_timeout_s}s"`},
		{"fugaro", `"managed"`},
		{"fugaro_profile", "var.job.profile"},
		{"fugaro_entry", "var.job.entry"},
	} {
		if !hasAttr(job.body, want[0], want[1]) {
			t.Errorf("%s: %s does not set %s = %s", path, job.name, want[0], want[1])
		}
	}
	// Nothing is mounted and nothing is handed in: no secret, no forge
	// credential, no redaction list, and the plain environment is the
	// installation's own and nothing else (items 2 and 5).
	for _, forbidden := range []string{"secret_key_ref", "secret_env", "value_source", "var.secrets"} {
		if strings.Contains(job.body, forbidden) {
			t.Errorf("%s: the job carries %q, and a profile job holds nothing: a run claims its identity before it reads anything (F18)", path, forbidden)
		}
	}
	if got := nestedBlocks(job.body, "env"); len(got) != 0 {
		t.Errorf("%s: the job declares %d plain env blocks, want none: its whole environment is var.job.env, which internal/infra composes", path, len(got))
	}
	if got := dynamicBlocks(job.body, "env"); len(got) != 1 || !strings.Contains(got[0], "for_each = var.job.env") {
		t.Errorf("%s: the job's environment is not var.job.env alone (%d dynamic env blocks): a second source would be an entry of the module's own", path, len(got))
	}
}

// TestProjectJobAccountGetsTheInvokerGrant is B5.2's Terraform half, and it is
// the same grant modules/workflow/sa.tf makes for a repository's own job: the
// job account's roles/run.invoker on the installation's credentials service,
// one member, no condition, and the resource behind the job's own switch
// (var.job.credentials_service, null for a profile the service does not serve).
// The grant alone moves nothing else about the job — the mounts a profile the
// switch holds off keeps are pinned by the tftest's own run and by
// internal/infra's TestEmptySharedJobListChangesNothing — and the model mounts
// a profile the service serves gives up left with B5.7's own flip, which is
// TestFilledSharedJobListDropsTheModelMounts and the tftest run beside it.
//
// The switch reaches this module through ONE object attribute, so the two
// documents that carry the object — the module's variable and both maps of the
// installation root — have to admit it, or the whole plan is refused with
// "unsupported attribute" the first time internal/infra writes one: that pair
// is asserted here rather than left to the tftest, which spells the variable
// itself and would notice nothing.
//
// Mutation (run, restore): drop the `== null ? 0 : 1` from the count — every
// project job of every installation gets an invoker grant on a service some of
// them are not admitted by, and a plan for a project with no service at all
// fails on a null attribute.
func TestProjectJobAccountGetsTheInvokerGrant(t *testing.T) {
	path := "gcp/modules/project/sa.tf"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	blocks := resourceBlocks(t, path, b, "google_cloud_run_v2_service_iam_member")
	if len(blocks) != 1 {
		t.Fatalf("%s has %d service-invoker resources, want the one the profile's switch drives", path, len(blocks))
	}
	body := blocks[0].body
	for _, want := range []string{
		// Null is the switch's own answer on this side, and the whole of it.
		"count = local.credentials_grant == null ? 0 : 1",
		// The service's own name and the region it runs in: the two values
		// internal/infra writes (infra.CredentialsServiceName and the
		// installation's region), and never a URL.
		"location = local.credentials_grant.region",
		"name     = local.credentials_grant.name",
		`role     = "roles/run.invoker"`,
		// The job's own account and no other member, ever.
		"member   = google_service_account.job.member",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("%s: google_cloud_run_v2_service_iam_member.credentials does not hold %q:\n%s", path, want, body)
		}
	}
	if strings.Contains(body, `"allUsers"`) || strings.Contains(body, `"allAuthenticatedUsers"`) || strings.Contains(body, "**:") {
		t.Errorf("%s: the invoker grant names something wider than the job's own account:\n%s", path, body)
	}
	// No IAM condition and no second resource: the grant is the front door the
	// service admits a shared caller at, and the service's own class check is
	// the fence behind it (B5.1, G21) — a condition here would be a second
	// place for the reach to be wrong.
	if strings.Contains(body, "condition {") || strings.Contains(body, "condition =") {
		t.Errorf("%s: the invoker grant carries a condition, want none: the service's own name is what it reaches:\n%s", path, body)
	}

	// The object attribute, in the module and in both maps of the root: one
	// document short of the three and the plan refuses the tfvars.
	optionalObject := regexp.MustCompile(`(?m)^\s*credentials_service\s*=\s*optional\(object\(\{`)
	for _, tc := range []struct {
		file string
		vars []string
	}{
		{"gcp/modules/project/variables.tf", []string{`variable "job"`}},
		{"gcp/roots/installation/variables.tf", []string{`variable "project_jobs"`, `variable "project_review_jobs"`}},
	} {
		src, err := os.ReadFile(tc.file)
		if err != nil {
			t.Fatal(err)
		}
		code := stripComments(string(src))
		for _, name := range tc.vars {
			head := name + " {"
			i := strings.Index(code, head)
			if i < 0 {
				t.Fatalf("%s holds no %s block", tc.file, name)
			}
			open := i + len(head) - 1
			end := matchBrace(code, open)
			if end < 0 {
				t.Fatalf("%s: unbalanced braces in %s", tc.file, name)
			}
			decl := code[open+1 : end]
			if !optionalObject.MatchString(decl) {
				t.Errorf("%s: %s does not declare credentials_service = optional(object({...})), so a tfvars entry carrying it is refused as an unsupported attribute", tc.file, name)
				continue
			}
			for _, field := range []string{"name", "region"} {
				if !regexp.MustCompile(`(?m)^\s*` + field + `\s+=\s+string\s*$`).MatchString(decl) {
					t.Errorf("%s: %s's credentials_service declares no %s string, want exactly the two values the module reads (name and region, never a URL)", tc.file, name, field)
				}
			}
		}
	}
}

// TestBuildAccountInvokesOnlyTheService is B4.4's Terraform half: a
// repository's build account is the member of the installation's credentials
// service invoker binding, and of nothing else that would let it start a
// container. B4.3's build route serves that class, B4.5 is what points the
// build's clone and its secret fetch at the service, and until then the grant
// is inert — so what this test pins is the shape of the one resource that
// makes the move possible: the installation's own switch, the service's name
// and region and never a URL, roles/run.invoker, the build account's own
// member, no condition (the service's own ID-token check is the fence behind
// the binding, Q6), and no second invoker grant anywhere in the module.
//
// Mutation (run, restore): delete the resource block — the service is a
// service no build can call, and B4.5's fetch has no binding to arrive at:
// this test fails on the count of service-invoker resources. And add a second
// invoker binding naming the build account some other way (a job binding whose
// member is google_service_account.build.email): the module-wide scan below
// fails on it, so the "only the service" half is not vacuous either.
func TestBuildAccountInvokesOnlyTheService(t *testing.T) {
	const path = "gcp/modules/repo/build.tf"
	const name = "google_cloud_run_v2_service_iam_member.build_credentials"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	blocks := resourceBlocks(t, path, b, "google_cloud_run_v2_service_iam_member")
	names := make([]string, 0, len(blocks))
	for _, blk := range blocks {
		names = append(names, blk.name)
	}
	if len(blocks) != 1 || blocks[0].name != name {
		t.Fatalf("%s holds %d service-invoker resources %v, want exactly %s: the build account's one binding on the installation's own service", path, len(blocks), names, name)
	}
	body := blocks[0].body
	for _, want := range []string{
		// The address is the switch's own answer on this side, and the whole of
		// it: an installation that has not opted in plans no binding at all, and
		// one that has plans this one — the `vertex` repository included, whose
		// build fetches where a served one's does (IS6).
		"count = var.installation.credentials_service == null ? 0 : 1",
		// The service's own name and the region it runs in: the two values
		// internal/infra writes (infra.CredentialsServiceName and the
		// installation's region), and never a URL.
		"location = var.installation.credentials_service.region",
		"name     = var.installation.credentials_service.name",
		`role     = "roles/run.invoker"`,
		// The build account and no other member, ever.
		"member   = google_service_account.build.member",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("%s: %s does not hold %q:\n%s", path, name, want, body)
		}
	}
	if strings.Contains(body, `"allUsers"`) || strings.Contains(body, `"allAuthenticatedUsers"`) || strings.Contains(body, "**:") {
		t.Errorf("%s: the invoker grant names something wider than the build account:\n%s", path, body)
	}
	// No IAM condition: the grant is the front door the service admits a build
	// caller at, and the service's own class check is the fence behind it
	// (B4.3, Q6) — a condition here would be a second place for the reach to
	// be wrong.
	if strings.Contains(body, "condition {") || strings.Contains(body, "condition =") {
		t.Errorf("%s: the invoker grant carries a condition, want none: the service's own name is what it reaches:\n%s", path, body)
	}

	// The other half of the name, and the reason the account's reach is a
	// sentence of one clause: across every file of the repository module, the
	// build account is the member of no other service or job invoker binding.
	// The workflow submodule's job grant is the submodule's (the workflow
	// module's own test pins it), and the check job's invoker is the
	// scheduler's — so this module's one binding of the type is the whole of
	// what a build account may send a request to.
	files, err := filepath.Glob("gcp/modules/repo/*.tf")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("gcp/modules/repo holds no .tf file: the glob is not looking where the module is")
	}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, blk := range allResourceBlocks(t, f, src) {
			if blk.typ != "google_cloud_run_v2_service_iam_member" && blk.typ != "google_cloud_run_v2_job_iam_member" {
				continue
			}
			// The account however a plan would name it — .member, .email,
			// .name — so a second binding written the other way round is
			// caught as well.
			if !strings.Contains(blk.body, "google_service_account.build.") {
				continue
			}
			if blk.name != name {
				t.Errorf("%s: %s names the build account, want the build account in %s alone", f, blk.name, name)
			}
		}
	}
}

// customRolePermissions is the snapshot of the permissions Google allows in a
// custom role (GA, customRolesSupportLevel empty), for the service prefixes
// the modules use. See the header of the file for how it is made and refreshed.
const customRolePermissionsSnapshot = "testdata/custom-role-permissions.txt"

var (
	customRoleType       = regexp.MustCompile(`^google_[a-z0-9_]*iam_custom_role$`)
	permissionsAttr      = regexp.MustCompile(`(?m)^\s*permissions\s*=`)
	permissionsLiteral   = regexp.MustCompile(`(?s)^\s*permissions\s*=\s*\[([^\]]*)\]`)
	literalPermissionSeq = regexp.MustCompile(`^(?:\s*"[^"\\$]*"\s*,?)*\s*$`)
	quotedString         = regexp.MustCompile(`"([^"\\]*)"`)
)

// permissionStrings returns, for every custom role resource in a .tf file
// (google_*_iam_custom_role), the role and the entries of its `permissions`
// list. Comments of all three kinds (#, // and /* */) are dropped first, by
// the same stripComments the other tests use, so a permission written in a
// comment is never read as one.
//
// It reads literal lists only, and a role whose permissions are anything else
// is an error rather than a role with nothing to check: a local, a variable or
// a concat() could carry any permission past the test. A custom role with no
// permissions attribute, or with two, is an error too.
func permissionStrings(src string) (out []struct{ Role, Permission string }, errs []string) {
	code := stripComments(src)
	for _, m := range resourceHeader.FindAllStringSubmatchIndex(code, -1) {
		typ := code[m[2]:m[3]]
		if !customRoleType.MatchString(typ) {
			continue
		}
		role := typ + "." + code[m[4]:m[5]]
		open := m[1] - 1
		end := matchBrace(code, open)
		if end < 0 {
			errs = append(errs, role+": unbalanced braces")
			continue
		}
		body := code[open+1 : end]
		attrs := permissionsAttr.FindAllStringIndex(body, -1)
		if len(attrs) != 1 {
			errs = append(errs, fmt.Sprintf("%s: %d permissions attributes, want exactly one literal list", role, len(attrs)))
			continue
		}
		lit := permissionsLiteral.FindStringSubmatch(body[attrs[0][0]:])
		if lit == nil || !literalPermissionSeq.MatchString(lit[1]) {
			errs = append(errs, role+": permissions is not a literal list of quoted permissions (a local, a variable or a concat() cannot be checked)")
			continue
		}
		for _, q := range quotedString.FindAllStringSubmatch(lit[1], -1) {
			out = append(out, struct{ Role, Permission string }{role, q[1]})
		}
	}
	return out, errs
}

func loadPermissionSnapshot(t *testing.T) map[string]bool {
	t.Helper()
	b, err := os.ReadFile(customRolePermissionsSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{}
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		allowed[l] = true
	}
	return allowed
}

// 0.8.5 shipped with a custom role naming cloudscheduler.jobs.resume, which
// does not exist (Google names it cloudscheduler.jobs.enable), so creating the
// role failed at apply. Every permission any module puts in a custom role
// must be one Google allows in a custom role.
func TestCustomRolePermissionsAreAllowedByGoogle(t *testing.T) {
	// Known-invalid entries not fixed by this change, keyed "file|permission".
	// It is empty, and 0.9.5 is what emptied it: the compute module's reaper
	// role named batch.jobs.cancel, which Google does not define (it lists
	// batch.jobs.create/delete/get/list only), so the role could not be
	// created and --provision-batch refused before any cloud call. The role
	// is five permissions now and the reaper's queue deadline deletes. A new
	// entry belongs here only with a reason and a task that removes it: the
	// test fails while an entry is stale.
	knownInvalid := map[string]string{}
	usedKnown := map[string]bool{}
	allowed := loadPermissionSnapshot(t)
	if len(allowed) < 100 {
		t.Fatalf("%s has %d permissions: the snapshot is missing or truncated", customRolePermissionsSnapshot, len(allowed))
	}
	checked := 0
	err := filepath.WalkDir("gcp", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".tf") {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		perms, errs := permissionStrings(string(b))
		for _, e := range errs {
			t.Errorf("%s: %s", p, e)
		}
		for _, ps := range perms {
			checked++
			key := filepath.ToSlash(p) + "|" + ps.Permission
			if _, ok := knownInvalid[key]; ok {
				usedKnown[key] = true
				if allowed[ps.Permission] {
					t.Errorf("%s is allowed by Google now: remove it from knownInvalid", key)
				}
				continue
			}
			if !allowed[ps.Permission] {
				t.Errorf("%s: %s names permission %q, which is not in %s (not a permission Google allows in a custom role, or a restricted/testing one); if it is valid, refresh the snapshot as its header says",
					p, ps.Role, ps.Permission, customRolePermissionsSnapshot)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for k := range knownInvalid {
		if !usedKnown[k] {
			t.Errorf("knownInvalid entry %q matches nothing: remove it", k)
		}
	}
	if checked < 30 {
		t.Fatalf("only %d permission strings found in deploy/terraform: the extraction is broken", checked)
	}
}

func TestPermissionStringsExtraction(t *testing.T) {
	src := `resource "google_project_iam_custom_role" "a" {
  permissions = [
    "x.y.z", # "no.pe.rm"
    "x.y.w", // "no.pe.rm2"
    /* "no.pe.rm3", */
  ]
}
/*
resource "google_project_iam_custom_role" "commented" {
  permissions = ["no.pe.rm4"]
}
*/
// resource "google_project_iam_custom_role" "commented2" { permissions = ["no.pe.rm5"] }
resource "google_project_iam_custom_role" "b" {
  permissions = ["p.q.r", "p.q.s"]
}
resource "google_organization_iam_custom_role" "c" {
  permissions = ["o.r.g"]
}
resource "google_storage_bucket" "notarole" {
  permissions = ["n.o.t"]
}
`
	got, errs := permissionStrings(src)
	if len(errs) != 0 {
		t.Fatalf("errors on a literal source: %v", errs)
	}
	want := []string{"google_project_iam_custom_role.a/x.y.z", "google_project_iam_custom_role.a/x.y.w", "google_project_iam_custom_role.b/p.q.r", "google_project_iam_custom_role.b/p.q.s", "google_organization_iam_custom_role.c/o.r.g"}
	var have []string
	for _, g := range got {
		have = append(have, g.Role+"/"+g.Permission)
	}
	if !slices.Equal(have, want) {
		t.Fatalf("got %v want %v", have, want)
	}

	// A custom role whose permissions are not a literal list must fail loudly,
	// never be skipped: each of these once passed the test with an invalid
	// permission in it.
	for name, body := range map[string]string{
		"local":           `permissions = local.sneaky`,
		"variable":        `permissions = var.perms`,
		"concat":          `permissions = concat(["run.jobs.get"], ["bogus.perm.x"])`,
		"list with local": `permissions = ["run.jobs.get", local.more]`,
		"interpolation":   `permissions = ["${local.p}"]`,
		"no permissions":  `title = "x"`,
		"two attributes":  "permissions = [\"a.b.c\"]\n  permissions = [\"d.e.f\"]",
	} {
		t.Run(name, func(t *testing.T) {
			src := "resource \"google_project_iam_custom_role\" \"r\" {\n  " + body + "\n}\n"
			if _, errs := permissionStrings(src); len(errs) == 0 {
				t.Errorf("%q was not refused", body)
			}
		})
	}
}

// TestRootManagedDeployerScopedDefaultsOff pins the installation root's
// default for managed_deployer_scoped. The tftest runs plan the module
// directly (assertions cannot reach into a child module from the root), so
// nothing else fails if the root's default flips to true and the scoped role
// and its binding return to every plan.
func TestRootManagedDeployerScopedDefaultsOff(t *testing.T) {
	b, err := fs.ReadFile(FS, "gcp/roots/installation/variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	code := stripComments(string(b))
	m := regexp.MustCompile(`(?m)^\s*variable\s+"managed_deployer_scoped"\s*\{`).FindStringIndex(code)
	if m == nil {
		t.Fatal("the installation root declares no managed_deployer_scoped variable")
	}
	body := code[m[1]:matchBrace(code, m[1]-1)]
	if !hasAttr(body, "default", "false") {
		t.Errorf("the root's managed_deployer_scoped must default to false: fugaro writes it only for an installation that uses managed projects (internal/cli/init.go's installRoot, from the project's own creation fact), so an installation that never asks for managed plans none of the fence's resources:\n%s", body)
	}
}

// squash collapses runs of whitespace, so an assertion about an attribute's
// value does not also pin the alignment of the block it is in.
func squash(s string) string { return strings.Join(strings.Fields(s), " ") }

// TestCredentialsServiceGrantsAreTheOneBundle is the owner's Q6 ruling of
// 2026-10-19 as a property of the source — and it is the guard the tftest
// runs cannot be: a run plans the module with one set of variables, so a
// *second* grant, or a condition on the one grant, is invisible to it the
// moment the run's variables do not reach it.
//
// Q6: the credentials service's reach in Secret Manager is ONE container and
// ONE accessor grant on it, to the service's own account, and nothing that
// makes the grant's reach depend on a naming convention — no
// secretmanager.googleapis.com/secretId condition, no name-prefix fence, no
// per-credential grant. The container is created here; its document is
// written only by the owner-run `fugaro creds set` (C1.25), so no value and
// no version is anywhere in this file.
//
// The mutation is any of the shapes Q6 replaced: a second
// google_secret_manager_secret_iam_member (the per-credential grants of the
// earlier attempt, PR #674), a `condition` block on the one grant, or a
// Secret Manager container or version the service has no business reading.
//
// The service's OTHER reach — the realtime database — is deliberately not a
// mutation here any more (0.10.1, ledger #903): the file grants exactly one
// project role, the service's own database role, and
// TestCredentialsDatabaseRoleIsTheTwoDataPermissions pins that grant's role,
// permissions, project and member. What this test still refuses is every
// SECOND way to reach the project: an authoritative binding or policy, an
// audit config, a key.
//
// D1931 (DS2.2) adds the dynamic class's half of the fence to this file and
// NOT to the bundle's: a project-level prefix-conditioned secretAccessor on the
// service's account (credentials_prefix_accessor) and the lister that cannot
// ride that condition (credentials_lister). Q6 is untouched by it — the bundle
// keeps its one container and its one unconditioned grant — so the sweep below
// is now "exactly one condition block, and it is the prefix accessor's": a
// condition on the bundle's grant, or a third one anywhere in the file, is
// still a finding.
func TestCredentialsServiceGrantsAreTheOneBundle(t *testing.T) {
	const path = "gcp/modules/installation/credentials.tf"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	code := stripComments(string(b))

	secrets := resourceBlocks(t, path, b, "google_secret_manager_secret")
	if len(secrets) != 1 {
		t.Fatalf("%s declares %d secret containers, want the one bundle and no other (Q6)", path, len(secrets))
	}
	container := squash(secrets[0].body)
	if !strings.Contains(container, "secret_id = var.credentials_service.bundle_secret") {
		t.Errorf("%s: the bundle's secret_id must be the variable's — the name the loader reads — and never a second spelling of it:\n%s", path, container)
	}
	if strings.Contains(container, "fugaro_secret") {
		t.Errorf("%s: the bundle container must carry no fugaro_secret label: that label is what discovery reads to decide which logical secret of the project's set a container holds, and this one is one document with one writer (internal/infra/discover.go's liveProjectSecrets):\n%s", path, container)
	}
	if strings.Contains(container, "condition") {
		t.Errorf("%s: the bundle container carries a condition:\n%s", path, container)
	}

	grants := resourceBlocks(t, path, b, "google_secret_manager_secret_iam_member")
	if len(grants) != 1 {
		t.Fatalf("%s declares %d secret accessor grants, want exactly one — on the bundle, for the service's account (Q6)", path, len(grants))
	}
	grant := squash(grants[0].body)
	for _, want := range []string{
		`role = "roles/secretmanager.secretAccessor"`,
		"secret_id = google_secret_manager_secret.credentials_bundle[0].secret_id",
		"member = google_service_account.credentials[0].member",
		"count = local.credentials_service_on ? 1 : 0",
	} {
		if !strings.Contains(grant, want) {
			t.Errorf("%s: the one bundle grant does not hold %q:\n%s", path, want, grant)
		}
	}
	if strings.Contains(grant, "condition") {
		t.Errorf("%s: the bundle grant carries a condition. Q6 replaced the name-prefix fence and the secretId filter with one unconditioned grant on one container; the service's own ID-token check is what decides who is served:\n%s", path, grant)
	}

	// The rest of the file, in one place. Every one of these is a way the
	// service's reach could grow without a second resource to notice.
	for _, bad := range []struct{ needle, why string }{
		{"secretmanager.googleapis.com/secretId", "a secretId condition is the per-secret filter Q6 replaced"},
		{"allUsers", "an unauthenticated invoker on the service"},
		{"allAuthenticatedUsers", "an invoker on the service for every Google account"},
		{"google_cloud_run_v2_service_iam_member", "an invoker grant here: the job accounts' grants live in modules/workflow/sa.tf, one per job, and the installation root grants nobody"},
		{"google_service_account_iam_member", "an actAs grant on the service's account: anyone who could deploy a revision as it could read every model credential the installation holds"},
		{"google_project_iam_binding", "an authoritative project binding: one binding owns the project's whole policy for its role and takes every other member off it"},
		{"google_project_iam_policy", "an authoritative project policy"},
		{"google_project_iam_audit_config", "an audit config for the service's account"},
		{"google_service_account_key", "a key for the service's account"},
		{"google_secret_manager_secret_version", "a version: values are written by the owner-run fugaro creds set, never by Terraform"},
	} {
		if strings.Contains(code, bad.needle) {
			t.Errorf("%s mentions %s: %s", path, bad.needle, bad.why)
		}
	}

	// The account's lifecycle precondition is the one `precondition` this file
	// carries, and it stays that way.
	const precondition = "condition     = var.credentials_service != null"
	if strings.Count(code, "precondition") != 1 || !strings.Contains(code, precondition) {
		t.Fatalf("%s: the account's lifecycle precondition is the only `precondition` in this file, and it must stay that way:\n%s", path, code)
	}

	// The conditions, both forms, in two assertions that together say "exactly
	// the prefix accessor's". The attribute form first, with the precondition
	// taken out so the sweep is about conditions and not about a search that
	// happens to pass: "precondition" does not match, and neither does a
	// comment (the code is stripped).
	if rest := strings.Replace(code, precondition, "", 1); regexp.MustCompile(`(?m)^\s*condition\s*=`).MatchString(rest) {
		t.Errorf("%s: a `condition` attribute outside the account's precondition. The one IAM condition this file may carry is the dynamic class's prefix accessor, and it is written as a block (D1931); a condition attribute anywhere else — on the bundle's grant above all — is the fence Q6 replaced:\n%s", path, rest)
	}
	// ... and then the block form, read per resource so the finding names the
	// resource that carries it: exactly two, and they are the two this file
	// owns. The dynamic class's prefix accessor is the fence's reader half
	// (D1931). The runs bucket grant is the storage token route's (RS3,
	// D3613): objectAdmin on the installation's bucket under the four run
	// roots, and it is the CONDITION and not the member that keeps the account
	// off the bucket's root (SECURITY.md:56) — an unconditioned objectAdmin
	// would be the whole bucket. TestCredentialsServiceRunsGrantIsTheFourRoots
	// pins that condition's bytes; this sweep is what refuses a third.
	runRootsGrant := "google_storage_bucket_iam_member.credentials_runs"
	conditioned := 0
	for _, blk := range allResourceBlocks(t, path, b) {
		if !regexp.MustCompile(`(?m)^\s*condition\s*\{`).MatchString(blk.body) {
			continue
		}
		conditioned++
		if blk.name != "google_project_iam_member.credentials_prefix_accessor" && blk.name != runRootsGrant {
			t.Errorf("%s: %s carries a condition block. The two this file is allowed are the dynamic class's prefix accessor (D1931) and the storage token route's runs bucket grant (RS3, D3613); Q6's bundle grant holds one unconditioned accessor on one container, and the account's precondition is a lifecycle block rather than an IAM condition:\n%s", path, blk.name, squash(blk.body))
		}
	}
	if conditioned != 2 {
		t.Errorf("%s: %d resources carry a condition block, want exactly two — credentials_prefix_accessor, the fence's reader half (D1931), and credentials_runs, the storage token route's four run roots (RS3, D3613)", path, conditioned)
	}

	// Every resource in the file is gated on the one boolean, which is what the
	// header's "keeps the six resources of this file in step" means: a resource
	// added without it is created in an installation that never opted in.
	// TestCredentialsServiceResourcesAreCounted reads the same promise from the
	// other end — the sentence's number against the file — and this sweep is
	// kept beside it because it reads the gate itself, the exact expression and
	// not the boolean's name, so a resource that mentions the boolean without
	// counting on it is caught here and not there.
	//
	// local.mobile_service_on is the second gate this file carries, and it is
	// the FIRST boolean's own: mobile_service.tf declares it as
	// `local.credentials_service_on && var.enable_mobile_service`, so the one
	// resource of this file that is the mobile service's — mobile_database, the
	// database role bound to the second service's account — is created on a
	// strictly narrower switch than credentials_service_on and never without it.
	// It is written that way rather than as a repeat of the first boolean
	// because it is THE gate the four mobile resources share (one spelling, the
	// account, the service, the public binding there and this row), and a plan
	// whose switch is on while the credentials service is null must create
	// nothing here at all — which a `credentials_service_on` row would, by
	// reaching into a null var.credentials_service's fields.
	//
	// local.credentials_vertex_on is the third, and it is the first boolean's
	// own the same way (CS11): credentials.tf declares it as
	// `local.credentials_service_on && var.enable_vertex`, so the two Vertex
	// resources — the service's predict-only custom role and its binding — are
	// created only where the service is deployed AND the project really has
	// Vertex turned on. A Vertex permission planned in a project whose API is
	// not enabled, or for a service that is not deployed, is a grant on
	// nothing, and the narrowing keeps a plan honest in both directions.
	gated := 0
	for _, m := range resourceHeader.FindAllStringSubmatchIndex(code, -1) {
		end := matchBrace(code, m[1]-1)
		if end < 0 {
			t.Fatalf("%s: unbalanced braces in %s.%s", path, code[m[2]:m[3]], code[m[4]:m[5]])
		}
		body := squash(code[m[1]:end])
		if !strings.Contains(body, "count = local.credentials_service_on ? 1 : 0") && !strings.Contains(body, "count = local.mobile_service_on ? 1 : 0") && !strings.Contains(body, "count = local.credentials_vertex_on ? 1 : 0") {
			t.Errorf("%s: %s.%s is gated on none of local.credentials_service_on, local.mobile_service_on or local.credentials_vertex_on, so it is created in an installation that never opted in:\n%s", path, code[m[2]:m[3]], code[m[4]:m[5]], body)
			continue
		}
		gated++
	}
	if gated != len(resourceHeader.FindAllString(code, -1)) {
		t.Fatalf("%s: %d of the file's resources were read as gated; the sweep above is not covering the file", path, gated)
	}

	if !strings.Contains(code, "service_account = google_service_account.credentials[0].email") {
		t.Errorf("%s: the service must run as its own account", path)
	}
	// IAM is required, stated rather than implied: this is the fence every
	// caller passes through before the container runs.
	if !strings.Contains(squash(code), "invoker_iam_disabled = false") {
		t.Errorf("%s: the service must set invoker_iam_disabled = false explicitly, so a change of the provider's default cannot open it silently", path)
	}
}

// TestVoiceProviderKeysContainerIsTheGoSpelling is the one string this tree
// spells twice: the provider-key container's ID is a literal in the module
// (`secrets.tf`, because Terraform cannot compute a gcp.ProjectSecretID — the
// suffix is a hash) and a constant of the Go binary that reads it
// (internal/backend/gcp's VoiceProviderKeysSecret, which the hop passes to the
// Secret Manager API). The deployment names neither: voice.tf's third
// environment value is the GCP PROJECT the container lives in, and the process
// reads the ID from its own constant, so a drift between the two spellings is
// not a plan anybody sees — it is a hop that finds no container and refuses
// every forwarded call, in production, with a green plan. Nothing but this
// test can hold them together: the module cannot read Go, and the Go side
// cannot read the module at build time.
//
// The falsifiable half is the grep below, and it is deliberately narrow: the
// secret_id inside the google_secret_manager_secret.voice_provider_keys block,
// and not any other "fugaro-voice-provider-keys" in the file, so the comment
// that documents the gcloud line cannot satisfy it — the blocks are read with
// comments stripped (resourceBlocks) for exactly that reason, since the
// operator's command is written in the header and a test that read the comment
// would pass while the resource said something else.
//
// Mutation (verified, run and restored): changing the module's literal to
// "fugaro-voice-provider-key" (one word short — the near miss
// internal/infra/tf's voice test names) fails this test and this test alone.
// The golden plan carries whatever the module said when it was generated, and
// its own check compares the plan with the Go constant rather than with the
// module, so a drift of the module's literal from Go's is silent everywhere
// but here.
func TestVoiceProviderKeysContainerIsTheGoSpelling(t *testing.T) {
	const path = "gcp/modules/installation/secrets.tf"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	var container string
	for _, blk := range resourceBlocks(t, path, b, "google_secret_manager_secret") {
		if blk.name != "google_secret_manager_secret.voice_provider_keys" {
			continue
		}
		m := regexp.MustCompile(`secret_id\s*=\s*"([^"]*)"`).FindStringSubmatch(blk.body)
		if m == nil {
			t.Fatalf("%s: google_secret_manager_secret.voice_provider_keys has no literal secret_id:\n%s", path, squash(blk.body))
		}
		container = m[1]
	}
	if container == "" {
		t.Fatalf("%s declares no google_secret_manager_secret.voice_provider_keys: the hop's key container is what the process reads by name (P5.3.5)", path)
	}
	if container != gcp.VoiceProviderKeysSecret {
		t.Errorf("%s: the provider-key container is %q, internal/backend/gcp's VoiceProviderKeysSecret is %q. The process reads the container by the Go constant and the deployment never names it, so these two are one fact in two languages and a drift between them is silent",
			path, container, gcp.VoiceProviderKeysSecret)
	}
	// And the grant names that same resource rather than a second spelling of
	// the ID: an accessor on a string that happens to read the same is a grant
	// on a container whose deletion the module does not track.
	grant := ""
	for _, blk := range resourceBlocks(t, path, b, "google_secret_manager_secret_iam_member") {
		if blk.name == "google_secret_manager_secret_iam_member.voice_provider_keys" {
			grant = squash(blk.body)
		}
	}
	if grant == "" {
		t.Fatalf("%s declares no google_secret_manager_secret_iam_member.voice_provider_keys: the hop reads no provider key without it", path)
	}
	for _, want := range []string{
		"secret_id = google_secret_manager_secret.voice_provider_keys[0].secret_id",
		`role = "roles/secretmanager.secretAccessor"`,
		"member = google_service_account.voice[0].member",
		"count = local.voice_on ? 1 : 0",
	} {
		if !strings.Contains(grant, want) {
			t.Errorf("%s: the provider-key grant does not hold %q:\n%s", path, want, grant)
		}
	}
	if strings.Contains(grant, "condition") {
		t.Errorf("%s: the provider-key grant carries a condition. The container is the fence and Secret Manager scopes a binding per secret (secrets.tf), so a condition here narrows nothing and hides the reach from internal/infra/tf's voiceProviderKeyGrant:\n%s", path, grant)
	}
}

// TestVoiceProviderKeyOptOutIsTwoSteps is the hop's side of
// TestCredentialsServiceOptOutIsTwoSteps, and it exists because the first
// version of this text named a route that does not exist — "a code edit, the
// lifecycle block taken out of secrets.tf, and then the update again" — in
// SECURITY.md and in voice.tf, the two places a reader who writes
// voice_service: null looks. That route fails twice over. internal/infra's
// PrepareWorkdir RemoveAlls the tree and re-extracts the embedded modules on
// every run, so the edited file is deleted before the plan that would use it
// (docs/config-transitions/spec.md:57 states the same of a repository root:
// "no supported path at all"), and the apply the edit unblocked is one carrying
// the addresses of exactly that plan — the destroy of the container and of
// every hand-typed provider key in it, which is the loss prevent_destroy is
// there to stop (secrets.tf). What works is the credentials bundle's pattern
// one container over: forget the container in the workdir before the plan,
// which deletes nothing in GCP, keeps the keys, and lets the service, its
// account, its accessor and its public binding go.
func TestVoiceProviderKeyOptOutIsTwoSteps(t *testing.T) {
	// The address is the installation ROOT's and is written the way an owner
	// types it: module-prefixed, because the container is a resource of
	// `module "installation"` (roots/installation/main.tf) and the bare address
	// names nothing in that state (terraform state rm refuses it), and
	// single-quoted, because `[0]` is a glob to zsh, which fails the command
	// with "no matches found" before terraform runs — the two rules
	// credentials.tf states for the bundle (re-review N1 there).
	const step = "terraform state rm 'module.installation.google_secret_manager_secret.voice_provider_keys[0]'"
	// The two files the wrong route was written in, and what each of them owes a
	// reader: SECURITY.md the command an owner types, voice.tf the two steps in
	// the order that works (its own comment is where the switch is read, and it
	// carries no address of its own — SECURITY.md carries them).
	for _, tc := range []struct{ path, wanted, what string }{
		{"../../SECURITY.md", step, "the opt-out's first step"},
		{"gcp/modules/installation/voice.tf", "forget the container and the public invoker binding first, then an ordinary update with this switch written as null", "the opt-out's two steps and their order"},
	} {
		b, err := os.ReadFile(tc.path)
		if err != nil {
			t.Fatal(err)
		}
		// The comment in voice.tf is wrapped, so the sentences pinned below are
		// read against the text with its comment markers, line breaks and
		// indentation flattened: a phrase that spans two comment lines is the
		// same sentence to a reader. Nothing pinned here carries a `#`.
		text := strings.Join(strings.Fields(strings.ReplaceAll(string(b), "#", "")), " ")
		if !strings.Contains(text, tc.wanted) {
			t.Errorf("%s does not document %s (%q): a reader who writes voice_service: null is left with Terraform's plan failure and no path", tc.path, tc.what, tc.wanted)
		}
		// The forms that must not come back: the unprefixed address (it names
		// nothing in the root's state) and the prefixed one unquoted (zsh
		// refuses it before terraform ever sees it).
		for _, wrong := range []string{
			"terraform state rm google_secret_manager_secret.voice_provider_keys[0]",
			"terraform state rm module.installation.google_secret_manager_secret.voice_provider_keys[0]",
		} {
			if strings.Contains(text, wrong) {
				t.Errorf("%s carries the opt-out's first step as %q: the address needs the module prefix and single quotes, %q", tc.path, wrong, step)
			}
		}
		// And the route that is not one: editing secrets.tf. The next run
		// deletes the edit, and the plan the edit unblocked destroys the keys.
		for _, wrong := range []string{
			"the way out is a code edit",
			"the lifecycle block taken out of",
			"the lifecycle block's removal first",
		} {
			if strings.Contains(text, wrong) {
				t.Errorf("%s still documents the hop's opt-out as a code edit (%q): internal/infra's PrepareWorkdir re-extracts the tree on every run, so the edit is gone before the plan that would use it, and the plan it unblocked destroys the container", tc.path, wrong)
			}
		}
	}

	// The addresses are not written out here: they are READ OFF THE PLAN, which
	// is the only thing that can keep them honest. The two goldens are one
	// installation with the hop and without it — the voice fixture is the
	// credentials fixture plus its voice_service block and nothing else
	// (internal/infra/testdata) — so the addresses the voice-on plan carries and
	// the voice-off plan does not are exactly the removals the null plans, and
	// the guard judges each of them by what it deletes (tf.Guard, the function
	// internal/cli's own guard step calls). Writing the addresses out instead is
	// how this test first came to document one short — P5.3.5's google engine
	// added a google_project_service gated on the same local.voice_on (apis.tf),
	// and a hand-written five could not notice.
	//
	// TWO objects of that removal are the ones `update` never takes away, and the
	// first step is what covers both. The container carries prevent_destroy, so
	// the null with it in state is a plan that fails whole (Terraform's own
	// "Instance cannot be destroyed") rather than a guard refusal. The public
	// invoker binding is a grant to `allUsers`, and a grant to a public principal
	// is membership: D3430 calls it irreplaceable, no flag admits one (D3431), and
	// forgetting it in state is what leaves it to Terraform — which drops it with
	// the service it is bound to, in the apply that follows. Every other removal
	// is one the same update makes again, so the second step names nothing at all.
	const container = "module.installation.google_secret_manager_secret.voice_provider_keys[0]"
	const publicBinding = `module.installation.google_cloud_run_v2_service_iam_member.voice_public[0]`
	removals := voiceRemovals(t)
	if removals[container] == "" {
		t.Fatalf("the voice-on golden carries no %s, so the two goldens this test reads are not the pair that differs by the hop: %v", container, removals)
	}
	if removals[publicBinding] == "" {
		t.Fatalf("the voice-on golden carries no %s: the hop's public invoker binding is the one removal of its opt-out that `update` never deletes, and the first step forgets it for that reason: %v", publicBinding, removals)
	}
	delete(removals, container)
	delete(removals, publicBinding)
	sec, err := os.ReadFile("../../SECURITY.md")
	if err != nil {
		t.Fatal(err)
	}
	// --allow-delete is gone (D3431): a removal is judged by what it deletes, so
	// the document owes its reader no address of it.
	if named := documentedAllowDeletes(string(sec)); len(named) != 0 {
		t.Errorf("SECURITY.md tells its reader to pass --allow-delete (%v), and the flag is gone", slices.Sorted(maps.Keys(named)))
	}
	// And the guard itself, over the plan the null leaves once the first step has
	// forgotten those two: one delete per remaining address, carrying the type
	// the golden plan carries and the member the module binds, which is what the
	// class rule reads. It must admit the whole of it with no list and no flag —
	// a plain `fugaro update` is the second step.
	plan := &tf.Plan{ResourceChanges: make([]tf.ResourceChange, 0, len(removals))}
	for a, typ := range removals {
		plan.ResourceChanges = append(plan.ResourceChanges, tf.ResourceChange{Address: a, Mode: "managed",
			Type: typ, Change: tf.Change{Actions: []string{"delete"}, Before: voiceRemovalBefore(typ)}})
	}
	slices.SortFunc(plan.ResourceChanges, func(a, b tf.ResourceChange) int { return strings.Compare(a.Address, b.Address) })
	if len(plan.ResourceChanges) < 2 {
		t.Fatalf("the hop's opt-out leaves %d removals (%v), too few to be the plan the second step applies", len(plan.ResourceChanges), plan.ResourceChanges)
	}
	if err := tf.Guard(plan, tf.RemovalFacts{}); err != nil {
		t.Errorf("the guard refuses a removal the hop's null plans, and the second step names nothing: %v", err)
	}
	// The one address the plan does NOT carry, which is why the first step forgets
	// it: the same change left in is refused whatever the first step did, so a
	// reader who skipped it meets a refusal rather than a silent loss of the
	// binding.
	one := &tf.Plan{ResourceChanges: []tf.ResourceChange{{Address: publicBinding, Mode: "managed",
		Type:   "google_cloud_run_v2_service_iam_member",
		Change: tf.Change{Actions: []string{"delete"}, Before: map[string]any{"member": "allUsers"}}}}}
	if err := tf.Guard(one, tf.RemovalFacts{}); err == nil {
		t.Errorf("the guard admits the delete of %s, an invoker grant to allUsers: a grant to a public principal is membership (D3430), so the first step is what keeps it out of the plan", publicBinding)
	}

	// The container's prevent_destroy is what makes the first step necessary
	// rather than optional, so the two-step text above is true only while it
	// stands (the credentials test's own last check, one container over).
	const path = "gcp/modules/installation/secrets.tf"
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	containerBlock := false
	for _, blk := range resourceBlocks(t, path, data, "google_secret_manager_secret") {
		if blk.name != "google_secret_manager_secret.voice_provider_keys" {
			continue
		}
		containerBlock = true
		if !hasAttr(blk.body, "prevent_destroy", "true") {
			t.Errorf("%s: the provider-key container holds no prevent_destroy = true, and the state rm step is necessary because it does:\n%s", path, squash(blk.body))
		}
	}
	if !containerBlock {
		t.Fatalf("%s declares no google_secret_manager_secret.voice_provider_keys: the hop's key container is what the process reads by name (P5.3.5)", path)
	}
}

// voiceRemovals is the removal the hop's opt-out plans, read off the tree's own
// plans rather than written down: the addresses of
// testdata/golden/installation-voice.plan.json (the hop on) that
// installation-credentials.plan.json (the same installation with the hop off —
// the voice fixture is that fixture plus its voice_service block,
// internal/infra/testdata) does not carry, each with the type the plan gives it,
// which is what the class rule reads. Every one of them is a resource the hop's
// switch creates, so writing the switch as null is a plan that deletes each of
// them.
func voiceRemovals(t *testing.T) map[string]string {
	t.Helper()
	addresses := func(name string) map[string]string {
		b, err := os.ReadFile(filepath.Join("..", "..", "internal", "infra", "tf", "testdata", "golden", name))
		if err != nil {
			t.Fatal(err)
		}
		var p tf.Plan
		if err := json.Unmarshal(b, &p); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out := make(map[string]string, len(p.ResourceChanges))
		for _, rc := range p.ResourceChanges {
			out[rc.Address] = rc.Type
		}
		return out
	}
	on, off := addresses("installation-voice.plan.json"), addresses("installation-credentials.plan.json")
	// The difference is the hop's own resources only while the hop's switch ADDS
	// them: an address the hop-off plan carries and the hop-on one does not would
	// be a resource the switch counts down or renames, and the answer below would
	// then be missing a removal rather than the plan's own set. The next reader
	// meets that as a failing derivation rather than as a list one short.
	for a := range off {
		if _, ok := on[a]; !ok {
			t.Fatalf("the hop-off plan carries %q and the hop-on one does not, so these two plans are not a pair that differs by the hop's own resources: voiceRemovals' answer would be missing it", a)
		}
	}
	removals := map[string]string{}
	for a, typ := range on {
		if _, ok := off[a]; !ok {
			removals[a] = typ
		}
	}
	return removals
}

// voiceRemovalBefore is the view a removal of one of the hop's own resources
// carries, which is one half of what the class rule reads. The two grants bind
// the hop's account (voice.tf, state_read.tf), a service account Fugaro's own
// modules made and D3430's rule calls recreatable; the others are judged by
// their type alone and carry no view this test needs.
func voiceRemovalBefore(typ string) map[string]any {
	switch typ {
	case "google_project_iam_member", "google_secret_manager_secret_iam_member":
		return map[string]any{"member": "serviceAccount:fugaro-voice@fugaro-dev.iam.gserviceaccount.com"}
	}
	return nil
}

// allowDeleteRE reads an address off a command line in a document: the token
// after --allow-delete, with the single quotes an address carrying characters
// the shell would otherwise read (double quotes in an index, a `[0]` glob)
// stripped off.
var allowDeleteRE = regexp.MustCompile("--allow-delete '?([^\\s'`]+)'?")

// documentedAllowDeletes is every address a document names that way — for
// SECURITY.md the hop's own removal, which is the only removal this document
// gives as a command line.
func documentedAllowDeletes(doc string) map[string]bool {
	out := map[string]bool{}
	for _, m := range allowDeleteRE.FindAllStringSubmatch(doc, -1) {
		out[m[1]] = true
	}
	return out
}

// TestCredentialsServiceResourcesAreCounted reads the sentence that counts
// this file's own resources — locals' "a single boolean keeps the six
// resources of this file in step" — against the file. It said five while the
// file declared four, and nothing read it: a number a reader is meant to trust
// is a claim, and this is where it is checked rather than believed.
//
// Both directions are the point. A resource added to the file without the
// sentence is a resource the sentence no longer accounts for; a resource added
// WITHOUT the opt-in's gate is worse — the file's first promise is that with
// var.credentials_service null it creates nothing (D147) — so every resource in
// it must be gated on the one boolean, and the count must be the whole file's.
//
// Mutation (run, restore): a seventh resource block in credentials.tf fails
// both assertions ("declares 7 ... and says six", and the ungated one), and
// reverting the word to "seven" fails the count.
func TestCredentialsServiceResourcesAreCounted(t *testing.T) {
	const path = "gcp/modules/installation/credentials.tf"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	code := stripComments(string(b))

	// The sentence, from the raw source: the number lives in a comment, which
	// stripComments blanks out.
	m := resourceCountSentence.FindStringSubmatch(string(b))
	if m == nil {
		t.Fatalf("%s no longer says how many resources the opt-in keeps in step; that sentence is what this test reads, so it stays:\n%s", path, code)
	}
	want, ok := numberWords[m[1]]
	if !ok {
		if n, err := strconv.Atoi(m[1]); err == nil {
			want, ok = n, true
		}
	}
	if !ok {
		t.Fatalf("%s: the sentence counts the file's resources as %q, which this test cannot read as a number: spell it as a word (one..twelve) or a decimal, and keep it true", path, m[1])
	}

	// Every resource the file declares, whatever its type: the sentence is
	// about the file, not about one kind of thing in it.
	all := resourceHeader.FindAllStringSubmatchIndex(code, -1)
	if len(all) == 0 {
		t.Fatalf("%s declares no resource at all, and this test's subject is gone:\n%s", path, code)
	}
	if len(all) != want {
		t.Errorf("%s declares %d resources and its own sentence says %d (\"%s\"): the number a reader trusts is the file's count", path, len(all), want, m[0])
	}
	// And every one of them is behind the one boolean: "keeps the N resources
	// of this file in step" is a statement about all N, and the file's first
	// promise is that a null var.credentials_service creates nothing. The
	// mobile service's database binding is counted here too, and its own gate
	// (local.mobile_service_on, mobile_service.tf) is the first boolean AND the
	// mobile switch: strictly narrower, and null var.credentials_service still
	// leaves it creating nothing. The two Vertex resources (CS11) are the same
	// shape under local.credentials_vertex_on, which is that first boolean AND
	// var.enable_vertex.
	for _, r := range all {
		name := code[r[2]:r[3]] + "." + code[r[4]:r[5]]
		open := r[1] - 1
		end := matchBrace(code, open)
		if end < 0 {
			t.Fatalf("%s: unbalanced braces in %s", path, name)
		}
		if body := code[open+1 : end]; !strings.Contains(body, "local.credentials_service_on") && !strings.Contains(body, "local.mobile_service_on") && !strings.Contains(body, "local.credentials_vertex_on") {
			t.Errorf("%s: %s is gated on none of local.credentials_service_on, local.mobile_service_on or local.credentials_vertex_on, so a null var.credentials_service does not leave the file creating nothing (D147):\n%s", path, name, squash(body))
		}
	}
}

// credentialsRunsConditionPairs reads the local credentials_runs_condition
// (credentials.tf) as its root clauses, one match per root: the object-path
// segment the object-name clause names (what follows objects/), and the prefix
// the LIST clause beside it names. One regex rather than two, because the two
// halves have to be read TOGETHER: a list clause that names another root, or a
// root that has no list clause, is a grant that reads and cannot LIST.
//
// It is the module's own text, so what it reads is the string Terraform is
// handed — and the local's escape of a literal quote (\" ) is stripped the way
// HCL would, since this test reads source.
var credentialsRunsConditionPairs = regexp.MustCompile(`startsWith\(\\?"projects/_/buckets/\$\{var\.runs_bucket\}/objects/([^/\\"]*)/\\?"\)\s*\|\|\s*api\.getAttribute\('storage\.googleapis\.com/objectListPrefix', ''\)\.startsWith\('([^']*)/'\)`)

// TestCredentialsServiceRunsGrantIsTheFourRoots pins the condition of the one
// grant the credentials service's account holds on the runs bucket (RS3,
// D3601, D3613): objectAdmin on this installation's bucket, conditioned to the
// bucket's four run roots and nothing else. The account is the identity the
// storage token route mints a run's downscoped token FROM — a Credential
// Access Boundary token is a subset of its subject's — so the condition is
// what keeps an account that holds every model credential off the bucket's
// root, where fugaro/managed.json and the delete list live (SECURITY.md:56).
//
// The four roots are the run's own data plus the two the run-scope plan adds
// and no old job holds a grant on: runs/, locks/, tokens/ and cache2/
// (internal/credsvc's storagePrefixRoots, the prefixes the storage answer
// promises). cache/ is deliberately absent: it is the old cache root every
// job's own grants already cover. A segment that is not exactly one of these —
// a repository slug, another prefix, a shorter list — is a boundary the route
// cannot keep: the per-repository cut is the token's, and a narrower IAM
// condition would leave every minted token short of what the route promises.
//
// Every root is named twice, and both halves are pinned: the object name, which
// is what a read or a write carries, and the list prefix, which is what a LIST
// carries INSTEAD (`storage.googleapis.com/objectListPrefix`), since a listing
// names no object. The object-name half alone is a subject that reads and
// cannot LIST — and the run's boundary token is the intersection of this grant
// with the route's own condition, so a listing of a run's records would come
// back empty while its individual reads worked.
//
// The grant must also reference the local and not spell the condition inline,
// which is what makes this one assertion the whole of it: a second literal
// elsewhere is a condition this test does not read.
func TestCredentialsServiceRunsGrantIsTheFourRoots(t *testing.T) {
	const path = "gcp/modules/installation/credentials.tf"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	code := stripComments(string(b))

	m := credentialsRunsCondition.FindStringSubmatch(code)
	if m == nil {
		t.Fatalf("%s no longer declares the local credentials_runs_condition as a quoted expression: that local is the whole condition of the run-roots grant, and this test reads it", path)
	}
	got := credentialsRunsConditionPairs.FindAllStringSubmatch(m[1], -1)
	if len(got) != 4 {
		t.Fatalf("%s: the condition names %d run roots, want four (runs/, locks/, tokens/, cache2/), each TWICE — once as the object an operation names and once as the prefix a LIST carries (api.getAttribute('storage.googleapis.com/objectListPrefix', …)). A root with only the object-name half is a subject that reads its objects and cannot LIST them, and a boundary token reaches no further than its subject:\n%s", path, len(got), m[1])
	}
	if n := strings.Count(m[1], "startsWith("); n != 8 {
		t.Errorf("%s: the condition carries %d startsWith clauses, want eight — the four roots, each as an object name and as a list prefix. A clause that is neither is reach this grant does not need:\n%s", path, n, m[1])
	}
	segments := make([]string, 0, len(got))
	for _, s := range got {
		if s[1] == "" {
			t.Errorf("%s: a clause names objects// (the identical empty segment), which is the bucket's root: %s", path, s[0])
		}
		if s[1] != s[2] {
			t.Errorf("%s: the root named %q in its object clause is named %q in the list clause beside it: the two halves of a root have to be the same root, or a LIST of one root is granted over another's objects (%s)", path, s[1], s[2], s[0])
		}
		segments = append(segments, s[1])
	}
	want := []string{"cache2", "locks", "runs", "tokens"}
	slices.Sort(segments)
	if !slices.Equal(segments, want) {
		t.Errorf("%s: the run-roots condition names %v, want the four run roots and no repository %v: a slug here would cut every boundary token below what the storage answer promises", path, segments, want)
	}
	// The grant itself references the local: a grant that spelled the
	// condition again, or took it from somewhere else, is one this test's
	// reading does not cover.
	g := regexp.MustCompile(`(?s)resource\s+"google_storage_bucket_iam_member"\s+"credentials_runs"\s*\{(.*?)\n\}`).FindStringSubmatch(code)
	if g == nil {
		t.Fatalf("%s no longer declares google_storage_bucket_iam_member.credentials_runs: it is the one grant the storage token route cuts its boundary from", path)
	}
	if !strings.Contains(squash(g[1]), "expression = local.credentials_runs_condition") {
		t.Errorf("%s: credentials_runs does not take its condition from local.credentials_runs_condition, so the condition this test pinned is not the one it applies:\n%s", path, squash(g[1]))
	}
	// And it must be objectAdmin: the boundary token is a subset of what the
	// account holds, so a read-only role here would mint tokens that can read
	// a run's records and cannot write them.
	if !strings.Contains(g[1], `role   = "roles/storage.objectAdmin"`) {
		t.Errorf("%s: credentials_runs is not roles/storage.objectAdmin, and a boundary token can reach no further than its subject (D3613):\n%s", path, squash(g[1]))
	}
}

// credentialsRunsCondition is the local credentials_runs_condition's value in
// credentials.tf: the quoted expression between the assignment and the end of
// the line.
var credentialsRunsCondition = regexp.MustCompile(`(?m)^\s*credentials_runs_condition\s*=\s*"(.*)"\s*$`)

// credentialsDatabasePermissions are the ONLY permissions the credentials
// service's database role may hold (installation/credentials.tf): the
// instance's two data permissions. See
// TestCredentialsDatabaseRoleIsTheTwoDataPermissions for what each one is for
// and why the two predefined roles are both wrong.
var credentialsDatabasePermissions = []string{"firebasedatabase.instances.get", "firebasedatabase.instances.update"}

// The credentials service's database role: the two DATA permissions of the
// instance, the Firebase project, the service's own account as the only
// member, and no condition (0.10.1, ledger #903 — before this the account had
// no realtime-database role at all, so in production the service failed closed
// and refused every call).
//
// Why these two. The service reads the kill switches (config/kill/global,
// config/kill/repos/$slug), the project policy (config/policy/shared,
// config/policy/repos/$slug), a run's outcome node (outcomes/$day/$slug/$run)
// and the credential state another revision wrote (creds/ — marks, current
// nodes, leases, probe leases), and writes the creds/ nodes it owns by
// compare-and-set. Realtime Database IAM has NO path-level scope: a binding is
// per instance and reaches the whole database, so the only question a role can
// answer is which OPERATIONS the account may make, and there are exactly two
// predefined answers:
//
//   - roles/firebasedatabase.viewer is get+list: it cannot write creds/ at
//     all, so the service could not serve a single run.
//   - roles/firebasedatabase.admin is all eight firebasedatabase.instances.*
//     permissions (deploy/terraform/testdata/custom-role-permissions.txt): the
//     two data permissions PLUS list and the instance lifecycle — create,
//     delete, disable, reenable, undelete. The service never creates, deletes
//     or disables a database, and an identity that holds every model
//     credential of the installation must not be able to delete the
//     installation's database.
//
// So the role is the intersection: get (the only read — the same permission
// the viewer grant above relies on, modules/firebase/iam.tf) and update (the
// only write — a realtime-database node has no separate create or delete, and
// update is what admin carries for the budget admins who write /config). A
// third permission is a decision, and this test is where it is made.
//
// The project matters as much as the permissions: the role is declared in the
// FIREBASE project, because that is where the database is (D6), while the
// account is created in the installation's project. A grant in one project to
// a member of another is ordinary cross-project IAM, and it is the shape the
// Firebase module's existing database grants have.
func TestCredentialsDatabaseRoleIsTheTwoDataPermissions(t *testing.T) {
	const path = "gcp/modules/installation/credentials.tf"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	roles := resourceBlocks(t, path, b, "google_project_iam_custom_role")
	// The file declares TWO custom roles since CS11 — this one and the
	// service's predict-only Vertex role (TestTheServiceVertexRoleIsItsOwn) —
	// so the database role is selected by its own role_id rather than by being
	// the only one, and the two names are asserted here so a third role in this
	// file still fails this test.
	var roleNames []string
	for _, r := range roles {
		roleNames = append(roleNames, strings.TrimPrefix(r.name, "google_project_iam_custom_role."))
	}
	slices.Sort(roleNames)
	if want := []string{"credentials_database", "credentials_vertex"}; !slices.Equal(roleNames, want) {
		t.Fatalf("%s declares the custom roles %v, want exactly %v", path, roleNames, want)
	}
	var databaseRole block
	for _, r := range roles {
		if strings.Contains(r.body, `role_id = "`+tf.CredentialsDatabaseRole+`"`) {
			databaseRole = r
		}
	}
	if databaseRole.name == "" {
		t.Fatalf("%s declares no %s: the service's database role is what this test pins", path, tf.CredentialsDatabaseRole)
	}
	role := squash(databaseRole.body)
	for _, want := range []string{
		"project = var.credentials_service.firebase_project", // the database's project, not the installation's
		`role_id = "` + tf.CredentialsDatabaseRole + `"`,
		"count = local.credentials_service_on ? 1 : 0",
	} {
		if !strings.Contains(role, want) {
			t.Errorf("%s: the database role does not hold %q:\n%s", path, want, role)
		}
	}
	// Only the permissions list, so the role's title and role_id cannot stand
	// in for a permission.
	list := regexp.MustCompile(`(?s)permissions\s*=\s*\[([^\]]*)\]`).FindStringSubmatch(databaseRole.body)
	if list == nil {
		t.Fatalf("%s: the database role has no permissions list:\n%s", path, role)
	}
	var got []string
	for _, p := range quotedPerm.FindAllStringSubmatch(list[1], -1) {
		got = append(got, p[1])
	}
	want := slices.Clone(credentialsDatabasePermissions)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s: the database role holds %v, want exactly %v: get is the only read and update the only write, and every other firebasedatabase permission is instance lifecycle the service never uses", path, got, want)
	}
	// The same two, on the Go side, so a cover that accepted a third
	// permission and a module that granted one cannot drift apart: the pin
	// internal/infra/tf keeps (RolePermissions) is the one the confirmation
	// reads.
	if pin := tf.RolePermissions[tf.CredentialsDatabaseRole]; !slices.Equal(pin, want) {
		t.Errorf("tf.RolePermissions[%s] = %v, want exactly %v", tf.CredentialsDatabaseRole, pin, want)
	}
	if !slices.Contains(tf.FugaroRoles, tf.CredentialsDatabaseRole) {
		t.Errorf("tf.FugaroRoles does not name %s, so a grant of this role is refused", tf.CredentialsDatabaseRole)
	}

	// The two bindings: on that role, in that project, one to each service's
	// own account, with no condition and no second member. TWO and not one
	// since mobile plan task P5: the public mobile service reads the kill
	// switches and the pairing policy and writes the device nodes, so it holds
	// this unchanged role in a binding of its own (O1 — whole instance, rules
	// bypassed; the task's one added project-level binding), and the two are
	// rows rather than one row with two members because a plan has to be able
	// to say whose principal a widening was for (internal/infra/tf's
	// isCredentialsMember beside isMobileMember). The file's project grants are
	// split rather than counted: this test's subject is the database role's,
	// selected by its role, and the OTHER three are D1931's two (the prefix
	// accessor and the lister, TestServicePrefixAccessorIsConditioned) and
	// CS11's Vertex binding (TestTheServiceVertexRoleIsItsOwn), named here so a
	// fourth one in this file still fails this test.
	var database []block
	var names, others []string
	for _, g := range resourceBlocks(t, path, b, "google_project_iam_member") {
		if strings.Contains(firstAttr(g.body, "role"), tf.CredentialsDatabaseRole) {
			database = append(database, g)
			names = append(names, g.name)
			continue
		}
		others = append(others, g.name)
	}
	if len(database) != 2 {
		t.Fatalf("%s declares %d grants of %s, want exactly two — the private service's own account and the public mobile service's (P5)", path, len(database), tf.CredentialsDatabaseRole)
	}
	slices.Sort(others)
	if want := []string{"google_project_iam_member.credentials_lister", "google_project_iam_member.credentials_prefix_accessor", "google_project_iam_member.credentials_vertex"}; !slices.Equal(others, want) {
		t.Errorf("%s: the file's project grants are %v and %v, want the database role's two and exactly %v (D1931's two halves and CS11's Vertex role)", path, names, others, want)
	}
	members := map[string]bool{}
	for _, g := range database {
		grant := squash(g.body)
		// The two rows are gated on two expressions, and the mobile one's is the
		// stricter (mobile_service.tf's local: credentials_service_on AND the
		// mobile switch). Which row is which is read off its own member below —
		// the private service's account or the mobile service's — so a row that
		// carried the other's gate would be created for a service that is not
		// there: an account no switch made, or a public endpoint with no
		// database reach.
		gate := "count = local.credentials_service_on ? 1 : 0"
		if strings.Contains(firstAttr(g.body, "member"), "google_service_account.mobile") {
			gate = "count = local.mobile_service_on ? 1 : 0"
		}
		for _, want := range []string{
			"project = var.credentials_service.firebase_project",
			`role = "projects/${var.credentials_service.firebase_project}/roles/` + tf.CredentialsDatabaseRole + `"`,
			gate,
		} {
			if !strings.Contains(grant, want) {
				t.Errorf("%s: %s does not hold %q:\n%s", path, g.name, want, grant)
			}
		}
		if strings.Contains(grant, "condition") {
			t.Errorf("%s: %s carries a condition: Realtime Database IAM has no path-level scope, so a condition here would be a fence that looks like one and is not (the reasoning Q6 used for the bundle's accessor):\n%s", path, g.name, grant)
		}
		// The role is named literally rather than read from the role resource:
		// google_project_iam_custom_role's name is computed, so the reference
		// reaches a plan as an unknown role and the cover could no longer say
		// which role the grant is (tf's checkGrant, the unknown-role arm).
		if roleAttr := firstAttr(g.body, "role"); strings.Contains(roleAttr, "google_project_iam_custom_role.") {
			t.Errorf("%s: %s reads its role from the role resource (%s), which a plan sees as unknown:\n%s", path, g.name, roleAttr, grant)
		}
		members[firstAttr(g.body, "member")] = true
	}
	// ... and the two members are exactly the two services' own accounts: the
	// role is not granted to a person, to a job account or to a second account
	// of either service.
	wantMembers := map[string]bool{
		"google_service_account.credentials[0].member": true,
		"google_service_account.mobile[0].member":      true,
	}
	if !maps.Equal(members, wantMembers) {
		t.Errorf("%s: the database role's members are %v, want exactly %v — one binding per service, and no other principal may read or write this database through it", path, slices.Sorted(maps.Keys(members)), wantMembers)
	}

	// No predefined database role anywhere in the tree is granted to either
	// service's account: the whole point of the custom role is that the two
	// predefined ones are wrong for it, and a second binding of
	// roles/firebasedatabase.admin would hand it the instance lifecycle. Both
	// accounts are counted — the credentials service's and, since P5, the
	// public mobile service's, whose whole project reach is the same one role
	// — so a grant to either written in another file fails here.
	n := 0
	walk(t, func(p string, fb []byte) {
		if !strings.HasSuffix(p, ".tf") {
			return
		}
		for _, blk := range allResourceBlocks(t, p, fb) {
			if !strings.HasPrefix(blk.typ, "google_project_iam_") || !strings.Contains(blk.body, "credentials") {
				continue
			}
			if !regexp.MustCompile(`(credentials(_database|\[0\])|mobile(_database|\[0\]))`).MatchString(blk.body) {
				continue
			}
			n++
			if !strings.HasPrefix(p, "gcp/modules/installation/credentials.tf") {
				t.Errorf("%s: %s grants a project role to the credentials service or the public mobile service (%s): their whole reach is the bundle's accessor, its own database role and the devices' signer, all in credentials.tf and mobile_service.tf", p, blk.name, squash(blk.body))
			}
		}
	})
	if n == 0 {
		t.Errorf("no project grant naming the credentials service was found: this test is not reading the tree")
	}
}

// TestTheServiceVertexRoleIsItsOwn is CS11's cloud half: a chain whose models
// are served on Vertex is called by the credentials service on the service's
// own installation identity (D3174), so the account that holds every model
// credential of the installation needs exactly one permission — a predict on
// one of this project's endpoints — and the job needs none.
//
// Why a custom role and never a predefined one. The narrowest predefined role
// that could call Vertex is roles/aiplatform.user, and it is not narrow: it
// carries endpoints.predict beside the platform's reads, the model registry,
// the tuning jobs and the pipelines. A service holding every credential of the
// installation must not hold that; the role here is the one permission the
// call needs and nothing else, and its permission list is pinned both in
// credentials.tf and in internal/infra/tf's RolePermissions (the pin the
// confirmation reads), the way the database role's pair is.
//
// The three facts that keep the grant to its own case, each of which this test
// reads: the project is var.project — the installation's, where apis.tf turns
// the Vertex API on, and NOT the Firebase project the database role is
// declared in — the role is spelled as the literal path a custom role needs at
// plan time (a reference would reach the plan as an unknown role and the cover
// could not say which role the grant is), and the gate is
// local.credentials_vertex_on, which is credentials_service_on AND
// enable_vertex: a predict permission in a project whose API is not enabled,
// or for a service that is not deployed, is a grant on nothing.
func TestTheServiceVertexRoleIsItsOwn(t *testing.T) {
	const path = "gcp/modules/installation/credentials.tf"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	var role block
	for _, r := range resourceBlocks(t, path, b, "google_project_iam_custom_role") {
		if strings.Contains(r.body, `role_id = "`+tf.CredentialsVertexRole+`"`) {
			role = r
		}
	}
	if role.name == "" {
		t.Fatalf("%s declares no %s: the credentials service's Vertex permission is a role of its own (D3174)", path, tf.CredentialsVertexRole)
	}
	if got := firstAttr(role.body, "project"); !strings.Contains(got, "var.project") {
		t.Errorf("%s: the Vertex role is declared on %q, want var.project — the installation's own project, where apis.tf enables the Vertex API, and not the Firebase project the database role lives in", path, got)
	}
	for _, want := range []string{
		"project = var.project",
		`role_id = "` + tf.CredentialsVertexRole + `"`,
		"count = local.credentials_vertex_on ? 1 : 0",
	} {
		if !strings.Contains(squash(role.body), want) {
			t.Errorf("%s: the Vertex role does not hold %q:\n%s", path, want, squash(role.body))
		}
	}
	list := regexp.MustCompile(`(?s)permissions\s*=\s*\[([^\]]*)\]`).FindStringSubmatch(role.body)
	if list == nil {
		t.Fatalf("%s: the Vertex role has no permissions list:\n%s", path, squash(role.body))
	}
	var got []string
	for _, p := range quotedPerm.FindAllStringSubmatch(list[1], -1) {
		got = append(got, p[1])
	}
	slices.Sort(got)
	want := []string{"aiplatform.endpoints.predict"}
	if !slices.Equal(got, want) {
		t.Errorf("%s: the Vertex role holds %v, want exactly %v: the :rawPredict a served Claude call makes is the one call this account may make, and every other aiplatform permission — the platform's reads, the model registry, the tuning and pipeline jobs — is reach the credential holder must not have", path, got, want)
	}
	// The same one, on the Go side, so a cover that accepted a second
	// permission and a module that granted one cannot drift apart.
	if pin := tf.RolePermissions[tf.CredentialsVertexRole]; !slices.Equal(pin, want) {
		t.Errorf("tf.RolePermissions[%s] = %v, want exactly %v", tf.CredentialsVertexRole, pin, want)
	}
	if !slices.Contains(tf.FugaroRoles, tf.CredentialsVertexRole) {
		t.Errorf("tf.FugaroRoles does not name %s, so a grant of this role is refused", tf.CredentialsVertexRole)
	}

	// The binding: one, to the service's own account, on the installation's
	// project, with the literal role path and no condition.
	var bindings []block
	for _, g := range resourceBlocks(t, path, b, "google_project_iam_member") {
		if strings.Contains(firstAttr(g.body, "role"), tf.CredentialsVertexRole) {
			bindings = append(bindings, g)
		}
	}
	if len(bindings) != 1 {
		t.Fatalf("%s declares %d bindings of %s, want exactly one — the credentials service's own account (D3174: the call goes out as the service, never as a job)", path, len(bindings), tf.CredentialsVertexRole)
	}
	grant := squash(bindings[0].body)
	for _, want := range []string{
		"project = var.project",
		`role = "projects/${var.project}/roles/` + tf.CredentialsVertexRole + `"`,
		"member = google_service_account.credentials[0].member",
		"count = local.credentials_vertex_on ? 1 : 0",
	} {
		if !strings.Contains(grant, want) {
			t.Errorf("%s: %s does not hold %q:\n%s", path, bindings[0].name, want, grant)
		}
	}
	if strings.Contains(grant, "condition") {
		t.Errorf("%s: %s carries a condition: the role's permission list is the whole fence, and a condition here would be a second, weaker statement of it", path, bindings[0].name)
	}
	if roleAttr := firstAttr(bindings[0].body, "role"); strings.Contains(roleAttr, "google_project_iam_custom_role.") {
		t.Errorf("%s: %s reads its role from the role resource (%s), which a plan sees as unknown:\n%s", path, bindings[0].name, roleAttr, grant)
	}

	// The gate, spelled out: the service's own boolean AND the Vertex fact. A
	// role created for a project whose API is not enabled is a permission on a
	// service the project does not have, and the two resources must not be the
	// file's only ones created without the first boolean (D147).
	gate := regexp.MustCompile(`(?m)^\s*credentials_vertex_on\s*=\s*(.+)$`).FindStringSubmatch(string(b))
	if gate == nil {
		t.Fatalf("%s declares no local.credentials_vertex_on: the two Vertex resources are gated on it and the gate is what keeps them to a project that names Vertex", path)
	}
	for _, want := range []string{"local.credentials_service_on", "var.enable_vertex"} {
		if !strings.Contains(gate[1], want) {
			t.Errorf("%s: local.credentials_vertex_on = %q, want credentials_service_on AND enable_vertex — a role and a binding where the service is not deployed, or where the project's Vertex API is off, are resources nothing asked for", path, strings.TrimSpace(gate[1]))
		}
	}

	// No predefined Vertex role anywhere in this file, to the credentials
	// account or to anyone else: roles/aiplatform.user is the release-1 grant a
	// JOB holds under budget.mode: observe (X8 retires it), and handing it to
	// the service as well would hand the credential holder the whole platform.
	if regexp.MustCompile(`"(roles/aiplatform\.[A-Za-z]+)"`).MatchString(stripComments(string(b))) {
		t.Errorf("%s grants a predefined Vertex role: the service's reach is its own one-permission role (%s), never roles/aiplatform.user", path, tf.CredentialsVertexRole)
	}
}

// TestMobileServiceNamesAreTheGoSpellings holds the public mobile service's own
// two literals to the Go constants that read them (mobile plan task P5; D2782
// as amended by F31, O8).
//
// Why they are literals of the module at all. The service is the installation's
// one endpoint anybody may call, and the account behind it is the one identity
// of this tree that may sign a token for any uid (signJwt on the devices'
// signer; internal/infra/tf's mobileMinterGrant is what narrows that grant's
// target). A name an operator's hand-edited tfvars could move is a name a
// review screen cannot read, so neither is a member of var.credentials_service:
// a reader of a plan sees the endpoint and the principal serving it, and the
// constants below are what internal/infra/tf matches that plan against
// (MobileAccountID, isMobileMember; MobileServiceName, the attributes dispatch).
//
// The falsifiable half reads each literal off its own BLOCK, with comments
// stripped (resourceBlocks), so the header sentences of mobile_service.tf
// cannot satisfy it — the same shape TestVoiceProviderKeysContainerIsTheGoSpelling
// uses for the hop's one string, and for the same reason: two languages, one
// fact, and nothing but a test can hold them together.
//
// Mutation (verified, run and restored): writing the account_id as
// "fugaro-mobiles" (one letter off) fails here and in internal/infra, and the
// service's name likewise.
func TestMobileServiceNamesAreTheGoSpellings(t *testing.T) {
	const path = "gcp/modules/installation/mobile_service.tf"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	account, service := "", ""
	for _, blk := range resourceBlocks(t, path, b, "google_service_account") {
		if blk.name == "google_service_account.mobile" {
			account = firstAttr(blk.body, "account_id")
		}
	}
	if account == "" {
		t.Fatalf("%s declares no google_service_account.mobile: it is the principal the plan must show as the one that may sign a device token", path)
	}
	if account != strconv.Quote(tf.MobileAccountID) {
		t.Errorf("%s: the mobile service's account is %s, internal/infra/tf's MobileAccountID is %q. internal/infra/tf reads a principal's KIND off a plan's member string — isMobileMember matches exactly this ID in one of the run's projects — so a drift between the two spellings leaves the account classifying as an ordinary one, which is the single thing this account's kind exists to keep it out of", path, account, tf.MobileAccountID)
	}

	for _, blk := range resourceBlocks(t, path, b, "google_cloud_run_v2_service") {
		if blk.name == "google_cloud_run_v2_service.mobile" {
			service = firstAttr(blk.body, "name")
		}
	}
	if service == "" {
		t.Fatalf("%s declares no google_cloud_run_v2_service.mobile: the public endpoint is the subject of this file", path)
	}
	if service != strconv.Quote(tf.MobileServiceName) {
		t.Errorf("%s: the mobile service is named %s, internal/infra/tf's MobileServiceName is %q. The name is how internal/infra/tf routes a plan's service change to this service's rules (the attributes dispatch, keyed on cloudRunServiceName), so a drift sends this service's plan through the private service's rules — the pairing of a public endpoint with a private one's configuration, in a plan nobody would read twice", path, service, tf.MobileServiceName)
	}

	// ... and the public binding names THAT resource rather than a second
	// spelling of the name: a member grant on a string that happens to read the
	// same is a binding on a service the module does not track, which is how a
	// public endpoint outlives the resource it was reviewed with.
	binding := ""
	for _, blk := range resourceBlocks(t, path, b, "google_cloud_run_v2_service_iam_member") {
		if blk.name == "google_cloud_run_v2_service_iam_member.mobile_public" {
			binding = squash(blk.body)
		}
	}
	if binding == "" {
		t.Fatalf("%s declares no google_cloud_run_v2_service_iam_member.mobile_public: this service is reached without one by nobody", path)
	}
	for _, want := range []string{
		`member = "allUsers"`,
		`role = "roles/run.invoker"`,
		"name = google_cloud_run_v2_service.mobile[0].name",
		"count = local.mobile_service_on ? 1 : 0",
	} {
		if !strings.Contains(binding, want) {
			t.Errorf("%s: the public binding does not hold %q:\n%s", path, want, binding)
		}
	}
	if strings.Contains(binding, "condition") {
		t.Errorf("%s: the public binding carries a condition. Cloud Run IAM has no per-request condition here and everyone admitted is admitted by design (the process verifies the device's token before any route acts), so a condition is a fence that looks like one:\n%s", path, binding)
	}
}

// TestMobileServiceIsOffUntilTheImagesModeExists holds the public mobile
// service behind its switch (mobile plan task P5; D2782 as amended by F31, O8).
//
// What it is for. The module starts that service's container with
// `credentials serve --mobile`, and the flag is I1's: a released credentials
// image today runs no such mode, so cobra answers `unknown flag: --mobile`, the
// revision never becomes ready and the apply that created it fails. The
// service, its account, its public invoker binding and credentials.tf's
// database binding for it are therefore all created on ONE local
// (mobile_service_on), which is the credentials service's own switch AND
// var.enable_mobile_service — off by default, with no key `fugaro update`
// writes, so nothing this release does starts the service.
// internal/cli's TestMobileServiceIsOffUntilThisBinaryRunsIt is the other half
// of this: it runs the argv through the real command tree and fails while the
// switch and the binary disagree.
//
// Every resource of the file is checked, not the ones a hand-written list names:
// a resource added here and gated on something wider is exactly the failure
// this test is for, and the file's own signJwt row is gone from it
// (mobile_token_minter moved to iam.tf of the Firebase root), which the check
// below states.
//
// Mutation (verified, run and restored): relaxing the local to
// `local.credentials_service_on` fails the local's comparison, and swapping the
// mobile local back to the credentials one on any single resource fails that
// resource's.
func TestMobileServiceIsOffUntilTheImagesModeExists(t *testing.T) {
	const (
		path          = "gcp/modules/installation/mobile_service.tf"
		credentialsTF = "gcp/modules/installation/credentials.tf"
		rootVars      = "gcp/roots/installation/variables.tf"
		rootMain      = "gcp/roots/installation/main.tf"
	)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body := stripComments(string(b))
	m := regexp.MustCompile(`(?m)^\s*mobile_service_on\s*=\s*(.+?)\s*$`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("%s has no local mobile_service_on: every resource of this file is gated on it, and without it the mobile service is created whenever the credentials service is", path)
	}
	if want := "local.credentials_service_on && var.enable_mobile_service"; m[1] != want {
		t.Errorf("%s: mobile_service_on is %q, want %q. The conjunction is the whole of the rule: this service is the credentials service's own image and can exist only beside it, and var.enable_mobile_service is what keeps it off until the released image runs the mode its container is started in", path, m[1], want)
	}

	// The file's resource blocks, by address: exactly the three this task's
	// acceptance names, each gated on the local.
	const gate = "count = local.mobile_service_on ? 1 : 0"
	seen := map[string]bool{}
	for _, typ := range []string{"google_service_account", "google_cloud_run_v2_service", "google_cloud_run_v2_service_iam_member", "google_service_account_iam_member"} {
		for _, blk := range resourceBlocks(t, path, b, typ) {
			seen[blk.name] = true
			if squashed := squash(blk.body); !strings.Contains(squashed, gate) {
				t.Errorf("%s: %s does not hold %q, so it is created outside the switch:", path, blk.name, gate)
			}
		}
	}
	for _, want := range []string{
		"google_service_account.mobile",
		"google_cloud_run_v2_service.mobile",
		"google_cloud_run_v2_service_iam_member.mobile_public",
	} {
		if !seen[want] {
			t.Errorf("%s declares no %s: this test reads the gate of every resource of the file, so a missing one would pass it by not being there", path, want)
		}
	}
	// ... and the signJwt is NOT among them: a service-account grant of this
	// file would be a binding planned by a root that `fugaro update` applies
	// BEFORE the Firebase root that creates the account (internal/cli/
	// init_stages.go), which is the 404 this file's header points at iam.tf's
	// mobile_token_minter for.
	if seen["google_service_account_iam_member.mobile_token_minter"] {
		t.Errorf("%s declares google_service_account_iam_member.mobile_token_minter again: the grant belongs with the signer it is on and the role it names (gcp/modules/firebase/iam.tf), because the account it is bound to is created by that root and this one is applied first", path)
	}

	// The database binding, one file over: the same local, so the account's
	// whole reach is created and removed with the service.
	cb, err := os.ReadFile(credentialsTF)
	if err != nil {
		t.Fatal(err)
	}
	db := ""
	for _, blk := range resourceBlocks(t, credentialsTF, cb, "google_project_iam_member") {
		if blk.name == "google_project_iam_member.mobile_database" {
			db = squash(blk.body)
		}
	}
	if db == "" {
		t.Fatalf("%s declares no google_project_iam_member.mobile_database: the public service reads the kill switches and writes the device nodes under the rules' floor, and without this binding it answers a refusal to every pairing (O1)", credentialsTF)
	}
	if !strings.Contains(db, gate) {
		t.Errorf("%s: google_project_iam_member.mobile_database does not hold %q, so a plan could bind a role to an account no switch created — which IAM accepts and the apply fails on", credentialsTF, gate)
	}

	// The root's own two sides: the variable (a bool, off, never null) and the
	// pass-through, which is what makes a hand-edited tfvars able to turn this
	// on and what internal/cli's test reads a default out of.
	rb, err := os.ReadFile(rootVars)
	if err != nil {
		t.Fatal(err)
	}
	decl := ""
	for _, m := range regexp.MustCompile(`(?s)variable "enable_mobile_service" \{(.*?)\n\}`).FindAllStringSubmatch(string(rb), -1) {
		decl = m[1]
	}
	if decl == "" {
		t.Errorf("%s declares no variable enable_mobile_service: the module's switch would then be a value no tfvars can set, and the release that lands the mode (I1) would have to edit the module instead of the installation", rootVars)
	}
	for _, want := range []string{"type     = bool", "default  = false", "nullable = false"} {
		if decl != "" && !strings.Contains(decl, want) {
			t.Errorf("%s: enable_mobile_service does not hold %q:\n%s", rootVars, want, decl)
		}
	}
	rm, err := os.ReadFile(rootMain)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stripComments(string(rm)), "enable_mobile_service     = var.enable_mobile_service") {
		t.Errorf("%s does not pass enable_mobile_service to the module, so the root's variable is a switch nothing reads", rootMain)
	}
}

// TestDeviceSignerIsOneSpelling holds the devices' signer account and the one
// grant that names it together (mobile plan task P5; D2782 as amended by F31,
// O1, O8). Both sides are in the FIREBASE module's own iam.tf — the account
// beside the runs' signer, and the public mobile service's signJwt on it — and
// that is the fix of a review finding rather than a preference: the grant was
// written in the installation root at first, and `fugaro update` applies THAT
// root before the Firebase stage (internal/cli/init_stages.go), so the plan
// that first carried it bound a role on an account the Firebase root had not
// created yet and the apply failed with a 404. Written where the signer is
// created, the plan that carries the grant is also the plan that creates what
// it is on.
//
// Why the two literals, and why that is not a smell to remove. The resource
// `google_service_account.device_signer[0].name` and
// `google_project_iam_custom_role.token_minter.name` are COMPUTED, so a grant
// written with them reaches a plan as an unknown string: a principal and a role
// no review screen can read, which internal/infra/tf's cover refuses
// (mobileMinterGrant). The literals are therefore what makes the plan readable,
// and this test is what holds them to the resources they stand for — the failure
// it makes impossible is a grant on an account nothing creates, which IAM
// accepts and the first device's token then fails on.
//
// The role is the literal `fugaroTokenMinter`, the ID internal/infra's
// FirebaseNames writes into the Firebase root's tfvars as names.minter_role_id
// and the ID the installation root's own signJwt row on the runs' signer spells
// too (orchestrator.tf, section 4.3, pinned by the module's own test). One
// Firebase root declares one token-minter role, and the two roots' rows name it
// the way this tree names every project role a plan has to be readable through:
// a literal, of the file that reads it
// (TestIAMResourcesUseKnownExpressions holds it to tf.FugaroRoles, the roles
// the modules create).
//
// Mutation (verified, run and restored): renaming the account in the grant alone
// fails here; so does dropping the count (the two resources would be created on
// every Firebase project, including one whose installation runs no mobile
// service).
func TestDeviceSignerIsOneSpelling(t *testing.T) {
	const path = "gcp/modules/firebase/iam.tf"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const off = `var.mobile_account == "" ? 0 : 1`
	device := ""
	for _, blk := range resourceBlocks(t, path, b, "google_service_account") {
		if blk.name != "google_service_account.device_signer" {
			continue
		}
		device = squash(blk.body)
		if project := firstAttr(blk.body, "project"); project != "var.project" {
			t.Errorf("%s: the device signer is created in %s. var.project of the Firebase root IS the Firebase project, which is the whole reason this second account exists: the Auth API accepts a custom token only from an account of the project the user lives in", path, project)
		}
	}
	if device == "" {
		t.Fatalf("%s declares no google_service_account.device_signer: the mobile service's one signJwt is on an account of the Firebase project, and this is where that account is created", path)
	}
	if !strings.Contains(device, "account_id = "+strconv.Quote(tf.DeviceSignerAccountID)) {
		t.Errorf("%s: the devices' signer is not %q, internal/infra/tf's DeviceSignerAccountID: the grant below spells that ID out as a literal of the same file, so the two are one fact in two spellings", path, tf.DeviceSignerAccountID)
	}
	if !strings.Contains(device, "count = "+off) {
		t.Errorf("%s: google_service_account.device_signer is not created on var.mobile_account, so a Firebase project whose installation runs no mobile service would carry a signer key nothing holds a grant on — the first `fugaro update` after this change has to plan nothing new, and that is the switch", path)
	}

	grant := ""
	for _, blk := range resourceBlocks(t, path, b, "google_service_account_iam_member") {
		if blk.name == "google_service_account_iam_member.mobile_token_minter" {
			grant = squash(blk.body)
		}
	}
	if grant == "" {
		t.Fatalf("%s declares no google_service_account_iam_member.mobile_token_minter: without it the public mobile service signs no custom token and no device can ever pair", path)
	}
	for _, want := range []string{
		"count = " + off,
		"service_account_id = \"projects/${var.project}/serviceAccounts/" + tf.DeviceSignerAccountID + "@${var.project}.iam.gserviceaccount.com\"",
		`role = "projects/${var.project}/roles/fugaroTokenMinter"`,
		"member = \"serviceAccount:${var.mobile_account}\"",
	} {
		if !strings.Contains(grant, want) {
			t.Errorf("%s: the signJwt grant on the devices' signer does not hold %q:\n%s", path, want, grant)
		}
	}
	if strings.Contains(grant, "condition") {
		t.Errorf("%s: the signJwt grant carries a condition. iam.serviceAccounts.signJwt cannot be limited to a claim set — that is the sentence this row must carry — and a condition here would read as one that did:\n%s", path, grant)
	}
	// The role the row's literal names is the role this module declares: the ID
	// is written by internal/infra into names.minter_role_id, and role_id is
	// where the role is created from it. A role_id that drifted from the
	// literal would be a path nothing creates — which IAM accepts and the first
	// device's token then fails on.
	role := ""
	for _, blk := range resourceBlocks(t, path, b, "google_project_iam_custom_role") {
		if blk.name == "google_project_iam_custom_role.token_minter" {
			role = firstAttr(blk.body, "role_id")
		}
	}
	if role != "var.names.minter_role_id" {
		t.Errorf("%s: google_project_iam_custom_role.token_minter declares role_id %s, want var.names.minter_role_id: this module declares the role the grant above names, and internal/infra writes that variable — an installation pinned to a different ID would have the grant name a role nothing creates", path, role)
	}
}

// catalogCheckPath is the installation module's catalog check file: the ONE
// file the job's own account, job and database role live in (D1148, D1554).
// Resources that belong to this job are named here rather than accepted
// anywhere, so a copy of the role or the binding under another name — where the
// account it is meant for could not be read beside it — fails the tests that
// name this path.
const catalogCheckPath = "gcp/modules/installation/catalogcheck.tf"

// catalogLeasePermissions are the ONLY permissions the catalog check job's
// database role may hold (installation/catalogcheck.tf): the instance's two
// data permissions. See TestCatalogCheckLeaseRoleIsTheTwoDataPermissions for
// what each one is for and why both predefined roles are wrong. It is a second
// list and not a shared one with credentialsDatabasePermissions although the
// two hold the same two permissions today: a permission one of the two
// accounts' work grows into must not land on the other by that alone.
var catalogLeasePermissions = []string{"firebasedatabase.instances.get", "firebasedatabase.instances.update"}

// The catalog check job's database role: the two DATA permissions of the
// instance, in the FIREBASE project, named as the literal path a plan can read,
// and bound to the job's own account alone (D1554).
//
// Why the job needs one at all. Each build it submits reserves its estimated
// cost before Cloud Build is asked for it, and the reservation is a lease under
// buildleases/<slug>/<id> in the installation's Firebase database
// (internal/budget/lease_build.go). That family is denied whole to every client
// token by the installation's rules — no token in the installation writes a
// lease — so its writer can only be an IAM identity: the account's access token
// carries the permissions its principals hold, and this role is what those are
// for this account. Without it the job's every build would be refused a lease
// at run time, which is the state this release's own subtests found.
//
// Why these two and not roles/firebasedatabase.admin, which is what the
// installation's coordinator and history accounts hold: Realtime Database IAM
// has no path-level scope, so a binding reaches the whole database and the only
// question a role answers is which OPERATIONS the account may make.
// firebasedatabase.instances.get is the only read there is (the reclaim of a
// lease a dead CLI left, the day's counters and the database's own mark) and
// firebasedatabase.instances.update the only write (a realtime-database node
// has no separate create or delete). admin adds list and the instance LIFECYCLE
// — create, delete, disable, reenable, undelete — which would let a scheduled
// job nobody is watching delete the installation's database, or lift the caps
// it is held to. The two predefined roles are wrong in opposite directions:
// viewer is get+list and cannot write a lease at all.
//
// The project matters as much as the permissions: the role is declared and
// bound in the FIREBASE project, because that is where the database is (D6),
// while the account is created in the installation's project. A grant in one
// project to a member of another is ordinary cross-project IAM, and it is the
// shape the credentials service's database role has. A second role rather than
// a second binding of that one keeps the two accounts' reach from growing by
// each other's needs (tf.RolePermissions pins both lists).
func TestCatalogCheckLeaseRoleIsTheTwoDataPermissions(t *testing.T) {
	b, err := os.ReadFile(catalogCheckPath)
	if err != nil {
		t.Fatal(err)
	}
	roles := resourceBlocks(t, catalogCheckPath, b, "google_project_iam_custom_role")
	if len(roles) != 1 {
		t.Fatalf("%s declares %d custom roles, want the one database role", catalogCheckPath, len(roles))
	}
	role := squash(roles[0].body)
	for _, want := range []string{
		"project = var.catalog_check.firebase_project", // the database's project, not the installation's
		`role_id = "` + tf.CatalogLeaseRole + `"`,
		"count = local.catalog_lease_on ? 1 : 0",
	} {
		if !strings.Contains(role, want) {
			t.Errorf("%s: the database role does not hold %q:\n%s", catalogCheckPath, want, role)
		}
	}
	list := regexp.MustCompile(`(?s)permissions\s*=\s*\[([^\]]*)\]`).FindStringSubmatch(roles[0].body)
	if list == nil {
		t.Fatalf("%s: the database role has no permissions list:\n%s", catalogCheckPath, role)
	}
	var got []string
	for _, p := range quotedPerm.FindAllStringSubmatch(list[1], -1) {
		got = append(got, p[1])
	}
	want := slices.Clone(catalogLeasePermissions)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s: the database role holds %v, want exactly %v: get is the only read and update the only write, and every other firebasedatabase permission is instance lifecycle a nightly check never uses", catalogCheckPath, got, want)
	}
	// The same two on the Go side, so a cover that accepted a third permission
	// and a module that granted one cannot drift apart: the pin
	// internal/infra/tf keeps (RolePermissions) is the one the confirmation
	// reads.
	if pin := tf.RolePermissions[tf.CatalogLeaseRole]; !slices.Equal(pin, want) {
		t.Errorf("tf.RolePermissions[%s] = %v, want exactly %v", tf.CatalogLeaseRole, pin, want)
	}
	if !slices.Contains(tf.FugaroRoles, tf.CatalogLeaseRole) {
		t.Errorf("tf.FugaroRoles does not name %s, so a grant of this role is refused", tf.CatalogLeaseRole)
	}
	// The role is created only where the installation has a database to write
	// leases into: with no Firebase project, the job submits its builds unleased
	// and says so, and a role granted on a project nobody named would be a grant
	// on a guess.
	if !strings.Contains(role, "var.catalog_check.firebase_project") {
		t.Errorf("%s: the database role's project is not the installation's Firebase project:\n%s", catalogCheckPath, role)
	}

	// The one binding: on that role, in that project, to the job's own account,
	// with no condition and no second member.
	grants := resourceBlocks(t, catalogCheckPath, b, "google_project_iam_member")
	var lease *block
	for i := range grants {
		if grants[i].name == "google_project_iam_member.catalog_lease" {
			lease = &grants[i]
		}
	}
	if lease == nil {
		t.Fatalf("%s declares no google_project_iam_member.catalog_lease: the job's database role is bound to nothing", catalogCheckPath)
	}
	grant := squash(lease.body)
	for _, want := range []string{
		"project = var.catalog_check.firebase_project",
		`role = "projects/${var.catalog_check.firebase_project}/roles/` + tf.CatalogLeaseRole + `"`,
		"member = google_service_account.catalog_check[0].member",
		"count = local.catalog_lease_on ? 1 : 0",
	} {
		if !strings.Contains(grant, want) {
			t.Errorf("%s: the database grant does not hold %q:\n%s", catalogCheckPath, want, grant)
		}
	}
	if strings.Contains(grant, "condition") {
		t.Errorf("%s: the database grant carries a condition: Realtime Database IAM has no path-level scope, so a condition here would be a fence that looks like one and is not:\n%s", catalogCheckPath, grant)
	}
	// The role is named literally rather than read from the role resource:
	// google_project_iam_custom_role's name is computed, so the reference
	// reaches a plan as an unknown role and the cover could no longer say which
	// role the grant is (tf's checkGrant, the unknown-role arm).
	if roleAttr := firstAttr(lease.body, "role"); strings.Contains(roleAttr, "google_project_iam_custom_role.") {
		t.Errorf("%s: the database grant reads its role from the role resource (%s), which a plan sees as unknown:\n%s", catalogCheckPath, roleAttr, grant)
	}

	// No predefined database role anywhere in the tree is granted to this job's
	// account: the whole point of the custom role is that admin would hand an
	// unattended job the instance lifecycle, and a plan that granted it would be
	// refused by tf's cover and not by this test alone.
	n := 0
	walk(t, func(p string, fb []byte) {
		if !strings.HasSuffix(p, ".tf") {
			return
		}
		for _, blk := range allResourceBlocks(t, p, fb) {
			if !strings.HasPrefix(blk.typ, "google_project_iam_") || !strings.Contains(blk.body, "catalog_check") {
				continue
			}
			for _, r := range quotedRoleRE.FindAllStringSubmatch(blk.body, -1) {
				if strings.HasPrefix(r[1], "roles/firebasedatabase.") {
					t.Errorf("%s: %s grants the predefined %s to the catalog check job: its database reach is %s in %s and nothing else", p, blk.name, r[1], tf.CatalogLeaseRole, catalogCheckPath)
				}
			}
			n++
		}
	})
	if n == 0 {
		t.Errorf("no project grant naming the catalog check job was found: this test is not reading the tree")
	}
}

// The workspace root's database role (W3 of the workspaces plan): the two DATA
// permissions of the instance, in the workspace's own project, named as the
// literal path a plan can read, and bound to the workspace's own service
// account alone.
//
// Why these two, and why a custom role at all. The workspace's own service
// reads the record at workspaces/<name>, the admitted-token hashes (D1296) and
// the member ledgers the alarm compares, and writes the meter (W7). Realtime
// Database IAM has NO path-level scope — a grant is per instance and reaches
// the whole database (spec §8) — so the only question a role can answer is
// which OPERATIONS the account may make, and there are exactly two predefined
// answers:
//
//   - roles/firebasedatabase.viewer is get+list: it cannot write the meter at
//     all, so the workspace's own service could not settle a call.
//   - roles/firebasedatabase.admin is all eight firebasedatabase.instances.*
//     permissions (testdata/custom-role-permissions.txt): the two data
//     permissions PLUS list and the instance lifecycle — create, delete,
//     disable, reenable, undelete. Nothing in this design creates, deletes or
//     disables a database, and the account that holds the workspace's record
//     and the hashes of its admitted tokens must not be the one that can
//     destroy the database they live in. It is also a role that reaches the
//     budget backend, which this tree refuses outside the Firebase module
//     (backendRoleRE), as the credentials service's database role found out.
//
// So the role is the intersection: get (the only read) and update (the only
// write — a realtime-database node has no separate create or delete). A third
// permission is a decision, and this test is where it is made.
func TestWorkspaceDatabaseRoleIsTheTwoDataPermissions(t *testing.T) {
	b, err := os.ReadFile(workspaceRolePath)
	if err != nil {
		t.Fatal(err)
	}
	roles := resourceBlocks(t, workspaceRolePath, b, workspaceRoleType)
	if len(roles) != 1 {
		t.Fatalf("%s declares %d custom roles, want the one database role the workspace's own service holds", workspaceRolePath, len(roles))
	}
	role := squash(roles[0].body)
	for _, want := range []string{
		"project = var.project", // the workspace's own project, which is where its database is
		`role_id = "` + tf.WorkspaceDatabaseRoleID + `"`,
	} {
		if !strings.Contains(role, want) {
			t.Errorf("%s: the database role does not hold %q:\n%s", workspaceRolePath, want, role)
		}
	}
	// Only the permissions list, so the role's title and role_id cannot stand
	// in for a permission.
	list := regexp.MustCompile(`(?s)permissions\s*=\s*\[([^\]]*)\]`).FindStringSubmatch(roles[0].body)
	if list == nil {
		t.Fatalf("%s: the database role has no permissions list:\n%s", workspaceRolePath, role)
	}
	var got []string
	for _, p := range quotedPerm.FindAllStringSubmatch(list[1], -1) {
		got = append(got, p[1])
	}
	want := slices.Clone(tf.WorkspaceDatabasePermissions)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s: the database role holds %v, want exactly %v: get is the only read and update the only write, and every other firebasedatabase permission is instance lifecycle the workspace's own service never uses", workspaceRolePath, got, want)
	}
	// The Go side, so a cover that accepted a third permission and a root that
	// granted one cannot drift apart: WorkspaceDatabasePermissions is what the
	// plan is judged by, and the role is deliberately NOT one of the
	// installation's (tf.RolePermissions and cover.go's grantRules are about an
	// installation's plan; this role is the workspace root's own).
	if !slices.Equal(tf.WorkspaceDatabasePermissions, want) {
		t.Errorf("tf.WorkspaceDatabasePermissions = %v, want exactly %v", tf.WorkspaceDatabasePermissions, want)
	}
	if tf.RolePermissions[tf.WorkspaceDatabaseRoleID] != nil {
		t.Errorf("tf.RolePermissions pins %s: that table is the installation's modules' roles", tf.WorkspaceDatabaseRoleID)
	}
	if slices.Contains(tf.FugaroRoles, tf.WorkspaceDatabaseRoleID) {
		t.Errorf("tf.FugaroRoles names %s: that table is the installation's modules' roles (each pinned in RolePermissions and covered by cover.go's grantRules), and the workspace root's role is covered by WorkspaceNotCovered instead — a row here would admit the role to an installation's plan", tf.WorkspaceDatabaseRoleID)
	}

	// The root's TWO project grants, found by the role each names rather than
	// by position. The first is that role, on the workspace's own project, to
	// the workspace's own account, with no condition and no second member. The
	// second is WC2's (D2971, R6): the one conditioned secretAccessor the same
	// account holds on the personal token containers of the people the
	// workspace's roster names. TestNoProjectLevelSecretAccessor is the
	// tree-level half of that fence — it refuses a project-level accessor
	// anywhere else, and this one unless it carries the condition byte for
	// byte — and the assertions here are what says the same grant is gated on
	// the one boolean, bound to the workspace's account and on the workspace's
	// own project.
	grants := resourceBlocks(t, workspaceRolePath, b, "google_project_iam_member")
	if len(grants) != 2 {
		t.Fatalf("%s declares %d project grants, want exactly two — the database role and the person-token accessor, both to the workspace's own account", workspaceRolePath, len(grants))
	}
	var dbGrant, accessor block
	for _, g := range grants {
		body := squash(g.body)
		switch {
		case strings.Contains(body, `role = "projects/${var.project}/roles/`+tf.WorkspaceDatabaseRoleID+`"`):
			dbGrant = g
		case strings.Contains(body, `role = "`+tf.WorkspaceBundleAccessorRole+`"`):
			accessor = g
		default:
			t.Errorf("%s: %s is neither the database grant nor the person-token accessor:\n%s", workspaceRolePath, g.name, body)
		}
	}
	if dbGrant.name == "" || accessor.name == "" {
		t.Fatalf("%s: the root's two project grants are %q and %q, want the database grant and the person-token accessor", workspaceRolePath, dbGrant.name, accessor.name)
	}
	grant := squash(dbGrant.body)
	for _, want := range []string{
		"project = var.project",
		`role = "projects/${var.project}/roles/` + tf.WorkspaceDatabaseRoleID + `"`,
		"member = google_service_account.workspace.member",
	} {
		if !strings.Contains(grant, want) {
			t.Errorf("%s: the database grant does not hold %q:\n%s", workspaceRolePath, want, grant)
		}
	}
	if strings.Contains(grant, "condition") {
		t.Errorf("%s: the database grant carries a condition (%s): Realtime Database IAM has no path-level scope, so a condition here narrows nothing a reviewer can read and only hides the grant from the cover", workspaceRolePath, grant)
	}
	// The role is named literally rather than read from the role resource:
	// google_project_iam_custom_role's name is computed, so the reference
	// reaches a plan as an unknown role and the cover could no longer say which
	// role the grant is (tf's WorkspaceNotCovered, the unknown-role arm).
	if roleAttr := firstAttr(dbGrant.body, "role"); strings.Contains(roleAttr, "google_project_iam_custom_role.") {
		t.Errorf("%s: the database grant reads its role from the role resource (%s), which a plan sees as unknown:\n%s", workspaceRolePath, roleAttr, grant)
	}

	// WC2's accessor: one grant, gated on the same boolean as the service and
	// the bundle accessor, on the workspace's own project and account, and
	// carrying the fence's own title and expression — the two read out of the
	// Go constants the plan cover compares a plan against, so a plan this root
	// would apply and a plan the cover would accept cannot be two different
	// fences.
	body := squash(accessor.body)
	for _, want := range []string{
		"project = var.project",
		`role = "` + tf.WorkspaceBundleAccessorRole + `"`,
		"member = google_service_account.workspace.member",
		"count = local.credentials_service_on ? 1 : 0",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("%s: the person-token accessor does not hold %q:\n%s", workspaceRolePath, want, body)
		}
	}
	if title := firstAttr(accessor.body, "title"); title != strconv.Quote(gcp.WorkspacePersonTokenConditionTitle) {
		t.Errorf("%s: the person-token accessor is titled %s, want %q (gcp.WorkspacePersonTokenConditionTitle, which internal/infra/tf's cover holds a plan to)", workspaceRolePath, title, gcp.WorkspacePersonTokenConditionTitle)
	}
	if expr := firstAttr(accessor.body, "expression"); expr != strconv.Quote(gcp.WorkspacePersonTokenCondition()) {
		t.Errorf("%s: the person-token accessor's condition is %s, want %q (gcp.WorkspacePersonTokenCondition(), the per-person prefix AND the one name the workspace serves): the prefix alone would hand the account every personal secret of the workspace's project and a wider name would reach another project's container", workspaceRolePath, expr, gcp.WorkspacePersonTokenCondition())
	}
	// No predefined database role is granted to this account anywhere in the
	// tree: the whole point of the custom role is that the two predefined ones
	// are wrong for it, and a second binding of roles/firebasedatabase.admin
	// would hand it the instance lifecycle.
	seen := 0
	walk(t, func(p string, fb []byte) {
		if !strings.HasSuffix(p, ".tf") {
			return
		}
		for _, blk := range allResourceBlocks(t, p, fb) {
			if !strings.HasPrefix(blk.typ, "google_project_iam_") || !strings.Contains(blk.body, "workspace") {
				continue
			}
			if blk.typ != "google_project_iam_custom_role" {
				seen++
			}
			for _, r := range quotedRoleRE.FindAllStringSubmatch(blk.body, -1) {
				if strings.HasPrefix(r[1], "roles/firebasedatabase") {
					t.Errorf("%s: %s grants the predefined %s to the workspace (spec §8: the workspace's own service holds the two data permissions and nothing else)", p, blk.name, r[1])
				}
			}
		}
	})
	if seen == 0 {
		t.Errorf("no grant naming the workspace was found: this test is not reading the tree")
	}
}

// TestTheWorkspaceIAMAccountIsGrantedNowhere is the tree-level half of the
// workspace root's second account (WU3 of
// docs/workspace-projects-users/implementation-plan.md, D2803, F20): Terraform
// grants it nothing and writes no key for it, so no file outside the root that
// creates it may name it, and a member expression for it is refused by the
// allowlist the whole tree is held to.
//
// What the account IS granted is written live by the CLI, never by a plan: a
// member's owner gives it roles/owner on their own project and its Firebase
// project (WU20's Link), and the workspace admins hold its token-creator
// bindings (D2818). Both are audited where they happen (D2811) and neither is
// Terraform's to write — a plan carrying either would put the workspace's
// authority over every linked member into the same apply that converges the
// workspace's own project, under one confirmation.
//
// "Terraform writes no key" is a fact about this tree and not a claim that no
// key can exist: iam.serviceAccounts.actAs (which roles/editor and
// roles/iam.serviceAccountUser carry) and iam.serviceAccountKeys.create (which
// roles/editor resolves to) make one anyway on a project Fugaro does not own
// alone, and constraints/iam.disableServiceAccountKeyCreation is the only
// control that closes the second. What this test reads is the tree's text;
// internal/infra/tf/workspace_test.go's TestWorkspaceRootMakesNoKeyForTheIAMAccount
// reads the root's, and the tftest case beside the root says what the claim is.
func TestTheWorkspaceIAMAccountIsGrantedNowhere(t *testing.T) {
	raw, err := os.ReadFile(workspaceRolePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), workspaceIAMResource) {
		t.Fatalf("%s names no %s: this test is not reading the root it is about, which creates the SA fallback's account", workspaceRolePath, workspaceIAMResource)
	}
	// The only files that may name the account at all: the root that creates it
	// and the outputs that publish its address. A module or another root cannot
	// reference another root's resource, so a mention anywhere else is a string
	// somebody wrote by hand.
	allowed := map[string]bool{
		"gcp/roots/workspace/main.tf":    true,
		"gcp/roots/workspace/outputs.tf": true,
	}
	walk(t, func(path string, b []byte) {
		if !strings.HasSuffix(path, ".tf") || allowed[path] {
			return
		}
		if strings.Contains(stripComments(string(b)), "workspace_iam") {
			t.Errorf("%s names the workspace's IAM account: the SA fallback's account is created by %s and granted nothing by Terraform — its roles/owner on a member and its token creators are written live by the CLI (D2803, D2818)", path, workspaceRolePath)
		}
	})
	if memberAllowed(workspaceRolePath, "google_service_account_iam_member.workspace_iam", "google_service_account.workspace_iam.member") {
		t.Errorf("a member expression of the SA fallback's IAM account is admitted by allowedMemberExprs: Terraform never grants that account, and admitting the expression here would let the next grant of it pass this whole suite")
	}
	code := stripComments(string(raw))
	for _, bad := range []struct{ needle, why string }{
		{"google_service_account_key", "a key resource, and the SA fallback's account is never keyed by Terraform (D2803): a key here is a credential of the account that holds roles/owner on every linked member"},
		{"workspace_iam.member", "a reference to the account as a grant's member"},
		{"google_service_account_iam_member", "a service-account IAM resource: the root's one IAM resource is the project member that binds its database role"},
	} {
		if strings.Contains(code, bad.needle) {
			t.Errorf("%s mentions %s: %s", workspaceRolePath, bad.needle, bad.why)
		}
	}
}

// resourceCountSentence is the sentence in credentials.tf's locals block that
// counts the file's own resources: the number is what the test above reads.
var resourceCountSentence = regexp.MustCompile(`keeps\s+the\s+(\w+)\s+resources\s+of\s+this\s+file`)

// numberWords are the spellings of a count this test reads in prose. The
// range is one..twelve rather than one..ten because credentials.tf's sentence
// reached eleven with CS11's two Vertex resources and twelve with RS3's runs
// bucket grant: a count that outgrows the words has to grow them, or the
// sentence has to move to a decimal.
var numberWords = map[string]int{"one": 1, "two": 2, "three": 3, "four": 4, "five": 5,
	"six": 6, "seven": 7, "eight": 8, "nine": 9, "ten": 10, "eleven": 11,
	"twelve": 12}

// TestServiceHeldSecretsMatchTheCredentialsService pins the four literals in
// modules/workflow/sa.tf — the two model-credential variable names, the
// provider-key prefix and the service-held logical names (empty on this branch,
// the App key alone once C2.2's release fills them) — to internal/config, and
// the drop they drive to the opt-in. Terraform cannot ask Go, so the module
// spells the names out; this test is what keeps the two spellings one rule (the
// TestLauncherConditionPreconditionMatchesGo precedent).
//
// The mutation is any one of the lists: rename a reserved key in Go and the
// module's literal keeps dropping the accessor of a variable no job has, while
// the renamed one keeps it — the job's account then reads a credential the
// service was supposed to be the only holder of. The App key's clause (C2.3)
// is the one the model lists cannot cover: it is a reserved logical name, not
// a variable, so dropping it needs its own list, and a module that spells it
// wrong leaves the job's account with the private key of the installation's
// GitHub App.
//
// The accessor and the mount are one rule and are pinned as one (C2.3, review
// finding F1): job_secret_names drops what the account may not read, and
// job_mounts — the container's own env — drops what it may not mount, which is
// the App key and only the App key, because C1.20 is the task that takes the
// model credentials' mounts away with the runner's switch to the service.
//
// Both of those rules are keyed on service_held_secret_names, and the list is
// EMPTY on this branch (review finding F1): the App key joins it in the release
// that also stops the runner reading the key (C2.2), and until then the job
// keeps the accessor and the mount it needs to run. The pin below is what keeps
// the module's literal and config.ServiceHeldSecretNames one value, so that
// release fills both in one commit — with the module's list filled and Go's
// empty, the plan drops a grant the spec still produces (and the tftest run
// credentials_service_on_github_app_key_stays fails).
func TestServiceHeldSecretsMatchTheCredentialsService(t *testing.T) {
	const path = "gcp/modules/workflow/sa.tf"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	code := stripComments(string(b))

	// quotedList is the strings in the list literal the pattern captures.
	quotedList := func(pattern, what string) []string {
		t.Helper()
		m := regexp.MustCompile(pattern).FindStringSubmatch(code)
		if m == nil {
			t.Fatalf("%s declares no %s list", path, what)
		}
		var got []string
		for _, q := range regexp.MustCompile(`"([^"]*)"`).FindAllStringSubmatch(m[1], -1) {
			got = append(got, q[1])
		}
		slices.Sort(got)
		return got
	}
	equal := func(what string, got, want []string, goName string) {
		t.Helper()
		w := slices.Clone(want)
		slices.Sort(w)
		if !slices.Equal(got, w) {
			t.Errorf("%s: %s = %v, config.%s = %v", path, what, got, goName, want)
		}
	}

	equal("model_secret_env_names",
		quotedList(`model_secret_env_names\s*=\s*\[([^\]]*)\]`, "model_secret_env_names"),
		config.ModelSecretEnvs, "ModelSecretEnvs")
	equal("service_held_secret_names",
		quotedList(`service_held_secret_names\s*=\s*\[([^\]]*)\]`, "service_held_secret_names"),
		config.ServiceHeldSecretNames, "ServiceHeldSecretNames")

	p := regexp.MustCompile(`model_secret_env_prefix\s*=\s*"([^"]*)"`).FindStringSubmatch(code)
	if p == nil || p[1] != config.ProviderKeyEnvPrefix {
		t.Errorf("%s: model_secret_env_prefix = %v, config.ProviderKeyEnvPrefix = %q", path, p, config.ProviderKeyEnvPrefix)
	}

	// And the drop itself, clause by clause: a mount is a credential the
	// service holds exactly when it is a MODEL secret the input says the
	// service serves this repository (is_served_model_secret, B2.3), OR its
	// LOGICAL NAME is one the service holds. Pinning the whole expression is
	// the point — the name clause (C2.3) is the App key, whose variable is a
	// reserved name the model lists must never grow to cover (D145 keeps
	// Bitbucket's token with the job, F7), and the model clause is the one the
	// review's mutation m1 removed (with the prefix gone every
	// FUGARO_PROVIDER_KEY_* secret keeps its job accessor, which is the one
	// thing the opt-in exists to take away). Since B2.3 the model clause is
	// read from the local rather than written here, so that the arms the
	// service serves and the arms the mount drop removes are one answer:
	// TestServesAPIKeyAndOAuthWhenTheModeIsOn and its neighbours in
	// internal/infra/ hold Go's side of it.
	if !strings.Contains(squash(code), "env => local.is_served_model_secret[env] || contains(local.service_held_secret_names, logical)") {
		t.Errorf("%s: is_service_held must be `local.is_served_model_secret[env] || contains(service_held_secret_names, logical)`; a missing clause leaves that credential's accessor with the job (review m1, C2.3):\n%s", path, code)
	}
	if !strings.Contains(squash(code), "env => local.is_run_model_secret[env] || (var.model_secrets_served == \"all\" && startswith(env, local.model_secret_env_prefix))") {
		t.Errorf("%s: is_served_model_secret must be the input's three arms — `all` the named model credentials AND every provider key, `anthropic` the named ones alone, `none` neither; a clause that ignores the input takes a provider key's accessor away from a repository the service serves no provider credential to (D2072, G17, R6):\n%s", path, code)
	}

	// And the one mount those arms leave standing, with Go's half of it: a
	// mixed stage account's own variant job keeps its Claude OAuth mount,
	// because that token is the STAGE's — the runner hands it straight to
	// Anthropic for `review`, `adversarial` and `triage`, the run's gateway
	// never sees those calls, and the service therefore serves nothing of
	// theirs. Taking it would leave the stage with a variable nothing mounted,
	// which every run of such a repository would halt on. The exemption is the
	// `anthropic` arm's alone (Go's dropModelMounts reads it there too), it is
	// keyed on the stage-account fact Go passes down, and the two sides are ONE
	// rule: an account keeping an accessor its mount no longer has is a job
	// Cloud Run refuses to create (C1.20).
	tok := regexp.MustCompile(`claude_oauth_token_env\s*=\s*"([^"]*)"`).FindStringSubmatch(code)
	if tok == nil || tok[1] != config.ReservedSecrets[config.ClaudeOAuthToken] {
		t.Errorf("%s: claude_oauth_token_env = %v, config.ReservedSecrets[config.ClaudeOAuthToken] = %q: the exemption has to read the variable Go exempts, or the module keeps a token Go's drop takes away (C1.20):\n%s", path, tok, config.ReservedSecrets[config.ClaudeOAuthToken], code)
	}
	if !strings.Contains(squash(code), "env => var.workflow.stage_account && env == local.claude_oauth_token_env") {
		t.Errorf("%s: is_stage_account_token must be the stage-account fact AND the Claude token's variable — the fact alone exempts every mount of that job, the variable alone every job's token:\n%s", path, code)
	}
	if !strings.Contains(squash(code), "env => var.model_secrets_served != \"none\" && contains(local.model_secret_env_names, env) && !(var.model_secrets_served == \"anthropic\" && local.is_stage_account_token[env])") {
		t.Errorf("%s: is_run_model_secret must drop the named model credentials and exempt the stage account's Claude OAuth mount from the `anthropic` arm alone — `all` is the cascade, which holds that token too (D143, C1.18):\n%s", path, code)
	}

	// The drop is gated on the opt-in, in the same expression that reads the
	// names: with credentials_service null the set is the workflow's own
	// secret_env and nothing changes (D147). Two gates, one per half (IS6): the
	// credentials the service HOLDS leave where it serves this repository
	// (local.service_serves, false for a `vertex` one, which is handed the
	// address and served nothing of its own), and the FETCHED class leaves
	// wherever the job is handed the address at all — that drop is the run's
	// fetch and not the service's bundle, so a vertex job gives its workflow
	// secrets up like any other (D3326, F17).
	if !strings.Contains(squash(code), jobSecretNamesExpr) {
		t.Errorf("%s: job_secret_names must be the workflow's own secret_env while the credentials service is off, drop the credentials it holds where it serves them, and drop the FETCHED class wherever the job is handed the address:\n%s", path, code)
	}

	// And the grant the job gains: one invoker grant, on the one service the
	// installation names, to the job's own account, unconditioned.
	grants := resourceBlocks(t, path, b, "google_cloud_run_v2_service_iam_member")
	if len(grants) != 1 {
		t.Fatalf("%s declares %d invoker grants on the credentials service, want the job's one", path, len(grants))
	}
	grant := squash(grants[0].body)
	for _, want := range []string{
		"count = var.credentials_service == null ? 0 : 1",
		"name = var.credentials_service.name",
		"location = var.credentials_service.region",
		`role = "roles/run.invoker"`,
		"member = google_service_account.job.member",
	} {
		if !strings.Contains(grant, want) {
			t.Errorf("%s: the job's invoker grant on the credentials service does not hold %q:\n%s", path, want, grant)
		}
	}
	if strings.Contains(grant, "condition") {
		t.Errorf("%s: the job's invoker grant carries a condition; the service's own ID-token check is what decides which of the accounts IAM admits are served (Q6):\n%s", path, grant)
	}

	// And the other half of the same rule (C2.3, review finding F1): the
	// MOUNT goes with the accessor. A container that still declares a secret
	// its account may not read is not a job with one credential too many, it
	// is a job Cloud Run refuses to create -- every GitHub run of an
	// installation that opted in would fail. The two are one expression's
	// halves here, and the tftest run credentials_service_on_github_app_key_
	// stays plans the state this branch ships them in: neither moves, because
	// the list is empty and the job still reads the key.
	if !strings.Contains(squash(code), jobMountsExpr) {
		t.Errorf("%s: job_mounts must keep every mount while the credentials service is off and drop the service-held ones (the App key, the proxied git token) once it is on — and drop the FETCHED class (local.vault_secret_names) wherever the repository is handed the service's ADDRESS, which is one condition wider (IS6, IS9):\n%s", path, code)
	}
	// The container is the consumer of that local, and it is what a missing
	// pass-down would leave out: iterating var.workflow.secret_env instead
	// plans the App key's mount back into a job whose account cannot read it.
	jb, err := fs.ReadFile(FS, "gcp/modules/workflow/job.tf")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(squash(stripComments(string(jb))), `dynamic "env" { for_each = local.job_mounts`) {
		t.Errorf("gcp/modules/workflow/job.tf: the container's secret env must iterate local.job_mounts rather than var.workflow.secret_env, or the App key's mount outlives its accessor (C2.3, F1):\n%s", jb)
	}
}

// jobSecretNamesExpr and jobMountsExpr are the workflow module's two drop
// expressions, squashed byte for byte: the places every test that pins them
// reads them from, so a rewrite of the rule is one edit and not several that
// can drift apart (IS6's own edit is what showed the need). The accessor set
// and the mount are one rule in two spellings — the mount's is the wider one,
// because it names what the accessor set reaches through local.is_service_held
// — and both carry IS6's two gates: local.service_serves for everything the
// service holds, local.service_addressed for the fetched class (D3326, F17).
const (
	jobSecretNamesExpr = "logical if !(local.service_serves && local.is_service_held[env]) && !(local.service_addressed && contains(local.vault_secret_names, logical))"
	jobMountsExpr      = "env => logical if !(local.service_serves && (contains(local.service_held_secret_names, logical) || local.is_proxied_git[env])) && !(local.service_addressed && contains(local.vault_secret_names, logical))"
)

// The `google_secret_manager_secret_iam_member` blocks of the workflow
// module, squashed, by Terraform name.
func workflowSecretGrants(t *testing.T) map[string]string {
	t.Helper()
	const path = "gcp/modules/workflow/sa.tf"
	b, err := fs.ReadFile(FS, path)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, g := range resourceBlocks(t, path, b, "google_secret_manager_secret_iam_member") {
		out[g.name] = squash(g.body)
	}
	return out
}

// TestServiceWorkflowSecretGrantsMatchTheJobsMounts is D2074's guard (B3.3):
// the containers the credentials service's own account may read must be
// exactly the containers this job's env mounts — one grant per mount, and
// neither more nor fewer.
//
// Both directions are a real failure. A mount the service cannot read is a
// fetch that fails for a run the release meant to serve (B3.4); a grant on a
// container no job of this repository mounts is the service holding a reach
// nothing asked it for, which is the shape D2074 chose per-container grants to
// avoid (its rejected alternative, one project-level accessor, cannot tell a
// workflow secret from the git token or the model secrets under the names
// these containers carry).
//
// The two sets are one local in sa.tf — service_secret_names is built FROM
// job_mounts — and this test pins that they are, which the tftest runs cannot:
// a run plans the module with the variables it passes, so a second expression
// that agreed on those and drifted on another shape would pass there. What
// this test refuses is the drift: a grant written out afresh from
// var.workflow.secret_env, a set that outlives a mount some later task drops
// (C2.3's App key, B1.13's proxied token, C1.20's model mounts), or — IS6's own
// direction, and the one this test was rewritten for — a set that outlives a
// mount B3.8's FETCH took off the job: local.vault_secret_names was added back
// here while a run's fetch read this job's own container, and it is not any
// more, because the value a fetch is served now lives in the installation's
// fugaro_p_<name> copy and the service's reach on that grammar is the
// prefix-conditioned grant of D3323 (modules/installation/credentials.tf).
//
// The job's own grant is the other half of the rule and is pinned here too:
// D2074 adds a member to a container, it never moves the job's accessor to the
// service — the job's account and the service's are two readers of the same
// secret, which is exactly what B3.4's fetch forwards to a run.
func TestServiceWorkflowSecretGrantsMatchTheJobsMounts(t *testing.T) {
	const path = "gcp/modules/workflow/sa.tf"
	b, err := fs.ReadFile(FS, path)
	if err != nil {
		t.Fatal(err)
	}
	code := squash(stripComments(string(b)))

	// The set is the mounts' values — the same map job.tf iterates, read here
	// rather than recomputed — and nothing else. B3.8's fetched class is NOT
	// added back (IS6): a grant on the project copy a run's fetch no longer
	// reads is one no run asks for, and that copy is what IS13 retires and
	// deletes. The gate is a `try`, and not the obvious
	// `var.credentials_service == null || var.credentials_service.account == ""`:
	// Terraform's `||` does not short-circuit before 1.12 while these modules
	// require 1.9 (versions.tf), so the `||` form reads an attribute of a null
	// value and fails the plan of every repository root whose switch is off.
	if !strings.Contains(code, `service_secret_names = local.service_serves && try(var.credentials_service.account, "") != "" ? toset(values(local.job_mounts)) : toset([])`) {
		t.Errorf("%s: service_secret_names must be the mounts' own values and nothing else, behind a `try(...) == \"\"` gate — a set built any other way can drift from the containers it has to cover (D2074), a name the flip took off the job is one the service reads in the fugaro_p_ grammar rather than in a per-container grant of ours (IS6, D3323), and a gate that reads var.credentials_service.account under an `||` fails on Terraform 1.9-1.11:\n%s", path, code)
	}

	grants := workflowSecretGrants(t)
	service, ok := grants["google_secret_manager_secret_iam_member.service"]
	if !ok {
		t.Fatalf("%s declares no google_secret_manager_secret_iam_member.service: the credentials service's account holds no reach on a mounted container, and a run's fetch of a secret its job does not mount fails (D2074, B3.4)", path)
	}
	for _, want := range []string{
		"for_each = local.service_secret_names",
		"project = var.project",
		"secret_id = var.secrets[each.value]",
		`role = "roles/secretmanager.secretAccessor"`,
		`member = "serviceAccount:${var.credentials_service.account}"`,
	} {
		if !strings.Contains(service, want) {
			t.Errorf("%s: the service's grant does not hold %q — it must be a SECRET-level secretAccessor, one per mounted container, to the account the installation's outputs carry, and never a project-level accessor:\n%s", path, want, service)
		}
	}
	if strings.Contains(service, "condition") {
		t.Errorf("%s: the service's grant carries a condition. The per-container set of D2074 needs none: it names exactly the containers this job mounts, which no name-prefix fence could do (F34):\n%s", path, service)
	}

	// The job's own grant, untouched: the same set of logical names it had
	// before D2074, still to the job's own account.
	job, ok := grants["google_secret_manager_secret_iam_member.job"]
	if !ok {
		t.Fatalf("%s declares no google_secret_manager_secret_iam_member.job: D2074 adds a reader, and never at the job's expense", path)
	}
	for _, want := range []string{
		"for_each = local.job_secret_names",
		"secret_id = var.secrets[each.value]",
		`role = "roles/secretmanager.secretAccessor"`,
		"member = google_service_account.job.member",
	} {
		if !strings.Contains(job, want) {
			t.Errorf("%s: the job's own grant does not hold %q — the per-container grants of D2074 sit beside it and change nothing about it:\n%s", path, want, job)
		}
	}
}

// TestNoServiceGrantWithoutTheService is the inert half of D2074 (B3.3), and
// the reason the account is optional rather than required.
//
// Two states have to plan no grant at all. The obvious one is the installation
// that has not opted in (the variable null, D147). The other is the one this
// release's inertness rests on: an installation whose outputs were written
// before the account existed, where `fugaro update --repo` reads the outputs
// from state and hands a repository root a service with no account in it. A
// required attribute would fail that root's plan — the whole upgrade is the
// one command (CLAUDE.md's HARD RULE), so a repository nobody can converge is
// the failure this refuses — while an empty one plans what the root planned
// before, and the next apply of the installation fills it in (outputs.tf
// carries it from the service's own account resource).
//
// Both clauses are checked here, and in the module that decides them: the
// grant's for_each is the local, the local is empty under either, and the
// account attribute the member is built from is optional with an empty
// default.
func TestNoServiceGrantWithoutTheService(t *testing.T) {
	const path = "gcp/modules/workflow/sa.tf"
	b, err := fs.ReadFile(FS, path)
	if err != nil {
		t.Fatal(err)
	}
	code := squash(stripComments(string(b)))

	// The one grant for the service's account, and the only member string in
	// the module that spells that account out.
	grants := workflowSecretGrants(t)
	service, ok := grants["google_secret_manager_secret_iam_member.service"]
	if !ok {
		t.Fatalf("%s declares no google_secret_manager_secret_iam_member.service (D2074)", path)
	}
	if !strings.Contains(service, "for_each = local.service_secret_names") {
		t.Errorf("%s: the service's grant must be driven by service_secret_names, which is what the empty cases below empty:\n%s", path, service)
	}
	for name, body := range grants {
		if name == "google_secret_manager_secret_iam_member.service" {
			continue
		}
		if strings.Contains(body, "var.credentials_service.account") {
			t.Errorf("%s: %s grants the service's account a secret too — one grant, one for_each, or an installation with no account can be given one by a path this test does not read (D2074):\n%s", path, name, body)
		}
	}

	if !strings.Contains(code, `local.service_serves && try(var.credentials_service.account, "") != "" ? toset(values(local.job_mounts)) : toset([])`) {
		t.Errorf("%s: service_secret_names must be empty BOTH while the installation has no service and while the service it names has no account in it yet — an empty for_each creates nothing, so both plans are the ones this root planned before D2074 (D147, and the outputs of an installation applied before the account existed). It is `try(...)`, not `var.credentials_service == null || ...`: `||` does not short-circuit before Terraform 1.12, and the `||` form reads an attribute of a null value, which fails the plan of every repository root whose switch is off on 1.9-1.11:\n%s", path, code)
	}

	// And the attribute itself, in the variable the repository root fills from
	// the installation's outputs: optional, empty by default.
	vb, err := fs.ReadFile(FS, "gcp/modules/workflow/variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	vcode := stripComments(string(vb))
	i := regexp.MustCompile(`(?m)^\s*variable\s+"credentials_service"\s*\{`).FindStringIndex(vcode)
	if i == nil {
		t.Fatalf("gcp/modules/workflow/variables.tf declares no credentials_service variable")
	}
	end := matchBrace(vcode, i[1]-1)
	if end < 0 {
		t.Fatalf("gcp/modules/workflow/variables.tf: unbalanced braces in the credentials_service variable")
	}
	body := vcode[i[1]:end]
	if !strings.Contains(squash(body), "account = optional(string, \"\")") {
		t.Errorf("gcp/modules/workflow/variables.tf: credentials_service.account must be optional with an empty default; required would fail the plan of every repository root against an installation whose outputs predate the field, which is the whole upgrade's one command (HARD RULE):\n%s", body)
	}
}

// TestModelSecretsServedValidationMatchesGo is B2.3's mirror of the guard
// above, for the input that decides the MODEL half of the same drop: the three
// arms Go writes (config.ModelSecretsServedValues, from infra.ModelSecretsServed)
// are exactly the three the module's validation accepts, and the default is
// `all`.
//
// Both directions of the drift are a plan that fails on a real installation:
// an arm Go writes and the module refuses fails the plan of the root the run is
// applying -- `fugaro update --repo` is the whole upgrade (CLAUDE.md's HARD
// RULE), so a refusal here is a repository nobody can converge -- and an arm
// the module accepts and Go never writes is a branch no tfvars reaches, which
// is a rule this file claims and the module does not hold. The default is read
// too, and for the third state: a root applied before this input existed plans
// exactly what it planned then, which is the `all` arm.
func TestModelSecretsServedValidationMatchesGo(t *testing.T) {
	const path = "gcp/modules/workflow/variables.tf"
	b, err := fs.ReadFile(FS, path)
	if err != nil {
		t.Fatal(err)
	}
	code := stripComments(string(b))
	i := regexp.MustCompile(`(?m)^\s*variable\s+"model_secrets_served"\s*\{`).FindStringIndex(code)
	if i == nil {
		t.Fatalf("%s declares no model_secrets_served variable", path)
	}
	end := matchBrace(code, i[1]-1)
	if end < 0 {
		t.Fatalf("%s: unbalanced braces in the model_secrets_served variable", path)
	}
	body := code[i[1]:end]

	if !hasAttr(body, "default", `"all"`) {
		t.Errorf("%s: model_secrets_served must default to `all`; a required variable, or any other default, moves the plan of every root whose tfvars was written before the input existed (D2072):\n%s", path, body)
	}
	m := regexp.MustCompile(`contains\(\[([^\]]*)\],\s*var\.model_secrets_served\)`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("%s: model_secrets_served carries no validation on the three arms; an arm Go never writes and a value Go writes and the module refuses are both a plan nobody can apply:\n%s", path, body)
	}
	var got []string
	for _, q := range regexp.MustCompile(`"([^"]*)"`).FindAllStringSubmatch(m[1], -1) {
		got = append(got, q[1])
	}
	want := slices.Clone(config.ModelSecretsServedValues)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s: model_secrets_served accepts %v, config.ModelSecretsServedValues = %v", path, got, want)
	}

	// And B2.7's half: the `anthropic` arm stopped being hypothetical when
	// config.ServiceServedAuths was filled, so the module's own account of
	// WHICH auths get it is held to that list, the way
	// TestServiceHeldSecretsMatchTheCredentialsService holds a names list and
	// TestProxiedGitSecretNamesMatchTheModule holds a per-repository one.
	// Terraform cannot ask Go, so the module's `api-key`/`oauth` is a literal,
	// and the two sides drift in both directions: an auth added to the list and
	// not to the module's words is a repository whose root drops mounts the
	// module's own description does not know about, and a name the module
	// promises and the list does not carry is a claim about a job that keeps
	// every mount. Neither is a plan that fails — which is why nothing else
	// would catch it — and both are wrong where a reader looks.
	var promised []string
	m2 := regexp.MustCompile("`anthropic` for (.*?) one it admits").FindStringSubmatch(string(b))
	if m2 == nil {
		t.Fatalf("%s: the model_secrets_served variable's description no longer says which auths the anthropic arm is for (`anthropic` for an `api-key` or `oauth` one it admits): the flip list is held to that sentence, and a rewrite that drops it removes the only place the module names them", path)
	}
	for _, q := range regexp.MustCompile("`([^`]*)`").FindAllStringSubmatch(m2[1], -1) {
		promised = append(promised, q[1])
	}
	flip := slices.Clone(config.ServiceServedAuths)
	slices.Sort(promised)
	slices.Sort(flip)
	if !slices.Equal(promised, flip) {
		t.Errorf("%s: the anthropic arm's description names %v, config.ServiceServedAuths = %v: B2.7's flip is the list that decides which auths get that arm, so the two have to name the same ones", path, promised, flip)
	}
}

// TestAppKeyAndProxiedGitClausesStayOnTheVariable pins the half of the drop
// B2.3 does NOT move, because moving it would be two regressions at once.
//
// The App key's clause and the proxied repository's are keyed on
// var.credentials_service, which is the INSTALLATION's opt-in (D146), and the
// model clauses are now keyed on the per-repository input (D2072): the input
// answers for one repository, so a clause that read it for a credential the
// service holds for the whole installation would leave the App key's accessor
// with a job whose runner mints through the service (#907's regression), and
// one that read var.credentials_service for a proxied repository's token would
// take it from every Bitbucket repository of an opted-in installation (G9,
// B1.13).
//
// The MOUNT local is pinned in full, and it is where the third claim is: it
// names no model credential and never reads the input. The model mounts are Go's
// to remove (internal/infra's dropModelMounts, whose answer is the same value
// the accessor drop reads), because a mount this module removed for a runner
// that cannot read the service yet would break every run — C1.20's pairing,
// which B2.3 leaves exactly where it is.
func TestAppKeyAndProxiedGitClausesStayOnTheVariable(t *testing.T) {
	const path = "gcp/modules/workflow/sa.tf"
	b, err := fs.ReadFile(FS, path)
	if err != nil {
		t.Fatal(err)
	}
	code := stripComments(string(b))

	local := func(name string) string {
		t.Helper()
		re := regexp.MustCompile(`(?s)\b` + name + `\s*=\s*\{\s*for env, logical in var\.workflow\.secret_env\s*:\s*(env => [^\n]+)`)
		found := re.FindStringSubmatch(code)
		if found == nil {
			t.Fatalf("%s declares no %s local of the per-mount shape", path, name)
		}
		return squash(found[1])
	}

	if got := local("is_service_held"); !strings.Contains(got, "contains(local.service_held_secret_names, logical)") || !strings.Contains(got, "|| local.is_proxied_git[env]") {
		t.Errorf("%s: is_service_held = %s; the App key's clause and the proxied repository's must stay keyed on the installation's opt-in, or the App key outlives the service that mints with it (#907) and a proxied repository's token goes with it (G9)", path, got)
	}
	if got, want := local("job_mounts"), jobMountsExpr; got != want {
		t.Errorf("%s: job_mounts = %s, want %s: the opt-in carries the App key's name and the proxied repository's clause, the ADDRESS carries B3.8's fetched class (IS6), and nothing else is in it — the model mounts are dropped by Go's own spec from the tfvars this module plans (C1.20's pairing), and each clause is the rule written down where its accessor is decided (a tfvars that still names one of those cannot be applied into a job that reads it)", path, got, want)
	}
	if !strings.Contains(squash(code), "logical if !(local.service_serves && local.is_service_held[env])") {
		t.Errorf("%s: the job's accessor set must still be gated on the installation's opt-in for the class the service HOLDS, and on the address for the class it FETCHES (D147, IS6):\n%s", path, code)
	}
	if !strings.Contains(squash(code), "count = var.credentials_service == null ? 0 : 1") {
		t.Errorf("%s: the invoker grant must stay keyed on var.credentials_service: the switch's other conditions decide whether a LAUNCH hands the job the address, never whether the grant exists (D2071):\n%s", path, code)
	}
}

// TestProxiedGitSecretNamesMatchTheModule pins the proxied git flip list to
// the module that has to spell it out — config.ProxiedGitSecretNames and
// modules/workflow/sa.tf's proxied_git_secret_names — and the two clauses it
// drives to the per-repository input they are keyed on (B1.8, D500, G9).
//
// It is the same guard as TestServiceHeldSecretsMatchTheCredentialsService,
// for the list that needs a second one: a git credential the service brokers
// for a PROXIED repository is held for that repository alone (G15: the
// published node's block is the one source of whether a repository is
// proxied), so the job gives up the accessor and the mount only when
// var.bitbucket_proxied is true. Every other Bitbucket repository — of an
// installation that opted in or not — keeps both (G9).
//
// Both sides name the Bitbucket token since the flip (B1.13 part two; 0.26.0,
// the release after the proxy chain's), and
// the test holds them to each other: with the module's list filled and Go's empty
// (or the reverse), one side plans a drop the other does not produce, which is
// the drift this test refuses.
func TestProxiedGitSecretNamesMatchTheModule(t *testing.T) {
	const path = "gcp/modules/workflow/sa.tf"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	code := stripComments(string(b))

	m := regexp.MustCompile(`proxied_git_secret_names\s*=\s*\[([^\]]*)\]`).FindStringSubmatch(code)
	if m == nil {
		t.Fatalf("%s declares no proxied_git_secret_names list", path)
	}
	var got []string
	for _, q := range regexp.MustCompile(`"([^"]*)"`).FindAllStringSubmatch(m[1], -1) {
		got = append(got, q[1])
	}
	want := slices.Clone(config.ProxiedGitSecretNames)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s: proxied_git_secret_names = %v, config.ProxiedGitSecretNames = %v", path, got, config.ProxiedGitSecretNames)
	}

	// local returns the squashed body of a per-mount local: the expression one
	// entry of the map is, which is where both halves of the drop are written.
	local := func(name string) string {
		t.Helper()
		re := regexp.MustCompile(`(?s)\b` + name + `\s*=\s*\{\s*for env, logical in var\.workflow\.secret_env\s*:\s*(env => [^\n]+)`)
		found := re.FindStringSubmatch(code)
		if found == nil {
			t.Fatalf("%s declares no %s local of the per-mount shape", path, name)
		}
		return squash(found[1])
	}

	// The credential is proxied exactly when this repository is (the input) AND
	// its logical name is one the list names. Dropping either half leaves a
	// proxied repository's token with the job — the credential the flip exists
	// to take away — or takes it from a repository the node never admitted.
	if got, want := local("is_proxied_git"), "env => var.bitbucket_proxied && contains(local.proxied_git_secret_names, logical)"; got != want {
		t.Errorf("%s: is_proxied_git = %s, want %s: the drop is per mount and keyed on the repository being proxied AND on the list", path, got, want)
	}

	// The accessor: job_secret_names drops a proxied repository's credential
	// through is_service_held, which is consulted only once the installation
	// has opted in — so an installation without the service keeps every mount
	// and every accessor whatever the node says (G9, D147).
	if got := local("is_service_held"); !strings.HasSuffix(got, "|| local.is_proxied_git[env]") {
		t.Errorf("%s: is_service_held = %s; the job's accessor set must drop a proxied repository's credential (the clause `|| local.is_proxied_git[env]`), or the token the service brokers is still the job's to read", path, got)
	}

	// And the mount goes with the accessor (C2.3, review finding F1): a job
	// whose account may not read a mounted secret is a job Cloud Run refuses to
	// create. The drop is the list AND the input, inside the same opt-in gate
	// as the service-held names — a non-proxied repository of an opted-in
	// installation still mounts its Bitbucket token (G9).
	if got, want := local("job_mounts"), jobMountsExpr; got != want {
		t.Errorf("%s: job_mounts = %s, want %s: the mount must go with the accessor, for a proxied repository only, with B3.8's fetched class as the one further clause — and that one gated on the ADDRESS rather than on the opt-in (IS6)", path, got, want)
	}
}

// TestVaultFetchedClassesMatchTheModule pins the S3 flip's class list to the
// module that has to spell it out — config.VaultFetchedSecretClasses and
// modules/workflow/sa.tf's vault_fetched_secret_classes — and the clauses it
// drives to the two halves they are made of (B3.8, D2072, G17).
//
// It is the same guard as TestProxiedGitSecretNamesMatchTheModule, for a list
// whose member is a CLASS rather than a secret's name: the class is a property
// of the secret (a workflow's own `secrets:`), and whether a class is fetched
// is the flip itself. Go drops the mount (internal/infra's dropVaultMounts,
// whose answer is WorkflowSpec.VaultSecretNames) and the module drops the
// accessor off the same names, so the two sides have to agree on one thing
// twice over: which class is fetched at all, and which names of it this
// workflow contributed. The DROP goes on both sides; the service's own grant
// does not follow it any more (IS6) — the container a fetch reads is the
// installation's fugaro_p_<name> copy, under D3323's prefix-conditioned grant.
//
// The two lists are filled in one commit, and the drift this test refuses is
// silent in both directions: a class filled in Go and not in the module leaves
// a dropped mount whose container the service was never granted (a fetch that
// fails for the run the flip meant to serve), and a class the module names and
// Go does not is a claim about a job that keeps every mount.
//
// The empty list is a state of its own and it is asserted as one: with it empty
// the module's local reads nothing, so the two clauses it feeds cannot drop
// anything — that is the inertness the release before the flip plans, and the
// reason a reader may apply this module before the flip's second commit.
func TestVaultFetchedClassesMatchTheModule(t *testing.T) {
	const path = "gcp/modules/workflow/sa.tf"
	b, err := fs.ReadFile(FS, path)
	if err != nil {
		t.Fatal(err)
	}
	code := stripComments(string(b))

	m := regexp.MustCompile(`vault_fetched_secret_classes\s*=\s*\[([^\]]*)\]`).FindStringSubmatch(code)
	if m == nil {
		t.Fatalf("%s declares no vault_fetched_secret_classes list: the class the credentials service fetches for a switched repository's job is Go's config.VaultFetchedSecretClasses, and this is the module's only account of it", path)
	}
	var got []string
	for _, q := range regexp.MustCompile(`"([^"]*)"`).FindAllStringSubmatch(m[1], -1) {
		got = append(got, q[1])
	}
	want := slices.Clone(config.VaultFetchedSecretClasses)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s: vault_fetched_secret_classes = %v, config.VaultFetchedSecretClasses = %v: the two are filled in one commit, and a list on one side an empty one on the other plans a drop the other does not produce", path, got, config.VaultFetchedSecretClasses)
	}

	// The local is the class gate: the module reads the names Go answered
	// THROUGH the class list, so a list that lost its member (or a local that
	// stopped asking it) leaves the variable unread and the job mounting a
	// secret whose value the runner fetches instead.
	local := func(name string) string {
		t.Helper()
		re := regexp.MustCompile(`(?s)\b` + name + `\s*=\s*(contains\([^\n]+)`)
		found := re.FindStringSubmatch(code)
		if found == nil {
			t.Fatalf("%s declares no %s local of the class-gated shape", path, name)
		}
		return squash(found[1])
	}
	if got, want := local("vault_secret_names"), `contains(local.vault_fetched_secret_classes, "workflow") ? var.workflow.vault_secret_names : []`; got != want {
		t.Errorf("%s: vault_secret_names = %s, want %s: the names Go answers for this workflow are read through the class list, so an empty list leaves every mount and every accessor exactly where B3.3 put them (D147, D2072)", path, got, want)
	}

	// Both halves of the drop, and they are one rule: the accessor goes with
	// the mount (a job whose account may not read a mounted secret is a job
	// Cloud Run refuses to create, C2.3), and both are read off the class-gated
	// names rather than off var.workflow.secret_env, which Go has already
	// emptied of them.
	mounts := func(name string) string {
		t.Helper()
		re := regexp.MustCompile(`(?s)\b` + name + `\s*=\s*(?:toset\(\[)?\{?\s*for env, logical in var\.workflow\.secret_env\s*:\s*(env => [^\n]+|logical if [^\n]+)`)
		found := re.FindStringSubmatch(code)
		if found == nil {
			t.Fatalf("%s declares no %s of the per-mount shape", path, name)
		}
		return squash(found[1])
	}
	if got := mounts("job_secret_names"); !strings.Contains(got, "!(local.service_addressed && contains(local.vault_secret_names, logical))") {
		t.Errorf("%s: job_secret_names = %s: the job's accessor must drop the fetched class with its mount — and on the ADDRESS rather than on the opt-in, or a `vertex` repository's job keeps an accessor on a container its workflow no longer mounts (IS6, D3326):", path, got)
	}
	if got := mounts("job_mounts"); !strings.Contains(got, "!(local.service_addressed && contains(local.vault_secret_names, logical))") {
		t.Errorf("%s: job_mounts = %s: the mount must go with the accessor (C2.3), for the fetched class exactly as for the App key and a proxied repository's token, and on the address gate", path, got)
	}

	// And the other direction, which is what makes the flip work at all, and
	// which IS6 SHRANK: the service's own grant is the mounts' own values and
	// nothing else. A name the fetch took off the job is read by the service in
	// the installation's fugaro_p_<name> copy, which D3323's prefix-conditioned
	// grant already covers, so a per-container grant on the project copy is one
	// no run asks for — and that copy is what IS13 retires and deletes.
	if !strings.Contains(code, "toset(values(local.job_mounts))") {
		t.Errorf("%s: service_secret_names is not the mounts' own values alone: the service reads a fetched workflow secret in the fugaro_p_ grammar (IS6, D3323), and a set that still added local.vault_secret_names here would grant it a container no run asks it for (D2074):\n%s", path, code)
	}
}

// TestBuildServedClassesMatchTheModule pins the S4 flip's class list to the
// module that has to spell it out — config.BuildServedSecretClasses and
// modules/repo/build.tf's build_served_secret_classes — and the two clauses it
// drives to the halves they are made of (B4.9, D2076, D2077).
//
// It is TestVaultFetchedClassesMatchTheModule for a second flip, and the drift
// it refuses is the same in both directions: a class filled in Go and not in
// the module leaves a build naming no secret whose accessor its account still
// holds (a grant nothing reads), and a class the module names and Go does not
// is a repository whose build account loses the accessor its request still
// mounts the secret under — Cloud Build fails that build at its first clone,
// long after it was billed.
//
// The empty list is a state of its own and it is asserted as one: with it
// empty both gates below are false, so the two clauses read exactly the
// variables they read before this file knew about the service — that is the
// inertness the release before the flip plans, and the reason a reader may
// apply this module before the flip's second commit.
func TestBuildServedClassesMatchTheModule(t *testing.T) {
	const path = "gcp/modules/repo/build.tf"
	b, err := fs.ReadFile(FS, path)
	if err != nil {
		t.Fatal(err)
	}
	code := stripComments(string(b))

	m := regexp.MustCompile(`build_served_secret_classes\s*=\s*\[([^\]]*)\]`).FindStringSubmatch(code)
	if m == nil {
		t.Fatalf("%s declares no build_served_secret_classes list: the classes the credentials service serves to a switched repository's builds are Go's config.BuildServedSecretClasses, and this is the module's only account of them", path)
	}
	var got []string
	for _, q := range regexp.MustCompile(`"([^"]*)"`).FindAllStringSubmatch(m[1], -1) {
		got = append(got, q[1])
	}
	want := slices.Clone(config.BuildServedSecretClasses)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s: build_served_secret_classes = %v, config.BuildServedSecretClasses = %v: the two are filled in one commit, and a list on one side an empty one on the other plans a drop the other does not produce", path, got, config.BuildServedSecretClasses)
	}

	// The build account's accessor list goes whole with the class "build"
	// (D2077), and only for a repository the service serves: the module reads
	// the list through its own gate rather than off var.repo.build_secrets,
	// which Go has already emptied of it — so a class filled in Go alone would
	// leave a plan whose accessor list the module still declares.
	local := func(name string) string {
		t.Helper()
		re := regexp.MustCompile(`(?s)\b` + name + `\s*=\s*(var\.installation\.credentials_service[^\n]+)`)
		found := re.FindStringSubmatch(code)
		if found == nil {
			t.Fatalf("%s declares no %s local of the served-repository shape", path, name)
		}
		return squash(found[1])
	}
	if got, want := local("build_mounts_served"), `var.installation.credentials_service != null && contains(local.build_served_secret_classes, "build")`; got != want {
		t.Errorf("%s: build_mounts_served = %s, want %s: the accessor list leaves with the class \"build\" (D2077), for a repository whose build carries the service's address (IS6)", path, got, want)
	}
	if got, want := local("check_mount_served"), `var.installation.credentials_service != null && length(local.build_served_secret_classes) > 0`; got != want {
		t.Errorf("%s: check_mount_served = %s, want %s: the check job's mount leaves with either class — it mounts the git credential, whose accessor is the build account's own — and for a repository whose build carries the service's address (C2.3, IS6)", path, got, want)
	}

	// Both clauses, and each is read through one of those gates: the accessor
	// resource drops the list whole, and the check job's mount is the one
	// resource in the module that mounts a secret by secret_key_ref.
	check, err := fs.ReadFile(FS, "gcp/modules/repo/check.tf")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(code, "for_each = toset(local.build_mounts_served ? [] : var.repo.build_secrets)") {
		t.Errorf("%s: google_secret_manager_secret_iam_member.build does not read local.build_mounts_served: the build account keeps an accessor on every secret the served request no longer names (D2076, D2077):\n%s", path, code)
	}
	if !strings.Contains(stripComments(string(check)), "for_each = local.check_mount_served ? {} : var.repo.check.secret_env") {
		t.Errorf("gcp/modules/repo/check.tf: the check job's secret_key_ref mounts do not read local.check_mount_served: a repository the service serves would keep a mount whose credential nothing reads, and the accessor it goes with is the build account's own (B4.9, C2.3)")
	}
}

// TestSharedJobServedClassesMatchTheModule pins the S5 flip's class list to the
// module that has to spell it out — config.SharedJobServedClasses and
// modules/project/sa.tf's shared_job_served_secret_classes — and the clauses it
// drives to the halves they are made of (B5.7, D505, D2078).
//
// It is TestBuildServedClassesMatchTheModule for a third flip, and the drift it
// refuses is the same in both directions: a class filled in Go and not in the
// module leaves a shared job mounting a model credential whose accessor its
// account still holds (and a mount the runner no longer reads), and a class the
// module names and Go does not is a job whose account loses the accessor of a
// mount the tfvars still declares — a job Cloud Run refuses to create (C2.3),
// and one the deployer would have written.
//
// The empty list is a state of its own and it is asserted as one: with it empty
// local.is_shared_job_served_model is false for every mount, so the two clauses
// read exactly what they read before this module knew about a served class —
// that is the inertness the release before the flip plans, and the reason this
// module may be applied before the flip's second commit (D147).
//
// The guard describes both job families (J2c): the shared job above, which has
// mounts and is the family the flip reaches, and the job model's own profile
// job (modules/profilejob, J2b), which has none — there is no mount for a class
// list to drop and no account accessor to go with one, so the module names
// neither the list nor an arm of it.
func TestSharedJobServedClassesMatchTheModule(t *testing.T) {
	const path = "gcp/modules/project/sa.tf"
	b, err := fs.ReadFile(FS, path)
	if err != nil {
		t.Fatal(err)
	}
	code := stripComments(string(b))

	m := regexp.MustCompile(`shared_job_served_secret_classes\s*=\s*\[([^\]]*)\]`).FindStringSubmatch(code)
	if m == nil {
		t.Fatalf("%s declares no shared_job_served_secret_classes list: the classes the credentials service serves to a switched profile's shared job are Go's config.SharedJobServedClasses, and this is the module's only account of them", path)
	}
	var got []string
	for _, q := range regexp.MustCompile(`"([^"]*)"`).FindAllStringSubmatch(m[1], -1) {
		got = append(got, q[1])
	}
	want := slices.Clone(config.SharedJobServedClasses)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s: shared_job_served_secret_classes = %v, config.SharedJobServedClasses = %v: the two are filled in one commit, and a list on one side an empty one on the other plans a drop the other does not produce", path, got, config.SharedJobServedClasses)
	}

	// The model credentials the drop reaches, identified by the variable each
	// is mounted as — so this literal is the module's copy of Go's own answer
	// (config.ModelSecretEnvs). A name that drifted here would move a mount
	// Go's predicate says stays, or keep one it says goes, and the accessor
	// with it.
	//
	// A provider's key is NOT among the NAMES, and the absence is pinned: it is
	// a model credential in Go (config.IsModelSecretEnv) whose variable is
	// derived from the secret's own name (config.ProviderKeyEnv), so no list of
	// names carries every one of them — its clause is the prefix below, and the
	// two together are that predicate read in HCL (KS16).
	if m := regexp.MustCompile(`model_secret_env_names\s*=\s*\[([^\]]*)\]`).FindStringSubmatch(code); m == nil {
		t.Errorf("%s declares no model_secret_env_names list", path)
	} else {
		var names []string
		for _, q := range regexp.MustCompile(`"([^"]*)"`).FindAllStringSubmatch(m[1], -1) {
			names = append(names, q[1])
		}
		want := slices.Clone(config.ModelSecretEnvs)
		slices.Sort(names)
		slices.Sort(want)
		if !slices.Equal(names, want) {
			t.Errorf("%s: model_secret_env_names = %v, config.ModelSecretEnvs = %v: the module and the deployer must call the same variables model credentials, or one drops a mount the other keeps", path, names, config.ModelSecretEnvs)
		}
	}

	// The provider-key namespace, which is the third arm of the same predicate
	// and cannot be a name (config.ProviderKeyEnvPrefix): a shared job that
	// kept the key would carry a model credential the service serves its runs
	// (KS5's route, KS16's drop), and its account would keep the accessor that
	// reads it (C2.3, R6, D1634 read backwards).
	if m := regexp.MustCompile(`provider_key_env_prefix\s*=\s*"([^"]*)"`).FindStringSubmatch(code); m == nil {
		t.Errorf("%s declares no provider_key_env_prefix local: a provider's key is a model credential of the class (config.IsModelSecretEnv), and the module's own per-mount local has to reach it the way Go does", path)
	} else if m[1] != config.ProviderKeyEnvPrefix {
		t.Errorf("%s: provider_key_env_prefix = %q, config.ProviderKeyEnvPrefix = %q: the two are one namespace, and a prefix that drifted here leaves a served shared job mounting every provider key it was given", path, m[1], config.ProviderKeyEnvPrefix)
	}

	// The per-mount local both clauses read, and the two halves of its
	// condition: the class list's own member, and the profile's switch (the
	// same var.job.credentials_service the invoker grant is behind, B5.2). A
	// clause read off var.job.secret_env instead would keep the mount of a
	// credential Go has already dropped from the spec; one read without the
	// switch would take the mount from a profile the service does not serve.
	local := func(name string) string {
		t.Helper()
		re := regexp.MustCompile(`(?s)\b` + name + `\s*=\s*(?:toset\(\[)?\{?\s*for env, logical in var\.job\.secret_env\s*:\s*(?:env => )?(logical if [^\n]+|[^\n]+)`)
		found := re.FindStringSubmatch(code)
		if found == nil {
			t.Fatalf("%s declares no %s of the per-mount shape", path, name)
		}
		return strings.TrimPrefix(squash(found[1]), "env => ")
	}
	if got := local("is_shared_job_served_model"); !strings.Contains(got, `var.job.credentials_service != null && contains(local.shared_job_served_secret_classes, "model")`) ||
		!strings.Contains(got, "contains(local.model_secret_env_names, env)") ||
		!strings.Contains(got, "startswith(env, local.provider_key_env_prefix)") {
		t.Errorf("%s: is_shared_job_served_model = %s: a mount is served exactly when the class list carries \"model\", the profile's own switch is on (B5.2) and the mount's variable is a model credential — one of the two named ones, or a provider's key under the namespace (KS16)", path, got)
	}
	for _, name := range []string{"job_secret_names", "job_mounts"} {
		if got := local(name); got != "logical if !local.is_shared_job_served_model[env]" {
			t.Errorf("%s: %s = %s, want the served model mounts read off the one local: the accessor and the mount go together (C2.3), and one expression is what keeps them from drifting apart", path, name, got)
		}
	}

	// Both clauses, each reading one of those locals: the accessor resource
	// grants the set that stays, and the job's own secret mounts are the same
	// set.
	if !strings.Contains(code, "for_each = local.job_secret_names") {
		t.Errorf("%s: google_secret_manager_secret_iam_member.job does not read local.job_secret_names: a switched profile's account keeps an accessor on every model credential its job no longer mounts (B5.7, C2.3):\n%s", path, code)
	}
	jb, err := fs.ReadFile(FS, "gcp/modules/project/job.tf")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stripComments(string(jb)), "for_each = local.job_mounts") {
		t.Error("gcp/modules/project/job.tf: the job's secret mounts do not read local.job_mounts: a switched profile's job would mount a model credential its account keeps no accessor on, and Cloud Run refuses to create such a job (B5.7, C2.3)")
	}

	// The second job family is the job model's own (modules/profilejob, J2b):
	// one job per (profile, catalog entry), on the installation's one account,
	// holding nothing at all. There is nothing for the flip to drop there, so
	// the module names neither the class list nor any of its three arms — a
	// copy of one would be a second answer to a question the module has
	// already answered by mounting nothing.
	pj, err := fs.Glob(FS, "gcp/modules/profilejob/*.tf")
	if err != nil {
		t.Fatal(err)
	}
	if len(pj) == 0 {
		t.Fatal("gcp/modules/profilejob declares no file: the job model's jobs are the second family (J2b), and this guard describes both")
	}
	for _, f := range pj {
		b, err := fs.ReadFile(FS, f)
		if err != nil {
			t.Fatal(err)
		}
		pc := stripComments(string(b))
		for _, name := range []string{"shared_job_served_secret_classes", "model_secret_env_names", "provider_key_env_prefix", "var.secrets", "secret_env"} {
			if strings.Contains(pc, name) {
				t.Errorf("%s names %q: a profile job holds nothing, so the served-class flip can reach nothing there (F18, spec items 2 and 5)", f, name)
			}
		}
	}
}

// TestASharedJobMountsNoProviderKey is KS16 read as the agreement it has to be:
// the module's own per-mount clause over a provider key's variable and Go's
// config.IsSharedJobServedModelEnv answer the same for every variable, so a
// profile the credentials service serves deploys no shared job mounting a
// provider's key — not the container's env (job.tf's local.job_mounts, which
// is local.job_secret_names read a second time) and not the account's
// secretAccessor.
//
// KS16 is where the provider key joined the class. While nothing served one the
// class was filled whole and this one arm was held back by Go alone, so the
// module's clause had no provider arm at all and the two answers differed on
// every FUGARO_PROVIDER_KEY_* variable — deliberately, and the test that
// refused the clause is the one this replaces. The service serves one now
// (KS5's route, R2), so the three arms of Go's predicate are the three clauses
// of local.is_shared_job_served_model, and the table below is read from the
// module's own literals rather than from a second copy of them.
//
// What it does not cover, and cannot: the class list and the switch. Both are
// pinned where they are decided (TestSharedJobServedClassesMatchTheModule, and
// the installation root's own tftest run), and a table over variables says
// nothing about either.
func TestASharedJobMountsNoProviderKey(t *testing.T) {
	const path = "gcp/modules/project/sa.tf"
	b, err := fs.ReadFile(FS, path)
	if err != nil {
		t.Fatal(err)
	}
	code := stripComments(string(b))

	prefix := ""
	if m := regexp.MustCompile(`provider_key_env_prefix\s*=\s*"([^"]*)"`).FindStringSubmatch(code); m == nil {
		t.Fatalf("%s declares no provider_key_env_prefix local: without it a served shared job keeps every provider key it mounts (KS16)", path)
	} else {
		prefix = m[1]
	}
	names := map[string]bool{}
	if m := regexp.MustCompile(`model_secret_env_names\s*=\s*\[([^\]]*)\]`).FindStringSubmatch(code); m == nil {
		t.Fatalf("%s declares no model_secret_env_names list", path)
	} else {
		for _, q := range regexp.MustCompile(`"([^"]*)"`).FindAllStringSubmatch(m[1], -1) {
			names[q[1]] = true
		}
	}
	// The module's clause, evaluated from the module's own two literals: the
	// named variables, or the provider-key namespace.
	module := func(env string) bool { return names[env] || strings.HasPrefix(env, prefix) }

	for _, tc := range []struct {
		env  string
		why  string
		want bool
	}{
		{"ANTHROPIC_API_KEY", "the named Anthropic key", true},
		{"CLAUDE_CODE_OAUTH_TOKEN", "the account's own token", true},
		{config.ProviderKeyEnv("openrouter-api-key"), "a provider's key, derived from the secret's name", true},
		{config.ProviderKeyEnvPrefix + "OPENROUTER_API_KEY", "the same namespace spelled by hand, which config.IsProviderKeyEnv also calls one", true},
		{config.ProviderKeyEnvPrefix, "the namespace itself, which config.IsProviderKeyEnv reads the same way", true},
		{"FUGARO_GITHUB_APP_PRIVATE_KEY", "the App key, whose drop is config.ServiceHeldSecretNames' own flip (G22)", false},
		{"FUGARO_BITBUCKET_TOKEN", "a git credential, which is no model credential (D145)", false},
		{"SANDBOX_PROBE", "a variable of the platform's own", false},
		{"", "no variable at all", false},
	} {
		got := config.IsSharedJobServedModelEnv(tc.env)
		if got != tc.want {
			t.Errorf("config.IsSharedJobServedModelEnv(%q) = %v, want %v (%s): the class list carries %q", tc.env, got, tc.want, tc.why, config.SharedJobClassModel)
		}
		if module(tc.env) != got {
			t.Errorf("%s's per-mount clause answers %v for %q and config.IsSharedJobServedModelEnv answers %v (%s): the two have to agree per variable, or a job keeps an accessor on a credential its container no longer mounts — which Cloud Run refuses — or mounts one its account may not read (C2.3, KS16)", path, module(tc.env), tc.env, got, tc.why)
		}
	}
}

// TestProxiedGitDropIsKeyedOnTheFactAndOffByDefault pins the wiring that
// decides when the flip can bite, now that the list carries the token (B1.13
// part two, D500). It is the other half of the flip's guard —
// TestProxiedGitSecretNamesMatchTheModule holds the two lists to each other,
// this holds the per-repository input and the opt-in they are read behind, so
// that filling the list moved a proxied repository's job and nothing else.
//
// The mutations it refuses are the ones that would move a real installation's
// job: a `bitbucket_proxied` that defaults to true, or that a repository root
// has to write (either creates a drop for a repository nobody proxied), a
// dropped pass-down (the workflow module then plans with false and a proxied
// repository keeps the token), a clause that reads the list or the input
// directly rather than the per-mount local, and the list emptied again — which
// would leave a proxied repository's job mounting a token its run no longer
// reads.
func TestProxiedGitDropIsKeyedOnTheFactAndOffByDefault(t *testing.T) {
	if !slices.Contains(config.ProxiedGitSecretNames, config.BitbucketSecret) {
		t.Errorf("config.ProxiedGitSecretNames = %v does not name %s: the flip is B1.13 part two, and a list without it leaves a proxied repository's job mounting the token its runner no longer reads (D500)", config.ProxiedGitSecretNames, config.BitbucketSecret)
	}

	for _, tc := range []struct{ path, want string }{
		{"gcp/roots/repo/variables.tf", "bitbucket_proxied = optional(bool, false)"},
		{"gcp/modules/repo/variables.tf", "bitbucket_proxied = optional(bool, false)"},
	} {
		b, err := fs.ReadFile(FS, tc.path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(squash(stripComments(string(b))), tc.want) {
			t.Errorf("%s: the repo object must carry %q: the fact is per repository, and false is what a tfvars written before it existed means (bitbucket_proxied is optional, so no plan moves for one that omits it)", tc.path, tc.want)
		}
	}

	// The workflow module's own variable, defaulting to false: every repository
	// of an installation whose tfvars says nothing about the fact plans exactly
	// what it planned before the module knew about it.
	wb, err := fs.ReadFile(FS, "gcp/modules/workflow/variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	wcode := stripComments(string(wb))
	i := regexp.MustCompile(`(?m)^\s*variable\s+"bitbucket_proxied"\s*\{`).FindStringIndex(wcode)
	if i == nil {
		t.Fatalf("gcp/modules/workflow/variables.tf declares no bitbucket_proxied variable")
	}
	if body := wcode[i[1]:matchBrace(wcode, i[1]-1)]; !hasAttr(body, "default", "false") {
		t.Errorf("gcp/modules/workflow/variables.tf: bitbucket_proxied must default to false; with a default of true, or a required variable, the module drops the Bitbucket token of a repository nobody proxied:\n%s", body)
	}

	// And the pass-down, without which the module's input is always false and a
	// proxied repository keeps the credential the flip is for.
	rb, err := fs.ReadFile(FS, "gcp/modules/repo/workflows.tf")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(squash(stripComments(string(rb))), "bitbucket_proxied = var.repo.bitbucket_proxied") {
		t.Error("gcp/modules/repo/workflows.tf: the repo module must pass repo.bitbucket_proxied down to each workflow, or no job is ever the proxied one")
	}

	// The list and the input are read in one place, the per-mount local both
	// clauses use: with the list filled that local is true for a proxied
	// repository's Bitbucket mount and false for every other mount of it, and
	// for every mount of a repository the node does not admit.
	sb, err := fs.ReadFile(FS, "gcp/modules/workflow/sa.tf")
	if err != nil {
		t.Fatal(err)
	}
	scode := stripComments(string(sb))
	if m := regexp.MustCompile(`proxied_git_secret_names\s*=\s*\[([^\]]*)\]`).FindStringSubmatch(scode); m == nil {
		t.Error("gcp/modules/workflow/sa.tf declares no proxied_git_secret_names list")
	} else if !strings.Contains(m[1], `"`+config.BitbucketSecret+`"`) {
		t.Errorf("gcp/modules/workflow/sa.tf: proxied_git_secret_names = [%s] does not name %s: the flip is B1.13 part two, and the literal is the module's half of it", m[1], config.BitbucketSecret)
	}
	for _, clause := range []struct{ name, want string }{
		{"the job's accessor set", "|| local.is_proxied_git[env]"},
		{"the job's mounts", jobMountsExpr},
	} {
		if !strings.Contains(squash(scode), clause.want) {
			t.Errorf("gcp/modules/workflow/sa.tf: %s does not read local.is_proxied_git (%q), so the flip list would not be the one thing that moves it:\n%s", clause.name, clause.want, scode)
		}
	}
}

// TestCredentialsServiceIsOptIn pins the opt-in and the wiring: both
// declarations default to null (D147: with the service off nothing changes,
// and an installation that has not opted in must plan what it planned
// before), the installation root passes its variable to the module, the
// repository root carries it in the installation object, and the repo module
// passes it to each workflow — which is the only place the job's invoker
// grant and the model-secret drop can come from.
//
// The mutation is any one of the four: a default of `{}` or a required
// variable creates the service for every installation; a dropped pass-down
// leaves the workflow module with null and the job with the model-secret
// accessor it was supposed to lose, silently.
func TestCredentialsServiceIsOptIn(t *testing.T) {
	for _, tc := range []struct{ path, what string }{
		{"gcp/roots/installation/variables.tf", "the installation root's"},
		{"gcp/modules/installation/variables.tf", "the installation module's"},
	} {
		b, err := fs.ReadFile(FS, tc.path)
		if err != nil {
			t.Fatal(err)
		}
		code := stripComments(string(b))
		i := regexp.MustCompile(`(?m)^\s*variable\s+"credentials_service"\s*\{`).FindStringIndex(code)
		if i == nil {
			t.Errorf("%s declares no credentials_service variable", tc.path)
			continue
		}
		body := code[i[1]:matchBrace(code, i[1]-1)]
		if !hasAttr(body, "default", "null") {
			t.Errorf("%s credentials_service must default to null (D147): with it unset nothing is created and every job keeps its model-secret accessors:\n%s", tc.what, body)
		}
	}
	for _, tc := range []struct{ path, want, what string }{
		{"gcp/roots/installation/main.tf", "credentials_service = var.credentials_service", "the installation root must pass its own variable to the module"},
		{"gcp/modules/repo/workflows.tf", "credentials_service = var.installation.credentials_service", "the repo module must pass the installation's service down to each workflow, or the job's invoker grant and the model-secret drop never exist"},
	} {
		b, err := fs.ReadFile(FS, tc.path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(squash(stripComments(string(b))), tc.want) {
			t.Errorf("%s: %s (want %q)", tc.path, tc.what, tc.want)
		}
	}
	rb, err := fs.ReadFile(FS, "gcp/roots/repo/variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(squash(stripComments(string(rb))), `credentials_service = optional(object({ name = string region = string account = optional(string, "") }))`) {
		t.Error("gcp/roots/repo/variables.tf: the installation object must accept credentials_service — its name, its region and the email of the service's own account, which is the member D2074's per-container grants name — or the repo root cannot carry the installation's service")
	}
}

// The service's image must be a DIGEST, and the validation that says so must
// be exercised by a run that plans the tag form and expects the refusal. Why
// it is a security rule and not a preference: the service's account reads
// every credential in the bundle, and the registry grants
// roles/artifactregistry.writer to every operator, so a mutable tag would let
// an operator push the code that the next owner apply runs as that account
// (independent security review of this file, M1). The terraform test is the
// guard that bites — this test is what fails if someone deletes the refusal
// runs while leaving the validation, or loosens the validation while leaving
// the runs, either of which would take the digest requirement with it.
func TestCredentialsServiceImageMustBeADigest(t *testing.T) {
	const path = "gcp/modules/installation/variables.tf"
	b, err := fs.ReadFile(FS, path)
	if err != nil {
		t.Fatal(err)
	}
	code := stripComments(string(b))
	i := regexp.MustCompile(`(?m)^\s*variable\s+"credentials_service"\s*\{`).FindStringIndex(code)
	if i == nil {
		t.Fatalf("%s declares no credentials_service variable", path)
	}
	body := code[i[1]:matchBrace(code, i[1]-1)]
	if !strings.Contains(body, "@sha256:[0-9a-f]{64}") {
		t.Errorf("%s: the credentials_service validation must require an image pinned by digest (a regex ending in @sha256: and 64 lower-case hex digits); a tag is mutable and any operator may push to the installation's registry:\n%s", path, body)
	}
	if strings.Contains(body, "length(var.credentials_service.image) > 0") {
		t.Errorf("%s: the credentials_service validation still accepts any non-empty image, which is the shape M1 found", path)
	}
	const tftest = "gcp/roots/installation/tests/installation.tftest.hcl"
	tb, err := fs.ReadFile(FS, tftest)
	if err != nil {
		t.Fatal(err)
	}
	text := string(tb)
	if !strings.Contains(text, "@sha256:") {
		t.Errorf("%s: no run in the installation root's terraform test carries a digest image, so nothing exercises the validation above", tftest)
	}
	n := 0
	for _, m := range regexp.MustCompile(`(?m)^\s*expect_failures\s*=\s*\[([^\]]*)\]`).FindAllStringSubmatch(text, -1) {
		if strings.Contains(m[1], "var.credentials_service") {
			n++
		}
	}
	if n < 2 {
		t.Errorf("%s: %d runs expect var.credentials_service to fail; the tag form and the truncated-digest form must each be planned and refused (M1)", tftest, n)
	}
}

// --- DS2.2: the intake, its account and the service's prefix accessor ------
//
// The fence these four tests read is ONE CEL expression, and it is a measured
// fact rather than a preference: the owner ran Check 510 on 2026-11-12
// (0.23.0, exit 0) and saw `secretmanager.secrets.create` ADMITTED for a
// `fugaro_u_` name under a conditioned grant and `create-conditioned-outside`
// REFUSED (403) for a name outside both prefixes, so a name-prefix condition
// fences create the same way it fences version-add and delete (F30's create
// half is contradicted by that run; the owner's ruling of 2026-11-12 is what
// these tests hold). `secretmanager.secrets.list` is the ONE thing it cannot
// fence — Check 510 refused it under the same condition — so the list is a
// grant of its own, unconditioned, to a role that carries nothing else.

// intakeConditionTitle and intakeConditionExpr are the fence's own words: the
// title every grant carries it under, and the expression itself, written once
// in the module (gcp/modules/installation/intake.tf's
// dynamic_secret_names_condition local) and read here rather than repeated.
// A test that spelled the expression out would pin itself.
const (
	intakeConditionTitle = "fugaro-intake-secret-names"
	intakeConditionExpr  = `resource.name.extract("/secrets/{secret}").startsWith("fugaro_u_") || resource.name.extract("/secrets/{secret}").startsWith("fugaro_p_")`
)

// intakeValuePermissions are the permissions that read a version's payload —
// what D1931 gives the credentials service through its prefix accessor and
// what the intake's own account must never hold. `secrets.list` is
// deliberately NOT here: it answers names and metadata, which is what the
// intake's own list call and the service's per-secret resolution need, and
// never a value (F30).
var intakeValuePermissions = []string{"secretmanager.versions.access", "secretmanager.secrets.get"}

// moduleGrant is one IAM grant of the installation module: the role and member
// expressions as the block writes them, the IAM condition's expression with
// the Terraform string unquoted ("" when the block carries no condition), and
// the block's own body for the gate every resource must carry.
type moduleGrant struct {
	path, name, role, member, expression, body string
}

// installationGrants returns every IAM grant of the installation module, from
// every .tf file of it: the resource type is what says a block is a grant
// (anyIAMRE), and the block's own file is what says which of the module's
// files it stands in.
func installationGrants(t *testing.T) []moduleGrant {
	t.Helper()
	const dir = "gcp/modules/installation"
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []moduleGrant
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".tf") {
			continue
		}
		path := dir + "/" + e.Name()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, blk := range allResourceBlocks(t, path, b) {
			if !anyIAMRE.MatchString(blk.typ) {
				continue
			}
			out = append(out, moduleGrant{
				path:       path,
				name:       blk.name,
				role:       firstAttr(blk.body, "role"),
				member:     firstAttr(blk.body, "member"),
				expression: conditionExpression(t, path, blk.name, blk.body),
				body:       blk.body,
			})
		}
	}
	return out
}

// conditionExpression reads the expression of a block's IAM condition, with
// the Terraform string unquoted so that two spellings of one expression can be
// compared. A block with no condition is "".
//
// An expression that is not a plain string — a variable's field, a coalesce —
// is returned as written and not resolved: every test below compares against
// the fence's own text, so a condition that hides behind a reference fails the
// comparison rather than slipping through, and one assertion reads the
// reference on purpose (a condition titled from a variable). The one reference
// that IS followed is `local.<name>.expression`, the form both halves of
// D1931's fence carry: "the condition is written once" is a promise about the
// source, and resolveLocal is what keeps it one — two bindings of one local
// compare equal on the fence's text, and a local holding something else fails.
func conditionExpression(t *testing.T, path, name, body string) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)(?:^|\n)\s*condition\s*\{`).FindStringIndex(body)
	if m == nil {
		return ""
	}
	open := m[1] - 1
	end := matchBrace(body, open)
	if end < 0 {
		t.Fatalf("%s: unbalanced braces in %s's condition", path, name)
	}
	return resolveLocal(t, path, firstAttr(body[open+1:end], "expression"))
}

// localExpressionRE matches a local's field as an expression writes it.
var localExpressionRE = regexp.MustCompile(`^local\.([A-Za-z0-9_]+)\.expression$`)

// resolveLocal follows a `local.<name>.expression` reference to the literal the
// local's own block holds, reading the locals of the referring file's own
// directory (a module's locals are its own). A reference the directory does not
// define, and a local whose field is itself a reference or a quoted template,
// are returned as written — the caller's comparison against the fence's text
// then fails, which is the point: the fence has one home and one spelling.
func resolveLocal(t *testing.T, path, raw string) string {
	t.Helper()
	m := localExpressionRE.FindStringSubmatch(raw)
	if m == nil {
		return raw
	}
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(m[1]) + `\s*=\s*\{`)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".tf") {
			continue
		}
		p := dir + "/" + e.Name()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		code := stripComments(string(b))
		idx := block.FindStringIndex(code)
		if idx == nil {
			continue
		}
		body := code[idx[1]:matchBrace(code, idx[1]-1)]
		inner := firstAttr(body, "expression")
		if expr, err := strconv.Unquote(inner); err == nil {
			return expr
		}
		return inner
	}
	return raw
}

// findGrant returns the grant of one block name ("<type>.<id>").
func findGrant(t *testing.T, grants []moduleGrant, name string) moduleGrant {
	t.Helper()
	for _, g := range grants {
		if g.name == name {
			return g
		}
	}
	t.Fatalf("the installation module declares no %s: DS2.2's fence is not in the module at all", name)
	return moduleGrant{}
}

// namesRoleIDs resolves a project role literal whose id comes from a root's own
// names object (var.names.<attr>) to the constant the engine writes it from: the
// compute root's two link roles (BR5), which the module names through var.names
// exactly as it takes the job prefix and its account ids there. The value is the
// tf/cover.go constant and not a second string, so the pinned role tables and the
// plan's literal name one role. An attribute this map does not hold resolves to
// "" and is refused, so a new id is a line somebody writes here.
var namesRoleIDs = map[string]string{
	"link_job_role_id":      tf.BatchLinkJobRole,
	"link_instance_role_id": tf.BatchLinkInstanceRole,
}

// roleLiteralID is the role id a projectRoleLiteralRE match names: the literal
// itself, or the one the root's names object carries — "" for an attribute
// nobody pins.
func roleLiteralID(m []string) string {
	if m[2] != "" {
		return namesRoleIDs[m[2]]
	}
	return m[1]
}

// customRoleID is the role ID of a grant's role expression when it names a
// custom role of one of this run's projects ("projects/${var.project}/roles/x",
// its Firebase-project twin, the state readers' local and the compute root's
// names object), and "" otherwise.
// The modules spell these LITERALLY (credentials.tf's reason: a role read from
// the role resource's own name attribute reaches the plan as unknown, and
// internal/infra/tf's cover cannot then say which role a grant is).
func customRoleID(role string) string {
	m := projectRoleLiteralRE.FindStringSubmatch(role)
	if m == nil {
		return ""
	}
	return roleLiteralID(m)
}

// customRolePermissions returns every custom role the installation module
// declares, by role ID, with the permissions it lists. A role whose role_id is
// not a plain string literal (the launcher's, the reaper's: they take theirs
// from var.installation.role_ids) is not keyed here — no grant can name it by
// ID either.
func customRolePermissions(t *testing.T) map[string][]string {
	t.Helper()
	const dir = "gcp/modules/installation"
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".tf") {
			continue
		}
		path := dir + "/" + e.Name()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, blk := range resourceBlocks(t, path, b, "google_project_iam_custom_role") {
			raw := firstAttr(blk.body, "role_id")
			if !strings.HasPrefix(raw, `"`) {
				continue
			}
			id, err := strconv.Unquote(raw)
			if err != nil {
				t.Fatalf("%s: %s's role_id %s is not a plain string: %v", path, blk.name, raw, err)
			}
			out[id] = permissionsOf(t, path, blk)
		}
	}
	return out
}

// sortedStrings is a copy of want, sorted, for a set-shaped comparison.
func sortedStrings(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}

// TestIntakeAccountHasNoAccessor is R3 and F30 as a property of the account:
// the intake writes containers, reads names and metadata and the one document
// `fugaro update` publishes, and it holds no way to read a version's payload.
//
// The account's whole reach is pinned, not just the absence: three grants and
// no fourth, because "no accessor" alone would be satisfied by an account with
// no grants at all, or by one that reached Secret Manager some other way — the
// straightest of which is a predefined role, which is why `roles/secretmanager.*`
// is refused outright rather than checked permission by permission. The one
// unconditioned grant is the lister's, and it is the reason the list is a
// grant of its own: Check 510 refused `secrets.list` under the fence, so an
// account that must list holds it unconditioned, in a role that carries
// nothing else.
//
// Mutation (run, restore): add
// `role = "roles/secretmanager.secretAccessor"` to a grant naming the intake's
// account and both assertions fail — the predefined-role one, and the set.
func TestIntakeAccountHasNoAccessor(t *testing.T) {
	const (
		intakeAccount = "google_service_account.intake"
		writerRole    = "custom:fugaroIntakeSecrets"
		listerRole    = "custom:fugaroSecretLister"
	)
	grants := installationGrants(t)
	roles := customRolePermissions(t)

	var held []string
	for _, g := range grants {
		if !strings.Contains(g.member, intakeAccount) {
			continue
		}
		if strings.HasPrefix(g.role, `"roles/secretmanager.`) {
			t.Errorf("%s: %s grants the predefined role %s to the intake's account: the intake holds exactly its own two roles, and no predefined Secret Manager role is free of a read it must not have (R3, F30)", g.path, g.name, g.role)
			continue
		}
		id := customRoleID(g.role)
		switch {
		case id != "":
			perms, known := roles[id]
			if !known {
				t.Errorf("%s: %s grants %s to the intake's account, and no role block of the module declares that role ID", g.path, g.name, g.role)
				continue
			}
			for _, p := range perms {
				if slices.Contains(intakeValuePermissions, p) {
					t.Errorf("%s: the intake's role %s holds %s, which reads a version's payload: the account holds no accessor and no secrets.get (R3, F30)", g.path, id, p)
				}
			}
			held = append(held, "custom:"+id)
		case strings.HasPrefix(g.role, `"`):
			held = append(held, strings.Trim(g.role, `"`))
		default:
			t.Errorf("%s: %s grants the role expression %s to the intake's account, which this scan cannot read: it must be a literal role or a literal custom-role path (the modules' own rule, credentials.tf)", g.path, g.name, g.role)
		}
		// Every grant to this account is narrowed except the lister's, and
		// the lister is the exception because it CANNOT be: list is refused
		// under the name condition (F30, Check 510), so it is a role of its
		// own holding nothing but secrets.list.
		if g.expression == "" && id != "fugaroSecretLister" {
			t.Errorf("%s: %s grants %s to the intake's account with no IAM condition: every one of its grants is fenced by name, and %s is the only one that cannot be (F30)", g.path, g.name, g.role, listerRole)
		}
	}
	want := sortedStrings([]string{writerRole, listerRole, "roles/storage.objectViewer"})
	if got := sortedStrings(held); !slices.Equal(got, want) {
		t.Errorf("the intake's account holds %v, want exactly %v: the conditioned writer, the unconditioned lister and the read of the derived admin list — a fourth grant is a decision (D1931, F30)", got, want)
	}

	// The intake's own service mounts no secret and reads no bundle: a volume
	// or a secret_key_ref would be a reach the account's two roles do not
	// carry, and it is the one way this service could hold a value without a
	// Secret Manager grant at all.
	const path = "gcp/modules/installation/intake.tf"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, blk := range allResourceBlocks(t, path, b) {
		if holdsSecretValue(blk.body) {
			t.Errorf("%s: %s mounts or reads a secret value, and the intake holds no accessor for one: the intake writes containers and never reads a version (R3)", path, blk.name)
		}
	}
}

// TestIntakeRolesAreConditioned is the ruling of 2026-11-12 as a property of
// the two roles and their two bindings: create, version-add and delete are ONE
// conditioned role in ONE binding, and the list is a second, unconditioned one.
//
// Why two roles and not one. An IAM binding's condition cannot be switched off
// per permission, and list is refused under this very condition (Check 510),
// so a single role carrying create/version-add/delete/list would have to be
// either unconditioned — which would lose the fence around the three writes —
// or conditioned, which would lose the list the intake's own routes are built
// on (internal/intake/gcp.go describes every call it makes). The split is the
// narrowest shape that holds both facts.
//
// Mutation (run, restore): add "secretmanager.secrets.list" to the writer
// role's permissions, or move the create permission onto the lister, and the
// permission-set assertions fail; drop the condition block from the writer's
// binding and the fence assertion fails.
func TestIntakeRolesAreConditioned(t *testing.T) {
	grants := installationGrants(t)
	roles := customRolePermissions(t)

	wantWriter := []string{"secretmanager.secrets.create", "secretmanager.secrets.delete", "secretmanager.versions.add"}
	gotWriter, ok := roles["fugaroIntakeSecrets"]
	if !ok {
		t.Fatalf("the installation module declares no fugaroIntakeSecrets role: create, version-add and delete are the intake's conditioned half and nothing carries them")
	}
	if !slices.Equal(sortedStrings(gotWriter), wantWriter) {
		t.Errorf("fugaroIntakeSecrets holds %v, want exactly %v: create, version-add and delete are the three calls the intake makes under the fence, and list is the lister's (it cannot be conditioned)", gotWriter, wantWriter)
	}
	wantLister := []string{"secretmanager.secrets.list"}
	gotLister, ok := roles["fugaroSecretLister"]
	if !ok {
		t.Fatalf("the installation module declares no fugaroSecretLister role: list is refused under the name condition (F30), so it must be a role of its own")
	}
	if !slices.Equal(sortedStrings(gotLister), wantLister) {
		t.Errorf("fugaroSecretLister holds %v, want exactly %v, and nothing else: the list reaches names and metadata, and a second permission here is a read nobody asked for", gotLister, wantLister)
	}

	writer := findGrant(t, grants, "google_project_iam_member.intake_secrets")
	for _, want := range []string{
		"google_service_account.intake[0].member",
		`"projects/${var.project}/roles/fugaroIntakeSecrets"`,
		"count = local.intake_on ? 1 : 0",
	} {
		if !strings.Contains(squash(writer.body), want) {
			t.Errorf("%s: the intake's writer grant does not hold %q:\n%s", writer.path, want, squash(writer.body))
		}
	}
	if writer.expression != intakeConditionExpr {
		t.Errorf("%s: the intake's writer grant carries the condition %q, want the module's one fence %q: create, version-add and delete are conditioned by name in both directions (the owner's ruling of 2026-11-12, Check 510)", writer.path, writer.expression, intakeConditionExpr)
	}
	if !strings.Contains(writer.body, intakeConditionTitle) && !strings.Contains(writer.body, "condition.title") {
		t.Errorf("%s: the intake's writer grant carries no condition title: a condition without one is unreadable in the audit log and unsafe to widen later", writer.path)
	}

	lister := findGrant(t, grants, "google_project_iam_member.intake_lister")
	if lister.expression != "" {
		t.Errorf("%s: the intake's lister grant carries the condition %q: list is refused under a name condition (Check 510), so a conditioned list grant is one that answers nothing (F30)", lister.path, lister.expression)
	}
	for _, want := range []string{
		"google_service_account.intake[0].member",
		`"projects/${var.project}/roles/fugaroSecretLister"`,
		"count = local.intake_on ? 1 : 0",
	} {
		if !strings.Contains(squash(lister.body), want) {
			t.Errorf("%s: the intake's lister grant does not hold %q:\n%s", lister.path, want, squash(lister.body))
		}
	}
}

// TestServicePrefixAccessorIsConditioned is the other half of the same fence:
// the credentials service reads the per-secret credentials D1931 moved out of
// the bundle, and it reads them through a project-level accessor conditioned by
// name — the ONE way to reach a container whose name the installation does not
// know when the root is planned.
//
// Q6 is NOT reversed for the class it was decided about: the bundle's own
// container keeps its single unconditioned grant, which is what
// TestCredentialsServiceGrantsAreTheOneBundle still holds. What D1931 adds is
// the per-secret class beside it, and this test holds the two apart as well as
// the new shape: both halves carry the SAME expression, byte for byte, because
// a reader fenced by one and a writer by another would leave the names the
// intake writes unreadable, or readable by a shape nobody granted.
//
// Mutation (run, restore): drop the condition block from the accessor grant
// and the equality assertion fails (the grant then reaches every secret of the
// project, the bundle included); widen the expression to one prefix and the
// equality fails too.
func TestServicePrefixAccessorIsConditioned(t *testing.T) {
	grants := installationGrants(t)
	roles := customRolePermissions(t)

	accessor := findGrant(t, grants, "google_project_iam_member.credentials_prefix_accessor")
	for _, want := range []string{
		`"roles/secretmanager.secretAccessor"`,
		"google_service_account.credentials[0].member",
		"project = var.project",
	} {
		if !strings.Contains(squash(accessor.body), want) {
			t.Errorf("%s: the service's prefix accessor does not hold %q:\n%s", accessor.path, want, squash(accessor.body))
		}
	}
	if accessor.expression != intakeConditionExpr {
		t.Errorf("%s: the service's prefix accessor carries the condition %q, want the module's one fence %q: the reader and the writer are fenced by the same expression (D1931, F30)", accessor.path, accessor.expression, intakeConditionExpr)
	}

	// The service's list, beside the accessor: the annotation the intake
	// writes is how a prefix is resolved (R10), and F30 grants the metadata
	// read unconditioned for it — in the same role the intake's lister is,
	// so one permission has one home.
	lister := findGrant(t, grants, "google_project_iam_member.credentials_lister")
	if lister.expression != "" {
		t.Errorf("%s: the service's lister grant carries the condition %q: list answers nothing under a name condition (Check 510)", lister.path, lister.expression)
	}
	if id := customRoleID(lister.role); id != "fugaroSecretLister" {
		t.Errorf("%s: the service's lister grant names %s, want the module's fugaroSecretLister: one list permission, one role, shared with the intake", lister.path, lister.role)
	}
	if !slices.Contains(sortedStrings(roles["fugaroSecretLister"]), "secretmanager.secrets.list") {
		t.Errorf("the fugaroSecretLister role does not carry secretmanager.secrets.list, so the grant above grants nothing")
	}

	// Q6's half, unchanged: the bundle keeps ONE unconditioned grant on ONE
	// container, and the accessor above is deliberately not a condition on it.
	bundle := findGrant(t, grants, "google_secret_manager_secret_iam_member.credentials_bundle")
	if bundle.expression != "" {
		t.Errorf("%s: the bundle's grant carries the condition %q: Q6's one container is read through one unconditioned grant, and D1931's fence is the per-secret class's alone", bundle.path, bundle.expression)
	}
}

// TestIntakeRefusesAContainerOfAnotherShape is R12's Terraform half. R12's
// first half is the routes' (internal/intake refuses a container whose shape
// is not the intake's own before any write, held by that package's own tests);
// this is the half the PROJECT holds: the fence is a name-prefix condition, so
// a container outside the intake's grammar is refused by IAM itself, whatever
// the process does.
//
// The names are rendered by internal/secretname rather than spelled here, and
// the prefixes are read out of the module's own expression: a test that
// hardcoded both would pass while the two drifted, which is exactly the F6/
// D1931 failure mode (a platform container whose name merely LOOKS like the
// intake's).
//
// Mutation (run, restore): widen the expression in intake.tf to
// startsWith("fugaro") and the refusals below fail — the platform's own
// containers are named fugaro-<slug>-<logical>-<hash>.
func TestIntakeRefusesAContainerOfAnotherShape(t *testing.T) {
	path := "gcp/modules/installation/intake.tf"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	code := stripComments(string(b))
	local := regexp.MustCompile(`(?s)dynamic_secret_names_condition\s*=\s*\{(.*?)\n\s*\}`).FindStringSubmatch(code)
	if local == nil {
		t.Fatalf("%s declares no dynamic_secret_names_condition local: the fence's one expression is what both halves carry it from", path)
	}
	raw := firstAttr(local[1], "expression")
	expr, err := strconv.Unquote(raw)
	if err != nil {
		t.Fatalf("%s: the fence's expression %s is not a plain string: %v", path, raw, err)
	}
	if expr != intakeConditionExpr {
		t.Fatalf("%s: the fence is %q, want %q (the owner's ruling of 2026-11-12, measured by Check 510: conditioned create admitted for a fugaro_u_ name, refused outside both prefixes)", path, expr, intakeConditionExpr)
	}
	if title := firstAttr(local[1], "title"); strings.Trim(title, `"`) != intakeConditionTitle {
		t.Fatalf("%s: the fence is titled %s, want %q", path, title, intakeConditionTitle)
	}

	var prefixes []string
	for _, m := range regexp.MustCompile(`startsWith\("([^"]*)"\)`).FindAllStringSubmatch(expr, -1) {
		prefixes = append(prefixes, m[1])
	}
	admitted := func(id string) bool {
		for _, p := range prefixes {
			if strings.HasPrefix(id, p) {
				return true
			}
		}
		return false
	}

	// What the intake writes is admitted: one name per scope, rendered by the
	// package that owns the grammar (R10's sub, R12's name).
	user, err := secretname.User("118234567890123456789", "github-token")
	if err != nil {
		t.Fatal(err)
	}
	shared, err := secretname.Project("openrouter")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{user, shared} {
		if !admitted(id) {
			t.Errorf("the fence admits neither %s: the intake's own grammar is what it must admit (prefixes %v)", id, prefixes)
		}
	}

	// And a container of another shape is refused by the project itself: the
	// platform's own containers are fugaro-<slug>-<logical>-<hash> (the golden
	// tfvars carry one), the bundle is whichever name the installation gave it,
	// and a name that only borrows the intake's letters is not the intake's.
	for _, id := range []string{
		"fugaro-acme-webapp-github-app-key-35b331db19bcc682",
		"fugaro-secrets-bundle",
		"fugaro_platform",
		"platform-token",
		"user-118234567890123456789-github-token",
	} {
		if admitted(id) {
			t.Errorf("the fence admits %s: IAM then lets the intake write a container of another shape, and the shapes it may write are the ones internal/secretname renders (%v)", id, prefixes)
		}
	}
}

// TestLauncherAccountsReachTheServices pins the class list to the deployment
// rather than to a literal: FUGARO_LAUNCHER_ACCOUNTS is the class the process
// reads — the bare addresses a Google ID token's email claim carries — and the
// two services that admit a caller by it read it from the installation's
// launchers, which internal/infra derives from the same roster list the invoker
// grants are made from (internal/infra/launchers.go; F31, F36).
//
// The INTAKE's is the launchers AND the workspace roster's people (WC3, R5,
// D3143): the module composes var.launcher_accounts with var.intake.people in
// one expression (local.intake_accounts), which is also what the invoker grant
// above it is made from, so the class and the grant cannot drift apart. The
// credentials service's stays the launchers' own: that service's read mint
// reaches the installing person's whole workspace, which is not what a roster
// person is given (F10), so it reads no second list and neither does its grant.
//
// It is rendered the way every optional class list here is (credentials.tf's
// FUGARO_PERSON_ACCOUNTS): a dynamic block, so an installation whose roster
// names no launcher starts with a class that admits nobody rather than
// refusing to bind a port, and no address is written into the module.
func TestLauncherAccountsReachTheServices(t *testing.T) {
	for _, tc := range []struct{ path, expr string }{
		{"gcp/modules/installation/credentials.tf", "jsonencode(var.launcher_accounts)"},
		{"gcp/modules/installation/intake.tf", "jsonencode(local.intake_accounts)"},
	} {
		path := tc.path
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		code := stripComments(string(b))
		if !strings.Contains(code, "FUGARO_LAUNCHER_ACCOUNTS") {
			t.Errorf("%s does not render FUGARO_LAUNCHER_ACCOUNTS: the process reads it as its launcher class, and one that is never set admits nobody", path)
			continue
		}
		m := regexp.MustCompile(`(?s)dynamic "env" \{(.*?)name\s*=\s*"FUGARO_LAUNCHER_ACCOUNTS"`).FindStringSubmatch(code)
		if m == nil {
			t.Errorf("%s: FUGARO_LAUNCHER_ACCOUNTS is not rendered by a dynamic env block, so an installation whose roster names no launcher gets an empty value rather than no entry (credentialsServiceLaunchers reads an absent entry as an empty class, and an empty string is refused)", path)
			continue
		}
		if !strings.Contains(squash(m[1]), tc.expr) {
			t.Errorf("%s: the class is not %s: the value is a JSON array of bare addresses derived from the roster, never written here, and the intake's is the launchers composed with the workspace roster's own people (WC3, R5):\n%s", path, tc.expr, squash(m[1]))
		}
	}
	// The variable is the roster's own people, so the module must not carry a
	// second, hand-written list of them.
	b, err := os.ReadFile("gcp/modules/installation/variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	code := stripComments(string(b))
	m := regexp.MustCompile(`(?m)^\s*variable\s+"launcher_accounts"\s*\{`).FindStringIndex(code)
	if m == nil {
		t.Fatal("the installation module declares no launcher_accounts variable, so the two services' class list has nowhere to come from")
	}
	body := code[m[1]:matchBrace(code, m[1]-1)]
	if !hasAttr(body, "default", "[]") {
		t.Errorf("launcher_accounts must default to the empty list: an installation whose roster names no launcher renders no entry at all, and a module that refused to plan without the variable would break every tfvars written before this release:\n%s", squash(body))
	}
}

// TestSharedJobAccountsReachTheCredentialsService pins the shared table to the
// deployment rather than to a literal: FUGARO_SHARED_JOB_ACCOUNTS is the shared
// coding class (B5.1, C3.9's coding half) — one {profile, provider, account,
// repos} row per shared project job, from which the process derives the job
// service account it verifies a shared caller as and the repositories that
// profile is bound to — and the module carries it from
// var.credentials_service.shared_job_accounts, which internal/infra derives
// from the installation's profiles (internal/infra/tf's
// CredentialsSharedJobAccounts).
//
// The member is declared in TWO files — the module's own variables.tf and the
// installation root's — and the root's copy is what the tfvars decode against:
// an attribute only the module's copy names is dropped in silence, so the plan
// carries a service with no entry and nothing fails until a shared run's first
// clone comes back refused. That is why both are read here.
//
// It is rendered the way every optional class list here is (credentials.tf's
// FUGARO_PERSON_ACCOUNTS): a dynamic block, so an installation whose config
// names no shared job writes no entry at all and the service starts with a
// class that admits nobody rather than refusing to bind a port.
func TestSharedJobAccountsReachTheCredentialsService(t *testing.T) {
	const path = "gcp/modules/installation/credentials.tf"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	code := stripComments(string(b))
	if !strings.Contains(code, "FUGARO_SHARED_JOB_ACCOUNTS") {
		t.Fatalf("%s does not render FUGARO_SHARED_JOB_ACCOUNTS: the process reads it as its shared class, and one that is never set admits no shared caller — every clone of a shared project job comes back unverified_job_identity", path)
	}
	m := regexp.MustCompile(`(?s)dynamic "env" \{(.*?)name\s*=\s*"FUGARO_SHARED_JOB_ACCOUNTS"`).FindStringSubmatch(code)
	if m == nil {
		t.Fatalf("%s: FUGARO_SHARED_JOB_ACCOUNTS is not rendered by a dynamic env block, so an installation with no shared job gets an empty value rather than no entry (credentialsServiceSharedJobAccounts reads an absent entry as an empty class, and an empty string is refused)", path)
	}
	block := squash(m[1])
	if !strings.Contains(block, "jsonencode(var.credentials_service.shared_job_accounts)") {
		t.Errorf("%s: the shared class is not jsonencode(var.credentials_service.shared_job_accounts): the value is a JSON array of rows and it is derived from the installation's profiles, never written here:\n%s", path, block)
	}
	if !strings.Contains(block, "length(var.credentials_service.shared_job_accounts) == 0 ? [] :") {
		t.Errorf("%s: the shared class is rendered whatever the list holds, so an installation with no shared job gets an empty entry where every other class list here gets none — and an entry the process reads as a document it cannot parse:\n%s", path, block)
	}

	// The member, in the module and in the root, with the four fields the Go
	// side writes and the process reads: a name either side renames is a row
	// the reader refuses with DisallowUnknownFields, which is a service that
	// will not bind a port.
	member := regexp.MustCompile(`(?m)^\s*shared_job_accounts\s*=\s*optional\(list\(object\(\{`)
	for _, file := range []string{"gcp/modules/installation/variables.tf", "gcp/roots/installation/variables.tf"} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		vars := stripComments(string(src))
		head := `variable "credentials_service" {`
		i := strings.Index(vars, head)
		if i < 0 {
			t.Fatalf("%s holds no credentials_service variable", file)
		}
		open := i + len(head) - 1
		end := matchBrace(vars, open)
		if end < 0 {
			t.Fatalf("%s: unbalanced braces in the credentials_service variable", file)
		}
		decl := vars[open+1 : end]
		if !member.MatchString(decl) {
			t.Errorf("%s: credentials_service declares no shared_job_accounts = optional(list(object({...})), so the key internal/infra writes into the installation's tfvars is dropped — silently in the root, whose type is what the document decodes against", file)
			continue
		}
		for _, field := range []string{
			`(?m)^\s*profile\s+=\s+string\s*$`,
			`(?m)^\s*provider\s+=\s+string\s*$`,
			`(?m)^\s*account\s+=\s+string\s*$`,
			`(?m)^\s*repos\s+=\s+list\(string\)\s*$`,
		} {
			if !regexp.MustCompile(field).MatchString(decl) {
				t.Errorf("%s: the shared_job_accounts row declares no %s, want the four members internal/infra's CredentialsSharedJob writes and internal/cli's credentialsServiceSharedJobAccounts reads", file, strings.TrimSuffix(strings.TrimPrefix(field, `(?m)^\s*`), `\s*$`))
			}
		}
	}

	// The validation holds each row to what the reader requires and to nothing
	// more: a profile, a provider and a repositories list with no empty entry.
	// The ACCOUNT is deliberately not held to anything — the empty string is
	// the profile's no-account CODING job, the value the axis spells its
	// default with, so a plan that refused it would refuse every profile that
	// names no account.
	mb, err := os.ReadFile("gcp/modules/installation/variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	squashed := squash(stripComments(string(mb)))
	if !strings.Contains(squashed, `alltrue([for r in var.credentials_service.shared_job_accounts : r.profile != "" && r.provider != ""`) {
		t.Error("the module's credentials_service validation does not hold every shared row to a profile and a provider: a row the plan admits and the process refuses is an installation that cannot deploy its own service")
	}
	if !strings.Contains(squashed, `alltrue([for x in r.repos : x != ""])`) {
		t.Error("the module's credentials_service validation does not hold every shared row's repositories to non-empty entries: the process refuses an empty one by name, so the plan would carry a service that will not bind a port")
	}
}

// TestTheIntakesPeopleAreHeldToTheLauncherAccountsShape (WC3, R5) pins the one
// rule the two class lists share to the deployment, because the two are ONE
// list by the time anything reads them: intake.tf composes var.intake.people
// with var.launcher_accounts into local.intake_accounts (the class the process
// reads) and into local.intake_invoker_members (the grant), each entry of the
// people's half spelled "user:<entry>". An entry the people list took and the
// launchers list refuses is a class list the module composes from two grammars,
// and one carrying a colon is the member spelling rather than the bare address a
// token's email claim holds — a member IAM has no principal for, which is what
// internal/infra's memberAddress drops the person over (and internal/access's
// admin list refuses an entry over, for the same reason).
//
// The refusal is a plan-time one in EVERY installation, and it is not an update
// that fails: `fugaro update` renders this list with internal/infra's
// IntakePeople, which drops the same three shapes the validation refuses
// (memberAddress, the 512-byte bound and a service account's suffix), so no
// value a workspace's roster can hold is written here.
func TestTheIntakesPeopleAreHeldToTheLauncherAccountsShape(t *testing.T) {
	b, err := os.ReadFile("gcp/modules/installation/variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	code := stripComments(string(b))
	body := func(name string) string {
		m := regexp.MustCompile(`(?m)^\s*variable\s+"` + regexp.QuoteMeta(name) + `"\s*\{`).FindStringIndex(code)
		if m == nil {
			t.Fatalf("the installation module declares no %s variable", name)
		}
		return code[m[1]:matchBrace(code, m[1]-1)]
	}
	shape := func(v string, which string) string {
		m := regexp.MustCompile(`can\(regex\("([^"]*@[^"]*)"`).FindStringSubmatch(body(v))
		if m == nil {
			t.Fatalf("var.%s holds no address shape: the class list is a list of addresses and the module refuses what is not one", which)
		}
		return m[1]
	}
	launchers := shape("launcher_accounts", "launcher_accounts")
	people := squash(body("intake"))
	if !strings.Contains(people, squash(launchers)) {
		t.Errorf("var.intake.people is not held to var.launcher_accounts' own shape %q: the two merge into ONE class list and ONE invoker set (intake.tf's locals) and each entry of the people's half is spelled \"user:<entry>\" into the grant, so a shape one takes and the other refuses is a class list composed from two grammars — and an entry carrying a colon is the member spelling IAM has no principal for (WC3, R5):\n%s", launchers, people)
	}
	if !strings.Contains(people, `endswith(lower(p), ".gserviceaccount.com")`) {
		t.Errorf("var.intake.people does not refuse a service account's address, folded: that shape is a job's rather than a person's and internal/credsvc's foldLauncherAccounts refuses it outright — the intake's revision exits on start, which fails the apply and every later `fugaro update` of that workspace (WC3):\n%s", people)
	}
}

// TestSecretContainersAreReplicatedInTheRegion (LP5a, D3082, F9, R5): the six
// google_secret_manager_secret resources of the two modules declare ONE thing —
// user-managed replication in the installation's region, with the field
// ignored — and they must change together, because they are the same fact
// about the same kind of object.
//
// Why the field is ignored: a container's replication cannot be changed after
// it is created (Secret Manager refuses the update), so a declaration that
// disagrees with what exists is not an update but a REPLACEMENT, which deletes
// every version in the container first. Every container created before this
// declaration is replicated automatically, wherever Google chose, so a
// declaration without ignore_changes would empty the project's own credentials
// on the update that carries it.
//
// The six are listed rather than counted: a seventh container is a decision
// about where its versions live, and it should be one nobody makes by adding a
// resource block.
func TestSecretContainersAreReplicatedInTheRegion(t *testing.T) {
	want := []string{
		"gcp/modules/installation/credentials.tf google_secret_manager_secret.credentials_bundle",
		"gcp/modules/installation/licence.tf google_secret_manager_secret.licence_renewal",
		"gcp/modules/installation/orchestrator.tf google_secret_manager_secret.pairing_key",
		"gcp/modules/installation/secrets.tf google_secret_manager_secret.project",
		"gcp/modules/installation/secrets.tf google_secret_manager_secret.voice_provider_keys",
		"gcp/modules/repo/secrets.tf google_secret_manager_secret.this",
	}
	reUserManaged := regexp.MustCompile(`(?m)^\s*user_managed\s*\{`)
	reAutomatic := regexp.MustCompile(`(?m)^\s*auto\s*\{`)
	var got []string
	walk(t, func(path string, b []byte) {
		for _, blk := range resourceBlocks(t, path, b, "google_secret_manager_secret") {
			got = append(got, path+" "+blk.name)
			if !hasAttr(blk.body, "location", "var.region") {
				t.Errorf("%s: %s does not replicate in var.region: a container created from now on is replicated where the installation is, and a region this file spells itself is one an installation in another region gets wrong (D3082, F9)", path, blk.name)
			}
			if !reUserManaged.MatchString(blk.body) || reAutomatic.MatchString(blk.body) {
				t.Errorf("%s: %s does not declare user_managed replication and no automatic one: an automatic container is one Google places, and a plan cannot move it (D3082, F9)", path, blk.name)
			}
			if !hasAttr(blk.body, "ignore_changes", "[replication]") {
				t.Errorf("%s: %s does not ignore changes to replication: a container's replication cannot be changed after it is created, so a declaration that disagrees with an existing container replaces it and deletes every version in it — which is what the automatic containers of every installation that exists before this release would meet (D3082, R5)", path, blk.name)
			}
		}
	})
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("the tree's secret containers are\n%s\nwant\n%s\nevery one of them declares the same replication and the same ignore_changes, so a seventh is a decision about where its versions live rather than an extra resource block",
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
