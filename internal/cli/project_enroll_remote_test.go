package cli

//fugaro:labels project

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// remoteYAML is a shared-job repository's fugaro.yaml as the remote holds it,
// with the project anchor already committed.
const remoteYAML = "version: 1\nproject: aurora\ngcp_project: proj-1234\ngit: { provider: github, base_branch: develop }\nworkflows:\n  web: { commands: { build: sh build.sh, test: sh test.sh } }\n"

// remoteRig is the enrolment world with the working directory in no checkout
// and the repository's remote holding yaml.
func remoteRig(t *testing.T, yaml string) *addRig {
	t.Helper()
	r := enrolRig(t)
	t.Chdir(t.TempDir())
	ownerAtTheTerminal(t)
	stubEnrolledRead(t, nil, enrolledFakeOpener(map[string]gitprov.Provider{
		"github/" + enrolRepo: held(enrolRepo, nil, yaml),
	}))
	r.db.Set(projectpolicy.PathShared()+"/profiles", map[string]any{"standard": map[string]any{"provider": "github", "cpu": 2, "memory": "8Gi", "timeout_class": "6h"}})
	return r
}

func TestReposAddEnrolsASharedJobRepositoryWithoutACheckout(t *testing.T) {
	r := remoteRig(t, remoteYAML)
	out, _, err := r.enrolOwnerAt(t, enrolEntry)
	if err != nil {
		t.Fatalf("project repos add %s outside a checkout: %v\n%s", enrolEntry, err, out)
	}
	for _, want := range []string{"workflows [web]", "base branch develop", "enrolled " + enrolEntry} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\nrepository ") {
		t.Errorf("the report has a repository row for a root nothing deployed:\n%s", out)
	}
	if strings.Contains(out, "from the checkout") {
		t.Errorf("the plan names a checkout there is none of:\n%s", out)
	}
	if !strings.Contains(readFileString(t, r.cfg), enrolRepo) {
		t.Errorf("the local config holds no entry for %s:\n%s", enrolRepo, readFileString(t, r.cfg))
	}
}

func TestReposAddOwnRootRepositoryStillNeedsItsCheckout(t *testing.T) {
	r := remoteRig(t, remoteYAML)
	// No profile of the repository's provider serves it, so its job is its own
	// root's and nothing outside a checkout can deploy that.
	r.db.Set(projectpolicy.PathShared()+"/profiles", nil)
	before := readFileString(t, r.cfg)
	out, _, err := r.enrolOwnerAt(t, enrolEntry)
	if err == nil || !strings.Contains(err.Error(), "from a checkout of "+enrolRepo) {
		t.Fatalf("err = %v, want the refusal naming the checkout\n%s", err, out)
	}
	if got := readFileString(t, r.cfg); got != before {
		t.Errorf("the refused run wrote the local config:\n%s", got)
	}
}

func TestReposAddWithoutCheckoutPrintsTheAnchorLine(t *testing.T) {
	r := remoteRig(t, strings.Replace(remoteYAML, "gcp_project: proj-1234\n", "", 1))
	out, _, err := r.enrolOwnerAt(t, enrolEntry)
	if err != nil {
		t.Fatalf("project repos add %s: %v\n%s", enrolEntry, err, out)
	}
	if !strings.Contains(out, "gcp_project: proj-1234") || !strings.Contains(out, "commit") {
		t.Errorf("the output prints no gcp_project line to commit:\n%s", out)
	}
}

func TestReposAddWithoutCheckoutReadsNothingInAnAgentSession(t *testing.T) {
	r := remoteRig(t, remoteYAML)
	t.Setenv("CLAUDECODE", "1")
	enrolledReadOpener = func(*cloudEnv) gitprov.Opener {
		t.Error("a provider was opened in a coding agent's session")
		return nil
	}
	before := readFileString(t, r.cfg)
	out, _, err := r.enrolOwnerAt(t, enrolEntry)
	if err == nil {
		t.Fatalf("project repos add read a remote in an agent session:\n%s", out)
	}
	if got := readFileString(t, r.cfg); got != before {
		t.Errorf("the refused run wrote the local config:\n%s", got)
	}
}
