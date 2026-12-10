package cli

//fugaro:labels creds

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
)

// PK2: the project-wide writers write the ONE project entry. The three doors a
// provider key is entered through project-wide — `fugaro creds set
// credential-<name>-key`, a project-scope `fugaro secrets set` and `fugaro
// accounts add --type openrouter` — now set provider-key--<provider> once
// (D3671) instead of one C1 entry per repository, behind projectProviderEntrySince
// and with the family added to the bundleReaderRequirement list (creds.go). The
// one repository-scope door (`fugaro secrets set --repo`) keeps writing the
// repository's own entry (D3672), and a rotation of the project's key names the
// repositories whose own entry still overrides it (F19).
//
// The tests read the document the way the credentials service reads it: through
// the loader (credsvc.ParseBundle, the bundleOf helper the update-key tests
// already share) and the resolver the service serves a routed call through
// (credsvc.ResolveProviderKey), never by this file parsing YAML.

// TestSetOfAProviderKeyWritesTheProjectEntryOnce is PK2's red step read the
// right way round: the writer wrote one C1 entry per repository the credential
// was bound to (allow_data_to named two here), and what it does now is set the
// project's ONE entry — provider-key--<provider> (D3671) — so the key is
// written once for the whole project and serves every repository the published
// policy admits (D3670). The repository's own entry is a different write, the
// override the repository-scope door still makes (D3672).
func TestSetOfAProviderKeyWritesTheProjectEntryOnce(t *testing.T) {
	r := providerKeyRig(t, providerKeyTwoReposLocal)
	bundleID := bundleFixtureFor(t, r.sm, "aurora", nil)
	value := addToken()

	if _, errOut, err := executeStdin(t, value+"\n", "creds", "set", config.CredentialSecret("team-a")); err != nil {
		t.Fatalf("creds set %s: %v\n%s", config.CredentialSecret("team-a"), err, errOut)
	}
	b := bundleOf(t, r.sm, bundleID)
	// ONE version for the ONE entry: the credential is bound to two repositories
	// and the write adds a version for the project, not one per repository. A
	// writer that looped the repositories would leave the document identical and
	// each earlier version disabled, which is the write PK2 must not make.
	if got := len(r.sm.EnabledVersions(bundleID)); got != 1 {
		t.Errorf("the write left %d enabled version(s) of %s, want 1: a project-wide key is written once for the project (D3671)", got, bundleID)
	}
	project := projectProviderEntry(t, "team-a")
	if got := b.Names(); !slices.Equal(got, []string{project}) {
		t.Fatalf("the document holds %v, want the ONE project entry %s: the credential is bound to two repositories and the key is written once for the project (D3671)", got, project)
	}
	for _, repo := range []string{"owner/repo-a", "owner/repo-b"} {
		slug := mustSlug("github", repo)
		if _, ok := credsvc.ReadProviderKey(b, slug, "team-a"); ok {
			t.Errorf("the document holds a repository entry for %s: a project-wide write sets the project's one entry and no repository's own (D3671, D3672)", repo)
		}
		entry, key, ok := credsvc.ResolveProviderKey(b, slug, "team-a")
		if !ok {
			t.Fatalf("the resolver serves %s no entry, and the project entry %s is in the document: a routed call of that repository has to reach a key (D3670)", repo, project)
		}
		if key != project {
			t.Errorf("the resolver answered %s for %s, want the project entry %s: the document key is what the audit line and the credential header speak (R5)", key, repo, project)
		}
		if entry.Value() != value {
			t.Errorf("the entry the resolver serves %s holds %q, want the value the command read", repo, entry.Value())
		}
		if entry.BaseURL != providerKeyBaseURL || entry.Auth != "bearer" {
			t.Errorf("the entry carries base_url %q and auth %q, want the provider's own %q and bearer (F45, D1418)", entry.BaseURL, entry.Auth, providerKeyBaseURL)
		}
	}
	// The entry says it is the project's, not a repository's: the kind is what
	// the loader read the key as.
	if _, kind, _, ok := credsvc.CredentialKey(project); !ok || kind != credsvc.KindProviderProject {
		t.Errorf("credsvc.CredentialKey(%s) = kind %v, ok %v, want the project family's kind", project, kind, ok)
	}
}

