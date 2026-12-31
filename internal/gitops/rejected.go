package gitops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// RejectKind names a push refusal that retrying can't cure: the host will
// refuse the same commits every time.
type RejectKind string

const (
	// RejectWorkflows: GitHub refuses a GitHub App's push that creates or
	// updates .github/workflows/* without the App's `workflows` permission.
	// Fugaro never has it, on purpose: a run able to edit CI could change
	// the merge gates or reach secrets.
	RejectWorkflows       RejectKind = "workflows"
	RejectProtectedBranch RejectKind = "protected_branch"
	RejectLargeFile       RejectKind = "large_file"
	RejectSecretScanning  RejectKind = "secret_scanning"
	// RejectRepoRules is GitHub's generic "Repository rule violations
	// found" (GH013): signed commits, linear history, branch naming and so
	// on. Only a message that also speaks of secrets is RejectSecretScanning.
	RejectRepoRules RejectKind = "repository_rules"
	// RejectForeignTip is Push's own refusal (ErrForeignTip), which no host sends.
	RejectForeignTip RejectKind = "foreign_tip"
)

// PushRejected is a push the host refused for a permanent reason. It wraps
// the git error it was read from.
type PushRejected struct {
	Kind RejectKind
	// Files are the workflow files the host named, when it named them.
	Files []string
	err   error
}

// Error is the git error's own text, so a caller that doesn't act on Kind
// reports what it always did.
func (e *PushRejected) Error() string {
	if e.err == nil {
		return "push rejected (" + string(e.Kind) + ")"
	}
	return e.err.Error()
}
func (e *PushRejected) Unwrap() error { return e.err }

var workflowFileRE = regexp.MustCompile("workflow `([^`]+)`")

// ClassifyPush returns the permanent rejection err reports, or nil for any
// other error (a network failure, a lease that lost): those stay plain.
func ClassifyPush(err error) *PushRejected {
	if err == nil {
		return nil
	}
	var already *PushRejected
	if errors.As(err, &already) {
		return already
	}
	// Only what the host said counts: git's own text carries the remote's
	// URL and the refspec, which can hold any word (a repository called
	// "secrets-api") and say nothing about why a push failed.
	msg := remoteText(err.Error())
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "without `workflows` permission"):
		rej := &PushRejected{Kind: RejectWorkflows, err: err}
		if m := workflowFileRE.FindStringSubmatch(msg); m != nil {
			rej.Files = []string{m[1]}
		}
		return rej
	case strings.Contains(low, "push cannot contain secrets") || strings.Contains(low, "github push protection") ||
		((strings.Contains(msg, "GH013") || strings.Contains(low, "push protection")) && strings.Contains(low, "secret")):
		return &PushRejected{Kind: RejectSecretScanning, err: err}
	case strings.Contains(msg, "GH013") || strings.Contains(low, "repository rule violations"):
		return &PushRejected{Kind: RejectRepoRules, err: err}
	case strings.Contains(msg, "GH001") || strings.Contains(low, "exceeds github's file size limit"):
		return &PushRejected{Kind: RejectLargeFile, err: err}
	case strings.Contains(msg, "GH006") || strings.Contains(low, "protected branch hook declined"):
		return &PushRejected{Kind: RejectProtectedBranch, err: err}
	}
	return nil
}

// remoteText is the lines of git's push output the remote wrote: its
// "remote:" lines and the "! [remote rejected]" status lines.
func remoteText(s string) string {
	var keep []string
	for _, l := range strings.Split(s, "\n") {
		t := strings.TrimSpace(l)
		if i := strings.Index(t, "remote:"); i >= 0 && (i == 0 || strings.HasSuffix(strings.TrimSpace(t[:i]), ":")) {
			keep = append(keep, t)
		} else if strings.Contains(t, "[remote rejected]") {
			keep = append(keep, t)
		}
	}
	return strings.Join(keep, "\n")
}

// classified wraps a failed push's error as a *PushRejected when it is a
// permanent refusal.
func classified(err error) error {
	if rej := ClassifyPush(err); rej != nil {
		return rej
	}
	return err
}

// WorkflowDir is where GitHub reads workflow files; its App permission
// guards exactly this directory at the repository root.
const WorkflowDir = ".github/workflows/"

