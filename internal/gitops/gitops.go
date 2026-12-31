// Package gitops wraps the git CLI operations a run needs.
package gitops

import (
	"bufio"
	"bytes"
	"cmp"
	"compress/zlib"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// commitSHARE matches a full git object ID in hex: 40 characters (SHA-1)
// or 64 (SHA-256, git's newer, not yet default, object format) — never an
// abbreviation (git has no short-hash wire protocol: `git fetch origin
// <12-hex>` fails outright, "couldn't find remote ref") and never
// anything else: a rev accepted here reaches `git fetch origin <rev>` as
// a bare positional argument, and git itself accepts an option
// (--upload-pack=...) in that position, which a provider-supplied value
// (review mode's PRHead.SHA) must never be allowed to smuggle in.
var commitSHARE = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// ValidCommitSHA reports whether sha is a full, lower-hex git object ID —
// checked again here, right before the only two git calls (CheckoutDetached,
// Worktree) that ever take a caller-supplied rev, even though review mode
// (reviewmode.go, checkReviewPRs) already checks this once itself: this is
// the point nothing can reach `git fetch`/`git worktree add` without
// passing through, so a future caller that forgets review mode's own check
// is still covered.
func ValidCommitSHA(sha string) bool { return commitSHARE.MatchString(sha) }

// gitWaitDelay bounds how long a git invocation's Wait spends draining
// output after the git process itself has exited, or after ctx ends. A
// process git spawns can leave a descendant that inherits the stdout/stderr
// pipes and keeps them open. Repository hooks never run here (see noHooks),
// but the remote side's processes do: git's own `receive-pack`, unless
// receive.autogc is disabled on the remote, spawns a detached `git
// maintenance run --auto --quiet --detach` after nearly every push
// (confirmed with GIT_TRACE=1 against a real push; see
// internal/testutil.NewRemote, which disables it on the remotes tests
// create). Without a bound, Wait (and so this call) would hang until that
// leaked descendant closes them on its own, however long that takes (see
// internal/procgroup, which guards the same way for agent invocations). A
// real remote we don't control (M2's GitHub/Bitbucket) could still do this;
// unlike our own test remotes, we can't fix its config, so this bound is
// production's only defense.
const gitWaitDelay = 5 * time.Second

// Identity is the author and committer of commits made during a run whose
// provider names no account of its own. It is Fugaro's own name and an
// address in the reserved .invalid domain: no account owns a commit made
// under it, which is why a provider that does own an account (a GitHub App)
// hands the run that account's identity instead -- see BotIdentity.
var Identity = map[string]string{
	"GIT_AUTHOR_NAME":     "Fugaro",
	"GIT_AUTHOR_EMAIL":    "fugaro@users.noreply.invalid",
	"GIT_COMMITTER_NAME":  "Fugaro",
	"GIT_COMMITTER_EMAIL": "fugaro@users.noreply.invalid",
}

// BotIdentity is the commit identity of a git host's bot account: the
// account's login as the name, and its noreply address as the email, which is
// the form the host links a commit by -- GitHub attributes a commit to a
// GitHub App's bot account when the author and committer are
// "<id>+<login>@users.noreply.github.com" (dependabot[bot] commits as
// "49699333+dependabot[bot]@users.noreply.github.com"), and that link is what
// makes CLA Assistant and blame recognise a run's commits.
//
// An empty id or login is no identity at all, and returns nil: a caller that
// could not read the account keeps Identity rather than half an identity that
// owns nothing.
func BotIdentity(id, login string) map[string]string {
	if id == "" || login == "" {
		return nil
	}
	email := id + "+" + login + "@users.noreply.github.com"
	return map[string]string{
		"GIT_AUTHOR_NAME":     login,
		"GIT_AUTHOR_EMAIL":    email,
		"GIT_COMMITTER_NAME":  login,
		"GIT_COMMITTER_EMAIL": email,
	}
}

// IdentityFor returns the identity a run's commits carry: identity when the
// run has one of its own (a provider's bot account), else the default
// Identity.
func IdentityFor(identity map[string]string) map[string]string {
	if identity == nil {
		return Identity
	}
	return identity
}

// IdentityEnv returns Identity as KEY=VALUE pairs.
func IdentityEnv() []string { return IdentityEnvFor(nil) }

// IdentityEnvFor returns IdentityFor(identity) as KEY=VALUE pairs: the
// environment every git call a run makes is made under.
func IdentityEnvFor(identity map[string]string) []string {
	identity = IdentityFor(identity)
	out := make([]string, 0, len(identity))
	for _, k := range slices.Sorted(maps.Keys(identity)) {
		out = append(out, k+"="+identity[k])
	}
	return out
}

// ModelCredentialVars are the variables the runner keeps out of every git
// call (Repo.StripEnv): a command an agent-written .git/config makes git
// run must never see the model credential.
var ModelCredentialVars = []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_AUTH_TOKEN"}

// BudgetTokenEnv is internal/runner's BudgetTokenEnv: the marker the launcher
// writes into a launch's environment, whose value is the launch's seal key
// once the launcher seals (docs/budget-token-channel/spec.md §7.1). It is
// named here rather than imported because internal/runner imports this
// package, so the runner's constant is an alias of this one and the two
// cannot drift. See processEnv for why it is stripped.
const BudgetTokenEnv = "FUGARO_BUDGET_TOKEN"

// IdentityTicketEnv is identitywire.TicketEnv's name: the variable a Batch
// launch carries its ticket in, which is the secret the run presents at its
// claim (docs/batch-run-identity, R5, D3115). It is spelled here rather than
// imported because internal/identitywire depends on this package — so this
// package cannot import it, and the dependency is a cycle in the other
// direction — and the two are held together by a test (internal/runner's
// TestTheTicketHasOneName). See processEnv for why it is stripped.
const IdentityTicketEnv = "FUGARO_IDENTITY_TICKET"

// Repo is a git checkout. Env is added to the process environment for every git call.
type Repo struct {
	Dir string
	Env []string
	// CommitStamp, when set, is what a commit made through CommitAll or
	// CommitEmpty carries — its trailers and, when the launcher named one, its
	// author — and CommitHooks is the directory of the stamp hooks that read
	// it (stamp.go). The two are set together by the runner, whose own commits
	// are the run's and are stamped like the agent's (A3, D603).
	//
	// It is a function and not a Stamp because a run's rigor mode can rise
	// while the run is in flight (runner/rigor.go, roundRigor and
	// finalizeRigor): the Fugaro-Rigor of a commit is the mode the run had
	// reached when the commit was made (D601), and a value read once at
	// bootstrap would understate every commit made after a raise.
	//
	// An empty CommitHooks is the behaviour every other caller has had:
	// repository hooks off and nothing stamped. It is also what keeps the
	// stamp out of a run whose commits are not the run's — a review or an
	// artifact run (A3).
	CommitStamp func() Stamp
	CommitHooks string
	// StripEnv names variables that never reach git or anything git runs
	// (a core.fsmonitor command or a filter driver an agent wrote into
	// .git/config), whether they come from the process or from Env.
	StripEnv []string
	// WaitDelay replaces gitWaitDelay when it is set.
	WaitDelay time.Duration
	// Start is the commit the run started from, which origin and its LFS store
	// hold (pushLFS). "" is unknown.
	Start string
	// sent is every commit a push of this Repo moved a run branch to, or may
	// have, noted before the push, whose answer can be lost. Its value is the
	// newest commit it holds that something else had put on the branch, or "".
	sent map[string]string
	// fence and confined are set by confine alone.
	fence    []string
	confined bool
}

// confine is r for git commands that a live agent can make run its own: they
// start under fence, with no credential in their environment.
func (r *Repo) confine(fence []string) *Repo {
	c := *r
	c.fence, c.confined = fence, true
	return &c
}

// confinedEnv is an allow-list: the runner's environment holds secrets the agent does not have.
var confinedEnv = []string{"HOME", "PATH", "TMPDIR", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_NOSYSTEM", "GIT_TERMINAL_PROMPT", "GIT_NO_LAZY_FETCH"}

// Open returns the checkout at dir.
func Open(dir string, env []string) (*Repo, error) {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return nil, fmt.Errorf("%s is not a git checkout: %w", dir, err)
	}
	return &Repo{Dir: dir, Env: env}, nil
}

// HooksDir returns the directory git resolves this checkout's hooks to:
// core.hooksPath as the repository itself configured it, and git's default of
// $GIT_DIR/hooks when it configured none. It is what a stamp hook directory
// chains to (A3, constraint 2), read once by the runner at bootstrap so that
// each of the pass-throughs it writes does not spawn a git of its own.
//
// It is one of the two runner-owned calls made without noHooks — the other is
// gitCommit, which names the stamp's own hook directory instead — because
// reading the configuration noHooks overrides is the whole point of it, and a
// repository's core.hooksPath is where its hooks are. rev-parse is plumbing
// and runs no hook.
// The answer is made absolute here: rev-parse prints it relative to the
// directory it was run in, and the hooks that carry it run in the root of the
// working tree, not in the runner's own working directory.
func (r *Repo) HooksDir(ctx context.Context) (string, error) {
	var stdout bytes.Buffer
	if err := r.gitRun(ctx, r.processEnv(), nil, nil, &stdout, "rev-parse", "--git-path", "hooks"); err != nil {
		return "", err
	}
	dir := strings.TrimSpace(stdout.String())
	if dir == "" || filepath.IsAbs(dir) {
		return dir, nil
	}
	return filepath.Join(r.Dir, dir), nil
}

// GitDir returns the git directory git names for this checkout, absolute:
// where the per-checkout state a caller writes to belongs. It is not always
// <Dir>/.git — in a linked worktree .git is a FILE naming a directory
// elsewhere (the main repository's .git/worktrees/<name>) — so a caller that
// writes inside it asks git rather than joining a path.
//
// One caveat, for the artifact runner's exclude write (inputs/ in
// <GitDir>/info/exclude, design artifact-runs.md §4 step 5): git reads that
// file from the COMMON directory (`git rev-parse --git-common-dir`), which
// in a worktree is not the directory returned here. The runner is unaffected
// because only review mode makes a worktree (runner/reviewmode.go) and an
// artifact run never runs in one; a future caller writing an exclude from
// inside a worktree needs the common dir instead.
func (r *Repo) GitDir(ctx context.Context) (string, error) {
	return r.git(ctx, "rev-parse", "--absolute-git-dir")
}

// OpenOrClone returns the checkout at dir, cloning remote into it first if
// dir has none. In the container image the checkout is baked in.
func OpenOrClone(ctx context.Context, dir, remote string, env []string, strip ...string) (*Repo, error) {
	if r, err := Open(dir, env); err == nil {
		r.StripEnv = strip
		return r, nil
	}
	if remote == "" {
		return nil, fmt.Errorf("%s has no git checkout and no remote to clone", dir)
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return nil, err
	}
	parent := &Repo{Dir: filepath.Dir(dir), Env: env, StripEnv: strip}
	if _, err := parent.git(ctx, "clone", "--quiet", remote, dir); err != nil {
		return nil, err
	}
	return &Repo{Dir: dir, Env: env, StripEnv: strip}, nil
}

// CloneBlobless clones remote into dir as a blobless, single-branch partial
// clone of branch: git's `--filter=blob:none` downloads the commits and
// trees but no file contents, which a later checkout fetches for the files
// it actually needs. It is what a job with no derived image clones its
// repository with (design generic-tool.md §2, G4): nothing is baked into
// that job's image, so the start-up cost is this clone.
//
// The history stays complete — never a shallow `--depth 1`, which would
// break checkpoints, follow-ups and merge-base (design §2, G4) — and only
// branch's refs are fetched (`--single-branch`).
//
// It is --no-checkout, as design §2 spells the command, so the clone fetches
// refs alone and leaves no working tree: the checkout of the task's ref —
// CheckoutNewBranch for a first run, checkoutFollowUp for a follow-up, and
// for review mode, which has no branch of its own, a CheckoutRef of the base
// in the runner's bootstrap — is what fills the directory, and the blobs it
// needs are what git then fetches. Revisions nobody checked out — the base
// side of the branch's diff, the branch's own earlier commits, the base tip
// — are what the Prefetch* methods below bring in, for an agent whose git
// carries no credentials of its own.
//
// branch "" clones the remote's own default branch; the runner's bootstrap
// uses that, since the repository's git.base_branch is not readable until
// the checkout exists, and its FetchBase repairs origin/<base> right
// afterwards either way.
//
// dir is created by git, so it must not already be a repository; an empty
// directory is fine (what a container's /work/repo is before a clone job's
// first run clones into it), and its parent is created if absent.
// env and strip are OpenOrClone's: the credential variables, and the
// variables (the model credential) no git call may see.
func CloneBlobless(ctx context.Context, dir, remote, branch string, env []string, strip ...string) (*Repo, error) {
	if remote == "" {
		return nil, fmt.Errorf("cloning %s: no remote", dir)
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return nil, err
	}
	args := []string{"clone", "--quiet", "--filter=blob:none", "--no-checkout", "--single-branch"}
	if branch != "" {
		args = append(args, "--branch", branch)
	}
	// The `--` keeps a remote that looks like an option (a path beginning
	// with "-") from being read as one.
	args = append(args, "--", remote, dir)
	parent := &Repo{Dir: filepath.Dir(dir), Env: env, StripEnv: strip}
	if _, err := parent.git(ctx, args...); err != nil {
		return nil, err
	}
	return &Repo{Dir: dir, Env: env, StripEnv: strip}, nil
}

// noHooks is prepended to every runner-owned git invocation but the commits
// made through gitCommit, which put the stamp's own hook directory in its
// place. The runner's git is plumbing: a repository hook (husky, lint-staged,
// a pre-push test run) must never block bootstrap's checkout, finalize's
// commit or push, and --no-verify only skips pre-commit and commit-msg, not
// prepare-commit-msg, post-checkout, post-commit or pre-push. The agent's own
// git calls are unaffected; they run the hooks as usual.
var noHooks = []string{"-c", "core.hooksPath=" + os.DevNull}

func (r *Repo) git(ctx context.Context, args ...string) (string, error) {
	out, err := r.gitRaw(ctx, args...)
	return strings.TrimSpace(string(out)), err
}

// Environ is the environment of every git call on r: the process's, then Env,
// without the variables StripEnv names — and, whatever that list says, without
// the provider keys, BudgetTokenEnv and IdentityTicketEnv, which processEnv
// strips itself.
func (r *Repo) Environ() []string { return r.processEnv() }

// processEnv is the environment of every git call: the process's, then Env.
func (r *Repo) processEnv() []string {
	env := append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0"), r.Env...)
	if r.confined {
		return slices.DeleteFunc(append(env, "GIT_NO_LAZY_FETCH=1"), func(kv string) bool {
			k, _, _ := strings.Cut(kv, "=")
			return !slices.Contains(confinedEnv, k)
		})
	}
	// A provider key (FUGARO_PROVIDER_KEY_*) is the gateway's alone, and the
	// budget marker is the run's: no git call, and nothing git runs, ever sees
	// either, whatever StripEnv says. The marker is a secret as soon as the
	// launcher seals — its value is the launch's seal key, and whoever holds
	// it opens this run's token object (docs/budget-token-channel/spec.md
	// §7.1) — and an agent-written .git/config (core.fsmonitor, a filter
	// driver) is exactly a way to make git run a command of the agent's
	// choosing, which is why the model credential is stripped the same way.
	// This strip is hygiene, not a boundary: the run's own agent shares the
	// container and its user with the runner and can read the marker from the
	// runner's /proc regardless, so what it removes is one more place the
	// value would surface — a hook's environment, a command's dump of its own
	// env — not the agent's own reach (SECURITY.md, "What one run's agent can
	// reach"; docs/budget-token-channel/spec.md §7.1).
	//
	// The identity ticket goes with them (BR4, R7 of docs/batch-run-identity).
	// It is not a secret in the way the marker is — Batch prints a job's
	// variables itself, which D3115 accepts because the ticket alone claims
	// nothing — and Fugaro prints it nowhere: the runner registers it with its
	// redactor at the run's first moment, so no reason, record, comment or pull
	// request it writes can carry it. This strip is the other half of the same
	// rule, for the reason the marker's is: a launch carries the ticket in the
	// job's environment, and a command an agent-written .git/config makes git
	// run inherits that environment.
	return slices.DeleteFunc(env, func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return config.IsProviderKeyEnv(k) || k == BudgetTokenEnv || k == IdentityTicketEnv || slices.Contains(r.StripEnv, k)
	})
}

