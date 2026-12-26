package cli

//fugaro:labels accounts

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agentenv"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// accountsRmBundleDoc is a bundle of entries, each with a value of its kind.
func accountsRmBundleDoc(entries ...string) []byte {
	var b strings.Builder
	for _, e := range entries {
		v := addToken()
		if _, _, ok := config.ReviewSigningKeyAccount(e); ok {
			v = strings.Repeat("ab", credsvc.ReviewSigningKeyBytes)
		}
		b.WriteString(e + ": " + v + "\n")
	}
	return []byte(b.String())
}

// accountsRmBundleNames is the bundle's own keys, as the document holds them.
func accountsRmBundleNames(t *testing.T, r *addRig, id string) []string {
	t.Helper()
	bundleOf(t, r.sm, id)
	_, root, err := bundleNodes(r.sm.Latest(id))
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for i := 0; i+1 < len(root.Content); i += 2 {
		keys = append(keys, root.Content[i].Value)
	}
	return keys
}

func accountsRmSeedBundle(t *testing.T, r *addRig, entries ...string) string {
	t.Helper()
	return bundleFixtureFor(t, r.sm, initProjectName, accountsRmBundleDoc(entries...))
}

// accountsRmSeedRun puts one live run of owner/repo-a in the registry, served
// by credential.
func accountsRmSeedRun(t *testing.T, r *addRig, id, credential string) {
	t.Helper()
	slug, err := task.Slug("github", "owner/repo-a")
	if err != nil {
		t.Fatal(err)
	}
	r.db.Set("agents", map[string]any{budget.Key(slug): map[string]any{
		id: budget.AgentEntry{Repo: "owner/repo-a", Stage: "implement", Credential: credential, StartedAt: time.Now().UnixMilli()},
	}})
}

func TestAccountsRmRemovesTheBundleEntry(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	entry, other := config.ClaudeAccountSecret("team-a"), config.ClaudeAccountSecret("team-b")
	id := accountsRmSeedBundle(t, r, entry, other)

	out := r.rm(t, "team-a")

	if got := accountsRmBundleNames(t, r, id); slices.Contains(got, entry) || !slices.Contains(got, other) {
		t.Errorf("the bundle holds %v, want %s gone and %s kept", got, entry, other)
	}
	if !strings.Contains(out, "removed "+entry+" from "+id) {
		t.Errorf("the run does not say the entry left the bundle:\n%s", out)
	}
}

func TestAccountsRmRemovesAKeyCredentialsBundleEntry(t *testing.T) {
	r := providerKeyRig(t, addRigLocal+"credentials:\n  - { name: team-a, type: anthropic }\nclaude_accounts:\n  team-a:\n    allow_data_to:\n      - owner/repo-a\n")
	r.add(t, "team-a")
	entry := config.CredentialSecret("team-a")
	other := config.ClaudeAccountSecret("team-b")
	id := accountsRmSeedBundle(t, r, entry, other)

	r.rm(t, "team-a")

	if got := accountsRmBundleNames(t, r, id); slices.Contains(got, entry) || !slices.Contains(got, other) {
		t.Errorf("the bundle holds %v, want %s gone and %s kept", got, entry, other)
	}
}

// The stated limit: an openrouter credential's entry is its provider's, and the
// provider is still declared, so the entry stays.
func TestAccountsRmKeepsTheProvidersBundleEntry(t *testing.T) {
	r := providerKeyRig(t, providerKeyLocal)
	id := bundleFixtureFor(t, r.sm, "aurora", nil)
	r.add(t, "team-a")
	entry := projectProviderEntry(t, "team-a")
	if !slices.Contains(accountsRmBundleNames(t, r, id), entry) {
		t.Fatalf("the fixture's bundle holds no %s, so this test proves nothing", entry)
	}

	r.rm(t, "team-a")

	if got := accountsRmBundleNames(t, r, id); !slices.Contains(got, entry) {
		t.Errorf("the bundle holds %v: %s, the provider's own entry, was removed", got, entry)
	}
}

