package cli

//fugaro:labels project

import (
	"context"
	"fmt"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/spf13/cobra"
	"slices"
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
	// The published list admits the repository, as the real mint requires.
	r.db.Set(projectpolicy.PathShared()+"/allow_repos", []string{"github/owner/repo-a", enrolEntry})
	stubEnrolledRead(t, nil, func(*cloudEnv) gitprov.Opener {
		return func(_ context.Context, kind, repo string) (gitprov.Provider, []string, error) {
			node, _ := r.db.Value(projectpolicy.PathShared()).(map[string]any)
			var admitted []string
			if l, ok := node["allow_repos"].([]any); ok {
				for _, e := range l {
					admitted = append(admitted, e.(string))
				}
			}
			if !projectpolicy.AdmitRepo(admitted, kind+"/"+repo) {
				return nil, nil, fmt.Errorf("the service does not admit %s/%s", kind, repo)
			}
			return held(repo, nil, yaml), nil, nil
		}
	})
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
	if err == nil || !strings.Contains(err.Error(), "run this from its checkout") {
		t.Fatalf("err = %v, want the refusal naming the checkout\n%s", err, out)
	}
	if len(err.Error()) > 140 {
		t.Errorf("the refusal is %d characters: %v", len(err.Error()), err)
	}
	if !strings.Contains(err.Error(), "--allow-list-only") {
		t.Errorf("the refusal does not name --allow-list-only: %v", err)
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
	if len(err.Error()) > 140 {
		t.Errorf("the refusal is %d characters: %v", len(err.Error()), err)
	}
	if got := readFileString(t, r.cfg); got != before {
		t.Errorf("the refused run wrote the local config:\n%s", got)
	}
}

func TestReposAddWithoutCheckoutRefusesARepositoryTheListDoesNotAdmit(t *testing.T) {
	r := remoteRig(t, remoteYAML)
	r.db.Set(projectpolicy.PathShared()+"/allow_repos", []string{"github/owner/repo-a"})
	enrolledReadOpener = func(*cloudEnv) gitprov.Opener {
		t.Error("the remote was read for a repository the published list does not admit")
		return nil
	}
	_, _, err := r.enrolOwnerAt(t, enrolEntry)
	if err == nil || !strings.Contains(err.Error(), "project repos add "+enrolEntry+" --allow-list-only") {
		t.Fatalf("err = %v, want the one-line refusal naming --allow-list-only", err)
	}
	if len(err.Error()) > 140 {
		t.Errorf("the refusal is %d characters", len(err.Error()))
	}
}

func TestReposAddWithoutCheckoutAdmitsTheCanonicalName(t *testing.T) {
	r := remoteRig(t, remoteYAML)
	out, _, err := r.enrolOwnerAt(t, enrolEntry+".git")
	if err != nil && strings.Contains(err.Error(), "allow-list") {
		t.Fatalf("a .git spelling of an admitted repository is refused as unadmitted: %v\n%s", err, out)
	}
}

func TestReposEnrolmentStageListDropsTheRepositoryStageWithoutACheckout(t *testing.T) {
	names := func(noCheckout bool) []string {
		var out []string
		for _, s := range reposEnrolmentStageList(&initEngine{r: newInitRun(&cobra.Command{}, &initOptions{}), lc: &localcfg.Config{}}, noCheckout) {
			out = append(out, s.Name())
		}
		return out
	}
	if got := names(true); slices.Contains(got, initflow.Repository) {
		t.Errorf("no-checkout stages = %v, want no %s", got, initflow.Repository)
	}
	if got := names(false); !slices.Contains(got, initflow.Repository) {
		t.Errorf("checkout stages = %v, want %s", got, initflow.Repository)
	}
}
