package config

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestProfileDefaultsToStandard: a workflow that names no job profile runs on
// DefaultJobProfile. The mutation is a default of "" (which the policy would
// have to interpret) or of a profile the policy is not required to define.
func TestProfileDefaultsToStandard(t *testing.T) {
	var w Workflow
	if got := w.JobProfileOrDefault(); got != "standard" {
		t.Errorf("an unset job profile defaulted to %q, want standard", got)
	}
	w.JobProfile = "big"
	if got := w.JobProfileOrDefault(); got != "big" {
		t.Errorf("a named job profile became %q", got)
	}
	if DefaultJobProfile != "standard" {
		t.Errorf("DefaultJobProfile = %q, want standard", DefaultJobProfile)
	}
}

// TestJobProfileDoesNotStealTheTemplateKey: job_profile and template are two
// different selections — the project layer's workflow template and the
// project policy's job profile — and one key cannot carry both. A repository
// that uses a layer template (template: server) must not thereby also select a
// job profile called server.
func TestJobProfileDoesNotStealTheTemplateKey(t *testing.T) {
	var w Workflow
	if err := yaml.Unmarshal([]byte("template: server\njob_profile: big\n"), &w); err != nil {
		t.Fatal(err)
	}
	if w.Template != "server" {
		t.Errorf("template = %q, want the layer template server", w.Template)
	}
	if w.JobProfile != "big" {
		t.Errorf("job_profile = %q, want big", w.JobProfile)
	}
	// And a workflow that names only a layer template keeps the default job
	// profile.
	var onlyLayer Workflow
	if err := yaml.Unmarshal([]byte("template: server\n"), &onlyLayer); err != nil {
		t.Fatal(err)
	}
	if onlyLayer.JobProfileOrDefault() != "standard" {
		t.Errorf("job profile = %q, want the default", onlyLayer.JobProfileOrDefault())
	}
}

// TestValidateRefusesAMisspeltJobProfile: the name is held to the rule the
// policy holds its own profile names to, so a selection that could never name
// a defined profile fails where it was written.
func TestValidateRefusesAMisspeltJobProfile(t *testing.T) {
	c := &Config{Workflows: map[string]Workflow{"web": {JobProfile: "Not A Profile"}}}
	var found bool
	for _, p := range Validate(c) {
		if strings.HasSuffix(p.Path, "job_profile") {
			found = true
		}
	}
	if !found {
		t.Fatal("Validate accepted job_profile: \"Not A Profile\"")
	}
	// And a name the rule accepts produces no job_profile problem. (A bare
	// Config has plenty of other problems; only this key's is under test.)
	valid := &Config{Workflows: map[string]Workflow{"web": {JobProfile: "standard-bitbucket"}}}
	for _, p := range Validate(valid) {
		if strings.HasSuffix(p.Path, "job_profile") {
			t.Fatalf("Validate refused the valid job profile standard-bitbucket: %s", p)
		}
	}
}

// TestJobProfileClaudeAccountsShape: profiles.<p>.claude_accounts names a
// Claude account, so every entry is held to the rule a claude_accounts KEY is
// held to (ClaudeAccountNameRE, MaxClaudeAccountNameLen) plus the one name
// that is valid as a reference and reserved as a definition: "default", the
// unsuffixed claude-oauth-token. The mutation is dropping the length check
// (the regex alone admits 61 characters: each {0,30} repetition may consume a
// dash plus the alphanumeric it precedes) or accepting any non-empty string:
// a profile then names an account whose derived secret ID is over Secret
// NameRE's 63 characters, and the mount the deployer builds for it is one
// Secret Manager refuses.
func TestJobProfileClaudeAccountsShape(t *testing.T) {
	for _, tc := range []struct {
		name string
		ok   bool
	}{
		{"default", true},
		{"acme-team", true},
		{"a", true},
		{strings.Repeat("a", MaxClaudeAccountNameLen), true},
		// 32 characters: the regex's own bound, which MaxClaudeAccountNameLen
		// tightens to 31.
		{strings.Repeat("a", MaxClaudeAccountNameLen+1), false},
		// 61 characters, and the regex alone matches it: 30 repetitions of
		// "-a" behind the leading "a".
		{"a" + strings.Repeat("-a", 30), false},
		{"", false},
		{"Default", false},   // the reservation is exact
		{"ACME", false},      // upper case is not an account name
		{"acme_team", false}, // nor is a name with an underscore
		{"acme-team-", false},
		{"-acme", false},
		{"1acme", false},
		{"acme team", false},
	} {
		msg := ValidClaudeAccountRef(tc.name)
		if tc.ok && msg != "" {
			t.Errorf("ValidClaudeAccountRef(%q) = %q, want it valid", tc.name, msg)
		}
		if !tc.ok && msg == "" {
			t.Errorf("ValidClaudeAccountRef(%q) is valid, want a refusal", tc.name)
		}
		if tc.name != "" && msg != "" && strings.Contains(msg, tc.name) {
			t.Errorf("the refusal for %q echoes the name: %q", tc.name, msg)
		}
	}
}

// TestLocalProfileIsCPUAndMemory: a profile is cpu and memory (job-model P5,
// P4). The mutation is a retired
// key put back on the struct: a reader could then decide something from it.
func TestLocalProfileIsCPUAndMemory(t *testing.T) {
	var got []string
	for f := range reflect.TypeOf(JobProfile{}).Fields() {
		got = append(got, f.Tag.Get("yaml"))
	}
	if want := []string{"cpu", "memory"}; !slices.Equal(got, want) {
		t.Fatalf("JobProfile carries %v, want %v", got, want)
	}
	var pr JobProfile
	src := "provider: github\ncpu: 2\nmemory: 4Gi\ntimeout_class: 6h\nsecrets: [a]\nallow_repos: [github/acme/app]\nclaude_accounts: [team]\n"
	if err := yaml.Unmarshal([]byte(src), &pr); err != nil {
		t.Fatalf("a profile with the retired keys does not load: %v", err)
	}
	if pr != (JobProfile{CPU: 2, Memory: "4Gi"}) {
		t.Errorf("profile = %+v", pr)
	}
	if err := yaml.Unmarshal([]byte("cpu: 2\nmemroy: 4Gi\n"), &pr); err == nil {
		t.Error("a misspelt key loaded: only the retired keys are ignored")
	}
}

// TestLocalConfigWithProviderLoads: a profile a release behind wrote with a
// provider loads with the key ignored (job-model P4), so `fugaro update` can
// read the file it then rewrites.
func TestLocalConfigWithProviderLoads(t *testing.T) {
	for _, src := range []string{"provider: github\ncpu: 2\nmemory: 4Gi\n", "provider: bitbucket\n"} {
		var pr JobProfile
		if err := yaml.Unmarshal([]byte(src), &pr); err != nil {
			t.Errorf("%q does not load: %v", src, err)
		}
	}
	if !slices.Contains(RetiredJobProfileKeys, "provider") {
		t.Errorf("RetiredJobProfileKeys = %v, want provider among them", RetiredJobProfileKeys)
	}
}
