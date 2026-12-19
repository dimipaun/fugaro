package localcfg

import (
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestKeyHomeCoversEveryField(t *testing.T) {
	rt := reflect.TypeOf(Config{})
	seen := 0
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		if f.PkgPath != "" {
			continue
		}
		key := yamlKeyOf(f)
		if h, ok := KeyHome(key); !ok || (h != HomeProject && h != HomeLocal) {
			t.Errorf("Config field %s (key %s) has no home in KeyHome: classify it", f.Name, key)
		}
		seen++
	}
	if seen == 0 {
		t.Fatal("no Config field was read; the test proves nothing")
	}
	if _, ok := KeyHome("no_such_key"); ok {
		t.Error("KeyHome knows a key Config does not have")
	}
}

func TestKeyHomeLocalKeys(t *testing.T) {
	var local []string
	rt := reflect.TypeOf(Config{})
	for i := 0; i < rt.NumField(); i++ {
		key := yamlKeyOf(rt.Field(i))
		if h, _ := KeyHome(key); h == HomeLocal {
			local = append(local, key)
		}
		if got, _ := KeyHome(key); (got == HomeLocal) != IsLocalKey(key) {
			t.Errorf("%s: KeyHome and IsLocalKey disagree", key)
		}
	}
	sort.Strings(local)
	want := []string{"commit_email", "commit_name", "endpoints", "layer_generation", "node_removals",
		"orchestrator_daemon", "policy_generation", "project_config_generation", "rigor_pending",
		"setup_pending", "update_check", "user"}
	if !reflect.DeepEqual(local, want) {
		t.Errorf("local keys = %v, want %v", local, want)
	}
	for _, key := range []string{"intake", "locations", "issues", "escalation", "secret_expires", "secret_rotation_days"} {
		if h, ok := KeyHome(key); !ok || h != HomeProject {
			t.Errorf("%s is %q, want shared (D4441, spec table)", key, h)
		}
	}
	if !IsLocalKey("credentials_service.repo_claim_deployed_at") || IsLocalKey("credentials_service.url") {
		t.Error("only credentials_service.repo_claim_deployed_at is a local sub-field")
	}
	if !NeverWritten("bucket_url") || !NeverWritten("registry") || NeverWritten("runs_bucket") {
		t.Error("NeverWritten must be exactly bucket_url and registry (R10)")
	}
}

func TestLocalFileName(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{"XDG_CONFIG_HOME": filepath.Join(dir, "xdg")}
	get := func(k string) string { return env[k] }
	p, err := LocalFile(get, "aurora")
	if err != nil || p != filepath.Join(dir, "xdg", "fugaro", "projects", "aurora.local.yaml") {
		t.Fatalf("LocalFile = %q, %v", p, err)
	}
	for _, name := range []string{"../x", "a/b", "", "Aurora", "-x", "x-", strings.Repeat("a", 41)} {
		if _, err := LocalFile(get, name); err == nil {
			t.Errorf("LocalFile accepted %q", name)
		}
	}
}
