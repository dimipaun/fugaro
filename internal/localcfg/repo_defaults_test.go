package localcfg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const fillConfig = `version: 1
name: aurora
gcp_project: my-project
region: us-central1
runs_bucket: my-runs
registry: us-central1-docker.pkg.dev/my-project/fugaro
base_branch: develop
repos:
  acme/web: { provider: github, base_branch: develop, workflows: [web] }
  acme/api: { provider: bitbucket, base_branch: release, workflows: [web] }
  acme/bare: { workflows: [web] }
`

const fillLayer = "version: 1\nproject: aurora\ngcp_project: my-project\ndefaults:\n  git:\n    provider: github\n"

// fillEnv is an isolated config and cache home with the config written in it.
func fillEnv(t *testing.T, layer string) (path string, get func(string) string, cache string) {
	t.Helper()
	home, cache := t.TempDir(), t.TempDir()
	get = func(k string) string {
		switch k {
		case "HOME":
			return home
		case "XDG_CONFIG_HOME":
			return ""
		case "XDG_CACHE_HOME":
			return cache
		}
		return ""
	}
	path, err := ProjectPath(get, "aurora")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, fillConfig)
	if layer != "" {
		writeFile(t, filepath.Join(filepath.Dir(path), "aurora.repos.yaml"), layer)
	}
	return path, get, cache
}

func TestLoadFillsAndMarshalLeavesOut(t *testing.T) {
	_, get, _ := fillEnv(t, fillLayer)
	c, _, err := LoadProject(get, "aurora")
	if err != nil {
		t.Fatal(err)
	}
	if r := c.Repos["acme/bare"]; r.Provider != "github" || r.BaseBranch != "develop" {
		t.Fatalf("bare entry after load = %+v", r)
	}
	out, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if strings.Contains(s, "provider: github") || strings.Count(s, "base_branch: develop") != 1 {
		t.Fatalf("Marshal kept what the project says:\n%s", s)
	}
	if !strings.Contains(s, "provider: bitbucket") || !strings.Contains(s, "base_branch: release") {
		t.Fatalf("Marshal dropped what differs:\n%s", s)
	}
}

func TestLoadFillsFromTheLayerCache(t *testing.T) {
	path, get, cache := fillEnv(t, "")
	t.Setenv("XDG_CACHE_HOME", cache)
	if err := SaveReposCache(get, "aurora", SharedCacheEntry{GCPProject: "my-project", Bucket: "my-runs", CheckedAt: time.Now(), YAML: fillLayer}); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Repos["acme/bare"].Provider; got != "github" {
		t.Fatalf("provider = %q, want the cache's github", got)
	}
}

func TestLoadWithNoLayerFileOrCacheLeavesItEmpty(t *testing.T) {
	_, get, _ := fillEnv(t, "")
	c, _, err := LoadProject(get, "aurora")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Repos["acme/bare"].Provider; got != "" {
		t.Fatalf("provider = %q, want empty (D4668)", got)
	}
	out, _ := c.Marshal()
	if !strings.Contains(string(out), "provider: github") {
		t.Fatalf("with no layer nothing is stripped:\n%s", out)
	}
}

