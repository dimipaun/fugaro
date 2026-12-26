package cli

//fugaro:labels project

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gcpfake"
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

// The last trusted account is refused with the fix, never answered as absent.
func TestCollectionRemovalOfTheLastPublishedMemberSaysHow(t *testing.T) {
	collectionFixture(t)
	_, _, err := execute(t, "settings", "set", "verifier_accounts", "--remove", "a@p.iam.gserviceaccount.com")
	if err == nil || !strings.Contains(err.Error(), "[]") {
		t.Fatalf("err = %v, want the refusal naming the empty list", err)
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
