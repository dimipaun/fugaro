package cli

//fugaro:labels project

import (
	"context"
	"fmt"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/spf13/cobra"
	"maps"
	"net/http"
	"os"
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
	r.db.Set(projectpolicy.PathShared()+"/job_shapes", map[string]any{"standard": map[string]any{"provider": "github", "cpu": 2, "memory": "8Gi", "timeout_class": "6h"}})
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
	r.db.Set(projectpolicy.PathShared()+"/job_shapes", nil)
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

// unadmittedRemoteRig is remoteRig with the repository enrolled in the local
// config but not on the published list, the state of issue 5809. admitted
// reports what the list held each time the remote was read.
func unadmittedRemoteRig(t *testing.T, yaml string, readErr error) (r *addRig, admitted *[]bool) {
	t.Helper()
	r = remoteRig(t, yaml)
	cfg := strings.Replace(readFileString(t, r.cfg), "  owner/repo-a:", "  owner/repo-b: { provider: github, workflows: [web] }\n  owner/repo-a:", 1)
	if err := os.WriteFile(r.cfg, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	r.db.Set(projectpolicy.PathShared()+"/allow_repos", []string{"github/owner/repo-a"})
	admitted = new([]bool)
	inner := enrolledReadOpener
	enrolledReadOpener = func(e *cloudEnv) gitprov.Opener {
		open := inner(e)
		return func(ctx context.Context, kind, repo string) (gitprov.Provider, []string, error) {
			*admitted = append(*admitted, slices.Contains(publishedAllow(r), kind+"/"+repo))
			if readErr != nil {
				return nil, nil, readErr
			}
			return open(ctx, kind, repo)
		}
	}
	return r, admitted
}

func publishedAllow(r *addRig) []string {
	node, _ := r.db.Value(projectpolicy.PathShared()).(map[string]any)
	var out []string
	if l, ok := node["allow_repos"].([]any); ok {
		for _, e := range l {
			out = append(out, e.(string))
		}
	}
	return out
}

func TestReposAddWithoutCheckoutAdmitsBeforeTheReadAndEnrolsInOneRun(t *testing.T) {
	r, admitted := unadmittedRemoteRig(t, remoteYAML, nil)
	out, _, err := r.enrolOwnerAt(t, enrolEntry)
	if err != nil {
		t.Fatalf("project repos add %s, enrolled but not admitted: %v\n%s", enrolEntry, err, out)
	}
	if len(*admitted) == 0 || slices.Contains(*admitted, false) {
		t.Errorf("the remote was read before the admission was published: %v", *admitted)
	}
	if !slices.Contains(publishedAllow(r), enrolEntry) {
		t.Errorf("the published list lacks %s: %v", enrolEntry, publishedAllow(r))
	}
	if !strings.Contains(out, "enrolled "+enrolEntry) {
		t.Errorf("the run did not end enrolled:\n%s", out)
	}
}

func TestReposAddWithoutCheckoutKeepsTheAdmissionWhenTheReadFails(t *testing.T) {
	r, admitted := unadmittedRemoteRig(t, remoteYAML, fmt.Errorf("the forge is down"))
	before := readFileString(t, r.cfg)
	out, _, err := r.enrolOwnerAt(t, enrolEntry)
	if err == nil {
		t.Fatalf("a failed read enrolled the repository:\n%s", out)
	}
	if len(*admitted) == 0 || slices.Contains(*admitted, false) {
		t.Errorf("the remote was read before the admission was published: %v", *admitted)
	}
	if !slices.Contains(publishedAllow(r), enrolEntry) {
		t.Errorf("the admission was rolled back: %v", publishedAllow(r))
	}
	if !strings.Contains(out, enrolEntry+" stays on the allow-list") {
		t.Errorf("the output does not say the admission stays:\n%s", out)
	}
	if got := readFileString(t, r.cfg); got != before {
		t.Errorf("the failed run wrote the local config:\n%s", got)
	}
}

func TestReposAddWithoutCheckoutAgentSessionAdmitsNothing(t *testing.T) {
	r, _ := unadmittedRemoteRig(t, remoteYAML, nil)
	t.Setenv("CLAUDECODE", "1")
	enrolledReadOpener = func(*cloudEnv) gitprov.Opener {
		t.Error("a provider was opened in a coding agent's session")
		return nil
	}
	if _, _, err := r.enrolOwnerAt(t, enrolEntry); err == nil || !strings.Contains(err.Error(), "agent's session") {
		t.Fatalf("err = %v, want the agent refusal", err)
	}
	if slices.Contains(publishedAllow(r), enrolEntry) {
		t.Errorf("an agent session admitted %s: %v", enrolEntry, publishedAllow(r))
	}
}

func TestReposAddWithoutCheckoutOwnRootAdmitsNothing(t *testing.T) {
	r, _ := unadmittedRemoteRig(t, remoteYAML, nil)
	r.db.Set(projectpolicy.PathShared()+"/job_shapes", nil)
	if _, _, err := r.enrolOwnerAt(t, enrolEntry); err == nil || !strings.Contains(err.Error(), "run this from its checkout") {
		t.Fatalf("err = %v, want the refusal naming the checkout", err)
	}
	if slices.Contains(publishedAllow(r), enrolEntry) {
		t.Errorf("an own-root repository was admitted: %v", publishedAllow(r))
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

func TestReposAddRefusesAPrefixTheEntryContradicts(t *testing.T) {
	r, admitted := unadmittedRemoteRig(t, remoteYAML, nil)
	_, _, err := r.enrolOwnerAt(t, "bitbucket/"+enrolRepo)
	if err == nil || !strings.Contains(err.Error(), "not bitbucket") {
		t.Fatalf("err = %v, want the refusal naming both providers", err)
	}
	if len(err.Error()) > 140 {
		t.Errorf("the refusal is %d characters: %v", len(err.Error()), err)
	}
	if got := publishedAllow(r); !slices.Equal(got, []string{"github/owner/repo-a"}) {
		t.Errorf("a contradicted provider was admitted: %v", got)
	}
	if len(*admitted) != 0 {
		t.Errorf("the remote was read %d times", len(*admitted))
	}
}

func TestReposAddWithoutCheckoutRefusesAConcurrentAllowListWrite(t *testing.T) {
	r, admitted := unadmittedRemoteRig(t, remoteYAML, nil)
	other, _ := r.db.Value(projectpolicy.PathShared()).(map[string]any)
	other = maps.Clone(other)
	other["allow_repos"] = []string{"github/owner/repo-a", "github/owner/other"}
	c := &policyConflictOnce{rt: http.DefaultTransport, db: r.db, val: other}
	budgetTransport = c
	t.Cleanup(func() { budgetTransport = nil })
	before := readFileString(t, r.cfg)
	_, _, err := r.enrolOwnerAt(t, enrolEntry)
	if !c.done {
		t.Fatal("no write was attempted, so the conflict never happened")
	}
	if err == nil || !strings.Contains(err.Error(), "changed while this ran") {
		t.Fatalf("err = %v, want the concurrent-write refusal", err)
	}
	if got := publishedAllow(r); !slices.Equal(got, []string{"github/owner/repo-a", "github/owner/other"}) {
		t.Errorf("the other writer's list was overwritten: %v", got)
	}
	if len(*admitted) != 0 {
		t.Errorf("the remote was read %d times after a refused admission", len(*admitted))
	}
	if got := readFileString(t, r.cfg); got != before {
		t.Errorf("the refused run wrote the local config:\n%s", got)
	}
}

func TestReposAddWithoutCheckoutSaysTheAdmissionStaysOnALaterRefusal(t *testing.T) {
	r, _ := unadmittedRemoteRig(t, strings.Replace(remoteYAML, "web: {", "web: { image_name: nosuch,", 1), nil)
	out, _, err := r.enrolOwnerAt(t, enrolEntry)
	if err == nil || !strings.Contains(err.Error(), "cannot read the image") {
		t.Fatalf("err = %v, want the image refusal", err)
	}
	if !strings.Contains(out, enrolEntry+" stays on the allow-list") {
		t.Errorf("the output does not say the admission stays:\n%s", out)
	}
	if strings.Contains(err.Error(), "--allow-list-only") {
		t.Errorf("the refusal names --allow-list-only for an entry already on the list: %v", err)
	}
}

func TestReposAddWithoutCheckoutSaysTheAdmissionStaysOnAnUnbuiltImage(t *testing.T) {
	r, _ := unadmittedRemoteRig(t, remoteYAML, nil)
	enrolRecords(t, "base")
	out, _, err := r.enrolOwnerAt(t, enrolEntry)
	if err == nil || !strings.Contains(err.Error(), "is not built yet") {
		t.Fatalf("err = %v, want the unbuilt-image refusal", err)
	}
	if !strings.Contains(out, enrolEntry+" stays on the allow-list") {
		t.Errorf("the output does not say the admission stays:\n%s", out)
	}
}

func TestReposAddWithoutCheckoutAlreadyAdmittedSaysNothingStays(t *testing.T) {
	r := remoteRig(t, strings.Replace(remoteYAML, "web: {", "web: { image_name: nosuch,", 1))
	out, _, err := r.enrolOwnerAt(t, enrolEntry)
	if err == nil || !strings.Contains(err.Error(), "cannot read the image") {
		t.Fatalf("err = %v, want the image refusal", err)
	}
	if strings.Contains(out, "stays on the allow-list") {
		t.Errorf("a run that admitted nothing says an entry stays:\n%s", out)
	}
	if !strings.Contains(err.Error(), "--allow-list-only") {
		t.Errorf("the refusal of an already admitted repository lost its --allow-list-only hint: %v", err)
	}
}

func TestReposAddWithoutCheckoutTakesTheProviderFromTheAllowList(t *testing.T) {
	r := remoteRig(t, remoteYAML)
	out, _, err := r.enrolOwnerAt(t, enrolRepo)
	if err != nil {
		t.Fatalf("project repos add %s, admitted on github only: %v\n%s", enrolRepo, err, out)
	}
	if !strings.Contains(out, "enrolled "+enrolEntry) {
		t.Errorf("the run did not end enrolled as %s:\n%s", enrolEntry, out)
	}
}

func TestReposAddWithoutCheckoutRefusesAnAmbiguousAllowList(t *testing.T) {
	r := remoteRig(t, remoteYAML)
	r.db.Set(projectpolicy.PathShared()+"/allow_repos", []string{"bitbucket/" + enrolRepo, enrolEntry})
	enrolledReadOpener = func(*cloudEnv) gitprov.Opener {
		t.Error("a provider was opened for an ambiguous name")
		return nil
	}
	before := readFileString(t, r.cfg)
	_, _, err := r.enrolOwnerAt(t, enrolRepo)
	if err == nil || !strings.Contains(err.Error(), "bitbucket/"+enrolRepo) || !strings.Contains(err.Error(), enrolEntry) {
		t.Fatalf("err = %v, want the refusal naming both spellings", err)
	}
	if len(err.Error()) > 140 {
		t.Errorf("the refusal is %d characters: %v", len(err.Error()), err)
	}
	if got := readFileString(t, r.cfg); got != before {
		t.Errorf("the refused run wrote the local config:\n%s", got)
	}
}
