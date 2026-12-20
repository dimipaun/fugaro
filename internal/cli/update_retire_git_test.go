package cli

//fugaro:labels update

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agentenv"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/infra"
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
	recordServicesAtThisRelease(t, r.imagesRig)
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

func gitRetireProjectLabels(logical string) map[string]string {
	return map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProject: initProjectName, gcp.LabelSecret: logical}
}

// TestUpdateKeepsDisabledGitCopy: a container whose versions are all disabled
// is an earlier step's reversible retirement of a value the bundle may never
// have held, so it stays; a container with no version at all holds nothing and
// may go.
func TestUpdateKeepsDisabledGitCopy(t *testing.T) {
	h := newGitCopyRig(t, []byte(config.GitHubAppKeySecret+": "+credsValue(t, "app")+"\n"), "")
	disabled := gcp.ProjectSecretID(initProjectName, config.BitbucketSecret)
	empty := gcp.ProjectSecretID(initProjectName, config.GitHubAppKeySecret)
	h.sm.Seed(disabled, gitRetireProjectLabels(config.BitbucketSecret), []byte(credsValue(t, "token")))
	h.sm.DisableVersions(disabled)
	h.sm.Seed(empty, gitRetireProjectLabels(config.GitHubAppKeySecret), nil)
	svc, err := gcp.NewSecrets(context.Background(), gcpOptions(h.eng.lc))
	if err != nil {
		t.Fatal(err)
	}
	_, root, err := bundleNodes([]byte(config.GitHubAppKeySecret + ": " + credsValue(t, "app") + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	why := h.eng.r.gitCopyKeepCause(context.Background(), svc, root, gitCandidate{id: disabled, logical: config.BitbucketSecret, project: true})
	if !strings.Contains(why, "disabled") {
		t.Errorf("a disabled-only container has keep cause %q, want one naming the disabled versions", why)
	}
	if why := h.eng.r.gitCopyKeepCause(context.Background(), svc, root, gitCandidate{id: empty, logical: config.GitHubAppKeySecret, project: true}); why != "" {
		t.Errorf("an empty container has keep cause %q, want none", why)
	}
}

// TestUpdateGitRetireFence: a coding agent's session and a Fugaro run each
// delete nothing and read no value, and are told the owner's command only when
// a candidate exists.
func TestUpdateGitRetireFence(t *testing.T) {
	markers := map[string]string{"agent session": agentenv.Markers[0], "run": managedFlagRunMarkers[0]}
	for name, marker := range markers {
		for _, candidate := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s candidate=%v", name, candidate), func(t *testing.T) {
				held := credsValue(t, "held")
				doc := config.BitbucketSecret + ": " + held + "\n" + credsvc.BitbucketReadConsumerSecret + ": " + credsValue(t, "consumer") + "\n"
				h := newGitCopyRig(t, []byte(doc), "")
				id := gcp.ProjectSecretID(initProjectName, config.BitbucketSecret)
				if candidate {
					h.sm.Seed(id, gitRetireProjectLabels(config.BitbucketSecret), []byte(held))
				}
				h.sm.AllowAccess()
				t.Setenv(marker, "1")
				h.eng.r.retireGitCopies(context.Background(), &infra.Clients{}, h.eng.lc, infra.InstallationSpec{})
				if d := h.sm.Deleted(); len(d) != 0 {
					t.Errorf("deleted = %v, want nothing", d)
				}
				if a := h.sm.Accessed(); len(a) != 0 {
					t.Errorf("values read = %v, want none", a)
				}
				if got := strings.Count(h.out.String(), "Your own terminal's"); (got == 1) != candidate || got > 1 {
					t.Errorf("the owner's command is named %d times with candidate=%v:\n%s", got, candidate, h.out.String())
				}
				if strings.Contains(string(h.sm.Latest(h.bundle)), "consumer") == false {
					t.Error("the bundle was rewritten")
				}
			})
		}
	}
}

// TestUpdateGitRetireOwedRow: the in-flight note names the git retirement
// while a candidate container exists, and not after it is gone.
func TestUpdateGitRetireOwedRow(t *testing.T) {
	h := newGitCopyRig(t, []byte(config.BitbucketSecret+": "+credsValue(t, "held")+"\n"), "")
	id := gcp.ProjectSecretID(initProjectName, config.BitbucketSecret)
	h.sm.Seed(id, gitRetireProjectLabels(config.BitbucketSecret), []byte(credsValue(t, "held")))
	h.sm.AllowAccess()
	if !h.eng.gitRetireOwed(context.Background()) {
		t.Error("the note does not name the retirement with a candidate container")
	}
	h.sm.Remove(id)
	if h.eng.gitRetireOwed(context.Background()) {
		t.Error("the note names the retirement with nothing to retire")
	}
}

// A session deletes nothing, so the in-flight note must not name a delete.
func TestUpdateGitRetireOwedRowIsFalseInASession(t *testing.T) {
	for _, marker := range []string{agentenv.Markers[0], managedFlagRunMarkers[0]} {
		h := newGitCopyRig(t, []byte(config.BitbucketSecret+": "+credsValue(t, "held")+"\n"), "")
		h.sm.Seed(gcp.ProjectSecretID(initProjectName, config.BitbucketSecret), gitRetireProjectLabels(config.BitbucketSecret), []byte(credsValue(t, "held")))
		h.sm.AllowAccess()
		t.Setenv(marker, "1")
		if h.eng.gitRetireOwed(context.Background()) {
			t.Errorf("the note names the retirement under %s", marker)
		}
	}
}

// TestUpdateKeepsPlannedGitCopyQuietly: the project-wide container a
// project_secrets entry plans is a job's mount, not a copy: update keeps it,
// reads none of its value and prints no "was kept" line, even where the bundle's value
// differs.
func TestUpdateKeepsPlannedGitCopyQuietly(t *testing.T) {
	h := newGitCopyRig(t, []byte(config.BitbucketSecret+": "+credsValue(t, "other")+"\n"), "")
	id := gcp.ProjectSecretID(initProjectName, config.BitbucketSecret)
	h.sm.Seed(id, gitRetireProjectLabels(config.BitbucketSecret), []byte(credsValue(t, "token")))
	h.sm.AllowAccess()
	h.eng.r.retireGitCopies(context.Background(), &infra.Clients{}, h.eng.lc, infra.InstallationSpec{ProjectSecrets: map[string]string{config.BitbucketSecret: id}})
	if d := h.sm.Deleted(); len(d) != 0 {
		t.Errorf("deleted = %v, want nothing", d)
	}
	if a := h.sm.Accessed(); slices.Contains(a, id) {
		t.Errorf("values read = %v, want none of %s", a, id)
	}
	if out := h.out.String(); strings.Contains(out, "was kept") {
		t.Errorf("a planned container drew a keep line:\n%s", out)
	}
}