// gitRaw runs git and returns its stdout exactly as written.
func (r *Repo) gitRaw(ctx context.Context, args ...string) ([]byte, error) {
	var stdout bytes.Buffer
	if err := r.gitTo(ctx, &stdout, args...); err != nil {
		return nil, err
	}
	return stdout.Bytes(), nil
}

// gitTo runs git with its stdout going to out: gitRaw, for a command whose
// output is either wanted exactly as written (a file's bytes) or not wanted
// at all (a diff run only for the lazy object fetches it performs —
// io.Discard, since that output may be far too large to hold in memory).
func (r *Repo) gitTo(ctx context.Context, out io.Writer, args ...string) error {
	return r.gitIO(ctx, nil, out, args...)
}

// gitIn is git for a command fed its input on stdin (`--stdin`,
// `--batch-check`): one process for a list whatever its length, and a list
// that never reaches the command line, where ARG_MAX would cap it.
func (r *Repo) gitIn(ctx context.Context, in string, args ...string) (string, error) {
	var stdout bytes.Buffer
	err := r.gitIO(ctx, strings.NewReader(in), &stdout, args...)
	return strings.TrimSpace(stdout.String()), err
}

func (r *Repo) gitIO(ctx context.Context, in io.Reader, out io.Writer, args ...string) error {
	return r.gitRun(ctx, r.processEnv(), noHooks, in, out, args...)
}

// gitCommit is the git of a commit made through r: the stamp's hook directory
// in place of noHooks, and the stamp's own environment in place of the
// process's (StampEnv). The command-line configuration outranks the
// repository's own and the stamp's environment configuration alike
// (git-config(1)), which is why the directory travels in both and is the same
// one: the environment entries are what the hook reads its values from, and
// the -c is what makes that hook the one git runs.
//
// The stamp is read here, at the commit, and not when the caller set the
// field: it is what the commit carries now.
//
// A Repo with no CommitHooks commits as it always did — repository hooks off,
// nothing stamped.
func (r *Repo) gitCommit(ctx context.Context, args ...string) (string, error) {
	env, prefix := r.processEnv(), noHooks
	if r.CommitHooks != "" {
		var stamp Stamp
		if r.CommitStamp != nil {
			stamp = r.CommitStamp()
		}
		prefix = []string{"-c", "core.hooksPath=" + r.CommitHooks}
		env = StampEnv(stamp, r.CommitHooks, env)
	}
	var stdout bytes.Buffer
	// The commit is made against the branch's own HEAD, not against one a ref
	// the agent planted under refs/replace substitutes: every read this package
	// makes is replacement-blind for that reason, and the commit is a read too —
	// git decides from it what the commit carries, and whether there is anything
	// to commit at all.
	args = append([]string{"--no-replace-objects"}, args...)
	err := r.gitRun(ctx, env, prefix, nil, &stdout, args...)
	return strings.TrimSpace(stdout.String()), err
}

