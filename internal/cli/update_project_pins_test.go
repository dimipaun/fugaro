package cli

//fugaro:labels access

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const coreEntry = "bitbucket/acme/core/*"

// pinsFixture is a published node whose allow_repos names project core of the
// fixture's Bitbucket workspace, and a person route that answers its UUID.
func pinsFixture(t *testing.T, uuid string) (*managedPolicyFixture, *fakeProjects) {
	t.Helper()
	f := newManagedPolicyFixture(t, "")
	publishOK(t)
	node := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	node["allow_repos"] = []any{"github/acme/app", coreEntry}
	f.db.Set(projectpolicy.PathShared(), node)
	fake := &fakeProjects{keys: map[string]string{"bitbucket/acme/other": "CORE"}, uuids: map[string]string{"acme/core": uuid}}
	useFakeProjects(t, fake)
	return f, fake
}

func publishOK(t *testing.T) string {
	t.Helper()
	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("publish: %v\n%s", err, out)
	}
	return out
}

func TestPublishPinsProjectUUID(t *testing.T) {
	f, fake := pinsFixture(t, "{u1}")
	out := publishOK(t)
	if got := f.policyOf(t).BitbucketProjectPins; got["acme/core"] != "{u1}" {
		t.Fatalf("pins = %v\n%s", got, out)
	}
	if len(fake.asked) != 1 || strings.Join(fake.asked[0], ",") != "bitbucket/acme/other" {
		t.Errorf("asked %v, want the inventory's repository of the workspace", fake.asked)
	}
}

// A new key in a list is pinned by the publish that carries it, the secret
// lists' three-segment form included.
func TestFirstPublishOfNewKeyPins(t *testing.T) {
	pol := &projectpolicy.Policy{AllowRepos: []string{"bitbucket/acme/Core/*"}}
	lc := &localcfg.Config{WorkflowSecrets: map[string]config.ProjectSecret{"X": {AllowDataTo: []string{"acme/OPS/*", "acme/app"}}}}
	got := projectEntries(pol, lc)
	if len(got) != 2 || got["acme/core"] == nil || got["acme/ops"] == nil {
		t.Fatalf("named = %v", got)
	}
}

func TestBitbucketTokenDerivesProjectPattern(t *testing.T) {
	token, err := projectpolicy.DeriveBitbucketTokenFor(nil, map[string]config.ProjectSecret{config.BitbucketSecret: {AllowDataTo: []string{"acme/core/*"}}})
	if err != nil || token == nil || strings.Join(token.AllowRepos, ",") != coreEntry {
		t.Fatalf("derived %+v, %v", token, err)
	}
}

func TestPinNeverRederived(t *testing.T) {
	f, fake := pinsFixture(t, "{u1}")
	publishOK(t)
	fake.uuids["acme/core"] = "{u2}"
	out := publishOK(t)
	if got := f.policyOf(t).BitbucketProjectPins["acme/core"]; got != "{u1}" {
		t.Fatalf("pin = %q, want the first one", got)
	}
	if !strings.Contains(out, "another UUID") {
		t.Errorf("the moved key is not named:\n%s", out)
	}
}

func TestOrphanPinDropIsNeither(t *testing.T) {
	old := &projectpolicy.Policy{AllowRepos: []string{coreEntry}, BitbucketProjectPins: projectpolicy.ProjectPins{"Acme/Core": "{u1}", "acme/gone": "{u9}"}}
	next := &projectpolicy.Policy{AllowRepos: []string{coreEntry}}
	next.BitbucketProjectPins = keptPins(old, next, &localcfg.Config{})
	if len(next.BitbucketProjectPins) != 1 || next.BitbucketProjectPins["acme/core"] != "{u1}" {
		t.Fatalf("kept = %v", next.BitbucketProjectPins)
	}
	if got := policyPinWidening(old, next); got != nil {
		t.Errorf("loosening = %v", got)
	}
	if changed, err := unjudgedMemberChanges(old, next); err != nil || len(changed) != 0 {
		t.Errorf("unjudged = %v, %v", changed, err)
	}
}

