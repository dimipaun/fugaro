package cli

//fugaro:labels project

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// collectionFixture is a machine that is current with the published node and
// whose file states none of the node's blocks.
func collectionFixture(t *testing.T) *managedPolicyFixture {
	t.Helper()
	f := newPolicyFixture(t, "", true)
	fakeTerminal(t)
	publishCollections(t)
	n := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	n["followup"] = map[string]any{"trusted": []any{"1001"}, "allow_public": false}
	n["verifier_accounts"] = []any{"a@p.iam.gserviceaccount.com"}
	n["binaries"] = map[string]any{"allow": []any{"old/*.png"}, "max_bytes": 2000}
	n["review_floor"] = map[string]any{"pro": []any{"l2"}}
	n["clone_urls"] = map[string]any{"github%2Facme%2Fapp": "https://github.com/acme/app.git"}
	n["image_catalog"] = map[string]any{"entries": []any{map[string]any{
		"name": "oldimg", "tags": []any{"x"}, "source": map[string]any{"kind": "inline", "inline": "FROM scratch\n"}}}}
	f.db.Set(projectpolicy.PathShared(), n)
	publishCollections(t)
	return f
}

func publishCollections(t *testing.T) {
	t.Helper()
	if out, errOut, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("publish: %v\n%s\n%s", err, out, errOut)
	}
}

func (f *managedPolicyFixture) member(t *testing.T, key string) string {
	t.Helper()
	b, err := json.Marshal(f.db.Value(projectpolicy.PathShared()).(map[string]any)[key])
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A write of one entry from a file that states no block keeps the published
// entries it does not name.
func TestCollectionWriteKeepsThePublishedEntries(t *testing.T) {
	df := filepath.Join(t.TempDir(), "Dockerfile")
	if err := os.WriteFile(df, []byte("FROM scratch\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		member string
		args   []string
		want   []string
	}{
		{"followup", []string{"settings", "set", "followup.trusted", "--add", "1002", "--layer", "local"}, []string{"1001", "1002"}},
		{"verifier_accounts", []string{"settings", "set", "verifier_accounts", "--add", "b@p.iam.gserviceaccount.com"}, []string{"a@p", "b@p"}},
		{"binaries", []string{"project", "binaries", "allow", "new/*.png"}, []string{"old/*.png", "new/*.png", "2000"}},
		{"binaries", []string{"project", "binaries", "max-bytes", "1000"}, []string{"old/*.png", "1000"}},
		{"review_floor", []string{"rigor", "floor", "set", "startup", "l1"}, []string{`"pro":["l2"]`, `"startup":["l1"]`}},
		{"clone_urls", []string{"project", "clone-url", "set", "bitbucket/acme/other", "https://bitbucket.org/acme/other.git"}, []string{"acme/app.git", "acme/other.git"}},
		{"image_catalog", []string{"image", "add", "newimg", "--tags", "redis", "--inline", df, "--no-apply"}, []string{"oldimg", "newimg"}},
	} {
		t.Run(strings.Join(tc.args[:3], " "), func(t *testing.T) {
			f := collectionFixture(t)
			if out, errOut, err := execute(t, tc.args...); err != nil {
				t.Fatalf("%v\n%s\n%s", err, out, errOut)
			}
			publishCollections(t)
			got := f.member(t, tc.member)
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("published %s = %s, want %s in it", tc.member, got, want)
				}
			}
		})
	}
}

