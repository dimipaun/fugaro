package localcfg

import (
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
)

// Home is the file a top-level key of a project's config lives in.
type Home string

const (
	// HomeProject is <project>.yaml, which is the bucket's document byte for byte.
	HomeProject Home = "project"
	// HomeLocal is <project>.local.yaml, which never leaves this machine.
	HomeLocal Home = "local"
)

// localKeys is every key that stays on this machine: personal settings,
// merge-base bookkeeping, and the owed state that D4485 moves here. The rest
// of Config is the project's, `intake` included (D4484). landing_policy and
// orchestrator_runs_per_task are here because a CLI of a release before them
// refuses every edit of a file that holds one, and the shared file reaches machines of every release; the policy node is
// what carries it between them.
var localKeys = map[string]bool{
	"user": true, "commit_name": true, "commit_email": true, "endpoints": true,
	"orchestrator_daemon": true, "update_check": true,
	"policy_generation": true, "layer_generation": true, "project_config_generation": true,
	"setup_pending": true, "rigor_pending": true, "budget_pending": true, "node_removals": true,
	"local_runs": true, "landing_policy": true, "orchestrator_runs_per_task": true,
}

// localSubFields are the local keys nested inside a project key.
var localSubFields = map[string]bool{
	"credentials_service.repo_claim_deployed_at": true,
}

// neverWritten are derived: no file carries them, the loader recomputes them (R10).
var neverWritten = map[string]bool{"bucket_url": true, "registry": true}

var configKeys = func() map[string]bool {
	m := map[string]bool{}
	rt := reflect.TypeOf(Config{})
	for i := 0; i < rt.NumField(); i++ {
		if f := rt.Field(i); f.PkgPath == "" {
			m[yamlKeyOf(f)] = true
		}
	}
	return m
}()

// KeyHome says which file a top-level key of Config lives in; false for a
// key Config does not have.
func KeyHome(key string) (Home, bool) {
	if !configKeys[key] {
		return "", false
	}
	if localKeys[key] {
		return HomeLocal, true
	}
	return HomeProject, true
}

// IsLocalKey reports whether a top-level key, or a dotted sub-field, is local.
func IsLocalKey(key string) bool {
	return localKeys[key] || localSubFields[key]
}

// NeverWritten reports whether no file carries the key (R10).
func NeverWritten(key string) bool { return neverWritten[key] }

// LocalFile is this machine's local file of a project, beside ReposFile. Its
// name has a dot, so Projects() never lists it as a project.
func LocalFile(getenv func(string) string, name string) (string, error) {
	if !config.ProjectNameRE.MatchString(name) {
		return "", fmt.Errorf("%q is not a project name (1 to 40 of a-z, 0-9 and '-', starting and ending with a letter or digit)", name)
	}
	d, err := ProjectsDir(getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(d, name+".local.yaml"), nil
}

// WithPublished is an agent session's view (R9): every project key from pub,
// the published document, and every local key from c, this machine's file, with
// credentials_service's local sub-field kept from c. A key keep accepts is kept
// from c where pub holds none of it (R17: a document an older release wrote
// lacks the keys this release made shared).
func (c *Config) WithPublished(pub *Config, keep func(key string) bool) *Config {
	return c.withProjectKeys(pub, func(key string, v reflect.Value) bool { return keep != nil && keep(key) && v.IsZero() })
}

// withProjectKeys is c with every project key from pub but those skip accepts.
func (c *Config) withProjectKeys(pub *Config, skip func(key string, v reflect.Value) bool) *Config {
	out := *c
	v, from := reflect.ValueOf(&out).Elem(), reflect.ValueOf(pub).Elem()
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		key := yamlKeyOf(f)
		if home, ok := KeyHome(key); f.PkgPath != "" || !ok || home != HomeProject || NeverWritten(key) {
			continue
		}
		if skip(key, from.Field(i)) {
			continue
		}
		v.Field(i).Set(cloneRef(from.Field(i)))
	}
	if c.CredentialsService != nil && c.CredentialsService.RepoClaimDeployedAt != "" && out.CredentialsService != nil {
		cs := *out.CredentialsService
		cs.RepoClaimDeployedAt = c.CredentialsService.RepoClaimDeployedAt
		out.CredentialsService = &cs
	}
	if c.filled {
		out.FillRepoDefaults(c.layerProvider)
	}
	return &out
}

// TakeProjectKeys sets c's named project keys to what from holds, and leaves
// every other key, and a local sub-field of a taken one, as c has it.
func (c *Config) TakeProjectKeys(from *Config, keys []string) {
	if slices.Contains(keys, "base_branch") {
		c.SetBaseBranch(from.BaseBranch) // entries filled with the old one follow it
	}
	*c = *c.withProjectKeys(from, func(key string, _ reflect.Value) bool { return !slices.Contains(keys, key) })
}

// yamlKeyOf is the key a field of Config is written as.
func yamlKeyOf(f reflect.StructField) string {
	name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
	return name
}

// cloneRef copies a map or slice so the overlay shares none with pub.
func cloneRef(v reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Map:
		if v.IsNil() {
			return v
		}
		m := reflect.MakeMapWithSize(v.Type(), v.Len())
		for it := v.MapRange(); it.Next(); {
			m.SetMapIndex(it.Key(), it.Value())
		}
		return m
	case reflect.Ptr:
		if v.IsNil() {
			return v
		}
		n := reflect.New(v.Type().Elem())
		n.Elem().Set(cloneRef(v.Elem()))
		return n
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		for i := 0; i < v.NumField(); i++ {
			if f := out.Field(i); f.CanSet() {
				f.Set(cloneRef(v.Field(i)))
			}
		}
		return out
	case reflect.Slice:
		if v.IsNil() {
			return v
		}
		return reflect.AppendSlice(reflect.MakeSlice(v.Type(), 0, v.Len()), v)
	}
	return v
}