// A failed config write leaves the bundle without the entry and the account
// still declared, and a re-run finishes the removal.
func TestAccountsRmRemovesTheBundleEntryFirst(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	entry, other := config.ClaudeAccountSecret("team-a"), config.ClaudeAccountSecret("team-b")
	id := accountsRmSeedBundle(t, r, entry, other)
	dir := filepath.Dir(r.cfg)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	out, _, err := executeStdin(t, "", "accounts", "rm", "team-a")
	if err == nil {
		t.Fatalf("the config write did not fail, so this test proves nothing:\n%s", out)
	}
	if got := accountsRmBundleNames(t, r, id); slices.Contains(got, entry) {
		t.Errorf("the bundle still holds %s after a failed config write: the entry did not go first", entry)
	}
	if _, ok := r.addLocal(t).ClaudeAccounts["team-a"]; !ok {
		t.Fatalf("the failed write removed the declaration anyway")
	}
	if got := r.sm.Deleted(); len(got) != 0 {
		t.Errorf("the secret was deleted behind a failed config write: %v", got)
	}

	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r.rm(t, "team-a")
	if _, ok := r.addLocal(t).ClaudeAccounts["team-a"]; ok {
		t.Errorf("the re-run did not finish the removal")
	}
}

func TestAccountsRmRefusesWhileARunIsServedByTheAccount(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	entry, other := config.ClaudeAccountSecret("team-a"), config.ClaudeAccountSecret("team-b")
	id := accountsRmSeedBundle(t, r, entry, other)
	accountsRmSeedRun(t, r, "20261217-040000-ab12", "team-a")
	before := readFileString(t, r.cfg)

	out, _, err := executeStdin(t, "", "accounts", "rm", "team-a")
	if err == nil {
		t.Fatalf("the account was removed while a live run is served by it:\n%s", out)
	}
	if !strings.Contains(err.Error(), "ab12") || !strings.Contains(err.Error(), "fugaro runs ls") {
		t.Errorf("the refusal does not name the run and fugaro runs ls: %v", err)
	}
	if len(err.Error()) > 140 {
		t.Errorf("the refusal is %d characters: %v", len(err.Error()), err)
	}
	if got := accountsRmBundleNames(t, r, id); !slices.Contains(got, entry) {
		t.Errorf("the refused removal took %s out of the bundle", entry)
	}
	if after := readFileString(t, r.cfg); after != before {
		t.Errorf("the refused removal changed the config:\n%s", after)
	}
	if got := r.sm.Deleted(); len(got) != 0 {
		t.Errorf("the refused removal deleted %v", got)
	}
}

func TestAccountsRmIgnoresARunServedByAnotherAccount(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	accountsRmSeedRun(t, r, "20261217-040000-ab12", "team-b")

	r.rm(t, "team-a")
}

// The refusal comes before the config is read: a config that cannot be read
// still gets the session's refusal, one short line for every marker and the
// longest name.
func TestAccountsRmRefusesAnAgentSessionBeforeAnyRead(t *testing.T) {
	t.Setenv("FUGARO_CONFIG", filepath.Join(t.TempDir(), "missing.yaml"))
	name := strings.Repeat("a", config.MaxClaudeAccountNameLen)
	for _, marker := range agentenv.Markers {
		t.Run(marker, func(t *testing.T) {
			t.Setenv(marker, "1")
			out, _, err := executeStdin(t, "", "accounts", "rm", name)
			if err == nil {
				t.Fatalf("a coding agent's session removed the account:\n%s", out)
			}
			if ExitCode(err) != ExitUserError {
				t.Errorf("exit %d, want a user error: %v", ExitCode(err), err)
			}
			for _, want := range []string{"agent session", "nothing read or written", "fugaro accounts rm " + name} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not say %q: %v", want, err)
				}
			}
			if n := len(err.Error()); n > 140 {
				t.Errorf("the refusal is %d characters: %v", n, err)
			}
		})
	}
}

func TestAccountsRmRefusesAnUnreadableRegistry(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	entry, other := config.ClaudeAccountSecret("team-a"), config.ClaudeAccountSecret("team-b")
	id := accountsRmSeedBundle(t, r, entry, other)
	r.db.DenyRead("agents")
	before := readFileString(t, r.cfg)

	out, _, err := executeStdin(t, "", "accounts", "rm", "team-a")
	if err == nil {
		t.Fatalf("the account was removed with the live runs unread:\n%s", out)
	}
	if !strings.Contains(err.Error(), "nothing was written") || len(err.Error()) > 140 {
		t.Errorf("the refusal is not one short line saying nothing was written: %v", err)
	}
	accountsRmAssertNothingWritten(t, r, id, entry, before)
	// The fake denies the database's root with the registry, so the publish's
	// check refused above: the registry's own refusal is asked here.
	err = accountsRmInFlight(t.Context(), r.addLocal(t), "team-a")
	if err == nil || !strings.Contains(err.Error(), "live runs unreadable") || len(err.Error()) > 140 {
		t.Errorf("an unread registry answers %v, want one short refusal", err)
	}
}