// gitRun is gitIO with the environment and the leading -c arguments named by
// the caller: gitIO's own are the process environment and noHooks.
func (r *Repo) gitRun(ctx context.Context, env, prefix []string, in io.Reader, out io.Writer, args ...string) error {
	cmd, err := r.Command(ctx, env, append(slices.Clone(prefix), args...)...)
	if err != nil {
		return err
	}
	cmd.WaitDelay = cmp.Or(r.WaitDelay, gitWaitDelay)
	cmd.Stdin = in
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = out, &stderr
	err = runCmd(ctx, cmd, r.fence)
	if err != nil && errors.Is(err, exec.ErrWaitDelay) && ctx.Err() == nil && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		// git itself exited 0; WaitDelay fired only because a leaked
		// descendant still held the output pipe open. git had already
		// finished writing everything it was going to write before it
		// exited, so stdout/stderr are complete — this is not a real
		// failure, just the forced pipe closure that unblocked Wait.
		err = nil
	}
	if err != nil {
		return fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// CheckoutNewBranch fetches ref from origin and points a fresh branch at it.
// Untracked files are removed but ignored ones (warm build caches) are kept.
func (r *Repo) CheckoutNewBranch(ctx context.Context, ref, branch string) error {
	if _, err := r.git(ctx, "fetch", "--quiet", "origin", ref); err != nil {
		return err
	}
	if _, err := r.git(ctx, "checkout", "--quiet", "-f", "-B", branch, "FETCH_HEAD"); err != nil {
		return err
	}
	_, err := r.git(ctx, "clean", "-fd", "--quiet")
	return err
}

// CheckoutRef checks out rev — a ref already in the repository, an
// origin/<branch> the caller fetched a moment before — with a detached HEAD
// and removes untracked files (ignored ones are kept, the same guarantee
// CheckoutNewBranch gives). Nothing is fetched: the point is a working tree
// over a ref that is already here, for the job that has none (a clone job's
// clone is --no-checkout, CloneBlobless) and no branch of its own to check
// out — review mode's base branch, which is what its configuration and its
// mise config are read from (runner.bootstrap). It detaches, never moving a
// local branch, because review mode's branch is a lock key, not a ref
// anything may push.
func (r *Repo) CheckoutRef(ctx context.Context, rev string) error {
	if _, err := r.git(ctx, "checkout", "--quiet", "-f", "--detach", rev); err != nil {
		return err
	}
	_, err := r.git(ctx, "clean", "-fd", "--quiet")
	return err
}

// The three Prefetch* methods below bring in file contents a reader of a
// clone job's checkout will ask for, so that whoever runs those commands
// next does not have to fetch them. They exist because a blobless clone
// (CloneBlobless) holds the file contents of one revision — the one a
// checkout brought in — and no others.
//
// Git fetches a missing blob lazily through the clone's promisor remote,
// which is a network call to origin, so it works only for a caller whose
// git carries credentials: the runner's does (Repo.Env), and the agent's
// deliberately does not (agent.env) in the two modes whose agent reads
// someone else's work — a follow-up and a review run. On a private
// repository an unfetched read there is `fatal: could not fetch <oid> from
// promisor remote` (review N1). The runner runs these instead, once, before
// the agent starts.
//
// Each is run with stdout discarded: what is wanted is not the output but
// the lazy fetches git performs while producing it. A diff exits 0 whether
// or not there are differences, so what its status reports is only whether
// the diff could be produced at all — which is exactly the failure these
// exist to prevent, and what an error from one of them means.
//
// What they do not cover: `git blame`, and `git show <rev>:<path>` for a
// revision no one fetched — the file contents of revisions outside these
// three sets. docs/checkout.md says so.

// PrefetchDiff brings in the file contents `git diff rev...head` needs: the
// base's side, at the merge base, of every file the branch changed. This is
// the command the review stage's prompt names, and the base side of it is
// what no checkout of the branch ever brings in.
func (r *Repo) PrefetchDiff(ctx context.Context, rev, head string) error {
	return r.prefetchDiff(ctx, rev+"..."+head)
}

// PrefetchCommits brings in the file contents the branch's own commits need:
// `git log -p rev..head`, `git show <a commit of the branch>` and
// `git diff HEAD~1` (review M2). A diff of the two endpoints does not touch
// them: the revisions in between, and so their versions of the files they
// changed, are missing until something reads them, which is what a reviewer
// reading a pull request commit by commit does.
func (r *Repo) PrefetchCommits(ctx context.Context, rev, head string) error {
	// --format= empties the commit header, so only the patches are produced.
	return r.gitTo(ctx, io.Discard, "log", "-p", "--no-color", "--no-ext-diff", "--no-textconv", "--format=", rev+".."+head, "--")
}

// PrefetchBaseDiff brings in `git diff rev head`'s two sides: the diff
// against where the base branch is now, rather than against the merge base
// (review M2). Its base side is missing whenever the base has moved on
// since the merge base, which is a two-dot diff a reviewer runs by habit.
func (r *Repo) PrefetchBaseDiff(ctx context.Context, rev, head string) error {
	return r.prefetchDiff(ctx, rev, head)
}

// prefetchDiff runs `git diff` over args for its fetches. --no-ext-diff and
// --no-textconv: the repository's own .gitattributes or config must not make
// this run a program, and neither is needed to bring the objects in.
func (r *Repo) prefetchDiff(ctx context.Context, args ...string) error {
	argv := []string{"diff", "--no-color", "--no-ext-diff", "--no-textconv"}
	argv = append(argv, args...)
	argv = append(argv, "--")
	return r.gitTo(ctx, io.Discard, argv...)
}

// lfsFiltersOff are -c overrides that keep git from running any
// externally-configured smudge/process/clean filter — in practice,
// git-lfs, wherever a prior `git lfs install` left it configured, locally
// or globally — while fetching or checking out a reviewed pull request's
// head (reviewmode.go, design generic-tool §3.6, G12). Review mode never
// builds or tests the checkout, so there is no reason to run whatever
// external command a fork's own .gitattributes points a filter at before
// stripClaudeConfig has had a chance to run, or at all.
var lfsFiltersOff = []string{"-c", "filter.lfs.process=", "-c", "filter.lfs.smudge=", "-c", "filter.lfs.clean=", "-c", "filter.lfs.required=false"}

// withLFSFiltersOff returns args with lfsFiltersOff's -c overrides first,
// as a fresh slice each call (never aliasing lfsFiltersOff's own backing
// array).
func withLFSFiltersOff(args ...string) []string {
	return append(append([]string{}, lfsFiltersOff...), args...)
}

// Submodule is one submodule a checkout declares in its .gitmodules: git's own
// name for it, and the URL git would fetch it from.
type Submodule struct {
	// Name is git's key for the submodule: the one piece of
	// "submodule.<Name>.url", which is where a nested fetch's route is written
	// (PointSubmoduleAt). It is the submodule's path for almost every
	// repository and need not be — .gitmodules names the path and the name
	// separately, and a repository that names them differently is why the two
	// are read apart here.
	Name string
	// URL is the URL the submodule is fetched from, resolved the way git
	// resolves it when it begins with "./" or "../" (resolveSubmoduleURL).
	URL string
}

// Submodules lists the submodules this checkout declares, in the order
// .gitmodules lists them, and nothing for a checkout that declares none. The
// URLs are resolved against the checkout's *configured* origin
// (OriginConfigURL) rather than the URL git reports for the remote: a remote
// the run's own environment rewrites (url.*.insteadOf, a proxied run's) is
// resolved by git against what the configuration says, not against the
// endpoint the rewrite produces.
//
// It reads the file in the working tree, so a caller reaches it only once the
// tree is there: a clone job's clone is --no-checkout (CloneBlobless), where
// .gitmodules is a blob in the revision and not yet a file, and Submodules
// answers "none" for it — which is a checkout that declares no submodule, not
// a checkout whose submodules the caller may skip. Nothing but a checkout
// fetches a submodule, so a caller that routes them (the runner's
// routeNestedFetches) is free to run after the checkout.
func (r *Repo) Submodules(ctx context.Context) ([]Submodule, error) {
	file := filepath.Join(r.Dir, ".gitmodules")
	if _, err := os.Stat(file); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	origin, err := r.OriginConfigURL(ctx)
	if err != nil {
		// A checkout with submodules and no origin at all reaches this: the
		// URLs that are relative to it cannot be resolved, and one that is not
		// is returned as the repository wrote it.
		origin = ""
	}
	out, err := r.gitRaw(ctx, "config", "--file", file, "-z", "--list")
	if err != nil {
		return nil, err
	}
	var subs []Submodule
	for _, entry := range strings.Split(string(out), "\x00") {
		key, value, ok := strings.Cut(entry, "\n")
		if !ok {
			continue
		}
		name, ok := strings.CutPrefix(key, "submodule.")
		if !ok {
			continue
		}
		if name, ok = strings.CutSuffix(name, ".url"); !ok {
			continue
		}
		subs = append(subs, Submodule{Name: name, URL: resolveSubmoduleURL(origin, value)})
	}
	return subs, nil
}

// resolveSubmoduleURL resolves a submodule URL the way git resolves one: a URL
// beginning with "./" or "../" — the shape almost every repository writes — is
// relative to the URL of the repository that declares it, and each "../"
// removes one path component of that URL, so "../lib.git" under a repository at
// acme/app.git is acme/lib.git.
//
// This is git's own chop and not a path join (submodule.c's relative_url, which
// `git submodule init` and every nested clone go through), because a resolution
// that differed from git's would have the run decide coverage for one
// repository while git fetched another: the component a "../" removes is the
// base URL's last "/" and nothing else, so one "../" too many cuts into the
// "//" of the scheme — git's own answer for "../../../../x/y.git" under an
// https base is "https:/x/y.git" — and one further cuts at the ":" of an
// scp-like remote (git@bitbucket.org:acme/app.git) and joins with the ":" back.
// A base with nothing left to cut leaves the URL as the repository wrote it,
// which reaches the caller as one no remote can be resolved against — git dies
// here ("cannot strip one component off url") for the base shapes it holds
// relative, and a run that refused the whole checkout for a submodule URL git
// would have refused anyway is the worse of the two. The joined result loses
// one trailing "/", which is what git does to it, and nothing else is cleaned:
// an absolute URL is returned exactly as written, trailing slash and all.
//
// A base that is a local path — a local run's checkout, which routeNestedFetches
// never routes — is chopped and joined the same way and keeps its leading "/",
// and an empty base leaves the URL as written.
func resolveSubmoduleURL(origin, raw string) string {
	if !strings.HasPrefix(raw, "./") && !strings.HasPrefix(raw, "../") {
		return raw
	}
	if origin == "" {
		return raw
	}
	out, rest := strings.TrimSuffix(origin, "/"), raw
	colon := false
	for {
		switch {
		case strings.HasPrefix(rest, "../"):
			rest = rest[3:]
			i := strings.LastIndex(out, "/")
			if i < 0 {
				if i = strings.LastIndex(out, ":"); i < 0 {
					return raw
				}
				colon = true
			}
			out = out[:i]
		case strings.HasPrefix(rest, "./"):
			rest = rest[2:]
		default:
			if colon {
				return strings.TrimSuffix(out+":"+rest, "/")
			}
			return strings.TrimSuffix(out+"/"+rest, "/")
		}
	}
}

// OriginConfigURL returns the URL this checkout's origin is *configured* with,
// as the configuration spells it. It is not OriginURL: git applies the
// url.*.insteadOf rules to that read, so on a proxied run it answers with this
// execution's loopback endpoint — while what a URL the repository itself
// declares is resolved against (a submodule's, an LFS endpoint's) is the remote
// as it is written.
func (r *Repo) OriginConfigURL(ctx context.Context) (string, error) {
	return r.git(ctx, "config", "--get", "remote.origin.url")
}

// PointSubmoduleAt sends one submodule's fetch to url, in the checkout's own
// configuration: submodule.<name>.url, which git reads in preference to the URL
// .gitmodules declares and which `git submodule init` writes and never
// overwrites. The tracked file is left exactly as the repository wrote it, so a
// route a run installs is the run's own environment and never a change of the
// work it commits.
func (r *Repo) PointSubmoduleAt(ctx context.Context, name, url string) error {
	_, err := r.git(ctx, "config", "submodule."+name+".url", url)
	return err
}

// PointLFSAt points this checkout's LFS endpoint at url: lfs.url, the key
// git-lfs reads in preference to the endpoint it derives from the remote, so
// the smudge, clean and process filters a `git lfs install` left configured
// fetch this checkout's objects from there. The checkout's own configuration
// also outranks a .lfsconfig the repository commits — measured with
// `git lfs env` against a checkout carrying both (git-lfs 3.6.1: it reports
// the local lfs.url) — which is the other reason the route is written here
// and not into a file the repository's own content decides.
func (r *Repo) PointLFSAt(ctx context.Context, url string) error {
	if _, err := r.git(ctx, "config", "lfs.url", url); err != nil {
		return err
	}
	// git-lfs reads lfs.pushurl before lfs.url for an upload, and takes it
	// from a committed .lfsconfig; a local one outranks that file.
	_, err := r.git(ctx, "config", "lfs.pushurl", url)
	return err
}

// CheckoutDetached fetches rev (a commit, full, never abbreviated — see
// ValidCommitSHA) from origin and checks it out with a detached HEAD,
// review mode's single-pull-request case (design generic-tool §3.6, G12):
// the commit is never a branch of its own, and gitprov.Provider.FetchPRHead
// already named the exact one to read, so this never resolves a ref of its
// own. Untracked files are removed but ignored ones (warm build caches)
// are kept, the same as CheckoutNewBranch. Filters (lfsFiltersOff) are off
// for the fetch and the checkout, the two steps that could run one.
func (r *Repo) CheckoutDetached(ctx context.Context, rev string) error {
	if !ValidCommitSHA(rev) {
		return fmt.Errorf("checking out %s: not a full commit hash", safetext.OneLine(rev))
	}
	if _, err := r.git(ctx, withLFSFiltersOff("fetch", "--quiet", "origin", rev)...); err != nil {
		return err
	}
	if _, err := r.git(ctx, withLFSFiltersOff("checkout", "--quiet", "-f", "--detach", "FETCH_HEAD")...); err != nil {
		return err
	}
	_, err := r.git(ctx, "clean", "-fd", "--quiet")
	return err
}

// Worktree fetches rev from origin and adds it as a detached worktree at
// dir: review mode's pick case (design generic-tool §3.6, G12), one
// directory per pull request it compares, so the reviewer can read every
// attempt at once. dir's parent must already exist. Filters (lfsFiltersOff)
// are off for the fetch and the worktree add, the two steps that could run
// one.
//
// dir is removed first, and any worktree administration left over for it
// pruned, so a dir left behind by an earlier run on the same warm
// container or retried execution (reviewDir's own doc: pick's checkouts
// are not part of the image or clone that gets reset between runs the way
// r.d.WorkDir itself is) does not make `worktree add` fail outright — the
// same reuse `CheckoutDetached`'s own force checkout and clean already
// handle for the single-pull-request case, just reached a different way
// here since a worktree's target directory, unlike a checked-out branch,
// cannot simply be overwritten in place.
func (r *Repo) Worktree(ctx context.Context, rev, dir string) error {
	if !ValidCommitSHA(rev) {
		return fmt.Errorf("adding a worktree at %s: not a full commit hash", safetext.OneLine(rev))
	}
	if _, err := r.git(ctx, withLFSFiltersOff("fetch", "--quiet", "origin", rev)...); err != nil {
		return err
	}
	return r.addWorktree(ctx, "FETCH_HEAD", dir)
}

// LocalWorktree adds sha, a commit already in the checkout, as a detached
// worktree at dir, replacing what is there. It fetches nothing, and LFS files
// stay pointers. git runs under fence, an argv prefix that may be empty, with
// no credential: a live agent can plant a command after Harden looked.
func (r *Repo) LocalWorktree(ctx context.Context, fence []string, sha, dir string) error {
	if !ValidCommitSHA(sha) {
		return fmt.Errorf("adding a worktree at %s: not a full commit hash", safetext.OneLine(sha))
	}
	r = r.confine(fence)
	if err := r.addWorktree(ctx, sha, dir, "--no-checkout"); err != nil {
		return err
	}
	return r.fillWorktree(ctx, sha, dir)
}

// fillWorktree writes sha's files, and the index, of the empty worktree at
// dir. git runs on a new, empty repository that borrows only the checkout's
// objects: the agent can write the checkout's config and info/attributes, and
// either changes what a file's bytes become.
func (r *Repo) fillWorktree(ctx context.Context, sha, dir string) error {
	w := *r
	w.Dir = dir
	paths, err := w.git(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index", "--git-path", "objects")
	if err != nil {
		return err
	}
	index, objects, _ := strings.Cut(paths, "\n")
	own, err := os.MkdirTemp("", "fugaro-checkout-")
	if err != nil {
		return fmt.Errorf("making a repository for the checkout: %w", err)
	}
	defer os.RemoveAll(own)
	format := "sha1"
	if len(sha) == 64 {
		format = "sha256"
	}
	if _, err := w.git(ctx, "init", "--quiet", "--bare", "--template=", "--object-format="+format, own); err != nil {
		return err
	}
	env, prefix := w.trueHistory()
	env = append(env, "GIT_DIR="+own, "GIT_WORK_TREE="+dir, "GIT_OBJECT_DIRECTORY="+objects, "GIT_INDEX_FILE="+index)
	return w.gitRun(ctx, env, prefix, nil, nil, withLFSFiltersOff("-c", "core.attributesFile="+os.DevNull, "read-tree", "--reset", "-u", sha)...)
}

func (r *Repo) addWorktree(ctx context.Context, rev, dir string, opts ...string) error {
	if err := r.removeWorktree(ctx, dir); err != nil {
		return err
	}
	// The agent can write refs/replace and a sparse checkout: another tree, or part of one.
	args := append([]string{"-c", "core.sparseCheckout=false", "--no-replace-objects", "worktree", "add", "--quiet", "--detach"}, opts...)
	_, err := r.git(ctx, withLFSFiltersOff(append(args, dir, rev)...)...)
	return err
}

// RemoveWorktree removes the worktree at dir and its administration. A dir
// that is no worktree, or is not there, is no error. git runs as LocalWorktree's
// does, and a cancelled ctx does not stop it.
func (r *Repo) RemoveWorktree(ctx context.Context, fence []string, dir string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), removeWorktreeTimeout)
	defer cancel()
	return r.confine(fence).removeWorktree(ctx, dir)
}

const removeWorktreeTimeout = 30 * time.Second

func (r *Repo) removeWorktree(ctx context.Context, dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("removing the worktree %s: %w", dir, err)
	}
	// Not prune: it empties whatever a link the agent put in .git/worktrees names.
	// Twice --force, as a git killed inside `worktree add` leaves its entry locked.
	_, err := r.git(ctx, "worktree", "remove", "--force", "--force", dir)
	if exitCode(err) == 128 { // no such worktree
		return nil
	}
	return err
}

// FetchBase updates origin/<base>, which AheadOf and the reviewer diff against.
func (r *Repo) FetchBase(ctx context.Context, base string) error {
	_, err := r.git(ctx, "fetch", "--quiet", "origin", "+refs/heads/"+base+":refs/remotes/origin/"+base)
	return err
}

// DefaultBranch asks origin which branch its HEAD names (the repository's
// default branch), so it is never a name the checked-out files chose.
func (r *Repo) DefaultBranch(ctx context.Context) (string, error) {
	out, err := r.git(ctx, "ls-remote", "--symref", "origin", "HEAD")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		if ref, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
			if name, _, ok := strings.Cut(ref, "\tHEAD"); ok && name != "" {
				return name, nil
			}
		}
	}
	return "", fmt.Errorf("origin does not say which branch is its default")
}

// HeadSHA returns the commit HEAD points at.
func (r *Repo) HeadSHA(ctx context.Context) (string, error) {
	return r.git(ctx, "rev-parse", "HEAD")
}

// IsClean reports whether the working tree has no changes and no untracked
// files. Replacement refs are ignored: `git status` compares the index against
// the tree of HEAD's commit, so a refs/replace/<sha> the agent plants in the
// checkout it writes makes a clean tree read as changed (and the other way
// round), and the callers that decide what to commit have to see the tree this
// checkout actually has. Ignored files stay outside it: an accepted risk (D4305).
func (r *Repo) IsClean(ctx context.Context) (bool, error) {
	changed, err := r.treeChanges(ctx, "--untracked-files=normal")
	return err == nil && len(changed) == 0, err
}

// TrackedChanges names the tracked files that differ from HEAD, without submodules, whose checkout a rebase leaves behind.
func (r *Repo) TrackedChanges(ctx context.Context) ([]string, error) {
	return r.treeChanges(ctx, "--untracked-files=no", "--ignore-submodules=all")
}

