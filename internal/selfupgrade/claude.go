package selfupgrade

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/dimipaun/fugaro/internal/updatecheck"
)

// claudeBaseURL is where Claude Code's native builds live: the host and path
// images/base/Dockerfile fetches from, and nothing a task field or an
// environment value can reach.
const claudeBaseURL = "https://downloads.claude.ai/claude-code-releases/"

// claudeBase is claudeBaseURL, a variable only so a test can point it at an
// httptest server.
var claudeBase = claudeBaseURL

// ClaudeName is the one file the install holds, at the name the base image
// gives it (images/base/Dockerfile).
const ClaudeName = "claude"

// maxClaudeBytes caps the download: the native build is roughly a hundred MB,
// so a larger body is a broken or hostile response rather than something to
// read into memory.
const maxClaudeBytes = 256 << 20

// errClaudePlatform is a machine the pin names no native build for: the base
// image fetches one only for amd64 and arm64, and neither is this one.
var errClaudePlatform = errors.New("no pinned build for this architecture")

// errClaudeInstall is a body that did not become a read-only `claude` file.
var errClaudeInstall = errors.New("the download is not a claude binary")

// claudePin is one architecture's release path segment and pinned sha256:
// the name the base image picks (x64 or arm64) and the digest it checks.
type claudePin struct {
	arch string
	sum  string
}

// claudePins is the pinned build per architecture, as the release ships it in
// claudepins.go. It is a map rather than a switch only so a test can put a
// digest it controls in place of the pin; the shipped values are constants.
var claudePins = map[string]claudePin{
	"amd64": {"x64", ClaudeSHA256AMD64},
	"arm64": {"arm64", ClaudeSHA256ARM64},
}

// claudeURL is the release's native build for this machine, and the pinned
// sha256 to check it against. The path is built from the pinned version alone
// — a constant no task field or environment value can change — and the base
// image fetches the same one.
func claudeURL() (string, string, error) {
	pin, ok := claudePins[runtime.GOARCH]
	if !ok {
		return "", "", errClaudePlatform
	}
	return claudeBase + ClaudeVersion + "/linux-" + pin.arch + "/claude", pin.sum, nil
}

// EnsureClaude installs the release's pinned Claude Code when the pin is above
// have, and returns what to put first on the agent's PATH. An empty Install
// means there is nothing to do: a version at or above the pin (it never
// downgrades), or a value that cannot be compared as X.Y.Z — a development
// build, an empty string — which is where the fugaro upgrade stops too
// (D3449). have is the version `claude --version` reports.
//
// The build comes from the fixed URL over TLS and is kept only if its sha256
// is the pin for this architecture; the installed file and its directory are
// read-only, so nothing the job's user writes can shadow it (F33). A failure
// is one line naming the version (D3443).
func EnsureClaude(ctx context.Context, have string) (Install, error) {
	if !updatecheck.Newer(ClaudeVersion, have) {
		return Install{}, nil
	}
	url, want, err := claudeURL()
	if err != nil {
		return Install{}, failedClaude(err)
	}
	body, err := fetchBytes(ctx, url, maxClaudeBytes)
	if err != nil {
		return Install{}, failedClaude(err)
	}
	if err := verifyChecksum(body, want); err != nil {
		return Install{}, failedClaude(err)
	}
	exe, err := installClaude(body)
	if err != nil {
		return Install{}, failedClaude(err)
	}
	sum, err := fileSum(exe)
	if err != nil {
		return Install{}, failedClaude(errClaudeInstall)
	}
	return Install{Exe: exe, Dir: filepath.Dir(exe), Sum: sum}, nil
}

// installClaude writes body into a fresh directory as the read-only `claude`
// file and returns its path. The directory is a temp one nothing else names:
// the job runs as one non-root user, so the file lands where that user can
// write, and the mode is what keeps the user's own tool from being planted
// beside it.
func installClaude(body []byte) (string, error) {
	dir, err := os.MkdirTemp("", "claude-"+ClaudeVersion+"-")
	if err != nil {
		return "", errClaudeInstall
	}
	exe, err := writeBinary(bytes.NewReader(body), filepath.Join(dir, ClaudeName))
	if err != nil {
		os.RemoveAll(dir)
		return "", errClaudeInstall
	}
	if err := os.Chmod(exe, 0o555); err != nil {
		os.RemoveAll(dir)
		return "", errClaudeInstall
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		os.RemoveAll(dir)
		return "", errClaudeInstall
	}
	return exe, nil
}

// failedClaude is the one line a run ends with when the Claude Code upgrade
// fails (D3443): what could not happen, and the version it was for.
func failedClaude(err error) error {
	return fmt.Errorf("claude: could not upgrade to %s: %w", ClaudeVersion, err)
}

// PointClaudeAtForTest sends the upgrader at base instead of the shipped
// downloads host, for the duration of a test, and returns the function that
// restores it. The shipped base is a constant, and nothing a run carries can
// reach this.
func PointClaudeAtForTest(base string) (restore func()) {
	old := claudeBase
	claudeBase = base
	return func() { claudeBase = old }
}

// PointClaudePinAtForTest puts sum in place of the pinned sha256 for this
// machine, for the duration of a test, and returns the function that restores
// it: no test can produce bytes that hash to the shipped pin, so the digest of
// what a fake host serves stands in for it. A machine the pin names no build
// for is left alone, and there is nothing to point.
func PointClaudePinAtForTest(sum string) (restore func()) {
	pin, ok := claudePins[runtime.GOARCH]
	if !ok {
		return func() {}
	}
	old := claudePins
	claudePins = map[string]claudePin{runtime.GOARCH: {pin.arch, sum}}
	return func() { claudePins = old }
}
