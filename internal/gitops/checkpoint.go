package gitops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

// ErrNotFastForward means the run branch on origin is not an ancestor of
// the commit to push: the agent rewrote commits already pushed, or someone
// else pushed. A checkpoint never forces, so it leaves the branch as it is.
var ErrNotFastForward = errors.New("the branch on origin is not an ancestor of the commit to push")

// ErrOriginAhead means the run branch on origin already holds the commit to
// push, with others over it: nothing was pushed.
var ErrOriginAhead = errors.New("the branch on origin is past the commit to push")

// ErrGitBusy means the checkout is not settled on the branch: HEAD is
// elsewhere (detached, another branch) or a merge, rebase, cherry-pick,
// revert or bisect is in progress. A checkpoint waits for its next tick.
var ErrGitBusy = errors.New("the checkout is not settled on the branch")

// inProgress are what git keeps in the git directory while an operation
// is unfinished: the rebase's own two, which a rebase run starts and reads
// for itself (rebase.go), and the rest.
var inProgress = slices.Concat(rebaseState, []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_LOG"})

// CheckpointTip returns the tip of the local branch when the checkout is
// settled on it: HEAD is the symbolic ref refs/heads/<branch> and no
// operation is in progress. It only reads: it takes no lock and writes
// nothing, so it is safe while the agent's own git runs.
func (r *Repo) CheckpointTip(ctx context.Context, branch string) (string, error) {
	head, err := r.git(ctx, "symbolic-ref", "-q", "HEAD")
	if err != nil || head != "refs/heads/"+branch {
		return "", ErrGitBusy // detached (symbolic-ref exits 1) or elsewhere
	}
	gitDir, err := r.git(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	for _, name := range inProgress {
		if _, err := os.Stat(filepath.Join(gitDir, name)); err == nil {
			return "", ErrGitBusy
		}
	}
	return r.git(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch+"^{commit}")
}

// PushFastForward pushes sha to branch on origin only as a fast-forward: it
// never forces. It pushes nothing when origin's branch is already at sha, and
// returns nil, or is ahead of it, and returns ErrOriginAhead (the agent pushed
// by itself, or an earlier push landed late). When origin's
// tip is not an ancestor of sha (or is a commit the checkout never had),
// or moves to one between the check and the push, it refuses with
// ErrNotFastForward. Like Push, it only pushes fugaro/<run-id> branches.
//
// The agent controls .git/config while this runs, so:
//
//   - sha must be a full lowercase commit SHA, the one the caller read: not
//     HEAD, a ref name, an abbreviation or anything with a "+", so it can
//     neither move under the push nor turn the refspec into a forced one;
//
//   - origin's URL is read once and used for both the check and the push,
//     after "--", and a URL that looks like an option or holds a newline or
//     NUL is refused before git runs with it;
//
//   - it pushes to that URL rather than the remote's name, so the push cannot
//     be redirected by a remote.origin.pushurl the agent set after the URL was
//     read. It is no longer also a way to keep git from writing a
//     remote-tracking ref in the checkout: since git 2.56 a URL that uniquely
//     matches a configured remote is resolved to it, and its fetch refspec is
//     used to update the tracking ref, with no flag or config to opt out.
//     What that ref costs is a ref lock the agent's own git can meet, not
//     correctness.
//
//   - the URL may not be a "<transport>::<address>" helper form (ext::
//     runs a command) nor a scheme other than https, http, ssh, git or file
//     (scp-like and local paths are fine), and both git calls run with
//     protocol.ext.allow=never, the same as the init's git calls.
//
// url.*.insteadOf rewrites and core.sshCommand stay at the agent's trust
// level, as the push always was; they are not defended here.
//
// Errors name the remote "origin", never its URL.
//
// It is not given the base branch, so it would push a sha that is the
// base itself, or behind it: the caller guards that with IsAncestor on the
// same sha, against the frozen start and base commits, before calling it
// (C6a).
func (r *Repo) PushFastForward(ctx context.Context, branch, sha string) error {
	if err := checkRunBranch(ctx, r, branch); err != nil {
		return err
	}
	if !IsFullSHA(sha) {
		return fmt.Errorf("refusing to push %q: not a full commit SHA", sha)
	}
	url, err := r.OriginURL(ctx)
	if err != nil {
		return err
	}
	if err := checkPushURL(url); err != nil {
		return err
	}
	ref := "refs/heads/" + branch
	tip, err := r.remoteTipAt(ctx, url, ref)
	if err != nil {
		return fmt.Errorf("reading %s on origin: %w", branch, hideURL(err, url))
	}
	if tip == sha {
		if _, ours := r.sent[tip]; ours {
			return nil
		}
		return hideURL(r.pushLFS(ctx, ref, sha, tip), url) // the agent's own push, perhaps without it
	}
	if tip != "" {
		forward, err := r.isAncestor(ctx, tip, sha)
		switch {
		case err != nil:
			return fmt.Errorf("checking %s on origin at %s: %w", branch, tip, err)
		case !forward:
			behind, err := r.isAncestor(ctx, sha, tip)
			if err != nil {
				return fmt.Errorf("checking %s on origin at %s: %w", branch, tip, err)
			}
			if behind {
				return ErrOriginAhead
			}
			return fmt.Errorf("%s on origin is at %s: %w", branch, tip, ErrNotFastForward)
		}
	}
	if err := r.pushLFS(ctx, ref, sha, tip); err != nil {
		return hideURL(err, url)
	}
	if pushFFSeam != nil {
		pushFFSeam()
	}
	// No --force of any kind, and sha is plain hex, so no "+" either: the
	// remote itself refuses a non-fast-forward. trueHistory: git sends the
	// commits it walks, so they must be the ones ScanRange read.
	env, prefix := r.trueHistory()
	r.noteSent(sha, r.theirsAt(tip))
	err = r.withHistory(ctx, func() error {
		return r.gitRun(ctx, env, prefix, nil, nil, "-c", "protocol.ext.allow=never", "push", "--quiet", "--", url, sha+":"+ref)
	})
	if err == nil {
		return nil
	}
	err = hideURL(err, url)
	if isNonFastForward(err) {
		return fmt.Errorf("%s on origin moved during the push: %w (%v)", branch, ErrNotFastForward, err)
	}
	return classified(err)
}

// pushFFSeam, when set by a test, runs between PushFastForward's checks
// and its push.
var pushFFSeam func()

// IsFullSHA reports whether s is a full commit SHA as git prints it: 40
// (SHA-1) or 64 (SHA-256) lowercase hex digits.
func IsFullSHA(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// checkRange checks the bounds of a range a checkpoint inspects: until is
// the full SHA the checkpoint read; since is a full SHA (the last pushed
// commit) or a plain ref name such as origin/main (the work base).
func checkRange(since, until string) error {
	if !IsFullSHA(until) {
		return fmt.Errorf("refusing to read the commits up to %q: not a full commit SHA", until)
	}
	if !IsFullSHA(since) && !plainRef(since) {
		return fmt.Errorf("refusing to read the commits since %q: not a full commit SHA or a plain ref name", since)
	}
	return nil
}

// plainRef reports whether s is a ref name made only of letters, digits,
// ".", "_", "-" and "/", that does not start with "-" and holds no "..":
// nothing git could read as an option, a range or a revision expression.
func plainRef(s string) bool {
	if s == "" || s[0] == '-' || s[0] == '/' || strings.Contains(s, "..") {
		return false
	}
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-', c == '/':
		default:
			return false
		}
	}
	return true
}

// errUnsafeURL refuses a remote URL git could read as an option, or one that
// holds a character no URL has.
var errUnsafeURL = errors.New("refusing origin's URL")

func checkPushURL(url string) error {
	if url == "" || strings.HasPrefix(url, "-") || strings.ContainsAny(url, "\n\r\x00") {
		return fmt.Errorf("%w: it looks like an option or holds a newline or NUL", errUnsafeURL)
	}
	if i := strings.Index(url, "::"); i > 0 && transportName(url[:i]) {
		return fmt.Errorf("%w: a transport helper", errUnsafeURL)
	}
	if scheme, _, ok := strings.Cut(url, "://"); ok && !strings.ContainsAny(scheme, "/@") {
		switch strings.ToLower(scheme) {
		case "https", "http", "ssh", "git", "file":
		default:
			return fmt.Errorf("%w: scheme %q", errUnsafeURL, scheme)
		}
	}
	return nil
}

// transportName reports whether s is what git reads before "::" as a
// remote helper's name.
func transportName(s string) bool {
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '+' || c == '.' || c == '-') {
			return false
		}
	}
	return s != ""
}