// treeChanges reads the checkout against HEAD in an index and an object directory of
// its own. The checkout's index only ever answers "changed": that reading is the cheap one.
func (r *Repo) treeChanges(ctx context.Context, statusArgs ...string) (changed []string, err error) {
	dir, err := os.MkdirTemp("", "fugaro-index-")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	objects := filepath.Join(dir, "objects")
	if err := os.Mkdir(objects, 0o700); err != nil {
		return nil, err
	}
	// Only the copies copyObjects verified: no alternate and no lazy fetch adds another.
	env := append(r.processEnv(), "GIT_OBJECT_DIRECTORY="+objects, "GIT_ALTERNATE_OBJECT_DIRECTORIES=", "GIT_NO_LAZY_FETCH=1")
	fresh := append(slices.Clone(env), "GIT_INDEX_FILE="+filepath.Join(dir, "index"))
	git := func(env []string, in string, args ...string) ([]string, error) {
		var out bytes.Buffer
		err := r.gitRun(ctx, env, append(slices.Clone(noHooks), "--work-tree=.", "--no-optional-locks", "--no-replace-objects",
			"-c", "core.fsmonitor=false", "-c", "core.fileMode=true", "-c", "core.symlinks=true",
			"-c", "core.attributesFile="+os.DevNull, "-c", "attr.tree=HEAD", "-c", "core.commitGraph=false", "-c", "core.splitIndex=false"), strings.NewReader(in), &out, args...)
		return nulPaths(out.Bytes()), err
	}
	// No commit carries these attributes.
	attrs, err := r.git(ctx, "rev-parse", "--git-path", "info/attributes")
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(attrs) {
		attrs = filepath.Join(r.Dir, attrs)
	}
	// Lstat: a link or a pipe there is no empty file, whatever size it gives.
	if st, err := os.Lstat(attrs); err == nil && (st.Size() > 0 || !st.Mode().IsRegular()) {
		return []string{".git/info/attributes"}, nil
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	type entry struct{ mode, kind, id, path string }
	list := func(env []string) (entries []entry, err error) {
		lines, err := git(env, "", "ls-tree", "-r", "-t", "-z", "HEAD")
		for _, l := range lines {
			meta, p, _ := strings.Cut(l, "\t")
			f := strings.Fields(meta)
			if len(f) != 3 {
				return nil, fmt.Errorf("git ls-tree answered %q", l)
			}
			entries = append(entries, entry{f[0], f[1], f[2], p})
		}
		return entries, err
	}
	head, err := git(r.processEnv(), "", "rev-parse", "HEAD", "HEAD^{tree}")
	if err != nil {
		return nil, err
	}
	need := strings.Fields(strings.Join(head, ""))
	entries, err := list(r.processEnv())
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.kind == "tree" {
			need = append(need, e.id)
		}
	}
	if err := r.copyObjects(ctx, objects, need); err != nil {
		return nil, err
	}
	// Listed again: only a verified tree says which blobs the reading needs.
	if entries, err = list(env); err != nil {
		return nil, err
	}
	need = nil
	var tracked []string
	blobs := map[string]string{}
	for _, e := range entries {
		if e.kind == "tree" {
			continue
		}
		tracked = append(tracked, e.path)
		if e.kind == "blob" {
			blobs[e.path] = e.id
			if e.mode == "120000" || path.Base(e.path) == ".gitattributes" {
				need = append(need, e.id)
			}
		}
	}
	if err := r.copyObjects(ctx, objects, need); err != nil {
		return nil, err
	}
	if _, err := git(fresh, "", "read-tree", "HEAD"); err != nil {
		return nil, err
	}
	// asWritten reports whether every path is the file a checkout of HEAD writes.
	asWritten := func(paths []string) (bool, error) {
		// shortcut: at most 1000 files are written out to compare, raise it if an honest checkout holds more.
		if len(paths) > 1000 {
			return false, nil
		}
		var ids []string
		for _, p := range paths {
			if blobs[p] == "" { // a submodule
				return false, nil
			}
			ids = append(ids, blobs[p])
		}
		if err := r.copyObjects(ctx, objects, ids); err != nil {
			return false, err
		}
		out, err := os.MkdirTemp(dir, "")
		if err != nil {
			return false, err
		}
		defer os.RemoveAll(out)
		// No LFS program: it may not reach the network here.
		if _, err := git(fresh, strings.Join(paths, "\x00")+"\x00",
			"-c", "filter.lfs.required=false", "-c", "filter.lfs.process=", "-c", "filter.lfs.smudge=",
			"checkout-index", "-z", "--stdin", "--prefix="+out+"/"); err != nil {
			return false, nil
		}
		for _, p := range paths {
			if !sameFile(filepath.Join(r.Dir, p), filepath.Join(out, p)) {
				return false, nil
			}
		}
		return true, nil
	}
	status := append([]string{"status", "--porcelain", "--no-renames", "-z"}, statusArgs...)
	// A file is unchanged if it matches HEAD after its attributes' conversion, byte for byte, or as a checkout writes it.
	differs := func(env []string) ([]string, error) {
		entries, err := git(env, "", status...)
		if err != nil || len(entries) == 0 {
			return nil, err
		}
		none, err := r.git(ctx, "hash-object", "-t", "tree", os.DevNull)
		if err != nil {
			return nil, err
		}
		raw, err := git(env, "", append([]string{"--attr-source=" + none}, status...)...)
		var exit *exec.ExitError
		switch {
		case errors.As(err, &exit) && exit.ExitCode() == 129:
			raw = entries // git before 2.41 has no --attr-source
		case err != nil:
			return nil, err
		}
		var paths []string
		edits := true
		for _, e := range entries {
			if slices.Contains(raw, e) {
				paths = append(paths, e[3:])
				edits = edits && e[:2] == " M"
			}
		}
		if edits && len(paths) > 0 {
			if same, err := asWritten(paths); err != nil || same {
				return nil, err
			}
		}
		return paths, ctx.Err()
	}
	if changed, err := differs(env); err != nil || len(changed) > 0 {
		return changed, err
	}
	if changed, err := git(env, "", "diff", "--cached", "--ita-visible-in-index", "--ignore-submodules=none", "--name-only", "-z", "HEAD"); err != nil || len(changed) > 0 {
		return changed, err
	}
	if changed, err := differs(fresh); err != nil || len(changed) > 0 {
		return changed, err
	}
	return nil, r.readable(tracked)
}

// copyObjects writes the checkout's objects into the object directory dir. It fails
// unless each hashes to its id, which git does not check when it reads one.
func (r *Repo) copyObjects(ctx context.Context, dir string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	pr, pw := io.Pipe()
	defer pr.Close()
	go func() {
		pw.CloseWithError(r.gitRun(ctx, append(r.processEnv(), "GIT_NO_LAZY_FETCH=1"), append(slices.Clone(noHooks), "--no-replace-objects"),
			strings.NewReader(strings.Join(ids, "\n")+"\n"), pw, "cat-file", "--batch", "--buffer"))
	}()
	out := bufio.NewReader(pr)
	z, err := zlib.NewWriterLevel(nil, zlib.BestSpeed)
	if err != nil {
		return err
	}
	for _, id := range ids {
		head, err := out.ReadString('\n')
		if err != nil {
			return fmt.Errorf("reading object %s: %w", id, err)
		}
		f := strings.Fields(head)
		if len(f) != 3 || f[0] != id {
			return fmt.Errorf("reading object %s: git answered %q", id, strings.TrimSpace(head))
		}
		size, err := strconv.ParseInt(f[2], 10, 64)
		if err != nil {
			return fmt.Errorf("reading object %s: %w", id, err)
		}
		h := sha1.New()
		if len(id) == 2*sha256.Size {
			h = sha256.New()
		}
		loose := filepath.Join(dir, id[:2], id[2:])
		if err := os.MkdirAll(filepath.Dir(loose), 0o700); err != nil {
			return err
		}
		file, err := os.Create(loose)
		if err != nil {
			return err
		}
		z.Reset(file)
		w := io.MultiWriter(h, z)
		_, errHead := fmt.Fprintf(w, "%s %d\x00", f[1], size)
		_, errBody := io.CopyN(w, out, size)
		if err := errors.Join(errHead, errBody, z.Close(), file.Close()); err != nil {
			return fmt.Errorf("copying object %s: %w", id, err)
		}
		if hex.EncodeToString(h.Sum(nil)) != id {
			return fmt.Errorf("object %s does not match its id", id)
		}
		if _, err := out.Discard(1); err != nil {
			return fmt.Errorf("reading object %s: %w", id, err)
		}
	}
	if _, err := out.ReadByte(); err != io.EOF {
		return fmt.Errorf("reading objects: %w", cmp.Or(err, errors.New("git answered more than was asked")))
	}
	return nil
}

// sameFile reports whether a and b are regular files with one content and one executable bit.
func sameFile(a, b string) bool {
	sa, errA := os.Lstat(a)
	sb, errB := os.Lstat(b)
	if errA != nil || errB != nil || !sa.Mode().IsRegular() || !sb.Mode().IsRegular() ||
		sa.Size() != sb.Size() || (sa.Mode()^sb.Mode())&0o100 != 0 {
		return false
	}
	ca, errA := os.ReadFile(a)
	cb, errB := os.ReadFile(b)
	return errA == nil && errB == nil && bytes.Equal(ca, cb)
}

