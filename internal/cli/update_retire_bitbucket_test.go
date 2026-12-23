package cli

//fugaro:labels update

// T2.4's other half: `fugaro update` retires the dead copy doctor warns about.
// A repository the published node puts on a shared Bitbucket job holds no
// credential at run time, so its own bitbucket-token copy is disabled by the one
// command the upgrade is — reversibly, never deleted — and the doctor warning
// goes quiet. A repository the check keeps on a per-repository job keeps its
// copy, and a read that did not answer says so rather than reading as "no copy".

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// ownBitbucketCopyID is the repository's own bitbucket-token container as the
// rig seeded it (seedNamedRepoSecret), the one this step reads and disables.
func ownBitbucketCopyID(t *testing.T, r *enrolledRootsRig, repo string) string {
	t.Helper()
	return gcp.SecretID(r.slug[repo], config.BitbucketSecret)
}

// disabledOtherThanTheBundle is what the update disabled apart from the
// credentials bundle's previous version, which the git copy (D3904) and the
// review-signing key stage replace whenever they write one.
func disabledOtherThanTheBundle(r *enrolledRootsRig) []string {
	var out []string
	for _, name := range r.sm.Disabled() {
		if !strings.Contains(name, "-creds-bundle-") {
			out = append(out, name)
		}
	}
	return out
}

