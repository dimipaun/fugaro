package infra

import (
	"context"
	"encoding/json"
	"io/fs"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	terraform "github.com/dimipaun/fugaro/deploy/terraform"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func TestRepoWorkdirPath(t *testing.T) {
	spec := sandboxSpec(t)
	got, err := RepoWorkdir(env(map[string]string{"XDG_STATE_HOME": "/s", "HOME": "/h"}), "proj-1234", spec.Slug)
	if err != nil || got != "/s/fugaro/terraform/proj-1234/repos/"+spec.Slug {
		t.Fatalf("workdir = %q, %v", got, err)
	}
	for _, bad := range []string{"", ".", "..", "a/b", "../x", "Upper-0123456789abcdef"} {
		if _, err := RepoWorkdir(env(map[string]string{"HOME": "/h"}), "proj-1234", bad); err == nil {
			t.Errorf("slug %q made a path", bad)
		}
	}
	if _, err := RepoWorkdir(env(map[string]string{"HOME": "/h"}), "../p", spec.Slug); err == nil {
		t.Error("a project that is not an ID made a path")
	}
	if got := RepoStatePrefix(spec.Slug); got != StatePrefixRepos+spec.Slug {
		t.Errorf("state prefix = %q", got)
	}
}

// repoRootVariables are the repository root's variables, and whether each
// is required.
func repoRootVariables(t *testing.T) map[string]bool {
	t.Helper()
	b, err := fs.ReadFile(terraform.FS, "gcp/roots/repo/variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]bool{}
	for _, m := range variableRE.FindAllStringSubmatch(string(b), -1) {
		vars[m[1]] = !defaultRE.MatchString(m[2])
	}
	if len(vars) == 0 {
		t.Fatal("no variable found in the repository root")
	}
	return vars
}

// The repository root's tfvars are exactly its variables, allow_job_delete
// included, which only --allow-job-delete sets to true.
func TestRepoRootVarsMatchModule(t *testing.T) {
	vars := repoRootVariables(t)
	for _, in := range []Inputs{sandboxInputs(t, m5Additions), webappInputs(t)} {
		spec, err := Repo(in)
		if err != nil {
			t.Fatal(err)
		}
		for _, allow := range []bool{false, true} {
			data, err := RepoRootVars(spec, RepoRootOptions{AllowJobDelete: allow})
			if err != nil {
				t.Fatal(err)
			}
			keys := jsonKeys(t, data)
			for _, k := range keys {
				if _, ok := vars[k]; !ok {
					t.Errorf("%s: the tfvars key %s is not a variable of the repository root", in.Repo, k)
				}
			}
			for v, required := range vars {
				if required && !slices.Contains(keys, v) {
					t.Errorf("%s: the repository root's required variable %s has no tfvars key", in.Repo, v)
				}
			}
			var doc map[string]any
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			if doc["allow_job_delete"] != allow {
				t.Errorf("%s: allow_job_delete = %v, want %v", in.Repo, doc["allow_job_delete"], allow)
			}
			// Everything else is RepoVars, unchanged.
			plain, err := RepoVars(spec)
			if err != nil {
				t.Fatal(err)
			}
			var want map[string]any
			if err := json.Unmarshal(plain, &want); err != nil {
				t.Fatal(err)
			}
			delete(doc, "allow_job_delete")
			if !equalJSON(t, doc, want) {
				t.Errorf("%s: the tfvars differ from RepoVars beyond allow_job_delete", in.Repo)
			}
		}
	}
}

func TestInstallationStateExists(t *testing.T) {
	ctx := context.Background()
	f := newCloud(t)
	f.gcs.AddBucket(testStateBucket, testProjectNumber, tfstate)
	b := f.gcs.Bucket(t, testStateBucket)
	// A repository's state is not the installation's.
	if err := b.WriteAll(ctx, "fugaro/repos/x-0123456789abcdef/default.tfstate", []byte("{}"), nil); err != nil {
		t.Fatal(err)
	}
	if ok, err := InstallationStateExists(ctx, f.c, testStateBucket); err != nil || ok {
		t.Fatalf("without the installation's state: %v, %v", ok, err)
	}
	// Nor is an object that only starts like it.
	if err := b.WriteAll(ctx, "fugaro/installation-old/default.tfstate", []byte("{}"), nil); err != nil {
		t.Fatal(err)
	}
	if ok, err := InstallationStateExists(ctx, f.c, testStateBucket); err != nil || ok {
		t.Fatalf("with a lookalike prefix: %v, %v", ok, err)
	}
	if err := b.WriteAll(ctx, "fugaro/installation/default.tfstate", []byte("{}"), nil); err != nil {
		t.Fatal(err)
	}
	if ok, err := InstallationStateExists(ctx, f.c, testStateBucket); err != nil || !ok {
		t.Fatalf("with the installation's state: %v, %v", ok, err)
	}
}

func TestForgetRepoStateDeletesOnlyThatRepository(t *testing.T) {
	ctx := context.Background()
	f := newCloud(t)
	f.gcs.AddBucket(testStateBucket, testProjectNumber, tfstate)
	b := f.gcs.Bucket(t, testStateBucket)
	spec := sandboxSpec(t)
	other := "other-0123456789abcdef"
	keys := []string{
		"fugaro/installation/default.tfstate",
		RepoStatePrefix(spec.Slug) + "/default.tfstate",
		RepoStatePrefix(other) + "/default.tfstate",
		// A slug that starts with this one's is another repository.
		RepoStatePrefix(spec.Slug) + "x/default.tfstate",
		// A lock is someone's running operation, not state.
		RepoStatePrefix(spec.Slug) + "/default.tflock",
	}
	for _, k := range keys {
		if err := b.WriteAll(ctx, k, []byte("{}"), nil); err != nil {
			t.Fatal(err)
		}
	}
	deleted, err := ForgetRepoState(ctx, f.c, testStateBucket, spec.Slug)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{keys[1]}; !slices.Equal(deleted, want) {
		t.Fatalf("deleted %q, want %q", deleted, want)
	}
	got, err := RepoStates(ctx, f.c, testStateBucket)
	if err != nil {
		t.Fatal(err)
	}
	// The lock left behind is not state, so it doesn't count.
	if want := slices.Sorted(slices.Values([]string{keys[2], keys[3]})); !slices.Equal(got, want) {
		t.Fatalf("left %q, want %q", got, want)
	}
}

// seedVersions makes every secret of spec exist with our marks, and gives
// the ones in with a version.
func (f *cloud) seedVersions(spec RepoSpec, with ...string) {
	for logical, id := range spec.Secrets {
		var value []byte
		if slices.Contains(with, logical) {
			value = []byte("value-" + logical)
		}
		f.sm.Seed(id, map[string]string{"fugaro": "managed", "fugaro_repo": spec.Label, "fugaro_secret": logical}, value)
	}
}

func TestSecretVersions(t *testing.T) {
	ctx := context.Background()
	f := newCloud(t)
	spec := sandboxSpec(t)
	f.seedVersions(spec, "bitbucket-token")
	got, err := SecretVersions(ctx, f.c, spec)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"bitbucket-token": true, "sandbox-probe": false}
	if len(got) != len(want) {
		t.Fatalf("versions = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("versions[%s] = %v, want %v", k, got[k], v)
		}
	}
}

// D2 (plan Task 2.1): a name whose only copy is the project-wide one
// Readiness resolved has a version the job mounts, so nothing is missing.
// SecretVersions is what NeedsBuild gates the first image build on, so
// without this a credential stored with `fugaro secrets set <name>
// --project-wide` leaves the workflow unbuildable and its job undeployed,
// and the "still missing" list prints the repository-copy command for a
// secret that already exists.
//
// The name is bitbucket-token, which the sweep does not take in on its own:
// the project copy is here because the owner's local config allow-lists this
// repository for it (config.PerRepositorySecret, owner ruling of 2026-10-15).
//
// spec is the spec Readiness returned, so ProjectSecrets is its decision,
// read back rather than resolved live again (B1: the grants the apply made
// were fixed for exactly that choice).
//
// Mutation (run, restore): make SecretVersions ignore spec.ProjectSecrets
// and report hasEnabledVersion's answer alone; the project-resolved name
// comes back false and this test fails.
func TestSecretVersionsCountsAProjectResolvedName(t *testing.T) {
	ctx := context.Background()
	f := newCloud(t)
	spec, err := Repo(sandboxInputs(t, m5Additions+"project_secrets:\n  bitbucket-token: { allow_data_to: [acme/sandbox] }\n"))
	if err != nil {
		t.Fatal(err)
	}
	f.seedVersions(spec) // the repository's own copies exist, none has a version
	id := spec.ProjectSecretCandidates["bitbucket-token"]
	if id == "" {
		t.Fatal("fixture: bitbucket-token is not a project-wide candidate of this repository")
	}
	f.sm.Seed(id, map[string]string{"fugaro": "managed", "fugaro_project": "aurora", "fugaro_secret": "bitbucket-token"}, []byte("project-value"))
	ready := spec
	ready.ProjectSecrets = map[string]string{"bitbucket-token": id}
	got, err := SecretVersions(ctx, f.c, ready)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"bitbucket-token": true, "sandbox-probe": false}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("versions[%s] = %v, want %v", k, got[k], v)
		}
	}
	if len(got) != len(want) {
		t.Errorf("versions = %v, want %v", got, want)
	}
}