// workflowRoot is WorkflowDir as a path, for the pathspec and the filter
// that name it: no trailing slash, so a change *at* the directory — a
// symlink or a submodule (a gitlink) standing where it was, which takes
// the directory and everything under it out of the tree — is reported too.
// A trailing-slash pathspec leaves a symlink out (git resolves it as a
// directory only in the revision it is asked about), and the name filter
// below, which wants the slash, would drop the path anyway.
const workflowRoot = ".github/workflows"

// The check reads every commit of the range, not the net diff at its ends,
// so a workflow file an early commit changed and a later one put back still
// counts. A merge counts for what its own tree changes against every one of
// its parents (git log -c): a clean merge of the base branch changes nothing
// the base did not, and a change made only in a merge — an evil merge, a
// conflict resolution — is the run's.
//
// The checkout's refs and configuration are the agent's, so nothing it can
// set decides what is read: every commit of the range is walked whatever
// the paths (--full-history: by default git log drops the side of a merge
// that leaves the paths as one parent had them, so a commit behind a
// `merge -s ours` would go unread), a root commit is diffed against the
// empty tree whatever log.showRoot says, a submodule standing at the
// directory is reported whatever diff.ignoreSubmodules says, refs/replace/
// cannot stand a harmless commit in for the one that is pushed, and the
// directory is matched without regard to case (a case variant is refused
// rather than argued about: no real repository needs one).
// WorkflowFiles lists, sorted, the files under .github/workflows/ that the
// commits since changed. since is the commit the run was cut from — the
// task's ref as bootstrap read it for a first run, the commit a follow-up
// started from — so a workflow edit a person made earlier on the branch, or
// a workflow file the branch already carried, is not this run's. It is what
// GitHub refuses to take from an App without the `workflows` permission.
func (r *Repo) WorkflowFiles(ctx context.Context, since string) ([]string, error) {
	return r.workflowFiles(ctx, since, "HEAD", nil)
}

// WorkflowFilesExcept is WorkflowFiles under one more bound: the commits
// the revisions in except — the bases the run works from — do not have
// either. Each bound alone is wrong in a way the other fixes.
//
// The commit the run was cut from is the only one that says what the run
// did: a base is another branch whenever the run started from one (--ref
// console with base_branch main), and measured against main a run cut from
// console looks like it added every workflow file console already carried,
// so its push was refused for files it never touched.
//
// A base is the only thing that leaves out its own commits: a base the
// agent rebased or merged into the branch carries them, and against the
// commit the run was cut from alone they look like the run's. There is more
// than one of those (the run's base of work and the branch its
// configuration came from, which a run started from another ref is most
// often told to keep up with), and each is the only one that leaves out its
// own commits: with one of them subtracted, a run cut from integration that
// merged main in is refused for the workflow file main's own commit added.
// Every member of except is a ref the agent's own git could repoint, so they
// can only ever make the list shorter; a bound the checkout cannot read as a
// commit is dropped on its own, and the others still leave out their own
// commits (see ReadableBounds). Only when nothing is left to subtract does
// the list fall back to the since side alone, which reports more rather than
// nothing.
//
// until is the commit about to be pushed, as a full commit SHA: HEAD can have
// moved since it was read.
func (r *Repo) WorkflowFilesExcept(ctx context.Context, since, until string, except ...string) ([]string, error) {
	if !IsFullSHA(until) {
		return nil, fmt.Errorf("refusing to read the commits up to %q: not a full commit SHA", until)
	}
	return r.workflowFiles(ctx, since, until, except)
}

// WorkflowFilesIn is WorkflowFiles for the commits since..until, until
// being any commit rather than HEAD: a checkpoint checks the exact commit
// it pushes. until must be a full commit SHA and since a full SHA or a
// plain ref name (see checkRange), so neither can be read as an option or
// name a moving ref like HEAD.
func (r *Repo) WorkflowFilesIn(ctx context.Context, since, until string) ([]string, error) {
	if err := checkRange(since, until); err != nil {
		return nil, err
	}
	return r.workflowFiles(ctx, since, until, nil)
}

// WorkflowFilesInExcept is WorkflowFilesExcept over since..until, until
// being any commit rather than HEAD: a checkpoint checks the exact commit
// it pushes, which the agent may have moved HEAD away from since (see
// WorkflowFilesIn).
func (r *Repo) WorkflowFilesInExcept(ctx context.Context, since, until string, except ...string) ([]string, error) {
	if err := checkRange(since, until); err != nil {
		return nil, err
	}
	for _, e := range except {
		if err := checkRange(e, until); err != nil {
			return nil, err
		}
	}
	return r.workflowFiles(ctx, since, until, except)
}