func TestPinChangeIsLoosening(t *testing.T) {
	old := &projectpolicy.Policy{AllowRepos: []string{coreEntry}, BitbucketProjectPins: projectpolicy.ProjectPins{"acme/core": "{u1}"}}
	for name, pins := range map[string]projectpolicy.ProjectPins{"changed": {"acme/core": "{u2}"}, "removed": nil} {
		next := &projectpolicy.Policy{AllowRepos: []string{coreEntry}, BitbucketProjectPins: pins}
		if got := policyLoosening(old, next); len(got) != 1 {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestWidenedAllowListProjectUnchanged(t *testing.T) {
	for _, c := range []struct {
		old, now string
		widened  bool
	}{
		{coreEntry, coreEntry, false},
		{"bitbucket/acme/*", coreEntry, false},
		{coreEntry, "bitbucket/acme/core/app", false},
		{coreEntry, "bitbucket/acme/*", true},
		{coreEntry, "bitbucket/acme/ops/*", true},
	} {
		if got := widenedAllowList([]string{c.old}, []string{c.now}) != ""; got != c.widened {
			t.Errorf("%s -> %s: widened = %v", c.old, c.now, got)
		}
	}
}

func TestUpdateRewritesAtKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.yaml")
	body := projectConfigText(t.TempDir(), "https://x.firebaseio.com", projectProvidersYAML,
		"# retired\nexclude_repos:\n  - \"bitbucket/acme/@CORE/*\" # old\nexclude_project_uuids:\n  \"bitbucket/acme/@CORE/*\": \"{11111111-1111-1111-1111-111111111111}\"\n")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	next, err := rewriteAtKeys(&out, path)
	if err != nil || next == nil {
		t.Fatalf("rewrite: %v, %s", err, out.String())
	}
	data, err := localcfg.ReadConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "@CORE") || !strings.Contains(string(data), "# old") {
		t.Fatalf("file:\n%s", data)
	}
	const plain = "bitbucket/acme/core/*"
	if next.ExcludeProjectUUIDs[plain] != "{11111111-1111-1111-1111-111111111111}" {
		t.Fatalf("uuids = %v", next.ExcludeProjectUUIDs)
	}
	// Plain form matches the recorded UUID alone.
	if _, ok := next.Excluded("bitbucket/acme/app", "other", "{11111111-1111-1111-1111-111111111111}"); !ok {
		t.Error("not excluded by UUID")
	}
	if _, ok := next.Excluded("bitbucket/acme/app", "core", "{22222222-2222-2222-2222-222222222222}"); ok {
		t.Error("a reused key excluded")
	}
}

func TestUpdateNamesReinterpretedEntry(t *testing.T) {
	pinsFixture(t, "{u1}")
	lc, db, _, err := openProjectBudget(context.Background(), cloudOptions{}, "nothing")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	wrote, err := pinBitbucketProjects(context.Background(), &out, db, lc, "")
	if err != nil || !wrote {
		t.Fatalf("wrote = %v, %v\n%s", wrote, err, out.String())
	}
	if n := strings.Count(out.String(), coreEntry+" now names Bitbucket project core of acme"); n != 1 {
		t.Errorf("%d notices:\n%s", n, out.String())
	}
	out.Reset()
	if wrote, err := pinBitbucketProjects(context.Background(), &out, db, lc, ""); err != nil || wrote || strings.Contains(out.String(), "now names") {
		t.Errorf("a pinned entry again: %v, %v\n%s", wrote, err, out.String())
	}
}

// A pin only the secret record's rule names survives a publish from a machine
// whose config has no such entry, a coding agent's included.
func TestSecretRuleKeepsPin(t *testing.T) {
	f, _ := pinsFixture(t, "{u1}")
	publishOK(t)
	node := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	node["allow_repos"] = []any{"github/acme/app"}
	f.db.Set(projectpolicy.PathShared(), node)
	f.db.Set(creds.PathProjectSecrets(), map[string]any{"version": creds.ProjectSecretsVersion,
		"secrets": map[string]any{"tok": map[string]any{"repos": []any{"Acme/CORE/*"}, "all_repos": false}}})
	t.Setenv("CLAUDECODE", "1")
	out, _, err := execute(t, "project", "policy", "publish")
	if got := f.policyOf(t).BitbucketProjectPins["acme/core"]; got != "{u1}" {
		t.Fatalf("pin = %q\n%s\n%v", got, out, err)
	}
}

// An unreadable record keeps every pin, and dropping one is a widening.
func TestUnreadSecretRulesKeepPins(t *testing.T) {
	old := &projectpolicy.Policy{BitbucketProjectPins: projectpolicy.ProjectPins{"acme/core": "{u1}"}, SecretRulesUnread: true}
	next := &projectpolicy.Policy{}
	if got := keptPins(old, next, &localcfg.Config{}); got["acme/core"] != "{u1}" {
		t.Fatalf("kept = %v", got)
	}
	if got := policyPinWidening(old, next); len(got) != 1 {
		t.Errorf("widening = %v", got)
	}
}

// The service takes 256 names a request, repositories and pins together.
func TestAskPinsBatchesBothListsTogether(t *testing.T) {
	useFakeProjects(t, &fakeProjects{max: 256})
	var req creds.PersonProjectsRequest
	for i := range 300 {
		r := fmt.Sprintf("bitbucket/acme/r%d", i)
		req.Repositories = append(req.Repositories, r)
		req.Pins = append(req.Pins, creds.PinQuestion{Project: "acme/core", Repository: r})
	}
	if _, err := askPins(context.Background(), &localcfg.Config{}, req); err != nil {
		t.Fatal(err)
	}
}

// The step is wired into update: it names the entry and pins nothing it cannot.
func TestUpdateRunsThePinStep(t *testing.T) {
	node := currentNode()
	node["allow_repos"] = []string{"github/acme/app", coreEntry}
	newAnywhereRig(t, node)
	useFakeProjects(t, &fakeProjects{})
	out, errOut, err := execute(t, "update")
	if !strings.Contains(out, "now names Bitbucket project core of acme") || !strings.Contains(out, "acme/core is not pinned") {
		t.Fatalf("update did not run the step:\n%s\n%s\n%v", out, errOut, err)
	}
}
