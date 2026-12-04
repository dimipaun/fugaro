package cli

import (
	"encoding/json"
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
