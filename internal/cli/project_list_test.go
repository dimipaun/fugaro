package cli

//fugaro:labels project

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// Each verb, from a file that states no block, published end to end.
func TestProjectListVerbs(t *testing.T) {
	const a, b = "a@p.iam.gserviceaccount.com", "b@p.iam.gserviceaccount.com"
	for _, tc := range []struct {
		name, member string
		steps        [][]string
		want         string
	}{
		{"trusted add", "followup", [][]string{{"project", "trusted", "add", "1002"}}, `["1001","1002"]`},
		{"trusted set", "followup", [][]string{{"project", "trusted", "set", "1002", "1003"}}, `["1002","1003"]`},
		{"trusted rm", "followup", [][]string{{"project", "trusted", "add", "1002"}, {"project", "trusted", "rm", "1001"}}, `["1002"]`},
		{"verifiers add", "verifier_accounts", [][]string{{"project", "verifiers", "add", b}}, `["` + a + `","` + b + `"]`},
		{"verifiers set", "verifier_accounts", [][]string{{"project", "verifiers", "set", b}}, `["` + b + `"]`},
		{"binaries set", "binaries", [][]string{{"project", "binaries", "set", "new/*.png"}}, `["new/*.png"]`},
		{"binaries old names", "binaries", [][]string{{"project", "binaries", "allow", "new/*.png"}, {"project", "binaries", "deny", "old/*.png"}}, `["new/*.png"]`},
		{"settings add", "verifier_accounts", [][]string{{"settings", "add", "verifier_accounts", b}}, `["` + a + `","` + b + `"]`},
		{"settings set", "followup", [][]string{{"settings", "set", "followup.trusted", "1005", "--layer", "local"}}, `["1005"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := collectionFixture(t)
			for _, args := range tc.steps {
				if out, errOut, err := execute(t, args...); err != nil {
					t.Fatalf("%v: %v\n%s\n%s", args, err, out, errOut)
				}
			}
			publishCollections(t)
			if got := f.member(t, tc.member); !strings.Contains(got, tc.want) {
				t.Errorf("published %s = %s, want %s", tc.member, got, tc.want)
			}
		})
	}
}

// Taking the last member away reaches the node, and one can be added again.
func TestProjectListRemovesTheLastMember(t *testing.T) {
	for _, tc := range []struct{ group, member, item string }{
		{"trusted", "followup", "1001"},
		{"verifiers", "verifier_accounts", "a@p.iam.gserviceaccount.com"},
	} {
		t.Run(tc.group, func(t *testing.T) {
			f := collectionFixture(t)
			if out, errOut, err := execute(t, "project", tc.group, "rm", tc.item); err != nil {
				t.Fatalf("%v\n%s\n%s", err, out, errOut)
			}
			publishCollections(t)
			if got := f.member(t, tc.member); strings.Contains(got, tc.item) {
				t.Fatalf("still published: %s", got)
			}
			if out, errOut, err := execute(t, "project", tc.group, "add", tc.item); err != nil {
				t.Fatalf("adding it back: %v\n%s\n%s", err, out, errOut)
			}
			publishCollections(t)
			if got := f.member(t, tc.member); !strings.Contains(got, tc.item) {
				t.Errorf("not published again: %s", got)
			}
		})
	}
}

func TestProjectListLsMarksWhatThePublishChanges(t *testing.T) {
	f := collectionFixture(t)
	out, _, err := execute(t, "project", "trusted", "ls")
	if err != nil || strings.TrimSpace(out) != "1001" {
		t.Fatalf("ls = %q, %v", out, err)
	}
	silent := readFileString(t, f.cfg)
	if err := os.WriteFile(f.cfg, []byte(silent+"\nfollowup:\n  trusted:\n    - \"1002\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err = execute(t, "project", "trusted", "ls")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"1001  (not in this", "1002  (not published yet)"} {
		if !strings.Contains(out, want) {
			t.Errorf("ls does not say %q:\n%s", want, out)
		}
	}
}

// A replacement with one new member is an addition, whatever verb spells it.
func TestListReplacementMeetsTheAdditionsFence(t *testing.T) {
	f, repoFile := followupFence(t, settingsCloudFollowupNode([]string{"1", "2"}, false), "followup:\n  trusted:\n    - \"1\"\n    - \"2\"\n")
	f.appendConfig(t, "followup:\n  trusted:\n    - \"1\"\n    - \"2\"\n")
	before, localBefore := readFileString(t, repoFile), readFileString(t, os.Getenv("FUGARO_CONFIG"))
	for _, args := range [][]string{
		{"project", "trusted", "set", "1", "3"},
		{"project", "trusted", "set", "1", "3", "--repo", "acme/app"},
		{"settings", "set", "followup.trusted", "3", "--layer", "local"},
	} {
		_, _, err := execute(t, args...)
		followupFenceRefused(t, err, "followup.trusted")
	}
	if readFileString(t, repoFile) != before || readFileString(t, os.Getenv("FUGARO_CONFIG")) != localBefore {
		t.Error("a refused replacement changed a file")
	}
	// The same session may shorten the list, so the refusals above are the
	// addition's and not the file's.
	if out, _, err := execute(t, "project", "trusted", "set", "1", "--repo", "acme/app"); err != nil {
		t.Errorf("a shorter list was refused: %v\n%s", err, out)
	}
}

// The console sends a list typed in its text field as one argument.
func TestAReplacementRefusesJoinedItems(t *testing.T) {
	f := settingsCloudFixture(t)
	repoFile := settingsCheckout(t, f.dir, "acme/app", settingsRepoYAML("readonly_paths:\n  - gen/**\n  - vendor/**\n")) + "/fugaro.yaml"
	before := readFileString(t, repoFile)
	for item, want := range map[string]string{"gen/**, vendor/**, infra/**": "one argument per item", "gen/** vendor/**": "one argument per item", "": "empty item"} {
		_, _, err := execute(t, "settings", "set", "readonly_paths", "--layer", "repo", "--repo", "acme/app", "--", item)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want %q", item, err, want)
		}
	}
	if got := readFileString(t, repoFile); got != before {
		t.Errorf("a refused replacement wrote:\n%s", got)
	}
	if out, _, err := execute(t, "settings", "set", "readonly_paths", "--layer", "repo", "--repo", "acme/app", "--", "gen/*.{ts,go}"); err != nil {
		t.Errorf("a brace glob was refused: %v\n%s", err, out)
	}
}

// A merge rule is a sentence: commas and colons are not a joined list.
func TestSettingsMergeRulesKeepASentenceWhole(t *testing.T) {
	f := settingsCloudFixture(t)
	repoFile := settingsCheckout(t, f.dir, "acme/app", settingsRepoYAML("")) + "/fugaro.yaml"
	const a, b = "Docs, and only docs, may merge.", "Ask: anything else."
	if out, _, err := execute(t, "settings", "set", "merge.rules", "--layer", "repo", "--repo", "acme/app", "--", a, b); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	c, ps := config.Parse([]byte(readFileString(t, repoFile)))
	if len(ps) > 0 || c.Merge == nil || !slices.Equal(c.Merge.Rules, []string{a, b}) {
		t.Fatalf("%v:\n%s", ps, readFileString(t, repoFile))
	}
}

func TestAReplacementShowsWhatItDrops(t *testing.T) {
	f := collectionFixture(t)
	f.appendConfig(t, "verifier_accounts:\n  - a@p.iam.gserviceaccount.com\n  - b@p.iam.gserviceaccount.com\n")
	out, errOut, err := execute(t, "project", "verifiers", "set", "b@p.iam.gserviceaccount.com")
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	if !strings.Contains(out, "a@p.iam") {
		t.Errorf("the answer does not show the account it removed:\n%s", out)
	}
}

// The console asks for its tick on this member.
func TestAReplacementWithANewItemIsAWidening(t *testing.T) {
	f := settingsCloudFixture(t)
	settingsCheckout(t, f.dir, "acme/app", settingsRepoYAML("followup:\n  trusted:\n    - \"1\"\n    - \"2\"\n"))
	for item, want := range map[string]string{"3": `"widening": true`, "1": `"widening": false`} {
		out, errOut, err := execute(t, "settings", "set", "followup.trusted", item, "--layer", "repo", "--repo", "acme/app", "--dry-run", "--json")
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("%s: err = %v, want %s:\n%s\n%s", item, err, want, out, errOut)
		}
	}
}

// A block that states no list still starts an add from the published one.
func TestTrustedAddToABlockWithNoListKeepsThePublished(t *testing.T) {
	f := settingsCloudFixture(t)
	f.db.Set(projectpolicy.PathShared(), settingsCloudFollowupNode([]string{"1001"}, false))
	f.appendConfig(t, "followup:\n  allow_public: false\n")
	if out, errOut, err := execute(t, "project", "trusted", "add", "1002", "--no-apply"); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	got := readFileString(t, os.Getenv("FUGARO_CONFIG"))
	if !strings.Contains(got, "1001") || !strings.Contains(got, "1002") {
		t.Errorf("the published account was dropped:\n%s", got)
	}
}

// A removal brings back no account the file already leaves out.
func TestTrustedRmFromABlockWithNoListWritesNothing(t *testing.T) {
	f := settingsCloudFixture(t)
	f.db.Set(projectpolicy.PathShared(), settingsCloudFollowupNode([]string{"1001", "1003"}, false))
	f.appendConfig(t, "followup:\n  allow_public: false\n")
	before := readFileString(t, os.Getenv("FUGARO_CONFIG"))
	if out, errOut, err := execute(t, "project", "trusted", "rm", "1001", "--no-apply"); err != nil {
		t.Logf("%v\n%s\n%s", err, out, errOut)
	}
	if got := readFileString(t, os.Getenv("FUGARO_CONFIG")); got != before {
		t.Errorf("the removal wrote:\n%s", got)
	}
}

func TestBinariesSetNamesWhatItDrops(t *testing.T) {
	collectionFixture(t)
	if _, _, err := execute(t, "project", "binaries", "set", "a/*.png, b/*.png"); err == nil || !strings.Contains(err.Error(), "one argument per pattern") {
		t.Errorf("a joined list: err = %v", err)
	}
	out, errOut, err := execute(t, "project", "binaries", "set", "new/*.png")
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	if !strings.Contains(out, "removes old/*.png") {
		t.Errorf("the answer does not name the pattern it removed:\n%s", out)
	}
}

func TestSettingsUnique(t *testing.T) {
	if got := settingsUnique([]string{"a", "b", "a"}); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("got %v", got)
	}
}

// add writes a new entry and refuses one that exists, published or not.
func TestNamedAddRefusesAnExistingEntry(t *testing.T) {
	for _, tc := range []struct{ fresh, held []string }{
		{[]string{"rigor", "floor", "add", "startup", "l1"}, []string{"rigor", "floor", "add", "pro", "l1"}},
		{[]string{"project", "clone-url", "add", "github/acme/web", "https://github.com/acme/web.git"}, []string{"project", "clone-url", "add", "github/acme/app", "https://github.com/acme/app"}},
		{[]string{"routing", "add", "claude-*", "anthropic"}, []string{"routing", "add", "claude-*", "vertex"}},
	} {
		t.Run(strings.Join(tc.fresh[:3], " "), func(t *testing.T) {
			f := collectionFixture(t)
			if out, errOut, err := execute(t, tc.fresh...); err != nil {
				t.Fatalf("%v\n%s\n%s", err, out, errOut)
			}
			before := readFileString(t, f.cfg)
			if _, _, err := execute(t, tc.held...); err == nil || !strings.Contains(err.Error(), "already") {
				t.Errorf("err = %v, want the refusal of an entry that exists", err)
			}
			if got := readFileString(t, f.cfg); got != before {
				t.Errorf("the refused add wrote:\n%s", got)
			}
		})
	}
}

func TestImageMapVerbs(t *testing.T) {
	f := collectionFixture(t)
	n := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	n["repo_images"] = map[string]any{"github%2Facme%2Fapp": "oldimg", "github%2Facme%2Fgone": "oldimg"}
	f.db.Set(projectpolicy.PathShared(), n)

	if out, errOut, err := execute(t, "image", "map", "rm", "acme/gone"); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	out, _, err := execute(t, "image", "map", "ls")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"github/acme/app  oldimg\n", "github/acme/gone  oldimg  (not in this"} {
		if !strings.Contains(out, want) {
			t.Errorf("ls does not say %q:\n%s", want, out)
		}
	}
	if _, _, err := execute(t, "image", "map", "add", "acme/app", "base"); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("add over a mapping: err = %v, want the refusal", err)
	}
	if _, _, err := execute(t, "image", "map", "rm", "acme/gone"); err == nil {
		t.Error("a mapping that is not there was removed")
	}
	if _, _, err := execute(t, "image", "map", "rm", "acme/app"); err == nil {
		t.Error("the last mapping's removal reads as done, and the published map would stand")
	}
}

func TestListingsRefuseHTTP2Debug(t *testing.T) {
	collectionFixture(t)
	t.Setenv("GODEBUG", "http2debug=2")
	for _, args := range [][]string{{"project", "trusted", "ls"}, {"project", "verifiers", "ls"}, {"project", "binaries", "ls"}, {"image", "map", "ls"}} {
		if _, _, err := execute(t, args...); err == nil || !strings.Contains(err.Error(), "http2debug") {
			t.Errorf("%v: err = %v, want the GODEBUG refusal", args, err)
		}
	}
}
