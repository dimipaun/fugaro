package cli

//fugaro:labels project

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// projectProfilesYAML is an operator's profiles block: the default profile
// every workflow that names none runs on, plus a wider one. It is appended after the fixture's repos: block, so it is a top-level
// key.
const projectProfilesYAML = "profiles:\n" +
	"  standard: { provider: github, cpu: 2, memory: 4Gi }\n" +
	"  wide: { provider: github, cpu: 4, memory: 8Gi }\n"

// TestPublishWritesTheProfilesAndShowPrintsThemWithTheirJobs: step 5. The
// published node carries what the operator's config declares, `project show`
// prints each profile with the job it maps to.
func TestPublishWritesTheProfilesAndShowPrintsThemWithTheirJobs(t *testing.T) {
	f := newProjectFixture(t, projectProfilesYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	p := publishedPolicy(t, f)
	if len(p.Profiles) != 2 {
		t.Fatalf("profiles = %v, want the operator's two", p.ProfileNames())
	}
	// An empty profile list falls back to the project's, never to everything.
	adm, err := p.ProfileAllowRepos("standard")
	if err != nil {
		t.Fatal(err)
	}
	if !projectpolicy.AdmitRepo(adm, "github/acme/app") || projectpolicy.AdmitRepo(adm, "github/acme/elsewhere") {
		t.Errorf("standard's own list is %v, want the project's own list", adm)
	}
	// A profile's own list is not read (D4190): admission is the project's.
	adm, err = p.ProfileAllowRepos("wide")
	if err != nil {
		t.Fatal(err)
	}
	if projectpolicy.AdmitRepo(adm, "github/acme/elsewhere") {
		t.Errorf("wide's admission = %v, want the project's own list", adm)
	}

	out, _, err := execute(t, "project", "policy", "show")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"profile standard: cpu 2, memory 4Gi",
		"profile standard jobs: one job per (profile, catalog entry): (standard, <entry>)",
		"profile wide: cpu 4, memory 8Gi",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("policy show does not print %q:\n%s", want, out)
		}
	}
	// `project show` prints the same profiles.
	out, _, err = execute(t, "project", "show")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "profile standard:") || !strings.Contains(out, "(standard, <entry>)") {
		t.Errorf("project show does not print the profiles and their jobs:\n%s", out)
	}
}

// TestPublishWithoutProfilesDropsThemAndSaysSo: a publish is built from this
// machine's config, so a config that sets no profiles: publishes no block —
// the same rule providers, prices and the budget follow — and every workflow
// that selected one is then refused at run start. The operator must read that
// before it is written, not discover it one run at a time.
func TestPublishWithoutProfilesDropsThemAndSaysSo(t *testing.T) {
	f := newProjectFixture(t, projectProfilesYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	if len(publishedPolicy(t, f).Profiles) == 0 {
		t.Fatal("the first publish wrote no profiles")
	}
	// The same config, with the profiles: block taken back out.
	raw, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	without := strings.Replace(string(raw), projectProfilesYAML, "", 1)
	if without == string(raw) {
		t.Fatal("the fixture config does not carry the profiles block this test removes")
	}
	if err := os.WriteFile(f.path, []byte(without), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatal(err)
	}
	if got := publishedPolicy(t, f).Profiles; len(got) != 0 {
		t.Errorf("profiles = %v, want none: the config sets none", got)
	}
	if !strings.Contains(out, "- profile standard") {
		t.Errorf("the publish does not say the profile is dropped:\n%s", out)
	}
}

// projectBitbucketMountYAML is a config whose default profile is a Bitbucket
// one mounting the project's workspace token: the shape the owner's ruling of
// 2026-11-14 refuses at the publish, and the one this test's own profile is
// bounded by the token block for (allow_repos inside it, exactly as
// projectpolicy requires of a profile that mounts it).
const projectBitbucketMountYAML = "project_secrets:\n" +
	"  bitbucket-token: { allow_data_to: [acme/other] }\n" +
	"profiles:\n" +
	"  standard: { provider: bitbucket, cpu: 2, memory: 4Gi, timeout_class: 6h, secrets: [bitbucket-token], allow_repos: [\"bitbucket/acme/other\"] }\n"

// TestPublishWritesAProfileWithoutTheMount is the other half of the same rule:
// a Bitbucket profile that mounts nothing is what a shared job is deployed for,
// and the ruling takes nothing from it. The project's token block is still
// published — a proxied run's job holds no credential at all and the block is
// the caller's whole admission — so the rule is about the profile's secrets and
// nothing else.
func TestPublishWritesAProfileWithoutTheMount(t *testing.T) {
	f := newProjectFixture(t, `project_secrets:
  bitbucket-token: { allow_data_to: [acme/other] }
profiles:
  standard: { provider: bitbucket, cpu: 2, memory: 4Gi, timeout_class: 6h }
`)
	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("publishing a Bitbucket profile that mounts nothing failed:\n%s\n%v", out, err)
	}
	p := publishedPolicy(t, f)
	if _, ok := p.Profiles[projectpolicy.DefaultProfileName]; !ok {
		t.Fatalf("profiles = %v, want the operator's default", p.ProfileNames())
	}
	if p.BitbucketToken == nil {
		t.Error("the published node carries no bitbucket_token block: the profile mounts nothing, and the block is a proxied job's whole admission")
	}
}

