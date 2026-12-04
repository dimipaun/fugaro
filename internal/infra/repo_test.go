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
// claude-oauth-token, refused project scope by name, and bitbucket-token,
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
// (never `--repo`) and it fails on the claude-oauth-token and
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
// The workflow module is instantiated by modules/repo/workflows.tf with
// for_each = var.repo.workflows, so the repository root's tfvars are the only
// place the plan's job set comes from: a switched root's vars name no workflow,
// the instance plans nothing, and no file of modules/repo reaches a job any
// other way (both halves are asserted, because a set this side emptied means
// nothing if the module plans a job some other way). The switch is the job
// model's own and not a blanket removal: a repository whose root was never
// re-applied with it keeps every job it has (G9, D147), which is the other half
// of this test.
//
// Mutation (verified, run and restored): drop the empty workflow set from
// RepoRootVars — a switched root's vars name web and api again and this test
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
