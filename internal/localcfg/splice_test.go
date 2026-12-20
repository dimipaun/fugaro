package localcfg

import (
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/yamledit"
	"gopkg.in/yaml.v3"
)

// decodeAny is a document's value, an empty document reading as an empty map.
func decodeAny(t *testing.T, doc []byte) map[string]any {
	t.Helper()
	var v map[string]any
	if err := yaml.Unmarshal(doc, &v); err != nil {
		t.Fatalf("does not read back as YAML: %v\n%s", err, doc)
	}
	if v == nil {
		v = map[string]any{}
	}
	return v
}

// checkNoOpWrite reads the config at p through the seam and writes it back,
// and holds what the write must keep: the joined document means the same, the
// project file holds no local key, and the local half holds every local key.
func checkNoOpWrite(t *testing.T, p string) {
	t.Helper()
	before, err := ReadConfigFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteConfigFile(p, before); err != nil {
		t.Fatal(err)
	}
	after, err := ReadConfigFile(p)
	if err != nil {
		t.Fatal(err)
	}
	want, got := decodeAny(t, before), decodeAny(t, after)
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("a no-op write changed the document:\nwant %v\ngot  %v\nproject file:\n%s", want, got, readFile(t, p))
	}
	project := decodeAny(t, []byte(readFile(t, p)))
	for k := range project {
		if IsLocalKey(k) {
			t.Errorf("the project file holds the local key %s:\n%s", k, readFile(t, p))
		}
	}
	var local map[string]any
	if b, err := os.ReadFile(localPathOf(p)); err == nil {
		local = decodeAny(t, b)
	}
	for k, v := range want {
		if IsLocalKey(k) && !reflect.DeepEqual(local[k], v) {
			t.Errorf("the local half lost %s: %v", k, local)
		}
	}
}

// The splices' review cases: each was a no-op read and write that moved a
// local key's text into the project file, joined it to a project value, or
// deleted the local half.
func TestSpliceNoOpWriteKeepsTheDocument(t *testing.T) {
	for name, tc := range map[string]struct{ project, local, marker string }{
		"a local block scalar ending in a #-line": {
			project: cfgBase + "name2: |\n  kept\n" + "layer_generation: >-\n  q:z\n  #notc\n", marker: "notc"},
		"a local block scalar starting with a #-line": {
			project: cfgBase + "layer_generation: >-\n  #notc\n  q:z\n", marker: "notc"},
		"a line separator inside a comment": {
			project: cfgBase + "build: x # a\u2028\nrepos: {}\n", local: "user: me@example.com\n", marker: "me@example.com"},
		"a lone carriage return": {
			project: cfgBase + "build: x # a\rrepos: {}\n", local: "user: me@example.com\n", marker: "me@example.com"},
		"a document end marker": {
			project: cfgBase + "...\n", local: "user: me@example.com\n", marker: "me@example.com"},
		"an indented root": {
			project: "  version: 1\n  name: aurora\n", local: "user: me@example.com\n", marker: "me@example.com"},
		"a project quoted value with a #-continuation above a local key": {
			project: cfgBase + "build: \"x\n# keep\"\nuser: me@example.com\n", marker: "me@example.com"},
		"a multi-line local value in an old file": {
			project: cfgBase + "user: \"me\n  at-example\"\nbuild: x\n", marker: "at-example"},
	} {
		t.Run(name, func(t *testing.T) {
			p := cfgDir(t, tc.project, tc.local)
			checkNoOpWrite(t, p)
			if strings.Contains(readFile(t, p), tc.marker) {
				t.Errorf("the project file holds the local value %q:\n%s", tc.marker, readFile(t, p))
			}
		})
	}
}

var (
	fuzzProjectKeys = []string{"version", "name", "gcp_project", "region", "runs_bucket", "build", "repos", "budget", "pause", "model_routing", "intake"}
	fuzzLocalKeys   = []string{"user", "commit_name", "commit_email", "endpoints", "layer_generation", "policy_generation", "setup_pending", "update_check"}
)