// remoteTipAt is remoteTip against url rather than the remote's name.
func (r *Repo) remoteTipAt(ctx context.Context, url, ref string) (string, error) {
	out, err := r.git(ctx, "-c", "protocol.ext.allow=never", "ls-remote", "--", url, ref)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		if sha, name, ok := strings.Cut(line, "\t"); ok && name == ref {
			if !IsFullSHA(sha) {
				return "", fmt.Errorf("origin answered %q for %s, not a commit SHA", sha, ref)
			}
			return sha, nil
		}
	}
	return "", nil
}

// CommitOf resolves ref, a ref name the caller chose (never one the agent
// wrote), to the full SHA of the commit it names now. A caller freezes a
// commit with it before the agent runs, so a later check never reads a ref
// the agent's own git could repoint.
func (r *Repo) CommitOf(ctx context.Context, ref string) (string, error) {
	if !plainRef(ref) {
		return "", fmt.Errorf("refusing to resolve %q: not a plain ref name", ref)
	}
	sha, err := r.git(ctx, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("resolving %s: %w", ref, err)
	}
	if !IsFullSHA(sha) {
		return "", fmt.Errorf("resolving %s gave %q, not a full commit SHA", ref, sha)
	}
	return sha, nil
}

// IsAncestor reports whether commit a is an ancestor of commit b, or b
// itself; both must be full commit SHAs. A commit the checkout does not
// have is no ancestor; any other failure is an error, never a "no".
func (r *Repo) IsAncestor(ctx context.Context, a, b string) (bool, error) {
	if !IsFullSHA(a) || !IsFullSHA(b) {
		return false, fmt.Errorf("refusing to compare %q and %q: not full commit SHAs", a, b)
	}
	return r.isAncestor(ctx, a, b)
}

