package selfupgrade

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestClaudePinsMatchBase: the release's Claude Code version and per-arch
// sha256 live in this binary (claudepins.go) and the base image fetches the
// same build from the same host. The two are stated in different places, so
// this fails when they drift — a bump to one that misses the other.
func TestClaudePinsMatchBase(t *testing.T) {
	df, err := os.ReadFile(filepath.Join(testutil.ModuleRoot(), "images", "base", "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^ARG (CLAUDE_CODE_[A-Z0-9_]+)=(\S+)$`).FindAllStringSubmatch(string(df), -1) {
		args[m[1]] = m[2]
	}
	for name, want := range map[string]string{
		"CLAUDE_CODE_VERSION":      ClaudeVersion,
		"CLAUDE_CODE_SHA256_AMD64": ClaudeSHA256AMD64,
		"CLAUDE_CODE_SHA256_ARM64": ClaudeSHA256ARM64,
	} {
		if args[name] != want {
			t.Errorf("images/base/Dockerfile pins %s=%s, and the release's constant is %s", name, args[name], want)
		}
	}
	if path := claudeBaseURL + "${CLAUDE_CODE_VERSION}/linux-$(pick x64 arm64)/claude"; !strings.Contains(string(df), path) {
		t.Errorf("images/base/Dockerfile does not fetch %s", path)
	}
}

// claudePath is the release path the upgrader fetches on this machine.
func claudePath(t *testing.T) string {
	t.Helper()
	pin, ok := claudePins[runtime.GOARCH]
	if !ok {
		t.Skipf("no claude pin for %s", runtime.GOARCH)
	}
	return "/" + ClaudeVersion + "/linux-" + pin.arch + "/claude"
}

// fakeClaudePin puts sum in place of the pinned sha256 for this machine, for
// the duration of a test: no test can produce bytes that hash to the shipped
// pin, so the digest of what the fake host serves stands in for it.
func fakeClaudePin(t *testing.T, sum string) {
	t.Helper()
	pin, ok := claudePins[runtime.GOARCH]
	if !ok {
		t.Skipf("no claude pin for %s", runtime.GOARCH)
	}
	old := claudePins
	claudePins = map[string]claudePin{runtime.GOARCH: {pin.arch, sum}}
	t.Cleanup(func() { claudePins = old })
}

// claudeHost is a fake downloads host serving the pinned build at the path
// the upgrader fetches, with a request log and a knob to fail the body.
type claudeHost struct {
	*httptest.Server
	body []byte

	mu       sync.Mutex
	requests []string
	status   int
}

func newClaudeHost(t *testing.T, body []byte) *claudeHost {
	t.Helper()
	h := &claudeHost{body: body}
	want := claudePath(t)
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		h.mu.Lock()
		h.requests = append(h.requests, req.URL.Path)
		status := h.status
		h.mu.Unlock()
		if req.URL.Path != want {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		w.Write(h.body)
	}))
	t.Cleanup(h.Server.Close)
	t.Cleanup(PointClaudeAtForTest(h.Server.URL + "/"))
	return h
}

func (h *claudeHost) refuse(code int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.status = code
}

func (h *claudeHost) paths() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.requests...)
}

func TestClaudeUpgradeChecksSHA256(t *testing.T) {
	body := []byte("#!/bin/sh\necho claude\n")
	sum := sha256.Sum256(body)
	fakeClaudePin(t, hex.EncodeToString(sum[:]))
	h := newClaudeHost(t, body)
	inst, err := EnsureClaude(context.Background(), "2.0.0")
	if err != nil {
		t.Fatalf("EnsureClaude: %v", err)
	}
	if inst.Dir != filepath.Dir(inst.Exe) {
		t.Fatalf("install = %+v", inst)
	}
	got, err := os.ReadFile(inst.Exe)
	if err != nil {
		t.Fatalf("reading the installed binary: %v", err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("installed binary = %q, want %q", got, body)
	}
	if want := hex.EncodeToString(sum[:]); inst.Sum != want {
		t.Fatalf("install sum = %q, want %q", inst.Sum, want)
	}
	if want := []string{claudePath(t)}; !slices.Equal(h.paths(), want) {
		t.Fatalf("requests = %v, want %v", h.paths(), want)
	}
	fakeClaudePin(t, strings.Repeat("0", sha256.Size*2))
	if inst, err := EnsureClaude(context.Background(), "2.0.0"); err == nil || inst.Exe != "" {
		t.Fatalf("EnsureClaude accepted a mismatched build, installing %q", inst.Exe)
	}
}

func TestClaudeNeverDowngrades(t *testing.T) {
	h := newClaudeHost(t, []byte("x"))
	for _, have := range []string{ClaudeVersion, "9.9.9", "dev", ""} {
		inst, err := EnsureClaude(context.Background(), have)
		if err != nil || inst.Exe != "" {
			t.Fatalf("EnsureClaude(%q) = %+v, %v; want nothing", have, inst, err)
		}
	}
	if got := h.paths(); len(got) != 0 {
		t.Fatalf("fetched %v", got)
	}
}

func TestClaudeInstallReadOnly(t *testing.T) {
	body := []byte("#!/bin/sh\necho claude\n")
	sum := sha256.Sum256(body)
	fakeClaudePin(t, hex.EncodeToString(sum[:]))
	newClaudeHost(t, body)
	inst, err := EnsureClaude(context.Background(), "2.0.0")
	if err != nil {
		t.Fatalf("EnsureClaude: %v", err)
	}
	fi, err := os.Stat(inst.Exe)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o222 != 0 {
		t.Fatalf("binary mode %v is writable", fi.Mode())
	}
	di, err := os.Stat(inst.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm()&0o222 != 0 {
		t.Fatalf("directory mode %v is writable", di.Mode())
	}
	if entries, err := os.ReadDir(inst.Dir); err != nil || len(entries) != 1 || entries[0].Name() != claudeName {
		t.Fatalf("the install holds %v, %v; want only %s", entries, err, claudeName)
	}
}

func TestClaudeFailureOneLine(t *testing.T) {
	h := newClaudeHost(t, []byte("x"))
	h.refuse(http.StatusInternalServerError)
	inst, err := EnsureClaude(context.Background(), "2.0.0")
	if err == nil {
		t.Fatalf("EnsureClaude succeeded against a failing host, installing %q", inst.Exe)
	}
	msg := err.Error()
	if strings.Contains(msg, "\n") {
		t.Fatalf("error is not one line: %q", msg)
	}
	if len(msg) > 140 {
		t.Fatalf("error is %d characters: %q", len(msg), msg)
	}
	if !strings.Contains(msg, ClaudeVersion) {
		t.Fatalf("error %q does not name the version", msg)
	}
}