// fuzzValue is a YAML value at indent ind with fake words: scalars, quoted and
// block scalars that carry #-lines and colons, nested maps and lists, each
// optionally followed by a comment line.
func fuzzValue(r *rand.Rand, ind int, depth int) string {
	pad := strings.Repeat(" ", ind+2)
	word := func() string { return []string{"a", "b:c", "#x", "q z", "1", "true", "-d"}[r.Intn(7)] }
	switch k := r.Intn(8); {
	case k == 0 || depth > 2:
		return " " + []string{"x", "\"q # z\"", "'a: b'", "12", "{a: 1}", "[a, b]"}[r.Intn(6)] + "\n"
	case k == 1:
		return " \"" + word() + "\n" + pad + word() + "\"\n"
	case k == 2:
		out := " " + []string{"|", ">-", "|+", ">"}[r.Intn(4)] + "\n"
		for n := 1 + r.Intn(3); n > 0; n-- {
			out += pad + word() + "\n"
		}
		return out
	case k == 3:
		out := "\n"
		for n := 1 + r.Intn(3); n > 0; n-- {
			out += pad + "- " + strings.TrimSpace(word()+"x") + "\n"
		}
		return out
	default:
		out := "\n"
		for n := 1 + r.Intn(3); n > 0; n-- {
			out += pad + fmt.Sprintf("k%d:", n) + fuzzValue(r, ind+2, depth+1)
			if r.Intn(4) == 0 {
				out += pad + "# note\n"
			}
		}
		return out
	}
}

func fuzzDoc(r *rand.Rand, keys []string) string {
	var b strings.Builder
	for _, k := range keys {
		if r.Intn(4) == 0 {
			b.WriteString([]string{"# c\n", "\n", "  # indented\n"}[r.Intn(3)])
		}
		b.WriteString(k + ":" + fuzzValue(r, 0, 0))
	}
	if r.Intn(5) == 0 {
		b.WriteString([]string{"# tail\n", "...\n"}[r.Intn(2)])
	}
	return b.String()
}

// TestSpliceSeededFuzz reads and writes back, through the seam's join and
// split (ReadConfigFile's and WriteConfigFile's own halves, in memory), generated
// documents whose keys are the config's own names split between the two files,
// and holds every no-op write to what checkNoOpWrite holds. The seed is fixed so
// a failure repeats.
func TestSpliceSeededFuzz(t *testing.T) {
	r := rand.New(rand.NewSource(4483))
	var project, localDoc string
	defer func() {
		if t.Failed() {
			t.Logf("--- project\n%s--- local\n%s", project, localDoc)
		}
	}()
	ran := 0
	for i := 0; i < 2500; i++ {
		var proj, inline, local []string
		for _, k := range fuzzProjectKeys {
			if r.Intn(2) == 0 {
				proj = append(proj, k)
			}
		}
		for _, k := range fuzzLocalKeys {
			switch r.Intn(3) {
			case 0:
				inline = append(inline, k)
			case 1:
				local = append(local, k)
			}
		}
		all := append(append([]string{}, proj...), inline...)
		r.Shuffle(len(all), func(a, b int) { all[a], all[b] = all[b], all[a] })
		project, localDoc = fuzzDoc(r, all), fuzzDoc(r, local)
		var probe any
		if yaml.Unmarshal([]byte(project), &probe) != nil || yaml.Unmarshal([]byte(localDoc), &probe) != nil {
			continue
		}
		if !noOpSplitHolds(t, []byte(project), []byte(localDoc)) {
			return
		}
		ran++
	}
	if ran < 1000 {
		t.Fatalf("only %d of the generated documents parsed: the generator no longer measures the splice", ran)
	}
}