// trueHistory is the environment and prefix of a git that reads each commit's
// parents and tree from the commit itself: the agent can write a graft, a
// replacement ref, a commit-graph, a bitmap and .git/shallow, which each can
// say otherwise. An empty GIT_SHALLOW_FILE is no boundary at all: a walk that
// needs what a shallow checkout lacks fails until withHistory fetches it.
func (r *Repo) trueHistory() (env, prefix []string) {
	// Any graft file, the empty one too, gets git's hint, which would start every
	// error. git bundle reads no advice setting; git before 2.45 knows no GIT_ADVICE.
	return append(r.processEnv(), "GIT_GRAFT_FILE="+os.DevNull, "GIT_SHALLOW_FILE=", "GIT_ADVICE=0"),
		append(slices.Clone(noHooks), "-c", "core.commitGraph=false", "-c", "pack.useBitmaps=false",
			"-c", "advice.graftFileDeprecated=false", "--no-replace-objects")
}

// readTrueHistory runs a git that reads trueHistory into out (withHistory).
func (r *Repo) readTrueHistory(ctx context.Context, out *bytes.Buffer, args ...string) error {
	env, prefix := r.trueHistory()
	return r.withHistory(ctx, func() error {
		out.Reset()
		return r.gitRun(ctx, env, prefix, nil, out, args...)
	})
}

// HistoryFetchTimeout bounds withHistory's fetches, so that a silent host
// cannot use up a stage; tests shorten it.
// shortcut: a stopped fetch keeps nothing, so where the whole history takes
// longer than this no checkpoint starts and only finalize's push can land; fetch
// it once, in the background, when a repository meets this.
var HistoryFetchTimeout = 2 * time.Minute

// historyLimitKey holds what is left of a push's HistoryFetchTimeout.
type historyLimitKey struct{}

// ShareHistoryLimit gives every call under ctx one HistoryFetchTimeout for all
// their fetches of missing history, instead of one each. Once it is spent, a
// call that lacks history fails at once.
func ShareHistoryLimit(ctx context.Context) context.Context {
	if ctx.Value(historyLimitKey{}) != nil {
		return ctx
	}
	return OwnHistoryLimit(ctx)
}

// OwnHistoryLimit is ShareHistoryLimit for calls that must not spend a limit
// ctx already has.
func OwnHistoryLimit(ctx context.Context) context.Context {
	left := new(atomic.Int64)
	left.Store(int64(HistoryFetchTimeout))
	return context.WithValue(ctx, historyLimitKey{}, left)
}

// fetchMissing is one fetch of withHistory's, on what ctx's limit has left.
func (r *Repo) fetchMissing(ctx context.Context, depth []string) error {
	left := ctx.Value(historyLimitKey{}).(*atomic.Int64)
	began := time.Now()
	defer func() { left.Add(-int64(time.Since(began))) }()
	fctx, cancel := context.WithTimeout(ctx, time.Duration(left.Load()))
	defer cancel()
	_, err := r.git(fctx, slices.Concat([]string{"fetch", "--quiet"}, depth,
		[]string{"--refmap=", "--no-tags", "--no-write-fetch-head", "--recurse-submodules=no", "origin", "HEAD"})...)
	return err
}