func TestAccountsRmRefusesADisabledBundle(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	entry, other := config.ClaudeAccountSecret("team-a"), config.ClaudeAccountSecret("team-b")
	id := accountsRmSeedBundle(t, r, entry, other)
	r.sm.DisableVersions(id)
	before := readFileString(t, r.cfg)

	out, _, err := executeStdin(t, "", "accounts", "rm", "team-a")
	if err == nil {
		t.Fatalf("the account was removed past a disabled bundle:\n%s", out)
	}
	if !strings.Contains(err.Error(), "DISABLED") {
		t.Errorf("the refusal does not name the disabled version: %v", err)
	}
	if after := readFileString(t, r.cfg); after != before {
		t.Errorf("the refused removal changed the config:\n%s", after)
	}
	if got := r.sm.Deleted(); len(got) != 0 {
		t.Errorf("the refused removal deleted %v", got)
	}
}

// A container read the identity may not make refuses; only a container that is
// not there carries on.
func TestAccountsRmRefusesAForbiddenBundle(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	accountsRmAnswerSecrets(t, r.cfg, http.StatusForbidden)
	before := readFileString(t, r.cfg)

	out, _, err := executeStdin(t, "", "accounts", "rm", "team-a")
	if err == nil {
		t.Fatalf("the account was removed past a bundle it may not read:\n%s", out)
	}
	if !strings.Contains(err.Error(), "bundle container") {
		t.Errorf("the refusal is not the bundle read's: %v", err)
	}
	if after := readFileString(t, r.cfg); after != before {
		t.Errorf("the refused removal changed the config:\n%s", after)
	}
}