// noOpSplitHolds is checkNoOpWrite's three properties over the join and the
// split alone: the bytes ReadConfigFile and WriteConfigFile move, with no file.
func noOpSplitHolds(t *testing.T, project, local []byte) bool {
	t.Helper()
	joined, err := JoinLocal(project, local, IsLocalKey)
	if err != nil {
		return true // the local half names a project key: a refusal, not a write
	}
	p2, l2, err := SplitLocal(joined, IsLocalKey)
	if err != nil {
		t.Errorf("the split refused its own join: %v", err)
		return false
	}
	again, err := JoinLocal(p2, l2, IsLocalKey)
	if err != nil {
		t.Errorf("the join refused its own split: %v", err)
		return false
	}
	want, got := decodeAny(t, joined), decodeAny(t, again)
	if !reflect.DeepEqual(want, got) {
		t.Errorf("a no-op write changed the document:\nwant %v\ngot  %v\nproject half:\n%s", want, got, p2)
		return false
	}
	for k := range decodeAny(t, p2) {
		if IsLocalKey(k) {
			t.Errorf("the project half holds the local key %s:\n%s", k, p2)
			return false
		}
	}
	return true
}

// A comment above a local key is the local half's: it never reaches the
// project file, and it is not copied again by each later write. A second
// read and write of the result is byte for byte the same.
func TestLocalCommentStaysLocal(t *testing.T) {
	for name, files := range map[string][2]string{
		"in the local half": {cfgBase, "# my mail is secret-text\nuser: me@example.com\n"},
		"in an old file":    {"# my mail is secret-text\nuser: me@example.com\n" + cfgBase, ""},
	} {
		t.Run(name, func(t *testing.T) {
			p := cfgDir(t, files[0], files[1])
			for i := 0; i < 3; i++ {
				data, err := ReadConfigFile(p)
				if err != nil {
					t.Fatal(err)
				}
				if data, err = yamledit.SetScalar(data, []string{"layer_generation"}, fmt.Sprint(7+i)); err != nil {
					t.Fatal(err)
				}
				if err := WriteConfigFile(p, data); err != nil {
					t.Fatal(err)
				}
			}
			if got := readFile(t, p); strings.Contains(got, "secret-text") {
				t.Errorf("the project file holds the local comment:\n%s", got)
			}
			if got := readFile(t, localPathOf(p)); strings.Count(got, "secret-text") != 1 {
				t.Errorf("the local half holds the comment %d times, want once:\n%s", strings.Count(got, "secret-text"), got)
			}
			project, local := readFile(t, p), readFile(t, localPathOf(p))
			data, err := ReadConfigFile(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := WriteConfigFile(p, data); err != nil {
				t.Fatal(err)
			}
			if readFile(t, p) != project || readFile(t, localPathOf(p)) != local {
				t.Errorf("a no-op write moved bytes:\n%s\n---\n%s", readFile(t, p), readFile(t, localPathOf(p)))
			}
		})
	}
}

// A write whose re-render yaml cannot read back is refused, and the files on
// disk are left as they were and still read (testdata/unreadable-render is a
// generated document with comments inside nested lists).
func TestWriteThatWouldNotReadBackIsRefused(t *testing.T) {
	project, err := os.ReadFile("testdata/unreadable-render/project.yaml")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("testdata/unreadable-render/data.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p := cfgDir(t, string(project), "")
	err = WriteConfigFile(p, data)
	if err == nil || !strings.Contains(err.Error(), "would not read back") {
		t.Fatalf("the write = %v, want a refusal", err)
	}
	if readFile(t, p) != string(project) {
		t.Errorf("a refused write changed the project file:\n%s", readFile(t, p))
	}
	if _, err := os.Stat(localPathOf(p)); !os.IsNotExist(err) {
		t.Errorf("a refused write left a local half: %v", err)
	}
	if _, err := ReadConfigFile(p); err != nil {
		t.Errorf("the file no longer reads after a refused write: %v", err)
	}
}

// cutPairs keeps a cut only when it reads back as the kept pairs: here the cut
// takes the anchor a kept key's alias names.
func TestCutPairsRefusesACutThatChangesTheDocument(t *testing.T) {
	doc := []byte("user: &a me\nname: *a\n")
	m, err := parseMapping(doc, "t")
	if err != nil {
		t.Fatal(err)
	}
	if out, ok := cutPairs(doc, m, map[int]bool{0: true}); ok {
		t.Errorf("a cut that leaves a dangling alias was kept:\n%s", out)
	}
}
