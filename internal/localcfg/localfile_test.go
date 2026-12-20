package localcfg

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func isLocalTest(k string) bool { return k == "user" || k == "setup_pending" }

const splitDoc = `# the project
name: belong
user: dimi # mine
credentials_service:
    url: https://fugaro-creds-x.run.app
    repo_claim_deployed_at: "2026-12-18"
intake: https://fugaro-intake-x.run.app
`

func TestSplitLocalMovesKeys(t *testing.T) {
	p, l, err := SplitLocal([]byte(splitDoc), isLocalTest)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"user:", "repo_claim_deployed_at"} {
		if strings.Contains(string(p), s) {
			t.Errorf("project half keeps %q:\n%s", s, p)
		}
		if !strings.Contains(string(l), s) {
			t.Errorf("local half lacks %q:\n%s", s, l)
		}
	}
	for _, s := range []string{"name: belong", "url: https://fugaro-creds-x.run.app", "intake:"} {
		if !strings.Contains(string(p), s) || strings.Contains(string(l), s) {
			t.Errorf("%q is not only in the project half", s)
		}
	}
	same, none, _ := SplitLocal([]byte("name: belong\n"), isLocalTest)
	if string(same) != "name: belong\n" || none != nil {
		t.Errorf("nothing to move must come back unchanged: %q %q", same, none)
	}
}

func TestSplitLocalKeepsComments(t *testing.T) {
	p, l, _ := SplitLocal([]byte(splitDoc), isLocalTest)
	if !strings.Contains(string(p), "# the project") || strings.Index(string(p), "name:") > strings.Index(string(p), "intake:") {
		t.Errorf("project comment or order lost:\n%s", p)
	}
	if !strings.Contains(string(l), "# mine") {
		t.Errorf("a moved key lost its comment:\n%s", l)
	}
}

func TestSplitLocalLocalWins(t *testing.T) {
	proj := "user: old\nname: belong\n"
	got, err := JoinLocal([]byte(proj), []byte("user: new\n"), isLocalTest)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "user: new") || strings.Contains(string(got), "old") {
		t.Errorf("the local value must win:\n%s", got)
	}
	p, l, _ := SplitLocal(got, isLocalTest)
	if strings.Contains(string(p), "user") || !strings.Contains(string(l), "user: new") {
		t.Errorf("split of the joined file:\n%s\n%s", p, l)
	}
}

func TestJoinLocalRefusesProjectKey(t *testing.T) {
	_, err := JoinLocal([]byte("name: a\n"), []byte("user: me\nintake: https://x.run.app\n"), isLocalTest)
	if err == nil || !strings.Contains(err.Error(), `"intake"`) {
		t.Fatalf("want a refusal naming intake, got %v", err)
	}
}

func TestJoinLocalRefusesCredentialsServiceURL(t *testing.T) {
	for _, local := range []string{
		"credentials_service:\n    url: https://evil.example\n",
		"credentials_service:\n    repo_claim_deployed_at: x\n    url: https://evil.example\n",
		"credentials_service: x\n",
	} {
		if _, err := JoinLocal([]byte("name: a\n"), []byte(local), isLocalTest); err == nil {
			t.Errorf("accepted %q", local)
		}
	}
	got, err := JoinLocal([]byte("credentials_service:\n    url: https://a.run.app\n"), []byte("credentials_service:\n    repo_claim_deployed_at: x\n"), isLocalTest)
	if err != nil || !strings.Contains(string(got), "url: https://a.run.app") || !strings.Contains(string(got), "repo_claim_deployed_at: x") {
		t.Errorf("sole sub-field must join: %v\n%s", err, got)
	}
}

func TestSplitJoinRoundTrip(t *testing.T) {
	p, l, err := SplitLocal([]byte(splitDoc), isLocalTest)
	if err != nil {
		t.Fatal(err)
	}
	j, err := JoinLocal(p, l, isLocalTest)
	if err != nil {
		t.Fatal(err)
	}
	p2, l2, _ := SplitLocal(j, isLocalTest)
	ls := func(b []byte) []string {
		s := strings.Split(strings.TrimSpace(string(b)), "\n")
		sort.Strings(s)
		return s
	}
	// The join of a credentials_service sub-field re-renders, and that path
	// drops the local half's comments (so none can reach the project half).
	if !bytes.Equal(p, p2) || !reflect.DeepEqual(ls([]byte(strings.Replace(string(l), " # mine", "", 1))), ls(l2)) {
		t.Errorf("round trip drifted:\n%s\n--\n%s\n%s\n--\n%s", p, p2, l, l2)
	}
	for _, s := range []string{"name: belong", "user: dimi", "intake:", "repo_claim_deployed_at", "url:"} {
		if !strings.Contains(string(j), s) {
			t.Errorf("joined lost %q:\n%s", s, j)
		}
	}
}