func TestAccountsRmRefusesToEmptyTheBundle(t *testing.T) {
	r := newAddRig(t)
	name := strings.Repeat("a", config.MaxClaudeAccountNameLen)
	r.add(t, name)
	entry := config.ClaudeAccountSecret(name)
	id := accountsRmSeedBundle(t, r, entry)
	before := readFileString(t, r.cfg)

	out, _, err := executeStdin(t, "", "accounts", "rm", name)
	if err == nil {
		t.Fatalf("the removal emptied the bundle:\n%s", out)
	}
	for _, want := range []string{"last credential", "fugaro creds set"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if n := len(err.Error()); n > 140 {
		t.Errorf("the refusal is %d characters: %v", n, err)
	}
	accountsRmAssertNothingWritten(t, r, id, entry, before)
}

// A lost update on the removal names this command as the retry, not a set.
func TestAccountsRmLostUpdateNamesTheRemoval(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	accountsRmSeedBundle(t, r, config.ClaudeAccountSecret("team-a"), config.ClaudeAccountSecret("team-b"))
	restore := credsWriteBack
	t.Cleanup(func() { credsWriteBack = restore })
	credsWriteBack = func(context.Context, *bundleStore) (bundleDoc, error) {
		return bundleDoc{raw: []byte("other"), version: "99"}, nil
	}

	_, _, err := executeStdin(t, "", "accounts", "rm", "team-a")
	if err == nil {
		t.Fatal("a lost update was reported as a removal")
	}
	if !strings.Contains(err.Error(), "run `fugaro accounts rm team-a` again") || strings.Contains(err.Error(), "set the credential again") || strings.Contains(err.Error(), "fugaro creds set") {
		t.Errorf("the refusal does not name this command as the retry: %v", err)
	}
}

// Another writer lands between the read and the add: its entry is not in the
// version this removal wrote, so the retry names creds set before accounts rm.
func TestAccountsRmLostUpdateBeforeNamesTheLostCredential(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	id := accountsRmSeedBundle(t, r, config.ClaudeAccountSecret("team-a"), config.ClaudeAccountSecret("team-b"))
	r.sm.OnAddVersion = func(string) {
		r.sm.OnAddVersion = nil
		r.sm.AddVersion(id, accountsRmBundleDoc(config.ClaudeAccountSecret("team-a"), config.ClaudeAccountSecret("team-b"), config.ClaudeAccountSecret("team-c")))
	}

	_, _, err := executeStdin(t, "", "accounts", "rm", "team-a")
	if err == nil {
		t.Fatal("a write that landed before this removal's own was not refused")
	}
	for _, want := range []string{"fugaro creds set", "fugaro accounts rm team-a"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
}

func accountsRmAssertNothingWritten(t *testing.T, r *addRig, id, entry, before string) {
	t.Helper()
	if got := accountsRmBundleNames(t, r, id); !slices.Contains(got, entry) {
		t.Errorf("the refused removal took %s out of the bundle", entry)
	}
	if after := readFileString(t, r.cfg); after != before {
		t.Errorf("the refused removal changed the config:\n%s", after)
	}
	if got := r.sm.Deleted(); len(got) != 0 {
		t.Errorf("the refused removal deleted %v", got)
	}
}

func TestAccountsRmRefusesAnUnreadableBundle(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	bundleFixtureFor(t, r.sm, initProjectName, []byte("[not a bundle"))
	before := readFileString(t, r.cfg)

	out, _, err := executeStdin(t, "", "accounts", "rm", "team-a")
	if err == nil {
		t.Fatalf("the account was removed past a bundle nothing could read:\n%s", out)
	}
	if after := readFileString(t, r.cfg); after != before {
		t.Errorf("the refused removal changed the config:\n%s", after)
	}
	if got := r.sm.Deleted(); len(got) != 0 {
		t.Errorf("the refused removal deleted %v", got)
	}
}

func TestAccountsRmRefusesACallerTheRolesRefuse(t *testing.T) {
	r := newAddRigWith(t, accountsRmDeclaredLocal+"terraform:\n  launchers: ['user:op@example.com']\n  operators: ['user:boss@example.com']\n")
	entry, other := config.ClaudeAccountSecret("team-a"), config.ClaudeAccountSecret("team-b")
	id := accountsRmSeedBundle(t, r, entry, other)
	userPairAs(t, "user:op@example.com")
	before := readFileString(t, r.cfg)

	out, _, err := executeStdin(t, "", "accounts", "rm", "team-a")
	if err == nil {
		t.Fatalf("a caller who is not a project admin removed the account:\n%s", out)
	}
	if !strings.Contains(err.Error(), "project admin") {
		t.Errorf("the refusal does not name a project admin: %v", err)
	}
	if got := accountsRmBundleNames(t, r, id); !slices.Contains(got, entry) {
		t.Errorf("the refused caller took %s out of the bundle", entry)
	}
	if after := readFileString(t, r.cfg); after != before {
		t.Errorf("the refused caller changed the config:\n%s", after)
	}
	if got := r.sm.Deleted(); len(got) != 0 {
		t.Errorf("the refused caller deleted %v", got)
	}
}

func TestAccountsRmWithNoBundleEntryStillRemoves(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	other := config.ClaudeAccountSecret("team-b")
	id := accountsRmSeedBundle(t, r, other)
	seeded := r.sm.Latest(id)

	out := r.rm(t, "team-a")

	if _, ok := r.addLocal(t).ClaudeAccounts["team-a"]; ok {
		t.Errorf("claude_accounts.team-a is still declared")
	}
	if got := r.sm.Latest(id); string(got) != string(seeded) {
		t.Errorf("a bundle with no entry for the account was rewritten")
	}
	if strings.Contains(out, "from "+id) {
		t.Errorf("the run reports a bundle removal it did not make:\n%s", out)
	}
	if _, err := credsvc.ParseBundle(seeded); err != nil {
		t.Fatalf("the fixture's bundle does not load: %v", err)
	}
}

// accountsRmKeys is the account's two review-signing entries.
func accountsRmKeys(name string) []string {
	return []string{config.ReviewSigningKeySecret(name), config.ReviewSigningKeyPreviousSecret(name)}
}

func TestAccountsRmRemovesTheReviewSigningKeys(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	entry, other := config.ClaudeAccountSecret("team-a"), config.ClaudeAccountSecret("team-b")
	keys := accountsRmKeys("team-a")
	id := accountsRmSeedBundle(t, r, append([]string{entry, other}, keys...)...)
	adds := 0
	r.sm.OnAddVersion = func(string) { adds++ }

	out := r.rm(t, "team-a")

	if got := accountsRmBundleNames(t, r, id); !slices.Equal(got, []string{other}) {
		t.Errorf("the bundle holds %v, want only %s", got, other)
	}
	if adds != 1 {
		t.Errorf("the removal wrote %d versions, want one", adds)
	}
	if line := "removed " + entry + ", " + keys[0] + ", " + keys[1] + " from " + id; !strings.Contains(out, line) {
		t.Errorf("the run does not print %q:\n%s", line, out)
	}
}

// A declared account whose token is already gone still loses its keys.
func TestAccountsRmRemovesTheKeysWhenTheTokenIsGone(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	other := config.ClaudeAccountSecret("team-b")
	id := accountsRmSeedBundle(t, r, append([]string{other}, accountsRmKeys("team-a")...)...)

	r.rm(t, "team-a")

	if got := accountsRmBundleNames(t, r, id); !slices.Equal(got, []string{other}) {
		t.Errorf("the bundle holds %v, want only %s", got, other)
	}
}

func TestAccountsRmRemovesOrphanKeysOfAnUndeclaredName(t *testing.T) {
	r := newAddRig(t)
	other := config.ClaudeAccountSecret("team-b")
	keys := accountsRmKeys("team-z")
	id := accountsRmSeedBundle(t, r, append([]string{other}, keys...)...)
	before := readFileString(t, r.cfg)

	out := r.rm(t, "team-z")

	if got := accountsRmBundleNames(t, r, id); !slices.Equal(got, []string{other}) {
		t.Errorf("the bundle holds %v, want only %s", got, other)
	}
	if !strings.Contains(out, "removed "+keys[0]+", "+keys[1]+" from "+id) {
		t.Errorf("the run does not name the keys it removed:\n%s", out)
	}
	if after := readFileString(t, r.cfg); after != before {
		t.Errorf("the orphan removal changed the config:\n%s", after)
	}
	if got := r.sm.Deleted(); len(got) != 0 {
		t.Errorf("the orphan removal deleted %v", got)
	}
}

func TestAccountsRmRefusesAnUndeclaredNameWithALiveToken(t *testing.T) {
	r := newAddRig(t)
	entry, other := config.ClaudeAccountSecret("team-z"), config.ClaudeAccountSecret("team-b")
	id := accountsRmSeedBundle(t, r, append([]string{entry, other}, accountsRmKeys("team-z")...)...)
	seeded := r.sm.Latest(id)

	out, _, err := executeStdin(t, "", "accounts", "rm", "team-z")
	if err == nil {
		t.Fatalf("an undeclared name with a live token was removed:\n%s", out)
	}
	if !strings.Contains(err.Error(), "is not declared") {
		t.Errorf("the refusal does not say the name is not declared: %v", err)
	}
	if got := r.sm.Latest(id); string(got) != string(seeded) {
		t.Errorf("the refused removal rewrote the bundle")
	}
}

// The token and its keys are the whole bundle: the refusal counts the keys.
func TestAccountsRmLastCredentialCountsTheKeys(t *testing.T) {
	r := newAddRig(t)
	name := strings.Repeat("a", config.MaxClaudeAccountNameLen)
	r.add(t, name)
	entry := config.ClaudeAccountSecret(name)
	id := accountsRmSeedBundle(t, r, entry, config.ReviewSigningKeySecret(name))
	before := readFileString(t, r.cfg)

	out, _, err := executeStdin(t, "", "accounts", "rm", name)
	if err == nil {
		t.Fatalf("the removal emptied the bundle:\n%s", out)
	}
	for _, want := range []string{"signing keys", "fugaro creds set"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if n := len(err.Error()); n > 140 {
		t.Errorf("the refusal is %d characters: %v", n, err)
	}
	accountsRmAssertNothingWritten(t, r, id, entry, before)
}

// The default account's key signs every profile job's review even with no
// default token, so `accounts rm default` leaves it alone.
func TestAccountsRmKeepsTheDefaultReviewSigningKey(t *testing.T) {
	r := newAddRig(t)
	id := accountsRmSeedBundle(t, r, config.ClaudeAccountSecret("team-b"), config.ReviewSigningKeySecret(config.DefaultClaudeAccount))
	seeded := r.sm.Latest(id)

	out, _, err := executeStdin(t, "", "accounts", "rm", config.DefaultClaudeAccount)
	if err == nil {
		t.Fatalf("accounts rm default succeeded:\n%s", out)
	}
	if got := r.sm.Latest(id); string(got) != string(seeded) {
		t.Errorf("accounts rm default rewrote the bundle, so the live review-signing key may be gone")
	}
}

// A key credential of an undeclared name is a live token: its keys stay.
func TestAccountsRmKeepsTheKeysOfAnUndeclaredKeyCredential(t *testing.T) {
	r := newAddRig(t)
	id := accountsRmSeedBundle(t, r, append([]string{config.ClaudeAccountSecret("team-b"), config.CredentialSecret("team-z")}, accountsRmKeys("team-z")...)...)
	seeded := r.sm.Latest(id)

	out, _, err := executeStdin(t, "", "accounts", "rm", "team-z")
	if err == nil {
		t.Fatalf("the keys of a live key credential were removed:\n%s", out)
	}
	if got := r.sm.Latest(id); string(got) != string(seeded) {
		t.Errorf("the refused removal rewrote the bundle")
	}
}

// Orphan keys that are the whole bundle are refused in words that are true.
func TestAccountsRmOrphanKeysAloneRefused(t *testing.T) {
	r := newAddRig(t)
	keys := accountsRmKeys("team-z")
	id := accountsRmSeedBundle(t, r, keys...)
	seeded := r.sm.Latest(id)

	_, _, err := executeStdin(t, "", "accounts", "rm", "team-z")
	if err == nil || !strings.Contains(err.Error(), "only team-z's signing keys") {
		t.Fatalf("err = %v, want the orphan-only refusal", err)
	}
	if got := r.sm.Latest(id); string(got) != string(seeded) {
		t.Errorf("the refused removal rewrote the bundle")
	}
}

// A stale machine: the published policy's default is team-z, which this
// config does not declare. Its keys sign live reviews and stay.
func TestAccountsRmKeepsTheKeysThePublishedPolicyUses(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(node map[string]any)
	}{
		{"default", func(n map[string]any) { n["default_claude_account"] = "team-z" }},
		{"stage", func(n map[string]any) { n["claude_account_stages"] = map[string]any{"review": "team-z"} }},
		{"account", func(n map[string]any) {
			n["accounts"] = map[string]any{"team-z": map[string]any{"allow_repos": []string{"github/owner/repo-a"}}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newAddRig(t)
			node := addPolicyNode()
			tc.set(node)
			r.db.Set(projectpolicy.PathShared(), node)
			id := accountsRmSeedBundle(t, r, append([]string{config.ClaudeAccountSecret("team-b")}, accountsRmKeys("team-z")...)...)
			seeded := r.sm.Latest(id)

			_, _, err := executeStdin(t, "", "accounts", "rm", "team-z")
			if err == nil || !strings.Contains(err.Error(), "published policy uses team-z") {
				t.Fatalf("err = %v, want the published-use refusal", err)
			}
			if n := len(err.Error()); n > 140 {
				t.Errorf("the refusal is %d characters: %v", n, err)
			}
			if got := r.sm.Latest(id); string(got) != string(seeded) {
				t.Errorf("the refused removal rewrote the bundle")
			}
		})
	}
}

func TestAccountsRmOrphanRefusesAnUnreadPolicy(t *testing.T) {
	r := newAddRig(t)
	id := accountsRmSeedBundle(t, r, append([]string{config.ClaudeAccountSecret("team-b")}, accountsRmKeys("team-z")...)...)
	seeded := r.sm.Latest(id)
	r.db.DenyRead(projectpolicy.PathShared())

	_, _, err := executeStdin(t, "", "accounts", "rm", "team-z")
	if err == nil || !strings.Contains(err.Error(), "published policy was not read") {
		t.Fatalf("err = %v, want the unread refusal", err)
	}
	if got := r.sm.Latest(id); string(got) != string(seeded) {
		t.Errorf("the refused removal rewrote the bundle")
	}
}
