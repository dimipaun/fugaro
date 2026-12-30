package config

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestProfileDefaultsToStandard: a workflow that names no job shape runs on
// DefaultJobShape. The mutation is a default of "" (which the policy would
// have to interpret) or of a job shape the policy is not required to define.
func TestProfileDefaultsToStandard(t *testing.T) {
	var w Workflow
	if got := w.JobShapeOrDefault(); got != "standard" {
		t.Errorf("an unset job shape defaulted to %q, want standard", got)
	}
	w.JobShape = "big"
	if got := w.JobShapeOrDefault(); got != "big" {
		t.Errorf("a named job shape became %q", got)
	}
	if DefaultJobShape != "standard" {
		t.Errorf("DefaultJobShape = %q, want standard", DefaultJobShape)
	}
}

// TestJobShapeDoesNotStealTheTemplateKey: job_shape and template are two
// different selections — the project layer's workflow template and the
// project policy's job shape — and one key cannot carry both. A repository
// that uses a layer template (template: server) must not thereby also select a
// job shape called server.
func TestJobShapeDoesNotStealTheTemplateKey(t *testing.T) {
	var w Workflow
	if err := yaml.Unmarshal([]byte("template: server\njob_shape: big\n"), &w); err != nil {
		t.Fatal(err)
	}
	if w.Template != "server" {
		t.Errorf("template = %q, want the layer template server", w.Template)
	}
	if w.JobShape != "big" {
		t.Errorf("job_shape = %q, want big", w.JobShape)
	}
	// And a workflow that names only a layer template keeps the default job
	// shape.
	var onlyLayer Workflow
	if err := yaml.Unmarshal([]byte("template: server\n"), &onlyLayer); err != nil {
		t.Fatal(err)
	}
	if onlyLayer.JobShapeOrDefault() != "standard" {
		t.Errorf("job shape = %q, want the default", onlyLayer.JobShapeOrDefault())
	}
}

// TestValidateRefusesAMisspeltJobShape: the name is held to the rule the
// policy holds its own job shape names to, so a selection that could never name
// a defined job shape fails where it was written.
func TestValidateRefusesAMisspeltJobShape(t *testing.T) {
	c := &Config{Workflows: map[string]Workflow{"web": {JobShape: "Not A Profile"}}}
	var found bool
	for _, p := range Validate(c) {
		if strings.HasSuffix(p.Path, "job_shape") {
			found = true
		}
	}
	if !found {
		t.Fatal("Validate accepted job_shape: \"Not A Profile\"")
	}
	// And a name the rule accepts produces no job_shape problem. (A bare
	// Config has plenty of other problems; only this key's is under test.)
	valid := &Config{Workflows: map[string]Workflow{"web": {JobShape: "standard-bitbucket"}}}
	for _, p := range Validate(valid) {
		if strings.HasSuffix(p.Path, "job_shape") {
			t.Fatalf("Validate refused the valid job shape standard-bitbucket: %s", p)
		}
	}
}

// TestJobShapeClaudeAccounts: job_shapes.<p>.claude_accounts names a
// Claude account, so every entry is held to the rule a claude_accounts KEY is
// held to (ClaudeAccountNameRE, MaxClaudeAccountNameLen) plus the one name
// that is valid as a reference and reserved as a definition: "default", the
// unsuffixed claude-oauth-token. The mutation is dropping the length check
// (the regex alone admits 61 characters: each {0,30} repetition may consume a
// dash plus the alphanumeric it precedes) or accepting any non-empty string:
// a job shape then names an account whose derived secret ID is over Secret
// NameRE's 63 characters, and the mount the deployer builds for it is one
// Secret Manager refuses.
func TestJobShapeClaudeAccounts(t *testing.T) {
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

// TestLocalProfileIsCPUAndMemory: a job shape is cpu and memory (job-model P5,
// P4). The mutation is a retired
// key put back on the struct: a reader could then decide something from it.
func TestLocalProfileIsCPUAndMemory(t *testing.T) {
	var got []string
	for f := range reflect.TypeOf(JobShape{}).Fields() {
		got = append(got, f.Tag.Get("yaml"))
	}
	if want := []string{"cpu", "memory"}; !slices.Equal(got, want) {
		t.Fatalf("JobShape carries %v, want %v", got, want)
	}
	var pr JobShape
	src := "provider: github\ncpu: 2\nmemory: 4Gi\ntimeout_class: 6h\nsecrets: [a]\nallow_repos: [github/acme/app]\nclaude_accounts: [team]\n"
	if err := yaml.Unmarshal([]byte(src), &pr); err != nil {
		t.Fatalf("a profile with the retired keys does not load: %v", err)
	}
	if pr != (JobShape{CPU: 2, Memory: "4Gi"}) {
		t.Errorf("profile = %+v", pr)
	}
	if err := yaml.Unmarshal([]byte("cpu: 2\nmemroy: 4Gi\n"), &pr); err == nil {
		t.Error("a misspelt key loaded: only the retired keys are ignored")
	}
}

// TestLocalConfigWithProviderLoads: a job shape a release behind wrote with a
// provider loads with the key ignored (job-model P4), so `fugaro update` can
// read the file it then rewrites.
func TestLocalConfigWithProviderLoads(t *testing.T) {
	for _, src := range []string{"provider: github\ncpu: 2\nmemory: 4Gi\n", "provider: bitbucket\n"} {
		var pr JobShape
		if err := yaml.Unmarshal([]byte(src), &pr); err != nil {
			t.Errorf("%q does not load: %v", src, err)
		}
	}
	if !slices.Contains(RetiredJobShapeKeys, "provider") {
		t.Errorf("RetiredJobShapeKeys = %v, want provider among them", RetiredJobShapeKeys)
	}
}