// TestCredsLsShowsTheProjectEntry is the listing's half of the acceptance: the
// document's own names are what `creds ls` prints, so the project's ONE entry
// is a row under its own name (D3671) and no repository entry stands in for it
// or beside it.
func TestCredsLsShowsTheProjectEntry(t *testing.T) {
	r := providerKeyRig(t, providerKeyTwoReposLocal)
	bundleFixtureFor(t, r.sm, "aurora", nil)
	value := addToken()

	if _, errOut, err := executeStdin(t, value+"\n", "creds", "set", config.CredentialSecret("team-a")); err != nil {
		t.Fatalf("creds set %s: %v\n%s", config.CredentialSecret("team-a"), err, errOut)
	}
	out, errOut, err := execute(t, "creds", "ls", "--json")
	if err != nil {
		t.Fatalf("creds ls: %v\n%s", err, errOut)
	}
	var doc credsList
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("unmarshal %q: %v", out, err)
	}
	names := make([]string, 0, len(doc.Credentials))
	for _, row := range doc.Credentials {
		names = append(names, row.Name)
	}
	project := projectProviderEntry(t, "team-a")
	if !slices.Contains(names, project) {
		t.Errorf("the listing holds %v and not the project entry %s: the document's names are what creds ls prints (D3671)", names, project)
	}
	if repoEntry, err := credsvc.RepoCredentialKey(mustSlug("github", "owner/repo-a"), "team-a"); err == nil && slices.Contains(names, repoEntry) {
		t.Errorf("the listing holds the repository entry %s: a project-wide write sets the project's one entry and creds ls reads that document (D3671, D3672)", repoEntry)
	}
	assertNoValue(t, out+errOut, value)
}

// TestARepositoryScopeWriteThatNamedNoRepositoryWritesNothing pins the refusal
// providerKeyBundleStore's contract carries, and it is called directly because
// no door of the CLI reaches it: every one of them names its repository. The
// repository half is the shape that carries a list, and a list holding none
// would build the document it just read and add a version of it — a version
// with no entry in it, which disables the one before for nothing. The two
// things the refusal promises are what the test asserts: the sentence, and that
// the bundle gained no version.
func TestARepositoryScopeWriteThatNamedNoRepositoryWritesNothing(t *testing.T) {
	r := providerKeyRig(t, providerKeyTwoReposLocal)
	bundleID := bundleFixtureFor(t, r.sm, "aurora", nil)
	cmd := NewRootCmd()
	cmd.SetIn(strings.NewReader(""))

	_, _, _, err := providerKeyBundleStore(nil, cmd, nil, r.addLocal(t), "team-a", config.CredentialSecret("team-a"), nil, false, false)
	if err == nil {
		t.Fatal("a repository-scope write naming no repository was accepted: it sets one repository's own entry, and there is no repository to set one for")
	}
	for _, want := range []string{"nothing was written", "this write named none"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal is %q, and it has to say %q: the person named no repository and has to read why nothing happened", err, want)
		}
	}
	if raw := r.sm.Latest(bundleID); raw != nil {
		t.Errorf("the refusal left a version of %s, want none: %s", bundleID, raw)
	}
}

