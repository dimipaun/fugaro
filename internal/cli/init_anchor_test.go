package cli

//fugaro:labels init

// The shared rig the preview, image-refresh and anchor-check tests read a
// checkout through: a fake terraform on PATH, a checkout of acme/app as the
// working directory, a fake runs bucket for build records and a file:// bucket
// the shared config would be published to. The anchor flag itself is gone
// (U9b, R14) — the gcp_project line is `fugaro project repos add`'s — so
// what is left here is the rig and the check-text tests, and the flag tests
// themselves live in project_enroll_anchor_test.go.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// anchorModeRig is the init rig's local config (a fake terraform on PATH,
// whose calls are logged) with acme/app onboarded, a checkout of acme/app as
// the working directory, a fake runs bucket for the build records and a
// file:// bucket the shared config would be published to.
type anchorModeRig struct {
	*initRig
	dir, root, path, yaml, published string
}

func newAnchorModeRig(t *testing.T, yaml string, onboarded bool) *anchorModeRig {
	t.Helper()
	for _, k := range agentMarkers {
		t.Setenv(k, "") // this session may be a coding agent's
	}
	r := &anchorModeRig{initRig: newInitRig(t), yaml: yaml}
	// These rigs run `fugaro update`'s own stages against a project the fixture
	// flags managed, and a cloud step the gate admits leaves an audit record
	// that has to name the account: the read is answered here rather than by
	// the developer's own credentials (isolateGateCredentials).
	isolateGateCredentials(t)
	if onboarded {
		r.appendConfig(t, "  acme/app: { provider: github, workflows: [app] }\n")
	}
	r.published = sharedRuns(t)
	r.dir = repoCheckout(t, githubOrigin, yaml)
	t.Chdir(r.dir)
	out, err := exec.Command("git", "-C", r.dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Fatal(err)
	}
	r.root = strings.TrimSpace(string(out))
	r.path = filepath.Join(r.root, "fugaro.yaml")
	records = map[string]string{}
	prev := openRecordBucket
	openRecordBucket = openFakeRecords
	t.Cleanup(func() { openRecordBucket = prev })
	return r
}

func anchorModeYAML() string { return checkoutYAML("github", "oauth", "aurora", "") }

func withRigAnchor(yaml string) string {
	return strings.Replace(yaml, "project: aurora\n", "project: aurora\ngcp_project: proj-1234\n", 1)
}

// releaseBase is a release base image a current build ran FROM.
const releaseBase = "ghcr.io/dimipaun/fugaro-base:0.4.0@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// putWorkflowRecordFrom is a build record of acme/app's workflow wf submitted
// by a fugaro of version, built FROM base ("" for a record that does not say).
func putWorkflowRecordFrom(wf, version, base string) {
	putRepoWorkflowRecordFrom("acme/app", wf, version, base)
}

// putRepoWorkflowRecordFrom is that record for any repository of the project:
// the shape a real Cloud Build's own record step writes.
func putRepoWorkflowRecordFrom(repo, wf, version, base string) {
	slug, _ := task.Slug("github", repo)
	records[imagecheck.RecordKey(slug, wf)] = `{"version":1,"fugaro_version":"` + version + `","base_ref":"` + base + `"}`
}

// check asserts the checkout's fugaro.yaml, the terraform log, the registry
// and the shared-config bucket: the run touches none of them unless it writes
// the line, which want says.
func (r *anchorModeRig) check(t *testing.T, want string) {
	t.Helper()
	if got := readYAML(t, r.dir); got != want {
		t.Errorf("fugaro.yaml:\n%s\nwant:\n%s", got, want)
	}
	if calls := r.calls(t); len(calls) != 0 {
		t.Errorf("the run ran terraform: %q", calls)
	}
	if reqs := r.ar.Requests(); len(reqs) != 0 {
		t.Errorf("the run called Artifact Registry: %+v", reqs)
	}
	if ents, err := os.ReadDir(r.published); err != nil || len(ents) != 0 {
		t.Errorf("the run published to the runs bucket: %v %v", ents, err)
	}
}

// doctor says the same, as information, in a listed repository's checkout.
func TestDoctorNotesTheAnchor(t *testing.T) {
	noProjectLayerBucket(t)
	for _, c := range []struct {
		yaml   string
		listed bool
		want   bool
	}{
		{"version: 1\nproject: aurora\n", true, true},
		{"version: 1\nproject: aurora\ngcp_project: proj-1234\n", true, false},
		{"version: 1\nproject: aurora\n", false, false},
	} {
		r := newDoctorRig(t)
		if c.listed {
			if err := os.WriteFile(r.cfgPath, []byte(r.cfg+"repos:\n  acme/app: { provider: github, workflows: [app] }\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		dir := gitCheckout(t, filepath.Join(r.dir, "app"), c.yaml)
		testutil.Git(t, dir, "remote", "add", "origin", githubOrigin)
		t.Chdir(dir)
		o := doctorJSON(t)
		ch, ok := doctorCheckByID(o.Checks, "gcp-project-line")
		if ok != c.want || (ok && (ch.Severity != "info" || ch.Problem != anchorHintText("acme/app"))) {
			t.Errorf("%q listed %v: check %+v (%v)", c.yaml, c.listed, ch, ok)
		}
	}
}

// A registry host that cannot be worked out is said as such, not taken for
// a custom base image.
// A local-config path with a space is quoted in the fix.
// With no base kind known, fugaro image refresh cannot be named (it needs a
// kind), so the fix is fugaro image build for the workflow, then repos add.
// The base a build ran FROM is a release image of the workflow's own kind,
// on any host, at or after the field; anything else is refused.
// repoReady is an applied installation of aurora with a base image for
// base, and a repository plan with nothing to change: update --repo of the
// listed acme/sandbox runs to its end.
func (r *initRig) repoReady(t *testing.T) {
	t.Helper()
	r.installationState(t)
	r.appendConfig(t, "base_images: {base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:0.4.0}\n")
	r.setPlan(t)
	r.script["plan"] = map[string]any{"exit": 0}
	r.script["show"] = map[string]any{"stdout": `{"format_version":"1.0","values":{"root_module":{"resources":[{"address":"x"}]}}}`}
	r.save(t)
}

// The pinned remote path is a release base image everywhere the release
// regexp is read — recipes_skew's skew gate, the layered-config gate
// (image_layer.go) and imagePredates. A narrowed edit here would make every
// migrated repository look like it predates the release, silently.