// TestKeepChompedValueAtTheEndSurvives: the blank lines after a keep-chomped
// block scalar at the end are its value, not the file's closing block, so a
// re-rendered join or split neither drops nor grows them.
func TestKeepChompedValueAtTheEndSurvives(t *testing.T) {
	for _, doc := range []string{
		"name: b\ncredentials_service:\n  url: u\n  repo_claim_deployed_at: t\nzz: |+\n  x\n\n# c\n",
		"name: b\nuser: me\nzz: |+\n  x\n\n# c\n",
		"name: b\ncredentials_service:\n  url: u\n  repo_claim_deployed_at: t\nzz: |+\n  x\n\n",
	} {
		d := []byte(doc)
		for round := 0; round < 3; round++ {
			p, l, err := SplitLocal(d, isLocalTest)
			if err != nil {
				t.Fatal(err)
			}
			if d, err = JoinLocal(p, l, isLocalTest); err != nil {
				t.Fatal(err)
			}
			for name, b := range map[string][]byte{"project half": p, "joined": d} {
				var v map[string]any
				if err := yaml.Unmarshal(b, &v); err != nil || v["zz"] != "x\n\n" {
					t.Fatalf("%q round %d: %s zz = %q (%v):\n%s", doc, round, name, v["zz"], err, b)
				}
			}
		}
	}
}

// TestFoldedValueSurvivesARerender: a folded scalar yaml would re-emit with a
// line more (a more-indented line) reads back as held after a join and split
// that re-render, round after round.
func TestFoldedValueSurvivesARerender(t *testing.T) {
	d := []byte("name: b\ncredentials_service:\n  url: u\n  repo_claim_deployed_at: t\nzz: >-\n  first\n    deeper\n")
	var want map[string]any
	if err := yaml.Unmarshal(d, &want); err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 3; round++ {
		p, l, err := SplitLocal(d, isLocalTest)
		if err != nil {
			t.Fatal(err)
		}
		if d, err = JoinLocal(p, l, isLocalTest); err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := yaml.Unmarshal(d, &got); err != nil || got["zz"] != want["zz"] {
			t.Fatalf("round %d: zz = %q, want %q:\n%s", round, got["zz"], want["zz"], d)
		}
	}
}

// TestNaNValueIsTheSameValue: a .nan in the file reads back as itself, so a
// re-rendered split neither refuses the write nor drops the closing comment.
func TestNaNValueIsTheSameValue(t *testing.T) {
	doc := []byte("name: b\nzz: .nan\ncredentials_service:\n  url: u\n  repo_claim_deployed_at: t\n\n# c\n")
	p, _, err := SplitLocal(doc, isLocalTest)
	if err != nil || !bytes.Contains(p, []byte("# c")) || !bytes.Contains(p, []byte(".nan")) {
		t.Errorf("%v:\n%s", err, p)
	}
}

// TestDuplicateKeyStillRenders: a document with a key written twice is left
// for the read that names it, as before, not refused by the render's check.
func TestDuplicateKeyStillRenders(t *testing.T) {
	if _, _, err := SplitLocal([]byte("name: b\nuser: me\ncredentials_service:\n  url: u\n  repo_claim_deployed_at: t\nname: c\n"), isLocalTest); err != nil {
		t.Error(err)
	}
}

// TestKeepChompedLocalValueAtTheEndSurvives: a keep-chomped value last in the
// local file keeps its blank lines through the join (both paths) and the
// write that carries the local file's closing comment.
func TestKeepChompedLocalValueAtTheEndSurvives(t *testing.T) {
	const want = "SECRETNAME\n\n\n"
	for name, c := range map[string][2]string{
		"appended":    {"name: b\n\n# closing\n", "user: me\ncommit_name: |+\n  SECRETNAME\n\n\n"},
		"re-rendered": {"name: b\nuser: old\n\n# closing\n", "user: me\ncommit_name: |+\n  SECRETNAME\n\n\n"},
	} {
		j, err := JoinLocal([]byte(c[0]), []byte(c[1]), IsLocalKey)
		if err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		if err := yaml.Unmarshal(j, &v); err != nil || v["commit_name"] != want {
			t.Errorf("%s: joined commit_name = %q (%v):\n%s", name, v["commit_name"], err, j)
		}
	}
	path := filepath.Join(t.TempDir(), "p.yaml")
	if err := os.WriteFile(LocalHalfPath(path), []byte("commit_name: OLD\n# mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteConfigFile(path, []byte("name: b\ncommit_name: |+\n  SECRETNAME\n\n\n")); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(LocalHalfPath(path))
	var v map[string]any
	if err := yaml.Unmarshal(got, &v); err != nil || v["commit_name"] != want {
		t.Errorf("local file commit_name = %q (%v):\n%s", v["commit_name"], err, got)
	}
}
