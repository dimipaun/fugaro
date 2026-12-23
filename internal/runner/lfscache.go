package runner

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gitops"
)

// lfsPointer is one LFS object a checkout's tree names.
type lfsPointer struct {
	oid  string
	size int64
}

// lfsPointerMax is git-lfs's own bound: a blob this size or larger is never a
// pointer.
const lfsPointerMax = 1024

// lfsCacheBound bounds each of restoreLFS and saveLFS: the 10-minute cap of
// the runtime cache's own restore (restoreBound), since the workflow's total,
// which that bound also reads, is not known before the checkout.
var lfsCacheBound = 10 * time.Minute

var lfsWaitDelay = 5 * time.Second

// restoreLFS fills .git/lfs/objects from cache2/<repo>/_lfs/<oid> (D4548, F23)
// for the LFS pointers in ref's tree, before the checkout whose smudge would
// otherwise download them. A cached object is placed only when its bytes hash
// to its oid: one poisoned object would otherwise reach every later run of the
// repository. It returns the pointers it did not restore, for saveLFS; any
// failure only logs, because the forge still serves the object.
func (r *run) restoreLFS(ctx context.Context, repo *gitops.Repo, ref string) []lfsPointer {
	if r.d.Bucket == nil || r.d.Store == nil {
		return nil
	}
	if r.d.CacheRoot == "" {
		r.d.Log.Info("lfs cache skipped: this run's bucket access has no cache root")
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, lfsCacheBound)
	defer cancel()
	ptrs, err := lfsPointers(ctx, repo, ref)
	if err != nil {
		r.d.Log.Warn("lfs cache skipped: reading the tree's pointers failed", "err", r.redact(err.Error()))
		return nil
	}
	if len(ptrs) == 0 {
		return nil
	}
	dir, err := lfsObjectsDir(ctx, repo)
	if err != nil {
		r.d.Log.Warn("lfs cache skipped", "err", r.redact(err.Error()))
		return nil
	}
	var pending []lfsPointer
	restored := 0
	for _, p := range ptrs {
		dest := lfsObjectPath(dir, p.oid)
		// Already here (a baked checkout's): nothing to restore, and it was
		// not this run's download to save.
		if _, err := os.Lstat(dest); err == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			r.d.Log.Warn("lfs cache skipped", "err", r.redact(err.Error()))
			return nil
		}
		_, _, gen, err := r.d.Bucket.GetFileExactlyGen(ctx, r.lfsKey(p.oid), dest, p.oid, p.size, false, false)
		switch {
		case err == nil:
			restored++
			continue
		case errors.Is(err, blobx.ErrNotExist):
		case errors.Is(err, blobx.ErrMismatch), errors.Is(err, blobx.ErrChanged), errors.Is(err, blobx.ErrTooLarge):
			r.d.Log.Warn("lfs cache object does not match its oid; skipped", "oid", p.oid)
			// Create-only saves would never replace it, so every later run
			// would skip it too. Only a hash mismatch proves the entry bad:
			// the size limit is the pointer's own, which a forged pointer
			// could shrink to wipe a good shared entry.
			if errors.Is(err, blobx.ErrMismatch) {
				r.dropPoisoned(ctx, p.oid, gen)
			}
		default:
			r.d.Log.Warn("lfs cache read failed; the forge serves the objects", "err", r.redact(err.Error()))
			return nil
		}
		pending = append(pending, p)
	}
	r.d.Log.Info("lfs cache restored", "objects", restored, "missed", len(pending))
	return pending
}

// dropPoisoned deletes the entry only at the generation that was read wrong, so
// a good copy written since is never removed. A driver with no generations
// compares bytes instead, which needs them whole: an object over MaxReadBytes
// is left alone.
func (r *run) dropPoisoned(ctx context.Context, oid string, gen int64) {
	key := r.lfsKey(oid)
	var prev []byte
	if gen == 0 {
		cur, _, err := r.d.Bucket.Read(ctx, key)
		if err != nil {
			return
		}
		if sum := sha256.Sum256(cur); hex.EncodeToString(sum[:]) == oid {
			return
		}
		prev = cur
	}
	if err := r.d.Bucket.DeleteIf(ctx, key, gen, prev); err != nil && !errors.Is(err, blobx.ErrConflict) {
		r.d.Log.Warn("lfs cache entry not deleted", "oid", oid, "err", r.redact(err.Error()))
	}
}

