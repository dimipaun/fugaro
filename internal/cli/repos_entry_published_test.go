package cli

//fugaro:labels repo

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

const (
	pubLayer = "version: 1\nproject: belong\ngcp_project: fugaro-belong\ndefaults:\n  git:\n    provider: github\n"
	pubRepos = "repos:\n  acme/bare: { workflows: [web] }\n  acme/bb: { provider: bitbucket, workflows: [web] }\n"
)

var pubAnchor = SharedAnchor{Name: "belong", GCPProject: "fugaro-belong", Bucket: projRunsBucket}

// pubHome isolates the config and cache homes, writes the local config and,
// when layer is set, the layer file beside it.
func pubHome(t *testing.T, config, layer string) string {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	path, err := localcfg.ProjectPath(os.Getenv, "belong")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if layer != "" {
		if err := os.WriteFile(filepath.Join(filepath.Dir(path), "belong.repos.yaml"), []byte(layer), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func publishedProvider(t *testing.T, c *localcfg.Config, repo string) string {
	t.Helper()
	r, ok := c.Repos[repo]
	if !ok {
		t.Fatalf("no entry %s", repo)
	}
	return r.Provider
}

// An agent's view of the published document resolves an entry the document
// states no provider for.
func TestAgentViewFillsProvider(t *testing.T) {
	path := pubHome(t, projProjectKeys+pubRepos, pubLayer)
	pub, err := parseProjectDoc([]byte(projProjectKeys+pubRepos), pubAnchor)
	if err != nil {
		t.Fatal(err)
	}
	old := agentViewRead
	agentViewRead = func(context.Context, *localcfg.Config) (*localcfg.Config, int64, []byte, bool, error) {
		return pub, 5, nil, true, nil
	}
	t.Cleanup(func() { agentViewRead = old })
	t.Setenv("CLAUDECODE", "1")
	lc, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.SetIn(strings.NewReader(""))
	r := &initRun{cmd: cmd, o: &initOptions{}, w: io.Discard}
	r.setProject(lc)
	if r.agentViewErr != nil {
		t.Fatal(r.agentViewErr)
	}
	if got := publishedProvider(t, r.agentPub, "acme/bare"); got != "github" {
		t.Errorf("the pulled copy's provider = %q, want github", got)
	}
	if got := publishedProvider(t, lc, "acme/bare"); got != "github" {
		t.Errorf("the view's provider = %q, want github", got)
	}
	if got := publishedProvider(t, lc, "acme/bb"); got != "bitbucket" {
		t.Errorf("an entry that states its provider = %q, want bitbucket", got)
	}
}

// A shared-config read (a job's, a teammate's) fills from the layer it finds.
func TestSharedConfigFillsProvider(t *testing.T) {
	pubHome(t, projProjectKeys, pubLayer)
	c, err := parseProjectDoc([]byte(projProjectKeys+pubRepos), pubAnchor)
	if err != nil {
		t.Fatal(err)
	}
	if got := publishedProvider(t, c, "acme/bare"); got != "github" {
		t.Errorf("provider = %q, want github", got)
	}
	out, err := c.Marshal()
	if err != nil || strings.Contains(string(out), "provider: github") {
		t.Errorf("the filled copy writes what the layer says (%v):\n%s", err, out)
	}
}

// With no layer file or cache the entry stays empty, so the refusal that names
// repos.<name>.provider is the one today's.
func TestPublishedEntryWithNoLayerRefusesAsToday(t *testing.T) {
	pubHome(t, projProjectKeys, "")
	c, err := parseProjectDoc([]byte(projProjectKeys+pubRepos), pubAnchor)
	if err != nil {
		t.Fatal(err)
	}
	if got := publishedProvider(t, c, "acme/bare"); got != "" {
		t.Errorf("provider = %q, want none with no layer", got)
	}
}

// A published copy that states a provider the layer says, and a file that
// leaves it out, are the same config: no key is reported unpublished.
func TestUnchangedConfigShowsNoUnpublishedRepos(t *testing.T) {
	path := pubHome(t, projProjectKeys+pubRepos, pubLayer)
	file, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.Replace(projProjectKeys+pubRepos, "acme/bare: { workflows", "acme/bare: { provider: github, workflows", 1)
	pub, err := parseProjectDoc([]byte(doc), pubAnchor)
	if err != nil {
		t.Fatal(err)
	}
	if keys := unpublishedProjectKeys(file, pub); len(keys) != 0 {
		t.Errorf("unpublished keys = %v, want none", keys)
	}
}

// The agent's local write changes only the keys the stage changed: the repos
// the published view fills are left alone.
func TestAgentMinimalWriteLeavesReposAlone(t *testing.T) {
	path := pubHome(t, projProjectKeys+pubRepos, pubLayer)
	old := []byte(projProjectKeys + pubRepos)
	file, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	next, err := file.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := parseProjectDoc([]byte(strings.Replace(projProjectKeys+pubRepos, "acme/bare: { workflows", "acme/bare: { provider: github, workflows", 1)), pubAnchor)
	if err != nil {
		t.Fatal(err)
	}
	r := &initRun{agentPub: pub}
	out, err := r.agentMinimalWrite(old, next)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(old) {
		t.Errorf("the write changed an unchanged config:\n%s", out)
	}
}

// The memory compare of a publish sees no difference between a filled
// in-memory config and the file it came from.
func TestPublishMemoryCompareIgnoresTheFill(t *testing.T) {
	stated := strings.Replace(projProjectKeys+pubRepos, "acme/bare: { workflows", "acme/bare: { provider: github, workflows", 1)
	path := pubHome(t, stated, pubLayer)
	lc, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte(stated)
	out, err := withMemoryChanges(data, path, lc)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(data) {
		t.Errorf("an unchanged config changed the document:\n%s", out)
	}
}

// The config reloaded from bytes a stage wrote is filled like a loaded one.
func TestReloadWrittenFills(t *testing.T) {
	pubHome(t, projProjectKeys, pubLayer)
	r := &initRun{cmd: &cobra.Command{}, o: &initOptions{}, w: io.Discard}
	r.cmd.SetIn(strings.NewReader(""))
	c := r.reloadWritten([]byte(projProjectKeys+pubRepos), nil)
	if c == nil {
		t.Fatal("the written bytes did not reload")
	}
	if got := publishedProvider(t, c, "acme/bare"); got != "github" {
		t.Errorf("provider = %q, want github", got)
	}
}
