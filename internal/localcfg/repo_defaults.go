package localcfg

import (
	"path/filepath"
	"slices"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// FillRepoDefaults gives each entry with no provider the layer's
// defaults.git.provider, and each with no base_branch the config's own, and
// remembers both so Marshal leaves out what the project already says. A copy of
// c keeps them, so it fills and strips the same way. An empty layerProvider
// fills no provider.
func (c *Config) FillRepoDefaults(layerProvider string) {
	c.filled, c.layerProvider = true, layerProvider
	if len(c.Repos) == 0 {
		return
	}
	// A new map: c may be a shallow copy that shares its Repos with the source.
	repos := make(map[string]Repo, len(c.Repos))
	for k, r := range c.Repos {
		if r.Provider == "" {
			r.Provider = layerProvider
		}
		if r.BaseBranch == "" {
			r.BaseBranch = c.BaseBranch
		}
		repos[k] = r
	}
	c.Repos = repos
}

// FillLike fills c the way src was filled, so a config re-read from the same
// file strips on write what src's fill would put back. An unfilled src fills
// nothing. What the run decided about workflow_images comes along too.
func (c *Config) FillLike(src *Config) {
	c.workflowMapped, c.workflowGone = src.workflowMapped, src.workflowGone
	if src.filled {
		c.FillRepoDefaults(src.layerProvider)
	}
}

// SetBaseBranch moves the project's base branch. An entry that held the old one
// only by the fill follows it, or Marshal would write the old branch into it.
func (c *Config) SetBaseBranch(b string) {
	if c.filled && len(c.Repos) > 0 {
		repos := make(map[string]Repo, len(c.Repos))
		for k, r := range c.Repos {
			if r.BaseBranch == c.BaseBranch {
				r.BaseBranch = b
			}
			repos[k] = r
		}
		c.Repos = repos
	}
	c.BaseBranch = b
}

// OwnBaseBranch is r's own base_branch: "" when it is only the project's value
// the fill put there, which is what a reader that reports where a branch came
// from must see.
func (c *Config) OwnBaseBranch(r Repo) string {
	if c.filled && r.BaseBranch == c.BaseBranch {
		return ""
	}
	return r.BaseBranch
}

// strippedRepos is Repos without the values FillRepoDefaults would put back.
func (c *Config) strippedRepos() map[string]Repo {
	repos := make(map[string]Repo, len(c.Repos))
	for k, r := range c.Repos {
		if r.Provider == c.layerProvider {
			r.Provider = ""
		}
		if r.BaseBranch == c.BaseBranch {
			r.BaseBranch = ""
		}
		repos[k] = r
	}
	return repos
}

// layerProviderFor is defaults.git.provider of project name's layer: the file
// beside the config at path, else the layer cache. "" when neither holds a
// valid one (D4668).
func layerProviderFor(getenv func(string) string, path, name, gcp string) string {
	if config.ProjectNameRE.MatchString(name) {
		if data, err := config.ReadRegular(filepath.Join(filepath.Dir(path), name+".repos.yaml"), config.ReposMaxBytes); err == nil {
			if p := providerOfLayer(data, name, gcp); p != "" {
				return p
			}
		}
		if e, ok := LoadReposCache(getenv, name); ok && e.GCPProject == gcp {
			return providerOfLayer([]byte(e.YAML), name, gcp)
		}
	}
	return ""
}

// providerOfLayer reads only defaults.git.provider: the layer's own parse
// refuses far more than a fill needs, and its refusal belongs to its readers.
func providerOfLayer(data []byte, name, gcp string) string {
	var l struct {
		Project    string `yaml:"project"`
		GCPProject string `yaml:"gcp_project"`
		Defaults   struct {
			Git struct {
				Provider string `yaml:"provider"`
			} `yaml:"git"`
		} `yaml:"defaults"`
	}
	if yamledit.SafeDecode(func() error { return yaml.Unmarshal(data, &l) }) != nil {
		return ""
	}
	// A layer naming another project is not this project's (layer_resolve's anchor).
	if l.Project != name || l.GCPProject != gcp {
		return ""
	}
	if p := l.Defaults.Git.Provider; slices.Contains(config.Providers, p) {
		return p
	}
	return ""
}

// LayerProvider is defaults.git.provider of project name's layer on this
// machine (the file beside its config, else the cache), "" when there is none.
func LayerProvider(getenv func(string) string, name, gcp string) string {
	path, err := ProjectPath(getenv, name)
	if err != nil {
		return ""
	}
	return layerProviderFor(getenv, path, name, gcp)
}