// saveLFS writes each object restoreLFS did not restore, after the checkout
// brought it in, to the cache. An object whose bytes do not hash to its oid is
// never saved. It runs in bootstrap, before the agent starts, so nothing else
// writes .git/lfs/objects between the hash and the upload.
func (r *run) saveLFS(ctx context.Context, repo *gitops.Repo, pending []lfsPointer) {
	if len(pending) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, lfsCacheBound)
	defer cancel()
	dir, err := lfsObjectsDir(ctx, repo)
	if err != nil {
		r.d.Log.Warn("lfs cache save skipped", "err", r.redact(err.Error()))
		return
	}
	saved := 0
	for _, p := range pending {
		path := lfsObjectPath(dir, p.oid)
		sum, err := fileSHA256(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || sum != p.oid {
			r.d.Log.Warn("lfs object does not match its oid; not cached", "oid", p.oid)
			continue
		}
		_, put, err := r.d.Bucket.PutFile(ctx, r.lfsKey(p.oid), path, "application/octet-stream", true)
		switch {
		case err == nil && put != p.oid:
			r.d.Log.Warn("lfs object changed during its save; the cached copy does not match its oid", "oid", p.oid)
		case err == nil:
			saved++
		case errors.Is(err, blobx.ErrExists):
		default:
			r.d.Log.Warn("lfs cache save failed", "err", r.redact(err.Error()))
			return
		}
	}
	r.d.Log.Info("lfs cache saved", "objects", saved)
}

func (r *run) lfsKey(oid string) string {
	return r.d.CacheRoot + r.d.Store.Slug() + "/_lfs/" + oid
}

// shortcut: ignores a repository's lfs.storage override; read it if one appears.
func lfsObjectsDir(ctx context.Context, repo *gitops.Repo) (string, error) {
	out, err := lfsGit(ctx, repo, nil, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	return filepath.Join(strings.TrimSpace(string(out)), "lfs", "objects"), nil
}

func lfsObjectPath(dir, oid string) string {
	return filepath.Join(dir, oid[:2], oid[2:4], oid)
}

// lfsPointers reads the LFS pointers in ref's tree without checking it out: the
// paths .gitattributes marks filter=lfs, whose blobs a blobless clone then
// fetches in one call before they are parsed.
func lfsPointers(ctx context.Context, repo *gitops.Repo, ref string) ([]lfsPointer, error) {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return nil, fmt.Errorf("refusing ref %q", ref)
	}
	if _, err := lfsGit(ctx, repo, nil, "fetch", "--quiet", "origin", ref); err != nil {
		return nil, err
	}
	tree, err := lfsGit(ctx, repo, nil, "ls-tree", "-r", "-z", "FETCH_HEAD")
	if err != nil {
		return nil, err
	}
	blobOf := map[string]string{}
	var paths bytes.Buffer
	for _, e := range bytes.Split(tree, []byte{0}) {
		meta, path, ok := strings.Cut(string(e), "\t")
		if f := strings.Fields(meta); ok && len(f) == 3 && f[1] == "blob" {
			blobOf[path] = f[2]
			paths.WriteString(path + "\x00")
		}
	}
	if len(blobOf) == 0 {
		return nil, nil
	}
	attrs, err := lfsGit(ctx, repo, &paths, "check-attr", "-z", "--stdin", "--source=FETCH_HEAD", "filter")
	if err != nil {
		return nil, err
	}
	var oids []string
	f := bytes.Split(attrs, []byte{0})
	for i := 0; i+2 < len(f); i += 3 {
		if string(f[i+2]) == "lfs" {
			if oid, ok := blobOf[string(f[i])]; ok {
				oids = append(oids, oid)
			}
		}
	}
	if len(oids) == 0 {
		return nil, nil
	}
	list := strings.Join(oids, "\n") + "\n"
	// One fetch for every missing pointer blob; a failure leaves cat-file below
	// to fetch them one by one.
	if missing, err := lfsGitEnv(ctx, repo, []string{"GIT_NO_LAZY_FETCH=1"}, strings.NewReader(list), "cat-file", "--batch-check"); err == nil {
		var want []string
		for _, line := range strings.Split(string(missing), "\n") {
			if oid, ok := strings.CutSuffix(line, " missing"); ok {
				want = append(want, oid)
			}
		}
		if len(want) > 0 {
			_, _ = lfsGit(ctx, repo, strings.NewReader(strings.Join(want, "\n")+"\n"), "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--recurse-submodules=no", "origin", "--stdin")
		}
	}
	// Only blobs small enough to be pointers are read: a path marked
	// filter=lfs can hold real content, and --batch would load all of it.
	sizes, err := lfsGit(ctx, repo, strings.NewReader(list), "cat-file", "--batch-check")
	if err != nil {
		return nil, err
	}
	var small []string
	for _, line := range strings.Split(string(sizes), "\n") {
		if f := strings.Fields(line); len(f) == 3 && f[1] == "blob" {
			if n, err := strconv.Atoi(f[2]); err == nil && n < lfsPointerMax {
				small = append(small, f[0])
			}
		}
	}
	if len(small) == 0 {
		return nil, nil
	}
	var ptrs []lfsPointer
	err = lfsStream(ctx, repo, strings.NewReader(strings.Join(small, "\n")+"\n"), func(out io.Reader) {
		ptrs = readLFSBatch(out)
	}, "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	return ptrs, nil
}

// readLFSBatch parses cat-file --batch output as it arrives, so the pointer
// bodies are never all held at once.
func readLFSBatch(r io.Reader) []lfsPointer {
	var ptrs []lfsPointer
	seen := map[string]bool{}
	br := bufio.NewReader(r)
	for {
		head, err := br.ReadString('\n')
		if err != nil {
			break
		}
		f := strings.Fields(head)
		if len(f) != 3 || f[1] != "blob" {
			continue
		}
		n, err := strconv.Atoi(f[2])
		if err != nil || n < 0 {
			break
		}
		body := make([]byte, n+1)
		if _, err := io.ReadFull(br, body); err != nil {
			break
		}
		if p, ok := parseLFSPointer(body[:n]); ok && !seen[p.oid] {
			seen[p.oid] = true
			ptrs = append(ptrs, p)
		}
	}
	return ptrs
}

// parseLFSPointer accepts only a v1 pointer whose oid is 64 lowercase hex
// characters: the oid becomes an object name and a local path.
func parseLFSPointer(b []byte) (lfsPointer, bool) {
	if len(b) >= lfsPointerMax {
		return lfsPointer{}, false
	}
	lines := strings.Split(string(b), "\n")
	if lines[0] != "version https://git-lfs.github.com/spec/v1" {
		return lfsPointer{}, false
	}
	p := lfsPointer{size: -1}
	for _, l := range lines[1:] {
		if v, ok := strings.CutPrefix(l, "oid sha256:"); ok {
			p.oid = v
		} else if v, ok := strings.CutPrefix(l, "size "); ok {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
				p.size = n
			}
		}
	}
	if len(p.oid) != 64 || p.size < 0 || strings.Trim(p.oid, "0123456789abcdef") != "" {
		return lfsPointer{}, false
	}
	return p, true
}