// TestARepositoryScopeSecretKeepsItsRepositoryEntry is the fence PK2 must not
// cross: the one repository-scope door — `fugaro secrets set <provider-secret>
// --repo <r>` — keeps writing the repository's own entry (repo-credential--
// <slug>--<credential>, C1, D3008) and NOT the project's, because a repository's
// own entry is the override a repository is given its own value through (D3672).
// A project-wide write must not have swept this door into the one-entry shape.
func TestARepositoryScopeSecretKeepsItsRepositoryEntry(t *testing.T) {
	sm := secretsFixture(t)
	appendConfig(t, providerKeyCloudProvider)
	bundleID := bundleFixtureFor(t, sm, "aurora", nil)
	value := "or-not-a-real-key-1234"

	if _, errOut, err := executeStdin(t, value, "secrets", "set", "team-a-api-key", "--repo", "acme/app"); err != nil {
		t.Fatalf("secrets set --repo: %v\n%s", err, errOut)
	}
	b := bundleOf(t, sm, bundleID)
	repoKey, err := credsvc.RepoCredentialKey(appSlug, "team-a")
	if err != nil {
		t.Fatalf("credsvc.RepoCredentialKey: %v", err)
	}
	if got := b.Names(); !slices.Equal(got, []string{repoKey}) {
		t.Fatalf("the document holds %v, want the repository's own entry %s and no project entry: a --repo write keeps writing the repository entry (D3672)", got, repoKey)
	}
	if project := projectProviderEntry(t, "team-a"); slices.Contains(b.Names(), project) {
		t.Errorf("the document holds the project entry %s: a repository-scope write must not set it", project)
	}
	entry, key, ok := credsvc.ResolveProviderKey(b, appSlug, "team-a")
	if !ok || key != repoKey {
		t.Fatalf("the resolver answers key %q, ok %v, for acme/app, want the repository's own %s (D3672)", key, ok, repoKey)
	}
	if entry.Value() != value {
		t.Errorf("the entry holds %q, want the value the command read", entry.Value())
	}
}

// TestTheProjectEntryIsRefusedForAServiceBelowItsRelease is the guard over the
// project family (projectProviderEntrySince): the loader refuses the WHOLE
// document for a key it does not know, so a service below that release must
// refuse every project-wide provider-key write, and `fugaro update` is the whole
// remedy. The deployed service here is repoCredentialSince — it reads C1's
// repository family and still cannot read the project's — which is the case a
// constant of its own exists for.
//
// All three project-wide writers are here because the guard is in the ONE write
// they share (providerKeyBundleWrite, F27).
func TestTheProjectEntryIsRefusedForAServiceBelowItsRelease(t *testing.T) {
	older := repoCredentialSince // reads C1's family, not the project's

	t.Run("creds set", func(t *testing.T) {
		r := providerKeyRigAt(t, providerKeyLocal, older)
		bundleID := bundleFixtureFor(t, r.sm, "aurora", nil)
		value := addToken()
		out, errOut, err := executeStdin(t, value+"\n", "creds", "set", config.CredentialSecret("team-a"))
		if err == nil || ExitCode(err) != ExitUserError {
			t.Fatalf("creds set against a service that cannot read the project family: err = %v\n%s", err, errOut)
		}
		assertProjectEntryRefusal(t, err, out+errOut, value, r.sm, bundleID)
	})
	t.Run("accounts add", func(t *testing.T) {
		r := providerKeyRigAt(t, providerKeyLocal, older)
		ownerAtTheTerminal(t)
		bundleID := bundleFixtureFor(t, r.sm, "aurora", nil)
		value := addToken()
		out, errOut, err := executeStdin(t, value+"\n", "accounts", "add", "team-a", "--repos", "owner/repo-a", "--type", "openrouter")
		if err == nil || ExitCode(err) != ExitUserError {
			t.Fatalf("accounts add against a service that cannot read the project family: err = %v\n%s", err, errOut)
		}
		assertProjectEntryRefusal(t, err, out+errOut, value, r.sm, bundleID)
	})
	t.Run("secrets set", func(t *testing.T) {
		skew := newRunServiceSkew(t)
		sm := gcpfake.NewSecrets(t)
		f := newCloudFixture(t, "secret_manager: "+sm.URL+"/")
		skew.deployedService(credentialsImage(older), credentialsImage(older))
		providerKeyEndpoint(t, f.run, skew)
		appendConfig(t, providerKeyCloudProvider)
		bundleID := bundleFixtureFor(t, sm, "aurora", nil)
		value := "or-not-a-real-key-1234"
		out, errOut, err := executeStdin(t, value, "secrets", "set", "team-a-api-key", "--project-wide")
		if err == nil || ExitCode(err) != ExitUserError {
			t.Fatalf("secrets set --project-wide against a service that cannot read the project family: err = %v\n%s", err, errOut)
		}
		assertProjectEntryRefusal(t, err, out+errOut, value, sm, bundleID)
	})
}

