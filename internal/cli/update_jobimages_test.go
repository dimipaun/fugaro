package cli

//fugaro:labels update

// The fixtures the update's job-image step is driven with. Its own tests are
// gone: the step moves a job the repository's spec named, and no spec names
// one any more (J5d-b9), so it moves nothing and every test that pinned a move
// went with the behaviour. What is left drives the step for the reads it still
// makes before it decides.

import (
	"context"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/repofiles"
)

// repoJobImagesEngine is the engine the step runs in: the update door's, with
// the installation's outputs the converge has read by the time the step runs,
// which is what a spec is built from.
func repoJobImagesEngine(t *testing.T, r *initRig, o ...*initOptions) *initEngine {
	t.Helper()
	opts := &initOptions{door: updateDoor.name}
	if len(o) > 0 {
		opts = o[0]
	}
	e := rigEngine(t, r, opts)
	e.r.res.Outputs = &infra.InstallationOutputs{
		ProjectName: initProjectName, RunsBucket: initRunsBucket,
		RegistryHost: "us-east5-docker.pkg.dev/proj-1234", LogView: initLogView,
	}
	return e
}

// useRepoFilesProvider hands the step a git provider that answers without a
// network: one repository, whose default branch holds yaml. It is this
// machine's provider, which is the one the GATED session's read uses
// (openRepoJobFiles).
func useRepoFilesProvider(t *testing.T, repo, yaml string) {
	t.Helper()
	p := &fake.Provider{Repo: repo, State: fake.State{Files: map[string]string{"fugaro.yaml": yaml}}}
	old := openRepoJobFiles
	openRepoJobFiles = func([]string, func(string)) (string, gitprov.Opener, error) {
		return "", gitprov.Static(p), nil
	}
	t.Cleanup(func() { openRepoJobFiles = old })
	t.Setenv(providers.EnvGitHubAppID, "12345")
	wasURL := repoServiceURL
	repoServiceURL = func(*localcfg.Config, string) string { return credentialsServiceURL }
	t.Cleanup(func() { repoServiceURL = wasURL })
	wasBB := openBitbucketRead
	openBitbucketRead = func(string, string, string, func(context.Context) (string, error)) (gitprov.Provider, error) {
		return p, nil
	}
	t.Cleanup(func() { openBitbucketRead = wasBB })
}

// useEnrolledJobRepos stands the project's enrolled list in for the reader the
// command makes it with (enrolledReposImpl, C1's seam): one readable view per
// repository named, each with the yaml of its own repositoy, and nothing else.
// A repository the step was not meant to see is not in the list at all, so a
// step that read one it should not have moves a job the test did not deploy.
func useEnrolledJobRepos(t *testing.T, repos []string, yaml string) {
	t.Helper()
	views := make([]repoView, 0, len(repos))
	for _, r := range repos {
		views = append(views, enrolledView(repofiles.Repo{Repo: r, Provider: "bitbucket", YAML: []byte(yaml)}, nil, nil))
	}
	stubEnrolledRepos(t, func(context.Context, enrolledIn) ([]repoView, []string) { return views, nil })
}