// ErrBaseUnread comes with the workflow files that changed since the start
// when a base's history could not be read: some may be that base's.
var ErrBaseUnread = errors.New("a base branch's history could not be read")

// workflowFiles lists, sorted and without duplicates, the files under
// .github/workflows/ (in any case) changed by the commits of since..until
// that none of except — when they name a revision — has, a merge for what
// it changes against all of its parents.
func (r *Repo) workflowFiles(ctx context.Context, since, until string, except []string) ([]string, error) {
	except = r.ReadableBounds(ctx, except)
	revs := []string{"log", "--format=", "--name-only", "-z", "--no-renames", "--no-ext-diff", "--no-textconv",
		"-c", "--full-history", "--root", "--ignore-submodules=none", "--end-of-options", since + ".." + until}
	for _, e := range except {
		revs = append(revs, "^"+e)
	}
	revs = append(revs, "--", ":(icase)"+workflowRoot)
	var out bytes.Buffer
	if err := r.readTrueHistory(ctx, &out, revs...); err != nil {
		if len(except) == 0 {
			return nil, err
		}
		// What the start alone says can be a base's own, so it comes with an error.
		files, serr := r.workflowFiles(ctx, since, until, nil)
		if serr != nil || len(files) == 0 {
			return nil, serr
		}
		return files, fmt.Errorf("%w: %w", ErrBaseUnread, err)
	}
	seen := make(map[string]bool)
	var files []string
	for _, f := range strings.Split(out.String(), "\x00") {
		if !strings.EqualFold(f, workflowRoot) && !hasPrefixFold(f, WorkflowDir) {
			continue
		}
		if !seen[f] {
			seen[f] = true
			files = append(files, f)
		}
	}
	slices.Sort(files) // a commit's own files come sorted, the commits do not
	return files, nil
}

// ReadableBounds keeps the bounds of except the checkout can read as a
// commit, in order, and drops the others. Each bound is read on its own: a
// bound the checkout lacks — a base branch whose tip the remote has and the
// agent never fetched — takes nothing with it, so the bounds that do resolve
// still leave out their own commits. Reading them together instead (one git
// log over the whole range) drops every bound on the one that fails, and the
// range then blames the run for a workflow file a base branch merged in, a
// refusal for work the run never did.
//
// Dropping a bound only ever makes the list longer — the commits it would
// have left out count as the run's again — so a bound that cannot be read
// cannot hide a workflow file the run changed: it can only report more.
// Every bound kept is one that resolves, and subtracting it leaves out that
// base's own commits, which are not the run's to be refused for.
func (r *Repo) ReadableBounds(ctx context.Context, except []string) []string {
	var out []string
	for _, e := range except {
		if e == "" {
			continue
		}
		if _, err := r.git(ctx, "cat-file", "-e", "--end-of-options", e+"^{commit}"); err != nil {
			if ctx.Err() != nil {
				return nil // the context is gone: read no bound rather than some
			}
			continue
		}
		out = append(out, e)
	}
	return out
}

// hasPrefixFold is strings.HasPrefix without regard to ASCII case.
func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// MaxBundleBytes caps the bundle of a run's work that is saved.
const MaxBundleBytes = 256 << 20

// MaxScanBytes caps how much of the commits' text ScanWork reads; more is
// reported as unscannable.
const MaxScanBytes = 1 << 30

// ErrBundleTooLarge means the run's commits are bigger than the cap.
var ErrBundleTooLarge = errors.New("the run's commits are too large to bundle")

// Bundle is BundleMax with MaxBundleBytes.
func (r *Repo) Bundle(ctx context.Context, since string) ([]byte, error) {
	return r.BundleMax(ctx, since, MaxBundleBytes)
}