// assertProjectEntryRefusal is the one refusal the three project-wide writers
// share: the family's name, the release that reads it and the ONE command that
// moves the service, with the value nowhere on any stream and no version
// written.
func assertProjectEntryRefusal(t *testing.T, err error, shown, value string, sm *gcpfake.Secrets, bundleID string) {
	t.Helper()
	for _, want := range []string{credsvc.ProjectProviderPrefix, projectProviderEntrySince, "fugaro update", "Nothing was read from you and nothing was written"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if strings.Contains(shown+err.Error(), value) {
		t.Errorf("the refusal echoed the value: %q", shown+err.Error())
	}
	if sm.Latest(bundleID) != nil {
		t.Errorf("the refused write left a version in %s: a refusal that judged the reader writes nothing", bundleID)
	}
}

// TestARepositoryScopeWriteIsRefusedForAServiceThatCannotReadItsFamily is the
// repository half of the guard: `fugaro secrets set <provider-secret> --repo`
// sets C1's entry (D3672), whose reader is repoCredentialSince, and a service
// below that release must refuse the write with nothing read and nothing
// written. The deployed service here is keyCredentialSince — it reads the
// key-credential family and still cannot read C1's — which is the case the
// family's own constant exists for.
//
// The project-wide half of the guard is
// TestTheProjectEntryIsRefusedForAServiceBelowItsRelease; this is the write that
// half does not make, and no other test reaches it.
func TestARepositoryScopeWriteIsRefusedForAServiceThatCannotReadItsFamily(t *testing.T) {
	skew := newRunServiceSkew(t)
	sm := gcpfake.NewSecrets(t)
	f := newCloudFixture(t, "secret_manager: "+sm.URL+"/")
	skew.deployedService(credentialsImage(keyCredentialSince), credentialsImage(keyCredentialSince))
	providerKeyEndpoint(t, f.run, skew)
	appendConfig(t, providerKeyCloudProvider)
	bundleID := bundleFixtureFor(t, sm, "aurora", nil)
	value := "or-not-a-real-key-1234"

	out, errOut, err := executeStdin(t, value, "secrets", "set", "team-a-api-key", "--repo", "acme/app")
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("secrets set --repo against a service that cannot read C1's family: err = %v\n%s", err, errOut)
	}
	assertOlderServiceRefusal(t, err, out+errOut, value, credsvc.RepoCredentialPrefix, repoCredentialSince)
	if raw := sm.Latest(bundleID); raw != nil {
		t.Errorf("the refused write left a version in %s: a refusal that judged the reader writes nothing", bundleID)
	}
}

// TestAWriteIntoABundleHoldingTheProjectEntryIsRefusedForAnOlderService is the
// other half of the same rule: the document decides which reader is required,
// not the credential the write is about. A bundle holding
// provider-key--<provider> (D3671) is one only a service from
// projectProviderEntrySince on can load, so a write of a credential that is not
// a provider key at all — here the project's Claude OAuth token — is refused
// against a service at repoCredentialSince, which reads every other family such
// a document holds and not this one. The value is read after the guard, so
// nothing was read from the person either, and the version the bundle already
// had is left as it was.
func TestAWriteIntoABundleHoldingTheProjectEntryIsRefusedForAnOlderService(t *testing.T) {
	r := providerKeyRigAt(t, providerKeyLocal, repoCredentialSince)
	seed := copyEntryDoc(projectProviderEntry(t, "team-a"), addToken(), providerKeyBaseURL, "bearer", credsvc.ProviderKeySource{})
	bundleID := bundleFixtureFor(t, r.sm, "aurora", []byte(seed))
	value := credsValue(t, "replacement")

	out, errOut, err := executeStdin(t, value+"\n", "creds", "set", config.ClaudeOAuthToken)
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("creds set %s over a bundle holding the project entry, against a service that cannot read it: err = %v\n%s", config.ClaudeOAuthToken, err, errOut)
	}
	assertOlderServiceRefusal(t, err, out+errOut, value, credsvc.ProjectProviderPrefix, projectProviderEntrySince)
	if got := string(r.sm.Latest(bundleID)); got != seed {
		t.Errorf("the refused write changed the document it read:\n%s", got)
	}
}