// enrolProjectsDir makes doctor's own selection answer in this rig: the shared
// config's projects/ directory holds the rig's local config as aurora's, which
// is the state `fugaro setup` leaves and the one doctor's `installation` check
// reads (localcfg.Projects). Without it doctor stops there and answers about no
// installation at all, which is a silence this test would read as the check
// being quiet.
//
// The update itself never needs it — FUGARO_CONFIG names the same file — so
// this is the rig's doctor half alone, and it is re-read after the update
// because the run rewrites the file it stands for.
func enrolProjectsDir(t *testing.T, r *enrolledRootsRig) {
	t.Helper()
	dir, err := localcfg.ProjectsDir(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, initProjectName+".yaml"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// ownBitbucketFilter is the label filter this step lists a repository's own
// copy by, spelled as the client sorts the keys — what FailListWithFilter has
// to match to fail exactly this read.
func ownBitbucketFilter(t *testing.T, r *enrolledRootsRig, repo string) string {
	t.Helper()
	label, err := gcp.RepoLabel(r.slug[repo])
	if err != nil {
		t.Fatal(err)
	}
	return "labels." + gcp.LabelManaged + "=" + gcp.ManagedValue +
		" AND labels." + gcp.LabelRepo + "=" + label +
		" AND labels." + gcp.LabelSecret + "=" + config.BitbucketSecret
}

// TestUpdateDisablesTheStaleOwnBitbucketCopyOnASharedJob: a repository on a
// shared Bitbucket job holding an enabled own copy is the state the doctor
// warning names, and one `fugaro update` leaves it disabled — the container and
// its version kept, an operator able to enable it again — and doctor quiet.
func TestUpdateDisablesTheStaleOwnBitbucketCopyOnASharedJob(t *testing.T) {
	const repo = enrolledRootsSandbox
	r := newEnrolledRootsRig(t, enrolledRootsOpts{repos: []string{repo}, proxy: true})
	id := ownBitbucketCopyID(t, r, repo)

	// The fixture is really in the warning state: doctor warns before the update,
	// so "doctor is quiet after" is the change and not an empty world.
	enrolProjectsDir(t, r)
	if c, ok, err := bitbucketOwnTokenCheck(t); !ok || c.OK {
		t.Fatalf("the fixture is not the state the warning is about: check %+v, present %v, err %v", c, ok, err)
	}

	screenOnly(t)
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("the update failed: %v\n%s", err, out)
	}

	disabled := disabledOtherThanTheBundle(r)
	if len(disabled) == 0 {
		t.Fatalf("the update disabled no version of %s, so the stale copy is still there:\n%s", id, out)
	}
	for _, name := range disabled {
		if !strings.Contains(name, id) {
			t.Errorf("the update disabled %s, which is not %s's own copy", name, id)
		}
	}
	if want := repo + "'s own " + config.BitbucketSecret + " copy retired"; !strings.Contains(out, want) {
		t.Errorf("the run does not say %q:\n%s", want, out)
	}
	if !strings.Contains(out, "runs use the project's token") {
		t.Errorf("the run does not say what runs use instead:\n%s", out)
	}
	// Disabled is reversible; a delete or a destroy is not, and this step makes
	// neither.
	if gone := r.sm.Deleted(); len(gone) != 0 {
		t.Errorf("the update deleted the container(s) %v, and this step never deletes one", gone)
	}
	if gone := r.sm.Destroyed(); len(gone) != 0 {
		t.Errorf("the update destroyed %v, and this step never destroys a version", gone)
	}

	enrolProjectsDir(t, r)
	if c, ok, err := bitbucketOwnTokenCheck(t); ok {
		t.Errorf("doctor still warns after the copy was disabled: %+v (err %v)", c, err)
	}
}

// TestUpdateLeavesAPerRepositoryJobCopy: a repository no shared job serves is
// on its per-repository job, and that job is what reads its own copy — so the
// update leaves it exactly as it is. The provider gate is the launcher's own
// first condition (sharedJobProvider, which doctorBitbucketSharedRepos asks
// first and launchProjectJobFor keeps the repository on its per-repository job
// for), so this pins the two halves reading one rule.
//
// Bitbucket is withheld from the shared-job list for the length of this test:
// the tree admits it since I1, so the state a repository with no shared job is
// in is the one an installation whose list is narrower than the tree's is in
// (withholdSharedJobProvider), and every other fact here is the warning test's.
func TestUpdateLeavesAPerRepositoryJobCopy(t *testing.T) {
	withholdSharedJobProvider(t, "bitbucket")
	const repo = enrolledRootsSandbox
	r := newEnrolledRootsRig(t, enrolledRootsOpts{repos: []string{repo}, proxy: true})
	id := ownBitbucketCopyID(t, r, repo)

	out, err := r.update(t)
	if err != nil {
		t.Fatalf("the update failed over a repository on its per-repository job: %v\n%s", err, out)
	}
	if d := disabledOtherThanTheBundle(r); len(d) != 0 {
		t.Errorf("the update disabled %v for a repository whose own job mounts the copy", d)
	}
	if versions := r.sm.EnabledVersions(id); len(versions) == 0 {
		t.Errorf("%s holds no enabled version after the update, so its per-repository job would mount nothing", id)
	}
}

// TestUpdateDisablesTheOwnCopyOnlyOnce: the step converges, so a second update
// finds no enabled version to disable and makes no call — the second run's
// disable list is the first run's, unchanged.
func TestUpdateDisablesTheOwnCopyOnlyOnce(t *testing.T) {
	const repo = enrolledRootsSandbox
	r := newEnrolledRootsRig(t, enrolledRootsOpts{repos: []string{repo}, proxy: true})

	if out, err := r.update(t); err != nil {
		t.Fatalf("the first update failed: %v\n%s", err, out)
	}
	first := r.sm.Disabled()
	if len(first) == 0 {
		t.Fatalf("the first update disabled nothing, so this test could not tell a second run from the first")
	}
	if out, err := r.update(t); err != nil {
		t.Fatalf("the second update failed: %v\n%s", err, out)
	}
	if second := r.sm.Disabled(); len(second) != len(first) {
		t.Errorf("the second update disabled %v, want nothing new on top of %v", second, first)
	}
}

// TestUpdateNamesACopyItCouldNotRead: a listing that did not answer is not "no
// copy" — the update names the repository and the cause and disables nothing,
// rather than reporting a repository it never saw.
func TestUpdateNamesACopyItCouldNotRead(t *testing.T) {
	const repo = enrolledRootsSandbox
	r := newEnrolledRootsRig(t, enrolledRootsOpts{repos: []string{repo}, proxy: true})
	r.sm.FailListWithFilter = ownBitbucketFilter(t, r, repo)

	out, err := r.update(t)
	if err != nil {
		t.Fatalf("a read that did not answer must not fail the update: %v\n%s", err, out)
	}
	if d := disabledOtherThanTheBundle(r); len(d) != 0 {
		t.Errorf("the update disabled %v while its read of the copy did not answer", d)
	}
	if !strings.Contains(out, repo+"'s own "+config.BitbucketSecret+" copy was not retired") {
		t.Errorf("the run does not name the copy it could not read:\n%s", out)
	}
	if !strings.Contains(out, "could not be read") {
		t.Errorf("the run does not say its read did not answer:\n%s", out)
	}
}
