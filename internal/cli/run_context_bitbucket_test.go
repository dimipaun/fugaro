package cli

//fugaro:labels run

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

const bbContextRepo = "workspace-a/lib"

// bbPolicy admits the Bitbucket workspace and places proxiedRepo's workflow on
// the profile job the fixture deploys.
func bbPolicy(t *testing.T) string {
	t.Helper()
	key, err := projectpolicy.WorkflowImageKey("bitbucket", proxiedRepo, "app")
	if err != nil {
		t.Fatal(err)
	}
	return `{"version":9,"allow_repos":["bitbucket/workspace-a/*"],"bitbucket_token":{"allow_repos":["bitbucket/workspace-a/*"],"proxy":true},"workflow_images":{"` +
		strings.ReplaceAll(key, "/", "%2F") + `":"` + projectJobMappedEntry + `"},` +
		`"profiles":{"standard":{"provider":"bitbucket","cpu":2,"memory":"4Gi","timeout_class":"6h"}}}`
}

func bbContextSpec(entries ...string) *task.Spec {
	_, spec := proxiedLaunchSpec()
	spec.ContextRepos = entries
	return spec
}

// TestContextReposRefusalBitbucketIsLifted: a Bitbucket run on a served job
// is not refused for being Bitbucket, and a launch naming none is judged by
// nothing here.
func TestContextReposRefusalBitbucketIsLifted(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	addProxiedRepo(t, f, releasePolicy, proxiedBlock, true)
	publishPolicy(t, f, bbPolicy(t))
	env := memEnv(t, f.cloudFixture)
	slug := mustSlug("bitbucket", proxiedRepo)
	if err := contextReposRefusal(context.Background(), env, slug, bbContextSpec(bbContextRepo)); err != nil {
		t.Fatalf("a Bitbucket run naming %s on a served job = %v, want no refusal", bbContextRepo, err)
	}
}

// TestContextReposRefusalBitbucketNeedsTheProxy: a run on a job the service's
// address is not handed to has no proxy to read through, and the cause fits
// one line.
func TestContextReposRefusalBitbucketNeedsTheProxy(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	f.noCredentialsService(t)
	addProxiedRepo(t, f, releasePolicy, "", true)
	publishPolicy(t, f, bbPolicy(t))
	env := fileEnv(t, f.cloudFixture)
	err := contextReposRefusal(context.Background(), env, mustSlug("bitbucket", proxiedRepo), bbContextSpec(bbContextRepo))
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("a Bitbucket run on a job with no proxy = %v, want a user refusal", err)
	}
	if !strings.Contains(err.Error(), "credentials service") || !strings.Contains(err.Error(), selfCommand()+" update") {
		t.Errorf("the refusal does not name the service and the fix: %v", err)
	}
	if n := len(strings.ReplaceAll(err.Error(), selfCommand(), "fugaro")); n >= 140 {
		t.Errorf("the refusal is %d characters, want under 140: %v", n, err)
	}
}

// TestContextReposRefusalBitbucketMustBeAdmitted: the repository is judged as
// the service judges it, by the provider-qualified name against the project's
// allow_repos.
func TestContextReposRefusalBitbucketMustBeAdmitted(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	publishPolicy(t, f, `{"version":9,"allow_repos":["bitbucket/workspace-a/repo-a"],"bitbucket_token":{"allow_repos":["bitbucket/workspace-a/*"],"proxy":true}}`)
	env := fileEnv(t, f.cloudFixture)
	slug, spec := mustSlug("bitbucket", proxiedRepo), bbContextSpec(bbContextRepo)
	err := launchPolicyGates(context.Background(), env, slug, spec, "app", false, false, io.Discard)
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("a context repository the policy does not admit = %v, want a user refusal", err)
	}
	const fix = "project repos add bitbucket/" + bbContextRepo
	if !strings.Contains(err.Error(), fix) {
		t.Errorf("the refusal does not name %q: %v", fix, err)
	}
	fits(t, err)
	// The fixed text is what the 140 bound covers: a long real name is the
	// variable part, which is never truncated.
	long := bbContextSpec("workspace-with-a-long-name/repository-of-long-name")
	fits(t, launchPolicyGates(context.Background(), env, slug, long, "app", false, false, io.Discard))
	publishPolicy(t, f, bbPolicy(t))
	env = fileEnv(t, f.cloudFixture)
	if err := launchPolicyGates(context.Background(), env, slug, spec, "app", false, false, io.Discard); err != nil {
		t.Fatalf("an admitted context repository was refused: %v", err)
	}
}