// assertOlderServiceRefusal is the sentence both of those guards share: the
// family the service cannot read, the release that reads it, the ONE command
// that moves the service, and no value on either stream. It says nothing about
// the store, because the two fixtures do not start from the same one: each
// caller asserts the version state its own world began in.
func assertOlderServiceRefusal(t *testing.T, err error, shown, value, entry, since string) {
	t.Helper()
	for _, want := range []string{entry, since, "fugaro update", "Nothing was read from you and nothing was written"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if strings.Contains(shown+err.Error(), value) {
		t.Errorf("the refusal echoed the value: %q", shown+err.Error())
	}
}

// TestProjectProviderEntrySinceHasAReleaseBullet is the sibling of the other
// *Since constants' bullet tests, for the family PK1 and PK2 ship: the constant
// names the release whose credentials service first reads the project's provider
// entry, and docs/release.md's Before-you-tag list is where a release verifies it
// against the tag actually cut — and where the direction that matters (never a
// raise) is pinned.
func TestProjectProviderEntrySinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `projectProviderEntrySince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no projectProviderEntrySince bullet: the checklist is where a release verifies the constant")
	}
	if !strings.Contains(bullet, "currently `\""+projectProviderEntrySince+"\"`") {
		t.Errorf("docs/release.md's projectProviderEntrySince bullet does not carry the constant's release (%q)", projectProviderEntrySince)
	}
	for _, want := range []string{
		credsvc.ProjectProviderPrefix,
		"the release that ships the family",
		"fugaro creds set",
		"fugaro accounts add",
		"fugaro secrets set",
		"must not raise it",
		"not tagged yet",
	} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's projectProviderEntrySince bullet does not say %q", want)
		}
	}
}

// TestARotationNamesTheOverridesThatRemain is F19: a project-wide write is ONE
// write, and it must say in one line which repositories still hold their own
// entry for the provider — the overrides D3672 keeps, which a rotation of the
// project's key does not touch. The bundle starts with repo-a's own entry and
// the project's key is rotated: the new value lands in the project entry, repo-a
// keeps its own, and the line names repo-a and only it.
func TestARotationNamesTheOverridesThatRemain(t *testing.T) {
	r := providerKeyRig(t, providerKeyTwoReposLocal)
	overrideKey, err := credsvc.RepoCredentialKey(mustSlug("github", "owner/repo-a"), "team-a")
	if err != nil {
		t.Fatalf("credsvc.RepoCredentialKey: %v", err)
	}
	own := credsValue(t, "own")
	seed := copyEntryDoc(overrideKey, own, providerKeyBaseURL, "bearer", credsvc.ProviderKeySource{})
	bundleID := bundleFixtureFor(t, r.sm, "aurora", []byte(seed))
	value := addToken()

	_, errOut, err := executeStdin(t, value+"\n", "creds", "set", config.CredentialSecret("team-a"))
	if err != nil {
		t.Fatalf("creds set %s: %v\n%s", config.CredentialSecret("team-a"), err, errOut)
	}
	b := bundleOf(t, r.sm, bundleID)
	project := projectProviderEntry(t, "team-a")

	// The rotation wrote the project entry, and repo-b (which holds none of its
	// own) is served it.
	entry, key, ok := credsvc.ResolveProviderKey(b, mustSlug("github", "owner/repo-b"), "team-a")
	if !ok || key != project {
		t.Fatalf("the resolver answers key %q, ok %v, for owner/repo-b, want the project entry %s", key, ok, project)
	}
	if entry.Value() != value {
		t.Errorf("the project entry holds %q, want the value the rotation read", entry.Value())
	}
	// The override remains and still wins for its own repository: the rotation
	// must not overwrite a repository that was given its own value (D3672).
	over, okey, ok := credsvc.ResolveProviderKey(b, mustSlug("github", "owner/repo-a"), "team-a")
	if !ok || okey != overrideKey {
		t.Fatalf("the resolver answers key %q, ok %v, for owner/repo-a, want its own entry %s (D3672)", okey, ok, overrideKey)
	}
	if over.Value() != own {
		t.Errorf("the rotation overwrote owner/repo-a's own entry with %q: a project-wide write leaves an override alone (D3672)", over.Value())
	}
	// The line: one line, naming the entry the write left and the repository that
	// keeps its own value, and no other repository.
	line := f19Line(errOut)
	if line == "" {
		t.Fatalf("the rotation says nothing about the overrides that remain:\n%s", errOut)
	}
	if !strings.Contains(line, "once for the project") || !strings.Contains(line, project) {
		t.Errorf("the rotation line does not name the one project entry %s:\n%s", project, line)
	}
	if !strings.Contains(line, "owner/repo-a") {
		t.Errorf("the rotation line does not name owner/repo-a, whose own entry still overrides it (F19):\n%s", line)
	}
	if strings.Contains(line, "owner/repo-b") {
		t.Errorf("the rotation line names owner/repo-b, which holds no entry of its own and is served the project's:\n%s", line)
	}
}