// BundleMax packs the commits HEAD has and since doesn't into a git
// bundle, so a run's work survives a push that can't succeed. It holds only
// those commits' objects (since is a prerequisite, not included), never
// the checkout's config, credentials, reflog or untracked files.
func (r *Repo) BundleMax(ctx context.Context, since string, max int64) ([]byte, error) {
	dir, err := r.git(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	// Inside .git, never in the working tree, and removed after.
	tmp := filepath.Join(dir, "fugaro-work.bundle")
	defer os.Remove(tmp)
	// Only what ScanWork read: git would also pack a commit a graft adds.
	env, prefix := r.trueHistory()
	if err := r.withHistory(ctx, func() error {
		return r.gitRun(ctx, env, prefix, nil, nil, "bundle", "create", "--quiet", tmp, "HEAD", "^"+since)
	}); err != nil {
		return nil, err
	}
	fi, err := os.Stat(tmp)
	if err != nil {
		return nil, err
	}
	if fi.Size() > max {
		return nil, fmt.Errorf("%w (%d bytes, cap %d)", ErrBundleTooLarge, fi.Size(), max)
	}
	return os.ReadFile(tmp)
}

// WorkScan is what ScanWork found.
type WorkScan struct {
	// Hit: scan returned true for some text of the range.
	Hit bool
	// Unscannable: the range changes a file git treats as binary (by its
	// content or by .gitattributes, which the agent controls). It is scanned
	// as text, but a secret in it, compressed say, could go unseen.
	Unscannable bool
	// TooLarge: the range is more than MaxScanBytes of text; the scan
	// stopped without a verdict.
	TooLarge bool
}

// scanOverlap is how much of one chunk is read again with the next, so a
// secret split across two reads is still seen whole.
var scanOverlap = 64 << 10

// scanChunk is how much of git's output is read, and scanned, at a time.
var scanChunk = 1 << 20

// ScanWork streams every commit of since..HEAD, whole, with its patch and the
// names of the files it changes (each
// commit, not the net diff: a value committed and then removed is still in
// a bundle) through scan, which reports whether the text holds something
// that must not be copied. Nothing external runs for the diff: not
// diff.external, not a textconv, which the agent could set in .git/config
// or .gitattributes. The text is never held whole.
func (r *Repo) ScanWork(ctx context.Context, since string, scan func(text string) bool) (WorkScan, error) {
	return r.scanWork(ctx, since, "HEAD", scan, MaxScanBytes)
}

// ScanRange is ScanWork for the commits since..until, until being any
// commit rather than HEAD. until must be a full commit SHA and since a
// full SHA or a plain ref name (see checkRange).
func (r *Repo) ScanRange(ctx context.Context, since, until string, scan func(text string) bool) (WorkScan, error) {
	if err := checkRange(since, until); err != nil {
		return WorkScan{}, err
	}
	return r.scanWork(ctx, since, until, scan, MaxScanBytes)
}

// maxFormsBytes caps what FormsIn holds of git's output; tests shorten it.
var maxFormsBytes = 64 << 20

var errFormsTooLarge = errors.New("too much of the commit matches the values looked for")

// formsOutput keeps git's output up to maxFormsBytes, and stops git there.
type formsOutput struct {
	buf  bytes.Buffer
	over bool
}

func (o *formsOutput) Write(p []byte) (int, error) {
	if o.over = o.over || o.buf.Len()+len(p) > maxFormsBytes; o.over {
		return 0, errFormsTooLarge
	}
	return o.buf.Write(p)
}

// FormsIn returns those of forms that commit already holds, in a file or in a
// file's path. The forms are secrets: they reach git on stdin, never as
// arguments, which other processes and an error would show. commit must be a
// full SHA, as a ref is the agent's to move. A form that spans lines is never
// returned, as git grep reads a line at a time, nor is one holding \E, which
// ends the quoting git gives a fixed pattern. More output than maxFormsBytes is
// an error, never a partial answer.
//
// Two forms the commit holds are missed, and stay secrets: one that overlaps
// another where it stands, as git goes on after a match; and one that ends in a
// carriage return, which git strips from a pattern.
//
// shortcut: git checks no hash here, so an agent that overwrites an object of
// commit can make a secret look held. It gains the saved bundle and a checkpoint
// alone, as finalize pushes unscanned; verify the objects read if it ever scans.
func (r *Repo) FormsIn(ctx context.Context, commit string, forms []string) ([]string, error) {
	if !IsFullSHA(commit) {
		return nil, fmt.Errorf("refusing to search %q: not a full commit SHA", commit)
	}
	forms = slices.DeleteFunc(slices.Clone(forms), func(f string) bool { return f == "" || strings.ContainsAny(f, "\n\x00") || strings.Contains(f, `\E`) })
	if len(forms) == 0 {
		return nil, nil
	}
	var held formsOutput
	env, prefix := r.trueHistory()
	err := r.gitRun(ctx, env, prefix, strings.NewReader(strings.Join(forms, "\n")+"\n"), &held,
		"grep", "-h", "-o", "-a", "-F", "--no-color", "--no-line-number", "--no-column", "--no-recurse-submodules", "-f", "-", commit)
	if held.over { // first: git's own error is then only that nobody read it
		return nil, errFormsTooLarge
	}
	if err != nil && exitCode(err) != 1 { // 1 is "no match"
		return nil, err
	}
	err = r.gitRun(ctx, env, prefix, nil, &held, "ls-tree", "-r", "-z", "--full-tree", "--name-only", commit)
	if held.over {
		return nil, errFormsTooLarge
	}
	if err != nil {
		return nil, err
	}
	// git prints the longest match alone, so a shorter form is looked for in it.
	return slices.DeleteFunc(forms, func(f string) bool {
		return !bytes.Contains(held.buf.Bytes(), []byte(f))
	}), nil
}

// scanLog is the log both of scanWork's reads run. Each flag outranks a setting
// or an attribute the agent can write that would leave text out of the read.
var scanLog = []string{"log", "--root", "--diff-merges=separate", "--encoding=none", "--no-color", "--ignore-submodules=none",
	"--no-show-signature", "--no-ext-diff", "--no-textconv", "--no-renames"}

func (r *Repo) scanWork(ctx context.Context, since, until string, scan func(text string) bool, maxBytes int64) (WorkScan, error) {
	var res WorkScan
	rng := []string{"--end-of-options", "^" + since, until}
	var nums, commits bytes.Buffer
	// -z leaves a name as it is: a patch quotes an unusual one.
	err := r.readTrueHistory(ctx, &nums, slices.Concat(scanLog, []string{"--numstat", "-z", "--format="}, rng)...)
	if err != nil {
		return res, err
	}
	for _, l := range strings.Split(nums.String(), "\x00") {
		if strings.HasPrefix(l, "-\t-\t") { // a binary change
			res.Unscannable = true
			break
		}
	}
	if scan(nums.String()) {
		res.Hit = true
		return res, nil
	}
	if err := r.readTrueHistory(ctx, &commits, slices.Concat([]string{"rev-list"}, rng)...); err != nil {
		return res, err
	}
	// The commits as they are stored, since a log leaves out some headers and
	// what follows a NUL, then their patches.
	left := maxBytes
	for _, read := range []struct {
		in   io.Reader
		args []string
	}{
		{&commits, []string{"cat-file", "--batch=%(objecttype)"}},
		{nil, slices.Concat(scanLog, []string{"-p", "--text", "--format="}, rng)},
	} {
		if err := r.scanOutput(ctx, read.in, scan, &left, &res, read.args...); err != nil || res.Hit || res.TooLarge {
			return res, err
		}
	}
	return res, nil
}

// scanOutput streams what one git prints through scan, and stops it at a hit
// or once left is spent.
func (r *Repo) scanOutput(ctx context.Context, in io.Reader, scan func(text string) bool, left *int64, res *WorkScan, args ...string) error {
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	env, prefix := r.trueHistory()
	cmd, err := r.Command(sctx, env, slices.Concat(prefix, args)...)
	if err != nil {
		return err
	}
	cmd.WaitDelay = gitWaitDelay
	cmd.Stdin = in
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	tail := ""
	buf := make([]byte, scanChunk)
	for {
		// Whole chunks, so where one ends doesn't depend on the pipe.
		n, rerr := io.ReadFull(out, buf)
		if n > 0 {
			*left -= int64(n)
			window := tail + string(buf[:n])
			if scan(window) {
				res.Hit = true
				cancel()
				break
			}
			tail = window[max(0, len(window)-scanOverlap):]
			if *left < 0 {
				res.TooLarge = true
				cancel()
				break
			}
		}
		if rerr != nil {
			break
		}
	}
	werr := cmd.Wait()
	if werr != nil && !res.Hit && !res.TooLarge {
		return fmt.Errorf("git %s: %w: %s", args[0], werr, strings.TrimSpace(stderr.String()))
	}
	return nil
}
