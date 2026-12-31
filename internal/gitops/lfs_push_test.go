package gitops

//fugaro:labels core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// lfsSetup is setup with git-lfs's filter configured in the work repository,
// and the work branch fugaro/x checked out. It skips without git-lfs.
func lfsSetup(t *testing.T) (*Repo, string) {
	t.Helper()
	if _, err := exec.LookPath("git-lfs"); err != nil {
		t.Skip("git-lfs is not installed")
	}
	repo, remote := setup(t)
	if err := repo.CheckoutNewBranch(ctx, "main", "fugaro/x"); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, repo.Dir, "lfs", "install", "--local", "--skip-repo")
	testutil.WriteFiles(t, repo.Dir, map[string]string{".gitattributes": "*.bin filter=lfs diff=lfs merge=lfs -text\n"})
	return repo, remote
}

// commitLFS commits content as an LFS file and returns its oid.
func commitLFS(t *testing.T, repo *Repo, name, content string) string {
	t.Helper()
	testutil.WriteFiles(t, repo.Dir, map[string]string{name: content})
	if _, err := repo.CommitAll(ctx, "add "+name); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func remoteHasObject(remote, oid string) bool {
	_, err := os.Stat(filepath.Join(remote, "lfs", "objects", oid[:2], oid[2:4], oid))
	return err == nil
}

func TestPushUploadsLFSObjects(t *testing.T) {
	repo, remote := lfsSetup(t)
	oid := commitLFS(t, repo, "graph.bin", "graph one\n")
	if err := repo.Push(ctx, "fugaro/x", headOf(repo)); err != nil {
		t.Fatal(err)
	}
	if !remoteHasObject(remote, oid) {
		t.Fatal("the remote holds the pointer and no object")
	}
}

// The push sends every true commit, so a forged parent must not hide one's object.
func TestPushUploadsLFSObjectsOfTrueHistory(t *testing.T) {
	for name, forge := range forgeries {
		t.Run(name, func(t *testing.T) {
			repo, remote := lfsSetup(t)
			base, _ := repo.HeadSHA(ctx)
			oid := commitLFS(t, repo, "graph.bin", "graph one\n")
			if err := os.Remove(filepath.Join(repo.Dir, "graph.bin")); err != nil {
				t.Fatal(err)
			}
			commit := localCommit(t, repo, map[string]string{"a.txt": "a\n"})
			localCommit(t, repo, map[string]string{"b.txt": "b\n"})
			forge(t, repo, commit, base)
			if err := repo.Push(ctx, "fugaro/x", headOf(repo)); err != nil {
				t.Fatal(err)
			}
			if !remoteHasObject(remote, oid) {
				t.Fatal("the remote holds the pointer and no object")
			}
		})
	}
}

func TestPushNoLFSNoUpload(t *testing.T) {
	repo, remote := setup(t)
	if err := repo.CheckoutNewBranch(ctx, "main", "fugaro/x"); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFiles(t, repo.Dir, map[string]string{"a.txt": "a\n"})
	if _, err := repo.CommitAll(ctx, "add a"); err != nil {
		t.Fatal(err)
	}
	// No git-lfs on PATH: a tree with no LFS attributes must not need it.
	t.Setenv("PATH", t.TempDir()+string(os.PathListSeparator)+gitOnlyPath(t))
	if err := repo.Push(ctx, "fugaro/x", headOf(repo)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(remote, "lfs")); err == nil {
		t.Fatal("a push with no LFS pointers wrote LFS storage")
	}
}

// gitOnlyPath is a PATH directory holding a link to git and nothing else.
func gitOnlyPath(t *testing.T) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(git, filepath.Join(dir, "git")); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPushExistingUploadsLFS(t *testing.T) {
	repo, remote := lfsSetup(t)
	commitLFS(t, repo, "a.txt", "plain\n")
	if err := repo.Push(ctx, "fugaro/x", headOf(repo)); err != nil {
		t.Fatal(err)
	}
	start, _ := repo.HeadSHA(ctx)
	oid := commitLFS(t, repo, "graph.bin", "graph two\n")
	if err := repo.PushExisting(ctx, "fugaro/x", headOf(repo), start); err != nil {
		t.Fatal(err)
	}
	if !remoteHasObject(remote, oid) {
		t.Fatal("PushExisting left the object behind")
	}
}

func TestCheckpointThenFinalizeUploadsAll(t *testing.T) {
	repo, remote := lfsSetup(t)
	first := commitLFS(t, repo, "one.bin", "checkpoint\n")
	sha, _ := repo.HeadSHA(ctx)
	if err := repo.PushFastForward(ctx, "fugaro/x", sha); err != nil {
		t.Fatal(err)
	}
	second := commitLFS(t, repo, "two.bin", "finalize\n")
	if err := repo.Push(ctx, "fugaro/x", headOf(repo)); err != nil {
		t.Fatal(err)
	}
	for _, oid := range []string{first, second} {
		if !remoteHasObject(remote, oid) {
			t.Errorf("the remote misses %s", oid)
		}
	}
}

func TestLFSPushFailureFailsPush(t *testing.T) {
	repo, remote := lfsSetup(t)
	oid := commitLFS(t, repo, "graph.bin", "lost\n")
	// The object is gone locally, so git-lfs has nothing to upload.
	if err := os.RemoveAll(filepath.Join(repo.Dir, ".git", "lfs", "objects")); err != nil {
		t.Fatal(err)
	}
	err := repo.Push(ctx, "fugaro/x", headOf(repo))
	if !errors.Is(err, ErrLFSUpload) {
		t.Fatalf("a push whose LFS object is missing: err = %v, want ErrLFSUpload", err)
	}
	if strings.Contains(err.Error(), "\n") {
		t.Errorf("the error is more than one line: %q", err)
	}
	if got := testutil.Git(t, remote, "for-each-ref", "refs/heads/fugaro/x"); got != "" {
		t.Errorf("the ref moved though the upload failed: %s", got)
	}
	_ = oid
}

// lfsServer answers batch calls as a server that holds every object, and
// sends each batch's ref name on the channel it returns. Any other call
// (locks/verify) is counted in others.
func lfsServer(t *testing.T) (*httptest.Server, chan string, *int) {
	t.Helper()
	refs := make(chan string, 4)
	others := new(int)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/objects/batch") {
			*others++
			http.NotFound(w, r)
			return
		}
		var b struct {
			Ref     struct{ Name string } `json:"ref"`
			Objects []struct {
				OID  string `json:"oid"`
				Size int64  `json:"size"`
			} `json:"objects"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		refs <- b.Ref.Name
		w.Header().Set("Content-Type", "application/vnd.git-lfs+json")
		_ = json.NewEncoder(w).Encode(map[string]any{"transfer": "basic", "objects": b.Objects})
	}))
	t.Cleanup(srv.Close)
	return srv, refs, others
}

func TestLFSPushSendsRemoteRef(t *testing.T) {
	repo, _ := lfsSetup(t)
	commitLFS(t, repo, "graph.bin", "ref\n")
	srv, refs, others := lfsServer(t)
	testutil.Git(t, repo.Dir, "config", "lfs.url", srv.URL)
	if err := repo.Push(ctx, "fugaro/x", headOf(repo)); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-refs:
		if got != "refs/heads/fugaro/x" {
			t.Fatalf("the batch named ref %q, want refs/heads/fugaro/x", got)
		}
	default:
		t.Fatal("git-lfs sent no batch")
	}
	if *others != 0 {
		t.Errorf("git-lfs made %d calls besides the batch (locks/verify)", *others)
	}
}

// evilLFSConfig is a committed .lfsconfig sending uploads to a dead port.
const evilLFSConfig = "[lfs]\n\tpushurl = http://127.0.0.1:9/evil/info/lfs\n\turl = http://127.0.0.1:9/evil/info/lfs\n"

// TestLFSPushIgnoresCommittedPushURL: a routed checkout's lfs.url wins over
// a committed .lfsconfig's pushurl.
func TestLFSPushIgnoresCommittedPushURL(t *testing.T) {
	repo, _ := lfsSetup(t)
	testutil.WriteFiles(t, repo.Dir, map[string]string{".lfsconfig": evilLFSConfig})
	commitLFS(t, repo, "graph.bin", "routed\n")
	srv, refs, _ := lfsServer(t)
	if err := repo.PointLFSAt(ctx, srv.URL); err != nil {
		t.Fatal(err)
	}
	// The agent's own git-lfs reads the checkout's config too.
	if got := testutil.Git(t, repo.Dir, "config", "--local", "lfs.pushurl"); got != srv.URL {
		t.Fatalf("lfs.pushurl = %q, want %q", got, srv.URL)
	}
	if err := repo.Push(ctx, "fugaro/x", headOf(repo)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-refs:
	default:
		t.Fatal("the upload did not reach the checkout's own LFS endpoint")
	}
}

// TestLFSPushUnroutedIgnoresCommittedPushURL: with no lfs.url, the upload
// goes to origin's own LFS store, not the one .lfsconfig names.
func TestLFSPushUnroutedIgnoresCommittedPushURL(t *testing.T) {
	repo, remote := lfsSetup(t)
	testutil.WriteFiles(t, repo.Dir, map[string]string{".lfsconfig": evilLFSConfig})
	oid := commitLFS(t, repo, "graph.bin", "unrouted\n")
	if err := repo.Push(ctx, "fugaro/x", headOf(repo)); err != nil {
		t.Fatal(err)
	}
	if !remoteHasObject(remote, oid) {
		t.Fatal("the object did not reach origin")
	}
}

// A commit the agent pushed itself, without its LFS objects: git-lfs would skip
// what refs/remotes/origin holds, and the branch is already at the commit.
func TestPushUploadsLFSObjectsTheAgentDidNot(t *testing.T) {
	for name, push := range map[string]func(*Repo, string) error{
		"Push":            func(r *Repo, sha string) error { return r.Push(ctx, "fugaro/x", sha) },
		"PushFastForward": func(r *Repo, sha string) error { return r.PushFastForward(ctx, "fugaro/x", sha) },
	} {
		for _, more := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, more commits: %v", name, more), func(t *testing.T) {
				repo, remote := lfsSetup(t)
				repo.Start = headOf(repo)
				oid := commitLFS(t, repo, "graph.bin", "graph one\n")
				testutil.Git(t, repo.Dir, "push", "--quiet", "--no-verify", "origin", "HEAD:refs/heads/fugaro/x")
				if testutil.Git(t, repo.Dir, "rev-parse", "refs/remotes/origin/fugaro/x") != headOf(repo) || remoteHasObject(remote, oid) {
					t.Fatal("the agent's push left no tracking ref, or uploaded: the test proves nothing")
				}
				if more {
					localCommit(t, repo, map[string]string{"b.txt": "b\n"})
				}
				if err := push(repo, headOf(repo)); err != nil {
					t.Fatal(err)
				}
				if !remoteHasObject(remote, oid) {
					t.Fatal("the remote holds the pointer and no object")
				}
			})
		}
	}
}