// missingCommit is how git, whatever its language, names a commit it lacks.
const missingCommit = "Could not read "

// withHistory runs run, and again when it failed for a commit a shallow
// checkout lacks: after a fetch of what origin's default branch gained, which
// is all a push needs when only that moved, then after one of the whole
// history. Neither moves a ref.
func (r *Repo) withHistory(ctx context.Context, run func() error) error {
	err := run()
	if err == nil || !strings.Contains(err.Error(), missingCommit) {
		return err
	}
	if shallow, serr := r.git(ctx, "rev-parse", "--is-shallow-repository"); serr != nil || shallow != "true" {
		return err
	}
	ctx = ShareHistoryLimit(ctx)
	for _, depth := range [][]string{nil, {"--unshallow"}} {
		if ferr := r.fetchMissing(ctx, depth); ferr != nil {
			return fmt.Errorf("%w; fetching the history the checkout lacks: %v", err, ferr)
		}
		if err = run(); err == nil || !strings.Contains(err.Error(), missingCommit) {
			return err
		}
	}
	return err
}

// isAncestor reports whether a is an ancestor of b (or b itself). A commit
// the checkout does not have is no ancestor. Any other failure, a
// cancelled context or a timeout among them, is an error, never a "no".
// The agent can forge an ancestry with a replacement ref, a graft or a
// commit-graph: none is read (trueHistory).
func (r *Repo) isAncestor(ctx context.Context, a, b string) (bool, error) {
	err := r.readTrueHistory(ctx, new(bytes.Buffer), "merge-base", "--is-ancestor", "--end-of-options", a, b)
	switch {
	case err == nil:
		return true, nil
	case ctx.Err() != nil || exitCode(err) < 0:
		return false, err // cancelled, timed out, or git never ran
	case exitCode(err) == 1:
		return false, nil
	}
	// git fails (128) on a commit it does not have, on either side (origin's
	// tip may be one nobody fetched): no ancestor. Anything else is an error.
	for _, c := range []string{a, b} {
		if _, cerr := r.git(ctx, "--no-replace-objects", "cat-file", "-e", "--end-of-options", c+"^{commit}"); cerr != nil {
			if ctx.Err() == nil && exitCode(cerr) > 0 {
				return false, nil
			}
			return false, cerr
		}
	}
	return false, err
}

// exitCode is the exit status of the git that failed with err, or -1 when
// git did not run or was killed (a cancelled context, a timeout).
func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	var fe fencedExit
	if errors.As(err, &fe) {
		return int(fe)
	}
	return -1
}

// isNonFastForward reports whether git refused a push because the remote
// branch is not an ancestor of what was pushed.
func isNonFastForward(err error) bool {
	m := err.Error()
	return strings.Contains(m, "[rejected]") && (strings.Contains(m, "non-fast-forward") || strings.Contains(m, "fetch first"))
}

// urlHidden is an error whose text names the remote "origin" where git
// wrote its URL: the URL is the agent's to set, and a caller logs the text.
type urlHidden struct {
	err error
	url string
}

func (e *urlHidden) Error() string {
	msg := e.err.Error()
	for _, v := range urlVariants(e.url) {
		msg = strings.ReplaceAll(msg, v, "origin")
	}
	return msg
}
func (e *urlHidden) Unwrap() error { return e.err }

// minHiddenURL is the shortest URL text replaced in an error: a shorter one
// would mangle unrelated words.
const minHiddenURL = 8

// urlVariants are the spellings of url git may print, longest first: as
// given, with ".git" added or stripped, and with the credentials removed.
func urlVariants(url string) []string {
	bases := []string{url}
	if scheme, rest, ok := strings.Cut(url, "://"); ok {
		if at := strings.LastIndex(rest, "@"); at >= 0 && !strings.Contains(rest[:at], "/") {
			bases = append(bases, scheme+"://"+rest[at+1:], rest[at+1:])
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, b := range bases {
		for _, v := range []string{b, strings.TrimSuffix(b, ".git"), strings.TrimSuffix(b, ".git") + ".git"} {
			if len(v) >= minHiddenURL && !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

func hideURL(err error, url string) error {
	if err == nil || len(urlVariants(url)) == 0 {
		return err
	}
	return &urlHidden{err: err, url: url}
}