// TestPublishRefusesAnUndefinedProfile: step 1's publish half. A config that
// publishes profiles must define the one every workflow that names none runs
// on, because a repository selecting it would have every run refused at run
// start, one run at a time.
func TestPublishRefusesAnUndefinedProfile(t *testing.T) {
	f := newProjectFixture(t, "profiles:\n  big: { provider: github, cpu: 2, memory: 4Gi, timeout_class: 6h }\n")
	out, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatalf("publishing a profiles block without %s succeeded:\n%s", projectpolicy.DefaultProfileName, out)
	}
	if !strings.Contains(err.Error(), projectpolicy.DefaultProfileName) {
		t.Errorf("the refusal does not name %s: %v", projectpolicy.DefaultProfileName, err)
	}
	if f.db.Value(projectpolicy.PathShared()) != nil {
		t.Error("a refused publish wrote the node")
	}
}

// TestPublishRefusesAnInvalidResourceForm: step 4, at the publisher. Cloud Run
// cannot deploy a job the API would refuse, so the profile that names it is
// refused where the operator reads the line, not at the deploy.
func TestPublishRefusesAnInvalidResourceForm(t *testing.T) {
	newProjectFixture(t, "profiles:\n  standard: { provider: github, cpu: 3, memory: 4Gi, timeout_class: 6h }\n")
	out, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatalf("publishing a profile with 3 CPUs succeeded:\n%s", out)
	}
	if !strings.Contains(err.Error(), "cpu") {
		t.Errorf("the refusal does not name cpu: %v", err)
	}
}

// TestEveryWrittenNodeDecodesUnderTheMergeBaseReader: the node this release
// writes carries no provider on any profile (job-model P4). A 0.42.x reader
// refuses admission on it, the window the owner accepted (F31); what it must
// still do is decode the node, which an absent member lets it.
func TestEveryWrittenNodeDecodesUnderTheMergeBaseReader(t *testing.T) {
	lc := &localcfg.Config{
		Name:   "acme",
		Budget: &localcfg.Budget{Mode: "observe"},
		Profiles: map[string]config.JobProfile{
			projectpolicy.DefaultProfileName: {CPU: 2, Memory: "4Gi"},
			"standard-bitbucket":             {CPU: 2, Memory: "4Gi"},
		},
	}
	pol, _, _, err := buildProjectPolicy(lc, []string{"github/acme/app"}, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(pol)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Profiles map[string]map[string]json.RawMessage `json:"profiles"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Profiles) != 2 {
		t.Fatalf("written profiles: %s", raw)
	}
	for name, pr := range doc.Profiles {
		if _, ok := pr["provider"]; ok {
			t.Errorf("profile %s is written with a provider: %s", name, raw)
		}
	}
}