// A workflow is built when it has no build record and every secret it
// mounts has a version; one with a record, or a secret still missing, isn't.
func TestNeedsBuild(t *testing.T) {
	ctx := context.Background()
	f := newCloud(t)
	spec := sandboxSpec(t)
	f.gcs.AddBucket(spec.Installation.RunsBucket, testProjectNumber, managed)
	all := map[string]bool{"bitbucket-token": true, "sandbox-probe": true}

	got, err := NeedsBuild(ctx, f.c, spec, all)
	if err != nil || !slices.Equal(got, []string{"web"}) {
		t.Fatalf("no record, every secret: %q, %v", got, err)
	}
	partial := map[string]bool{"bitbucket-token": true, "sandbox-probe": false}
	if got, err := NeedsBuild(ctx, f.c, spec, partial); err != nil || len(got) != 0 {
		t.Fatalf("a secret without a version: %q, %v", got, err)
	}
	if err := f.gcs.Bucket(t, spec.Installation.RunsBucket).WriteAll(ctx, imagecheck.RecordKey(spec.Slug, "web"), []byte("{}"), nil); err != nil {
		t.Fatal(err)
	}
	if got, err := NeedsBuild(ctx, f.c, spec, all); err != nil || len(got) != 0 {
		t.Fatalf("with a record: %q, %v", got, err)
	}
}

// A workflow is built even when the only secret without a version is the
// optional Anthropic key (review fix): NeedsBuild is given the pre-readiness
// spec, whose job still mounts that key, but Readiness drops the mount when no
// version exists anywhere, so the job deploys without it and the image can be
// built. Gating on it here left a keyless provider-only repository with no
// build at all -- and so no job to ever deploy.
//
// Mutation (run, restore): drop `&& !OptionalSecret(l)` from the skip guard in
// NeedsBuild and this test fails with no workflow to build.
func TestNeedsBuildIgnoresTheOptionalAnthropicKey(t *testing.T) {
	ctx := context.Background()
	f := newCloud(t)
	in := sandboxInputs(t, m5Additions)
	in.Cfg.Agent.Auth = "api-key"
	spec, err := Repo(in)
	if err != nil {
		t.Fatal(err)
	}
	if web := spec.Workflows["web"]; web.SecretEnv["ANTHROPIC_API_KEY"] != config.AnthropicSecret {
		t.Fatalf("the fixture does not mount the Anthropic key: %v", web.SecretEnv)
	}
	f.gcs.AddBucket(spec.Installation.RunsBucket, testProjectNumber, managed)
	versions := map[string]bool{}
	for logical := range spec.Secrets {
		versions[logical] = logical != config.AnthropicSecret
	}
	got, err := NeedsBuild(ctx, f.c, spec, versions)
	if err != nil || !slices.Equal(got, []string{"web"}) {
		t.Fatalf("got %q, %v, want [web]: an optional secret must not hold the build back", got, err)
	}
	// A secret the job cannot do without still holds it back.
	for logical := range versions {
		if logical != config.AnthropicSecret {
			versions[logical] = false
			break
		}
	}
	if got, err := NeedsBuild(ctx, f.c, spec, versions); err != nil || len(got) != 0 {
		t.Fatalf("a required secret without a version: %q, %v, want no build", got, err)
	}
}