// `image add` with no local catalog keeps the published leak-scan allowances
// (#7007).
func TestImageAddKeepsThePublishedAllowances(t *testing.T) {
	df := filepath.Join(t.TempDir(), "Dockerfile")
	if err := os.WriteFile(df, []byte("FROM scratch\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := collectionFixture(t)
	n := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	n["image_scan_allow"] = []any{map[string]any{"rule": "private-key", "path": "usr/share/sample", "entry": "oldimg"}}
	f.db.Set(projectpolicy.PathShared(), n)
	publishCollections(t)
	if out, errOut, err := execute(t, "image", "add", "newimg", "--tags", "redis", "--inline", df, "--no-apply"); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	publishCollections(t)
	if got := f.member(t, "image_scan_allow"); !strings.Contains(got, "usr/share/sample") {
		t.Errorf("published image_scan_allow = %s", got)
	}
}

// A removal from a file that states no block reaches the published entry.
func TestCollectionRemovalReachesThePublishedEntry(t *testing.T) {
	for _, tc := range []struct {
		member, gone string
		args         []string
	}{
		{"review_floor", "pro", []string{"rigor", "floor", "unset", "pro"}},
		{"binaries", "old/*.png", []string{"project", "binaries", "deny", "old/*.png"}},
	} {
		t.Run(tc.member, func(t *testing.T) {
			f := collectionFixture(t)
			if out, errOut, err := execute(t, tc.args...); err != nil {
				t.Fatalf("%v\n%s\n%s", err, out, errOut)
			}
			publishCollections(t)
			if got := f.member(t, tc.member); strings.Contains(got, tc.gone) {
				t.Errorf("published %s = %s, want %s gone", tc.member, got, tc.gone)
			}
		})
	}
}

// An edit made without the published block would drop its entries.
func TestCollectionWriteRefusesAnUnreadablePolicy(t *testing.T) {
	f := collectionFixture(t)
	before := readFileString(t, f.cfg)
	f.db.DenyRead(projectpolicy.PathShared())
	if _, _, err := execute(t, "rigor", "floor", "set", "startup", "l1"); err == nil {
		t.Fatal("the write went ahead without the published floor")
	}
	if got := readFileString(t, f.cfg); got != before {
		t.Errorf("the file changed under a refused write:\n%s", got)
	}
}

const collectionRouted = `providers:
  openrouter:
    kind: anthropic-compat
    base_url: https://openrouter.ai/api
    auth: bearer
    secret: openrouter-api-key
    models:
      - deepseek/deepseek-v4-flash
      - deepseek/deepseek-v4-pro
model_routing:
  - match: claude-*
    chain:
      - kind: anthropic
  - match: deepseek/deepseek-v4-pro
    chain:
      - kind: provider
        provider: openrouter
`

func TestModelsRmTakesTheRoutingEntry(t *testing.T) {
	_, path := modelsWriteHomeWith(t, collectionRouted)
	if out, errOut, err := execute(t, "models", "rm", "deepseek/deepseek-v4-pro", "--no-apply"); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	got := readFileString(t, path)
	if strings.Contains(got, "deepseek-v4-pro") || !strings.Contains(got, "claude-*") {
		t.Errorf("want only the model's own entry gone:\n%s", got)
	}
}

// Routes and prices are read from the file after the write: the fixture's own
// publish cannot put them on the node.
func TestCollectionWriteCarriesThePublishedRoutesAndPrices(t *testing.T) {
	f := collectionFixture(t)
	n := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	n["model_prices"] = map[string]any{"vendor%2Fold": map[string]any{"input_per_m": 1.5, "output_per_m": 2.0, "cache_read": 0.25}}
	n["model_routing"] = map[string]any{"entries": []any{
		map[string]any{"match": "claude-*", "chain": []any{map[string]any{"kind": "anthropic", "admit": []any{"github/acme/app"}}}},
	}}
	f.db.Set(projectpolicy.PathShared(), n)

	_, _, _ = execute(t, "models", "price", "set", "vendor/new", "--input-per-m", "1", "--output-per-m", "2")
	got := readFileString(t, f.cfg)
	for _, want := range []string{"vendor/old", "1.5", "cache_read: 0.25", "vendor/new"} {
		if !strings.Contains(got, want) {
			t.Errorf("model_prices lost %q:\n%s", want, got)
		}
	}
	if out, errOut, err := execute(t, "routing", "set", "claude-opus-5-6", "anthropic"); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	got = readFileString(t, f.cfg)
	if !strings.Contains(got, "match: claude-*") || !strings.Contains(got, "match: claude-opus-5-6") || strings.Contains(got, "admit:") {
		t.Errorf("want both routes and no admit list:\n%s", got)
	}
}

// dbWrites counts the database calls that are not reads.
func dbWrites(reqs []gcpfake.Request) int {
	n := 0
	for _, r := range reqs {
		if r.Method != http.MethodGet {
			n++
		}
	}
	return n
}

// A chain of the owner's own is not what `models add` wrote.
func TestModelsRmKeepsAHandWrittenChain(t *testing.T) {
	own := strings.Replace(collectionRouted, "        provider: openrouter\n", "        provider: openrouter\n      - kind: vertex\n", 1)
	_, path := modelsWriteHomeWith(t, own)
	if out, errOut, err := execute(t, "models", "rm", "deepseek/deepseek-v4-pro", "--no-apply"); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	if got := readFileString(t, path); !strings.Contains(got, "match: deepseek/deepseek-v4-pro") {
		t.Errorf("the owner's chain was removed:\n%s", got)
	}
}

// A table that names a published pool stays editable once the file states it.
func TestRoutingEditsWithAPublishedPool(t *testing.T) {
	f := collectionFixture(t)
	n := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	n["craft_credentials"] = []any{map[string]any{"name": "team-a", "type": "claude-oauth"}}
	n["craft_pools"] = []any{map[string]any{"name": "team", "members": []any{"team-a"}, "legacy_open": true}}
	n["model_routing"] = map[string]any{"entries": []any{
		map[string]any{"match": "claude-*", "chain": []any{map[string]any{"kind": "pool", "pool": "team"}}},
	}}
	f.db.Set(projectpolicy.PathShared(), n)
	for _, args := range [][]string{
		{"routing", "set", "claude-opus-5-6", "anthropic"},
		{"routing", "set", "claude-sonnet-5-6", "anthropic"},
		{"routing", "rm", "claude-opus-5-6"},
	} {
		if out, errOut, err := execute(t, args...); err != nil {
			t.Fatalf("%v: %v\n%s\n%s", args, err, out, errOut)
		}
	}
	if got := readFileString(t, f.cfg); !strings.Contains(got, "pool: team") || strings.Contains(got, "claude-opus-5-6") {
		t.Errorf("want the pool's entry kept and the removed one gone:\n%s", got)
	}
}

// The published prices stand for a silent file, and removing the last one
// reaches the node and is not undone by the next price.
func TestModelPricesRemovalIsPublished(t *testing.T) {
	f := collectionFixture(t)
	n := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	n["model_prices"] = map[string]any{"vendor%2Fold": map[string]any{"input_per_m": 1.5, "output_per_m": 2.0}}
	f.db.Set(projectpolicy.PathShared(), n)
	publishCollections(t)
	if got := f.member(t, "model_prices"); !strings.Contains(got, "old") {
		t.Fatalf("a publish from a silent file dropped the prices: %s", got)
	}
	if out, errOut, err := execute(t, "models", "rm", "vendor/old"); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	if got := f.member(t, "model_prices"); strings.Contains(got, "old") {
		t.Fatalf("the removed price is still published: %s", got)
	}
	_, _, _ = execute(t, "models", "price", "set", "vendor/new", "--input-per-m", "1", "--output-per-m", "2")
	if got := readFileString(t, f.cfg); strings.Contains(got, "vendor/old") || !strings.Contains(got, "vendor/new") {
		t.Errorf("want only the new price:\n%s", got)
	}
}

func TestModelsRmReachesThePublishedAllowList(t *testing.T) {
	f := collectionFixture(t)
	n := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	n["budget"].(map[string]any)["allowed_models"] = []any{"claude-opus-5-6", "vendor/old"}
	f.db.Set(projectpolicy.PathShared(), n)
	f.blockBudget(t)
	if out, errOut, err := execute(t, "models", "rm", "vendor/old", "--no-apply"); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	if got := readFileString(t, f.cfg); !strings.Contains(got, "- claude-opus-5-6") || strings.Contains(got, "vendor/old") {
		t.Errorf("want the list without the model:\n%s", got)
	}
}

// blockBudget rewrites the fixture's inline budget, a shape no edit splices
// into, as the block a real file carries.
func (f *managedPolicyFixture) blockBudget(t *testing.T) {
	t.Helper()
	cfg := readFileString(t, f.cfg)
	line := regexp.MustCompile(`(?m)^budget: \{.*\}$`).FindString(cfg)
	var budget map[string]map[string]any
	if err := yaml.Unmarshal([]byte(line), &budget); err != nil || line == "" {
		t.Fatalf("the fixture's budget is no one-line block (%v):\n%s", err, cfg)
	}
	block, err := yaml.Marshal(budget)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.cfg, []byte(strings.Replace(cfg, line, string(block), 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A model command whose own allow-list step has nothing to do still keeps the
// published list: a publish of a file with none allows every model.
func TestModelCommandsKeepThePublishedAllowList(t *testing.T) {
	for _, args := range [][]string{
		{"models", "add", "deepseek/deepseek-v4-pro"},
		{"models", "rm", "vendor/old"},
		{"models", "price", "set", "vendor/old", "--input-per-m", "3"},
	} {
		t.Run(strings.Join(args[:2], " "), func(t *testing.T) {
			f := collectionFixture(t)
			n := f.db.Value(projectpolicy.PathShared()).(map[string]any)
			n["budget"].(map[string]any)["allowed_models"] = []any{"claude-opus-5-6", "deepseek/deepseek-v4-pro"}
			n["model_prices"] = map[string]any{"vendor%2Fold": map[string]any{"input_per_m": 1.5, "output_per_m": 2.0}}
			f.db.Set(projectpolicy.PathShared(), n)
			f.blockBudget(t)
			out, errOut, err := execute(t, args...)
			if err != nil {
				t.Logf("%v\n%s\n%s", err, out, errOut)
			}
			if file := readFileString(t, f.cfg); !strings.Contains(file, "- claude-opus-5-6") {
				t.Errorf("the file does not carry the published list:\n%s", file)
			}
			publishCollections(t)
			got := f.member(t, "budget")
			if !strings.Contains(got, "claude-opus-5-6") || !strings.Contains(got, "deepseek-v4-pro") {
				t.Errorf("published budget = %s, want both models still allowed", got)
			}
			if strings.Contains(out, "allowed_models is not set") {
				t.Errorf("the answer says no list is set:\n%s", out)
			}
		})
	}
}

// Another writer of the whole file keeps a removal that has not been published.
func TestAnEmptiedBlockSurvivesAnotherWriter(t *testing.T) {
	f := collectionFixture(t)
	n := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	n["model_prices"] = map[string]any{"vendor%2Fold": map[string]any{"input_per_m": 1.5, "output_per_m": 2.0}}
	f.db.Set(projectpolicy.PathShared(), n)
	df := filepath.Join(t.TempDir(), "Dockerfile")
	if err := os.WriteFile(df, []byte("FROM scratch\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"models", "rm", "vendor/old", "--no-apply"},
		{"rigor", "floor", "unset", "pro"},
		{"image", "add", "newimg", "--tags", "redis", "--inline", df, "--no-apply"},
	} {
		if out, errOut, err := execute(t, args...); err != nil {
			t.Fatalf("%v: %v\n%s\n%s", args, err, out, errOut)
		}
	}
	publishCollections(t)
	if got := f.member(t, "model_prices"); strings.Contains(got, "old") {
		t.Errorf("the removed price came back: %s", got)
	}
	if got := f.member(t, "review_floor"); strings.Contains(got, "pro") {
		t.Errorf("the removed floor came back: %s", got)
	}
}

// A silent file agrees with the node: a row here is one no publish settles.
func TestASilentAllowListIsNoDrift(t *testing.T) {
	lc := &localcfg.Config{Budget: &localcfg.Budget{}}
	p := &projectpolicy.Policy{Budget: projectpolicy.Budget{AllowedModels: []string{"claude-opus-5-6"}}}
	for _, d := range policyConfigDrift(lc, p, nil) {
		if d.Member == "budget.allowed_models" {
			t.Errorf("drift = %+v, want no row for the list", d)
		}
	}
}

// Any publish from a file with no list keeps the published one; only the flag
// drops it, and never in a coding agent's session.
func TestPublishKeepsTheAllowListUntilItIsRemoved(t *testing.T) {
	f := collectionFixture(t)
	n := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	n["budget"].(map[string]any)["allowed_models"] = []any{"claude-opus-5-6"}
	f.db.Set(projectpolicy.PathShared(), n)

	publishCollections(t)
	if got := f.member(t, "budget"); !strings.Contains(got, "claude-opus-5-6") {
		t.Fatalf("a publish from a silent file dropped the list: %s", got)
	}

	t.Run("agent session", func(t *testing.T) {
		t.Setenv("CLAUDECODE", "1")
		if out, _, err := execute(t, "project", "policy", "publish", "--remove-allowed-models"); err == nil || !strings.Contains(err.Error(), "budget.allowed_models") {
			t.Errorf("err = %v, want the refusal of a wider list\n%s", err, out)
		}
		if got := f.member(t, "budget"); !strings.Contains(got, "claude-opus-5-6") {
			t.Fatalf("a coding agent's session dropped the list: %s", got)
		}
	})

	out, errOut, err := execute(t, "project", "policy", "publish", "--remove-allowed-models")
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	if !strings.Contains(out, "claude-opus-5-6") {
		t.Errorf("the diff does not show the list it dropped:\n%s", out)
	}
	if got := f.member(t, "budget"); strings.Contains(got, "allowed_models") {
		t.Errorf("the flag kept the list: %s", got)
	}
}

func TestRemoveAllowedModelsRefusesAFileThatStatesAList(t *testing.T) {
	f := collectionFixture(t)
	f.blockBudget(t)
	if out, errOut, err := execute(t, "settings", "set", "budget.allowed_models", "claude-opus-5-6", "--layer", "local", "--no-apply"); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	if _, _, err := execute(t, "project", "policy", "publish", "--remove-allowed-models"); err == nil || !strings.Contains(err.Error(), "unset it first") {
		t.Errorf("err = %v, want the refusal", err)
	}
	out, errOut, err := execute(t, "settings", "unset", "budget.allowed_models", "--layer", "local", "--no-apply")
	if err != nil || !strings.Contains(out, "--remove-allowed-models") {
		t.Errorf("err = %v, want the line that says how the published list goes:\n%s\n%s", err, out, errOut)
	}
}