func TestWithPublishedFills(t *testing.T) {
	_, get, _ := fillEnv(t, fillLayer)
	c, _, err := LoadProject(get, "aurora")
	if err != nil {
		t.Fatal(err)
	}
	pub, err := Parse([]byte(strings.Replace(fillConfig, "  acme/bare: { workflows: [web] }\n", "  acme/new: { workflows: [web] }\n", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.WithPublished(pub, nil).Repos["acme/new"].Provider; got != "github" {
		t.Fatalf("published entry provider = %q, want github", got)
	}
	if c.Repos["acme/new"].Provider != "" || c.Repos["acme/bare"].Provider != "github" {
		t.Fatal("WithPublished changed its receiver")
	}
	if _, ok := pub.Repos["acme/new"]; !ok || pub.Repos["acme/new"].Provider != "" {
		t.Fatal("WithPublished wrote into the published config")
	}
}

func TestACopyStripsLikeItsSource(t *testing.T) {
	_, get, _ := fillEnv(t, fillLayer)
	c, _, _ := LoadProject(get, "aurora")
	cp := *c
	a, _ := c.Marshal()
	b, _ := cp.Marshal()
	if string(a) != string(b) || strings.Contains(string(b), "provider: github") {
		t.Fatalf("copy wrote\n%s\nsource wrote\n%s", b, a)
	}
}

func TestMarshalKeepsADifferentProvider(t *testing.T) {
	_, get, _ := fillEnv(t, fillLayer)
	c, _, _ := LoadProject(get, "aurora")
	out, _ := c.Marshal()
	if !strings.Contains(string(out), "provider: bitbucket") {
		t.Fatalf("lost a provider that differs:\n%s", out)
	}
}

func TestMarshalKeepsABranchWhenTheConfigNamesNone(t *testing.T) {
	_, get, _ := fillEnv(t, fillLayer)
	path, _ := ProjectPath(get, "aurora")
	writeFile(t, path, strings.Replace(fillConfig, "base_branch: develop\nrepos", "repos", 1))
	c, _, err := LoadProject(get, "aurora")
	if err != nil {
		t.Fatal(err)
	}
	out, _ := c.Marshal()
	if !strings.Contains(string(out), "base_branch: develop") {
		t.Fatalf("a branch no project value backs was dropped:\n%s", out)
	}
}

func TestLoadMarshalRoundTripIsStable(t *testing.T) {
	path, get, _ := fillEnv(t, fillLayer)
	c, _, _ := LoadProject(get, "aurora")
	first, _ := c.Marshal()
	if err := os.WriteFile(path, first, 0o600); err != nil {
		t.Fatal(err)
	}
	again, _, err := LoadProject(get, "aurora")
	if err != nil {
		t.Fatal(err)
	}
	second, _ := again.Marshal()
	if string(first) != string(second) {
		t.Fatalf("not stable:\n%s\nthen\n%s", first, second)
	}
}

func TestMarshalOfAnUnloadedConfigIsFull(t *testing.T) {
	c, err := Parse([]byte(fillConfig))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := c.Marshal()
	if !strings.Contains(string(out), "provider: github") || !strings.Contains(string(out), "base_branch: develop") {
		t.Fatalf("an unloaded config lost keys:\n%s", out)
	}
}

func TestAForeignLayerFillsAndStripsNothing(t *testing.T) {
	foreign := strings.Replace(fillLayer, "my-project", "someone-else", 1)
	foreign = strings.Replace(foreign, "github", "bitbucket", 1)
	check := func(t *testing.T, c *Config) {
		t.Helper()
		if got := c.Repos["acme/bare"].Provider; got != "" {
			t.Fatalf("filled %q from a foreign layer", got)
		}
		out, _ := c.Marshal()
		if !strings.Contains(string(out), "provider: github") {
			t.Fatalf("stripped against a foreign layer:\n%s", out)
		}
	}
	t.Run("cache", func(t *testing.T) {
		path, get, cache := fillEnv(t, "")
		t.Setenv("XDG_CACHE_HOME", cache)
		if err := SaveReposCache(get, "aurora", SharedCacheEntry{GCPProject: "someone-else", Bucket: "b", CheckedAt: time.Now(), YAML: strings.Replace(fillLayer, "github", "bitbucket", 1)}); err != nil {
			t.Fatal(err)
		}
		c, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		check(t, c)
	})
	t.Run("file", func(t *testing.T) {
		_, get, _ := fillEnv(t, foreign)
		c, _, err := LoadProject(get, "aurora")
		if err != nil {
			t.Fatal(err)
		}
		check(t, c)
	})
}

func TestSetBaseBranchMovesFilledEntries(t *testing.T) {
	_, get, _ := fillEnv(t, fillLayer)
	c, _, err := LoadProject(get, "aurora")
	if err != nil {
		t.Fatal(err)
	}
	c.SetBaseBranch("trunk")
	if got := c.Repos["acme/bare"].BaseBranch; got != "trunk" {
		t.Fatalf("filled entry kept %q", got)
	}
	if got := c.Repos["acme/api"].BaseBranch; got != "release" {
		t.Fatalf("an entry with its own branch moved to %q", got)
	}
	out, _ := c.Marshal()
	s := string(out)
	if strings.Contains(s, "develop") || !strings.Contains(s, "base_branch: trunk\n") || !strings.Contains(s, "base_branch: release") {
		t.Fatalf("Marshal after SetBaseBranch:\n%s", s)
	}
}

func TestSetBaseBranchOnAnUnloadedConfigJustSetsIt(t *testing.T) {
	c, err := Parse([]byte(fillConfig))
	if err != nil {
		t.Fatal(err)
	}
	c.SetBaseBranch("trunk")
	if c.BaseBranch != "trunk" || c.Repos["acme/web"].BaseBranch != "develop" {
		t.Fatalf("base %q, web %q", c.BaseBranch, c.Repos["acme/web"].BaseBranch)
	}
}

func TestALayerNamingAnotherProjectFillsNothing(t *testing.T) {
	_, get, _ := fillEnv(t, strings.Replace(fillLayer, "project: aurora", "project: other", 1))
	c, _, err := LoadProject(get, "aurora")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Repos["acme/bare"].Provider; got != "" {
		t.Fatalf("filled %q from a layer of another project", got)
	}
}

func TestACacheForeignThroughoutFillsNothing(t *testing.T) {
	path, get, cache := fillEnv(t, "")
	t.Setenv("XDG_CACHE_HOME", cache)
	y := strings.Replace(strings.Replace(fillLayer, "my-project", "someone-else", 1), "github", "bitbucket", 1)
	if err := SaveReposCache(get, "aurora", SharedCacheEntry{GCPProject: "someone-else", Bucket: "b", CheckedAt: time.Now(), YAML: y}); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Repos["acme/bare"].Provider; got != "" {
		t.Fatalf("filled %q", got)
	}
}

// TestDroppedWorkflowImageFollowsTheRun: a drop outlives a re-read of the config
// and takes away only the value it was judged at.
func TestDroppedWorkflowImageFollowsTheRun(t *testing.T) {
	const key = "github/acme/other/web"
	run := &Config{WorkflowImages: map[string]string{key: "base"}}
	run.DropWorkflowImage(key, "base")
	reread := &Config{}
	reread.FillLike(run)
	if got := reread.WorkflowImagesEffective(map[string]string{key: "base"}); got != nil {
		t.Errorf("the dropped entry is published again: %v", got)
	}
	if got := reread.WorkflowImagesEffective(map[string]string{key: "team"}); got[key] != "team" {
		t.Errorf("an entry changed since was dropped: %v", got)
	}
}