// TestContextReposRefusalBitbucketNoPolicyNamesBitbucket: the no-policy refusal
// tells a Bitbucket launch to add a bitbucket name.
func TestContextReposRefusalBitbucketNoPolicyNamesBitbucket(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	f.db.Set(projectpolicy.PathShared(), nil)
	env := fileEnv(t, f.cloudFixture)
	err := launchPolicyGates(context.Background(), env, mustSlug("bitbucket", proxiedRepo), bbContextSpec(bbContextRepo), "app", false, false, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "repos add bitbucket/<owner>/<name>") {
		t.Fatalf("the no-policy refusal for a Bitbucket launch = %v, want it to name bitbucket/<owner>/<name>", err)
	}
	fits(t, err)
}

// fits holds a refusal to the 140-character rule for the text we write.
func fits(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("want a refusal")
	}
	if n := len(strings.ReplaceAll(err.Error(), selfCommand(), "fugaro")); n >= 140 {
		t.Errorf("the refusal is %d characters, want under 140: %v", n, err)
	}
}

// TestContextReposRefusalBitbucketNeedsTheBlock: the service refuses every
// call when the block is absent, proxy is off or allow_repos does not admit
// the repository; the launch refuses the same cases.
func TestContextReposRefusalBitbucketNeedsTheBlock(t *testing.T) {
	const w = `"allow_repos":["bitbucket/workspace-a/*"]`
	for name, tc := range map[string]struct{ block, want string }{
		"no block":         {``, "proxy on"},
		"proxy off":        {`,"bitbucket_token":{` + w + `,"proxy":false}`, "proxy on"},
		"own repo missing": {`,"bitbucket_token":{"allow_repos":["bitbucket/workspace-a/lib"],"proxy":true}`, "bitbucket_token.allow_repos"},
		"context missing":  {`,"bitbucket_token":{"allow_repos":["bitbucket/workspace-a/repo-a"],"proxy":true}`, "bitbucket_token.allow_repos"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLaunchBudget(t, "enforce")
			publishPolicy(t, f, `{"version":9,`+w+tc.block+`}`)
			env := fileEnv(t, f.cloudFixture)
			err := launchPolicyGates(context.Background(), env, mustSlug("bitbucket", proxiedRepo), bbContextSpec(bbContextRepo), "app", false, false, io.Discard)
			fits(t, err)
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the refusal does not say %q: %v", tc.want, err)
			}
		})
	}
}

// TestContextReposBitbucketNoAppWarning: the GitHub App line is GitHub's alone.
func TestContextReposBitbucketNoAppWarning(t *testing.T) {
	var bb, gh strings.Builder
	warnContextApp(&bb, mustSlug("bitbucket", proxiedRepo), bbContextSpec(bbContextRepo))
	if bb.Len() != 0 {
		t.Errorf("a Bitbucket launch warns about the GitHub App: %q", bb.String())
	}
	spec := &task.Spec{Repo: "acme/app", ContextRepos: []string{"acme/lib"}}
	warnContextApp(&gh, mustSlug("github", "acme/app"), spec)
	if !strings.Contains(gh.String(), "GitHub App") {
		t.Errorf("a GitHub launch lost its App warning: %q", gh.String())
	}
}

// TestContextRefBitbucketReadsBitbucket: the ref of a Bitbucket context
// repository is read from Bitbucket, never from GitHub, and an unreadable one
// says why in one line.
func TestContextRefBitbucketReadsBitbucket(t *testing.T) {
	url, err := contextRefRemote("bitbucket", bbContextRepo)
	if err != nil || !strings.HasPrefix(url, "https://bitbucket.org/"+bbContextRepo) {
		t.Fatalf("contextRefRemote(bitbucket) = %q, %v, want a bitbucket.org URL", url, err)
	}
	old := contextRefRemote
	contextRefRemote = func(string, string) (string, error) { return t.TempDir() + "/none.git", nil }
	t.Cleanup(func() { contextRefRemote = old })
	_, err = resolveContextRef(context.Background(), "bitbucket", bbContextRepo, "main")
	if err == nil || !strings.Contains(err.Error(), "takes no @ref") {
		t.Fatalf("an unreadable Bitbucket ref = %v, want the private-repository cause", err)
	}
	fits(t, userErr("--context %s@main: %v", bbContextRepo, err))
}