// D2 (plan Task 2.1 step 3b, the message half of finding 13): the command
// a name with a project-wide meaning is missing is the project-scope one,
// the same `fugaro secrets set <name>` its own prompt prints, because
// that is what storing it by default now means. A name with no
// project-wide meaning — a repository's own application secret, the bare
// npm-token, refused project scope by name, and bitbucket-token,
// whose credential is issued for one repository — keeps the
// repository-copy command, which is the only scope it has.
//
// The second half allow-lists this repository for bitbucket-token in the
// local config, which is the owner's explicit opt-in and the only way that
// name gets a project copy (config.PerRepositorySecret, owner ruling of
// 2026-10-15); the project-scope command comes back with it.
//
// Mutation (run, restore): drop the ProjectSecretCandidates lookup from
// SecretCommands (always `--repo <name>`) and this test fails on the
// allow-listed bitbucket-token line; make it unconditional the other way
// (never `--repo`) and it fails on the npm-token and
// sandbox-probe lines.
func TestSecretCommandsFollowTheScopeOfEachName(t *testing.T) {
	versions := map[string]bool{"bitbucket-token": false, "sandbox-probe": false}
	spec := sandboxSpec(t)
	got := SecretCommands(spec, versions, "fugaro", "update", func(s string) string { return s })
	want := []SecretStep{
		{Name: "bitbucket-token", What: spec.Secrets["bitbucket-token"], Commands: []string{"fugaro secrets set bitbucket-token --repo acme/sandbox < PATH-TO-THE-VALUE-FILE"}},
		{Name: "sandbox-probe", What: spec.Secrets["sandbox-probe"], Commands: []string{"fugaro secrets set sandbox-probe --repo acme/sandbox < PATH-TO-THE-VALUE-FILE"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commands:\n%+v\nwant:\n%+v", got, want)
	}

	listed, err := Repo(sandboxInputs(t, m5Additions+"project_secrets:\n  bitbucket-token: { allow_data_to: [acme/sandbox] }\n"))
	if err != nil {
		t.Fatal(err)
	}
	got = SecretCommands(listed, versions, "fugaro", "update", func(s string) string { return s })
	want[0] = SecretStep{Name: "bitbucket-token", What: listed.Secrets["bitbucket-token"], Commands: []string{"fugaro secrets set bitbucket-token < PATH-TO-THE-VALUE-FILE"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commands with the allow-list entry:\n%+v\nwant:\n%+v", got, want)
	}
}

// A name only the published node admits is the one case `secrets set` cannot
// store on this machine at all: it decides its scope from the local config
// alone, so its bare form writes the repository's own copy -- the copy that
// then wins over the project's forever, the flip the whole precedence exists
// to avoid -- and --project-wide is refused. The line for such a name is the
// run's own door, whose secrets stage reads the node and stores the value in
// the container that decision picks: the same line initsecrets' Left hands
// the person for the same name.
//
// Mutation (run, restore): drop the ProjectSecretNodeOnly branch from
// SecretFix and this test fails on the bare `fugaro secrets set
// bitbucket-token` line -- the line that flips the scope.
func TestSecretFixPointsANodeOnlyNameAtTheRunDoor(t *testing.T) {
	in := sandboxInputs(t, m5Additions)
	in.Policy = &projectpolicy.Policy{
		Version:        projectpolicy.Version,
		AllowRepos:     []string{"bitbucket/acme/sandbox"},
		BitbucketToken: &projectpolicy.BitbucketToken{AllowRepos: []string{"bitbucket/acme/sandbox"}},
	}
	spec, err := Repo(in)
	if err != nil {
		t.Fatal(err)
	}
	if id := spec.ProjectSecretCandidates["bitbucket-token"]; id == "" || !spec.ProjectSecretNodeOnly["bitbucket-token"] {
		t.Fatalf("the fixture is not the state this case is about: candidates %v, node-only %v", spec.ProjectSecretCandidates, spec.ProjectSecretNodeOnly)
	}
	plain := func(s string) string { return s }
	if got, want := SecretFix(spec, "bitbucket-token", "fugaro", "update", plain), "fugaro update"; got != want {
		t.Errorf("SecretFix = %q, want %q: a `secrets set` line stores the repository's own copy, which wins over the project's forever", got, want)
	}
	// The step is the door alone: the value is typed at the door's own prompt,
	// so there is no value file to redirect and no token to mint here.
	stored := map[string]bool{"sandbox-probe": true}
	want := []SecretStep{{Name: "bitbucket-token", What: spec.Secrets["bitbucket-token"], Commands: []string{"fugaro update"}}}
	if got := SecretCommands(spec, stored, "fugaro", "update", plain); !reflect.DeepEqual(got, want) {
		t.Fatalf("steps:\n%+v\nwant:\n%+v", got, want)
	}
}

// The commands are the bootstrap's: the value from stdin or a hidden
// prompt, never argv, and claude setup-token run by the user; every command
// is a line of its own.
func TestSecretCommands(t *testing.T) {
	spec := sandboxSpec(t)
	got := SecretCommands(spec, map[string]bool{"bitbucket-token": true, "sandbox-probe": false}, "fugaro", "update", func(s string) string { return s })
	want := []SecretStep{
		{Name: "sandbox-probe", What: spec.Secrets["sandbox-probe"], Commands: []string{"fugaro secrets set sandbox-probe --repo acme/sandbox < PATH-TO-THE-VALUE-FILE"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commands:\n%+v\nwant:\n%+v", got, want)
	}
	if got := SecretCommands(spec, map[string]bool{"bitbucket-token": true, "sandbox-probe": true}, "fugaro", "update", func(s string) string { return s }); len(got) != 0 {
		t.Fatalf("every secret stored, still: %+v", got)
	}
}

func TestRepoStateObjects(t *testing.T) {
	ctx := context.Background()
	f := newCloud(t)
	f.gcs.AddBucket(testStateBucket, testProjectNumber, tfstate)
	b := f.gcs.Bucket(t, testStateBucket)
	spec := sandboxSpec(t)
	for _, k := range []string{RepoStatePrefix(spec.Slug) + "/default.tfstate", RepoStatePrefix(spec.Slug) + "/default.tflock", RepoStatePrefix(spec.Slug) + "x/default.tfstate"} {
		if err := b.WriteAll(ctx, k, []byte("{}"), nil); err != nil {
			t.Fatal(err)
		}
	}
	got, err := RepoStateObjects(ctx, f.c, testStateBucket, spec.Slug)
	if err != nil || !slices.Equal(got, []string{RepoStatePrefix(spec.Slug) + "/default.tfstate"}) {
		t.Fatalf("state objects = %q, %v", got, err)
	}
	// The lock stays when the state goes.
	if _, err := ForgetRepoState(ctx, f.c, testStateBucket, spec.Slug); err != nil {
		t.Fatal(err)
	}
	if ok, err := b.Exists(ctx, RepoStatePrefix(spec.Slug)+"/default.tflock"); err != nil || !ok {
		t.Fatalf("the lock went too (%v, %v)", ok, err)
	}
}

func TestStateBucketVersioned(t *testing.T) {
	ctx := context.Background()
	f := newCloud(t)
	f.gcs.AddBucket(testStateBucket, testProjectNumber, tfstate)
	if ok, err := StateBucketVersioned(ctx, f.c, testStateBucket); err != nil || ok {
		t.Fatalf("unversioned: %v, %v", ok, err)
	}
	f.gcs.SetVersioning(testStateBucket, true)
	if ok, err := StateBucketVersioned(ctx, f.c, testStateBucket); err != nil || !ok {
		t.Fatalf("versioned: %v, %v", ok, err)
	}
}

// Each gate says what kind of thing is missing, so callers don't read the
// reason's text.
func TestMissingKinds(t *testing.T) {
	ctx := context.Background()
	f := newCloud(t)
	spec := sandboxSpec(t)
	f.gcs.AddBucket(spec.Installation.RunsBucket, testProjectNumber, managed)
	f.seedVersions(spec, "bitbucket-token")
	_, missing, err := Readiness(ctx, f.c, spec, Existing{}, false, "update")
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[MissingKind]int{}
	for _, m := range missing {
		kinds[m.Kind]++
		switch m.Kind {
		case MissingSecret:
			if !strings.HasPrefix(m.Reason, "secret ") {
				t.Errorf("a secret gate with reason %q", m.Reason)
			}
		case MissingImage:
			if !strings.Contains(m.Reason, "fugaro image build") {
				t.Errorf("an image gate with reason %q", m.Reason)
			}
		default:
			t.Errorf("unknown kind %q: %+v", m.Kind, m)
		}
	}
	if kinds[MissingSecret] != 1 || kinds[MissingImage] != 1 {
		t.Fatalf("kinds = %v", kinds)
	}
}

// --registry-cleanup off deletes nothing anywhere: the base registry's
// cleanup is disabled and stays a dry run, and the dry run the
// installation outputs, which every repository registry copies, stays on.
func TestRegistryCleanupOffDeletesNothing(t *testing.T) {
	lc := parseLC(t, m4LocalConfig+m5Additions)
	for mode, want := range map[string]RegistryCleanup{
		"":        {Enabled: true, DryRun: true},
		"dry-run": {Enabled: true, DryRun: true},
		"on":      {Enabled: true, DryRun: false},
		"off":     {Enabled: false, DryRun: true},
	} {
		s, err := Installation(lc, InstallOptions{RegistryCleanup: mode})
		if err != nil {
			t.Fatal(err)
		}
		if s.RegistryCleanup != want {
			t.Errorf("%q: registry_cleanup = %+v, want %+v", mode, s.RegistryCleanup, want)
		}
		// The installation root outputs registry_cleanup.dry_run as
		// registry_cleanup_dry_run; the repository's registry copies it.
		in := sandboxInputs(t, m5Additions)
		dry := s.RegistryCleanup.DryRun
		in.Installation.RegistryCleanupDryRun = &dry
		rs, err := Repo(in)
		if err != nil {
			t.Fatal(err)
		}
		if deletes := !rs.Registry.CleanupDryRun; deletes != (mode == "on") {
			t.Errorf("%q: the repository registry's cleanup deletes = %v", mode, deletes)
		}
	}
}

// Operators get everything launchers get: the tfvars' launchers are the
// launchers and the operators, each once, in both roots. The specs keep
// the lists as given, so the local config does too.
func TestOperatorsAreLaunchers(t *testing.T) {
	lc := parseLC(t, m4LocalConfig+m5Additions)
	s, err := Installation(lc, InstallOptions{Launchers: []string{"user:l@example.com", "user:both@example.com"}, Operators: []string{"user:both@example.com", "user:o@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.Launchers, []string{"user:l@example.com", "user:both@example.com"}) {
		t.Errorf("the spec's launchers changed: %q", s.Launchers)
	}
	want := []string{"user:both@example.com", "user:l@example.com", "user:o@example.com"}
	var doc struct {
		Launchers, Operators []string
	}
	data, err := InstallationVars(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(doc.Launchers, want) || !slices.Equal(doc.Operators, []string{"user:both@example.com", "user:o@example.com"}) {
		t.Errorf("installation tfvars launchers %q operators %q", doc.Launchers, doc.Operators)
	}

	in := webappInputs(t)
	in.Installation.Launchers = []string{"user:l@example.com", "user:both@example.com"}
	in.Installation.Operators = []string{"user:both@example.com", "user:o@example.com"}
	rs, err := Repo(in)
	if err != nil {
		t.Fatal(err)
	}
	data, err = RepoRootVars(rs, RepoRootOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var rdoc struct {
		Installation struct{ Launchers, Operators []string }
	}
	if err := json.Unmarshal(data, &rdoc); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rdoc.Installation.Launchers, want) || !slices.Equal(rdoc.Installation.Operators, []string{"user:both@example.com", "user:o@example.com"}) {
		t.Errorf("repository tfvars launchers %q operators %q", rdoc.Installation.Launchers, rdoc.Installation.Operators)
	}
}

// A workflow a catalog entry gives its image to has no per-repository image:
// a prebuilt entry's reference is the operator's own and a built one belongs
// to the catalog's build in the installation's shared registry, so there is
// no first build to offer for either and none is billed. Every workflow of
// this repository runs the entry, so it is also the repository with no first
// build at all — the confirmation `setup --repo` and `update --repo` would
// otherwise ask for names a build no job runs.
//
// Mutation (run, restore): drop `|| ws.CatalogEntry != ""` from NeedsBuild's
// skip guard and both workflows come back as needing a build.
func TestNeedsBuildSkipsACatalogEntry(t *testing.T) {
	ctx := context.Background()
	for name, block := range map[string]string{"a built entry": catalogBlock, "a prebuilt entry": prebuiltCatalogBlock} {
		t.Run(name, func(t *testing.T) {
			f := newCloud(t)
			spec, err := Repo(budgetInputs(t, block))
			if err != nil {
				t.Fatal(err)
			}
			// The fixture must be the one this test is about: every
			// workflow routed through the entry and none of its own image.
			for wf, ws := range spec.Workflows {
				if ws.CatalogEntry == "" {
					t.Fatalf("workflow %s runs no catalog entry: the fixture pins nothing of its own", wf)
				}
			}
			f.gcs.AddBucket(spec.Installation.RunsBucket, testProjectNumber, managed)
			got, err := NeedsBuild(ctx, f.c, spec, allVersions(spec))
			if err != nil || len(got) != 0 {
				t.Fatalf("got %q, %v, want no per-repository build for a catalog entry's job", got, err)
			}
		})
	}
}

// The mixed repository: one workflow the catalog gives its image to, one that
// builds its own. api's dockerfile: is the shape that keeps it off the
// catalog, and the project's catalog marks no default — the one state a
// workflow that names no entry and needs no tag keeps its own image in (O4 b):
// with a default marked, every workflow whose job it is not already routed
// elsewhere runs it, whatever its own keys say (D1900). web is therefore
// pinned at an entry rather than left to name nothing. Only the second
// workflow is offered a first build.
//
// Mutation (run, restore): drop the catalog half of NeedsBuild's skip guard
// and both workflows come back.
func TestNeedsBuildForAMixedCatalogRepository(t *testing.T) {
	ctx := context.Background()
	f := newCloud(t)
	in := budgetInputs(t, strings.Replace(catalogBlock, "      default: true\n", "", 1))
	in.Cfg = parseCfg(t, []byte(strings.Replace(
		strings.Replace(webappYAML, "  web:\n", "  web:\n    image_name: base\n", 1),
		"  api:\n", "  api:\n    dockerfile: api.Dockerfile\n", 1)))
	spec, err := Repo(in)
	if err != nil {
		t.Fatal(err)
	}
	if ws := spec.Workflows["web"]; ws.CatalogEntry != "base" {
		t.Fatalf("web runs entry %q: the fixture must route its job through the catalog", ws.CatalogEntry)
	}
	if ws := spec.Workflows["api"]; ws.CatalogEntry != "" {
		t.Fatalf("api runs entry %q: with no default marked, the workflow that names nothing keeps the image this project builds for it (O4 b)", ws.CatalogEntry)
	}
	f.gcs.AddBucket(spec.Installation.RunsBucket, testProjectNumber, managed)
	got, err := NeedsBuild(ctx, f.c, spec, allVersions(spec))
	if err != nil || !slices.Equal(got, []string{"api"}) {
		t.Fatalf("got %q, %v, want only api: web's job runs the catalog entry", got, err)
	}
}

// noPerRepoJobLC is the local config J5c's test switches the job model on: one
// repository, and every one of its workflows mapped to a catalog entry, which
// is what ProjectJobModelSwitchOn judges whole.
const noPerRepoJobLC = `version: 1
name: aurora
gcp_project: proj-1234
region: us-east5
runs_bucket: fugaro-runs-proj-1234
registry_host: us-east5-docker.pkg.dev/proj-1234
base_images: {base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-0123abc}
compute_prices: { us-east5: { vcpu_second_usd: 0.00002, gib_second_usd: 0.0000025 } }
workflow_images:
  github/acme/webapp/web: fast
  github/acme/webapp/api: fast
repos:
  acme/webapp: { provider: github, base_branch: main, workflows: [web, api], github_app_id: "123456" }
`

// TestNoPerRepoJobPlanned is J5c's red step. Once the job model's switch is on, a
// repository's root plans no per-repository workflow job — and with the job go
// its own service account and its own secret mounts, because the workflow
// module is what plans all three (spec's "What goes").
//
// The switch is applied to the SPEC (RepoRootSpec) and the tfvars are the same
// answer, and both halves are asserted here: a root whose plan carries no
// workflow while its spec still produces the jobs would plan a delete of a
// deletion-protected job, which no apply makes, and the spec is what the
// retirement is the difference of. The workflow module is instantiated by
// modules/repo/workflows.tf with for_each = var.repo.workflows, so the emptied
// workflow set is the only way the root plans a job at all, and no file of
// modules/repo reaches one another way. The switch is the job model's own and
// not a blanket removal: a repository whose root was never re-applied with it
// keeps every job it has (G9, D147), which is the other half of this test.
//
// Mutation (verified, run and restored): drop the empty workflow set from
// RepoRootSpec — a switched root's vars name web and api again and this test
// fails on it, which is the red step.
func TestNoPerRepoJobPlanned(t *testing.T) {
	lc := parseLC(t, noPerRepoJobLC)
	if !ProjectJobModelSwitchOn(lc) {
		t.Fatal("the fixture's config does not switch the job model: ProjectJobModelSwitchOn would answer false and this test would assert nothing")
	}
	spec, err := Repo(Inputs{LC: lc, Repo: "acme/webapp", Cfg: parseCfg(t, []byte(webappYAML)), Installation: installationOutputs()})
	if err != nil {
		t.Fatal(err)
	}
	kept, err := RepoRootVars(spec, RepoRootOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := repoRootWorkflows(t, kept); !slices.Equal(got, []string{"api", "web"}) {
		t.Errorf("a repository root applied without the switch names no workflow job (%v): a repository whose root was never re-applied with the switch keeps every job it has", got)
	}
	switched := RepoRootSpec(spec, RepoRootOptions{NoPerRepoJobs: true})
	if len(switched.Workflows) != 0 {
		t.Errorf("the spec of a switched repository root still holds the workflows %v: its Addresses would keep producing the jobs, the accounts and the mounts the plan no longer carries", slices.Sorted(maps.Keys(switched.Workflows)))
	}
	for _, addr := range switched.Addresses() {
		if strings.Contains(addr, `module.repo.module.workflow[`) || strings.Contains(addr, "job_shared[") {
			t.Errorf("the spec of a switched repository root still produces %s: an address the spec produces is one the retirement never names, and the plan then deletes it — a job carrying deletion_protection refuses the whole update", addr)
		}
	}
	// What the switch does NOT take: the containers still hold the values a
	// profile job's fetch reads, and the build account, the registry and the
	// check job are not this step's (IM3, IM4, IM5).
	if !slices.Contains(switched.Addresses(), `module.repo.google_secret_manager_secret.this["npm-token"]`) {
		t.Errorf("the spec of a switched repository root stopped producing its secret containers: %v", switched.Addresses())
	}
	if !slices.Contains(switched.Addresses(), "module.repo.google_service_account.build[0]") {
		t.Errorf("the spec of a switched repository root stopped producing its build account: %v", switched.Addresses())
	}
	planned, err := RepoRootVars(spec, RepoRootOptions{NoPerRepoJobs: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := repoRootWorkflows(t, planned); len(got) != 0 {
		t.Errorf("a switched repository root still names the workflow jobs %v: modules/repo would plan a job, a job service account and a secret mount for each", got)
	}
	// The tie to the plan: the workflow module's one instantiation is keyed by
	// the workflow set, so the empty set above is what plans no job — and no
	// other file of the module reaches one.
	b, err := fs.ReadFile(terraform.FS, "gcp/modules/repo/workflows.tf")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), `module "workflow"`); n != 1 {
		t.Fatalf("modules/repo/workflows.tf instantiates the workflow module %d times, want one: the module is the whole of a per-repository job and the test's empty set means nothing without it", n)
	}
	if !strings.Contains(string(b), "for_each = var.repo.workflows") {
		t.Errorf("modules/repo/workflows.tf no longer keys the workflow module on var.repo.workflows: an emptied workflow set would not be what plans no job")
	}
	files, err := fs.ReadDir(terraform.FS, "gcp/modules/repo")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".tf") || f.Name() == "workflows.tf" {
			continue
		}
		data, err := fs.ReadFile(terraform.FS, "gcp/modules/repo/"+f.Name())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), `module "workflow"`) {
			t.Errorf("modules/repo/%s instantiates the workflow module beside workflows.tf: the workflow set is not the only place a per-repository job is planned", f.Name())
		}
	}
}

// TestNoPerRepoJobPlannedDropsTheRetiredCredentialsRows is J5c's acceptance on
// the credentials service's per-repository table: with no per-repository job
// planned, the table loses the row of every job the step retires, and keeps the
// repository's own row, which binds no caller and is what the launch scope
// resolves a run's slug with and what the repository's build is admitted by
// (internal/infra's CredentialsJobAccounts, the reader's
// credentialsServiceJobAccounts).
//
// The drop belongs to the RETIREMENT and not to the refresh, and both halves
// are asserted here because that is the whole of the rule: a repository's root
// is retired whole or held whole while an execution is running on its jobs
// (internal/cli's rootRetireHolds, F38), and the installation's document says
// nothing about which of the two this run did — so the refresh unions the table
// (dropping nothing) and the run that took a root down calls
// ForgetRetiredRepoJobAccounts for that repository alone. A refresh that
// dropped the rows on its own would refuse the run in flight on a job whose
// retirement was held, which is the case J5b's acceptance protects and this
// step may not lose.
//
// The derived row is the switch's own: with it off the config derives the jobs'
// own rows, which is what a repository whose root was never re-applied expects
// (G9, D147).
func TestNoPerRepoJobPlannedDropsTheRetiredCredentialsRows(t *testing.T) {
	lc := parseLC(t, noPerRepoJobLC)
	if !ProjectJobModelSwitchOn(lc) {
		t.Fatal("the fixture's config does not switch the job model: ProjectJobModelSwitchOn would answer false and this test would assert nothing")
	}
	jobs, err := CredentialsJobAccounts(lc)
	if err != nil {
		t.Fatal(err)
	}
	want := []CredentialsJob{{Provider: "github", Repo: "acme/webapp"}}
	if !slices.Equal(jobs, want) {
		t.Errorf("the credentials table of a switched installation is %+v, want %+v: a row that names a workflow is the row of a job no repository root plans", jobs, want)
	}
	vars := []byte(`{"credentials_service":{"url":"https://creds.invalid","job_accounts":[
		{"provider":"github","repo":"acme/webapp","workflow":"web"},
		{"provider":"github","repo":"acme/webapp","workflow":"api"}]}}`)
	refreshed, err := RefreshCredentialsServiceJobAccounts(vars, lc)
	if err != nil {
		t.Fatal(err)
	}
	// The derived row is unioned in and the found rows stay: only the retirement
	// knows whether those jobs are still deployed.
	if got := refreshedCredentialsJobs(t, vars, lc); len(got) != 3 {
		t.Errorf("the refresh left %+v, want the three rows it found and derives: it may not drop a job's row on its own, because a root whose retirement was held keeps its jobs deployed and a run is executing on them", got)
	}
	// The retirement's own drop: the repository whose root went loses its jobs'
	// rows, and keeps the one that names no job — it binds no caller, is the
	// row the launch scope resolves a run's slug with, and stays until the
	// repository itself is gone.
	forgotten, err := ForgetRetiredRepoJobAccounts(refreshed, []string{"acme/webapp"})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		CredentialsService struct {
			Jobs []CredentialsJob `json:"job_accounts"`
			URL  string           `json:"url"`
		} `json:"credentials_service"`
	}
	if err := json.Unmarshal(forgotten, &doc); err != nil {
		t.Fatalf("the forgotten document is not readable: %v", err)
	}
	if want := []CredentialsJob{{Provider: "github", Repo: "acme/webapp"}}; !slices.Equal(doc.CredentialsService.Jobs, want) {
		t.Errorf("the repository's retired jobs left %+v, want %+v: a row of a retired job is an account the service still admits while the job it names is gone", doc.CredentialsService.Jobs, want)
	}
	if doc.CredentialsService.URL != "https://creds.invalid" {
		t.Errorf("the forgotten document lost another member of the block: url is %q", doc.CredentialsService.URL)
	}
	// Another repository's rows are not this repository's to forget, and a
	// second call is a no-op: the drop is per repository and idempotent.
	both := []byte(`{"credentials_service":{"job_accounts":[
		{"provider":"github","repo":"acme/webapp","workflow":"web"},
		{"provider":"github","repo":"acme/other","workflow":"web"},
		{"provider":"github","repo":"acme/other"}]}}`)
	once, err := ForgetRetiredRepoJobAccounts(both, []string{"acme/webapp"})
	if err != nil {
		t.Fatal(err)
	}
	twice, err := ForgetRetiredRepoJobAccounts(once, []string{"acme/webapp"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(once, twice) {
		t.Errorf("a second forget of the same repository changed the document:\n%s\n%s", once, twice)
	}
	var kept struct {
		CredentialsService struct {
			Jobs []CredentialsJob `json:"job_accounts"`
		} `json:"credentials_service"`
	}
	if err := json.Unmarshal(once, &kept); err != nil {
		t.Fatal(err)
	}
	if want := []CredentialsJob{{Provider: "github", Repo: "acme/other"}, {Provider: "github", Repo: "acme/other", Workflow: "web"}}; !slices.Equal(kept.CredentialsService.Jobs, want) {
		t.Errorf("forgetting acme/webapp left %+v, want %+v: a repository this run did not retire keeps every row it has", kept.CredentialsService.Jobs, want)
	}
	// The switch is what makes the derived row the repository's alone, and an
	// installation whose root was never re-applied keeps every row it had: the
	// refresh is not what drops them, with or without the switch.
	off := parseLC(t, strings.Replace(noPerRepoJobLC, "  github/acme/webapp/api: fast\n", "", 1))
	if ProjectJobModelSwitchOn(off) {
		t.Fatal("the fixture's config still switches the job model with one workflow unmapped: the switch-off half of this test would assert nothing")
	}
	if keptOff := refreshedCredentialsJobs(t, vars, off); len(keptOff) != 2 {
		t.Errorf("an installation without the switch holds %+v, want both the rows it found: the repository's own root still plans those jobs (G9, D147)", keptOff)
	}
}

// refreshedCredentialsJobs is RefreshCredentialsServiceJobAccounts over one
// document, with the table it wrote read back.
func refreshedCredentialsJobs(t *testing.T, vars []byte, lc *localcfg.Config) []CredentialsJob {
	t.Helper()
	out, err := RefreshCredentialsServiceJobAccounts(vars, lc)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		CredentialsService struct {
			Jobs []CredentialsJob `json:"job_accounts"`
		} `json:"credentials_service"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("the refreshed document is not readable: %v", err)
	}
	return doc.CredentialsService.Jobs
}

// TestNoPerRepoJobPlannedRetiresTheReleaseNJobs is J5c's other half, and the
// convergence an installation at release N needs: the state of a switched
// repository root still holds every address of its workflow instances, and the
// spec no longer produces any of them, so each is a retirement — and the
// retirement, not the plan, is what takes them down.
//
// The three things it pins are the ones the switch has to get right at once:
// the job address is a "workflow job" (the Kind JobDeleteLabels keys the Cloud
// Run API delete on) and Protected, because its state says deletion_protection
// is true — so the delete goes through the guarded flow, whose in-flight skip
// and managed gate it cannot bypass; the state removal (Removals) takes the
// job's row out before the plan, and the plan then has nothing to destroy; and
// the work the run leaves behind is the spec it started with, because a second
// read of the same state finds nothing left to retire. That last one is "an
// installation at release N converges": one update, no second run, no address
// of the old jobs left in Terraform's state.
//
// The build account, the registry and the secret containers stay: the switch
// retires the workflow instances and nothing else (IM3, IM4, IM5).
func TestNoPerRepoJobPlannedRetiresTheReleaseNJobs(t *testing.T) {
	lc := parseLC(t, noPerRepoJobLC)
	spec, err := Repo(Inputs{LC: lc, Repo: "acme/webapp", Cfg: parseCfg(t, []byte(webappYAML)), Installation: installationOutputs()})
	if err != nil {
		t.Fatal(err)
	}
	switched := RepoRootSpec(spec, RepoRootOptions{NoPerRepoJobs: true})
	st := releaseNRepoState(t)
	addrs := st.Addresses()

	rets := Retirements(addrs, switched)
	FillFromState(st, rets)
	byAddr := make(map[string]Retirement, len(rets))
	for _, r := range rets {
		byAddr[r.Address] = r
	}
	job := `module.repo.module.workflow["web"].google_cloud_run_v2_job.this[0]`
	got, ok := byAddr[job]
	if !ok {
		t.Fatalf("the state holds %s and the switched spec does not produce it, so it is a retirement; the set is %v", job, addressesOf(rets))
	}
	if got.Kind != "workflow job" {
		t.Errorf("%s is retired as %q, want \"workflow job\": that Kind is what JobDeleteLabels keys the Cloud Run API delete on, and only it can finish a deletion-protected job", job, got.Kind)
	}
	if !got.Protected {
		t.Errorf("%s is not Protected, though its state says deletion_protection is true: the plan would delete it instead of the guarded flow", job)
	}
	if got.Job == "" || got.Region == "" {
		t.Errorf("%s carries no job name or region (%+v): the guarded flow asks whether an execution is running on it by name, and a job nobody can name is a job nobody can ask about", job, got)
	}
	for _, addr := range []string{
		`module.repo.module.workflow["web"].google_service_account.job`,
		`module.repo.google_artifact_registry_repository_iam_member.job_shared["web"]`,
		`module.repo.google_artifact_registry_repository_iam_member.job_shared["api"]`,
	} {
		if _, ok := byAddr[addr]; !ok {
			t.Errorf("%s is an address of a workflow instance and the switched spec does not produce it, so it is a retirement; the set is %v", addr, addressesOf(rets))
		}
	}
	for _, addr := range []string{
		"module.repo.google_service_account.build",
		"module.repo.google_artifact_registry_repository.images",
		`module.repo.google_secret_manager_secret.this["npm-token"]`,
	} {
		if _, ok := byAddr[addr]; ok {
			t.Errorf("%s is retired by the switch, and it is not a per-repository job's (IM3, IM4, IM5): the address a profile job's fetch reads its value from, and the build the repository still runs, stay", addr)
		}
	}
	// The job goes through the Cloud Run API delete, not the plan: the plan's
	// own delete of a deletion-protected job is what refuses the whole update.
	api, apply, _ := RetireSplit(addrs, switched, rets)
	if !slices.Contains(addressesOf(api), job) {
		t.Errorf("the Cloud Run API delete does not finish %s: the API group is %v", job, addressesOf(api))
	}
	if slices.Contains(addressesOf(apply), job) {
		t.Errorf("the plan is handed %s to delete, and its deletion_protection refuses that: the run would stop on prevent_destroy and nothing would converge", job)
	}
	if _, ok := JobDeleteLabels(switched, got); !ok {
		t.Errorf("JobDeleteLabels names no label set for %s: the API delete is judged by the labels the job carries, and one nobody derived is a delete nobody may make", job)
	}
	// The state removal is what makes the plan stop producing the address, and
	// the removal is the protected rows' alone.
	rows := Removals(addrs, rets)
	if !slices.Contains(rows, job) {
		t.Errorf("the state removal does not name %s: its plan delete is the one Terraform refuses, and its row is what has to leave the state before the plan; the rows are %v", job, rows)
	}
	// Convergence: the one update acts on every row of the set — the state
	// removal takes the protected ones out before the plan, the Cloud Run API
	// delete finishes the jobs, and the apply deletes what the instance owned
	// beside them — so the state the run leaves holds no address of a workflow
	// instance, and a second read of it has nothing left to retire.
	_, _, kept := RetireSplit(addrs, switched, rets)
	if n := len(api) + len(apply) + len(kept); n != len(rets) {
		t.Errorf("%d of the %d retirements are in no group (api %d, apply %d, kept %d): a row nothing acts on is one the update leaves behind", n, len(rets), len(api), len(apply), len(kept))
	}
	gone := slices.Concat(rows, addressesOf(apply), addressesOf(kept))
	left := slices.DeleteFunc(slices.Clone(addrs), func(a string) bool { return slices.Contains(gone, a) })
	if again := Retirements(left, switched); len(again) != 0 {
		t.Errorf("a switched repository root still has %v to retire after one update: the installation does not converge", addressesOf(again))
	}
}

// addressesOf is a retirement set's addresses, for an error that names the set.
func addressesOf(rets []Retirement) []string {
	out := make([]string, 0, len(rets))
	for _, r := range rets {
		out = append(out, r.Address)
	}
	return out
}

// releaseNRepoState is the state a repository root at release N holds: one
// workflow instance per workflow of the fixture's config, with the job's
// deletion_protection left where the module puts it, plus the addresses the
// switch keeps. It is the state a switched root has to converge FROM, and every
// value below is one tf.State reads (a job's name and region are what the
// guarded flow asks about, and its deletion_protection is what decides between
// the plan's delete and the API's).
func releaseNRepoState(t *testing.T) *tf.State {
	t.Helper()
	const state = `{
	  "format_version": "1.0",
	  "values": {
	    "root_module": {
	      "child_modules": [
	        {
	          "address": "module.repo",
	          "resources": [
	            {
	              "address": "module.repo.google_service_account.build",
	              "mode": "managed",
	              "type": "google_service_account",
	              "name": "build",
	              "values": {"account_id": "fugaro-build-webapp"}
	            },
	            {
	              "address": "module.repo.google_artifact_registry_repository.images",
	              "mode": "managed",
	              "type": "google_artifact_registry_repository",
	              "name": "images",
	              "values": {"repository_id": "webapp"}
	            },
	            {
	              "address": "module.repo.google_secret_manager_secret.this[\"npm-token\"]",
	              "mode": "managed",
	              "type": "google_secret_manager_secret",
	              "name": "this",
	              "index": "npm-token",
	              "values": {"secret_id": "npm-token"}
	            },
	            {
	              "address": "module.repo.google_artifact_registry_repository_iam_member.job_shared[\"web\"]",
	              "mode": "managed",
	              "type": "google_artifact_registry_repository_iam_member",
	              "name": "job_shared",
	              "index": "web",
	              "values": {"role": "roles/artifactregistry.reader"}
	            },
	            {
	              "address": "module.repo.google_artifact_registry_repository_iam_member.job_shared[\"api\"]",
	              "mode": "managed",
	              "type": "google_artifact_registry_repository_iam_member",
	              "name": "job_shared",
	              "index": "api",
	              "values": {"role": "roles/artifactregistry.reader"}
	            }
	          ],
	          "child_modules": [
	            {
	              "address": "module.repo.module.workflow[\"web\"]",
	              "resources": [
	                {
	                  "address": "module.repo.module.workflow[\"web\"].google_cloud_run_v2_job.this[0]",
	                  "mode": "managed",
	                  "type": "google_cloud_run_v2_job",
	                  "name": "this",
	                  "index": 0,
	                  "values": {"name": "fugaro-acme-webapp-web", "location": "us-east5", "deletion_protection": true}
	                },
	                {
	                  "address": "module.repo.module.workflow[\"web\"].google_service_account.job",
	                  "mode": "managed",
	                  "type": "google_service_account",
	                  "name": "job",
	                  "values": {"account_id": "fugaro-acme-webapp-web"}
	                },
	                {
	                  "address": "module.repo.module.workflow[\"web\"].google_secret_manager_secret_iam_member.job[\"npm-token\"]",
	                  "mode": "managed",
	                  "type": "google_secret_manager_secret_iam_member",
	                  "name": "job",
	                  "index": "npm-token",
	                  "values": {"role": "roles/secretmanager.secretAccessor"}
	                }
	              ]
	            },
	            {
	              "address": "module.repo.module.workflow[\"api\"]",
	              "resources": [
	                {
	                  "address": "module.repo.module.workflow[\"api\"].google_cloud_run_v2_job.this[0]",
	                  "mode": "managed",
	                  "type": "google_cloud_run_v2_job",
	                  "name": "this",
	                  "index": 0,
	                  "values": {"name": "fugaro-acme-webapp-api", "location": "us-east5", "deletion_protection": true}
	                }
	              ]
	            }
	          ]
	        }
	      ]
	    }
	  }
	}`
	var st tf.State
	if err := json.Unmarshal([]byte(state), &st); err != nil {
		t.Fatal(err)
	}
	if !st.Managed() {
		t.Fatal("the fixture state manages nothing")
	}
	return &st
}

// repoRootWorkflows are the workflow names a repository root's tfvars plan a job
// for: the keys of repo.workflows, which modules/repo/workflows.tf instantiates
// the workflow module over.
func repoRootWorkflows(t *testing.T, vars []byte) []string {
	t.Helper()
	var doc struct {
		Repo struct {
			Workflows map[string]any `json:"workflows"`
		} `json:"repo"`
	}
	if err := json.Unmarshal(vars, &doc); err != nil {
		t.Fatalf("the repository root's tfvars are not a document: %v", err)
	}
	return slices.Sorted(maps.Keys(doc.Repo.Workflows))
}

// allVersions marks every secret the spec's workflows mount as having a
// version, so the image record is the only thing a test of NeedsBuild leaves
// it to judge a workflow by.
func allVersions(spec RepoSpec) map[string]bool {
	versions := map[string]bool{}
	for _, ws := range spec.Workflows {
		for _, logical := range uniqueSecrets(ws) {
			versions[logical] = true
		}
	}
	return versions
}
