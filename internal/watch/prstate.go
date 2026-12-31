package watch

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/procgroup"
)

const (
	// PRStateTimeout bounds one `gh` call.
	PRStateTimeout = 3 * time.Second
	// ghKillGrace is how long gh has to exit after the context ends, before
	// it is killed outright. It only ever matters for a gh that ignores
	// SIGTERM; the group it leaves behind is killed either way.
	ghKillGrace = 500 * time.Millisecond
)

var (
	errGHNotFound = errors.New("gh not found")
	errGHNoAnswer = errors.New("gh could not tell the pull request's state")
	errBBNoAnswer = errors.New("Bitbucket could not tell the pull request's state")
)

// LookupRefused is a lookup the caller made nothing of, for a reason of its own.
// Reason is the caller's own sentence, safe to draw.
type LookupRefused struct{ Reason string }

func (e *LookupRefused) Error() string { return e.Reason }

// ghHost is the one GitHub a pull request URL may name, and the host every
// lookup is pinned to (ask). It is written once so the two cannot drift: the
// URL that is parsed and the repository gh is asked for name the same host.
const ghHost = "github.com"

// ghPRURL matches exactly a GitHub pull request URL. Anchored at both ends
// (\A, \z: not ^ and $, which a trailing newline would satisfy): the whole
// string must be the URL, so a URL with anything appended to it — a `;rm -rf`,
// a `$(...)`, a space, another path segment — never matches. The owner is
// GitHub's login charset (alphanumerics and inner hyphens), the repository
// GitHub's name charset, and the number is digits with no leading zero. The
// host is ghHost, the only host a lookup may be sent to.
var ghPRURL = regexp.MustCompile(`\Ahttps://` + regexp.QuoteMeta(ghHost) + `/([A-Za-z0-9](?:[A-Za-z0-9-]{0,38})?)/([A-Za-z0-9_](?:[A-Za-z0-9._-]{0,98}[A-Za-z0-9_])?)/pull/([1-9][0-9]{0,9})\z`)

// bbPRURL matches exactly a Bitbucket Cloud pull request URL, anchored like
// ghPRURL. Workspace and repository share one slug charset.
var bbPRURL = regexp.MustCompile(`\Ahttps://bitbucket\.org/([A-Za-z0-9_](?:[A-Za-z0-9._-]{0,98}[A-Za-z0-9_])?)/([A-Za-z0-9_](?:[A-Za-z0-9._-]{0,98}[A-Za-z0-9_])?)/pull-requests/([1-9][0-9]{0,9})\z`)

// prRef is one parsed GitHub or Bitbucket pull request URL.
type prRef struct {
	bb     bool
	url    string
	owner  string
	repo   string
	number int
}

// parseGHPRURL parses a GitHub pull request URL. ok is false for everything that is
// not exactly a GitHub pull request URL, including URLs whose owner or
// repository name contains "..": the charset above allows a dot inside a
// repository name, and a traversal-looking one is refused rather than handed
// to gh as `--repo a/..`.
func parseGHPRURL(u string) (prRef, bool) {
	m := ghPRURL.FindStringSubmatch(u)
	if m == nil {
		return prRef{}, false
	}
	owner, repo := m[1], m[2]
	if strings.Contains(owner, "..") || strings.Contains(repo, "..") {
		return prRef{}, false
	}
	n, err := strconv.Atoi(m[3])
	if err != nil {
		return prRef{}, false
	}
	return prRef{url: u, owner: owner, repo: repo, number: n}, true
}

// parsePRURL parses a GitHub or a Bitbucket pull request URL.
func parsePRURL(u string) (prRef, bool) {
	if ref, ok := parseGHPRURL(u); ok {
		return ref, true
	}
	m := bbPRURL.FindStringSubmatch(u)
	if m == nil || strings.Contains(m[1], "..") || strings.Contains(m[2], "..") {
		return prRef{}, false
	}
	n, err := strconv.Atoi(m[3])
	if err != nil {
		return prRef{}, false
	}
	return prRef{bb: true, url: u, owner: m[1], repo: m[2], number: n}, true
}

// prStateKind is what the host said about a pull request.
type prStateKind int

const (
	prUnknown prStateKind = iota // no usable answer
	prOpen
	prMerged
	prClosed
)

// PRState asks what a pull request's state is now (MergeNow): the operator's
// own gh for a GitHub one, the caller's lookup for a Bitbucket one. It holds no
// credential, and only a URL of exactly the form ghPRURL or bbPRURL matches is
// ever asked about.
type PRState struct {
	timeout   time.Duration
	lookPath  func(string) (string, error)
	getenv    func(string) string
	bitbucket func(ctx context.Context, workspace, repo string, number int) (string, error)

	mu   sync.Mutex
	noGH bool // gh is not installed: stop asking, for the life of the process
}

// PRStateOptions tune a PRState; the zero value is the production setting.
type PRStateOptions struct {
	Timeout time.Duration // PRStateTimeout
	// Bitbucket reads one Bitbucket pull request's state, "open", "merged" or
	// "closed". Nil: nothing is known of a Bitbucket pull request.
	Bitbucket func(ctx context.Context, workspace, repo string, number int) (string, error)
}

