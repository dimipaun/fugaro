package cli

//fugaro:labels catalog

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/imagebake"
)

func progressCopy(t *testing.T, repo string, files int, w io.Writer) error {
	t.Helper()
	const sha = "3f2b1c0d9e8a7b6c5d4e3f2a1b0c9d8e7f6a5b4c"
	tree := map[string]string{"docker/agent.Dockerfile": "FROM example.invalid/base\n"}
	for i := range files {
		tree[fmt.Sprintf("ctx/f%03d", i)] = "x"
	}
	e := config.Entry{Name: "agent", Source: config.Source{
		Kind: config.SourceDockerfile, Repo: repo, Path: "docker/agent.Dockerfile", Branch: "main", Context: "ctx",
	}}
	open := catalogOpen(&fake.Provider{Repo: repo, State: fake.State{
		Branches: map[string]map[string]string{"main": tree},
		Commits:  map[string]string{"main": sha},
		Trees:    map[string]map[string]string{sha: tree},
	}})
	b := gcpfake.NewGCS(t).Bucket(t, "fugaro-runs-proj-1234")
	progress, end := contextProgress(w, repo)
	_, _, err := writeCatalogDockerfileProgress(context.Background(), b, open, gitprov.KindGitHub, e, imagebake.Plan{}, progress)
	end()
	return err
}

// TestImageBuildPrintsContextProgress pins the line image build prints while
// the context is read: one line per 25 files and the last off a terminal, one
// rewritten in place on one.
func TestImageBuildPrintsContextProgress(t *testing.T) {
	var out bytes.Buffer
	if err := progressCopy(t, "acme/app", 60, &out); err != nil {
		t.Fatal(err)
	}
	const want = "reading context acme/app@3f2b1c0: 25/60 files\n" +
		"reading context acme/app@3f2b1c0: 50/60 files\n" +
		"reading context acme/app@3f2b1c0: 60/60 files\n"
	if out.String() != want {
		t.Fatalf("lines = %q, want %q", out.String(), want)
	}

	old := writerIsTerminal
	writerIsTerminal = func(io.Writer) bool { return true }
	t.Cleanup(func() { writerIsTerminal = old })
	out.Reset()
	if err := progressCopy(t, "acme/app", 3, &out); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); strings.Count(got, "\r\x1b[K") != 3 || !strings.HasSuffix(got, "3/3 files\n") {
		t.Fatalf("terminal output = %q", got)
	}
}

// TestContextProgressLineIsLaconicAndSafe: a hostile repository name never
// reaches the screen with a control character, and the line stays short.
func TestContextProgressLineIsLaconicAndSafe(t *testing.T) {
	var out bytes.Buffer
	progress, _ := contextProgress(&out, "evil\x1b[2J/app\nfake")
	progress("0123456789abcdef", 1, 1)
	line := strings.TrimSuffix(out.String(), "\n")
	if !strings.HasPrefix(line, "reading context ") || strings.ContainsAny(line, "\x1b\n") || len(line) > 140 {
		t.Fatalf("line = %q", line)
	}
}

// TestContextProgressKeepsTheLogOffATerminal: off a terminal the lines go
// through the invocation log's tee.
func TestContextProgressKeepsTheLogOffATerminal(t *testing.T) {
	var out, sink bytes.Buffer
	progress, end := contextProgress(newTermTee(&out, &sink), "acme/app")
	progress("0123456789abcdef", 25, 30)
	end()
	if !strings.Contains(sink.String(), "reading context") || sink.String() != out.String() {
		t.Fatalf("out = %q, log = %q", out.String(), sink.String())
	}
}

// TestContextProgressEndsTheFrameOnAFailedRead: on a terminal a read that
// stops short still leaves the cursor on a new line, once.
func TestContextProgressEndsTheFrameOnAFailedRead(t *testing.T) {
	old := writerIsTerminal
	writerIsTerminal = func(io.Writer) bool { return true }
	t.Cleanup(func() { writerIsTerminal = old })
	var out, sink bytes.Buffer
	progress, end := contextProgress(newTermTee(&out, &sink), "acme/app")
	progress("0123456789abcdef", 1, 3)
	end()
	end()
	if !strings.HasSuffix(out.String(), "1/3 files\n") || strings.Count(out.String(), "\n") != 1 || sink.Len() != 0 {
		t.Fatalf("out = %q, log = %q", out.String(), sink.String())
	}
}

// TestUpdateCatalogHeadPrintsNoProgress: the update path reads a context
// without the image build's line.
func TestUpdateCatalogHeadPrintsNoProgress(t *testing.T) {
	h, _ := headContext(t)
	ent := guarded(t, h)
	if head, _ := h.s.e.stageCatalogHead(context.Background(), ent); head.Commit == "" {
		t.Fatal("the head was not staged")
	}
	if strings.Contains(h.out.String(), "reading context") {
		t.Fatalf("the update printed %q", h.out.String())
	}
}