// f19Line answers the one line a project-wide rotation prints about the
// overrides that remain, or "" when there is none. It is a line of its own, so a
// rotation that folded the fact into a paragraph or spread it over two lines
// fails the caller.
func f19Line(errOut string) string {
	for _, line := range strings.Split(errOut, "\n") {
		if strings.Contains(line, "still hold their own entry") {
			return line
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// PK2 follow-up: a project-wide key write respects the credential's
// claude_accounts.<name>.allow_data_to.

// providerKeyNarrowCredentialLocal is the world where the credential names
// fewer repositories than its provider: the project-wide write sets the ONE
// project entry (provider-key--<provider>, D3671), whose reach is
// providers.team-a.allow_data_to and the published allow-list (D3670), so the
// credential's own list (owner/repo-a) no longer bounds it and repo-b would be
// served the credential's key. The write is refused.
const providerKeyNarrowCredentialLocal = addRigLocal + `  owner/repo-b: { provider: github, github_app_id: "12345", workflows: [web] }
providers:
  team-a:
    kind: anthropic-compat
    base_url: ` + providerKeyBaseURL + `
    auth: bearer
    secret: team-a-api-key
    models: ["deepseek/*"]
    allow_data_to: [owner/repo-a, owner/repo-b]
credentials:
  - { name: team-a, type: openrouter }
claude_accounts:
  team-a:
    allow_data_to:
      - owner/repo-a
`

// providerKeyOpenProviderLocal is the same world with an open provider: an
// absent allow_data_to or the literal ["*"] reaches every policy-admitted
// repository (D3670), and no named credential's exact list can cover it, so the
// project-wide write is refused too.
const providerKeyOpenProviderLocal = addRigLocal + `providers:
  team-a:
    kind: anthropic-compat
    base_url: ` + providerKeyBaseURL + `
    auth: bearer
    secret: team-a-api-key
    models: ["deepseek/*"]
    allow_data_to: ["*"]
credentials:
  - { name: team-a, type: openrouter }
claude_accounts:
  team-a:
    allow_data_to:
      - owner/repo-a
`

// providerKeyNarrowCredentialCloud is the same narrow credential over the cloud
// fixture's own repository (acme/app): the `secrets set` door of the refusal.
const providerKeyNarrowCredentialCloud = `providers:
  team-a:
    kind: anthropic-compat
    base_url: ` + providerKeyBaseURL + `
    auth: bearer
    secret: team-a-api-key
    models: ["deepseek/*"]
    allow_data_to: [acme/app, acme/other]
claude_accounts:
  team-a:
    allow_data_to:
      - acme/app
`

// TestAProjectWideWriteIsRefusedWhenTheCredentialIsNarrowerThanTheProvider is
// the follow-up's red step: PK2 made the three project-wide writers set the ONE
// project entry (provider-key--<provider>, D3671), the entry carries no list of
// its own, and its reach — providers.<p>.allow_data_to and the published
// allow-list (D3670) — is no longer the credential's. A credential bound to
// fewer repositories would have its key served to one its own list excludes, so
// the write is refused, with the fix in the sentence, and nothing is written.
//
// All three project-wide writers are here because the guard is in the ONE write
// they share (providerKeyBundleWrite, F27).
func TestAProjectWideWriteIsRefusedWhenTheCredentialIsNarrowerThanTheProvider(t *testing.T) {
	t.Run("creds set", func(t *testing.T) {
		r := providerKeyRig(t, providerKeyNarrowCredentialLocal)
		bundleID := bundleFixtureFor(t, r.sm, "aurora", nil)
		value := addToken()
		out, errOut, err := executeStdin(t, value+"\n", "creds", "set", config.CredentialSecret("team-a"))
		if err == nil || ExitCode(err) != ExitUserError {
			t.Fatalf("creds set with a credential narrower than its provider: err = %v\n%s", err, errOut)
		}
		assertProjectBoundRefusal(t, err, out+errOut, value, "owner/repo-b", r.sm, bundleID)
	})
	t.Run("accounts add", func(t *testing.T) {
		r := providerKeyRig(t, providerKeyNarrowCredentialLocal)
		ownerAtTheTerminal(t)
		bundleID := bundleFixtureFor(t, r.sm, "aurora", nil)
		value := addToken()
		out, errOut, err := executeStdin(t, value+"\n", "accounts", "add", "team-a", "--repos", "owner/repo-a", "--type", "openrouter")
		if err == nil || ExitCode(err) != ExitUserError {
			t.Fatalf("accounts add with a credential narrower than its provider: err = %v\n%s", err, errOut)
		}
		assertProjectBoundRefusal(t, err, out+errOut, value, "owner/repo-b", r.sm, bundleID)
	})
	t.Run("secrets set", func(t *testing.T) {
		sm := secretsFixture(t)
		appendConfig(t, providerKeyNarrowCredentialCloud)
		bundleID := bundleFixtureFor(t, sm, "aurora", nil)
		value := "or-not-a-real-key-1234"
		out, errOut, err := executeStdin(t, value, "secrets", "set", "team-a-api-key", "--project-wide")
		if err == nil || ExitCode(err) != ExitUserError {
			t.Fatalf("secrets set --project-wide with a credential narrower than its provider: err = %v\n%s", err, errOut)
		}
		assertProjectBoundRefusal(t, err, out+errOut, value, "acme/other", sm, bundleID)
	})
}

// assertProjectBoundRefusal is the sentence all three doors share: the two
// fields the write cannot reconcile, the repository the provider reaches and
// the credential does not, the fix, and no value on either stream and no
// version written.
func assertProjectBoundRefusal(t *testing.T, err error, shown, value, outside string, sm *gcpfake.Secrets, bundleID string) {
	t.Helper()
	for _, want := range []string{
		"providers.team-a.allow_data_to",
		"claude_accounts.team-a.allow_data_to",
		"narrow the provider's list, or widen it",
		outside,
		"nothing was written",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if strings.Contains(shown+err.Error(), value) {
		t.Errorf("the refusal echoed the value: %q", shown+err.Error())
	}
	if sm.Latest(bundleID) != nil {
		t.Errorf("the refused write left a version in %s: a refusal writes nothing", bundleID)
	}
}

// TestAProjectWideWriteIsRefusedForAnOpenProvider is the other half of the
// bound: an open provider (allow_data_to ["*"], D3670) reaches every
// policy-admitted repository, and no named credential's exact list can cover
// it, so the project-wide write is refused — and the one remedy the sentence
// offers is narrowing the provider's list, because widening the credential's
// cannot clear an open provider.
func TestAProjectWideWriteIsRefusedForAnOpenProvider(t *testing.T) {
	r := providerKeyRig(t, providerKeyOpenProviderLocal)
	bundleID := bundleFixtureFor(t, r.sm, "aurora", nil)
	value := addToken()
	out, errOut, err := executeStdin(t, value+"\n", "creds", "set", config.CredentialSecret("team-a"))
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("creds set for a credential over an open provider: err = %v\n%s", err, errOut)
	}
	for _, want := range []string{
		"providers.team-a.allow_data_to",
		"is open",
		"claude_accounts.team-a.allow_data_to",
		"narrow the provider's list",
		"nothing was written",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "widen") {
		t.Errorf("the refusal offers widening the credential's list, which cannot clear an open provider: %v", err)
	}
	if strings.Contains(out+errOut, value) {
		t.Errorf("the refusal echoed the value: %q", out+errOut)
	}
	if r.sm.Latest(bundleID) != nil {
		t.Errorf("the refused write left a version in %s: a refusal writes nothing", bundleID)
	}
}

// TestAccountsAddNamesTheProjectEntryNotTheCredentialList pins the corrected
// serving line: a provider key is served from the project's ONE entry
// (provider-key--<provider>, D3671), not one entry per repository
// claude_accounts.<name>.allow_data_to names.
func TestAccountsAddNamesTheProjectEntryNotTheCredentialList(t *testing.T) {
	r := providerKeyRig(t, providerKeyTwoReposLocal)
	bundleFixtureFor(t, r.sm, "aurora", nil)
	out, errOut := r.add(t, "team-a", "--repos", "owner/repo-a,owner/repo-b", "--type", "openrouter")
	shown := out + errOut
	if !strings.Contains(shown, "provider-key--<provider>") {
		t.Errorf("the serving line does not name the project's one entry:\n%s", shown)
	}
	for _, wrong := range []string{"for each repository", "allow_data_to names"} {
		if strings.Contains(shown, wrong) {
			t.Errorf("the serving line still says %q, the per-repository shape PK2 replaced:\n%s", wrong, shown)
		}
	}
}

// providerKeyNoAccountLocal is the narrow-credential world with no
// claude_accounts entry yet: the credential is declared, the provider reaches
// owner/repo-a and owner/repo-b, and the first `accounts add --repos
// owner/repo-a` is what would write the credential's list.
const providerKeyNoAccountLocal = addRigLocal + `  owner/repo-b: { provider: github, github_app_id: "12345", workflows: [web] }
providers:
  team-a:
    kind: anthropic-compat
    base_url: ` + providerKeyBaseURL + `
    auth: bearer
    secret: team-a-api-key
    models: ["deepseek/*"]
    allow_data_to: [owner/repo-a, owner/repo-b]
credentials:
  - { name: team-a, type: openrouter }
`

// TestAFirstTimeProjectWideAddWritesNothingBeforeItRefuses is the order the
// refusal has to land in: the edit that would declare
// claude_accounts.team-a.allow_data_to is judged on the config it would write
// and refused there — before that config reaches disk, before the token is
// asked for — so the file the command leaves is byte-identical to the file it
// read, which is what its own "nothing was written" says.
func TestAFirstTimeProjectWideAddWritesNothingBeforeItRefuses(t *testing.T) {
	r := providerKeyRig(t, providerKeyNoAccountLocal)
	if _, declared := r.addLocal(t).ClaudeAccounts["team-a"]; declared {
		t.Fatal("the fixture already declares claude_accounts.team-a: this test is about the first write")
	}
	before, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	bundleID := bundleFixtureFor(t, r.sm, "aurora", nil)
	ownerAtTheTerminal(t)
	value := addToken()
	out, errOut, err := executeStdin(t, value+"\n", "accounts", "add", "team-a", "--repos", "owner/repo-a", "--type", "openrouter")
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("a first accounts add of a credential narrower than its provider: err = %v\n%s", err, errOut)
	}
	assertProjectBoundRefusal(t, err, out+errOut, value, "owner/repo-b", r.sm, bundleID)
	after, rerr := os.ReadFile(r.cfg)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if string(after) != string(before) {
		t.Errorf("the refused accounts add changed the config file:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}
