package cli

//fugaro:labels update

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
)

// gitRetireRig is an installation at the release that copied its git values
// into the bundle (G14): the bundle holds the App key and the project's
// Bitbucket token, still beside the copies in Secret Manager, and the entry the
// removed read consumer left. acme/app is its GitHub repository.
type gitRetireRig struct {
	*convergeRig
	bundle                              string
	app, token, repoApp, bundleConsumer string
}

func newGitRetireRig(t *testing.T, tokenInBundle string) *gitRetireRig {
	t.Helper()
	r := newConvergeRigYAML(t, v7Node(), retireCopiesYAML)
	r.appendConfig(t, "credentials_service: { url: "+credentialsServiceURL+" }\n")
	registerInstallation(t, r.initRig)
	dropProjectCopies(t, true)
	h := &gitRetireRig{convergeRig: r, app: credsValue(t, "app"), token: credsValue(t, "token")}
	doc := config.GitHubAppKeySecret + ": " + h.app + "\n" +
		config.BitbucketSecret + ": " + tokenInBundle + "\n" +
		credsvc.BitbucketReadConsumerSecret + ": " + credsValue(t, "consumer") + "\n" +
		config.AnthropicSecret + ": " + credsValue(t, "served") + "\n"
	h.bundle = bundleFixtureFor(t, r.sm, initProjectName, []byte(doc))
	for logical, value := range map[string]string{config.GitHubAppKeySecret: h.app, config.BitbucketSecret: h.token} {
		r.sm.Seed(gcp.ProjectSecretID(initProjectName, logical), map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProject: initProjectName, gcp.LabelSecret: logical}, []byte(value))
	}
	slug := mustSlug("github", "acme/app")
	label, err := gcp.RepoLabel(slug)
	if err != nil {
		t.Fatal(err)
	}
	h.repoApp = gcp.SecretID(slug, config.GitHubAppKeySecret)
	r.sm.Seed(h.repoApp, map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelSecret: config.GitHubAppKeySecret}, []byte(h.app))
	// The installation's outputs name the service, as the module's do: a run
	// that read none would drop the block the bundle is read through.
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"credentials_service": credentialsServiceOutput()})}
	r.save(t)
	return h
}

func (h *gitRetireRig) update(t *testing.T) string {
	t.Helper()
	return convergeOn(t, h.convergeRig, []string{"policy-rules-skew", "repo-plugin-pin"})
}

func (h *gitRetireRig) bundleNow(t *testing.T) string { return string(h.sm.Latest(h.bundle)) }

// TestUpdateRetiresGitCopies: one `fugaro update` deletes the git containers
// whose very value the bundle holds, and keeps, with its cause, the one whose
// value the bundle does not: the delete never takes the last copy.
func TestUpdateRetiresGitCopies(t *testing.T) {
	h := newGitRetireRig(t, credsValue(t, "other"))
	out := h.update(t)

	d := h.sm.Deleted()
	for _, id := range []string{gcp.ProjectSecretID(initProjectName, config.GitHubAppKeySecret), h.repoApp} {
		if !slices.Contains(d, id) {
			t.Errorf("%s was not deleted although the bundle holds its value; deleted = %v", id, d)
		}
	}
	if kept := gcp.ProjectSecretID(initProjectName, config.BitbucketSecret); slices.Contains(d, kept) {
		t.Errorf("%s was deleted although the bundle holds a different value", kept)
	}
	for _, want := range []string{"retired project-wide git credential copies: 1 marked, 1 deleted (0 left alive)", "retired repository git credential copies: 1 deleted (0 left alive)", "the bundle does not hold its value"} {
		if !strings.Contains(out, want) {
			t.Errorf("the run did not say %q:\n%s", want, out)
		}
	}
	assertNoValue(t, out, h.app, h.token)
}

// TestUpdateKeepsCopyAJobNames: a container a deployed job of the release behind
// still mounts is marked retired and kept alive for that run, and a jobs read
// that fails deletes nothing at all (G4).
func TestUpdateKeepsCopyAJobNames(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*gitRetireRig)
		want  string
	}{
		{"a job names the project copy", func(h *gitRetireRig) {
			h.run.AddJob("fugaro-acme-app-app", "2", "4Gi")
			h.run.SetJobSecretRefs("fugaro-acme-app-app", map[string]string{"APP_KEY": gcp.ProjectSecretID(initProjectName, config.GitHubAppKeySecret)})
		}, "2 marked, 1 deleted (1 left alive)"},
		{"the jobs cannot be read", func(h *gitRetireRig) { h.run.FailListWith = http.StatusForbidden }, "the Cloud Run jobs could not be read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newGitRetireRig(t, h0(t))
			tc.setup(h)
			out := h.update(t)
			if d := h.sm.Deleted(); slices.Contains(d, gcp.ProjectSecretID(initProjectName, config.GitHubAppKeySecret)) {
				t.Errorf("deleted = %v; the project copy a job names must stay", d)
			}
			if !strings.Contains(out, tc.want) {
				t.Errorf("the run did not say %q:\n%s", tc.want, out)
			}
		})
	}
}

func h0(t *testing.T) string { return credsValue(t, "token") }

// TestUpdateRemovesReadConsumer: the entry a release behind wrote leaves the
// bundle as one new version that keeps every other entry byte for byte.
func TestUpdateRemovesReadConsumer(t *testing.T) {
	h := newGitRetireRig(t, h0(t))
	out := h.update(t)

	got := h.bundleNow(t)
	if strings.Contains(got, credsvc.BitbucketReadConsumerSecret) {
		t.Errorf("the bundle still holds the read consumer:\n%s", got)
	}
	for _, want := range []string{config.GitHubAppKeySecret + ": " + h.app, config.BitbucketSecret + ": " + h.token, config.AnthropicSecret + ": "} {
		if !strings.Contains(got, want) {
			t.Errorf("the bundle lost %q", strings.SplitN(want, ":", 2)[0])
		}
	}
	if !strings.Contains(out, "removed "+credsvc.BitbucketReadConsumerSecret+" from the credentials service's bundle") {
		t.Errorf("the run did not report the removal:\n%s", out)
	}
	if _, err := credsvc.ParseBundle([]byte(got)); err != nil {
		t.Errorf("the service's loader refuses the new version: %v", err)
	}
}