// readable fails on a tracked path or directory that cannot be read, which git
// status skips; one that is missing it does report.
func (r *Repo) readable(paths []string) error {
	seen := map[string]bool{}
	for _, p := range paths {
		if _, err := os.Lstat(filepath.Join(r.Dir, p)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		for d := filepath.Dir(p); !seen[d]; d = filepath.Dir(d) {
			seen[d] = true
			if f, err := os.Open(filepath.Join(r.Dir, d)); err == nil {
				f.Close()
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

// CommitAll commits every change, skipping repository hooks, under the stamp
// CommitHooks and CommitStamp name (gitCommit). It reports whether there was
// anything to commit.
func (r *Repo) CommitAll(ctx context.Context, msg string) (bool, error) {
	if _, err := r.git(ctx, "add", "-A"); err != nil {
		return false, err
	}
	// Plain status, not IsClean: an entry git skips leaves nothing to commit.
	if out, err := r.git(ctx, "--no-replace-objects", "status", "--porcelain"); err != nil || out == "" {
		return false, err
	}
	_, err := r.gitCommit(ctx, "commit", "--quiet", "--no-verify", "-m", msg)
	return err == nil, err
}

// NewPaths lists the paths the checkout holds that no commit has and that a
// commit would carry: the untracked ones git would add (`git ls-files --others
// --exclude-standard`, ignored ones aside) and the ones the index holds that HEAD
// does not (`git diff --name-only --no-renames --diff-filter=AT HEAD`, the working
// tree against HEAD, which sees a file added with `git add -N` as well). Both read
// NUL-separated, so a path with a newline in it survives.
//
// The second listing is not an afterthought: a file the agent `git add`-ed and
// never committed is new all the same, is absent from `--others` because it is
// in the index, and is exactly what a commit would carry first. `T` is in the
// filter beside `A` for the same reason: a typechange is a path HEAD and the
// checkout disagree about the *kind* of, so one of the two entries is a symlink
// or a gitlink, which holds no bytes at that path. Where that entry is HEAD's —
// the base tracks a symlink or a submodule — the file the checkout holds there
// is one no commit has, and `git add -A` carries it as it carries an addition;
// where that entry is the checkout's, the path is a symlink the caller reads as
// the path name it commits (stray.go's rule, which reads it rather than refusing
// it). A path in
// neither listing is one the base commit already holds a *file* at — the run's
// own, however much it changed — or one git ignores, which `git add -A` skips
// the same way, so a path this call does not return cannot reach the commit
// either.
func (r *Repo) NewPaths(ctx context.Context) ([]string, error) {
	untracked, err := r.gitRaw(ctx, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	// Read with replacement refs ignored, as IsClean and CommitAllExcept are:
	// what is staged is the index this checkout has, not the one a ref the
	// agent planted makes HEAD's tree claim.
	// No --cached: an intent-to-add entry (`git add -N`) is hidden from
	// `diff --cached` and is in the index, so neither listing would name it, and
	// --no-renames keeps a new file that merely resembles a deleted tracked one
	// an addition rather than a rename the filter drops.
	staged, err := r.gitRaw(ctx, "--no-replace-objects", "diff", "--name-only", "--no-renames", "--diff-filter=AT", "-z", "HEAD")
	if err != nil {
		return nil, err
	}
	return append(nulPaths(untracked), nulPaths(staged)...), nil
}

// nulPaths splits one NUL-separated git listing into paths.
func nulPaths(out []byte) []string {
	var paths []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}

// CommitAllExcept is CommitAll with the named paths held back: everything is
// staged as usual — including them, since that is the only way to see whether
// anything is left to commit — and they are then taken out of the index
// again, so the commit never carries them and they stay untracked in the tree
// where whoever reads the run can find them.
//
// The paths are literals (--literal-pathspecs): a file's own name is data, and
// one beginning with a colon or holding a wildcard would otherwise be read as
// a pathspec's magic (the review diff passes its paths the same way,
// reviewinput.go). They must be relative to the repository root, as NewPaths
// returns them, and the commit is stamped like CommitAll's.
func (r *Repo) CommitAllExcept(ctx context.Context, msg string, except []string) (bool, error) {
	if len(except) == 0 {
		return r.CommitAll(ctx, msg)
	}
	if _, err := r.git(ctx, "add", "-A"); err != nil {
		return false, err
	}
	// The reset is replacement-blind too: `git reset -- <path>` takes the entry
	// it writes back into the index from HEAD's tree, so with a planted ref in
	// place it would put the very path being held back into the index again.
	unstaged := append([]string{"--no-replace-objects", "--literal-pathspecs", "reset", "-q", "--"}, except...)
	if _, err := r.git(ctx, unstaged...); err != nil {
		return false, err
	}
	// Read with replacement refs ignored, as IsClean is: what is committed is
	// the index this checkout has, not the one a ref the agent planted makes
	// HEAD's tree claim. The listing is NUL-separated like NewPaths': the
	// question here is only whether it is empty, and a path with a newline in
	// it must not decide that answer.
	staged, err := r.gitRaw(ctx, "--no-replace-objects", "diff", "--cached", "--name-only", "-z")
	if err != nil {
		return false, err
	}
	if len(nulPaths(staged)) == 0 {
		return false, nil
	}
	_, err = r.gitCommit(ctx, "commit", "--quiet", "--no-verify", "-m", msg)
	return err == nil, err
}

// RestorePaths puts each path back to its content at rev, removing one rev
// does not hold, and commits only those paths (stamped like CommitAll's),
// leaving anything else staged or changed as it was. The paths are literals
// relative to the root, as ChangedPaths returns them. A submodule path is
// refused, so the push it guards fails rather than carry the change.
func (r *Repo) RestorePaths(ctx context.Context, rev, msg string, paths []string) error {
	from := make([]PathRev, len(paths))
	for i, p := range paths {
		from[i] = PathRev{Path: p, Rev: rev}
	}
	return r.RestorePathsFrom(ctx, msg, from)
}

// PathRev names a path and the commit RestorePathsFrom puts it back to.
type PathRev struct{ Path, Rev string }

// RestorePathsFrom is RestorePaths with a commit of its own for each path, all
// in one commit.
func (r *Repo) RestorePathsFrom(ctx context.Context, msg string, from []PathRev) error {
	paths := make([]string, len(from))
	for i, f := range from {
		paths[i] = f.Path
		rev, p := f.Rev, f.Path
		if !IsFullSHA(rev) {
			return fmt.Errorf("refusing to restore from %q: not a full commit SHA", rev)
		}
		if entry, err := r.TreeEntry(ctx, rev, p); err != nil {
			return err
		} else if strings.HasPrefix(entry, "160000 ") {
			// commit --only reads a gitlink from the working tree, where no
			// submodule is checked out: it cannot be put back this way.
			return fmt.Errorf("cannot restore %s: it is a submodule", p)
		} else if entry != "" {
			_, err = r.git(ctx, "--no-replace-objects", "--literal-pathspecs", "checkout", "--no-overlay", rev, "--", p)
			if err != nil {
				return err
			}
			continue
		}
		if _, err := r.git(ctx, "--literal-pathspecs", "rm", "-q", "-f", "--ignore-unmatch", "--", p); err != nil {
			return err
		}
	}
	_, err := r.gitCommit(ctx, append([]string{"--literal-pathspecs", "commit", "--quiet", "--no-verify", "-m", msg, "--only", "--"}, paths...)...)
	return err
}

// CommitEmpty makes a commit with no changes, so a PR can exist for a branch
// where the agent committed nothing. It is stamped like CommitAll's.
func (r *Repo) CommitEmpty(ctx context.Context, msg string) error {
	_, err := r.gitCommit(ctx, "commit", "--quiet", "--no-verify", "--allow-empty", "-m", msg)
	return err
}

// ResetTo resets HEAD and the working tree to ref (a commit, never a
// symbolic ref the command being discarded could itself have moved —
// gate.go passes the commit it read before running commands.fix, not
// "HEAD", which a fix that committed on its own would have moved out from
// under a literal HEAD reset), discarding every change to a tracked file —
// including any commit the discarded command made on top of ref — then
// removes untracked files and directories (git clean -fd, never -x):
// anything git already ignores — a warm dependency cache, a restored
// toolchain — survives, the same guarantee CheckoutNewBranch's own clean
// -fd gives a fresh checkout. Used when a command's output, or its own
// history, cannot be trusted (gate.go: commands.fix timed out, failed, or
// committed on its own).
//
// The reset runs with --no-replace-objects: the agent writes the checkout's
// own .git, so a refs/replace/<sha> it plants for ref would otherwise decide
// the tree this puts the working tree at — the caller resets to a commit the
// runner made itself and means that commit's own tree. The clean that follows
// reads no object and needs none.
func (r *Repo) ResetTo(ctx context.Context, ref string) error {
	if _, err := r.git(ctx, "--no-replace-objects", "reset", "--quiet", "--hard", ref); err != nil {
		return err
	}
	_, err := r.git(ctx, "clean", "-fd", "--quiet")
	return err
}

// AheadOf counts commits on HEAD that origin/<base> does not have.
func (r *Repo) AheadOf(ctx context.Context, base string) (int, error) {
	return r.countAhead(ctx, base, "HEAD")
}

// CountAhead counts the commits of until that origin/<base> does not have.
// A checkpoint asks about the tip it read, never about HEAD, which the
// agent may have moved since, so until must be a full commit SHA.
func (r *Repo) CountAhead(ctx context.Context, base, until string) (int, error) {
	if !IsFullSHA(until) {
		return 0, fmt.Errorf("refusing to count the commits of %q: not a full commit SHA", until)
	}
	return r.countAhead(ctx, base, until)
}

func (r *Repo) countAhead(ctx context.Context, base, until string) (int, error) {
	out, err := r.git(ctx, "rev-list", "--count", "--end-of-options", "origin/"+base+".."+until)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(out)
}

// CommitsAhead counts the commits HEAD has that since does not and, when
// except holds anything, that none of except does either: the commits of a
// run's own work, since being the commit the run was cut from and except
// the bases the run works from, whose own commits — a base the agent merged
// or rebased into the branch — are theirs and not the run's. There is more
// than one of those (the run's base of work and the branch its
// configuration came from), and each is the only one that leaves out its
// own commits: measuring against one of them alone counts the other's,
// and measuring against the configuration's base alone counts every commit
// of the ref a run was started from (--ref console with base_branch main),
// so "the agent made no commits" could never fire there.
//
// Each is a commit or a plain ref name, never a moving ref such as HEAD:
// the agent controls the checkout while a stage runs (checkpoint.go's C6a).
// An except the checkout cannot resolve (a base commit the agent never
// fetched) is left out on its own (ReadableBounds), and the others still
// subtract theirs, which counts more rather than failing. Replace refs are
// the agent's too, so they are not honoured.
func (r *Repo) CommitsAhead(ctx context.Context, since string, except ...string) (int, error) {
	except = r.ReadableBounds(ctx, except)
	revs := []string{"--no-replace-objects", "rev-list", "--count", "--end-of-options", since + "..HEAD"}
	for _, e := range except {
		revs = append(revs, "^"+e)
	}
	out, err := r.git(ctx, revs...)
	if err != nil {
		if len(except) > 0 {
			return r.CommitsAhead(ctx, since)
		}
		return 0, err
	}
	return strconv.Atoi(out)
}

// OriginHeads returns the commits origin's branches point at now, read
// from origin itself (`ls-remote --heads`), other than runBranch — the
// run's own branch, which the run's pushes fill with its own commits — and
// only those this checkout already holds. It is never the checkout's
// remote-tracking refs: the agent's own git can create or repoint those
// without pushing anything (`git update-ref refs/remotes/origin/x <its
// commit>`), and "a branch on origin holds it" must mean a real branch on
// origin. A head the checkout lacks is left out, and it is checked with
// lazy fetches off: in a blobless partial clone a plain check would fetch
// every missing branch's commit from the promisor remote. GIT_NO_LAZY_FETCH
// is git 2.44's (NoLazyFetch): an older git ignores it, which is why the
// runner asks GitVersion before it narrows anything.
//
// Two processes whatever the branch count: the presence of every head is
// one `cat-file --batch-check`, which answers each `<sha>^{commit}` line in
// order, "<sha> commit <size>" when the checkout holds the commit and
// "<line> missing" when it does not.
func (r *Repo) OriginHeads(ctx context.Context, runBranch string) ([]string, error) {
	if runBranch == "" {
		return nil, errors.New("refusing to read origin's branches without the run's own branch to leave out")
	}
	out, err := r.git(ctx, "ls-remote", "--heads", "origin")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var candidates []string
	var in strings.Builder
	for _, line := range strings.Split(out, "\n") {
		sha, name, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok || name == "refs/heads/"+runBranch || !IsFullSHA(sha) || seen[sha] {
			continue
		}
		seen[sha] = true
		candidates = append(candidates, sha)
		in.WriteString(sha + "^{commit}\n")
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	local := *r
	local.Env = append(slices.Clone(r.Env), "GIT_NO_LAZY_FETCH=1")
	res, err := local.gitIn(ctx, in.String(), "cat-file", "--batch-check")
	if err != nil {
		return nil, err
	}
	answers := strings.Split(res, "\n")
	if len(answers) != len(candidates) {
		return nil, fmt.Errorf("reading origin's branches: cat-file answered %d of %d heads", len(answers), len(candidates))
	}
	var heads []string
	for i, a := range answers {
		if f := strings.Fields(a); len(f) == 3 && f[1] == "commit" {
			heads = append(heads, candidates[i])
		}
	}
	return heads, nil
}

// HeldBy reports whether any of heads holds commit (is it or has it as an
// ancestor), in one process whatever their number: `rev-list --count
// <commit>` with every head subtracted on stdin counts 0 exactly when one of
// them reaches it. The heads go in as "^<sha>" lines rather than after a
// command-line --not, which git does not apply to what --stdin reads. commit
// must be a full commit SHA, and heads are OriginHeads', which the checkout
// holds. It is resolved as "<commit>^{commit}": rev-list walks no commit from
// a tree or a blob and counts 0, which would read as held, so a full SHA that
// names anything but a commit here is an error instead.
func (r *Repo) HeldBy(ctx context.Context, commit string, heads []string) (bool, error) {
	if !IsFullSHA(commit) {
		return false, fmt.Errorf("refusing to look for %q on origin's branches: not a full commit SHA", commit)
	}
	if len(heads) == 0 {
		return false, nil
	}
	out, err := r.gitIn(ctx, notLines(heads), "--no-replace-objects", "rev-list", "--count", "--stdin", "--end-of-options", commit+"^{commit}")
	if err != nil {
		return false, err
	}
	n, err := strconv.Atoi(out)
	return err == nil && n == 0, err
}

// notLines is heads as `rev-list --stdin` subtracts them, one "^<sha>" line
// each. Every head is a full SHA (OriginHeads), so no line is read as an
// option.
func notLines(heads []string) string {
	var b strings.Builder
	for _, h := range heads {
		b.WriteString("^" + h + "\n")
	}
	return b.String()
}

// OwnCommits lists, oldest first (parents before children), the commits
// HEAD has that no branch on origin holds (OriginHeads) other than
// runBranch. It answers "which commits did this run make" without knowing
// which branch the work was cut from: an agent told to `git fetch origin
// <integration> && git checkout -b <b> FETCH_HEAD` starts from a branch
// nothing recorded and, in a single-branch clone, no remote-tracking ref
// names. A branch on origin whose tip the checkout never fetched subtracts
// nothing, which only ever makes the list longer. The heads are read on
// stdin, so a repository with tens of thousands of branches stays one
// process under ARG_MAX.
func (r *Repo) OwnCommits(ctx context.Context, runBranch string) ([]string, error) {
	heads, err := r.OriginHeads(ctx, runBranch)
	if err != nil {
		return nil, err
	}
	out, err := r.gitIn(ctx, notLines(heads), "--no-replace-objects", "rev-list", "--topo-order", "--reverse", "--stdin", "--end-of-options", "HEAD")
	if err != nil {
		return nil, err
	}
	return strings.Fields(out), nil
}

// CommitSubjects lists, newest first, the subjects of the commits in
// since..HEAD: the run's own work, and not the commits a person put on the
// branch before the run started (since is origin/<base> for a first run and
// the commit a follow-up started from — the runner's workBase). ChangedFiles
// is its sibling over the same range: the paths, where this is the words.
//
// Two dots, not three: log reads the three-dot form as the symmetric
// difference, so a since that is no longer an ancestor of HEAD — a follow-up
// rebased onto a newer base, a branch moved off the commit the run's range was
// narrowed to — would also list what is reachable from since alone: work the
// rebase dropped, on no branch any more, told to the stopping agent as the
// commits this run made. The two-dot form is what HEAD has and since does not,
// which is the same answer for an ancestor and the right one for anything else.
//
// Subjects only, one line each: a commit's body is where a message runs long,
// and `%s` is git's own folding of the first line into one. since is validated
// the way checkRange validates one — a full commit SHA or a plain ref name,
// never something git could read as an option or a revision expression — and
// --end-of-options keeps it out of the option position whatever the validation
// ever comes to allow. Replacement refs are ignored as OwnCommits ignores them:
// a refs/replace/<sha> planted in the checkout the agent writes would otherwise
// change what the run's own commits say they are.
//
// A range that holds no commit is an empty list rather than a nil one, so a
// caller can tell "none" from a read that failed.
func (r *Repo) CommitSubjects(ctx context.Context, since string) ([]string, error) {
	if !IsFullSHA(since) && !plainRef(since) {
		return nil, fmt.Errorf("refusing to read the commit subjects since %q: not a full commit SHA or a plain ref name", since)
	}
	out, err := r.gitRaw(ctx, "--no-replace-objects", "log", "--format=%s", "-z", "--end-of-options", since+"..HEAD")
	if err != nil {
		return nil, err
	}
	subjects := []string{}
	for _, s := range strings.Split(string(out), "\x00") {
		if s != "" {
			subjects = append(subjects, s)
		}
	}
	return subjects, nil
}

// GitVersion is `git --version` as git prints it ("git version 2.47.3").
func (r *Repo) GitVersion(ctx context.Context) (string, error) {
	return r.git(ctx, "--version")
}

// NoLazyFetch reports whether the git that printed version (GitVersion)
// honours GIT_NO_LAZY_FETCH, which git 2.44 added: an older one ignores the
// variable, and OriginHeads' presence check would then fetch every missing
// branch's commit in a blobless clone. Anything unparseable is a "no".
func NoLazyFetch(version string) bool {
	rest, ok := strings.CutPrefix(version, "git version ")
	if !ok {
		return false
	}
	words := strings.Fields(rest)
	if len(words) == 0 {
		return false
	}
	f := strings.SplitN(words[0], ".", 3)
	if len(f) < 2 {
		return false
	}
	major, err1 := strconv.Atoi(f[0])
	minor, err2 := strconv.Atoi(f[1])
	if err1 != nil || err2 != nil {
		return false
	}
	return major > 2 || major == 2 && minor >= 44
}

// FirstParent returns sha's first parent, "" for a root commit. sha must be
// a full commit SHA, so it is never read as an option or a moving ref.
func (r *Repo) FirstParent(ctx context.Context, sha string) (string, error) {
	if !IsFullSHA(sha) {
		return "", fmt.Errorf("refusing to read the parent of %q: not a full commit SHA", sha)
	}
	out, err := r.git(ctx, "--no-replace-objects", "rev-list", "--parents", "--max-count=1", "--end-of-options", sha)
	if err != nil {
		return "", err
	}
	fields := strings.Fields(out)
	if len(fields) < 2 {
		return "", nil
	}
	return fields[1], nil
}

// RunBranchPrefix starts every branch the runner pushes.
const RunBranchPrefix = "fugaro/"

// OriginURL returns the URL of the checkout's origin remote.
func (r *Repo) OriginURL(ctx context.Context) (string, error) {
	return r.git(ctx, "remote", "get-url", "origin")
}

// NoPushURL is what a checkout that must never be pushed from sets its push
// URL to (DisablePush): a path that is no repository, so a push opens nothing.
//
// It is set, not removed, because git has no empty push URL: a remote without
// a pushurl falls back to its fetch URL, and `remote get-url --push` answers
// with that URL — so "no push URL" is not a state git can be put in, and a
// reader could not tell it from a fetch URL that is a push target. An inert URL
// is a state it can be put in: the read answers with it (a caller holding every
// push URL to its own question sees the substitute and refuses the checkout),
// and a push to it fails.
const NoPushURL = "file:///dev/null"

// DisablePush points the checkout's origin push URL at NoPushURL, leaving the
// fetch URL alone. The clone still reads through it, including the blobs a
// blobless clone fetches on demand, and nothing a push in the checkout does
// opens the repository it was cloned from.
//
// A read-only context repository is cloned with a read-only token besides, but
// a token is the weaker of the two guarantees: a push that reaches a repository
// at all is one D613 refuses, whatever credential it carries, and the checkout
// is one an agent's own git runs in.
func (r *Repo) DisablePush(ctx context.Context) error {
	_, err := r.git(ctx, "remote", "set-url", "--push", "origin", "--", NoPushURL)
	return err
}

// PushURLs returns every URL a push to the checkout's origin remote would go
// to (`git remote get-url --push --all origin`): the remote's pushurl entries
// when it has any, and its fetch URL otherwise. git resolves insteadOf and
// pushInsteadOf here, so each URL is one git opens at push time — and a remote
// with several pushurls is pushed to at each of them, which is why this is
// every URL and not the first.
//
// origin is the URL OriginURL returned, and the read above is not the whole
// answer for it: a push may name that URL rather than the remote (gitops'
// PushFastForward, the checkpoint push, is given the URL, which is what keeps a
// pushurl set after the read from redirecting it), and git applies the
// checkout's url.*.insteadOf and url.*.pushInsteadOf rules to whatever URL a
// push names — while `git remote get-url --push` answers for a *remote*, so on
// a checkout that sets a pushurl its answer is that pushurl and the rewrite the
// URL-naming push meets is nowhere in it (measured: git resolves the rules
// against the remote's fetch URL only while the remote has no pushurl). The
// rewrite is made here then, and the URLs it produces are added to the read's:
// a caller holding every URL in this list to its own question refuses a
// checkout that sends a push elsewhere by either door. The rewrite is made
// against origin as that read returned it — already rewritten once by git — so
// a rule matching what another rule produced is applied to it here too
// (pushRewrite).
//
// A checkout can also name a *remote* by that URL: a section
// [remote "https://github.com/acme/app.git"] is a remote whose name is the URL,
// and git resolves the URL such a push names to it by name, so the section's own
// push URL is where the push goes (measured: a push that named the URL landed at
// the section's pushurl's repository, and at the section's url when it set no
// pushurl). None of the reads above answers for that — the remote is not named
// "origin", and the section's push URL is not a rewrite of the URL — so git's
// own answer for the URL read as a name is added too. A name no remote has is
// the ordinary case, and git exits 2 for it.
func (r *Repo) PushURLs(ctx context.Context, origin string) ([]string, error) {
	out, err := r.git(ctx, "remote", "get-url", "--push", "--all", "origin")
	if err != nil {
		return nil, err
	}
	var urls []string
	for _, line := range strings.Split(out, "\n") {
		if line != "" {
			urls = append(urls, line)
		}
	}
	// -- so a URL that begins with a dash is a name and never an option.
	if named, err := r.git(ctx, "remote", "get-url", "--push", "--all", "--", origin); err == nil {
		for _, line := range strings.Split(named, "\n") {
			if line != "" && !slices.Contains(urls, line) {
				urls = append(urls, line)
			}
		}
	} else if exitCode(err) != 2 {
		return nil, err
	}
	rewritten, err := r.pushRewrite(ctx, origin)
	if err != nil {
		return nil, err
	}
	for _, url := range rewritten {
		if !slices.Contains(urls, url) {
			urls = append(urls, url)
		}
	}
	return urls, nil
}

// pushRewrite returns what a push that names url opens: url through the
// url.*.insteadOf and url.*.pushInsteadOf rules this checkout's configuration
// holds — its own, its environment's, and whatever those include — or nothing
// when no rule applies, which is the ordinary case: such a push opens url
// itself, the URL the caller already has.
//
// git reads the two kinds in an order of its own for a push: a
// url.*.pushInsteadOf rule is what it applies whenever one of them matches the
// URL, whatever the url.*.insteadOf rules say and whichever prefix is longer
// (measured: with a rule of each kind matching the URL a push named, and the
// insteadOf rule's prefix the longer of the two, the push landed at the
// pushInsteadOf rule's base), and the insteadOf rules are read only when none
// of the pushInsteadOf ones matches.
//
// Within the kind it read, each rule replaces the prefix it matches with its
// base, and the rule with the longest matching prefix is the one git applies,
// measured by pushing to a URL two rules of one kind match (the push landed at
// the longer rule's base). git does not apply the rules again to what a rule
// produced (measured: with a rule matching the rewritten URL, the push still
// landed at the first rule's base), which is why this is one pass and not a
// loop to a fixed point.
//
// Rules of one kind can share that longest prefix — their bases differ, and the
// order git breaks such a tie in is not documented — so every one of them is
// returned: the caller holds each to its own question and refuses rather than
// picking.
func (r *Repo) pushRewrite(ctx context.Context, url string) ([]string, error) {
	// git exits 1 for a regexp that matches no key, which is a checkout with no
	// URL rewrite at all: the common case, and not an error. Anything else is.
	out, err := r.git(ctx, "config", "--null", "--get-regexp", `^url\..*\.(insteadof|pushinsteadof)$`)
	if err != nil && exitCode(err) != 1 {
		return nil, err
	}
	var pushRules, plainRules []urlRewrite
	for _, entry := range strings.Split(out, "\x00") {
		// git separates the key and the value it found with a newline under
		// --null, and prints the key's section and last name lowercased with
		// the rule's base, which is part of a URL, as it was written.
		key, prefix, ok := strings.Cut(entry, "\n")
		if !ok {
			continue
		}
		name := strings.TrimPrefix(key, "url.")
		switch {
		case strings.HasSuffix(name, ".pushinsteadof"):
			pushRules = append(pushRules, urlRewrite{prefix: prefix, base: strings.TrimSuffix(name, ".pushinsteadof")})
		case strings.HasSuffix(name, ".insteadof"):
			plainRules = append(plainRules, urlRewrite{prefix: prefix, base: strings.TrimSuffix(name, ".insteadof")})
		}
	}
	if rewritten := applyRewrites(url, pushRules); len(rewritten) > 0 {
		return rewritten, nil
	}
	return applyRewrites(url, plainRules), nil
}

// urlRewrite is one url.<base>.insteadOf or url.<base>.pushInsteadOf rule: the
// prefix it matches, as the configuration wrote it, and the base that replaces
// it.
type urlRewrite struct{ prefix, base string }

// applyRewrites is the rewrite git makes with one kind of rule: the longest
// prefix any of them matches, every rule that matches it when several do, and
// nothing when none matches.
func applyRewrites(url string, rules []urlRewrite) []string {
	var rewritten []string
	longest := 0
	for _, rule := range rules {
		if !strings.HasPrefix(url, rule.prefix) {
			continue
		}
		switch {
		case len(rule.prefix) > longest:
			longest, rewritten = len(rule.prefix), []string{rule.base + url[len(rule.prefix):]}
		case len(rule.prefix) == longest:
			rewritten = append(rewritten, rule.base+url[len(rule.prefix):])
		}
	}
	return rewritten
}

// ShowFile returns the file at path in revision rev (`git show
// rev:path`), whatever the working tree holds. path must be relative and
// clean, without "." or ".." segments, and rev must not look like an
// option, so neither can reach outside the revision's tree or into git's
// arguments.
func (r *Repo) ShowFile(ctx context.Context, rev, path string) ([]byte, error) {
	if rev == "" || strings.HasPrefix(rev, "-") || strings.ContainsAny(rev, ": \t\n") {
		return nil, fmt.Errorf("refusing to read a file at revision %q", rev)
	}
	if !cleanRelPath(path) {
		return nil, fmt.Errorf("refusing to read %q: the path must be relative and clean, without ..", path)
	}
	return r.gitRaw(ctx, "--no-replace-objects", "show", "--no-textconv", rev+":"+path)
}

// ShowFugaroYAML is ShowFile of the repository's fugaro.yaml, refused as
// config.ErrFugaroYAMLTooLarge by its size, before its bytes are read.
func (r *Repo) ShowFugaroYAML(ctx context.Context, rev string) ([]byte, error) {
	n, err := r.BlobSize(ctx, rev, "fugaro.yaml")
	if err != nil {
		return nil, err
	}
	if err := config.CheckFugaroYAMLSize(n); err != nil {
		return nil, err
	}
	return r.ShowFile(ctx, rev, "fugaro.yaml")
}

// TrackedPaths returns the paths the index holds under dir, relative to the
// repository root (`git ls-files -- dir`), so a caller can ask "did the
// repository put anything here?" — a question a walk of the working tree
// cannot answer, because a file in that directory may be untracked or ignored
// and so not the repository's at all. dir must be relative and clean; a
// directory the index has nothing under returns no paths and no error.
func (r *Repo) TrackedPaths(ctx context.Context, dir string) ([]string, error) {
	if !cleanRelPath(dir) {
		return nil, fmt.Errorf("refusing to list %q: the path must be relative and clean, without ..", dir)
	}
	out, err := r.gitRaw(ctx, "ls-files", "-z", "--", dir)
	if err != nil {
		return nil, err
	}
	return nulPaths(out), nil
}

// BlobSize returns the size in bytes of the file at path in revision rev
// (`git cat-file -s`), without reading it. path and rev are checked as
// ShowFile checks them; a path the tree lacks is an error wrapping
// fs.ErrNotExist.
func (r *Repo) BlobSize(ctx context.Context, rev, path string) (int64, error) {
	if rev == "" || strings.HasPrefix(rev, "-") || strings.ContainsAny(rev, ": \t\n") {
		return 0, fmt.Errorf("refusing to size a file at revision %q", rev)
	}
	if !cleanRelPath(path) {
		return 0, fmt.Errorf("refusing to size %q: the path must be relative and clean, without ..", path)
	}
	if mode, err := r.TreeEntryMode(ctx, rev, path); err != nil {
		return 0, err
	} else if mode == "" {
		return 0, fmt.Errorf("%s at %s: %w", path, rev, fs.ErrNotExist)
	}
	out, err := r.git(ctx, "cat-file", "-s", rev+":"+path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(out), 10, 64)
}

// TreeEntryMode returns the mode of path in revision rev's tree
// (`git ls-tree`), such as "100644" for a file or "120000" for a symbolic
// link, or "" when the tree has no such entry. path must be as ShowFile
// accepts it.
func (r *Repo) TreeEntryMode(ctx context.Context, rev, path string) (string, error) {
	entry, err := r.TreeEntry(ctx, rev, path)
	mode, _, _ := strings.Cut(entry, " ")
	return mode, err
}

// TreeEntry returns path's entry in rev's tree as "<mode> <type> <id>", or ""
// when the tree has none: two equal entries are the same content, a gitlink
// included. path must be as ShowFile accepts it.
func (r *Repo) TreeEntry(ctx context.Context, rev, path string) (string, error) {
	if rev == "" || strings.HasPrefix(rev, "-") || strings.ContainsAny(rev, ": \t\n") {
		return "", fmt.Errorf("refusing to read the tree of revision %q", rev)
	}
	if !cleanRelPath(path) {
		return "", fmt.Errorf("refusing to look up %q: the path must be relative and clean, without ..", path)
	}
	out, err := r.git(ctx, "--no-replace-objects", "--literal-pathspecs", "ls-tree", rev, "--", path)
	if err != nil || out == "" {
		return "", err
	}
	entry, _, _ := strings.Cut(out, "\t")
	return entry, nil
}

// cleanRelPath reports whether p is a relative, clean, slash-separated
// path with no empty, "." or ".." segment, that doesn't start with "-".
func cleanRelPath(p string) bool {
	if p == "" || strings.HasPrefix(p, "-") || strings.ContainsAny(p, "\\\x00") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// ErrForeignTip means the remote branch's tip is a commit this run did not
// push: someone else pushed to it. Push leaves it alone.
var ErrForeignTip = errors.New("something else pushed to the branch")

// ErrMayHaveLanded comes with ErrForeignTip when the push was sent and nobody
// refused it: it may have landed under what is at the tip now.
var ErrMayHaveLanded = errors.New("the push may have landed first")

// ErrBranchGone means PushExisting found no remote branch to update.
var ErrBranchGone = errors.New("the branch no longer exists on origin")

// ErrLFSUpload means a push stopped at its LFS objects, before the ref moved.
var ErrLFSUpload = errors.New("uploading LFS objects")

// RemoteTip returns the commit branch points at on origin, or "" when
// origin has no such branch. It can run while the agent controls .git/config,
// so it reads origin's URL under PushFastForward's checks.
func (r *Repo) RemoteTip(ctx context.Context, branch string) (string, error) {
	url, err := r.OriginURL(ctx)
	if err != nil {
		return "", err
	}
	if err := checkPushURL(url); err != nil {
		return "", err
	}
	tip, err := r.remoteTipAt(ctx, url, "refs/heads/"+branch)
	return tip, hideURL(err, url)
}

// Push pushes sha, the full ID of the commit the caller checked, to the run
// branch on origin: HEAD can have moved since. The agent may have amended or
// rebased what an earlier push sent, so the push is forced,
// but under a lease: the remote branch is overwritten only if it is absent
// or sha has every commit that something else put there (see theirsAt).
// Otherwise the branch is left alone and Push fails with ErrForeignTip. Only
// fugaro/ branches are ever pushed, so the base branch cannot be touched,
// and the suffix is validated as a real branch name so the refspec can't be
// used to reach some other ref.
func (r *Repo) Push(ctx context.Context, branch, sha string) error {
	if err := checkRunBranch(ctx, r, branch); err != nil {
		return err
	}
	if !IsFullSHA(sha) {
		return fmt.Errorf("refusing to push %q: not a full commit SHA", sha)
	}
	ref := "refs/heads/" + branch
	tip, err := r.remoteTip(ctx, ref)
	if err != nil {
		return fmt.Errorf("reading %s on origin: %w", branch, err)
	}
	theirs := r.theirsAt(tip)
	if theirs != "" {
		held, err := r.isAncestor(ctx, theirs, sha)
		if err != nil {
			return fmt.Errorf("%s on origin has %s: %w, and checking whether the push keeps it failed: %w", branch, theirs, ErrForeignTip, err)
		}
		if !held {
			return fmt.Errorf("%s on origin has %s, a commit this run did not push: %w, so it is not overwritten", branch, theirs, ErrForeignTip)
		}
	}
	if err := r.pushLFS(ctx, ref, sha, tip); err != nil {
		return err
	}
	if tip != sha { // else somebody else put it there
		r.noteSent(sha, theirs)
	}
	if err = classified(r.pushCommit(ctx, ref, sha, tip)); err == nil {
		return nil
	}
	// A refusal stays one: its kind says whether the work may be saved.
	if rej := (*PushRejected)(nil); errors.As(err, &rej) {
		return err
	}
	now, rerr := r.remoteTip(ctx, ref)
	if _, ours := r.sent[now]; rerr == nil && now != "" && now != tip && !ours {
		return movedDuringPush(branch, now, err)
	}
	return err
}

// movedDuringPush is err, of a push that failed while something else moved
// branch to now.
func movedDuringPush(branch, now string, err error) error {
	// Both git's refusals name the ref so: the lost lease's and the host's.
	if m := err.Error(); !strings.Contains(m, "[rejected]") && !strings.Contains(m, "[remote rejected]") {
		err = fmt.Errorf("%w: %v", ErrMayHaveLanded, err)
	}
	return fmt.Errorf("%s on origin moved to %s during the push: %w, so it is not overwritten (%w)", branch, now, ErrForeignTip, err)
}

// pushCommit pushes sha to ref, leased on tip. git sends the commits it walks,
// so they must be the ones the guards read (trueHistory).
func (r *Repo) pushCommit(ctx context.Context, ref, sha, tip string) error {
	env, prefix := r.trueHistory()
	return r.withHistory(ctx, func() error {
		return r.gitRun(ctx, env, prefix, nil, nil, "push", "--quiet", "--force-with-lease="+ref+":"+tip, "origin", sha+":"+ref)
	})
}

// pushLFS uploads the LFS objects sha reaches and tip does not, before the
// ref moves (F19): every runner git call runs with hooks off, so git-lfs's
// own pre-push hook never does. It feeds git-lfs the hook's input, so the
// batch names ref. The upload endpoint is pinned on the command line to the
// checkout's own lfs.url, else origin's store, so a committed .lfsconfig
// cannot redirect it; locks/verify is skipped, since nothing here locks.
// A tree whose .gitattributes name no lfs filter runs nothing.
//
// The agent can push without uploading, so neither a tip this Repo did not send
// nor refs/remotes/origin says what the store holds: the range then starts at
// Start, and git-lfs is given a remote that has no such refs.
func (r *Repo) pushLFS(ctx context.Context, ref, sha, tip string) error {
	if uses, err := r.usesLFS(ctx, sha); err != nil {
		return fmt.Errorf("%w: %w", ErrLFSUpload, err)
	} else if !uses {
		return nil
	}
	remote, uploaded := "origin", tip
	if _, ours := r.sent[tip]; r.Start != "" {
		remote = lfsRemote
		if !ours {
			uploaded = r.Start
		}
	}
	if uploaded == "" {
		uploaded = strings.Repeat("0", len(sha))
	}
	endpoint, err := r.lfsPushEndpoint(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrLFSUpload, err)
	}
	// The endpoint goes in the prefix, which an error never prints.
	env, prefix := r.trueHistory()
	prefix = append(prefix, "-c", "lfs.locksverify=false")
	if endpoint != "" {
		prefix = append(prefix, "-c", "lfs.pushurl="+endpoint)
	}
	if remote == lfsRemote {
		url, err := r.OriginURL(ctx)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrLFSUpload, err)
		}
		prefix = append(prefix, "-c", "remote."+lfsRemote+".url="+url)
	}
	if err := r.withHistory(ctx, func() error {
		return r.gitRun(ctx, env, prefix, strings.NewReader(ref+" "+sha+" "+ref+" "+uploaded+"\n"), io.Discard, "lfs", "pre-push", remote)
	}); err != nil {
		msg := strings.TrimSpace(err.Error())
		if i := strings.LastIndexByte(msg, '\n'); i >= 0 {
			msg = msg[i+1:]
		}
		return fmt.Errorf("%w: %s", ErrLFSUpload, msg)
	}
	return nil
}

// lfsRemote is the name pushLFS gives origin.
const lfsRemote = "fugaro-lfs"

// lfsPushEndpoint is the checkout's own lfs.url, else the store git-lfs
// derives from origin's URL: the repository itself for a local one, and
// <url>.git/info/lfs over http(s).
func (r *Repo) lfsPushEndpoint(ctx context.Context) (string, error) {
	if url, err := r.git(ctx, "config", "--local", "--get", "lfs.url"); err == nil && url != "" {
		return url, nil
	}
	origin, err := r.OriginURL(ctx)
	if err != nil {
		return "", err
	}
	origin = strings.TrimSuffix(origin, "/")
	switch {
	case filepath.IsAbs(origin):
		return "file://" + origin, nil
	case strings.HasPrefix(origin, "file://"):
		return origin, nil
	case strings.HasPrefix(origin, "https://"), strings.HasPrefix(origin, "http://"):
		if !strings.HasSuffix(origin, ".git") {
			origin += ".git"
		}
		return origin + "/info/lfs", nil
	}
	// shortcut: an ssh or scp-like origin (local runs only; a cloud run's
	// remote is https) is not pinned, so its .lfsconfig still applies.
	return "", nil
}

// usesLFS reports whether any .gitattributes in sha's tree names the lfs
// filter.
func (r *Repo) usesLFS(ctx context.Context, sha string) (bool, error) {
	env, prefix := r.trueHistory()
	err := r.gitRun(ctx, env, prefix, nil, nil, "grep", "-q", "-F", "filter=lfs", sha, "--", ".gitattributes", ":(glob)**/.gitattributes")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}

// PushExisting pushes sha, as Push takes it, to a branch that must still be on
// origin at expected, the commit the run started from, as a follow-up's is. When
// the remote branch is gone (its pull request was merged and the branch
// deleted) it refuses with ErrBranchGone rather than recreate it. When it
// is anywhere but expected, or sha itself (a retried push), someone else
// pushed to it, even a rewind to an older commit, and it refuses with
// ErrForeignTip. The lease is on the tip it checked, so a change between
// the check and the push fails the push too.
func (r *Repo) PushExisting(ctx context.Context, branch, sha, expected string) error {
	if err := checkRunBranch(ctx, r, branch); err != nil {
		return err
	}
	if !IsFullSHA(sha) {
		return fmt.Errorf("refusing to push %q: not a full commit SHA", sha)
	}
	ref := "refs/heads/" + branch
	tip, err := r.remoteTip(ctx, ref)
	if err != nil {
		return fmt.Errorf("reading %s on origin: %w", branch, err)
	}
	if tip == "" {
		return fmt.Errorf("%s no longer exists on origin; not recreating it: %w", branch, ErrBranchGone)
	}
	if expected == "" || (tip != expected && tip != sha) {
		return fmt.Errorf("%s on origin is at %s, not %s where this run started: %w, so it is not overwritten", branch, tip, expected, ErrForeignTip)
	}
	if err := r.pushLFS(ctx, ref, sha, tip); err != nil {
		return err
	}
	if err = r.pushCommit(ctx, ref, sha, tip); err != nil {
		// A push that landed after the check fails the lease: that is
		// someone else's push, like one the check saw.
		now, rerr := r.remoteTip(ctx, ref)
		switch {
		case rerr == nil && now == "":
			return fmt.Errorf("%s was deleted from origin during the push; not recreating it: %w", branch, ErrBranchGone)
		case rerr == nil && now != tip:
			return movedDuringPush(branch, now, err)
		}
		return classified(err)
	}
	return nil
}

// checkRunBranch refuses a branch the runner must never push: anything
// but a valid fugaro/<id> branch, so the refspec can't reach another ref.
func checkRunBranch(ctx context.Context, r *Repo, branch string) error {
	if !strings.HasPrefix(branch, RunBranchPrefix) || len(branch) == len(RunBranchPrefix) {
		return fmt.Errorf("refusing to push %q: the runner only pushes %s<run-id> branches", branch, RunBranchPrefix)
	}
	if _, err := r.git(ctx, "check-ref-format", "--branch", branch); err != nil {
		return fmt.Errorf("refusing to push %q: not a valid branch name: %w", branch, err)
	}
	return nil
}

// remoteTip returns the commit ref points at on origin, or "" if it does not exist.
func (r *Repo) remoteTip(ctx context.Context, ref string) (string, error) {
	out, err := r.git(ctx, "ls-remote", "origin", ref)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		if sha, name, ok := strings.Cut(line, "\t"); ok && name == ref {
			return sha, nil
		}
	}
	return "", nil
}

// theirsAt is the commit a push that replaces tip must keep: tip itself unless
// the runner sent it, else the newest one in it that something else had put on
// the branch. "" is none. The rest of the checkout, HEAD and its reflog
// included, is the agent's to write, and proves nothing.
func (r *Repo) theirsAt(tip string) string {
	if theirs, ok := r.sent[tip]; ok {
		return theirs
	}
	return tip
}

// noteSent notes a push of sha, which holds theirs (theirsAt), about to be made.
func (r *Repo) noteSent(sha, theirs string) {
	if r.sent == nil {
		r.sent = map[string]string{}
	}
	if r.sent[sha] == "" { // what an earlier push of sha found stands: sha still holds it
		r.sent[sha] = theirs
	}
}

// BakedGitOrigin is the origin a checkout the image baked records, read from
// the file and after the shapes this package cannot reset such a checkout from
// are refused (ResetBakedGit).
//
// `git remote get-url origin` (OriginURL) answers with the URL this environment
// would open — it applies the run's own url.*.insteadOf rules, which route a
// provider's URL through the run's forwarder or, in a test, to a local
// repository. That is a property of the run. What a caller asking which
// repository an image's checkout is a checkout OF wants is what the image
// wrote, so the key is read from the checkout's own configuration.
func (r *Repo) BakedGitOrigin(ctx context.Context) (string, error) {
	if err := r.refuseUnresettableBakedGit(ctx); err != nil {
		return "", err
	}
	return r.git(ctx, "config", "--get", "remote.origin.url")
}

// refuseUnresettableBakedGit refuses the five shapes of a baked .git that
// ResetBakedGit cannot put into the fixed state it writes, each for its own
// reason and each named in the refusal so the run's halt says which one it met.
//
// A .git that is a FILE (a linked worktree, a submodule's checkout, a
// --separate-git-dir clone) names a git directory outside this directory: the
// configuration, the hooks and the refs this package replaces are then not the
// ones git reads for the checkout. .git/objects/info/alternates makes the
// objects of a store outside the checkout available as if they were in it, so
// what a read of a commit answers with is not what this checkout holds.
// .git/commondir is the same statement as the file above, written down.
// A configuration or a hook directory under .git/modules is a submodule's own,
// read by git for that submodule: what such a configuration says (a URL to
// fetch from, a hook to run) is the image's and no reset of the top-level .git
// reaches it — and a symbolic link there hides one of those outside the
// checkout, which git follows and no walk of the directory does, a commondir or
// an objects/info/alternates there being the two above over again, pointed out
// of the submodule's own git directory. A submodule's
// WORKING DIRECTORY is the fifth shape, and it is the
// same statement one step out: git keeps a submodule's git directory elsewhere
// and the .git file in that directory names where — normally under this
// checkout's own .git/modules — so a .git file naming any other directory keeps
// that directory, and the configuration git reads from it for the submodule,
// past the reset: clean -ffdx never reaches the path (it is tracked), and the
// run's own git reads that configuration in the checkout, where a
// core.fsmonitor the image wrote there is a command of the image's that runs.
func (r *Repo) refuseUnresettableBakedGit(ctx context.Context) error {
	git := filepath.Join(r.Dir, ".git")
	info, err := os.Lstat(git)
	if err != nil {
		return fmt.Errorf("%s has no .git: %w", r.Dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is a file or a link naming a git directory outside the checkout, so the configuration and hooks git reads for it are not the ones in it", git)
	}
	if _, err := os.Lstat(filepath.Join(git, "commondir")); err == nil {
		return fmt.Errorf("%s names another repository's git directory as the one shared by this checkout", filepath.Join(git, "commondir"))
	}
	if _, err := os.Lstat(filepath.Join(git, "objects", "info", "alternates")); err == nil {
		return fmt.Errorf("%s makes objects from a store outside the checkout available as this checkout's", filepath.Join(git, "objects", "info", "alternates"))
	}
	if err := refuseSubmoduleState(filepath.Join(git, "modules")); err != nil {
		return err
	}
	return r.refuseSubmoduleWorktrees(ctx)
}

// refuseSubmoduleWorktrees refuses a submodule whose working directory holds a
// .git naming a git directory this checkout's own .git/modules does not hold:
// git reads that directory's configuration for the submodule, so the image's
// core.fsmonitor there is a command of the image's that the run's own git makes
// — its status runs the submodule's own status — and no reset of the top-level
// .git reaches it.
//
// The paths are HEAD's tree's gitlinks and the index's together, which is
// exactly what clean -ffdx leaves alone: a nested repository git does not track
// is removed with the rest of the untracked tree, and one it does track is a
// submodule — and the index the clean reads is not the index read here. The
// index is the image's, and an entry the image dropped from it (update-index
// --force-remove) is one the reset's own reset --hard HEAD puts back, before the
// clean that then leaves that path alone. HEAD's gitlinks are what such an entry
// comes back as, so the same rule is applied to them, and only where the path is
// in the worktree at all: a gitlink whose directory is absent puts nothing of
// the image's in front of the run. A submodule inside a
// submodule needs no walk of its own here: its git directory is a submodule's
// own, which refuseSubmoduleState refuses for its configuration at any depth.
//
// core.fsmonitor is turned off for the read of the index alone, because reading
// the index is enough to make git run a configured one and the image's
// configuration is still in place here: the fixed one is written below, after
// this refusal. A read of HEAD's tree reads no index, so no such flag is needed
// there.
func (r *Repo) refuseSubmoduleWorktrees(ctx context.Context) error {
	var paths []string
	seen := map[string]bool{}
	collect := func(out []byte) {
		for _, entry := range strings.Split(string(out), "\x00") {
			meta, path, ok := strings.Cut(entry, "\t")
			if !ok || !strings.HasPrefix(meta, "160000 ") || seen[path] {
				continue
			}
			seen[path] = true
			paths = append(paths, path)
		}
	}
	out, err := r.gitRaw(ctx, "-c", "core.fsmonitor=false", "ls-files", "--stage", "-z")
	if err != nil {
		return err
	}
	collect(out)
	// A checkout the image baked before its first commit has no HEAD to read, and
	// nothing for a reset to put back either.
	if _, err := r.git(ctx, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err == nil {
		out, err := r.gitRaw(ctx, "ls-tree", "-r", "-z", "HEAD")
		if err != nil {
			return err
		}
		collect(out)
	}
	modules := filepath.Join(r.Dir, ".git", "modules")
	for _, path := range paths {
		dotGit := filepath.Join(r.Dir, filepath.FromSlash(path), ".git")
		info, err := os.Lstat(dotGit)
		if errors.Is(err, os.ErrNotExist) {
			continue // the submodule is not checked out: nothing of the image's is here
		}
		if err != nil {
			return err
		}
		target := dotGit
		if !info.IsDir() {
			if target, err = submoduleGitdir(dotGit); err != nil {
				return err
			}
		}
		if !inDir(modules, target) {
			return fmt.Errorf("%s names the git directory %s, which this checkout's own .git/modules does not hold, so the configuration git reads for the submodule there is not one this run resets", dotGit, target)
		}
	}
	return nil
}

// submoduleGitdir is the git directory a submodule's .git file names: the path
// after "gitdir:", resolved against the directory the file is in, which is how
// git resolves it.
func submoduleGitdir(dotGit string) (string, error) {
	data, err := os.ReadFile(dotGit)
	if err != nil {
		return "", err
	}
	target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	if !ok {
		return "", fmt.Errorf("%s does not name a git directory", dotGit)
	}
	if target = strings.TrimSpace(target); target == "" {
		return "", fmt.Errorf("%s names no git directory", dotGit)
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(dotGit), target)
	}
	return filepath.Clean(target), nil
}

// inDir reports whether path is dir or lies under it. The comparison is
// textual, on cleaned paths: what decides whether the checkout's own
// .git/modules holds a directory is the path the .git file names.
func inDir(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// refuseSubmoduleState reports the first submodule configuration file or
// non-empty hook directory under modules, at any depth: a submodule's git
// directory can hold both, and both are read by git for that submodule rather
// than for the checkout this package resets. A commondir or an
// objects/info/alternates file there is refused for the same reason: the first
// names the git directory git reads that configuration from — an external one,
// whose configuration is then the one that counts — and the second makes an
// external store's objects the submodule's, the two shapes the top-level .git
// is refused for above.
//
// A symbolic link at modules or anywhere under it is refused as well, and it is
// the same statement: git reads the directory a link names — that is how a
// submodule's .git file finds its git directory in the first place — so an
// image that leaves one here has its configuration read by the run's git while
// that configuration sits outside the checkout. Neither this walk nor the
// worktree check below would see it: a walk does not follow a link, and a .git
// file naming a path under .git/modules reads as one this checkout holds, the
// link being what puts it elsewhere. Git writes no link there itself, so what is
// refused is only a shape no checkout it wrote can hold.
func refuseSubmoduleState(modules string) error {
	info, statErr := os.Lstat(modules)
	if errors.Is(statErr, os.ErrNotExist) {
		return nil
	}
	if statErr == nil && info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symbolic link, so the configuration git reads through it is outside the checkout this reset reaches", modules)
	}
	return filepath.WalkDir(modules, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symbolic link, so the configuration git reads through it is outside the checkout this reset reaches", path)
		}
		if !d.IsDir() {
			if d.Name() == "config" {
				return fmt.Errorf("%s is a submodule's configuration, which git reads for that submodule", path)
			}
			// A commondir names the git directory git reads that configuration
			// from, and an alternates file the store it reads objects from: both
			// are the top-level .git's own two shapes, refused above, one level in.
			if d.Name() == "commondir" {
				return fmt.Errorf("%s names another git directory as the one shared by the submodule, so the configuration git reads for it is not one this checkout holds", path)
			}
			if strings.HasSuffix(filepath.ToSlash(path), "/objects/info/alternates") {
				return fmt.Errorf("%s makes objects from a store outside the checkout available as the submodule's", path)
			}
			return nil
		}
		if d.Name() == "hooks" {
			entries, err := os.ReadDir(path)
			if err != nil {
				return err
			}
			if len(entries) > 0 {
				return fmt.Errorf("%s is a submodule's hook directory", path)
			}
		}
		return nil
	})
}

// ResetBakedGit puts a checkout the image baked into the fixed state this run
// works from, and is D2308's reset. It replaces what the image's build left in
// the checkout with what the run writes itself:
//
//   - .git/config and .git/config.worktree are replaced — the first by a
//     configuration holding the origin remote alone, whose URL is remote (the
//     clone URL this run computed for its own repository) and whose
//     core.hooksPath is hooksDir. A credential helper, a url.*.insteadOf, a
//     pushurl, a remote whose name is a URL, a filter driver and an include of
//     another file all live in the configuration, so replacing the file closes
//     every one of those doors at once — including a spelling this package's
//     own readers (pushRewrite, PushURLs, CredentialURL) do not know.
//   - .git/hooks is removed, and hooksDir is emptied and re-made: the hooks the
//     image's build installed are the ones the agent's own git would run on its
//     commits (the stamp's pass-throughs chain to whatever the checkout
//     configures, runner's writeStampHooks), and the directory the run points
//     git at is one the image never wrote to.
//   - every refs/replace entry and .git/info/grafts are deleted, the replace
//     refs through git so the ones the image packed into packed-refs go too:
//     both substitute the object a read answers with, so a checkout carrying
//     one makes every commit this run reads — a base, a head, a diff — name
//     something other than what it holds.
//   - .git/index is removed and rebuilt by `reset --hard HEAD`, which puts
//     every tracked file back at the commit HEAD names. The index is also where
//     a skip-worktree bit lives — what a sparse-checkout build sets, and what
//     an edit marked skip-worktree leaves behind — and git keeps the
//     working-tree copy of such a file through every checkout this run makes
//     afterwards: left in place, the build's edit to it would reach the agent's
//     tree, and the agent's own edit to it would never be staged. The reset is
//     what also makes the clean below safe: with no index git finds nothing
//     tracked, and the clean would remove the tree's every file.
//   - everything git does not track is removed from the working tree (clean
//     -ffdx, which is where the ignored files go too): what the entry's build
//     left behind is not the repository's, and an ignored build output that
//     stayed would reach the agent and its build.
//
// The tree is left at the commit HEAD names, not at the fetched one: the run's
// own checkout of the task's ref (bootstrap's CheckoutNewBranch, a hard reset
// onto the fetched ref) is what puts it at the fetched state, and it must run
// for a checkout and a ref this run did not choose.
//
// The fixed configuration is written before any git of this package runs on
// the checkout, because a configuration is also how git is made to run a
// command (core.fsmonitor, a filter driver) — with the image's configuration
// still in place, the clean below would be a command the image chose, in the
// environment this run's git carries.
//
// remote is the run's own clone URL and hooksDir a directory outside the
// checkout that this run owns; both are written into the configuration, so git
// fetches and pushes where the run decided and resolves no hook the image
// left. Nothing here reads or needs a credential: no fetch is made and no
// remote is contacted.
func (r *Repo) ResetBakedGit(ctx context.Context, remote, hooksDir string) error {
	if err := r.refuseUnresettableBakedGit(ctx); err != nil {
		return err
	}
	if remote == "" || hooksDir == "" {
		return errors.New("a baked checkout is reset to a remote and a hook directory, and one of them is empty")
	}
	git := filepath.Join(r.Dir, ".git")
	if err := os.RemoveAll(filepath.Join(git, "hooks")); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(git, "config")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Remove(filepath.Join(git, "config.worktree")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.WriteFile(filepath.Join(git, "config"), []byte(bakedConfig(remote, hooksDir)), 0o644); err != nil {
		return err
	}
	if err := r.dropReplaceRefs(ctx); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(git, "refs", "replace")); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(git, "info", "grafts")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Remove(filepath.Join(git, "index")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// A checkout whose HEAD names no commit yet — a repository the image baked
	// before its first commit — has nothing to put back, and is left to the
	// run's own checkout of the ref it fetched.
	if _, err := r.git(ctx, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err == nil {
		if _, err := r.git(ctx, "reset", "--quiet", "--hard", "HEAD"); err != nil {
			return err
		}
	}
	if _, err := r.git(ctx, "clean", "-ffdx", "--quiet"); err != nil {
		return err
	}
	if err := os.RemoveAll(hooksDir); err != nil {
		return err
	}
	return os.MkdirAll(hooksDir, 0o755)
}

// bakedConfig is the configuration ResetBakedGit writes: the origin remote the
// run clones from, with the refspec that gives every branch a remote-tracking
// ref (the image's own clone is --single-branch, and a run fetches a base
// branch, a reviewed pull request's head and its own ref), and the hook
// directory the run owns. Values are quoted, so a path with a space in it is a
// value and not a syntax error.
func bakedConfig(remote, hooksDir string) string {
	return fmt.Sprintf("[core]\n\thooksPath = %s\n[remote \"origin\"]\n\turl = %s\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n",
		quoteConfigValue(hooksDir), quoteConfigValue(remote))
}

// quoteConfigValue renders v as the value of a configuration entry, which git
// reads as a quoted string with backslash escapes (git-config(1)).
func quoteConfigValue(v string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v) + `"`
}

// dropReplaceRefs deletes every refs/replace entry through git, so an entry the
// image packed into .git/packed-refs goes with the loose ones — removing the
// directory alone would leave a packed replacement in place, and a replacement
// is exactly what makes this run's reads answer with another commit.
func (r *Repo) dropReplaceRefs(ctx context.Context) error {
	out, err := r.git(ctx, "for-each-ref", "--format=%(refname)", "refs/replace/")
	if err != nil {
		return err
	}
	var in strings.Builder
	for _, ref := range strings.Split(out, "\n") {
		if ref = strings.TrimSpace(ref); ref != "" {
			fmt.Fprintf(&in, "delete %s\n", ref)
		}
	}
	if in.Len() == 0 {
		return nil
	}
	_, err = r.gitIn(ctx, in.String(), "update-ref", "--stdin")
	return err
}