func fileSHA256(path string) (string, error) {
	f, err := blobx.OpenSource(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func lfsGit(ctx context.Context, repo *gitops.Repo, stdin io.Reader, args ...string) ([]byte, error) {
	return lfsGitEnv(ctx, repo, nil, stdin, args...)
}

// lfsGitEnv runs git as gitops does: hooks off, the checkout's environment
// (its git credentials, never the model key).
func lfsGitEnv(ctx context.Context, repo *gitops.Repo, extra []string, stdin io.Reader, args ...string) ([]byte, error) {
	var stdout bytes.Buffer
	if err := lfsRun(ctx, repo, extra, stdin, &stdout, args...); err != nil {
		return nil, err
	}
	return stdout.Bytes(), nil
}

func lfsRun(ctx context.Context, repo *gitops.Repo, extra []string, stdin io.Reader, stdout io.Writer, args ...string) error {
	cmd, stderr, err := lfsCmd(ctx, repo, extra, stdin, args...)
	if err != nil {
		return err
	}
	cmd.Stdout = stdout
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// lfsStream hands git's stdout to read as it arrives, so a large output is
// never held whole.
func lfsStream(ctx context.Context, repo *gitops.Repo, stdin io.Reader, read func(io.Reader), args ...string) error {
	cmd, stderr, err := lfsCmd(ctx, repo, nil, stdin, args...)
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("git %s: %w", args[0], err)
	}
	read(out)
	_, _ = io.Copy(io.Discard, out) // never leave git blocked on a full pipe
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func lfsCmd(ctx context.Context, repo *gitops.Repo, extra []string, stdin io.Reader, args ...string) (*exec.Cmd, *bytes.Buffer, error) {
	cmd, err := repo.Command(ctx, append(repo.Environ(), extra...), append([]string{"-c", "core.hooksPath=" + os.DevNull}, args...)...)
	if err != nil {
		return nil, nil, err
	}
	cmd.Stdin = stdin
	// A credential helper's leftover child can hold the pipes open after git
	// exits, as gitops' gitWaitDelay explains.
	cmd.WaitDelay = lfsWaitDelay
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	return cmd, &stderr, nil
}
