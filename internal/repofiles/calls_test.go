package repofiles

// What one repository costs, counted at the real Bitbucket adapter's host, and
// what a root listing may and may not decide.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/recipe"
)

const settingsPath, backlogPath = ".claude/settings.json", "docs/backlog/"

// typical is A2's repository: a fugaro.yaml, a .claude/settings.json and a
// docs/ folder with no backlog in it.
func typical(t *testing.T) *bitServer {
	f := newBitServer(t, "acme/web")
	f.repo([]byte("agent: {}\n"), nil)
	f.noFolder()
	f.fileAt(settingsPath, "{}\n")
	f.root([]string{"README.md", YAML}, ".claude", "docs")
	return f
}

func TestReadCostsAtMostSixBitbucketCalls(t *testing.T) {
	f := typical(t)
	r := readRepo(t, context.Background(), "acme/web", "bitbucket", f.provider(t), settingsPath, backlogPath)
	if r.Unread != "" || string(r.YAML) != "agent: {}\n" || len(files(r, settingsPath)) != 1 || len(files(r, backlogPath)) != 0 {
		t.Fatalf("answer = %+v, want its two files and no backlog", r)
	}
	if asked := f.asked(); len(asked) > 6 {
		t.Errorf("%d calls, want at most 6:\n%s", len(asked), strings.Join(asked, "\n"))
	}
}

func TestReadSkipsWhatTheRootLacks(t *testing.T) {
	f := newBitServer(t, "acme/web")
	f.repo(nil, nil)
	f.root([]string{"README.md"}, "docs")
	r := readRepo(t, context.Background(), "acme/web", "bitbucket", f.provider(t), settingsPath, "Dockerfile", backlogPath)
	if r.Unread != "" || r.YAML != nil || r.Recipes != nil {
		t.Fatalf("answer = %+v, want a repository that holds none of them", r)
	}
	// Every path asked for is still answered, in order.
	if want := []string{settingsPath, "Dockerfile", backlogPath}; !slices.EqualFunc(r.Extra, want, func(e Extra, p string) bool { return e.Path == p && len(e.Files) == 0 }) {
		t.Errorf("extra paths = %v, want %q with no files", r.Extra, want)
	}
	want := []string{f.at(""), f.branch(), f.rootListing(), f.listingAt(backlogPath)}
	if asked := f.asked(); !slices.Equal(asked, want) {
		t.Errorf("asked for %q, want %q", asked, want)
	}
}

// TestReadLeavesAnUncleanPathToTheAdapter: "./x" names no root entry, which
// says nothing about x.
func TestReadLeavesAnUncleanPathToTheAdapter(t *testing.T) {
	f := typical(t)
	r := readRepo(t, context.Background(), "acme/web", "bitbucket", f.provider(t), "./README.md")
	if !strings.Contains(r.Unread, "not a relative file path") {
		t.Errorf("Unread = %q, want the adapter's refusal of the path", r.Unread)
	}
}

func TestReadFailedListingReadsEveryPath(t *testing.T) {
	for name, reply := range map[string]bitReply{
		"refused":        {status: http.StatusInternalServerError, body: `{"error": {"message": "boom"}}`},
		"not found":      {status: http.StatusNotFound, body: `{"error": {"message": "gone"}}`},
		"not json":       {status: http.StatusOK, body: "<html>"},
		"cut short":      {status: http.StatusOK, body: `{"values": [{"path": "docs", "type": "commit_directory"}], "next": "NEXT"}`},
		"no values":      {status: http.StatusOK, body: `{}`},
		"no body at all": {status: http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) { readsEveryPath(t, reply) })
	}
}

func TestReadEmptyListingReadsEveryPath(t *testing.T) {
	readsEveryPath(t, bitReply{status: http.StatusOK, body: `{"values": []}`})
}

// readsEveryPath holds a repository whose root listing answers reply to the
// files it really has.
func readsEveryPath(t *testing.T, reply bitReply) {
	t.Helper()
	f := newBitServer(t, "acme/web")
	f.repo([]byte("agent: {}\n"), []ghEntry{{Path: "poc.yaml", Data: "name: poc\n"}})
	f.fileAt(settingsPath, "{}\n")
	f.dirAt("docs/backlog", []ghEntry{{Path: "1-a.md", Data: "# a\n"}})
	next := f.at("/src/" + bitSHA + "/?page=2")
	reply.ctype = "application/json"
	reply.body = strings.ReplaceAll(reply.body, "NEXT", f.srv.URL+next)
	f.routes[f.rootListing()] = reply
	// The page after a cut-short listing answers nothing at all.
	f.routes[next] = bitReply{status: http.StatusOK, ctype: "application/json"}
	r := readRepo(t, context.Background(), "acme/web", "bitbucket", f.provider(t), settingsPath, backlogPath)
	if r.Unread != "" || string(r.YAML) != "agent: {}\n" || len(r.Recipes) != 1 || len(files(r, settingsPath)) != 1 || len(files(r, backlogPath)) != 1 {
		t.Errorf("answer = %+v, want every file the repository holds", r)
	}
	if !slices.Contains(f.asked(), f.rootListing()) {
		t.Error("the root was not listed")
	}
}