// NewPRState returns a resolver. It spawns nothing until it is asked.
func NewPRState(o PRStateOptions) *PRState {
	p := &PRState{timeout: o.Timeout, lookPath: exec.LookPath, getenv: os.Getenv, bitbucket: o.Bitbucket}
	if p.timeout <= 0 {
		p.timeout = PRStateTimeout
	}
	return p
}

// ask runs `gh pr view <n> --repo github.com/<owner>/<repo> --json state --jq
// .state`. There is no shell and no interpolation: the number and the
// repository are separate argv elements, and only ever come from a URL that
// matched ghPRURL.
//
// The repository carries the host, and it is ghHost, the host of the URL that
// was parsed. A bare `--repo <owner>/<repo>` would be resolved against gh's
// *default* host instead, and GH_HOST is what sets that default — a variable
// ghEnv forwards, so an operator whose gh is set up for an enterprise host
// keeps the setup. The lookup would then ask that other GitHub for a
// repository of the same name and take its answer: a MERGED there would report
// a github.com pull request that is still open as merged. With the host written out,
// GH_HOST cannot move the question; a gh that is not logged in to ghHost
// answers nothing, which fails open like every other bad answer.
//
// gh runs the way every other command this tool spawns does (internal
// procgroup): in a process group of its own, with pipes of our own, and a
// deadline that is enforced on the whole group. That matters because killing
// gh alone is not enough — a gh that starts a credential helper or a pager,
// or that leaves any child behind holding the pipe, would keep a plain
// exec.Cmd.Output blocked long past its context.
func (p *PRState) ask(ctx context.Context, ref prRef) (prStateKind, error) {
	if ref.bb {
		return p.askBitbucket(ctx, ref)
	}
	bin, err := p.lookPath("gh")
	if err != nil {
		return prUnknown, errGHNotFound
	}
	// gh's stdout is capped and read for one word; what it complains is dropped.
	var out boundedBuffer
	code, err := procgroup.Run(ctx, procgroup.Cmd{
		Name: bin,
		Args: []string{"pr", "view", strconv.Itoa(ref.number),
			"--repo", ghHost + "/" + ref.owner + "/" + ref.repo, "--json", "state", "--jq", ".state"},
		Env:    ghEnv(p.getenv),
		Stdout: &out, Stderr: io.Discard,
		Grace: ghKillGrace,
	})
	if err != nil || code != 0 {
		return prUnknown, errGHNoAnswer
	}
	switch strings.ToUpper(strings.TrimSpace(out.String())) {
	case "OPEN":
		return prOpen, nil
	case "MERGED":
		return prMerged, nil
	case "CLOSED":
		return prClosed, nil
	}
	return prUnknown, errGHNoAnswer
}

// askBitbucket reads the state through the caller's lookup, which keeps
// why it failed for itself.
func (p *PRState) askBitbucket(ctx context.Context, ref prRef) (prStateKind, error) {
	st, err := p.bitbucket(ctx, ref.owner, ref.repo, ref.number)
	if err != nil {
		return prUnknown, errBBNoAnswer
	}
	switch strings.ToLower(strings.TrimSpace(st)) {
	case "open":
		return prOpen, nil
	case "merged":
		return prMerged, nil
	case "closed":
		return prClosed, nil
	}
	return prUnknown, errBBNoAnswer
}

// boundedBuffer keeps the first boundedMax bytes written to it and counts, but
// drops, the rest: a runaway gh cannot grow this process's memory, and a write
// never fails, so the child is never left blocked on a full pipe. It has a
// mutex of its own because the writer is not always done when the lookup is:
// procgroup gives up on a child that escaped the process group after its own
// drain timeout, and that child's copy goroutine may still be writing here.
type boundedBuffer struct {
	mu  sync.Mutex
	buf []byte
}

const boundedMax = 4096

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := boundedMax - len(b.buf); room > 0 {
		b.buf = append(b.buf, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

// ghEnvKeep is the whole environment a gh of ours may inherit: what it needs
// to find its configuration and its credentials — the two tokens, the
// configuration directory (GH_CONFIG_DIR, else XDG_CONFIG_HOME), the host (so
// a gh set up for an enterprise host is the same gh the operator uses, though
// it cannot change which host is asked: ask pins that) and the certificate
// store, since a gh that cannot verify the server cannot answer — plus the
// terminal it may want to draw in, and the proxy variables, on the off chance
// that the network only works through one. Nothing else of the operator's (or
// the run's) environment reaches it.
//
// Variables are forwarded, never read: no value here is inspected, compared or
// logged. They are named in ghEnvKeep in the order gh is given them.
var ghEnvKeep = []string{
	"PATH", "HOME", "GH_TOKEN", "GITHUB_TOKEN",
	"GH_CONFIG_DIR", "XDG_CONFIG_HOME", "GH_HOST", "GH_ENTERPRISE_TOKEN",
	"SSL_CERT_FILE", "TERM",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY",
	"http_proxy", "https_proxy", "no_proxy",
}

// ghEnv builds gh's environment. The result is never nil: a nil Env means
// "inherit everything" to both exec and procgroup, which is the one thing this
// function exists to prevent.
func ghEnv(getenv func(string) string) []string {
	env := make([]string, 0, len(ghEnvKeep))
	for _, k := range ghEnvKeep {
		if v := getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}
