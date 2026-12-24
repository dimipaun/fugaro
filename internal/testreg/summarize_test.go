package testreg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// summarizer answers every path it is asked about and records them.
func summarizer(asked *[]string) Model {
	return func(_ context.Context, _, prompt string) (Answer, error) {
		var p struct {
			Files []sourceRow `json:"test_files"`
			Dirs  []dirRow    `json:"directories"`
		}
		if err := json.Unmarshal([]byte(prompt), &p); err != nil {
			return Answer{}, err
		}
		got := map[string]string{"never/asked_test.go": "x"}
		for _, f := range p.Files {
			got[f.Path] = "tests\n" + f.Path
			*asked = append(*asked, f.Path)
		}
		for _, d := range p.Dirs {
			got[d.Path] = "area " + d.Path
			*asked = append(*asked, d.Path+"/")
		}
		data, err := json.Marshal(map[string]any{"summaries": got})
		return Answer{Text: string(data), CostUSD: 0.5}, err
	}
}

func summarize(t *testing.T, m Model, root string, reg *Registry, files ...string) Summaries {
	t.Helper()
	s, err := Summarize(context.Background(), m, root, *reg, files)
	if err != nil {
		t.Fatal(err)
	}
	s.Apply(reg)
	return s
}

func write(t *testing.T, root, file, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(file)), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSummarizeOnce(t *testing.T) {
	root := checkout(t, "a/b/x_test.go", "a/b/same_test.go")
	write(t, root, "a/b/x_test.go", "package p\n\nfunc TestX(t *testing.T) {}\n")
	var asked []string
	var reg Registry
	s := summarize(t, summarizer(&asked), root, &reg, "a/b/x_test.go", "a/b/x_test.go", "a/b/same_test.go")
	if want := []string{"a/b/x_test.go", "a/b/same_test.go", "a/b/", "a/"}; !reflect.DeepEqual(asked, want) || s.CostUSD != 1 {
		t.Fatalf("asked %v, cost %v", asked, s.CostUSD)
	}
	e := reg.Files["a/b/x_test.go"]
	if e.Summary == nil || e.Summary.Hash != e.Hash || e.Summary.Text != "tests a/b/x_test.go" ||
		!reflect.DeepEqual(e.Names, []string{"TestX"}) || reg.Dirs["a/b"].Text != "area a/b" || reg.Dirs["a"].Text != "area a" {
		t.Errorf("registry: %+v %+v", e, reg.Dirs)
	}
	if _, ok := reg.Files["never/asked_test.go"]; ok {
		t.Error("kept a summary nobody asked for")
	}

	asked = nil
	if s := summarize(t, summarizer(&asked), root, &reg, "a/b/x_test.go", "a/b/same_test.go"); len(asked) != 0 || s.CostUSD != 0 {
		t.Errorf("unchanged files asked again: %v", asked)
	}
	// A copy of known content takes its summary.
	write(t, root, "a/b/copy_test.go", "package p\n")
	summarize(t, summarizer(&asked), root, &reg, "a/b/copy_test.go")
	if want := []string{"a/b/", "a/"}; !reflect.DeepEqual(asked, want) {
		t.Errorf("asked %v, want %v", asked, want)
	}

	// A changed file whose call is refused loses its stale summary's hash.
	write(t, root, "a/b/x_test.go", "package p\n// changed\n")
	refused := func(context.Context, string, string) (Answer, error) { return Answer{}, errors.New("budget") }
	s, err := Summarize(context.Background(), refused, root, reg, []string{"a/b/x_test.go"})
	if err == nil {
		t.Fatal("want the refusal")
	}
	s.Apply(&reg)
	if e := reg.Files["a/b/x_test.go"]; e.Summary.Hash == e.Hash || len(e.Names) != 0 {
		t.Errorf("stale entry kept current: %+v", e)
	}
}

func TestSummarizeCap(t *testing.T) {
	var files []string
	for i := range maxSummarized + 5 {
		files = append(files, fmt.Sprintf("a/f%03d_test.go", i))
	}
	root := checkout(t, files...)
	for _, f := range files {
		write(t, root, f, f)
	}
	var asked []string
	var reg Registry
	summarize(t, summarizer(&asked), root, &reg, files...)
	if len(asked) != maxSummarized+1 { // and the one directory
		t.Fatalf("asked %d", len(asked))
	}
	if e := reg.Files[files[maxSummarized]]; e.Summary != nil || e.Hash == "" {
		t.Errorf("over the cap: %+v", e)
	}
	// Still selectable, and the next run takes the rest.
	sel := run(t, nil, Request{Dir: root, Changed: []string{files[maxSummarized]}, Registry: reg})
	if len(sel.Loop) != 1 {
		t.Errorf("not selectable: %+v", sel)
	}
	asked = nil
	summarize(t, summarizer(&asked), root, &reg, files...)
	if len(asked) < 5 || asked[0] != files[maxSummarized] {
		t.Errorf("asked %v", asked)
	}
}

func TestSummarizeSymlink(t *testing.T) {
	outside := checkout(t, "secret_test.go", "d/in_test.go")
	root := checkout(t, "a/env", "a/big_test.go", ".git/g_test.go")
	for link, target := range map[string]string{
		"a/leaf_test.go":  filepath.Join(outside, "secret_test.go"),
		"a/local_test.go": "env",
		"linked":          filepath.Join(outside, "d"),
	} {
		if err := os.Symlink(target, filepath.Join(root, filepath.FromSlash(link))); err != nil {
			t.Fatal(err)
		}
	}
	write(t, root, "a/big_test.go", strings.Repeat("x", maxSource+1))
	var asked []string
	var reg Registry
	summarize(t, summarizer(&asked), root, &reg, "a/leaf_test.go", "a/local_test.go", "linked/in_test.go",
		"a/big_test.go", ".git/g_test.go", "a/env", "../"+filepath.Base(outside)+"/secret_test.go",
		filepath.Join(outside, "secret_test.go"), "a/gone_test.go")
	if len(asked) != 0 || len(reg.Files) != 0 {
		t.Errorf("asked %v, registry %+v", asked, reg.Files)
	}
}

// An unusable answer costs its own batch, and a summary another run wrote is
// cleaned before it is used again.
func TestSummarizeUnusableAndReused(t *testing.T) {
	var files []string
	for i := range summaryBatch + 1 {
		files = append(files, fmt.Sprintf("a/f%03d_test.go", i))
	}
	root := checkout(t, append(files, "a/reused_test.go")...)
	for _, f := range files {
		write(t, root, f, f)
	}
	var asked []string
	var reg Registry
	summarize(t, summarizer(&asked), root, &reg, "a/reused_test.go")
	e := reg.Files["a/reused_test.go"]
	e.Summary.Text = "one\x1b\ntwo"
	write(t, root, "a/copy_test.go", "package p\n")

	good, calls := summarizer(&asked), 0
	s, err := Summarize(context.Background(), func(ctx context.Context, system, prompt string) (Answer, error) {
		if calls++; calls == 1 {
			return Answer{Text: "sorry", CostUSD: 0.5}, nil
		}
		return good(ctx, system, prompt)
	}, root, reg, append(files, "a/copy_test.go"))
	if !errors.Is(err, ErrUnusableAnswer) {
		t.Fatalf("err = %v", err)
	}
	s.Apply(&reg)
	if reg.Files[files[0]].Summary != nil || reg.Files[files[summaryBatch]].Summary == nil {
		t.Error("the unusable batch was not the only one lost")
	}
	if got := reg.Files["a/copy_test.go"].Summary.Text; got != "one two" {
		t.Errorf("reused summary = %q", got)
	}
}