// refs records the ref every read of a provider names.
type refs struct {
	*fake.Provider
	commits, reads []string
}

func (p *refs) Commit(ctx context.Context, ref string) (string, error) {
	p.commits = append(p.commits, ref)
	return p.Provider.Commit(ctx, ref)
}
func (p *refs) Contents(ctx context.Context, path, ref string) ([]byte, error) {
	p.reads = append(p.reads, ref)
	return p.Provider.Contents(ctx, path, ref)
}
func (p *refs) Tree(ctx context.Context, path, ref string, limit gitprov.TreeLimit) ([]gitprov.TreeFile, error) {
	p.reads = append(p.reads, ref)
	return p.Provider.Tree(ctx, path, ref, limit)
}

// Entries fails, so every path is read and its ref recorded.
func (p *refs) Entries(_ context.Context, _, ref string) ([]gitprov.DirEntry, error) {
	p.reads = append(p.reads, ref)
	return nil, errors.New("no listing")
}

func newRefs() *refs {
	return &refs{Provider: &fake.Provider{Repo: "acme/app", State: fake.State{
		DefaultBranch: "trunk", Commits: map[string]string{"": fakeSHA, "trunk": fakeSHA},
		Files: map[string]string{YAML: "agent: {}\n", settingsPath: "{}\n", recipe.RepoDir + "/poc.yaml": "name: poc\n"},
	}}}
}

// TestReadResolvesGitHubByTheEmptyRef: a branch name sent to GitHub could also
// match a tag, so only Bitbucket is asked by name.
func TestReadResolvesGitHubByTheEmptyRef(t *testing.T) {
	for kind, want := range map[string]string{"github": "", "bitbucket": "trunk"} {
		p := newRefs()
		if r := readRepo(t, context.Background(), "acme/app", kind, p); r.Unread != "" || r.Head != fakeSHA {
			t.Fatalf("%s: answer = %+v", kind, r)
		}
		if !slices.Equal(p.commits, []string{want}) {
			t.Errorf("%s: resolved %q, want %q once", kind, p.commits, want)
		}
	}
}

func TestReadEverythingAtOneCommit(t *testing.T) {
	p := newRefs()
	r := readRepo(t, context.Background(), "acme/app", "bitbucket", p, settingsPath)
	if r.Unread != "" || r.YAML == nil || len(r.Recipes) != 1 || len(files(r, settingsPath)) != 1 {
		t.Fatalf("answer = %+v, want every file", r)
	}
	if want := []string{fakeSHA, fakeSHA, fakeSHA, fakeSHA}; !slices.Equal(p.reads, want) {
		t.Errorf("read at %q, want the listing and three files at the one commit", p.reads)
	}
}

// TestReadBitbucketWithNoDefaultBranchIsUnread: a repository with no commit
// yet names none.
func TestReadBitbucketWithNoDefaultBranchIsUnread(t *testing.T) {
	f := newBitServer(t, "acme/web")
	f.routes[f.at("")] = bitReply{status: http.StatusOK, ctype: "application/json", body: `{"is_private": true, "mainbranch": null}`}
	r := readRepo(t, context.Background(), "acme/web", "bitbucket", f.provider(t))
	if !strings.Contains(r.Unread, "the repository names no default branch") {
		t.Errorf("Unread = %q, want it to say no default branch is named", r.Unread)
	}
}

// TestReadCommitGoneIsNotAnAbsentFile: the file's 404 comes with the commit's.
func TestReadCommitGoneIsNotAnAbsentFile(t *testing.T) {
	f := newBitServer(t, "acme/web")
	f.repo(nil, nil)
	delete(f.routes, f.at("/commit/"+bitSHA))
	r := readRepo(t, context.Background(), "acme/web", "bitbucket", f.provider(t))
	if !strings.Contains(r.Unread, "its "+YAML+" could not be read") {
		t.Errorf("Unread = %q, want the file named as not read", r.Unread)
	}
}

// TestReadUnconfirmedBitbucket404IsNotAnAbsentFile: the adapter could not
// confirm the file's 404, so nothing is known about the file.
func TestReadUnconfirmedBitbucket404IsNotAnAbsentFile(t *testing.T) {
	f := newBitServer(t, "acme/web")
	f.repo(nil, nil)
	f.fail(f.at("/commit/"+bitSHA), http.StatusInternalServerError, `{}`)
	r := readRepo(t, context.Background(), "acme/web", "bitbucket", f.provider(t))
	if !strings.Contains(r.Unread, "its "+YAML+" could not be read") {
		t.Errorf("Unread = %q, want the file named as not read", r.Unread)
	}
}

// TestAbsentIsNotGitHubsMissingRef: GitHub answers 404 for both.
func TestAbsentIsNotGitHubsMissingRef(t *testing.T) {
	for body, want := range map[string]bool{
		`{"message":"Not Found"}`:                       true,
		`{"message":"No commit found for the ref abc"}`: false,
	} {
		err := fmt.Errorf("reading x: %w", &httpjson.StatusError{Method: "GET", URL: "/x", Status: http.StatusNotFound, Body: body})
		if got := absent(err); got != want {
			t.Errorf("absent(%s) = %v, want %v", body, got, want)
		}
	}
}
