package cli

//fugaro:labels gitsecret

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// gitBuildSA is the member form a secret's policy bindings hold for the build
// account, the one GrantedSecretID matches.
const gitBuildSA = "serviceAccount:build@proj-1234.iam.gserviceaccount.com"

// #5122 at the CLI's own live resolution: resolveGitSecretID is the call the
// update's lift and a catalog build both reach (gitsecret.go), and a
// repository's stale own bitbucket-token copy must no longer win over the
// project copy the project has since stored -- otherwise the lift reads the
// expired token and earns a 401 it never clears.
func TestResolveGitSecretIDPrefersTheProjectCopyOverAStaleRepoCopy(t *testing.T) {
	repoSecretsOn(t)
	r := newDoctorRig(t)
	lc, err := localcfg.Load(r.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	slug := mustSlug("bitbucket", "workspace-a/repo-a")
	repoID := putSecretID(t, r.sm, slug, config.BitbucketSecret, []byte("stale"))
	projectID := putProjectSecret(t, r.sm, lc.Name, config.BitbucketSecret, []byte("workspace"))
	r.sm.SetPolicy(projectID, []gcpfake.Binding{{Role: gcp.SecretAccessorRole, Members: []string{gitBuildSA}}})

	got, err := resolveGitSecretID(t.Context(), lc, lc.GCPProject, slug, config.BitbucketSecret, repoID, projectID, gitBuildSA, "the image build of workspace-a/repo-a")
	if err != nil {
		t.Fatal(err)
	}
	if got != projectID {
		t.Errorf("resolved %q, want the project copy %q: the repository's own copy is retired (D2313), and its stale token is what the lift must not read", got, projectID)
	}
}

// The control: with D2313's door off (§5, this package's own TestMain state)
// the repository's own copy is what a live resolution names, and a grant on it
// is what the check compares against -- so the flip above is the ruling and
// not a resolution that stopped reading the repository's copy at all.
func TestResolveGitSecretIDPrefersTheRepoCopyWithTheDoorOff(t *testing.T) {
	r := newDoctorRig(t)
	lc, err := localcfg.Load(r.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	slug := mustSlug("bitbucket", "workspace-a/repo-a")
	repoID := putSecretID(t, r.sm, slug, config.BitbucketSecret, []byte("repo"))
	projectID := putProjectSecret(t, r.sm, lc.Name, config.BitbucketSecret, []byte("project"))
	r.sm.SetPolicy(repoID, []gcpfake.Binding{{Role: gcp.SecretAccessorRole, Members: []string{gitBuildSA}}})

	got, err := resolveGitSecretID(t.Context(), lc, lc.GCPProject, slug, config.BitbucketSecret, repoID, projectID, gitBuildSA, "the image build of workspace-a/repo-a")
	if err != nil {
		t.Fatal(err)
	}
	if got != repoID {
		t.Errorf("resolved %q, want the repository's own copy %q with the door off", got, repoID)
	}
}
