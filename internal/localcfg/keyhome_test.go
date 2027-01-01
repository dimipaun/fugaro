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
	want := []string{"budget_pending", "commit_email", "commit_name", "endpoints", "landing_policy", "layer_generation", "local_runs", "node_removals",
		"orchestrator_daemon", "orchestrator_runs_per_task", "policy_generation", "project_config_generation", "rigor_pending",
		"setup_pending", "update_check", "user"}
	if !reflect.DeepEqual(local, want) {
		t.Errorf("local keys = %v, want %v", local, want)
	}
	for _, key := range []string{"intake", "locations", "issues", "escalation", "secret_expires", "secret_rotation_days"} {
		if h, ok := KeyHome(key); !ok || h != HomeProject {
			t.Errorf("%s is %q, want shared (D4484, spec table)", key, h)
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

// TestWithPublishedTakesProjectKeysFromTheDocument: an agent's view takes every
// project key from the published document and every local key from the file;
// a key keep names is kept from the file only where the document lacks it.
func TestWithPublishedTakesProjectKeysFromTheDocument(t *testing.T) {
	file := &Config{Name: "aurora", MaxParallel: 9, User: "me@example.com", SecretRotationDays: 30,
		CredentialsService: &CredentialsService{URL: "https://file.example", RepoClaimDeployedAt: "2026-01-01T00:00:00Z"}}
	pub := &Config{Name: "aurora", MaxParallel: 2, CredentialsService: &CredentialsService{URL: "https://pub.example"}}
	v := file.WithPublished(pub, nil)
	if v.MaxParallel != 2 || v.User != "me@example.com" || v.SecretRotationDays != 0 {
		t.Errorf("view = max_parallel %d, user %q, rotation %d; want the document's 2, the file's user, the document's none", v.MaxParallel, v.User, v.SecretRotationDays)
	}
	if v.CredentialsService.URL != "https://pub.example" || v.CredentialsService.RepoClaimDeployedAt != "2026-01-01T00:00:00Z" {
		t.Errorf("credentials_service = %+v, want the document's url and the file's claim record", v.CredentialsService)
	}
	if pub.CredentialsService.RepoClaimDeployedAt != "" {
		t.Error("the view wrote into the document")
	}
	kept := file.WithPublished(pub, func(k string) bool { return k == "secret_rotation_days" })
	if kept.SecretRotationDays != 30 {
		t.Errorf("rotation = %d, want the file's 30 kept where the document lacks it", kept.SecretRotationDays)
	}
	pub.SecretRotationDays = 7
	if got := file.WithPublished(pub, func(k string) bool { return k == "secret_rotation_days" }).SecretRotationDays; got != 7 {
		t.Errorf("rotation = %d, want the document's 7 once it holds one", got)
	}
}
