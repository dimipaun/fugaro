package bitbucket

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

var (
	_ gitprov.CommitReader = (*Provider)(nil)
	_ gitprov.TreeReader   = (*Provider)(nil)
	_ gitprov.DirLister    = (*Provider)(nil)
)

// srcPageLen is how many entries of a directory listing one page asks for:
// the API's own maximum, so a context costs as few requests as it can.
const srcPageLen = 100

// srcMaxDepth is how deep the src listing is asked to recurse. This API has no
// "recursive" parameter: it takes max_depth, whose default of 1 answers the
// requested directory's own entries and nothing below them, so a context with
// a subdirectory would be listed as the subdirectory alone — and every file
// under it would be missing from the digest the copy stages (D1401) and from
// the ceilings the walk applies (D1398).
//
// It is asked for rather than left to the API's default — which is the one
// answer that is certainly wrong for a context — and it is bounded because it
// is what decides how much of a repository one request walks. The number is far
// past any depth a context a person writes reaches, and past either reading of
// where the count starts, from the requested directory or from the repository
// root. A context nested deeper than it is listed without the files below, and
// nothing in the reply says so: that is the one thing this read cannot tell
// from a context that ends there.
const srcMaxDepth = 100

// maxSrcPages bounds the pages a listing walks. The caller's own ceiling is
// checked as each page's entries arrive, so a directory over it stops the walk
// on the page that took it over; this bound is for the case the caller's is
// not what stops it — an API that keeps answering with a next page, or a
// context whose every entry is a directory and so counts against no file
// ceiling at all. It is a page count and not a file count because the file
// count is the caller's, and one page holds a hundred entries whatever the
// caller asked for.
const maxSrcPages = 200

// Commit implements gitprov.CommitReader: the commit a ref names, through
// GET /2.0/repositories/{workspace}/{repo}/commit/{rev}, whose "hash" is the
// commit — the read resolveFullHash already makes for a pull request's
// abbreviated hash, which is the same endpoint and the same field.
//
// An empty ref is read at the repository's own default branch, which is asked
// for rather than assumed (defaultBranch, Contents' own rule): this API needs
// a revision, so a source that names no branch would otherwise be read at the
// wrong one or none at all.
//
// A branch name holding a slash — Bitbucket's own convention
// (task/ABC-1-image) — is not resolved by the commit endpoint, escaped or
// not: the slash is read as a path separator and the first segment taken for
// the revision, so the request 404s (#5135). Such a name is resolved through
// the branch listing instead (branchHash), which already answers its commit.
//
// UNVERIFIED against the live API, like the file read beside it: the shape
// follows Bitbucket's documented commit endpoint, not a recorded response.
func (p *Provider) Commit(ctx context.Context, ref string) (string, error) {
	at := pluginwire.Printable(ref)
	rev := ref
	if rev == "" {
		name, err := p.defaultBranch(ctx)
		if err != nil {
			return "", fmt.Errorf("resolving %s: %w", at, err)
		}
		rev = name
	} else if !validContentsRef(rev) {
		return "", fmt.Errorf("resolving %s: the ref is not a commit or a branch name", at)
	}
	if proxyHash(rev) {
		return p.commitHash(ctx, rev)
	}
	hash, err := p.branchHash(ctx, rev)
	if err != nil {
		return "", fmt.Errorf("resolving %s: %w", at, err)
	}
	return hash, nil
}

// proxyHash is the shape the person proxy admits after commit/ (7-64
// lowercase hex); any other ref goes through the branch listing instead.
func proxyHash(rev string) bool {
	if len(rev) < 7 || len(rev) > 64 {
		return false
	}
	for _, c := range rev {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// resolveRef is the revision a read is made at, given a ref a caller named: a
// ref with no slash is read as it is — this API's commit and src endpoints
// resolve a plain branch name and a full commit hash — while a branch name
// holding a slash is resolved to its commit through the branch listing
// (branchHash), which is the one read that resolves it (#5135).
func (p *Provider) resolveRef(ctx context.Context, ref string) (string, error) {
	if !strings.Contains(ref, "/") {
		return ref, nil
	}
	return p.branchHash(ctx, ref)
}

// branchHash is the full commit a branch whose name holds a slash points at,
// read from the branch listing: GET
// /2.0/repositories/{workspace}/{repo}/refs/branches?q=name="<branch>", whose
// matching value's "target.hash" is the commit. It is the one read that
// resolves such a name, which the commit and src endpoints both answer 404
// for (#5135).
//
// The q filter matches rather than identifies — it can answer a near match —
// so only the value whose name is exactly the branch is taken. A listing with
// no such value is the not-found the plain commit path answers, typed the same
// way and naming the branch, so a caller that reads the two rows apart reads
// this one too (Contents' srcReadAnswer).
func (p *Provider) branchHash(ctx context.Context, name string) (string, error) {
	q := url.Values{"q": {`name="` + escapeBBQL(name) + `"`}}
	path := "/repositories/" + url.PathEscape(p.o.Workspace) + "/" + url.PathEscape(p.o.Slug) + "/refs/branches?" + q.Encode()
	var page struct {
		Values []struct {
			Name   string `json:"name"`
			Target struct {
				Hash string `json:"hash"`
			} `json:"target"`
		} `json:"values"`
	}
	if err := p.api.Do(ctx, http.MethodGet, path, nil, &page); err != nil {
		return "", err
	}
	// An empty body or {} is no answer, not a missing branch.
	if page.Values == nil {
		return "", fmt.Errorf("the branch listing for %s carries no values", pluginwire.Printable(name))
	}
	for _, b := range page.Values {
		if b.Name != name {
			continue
		}
		if !gitops.ValidCommitSHA(b.Target.Hash) {
			return "", fmt.Errorf("the branch %s resolved to %s, which is not a full commit", pluginwire.Printable(name), pluginwire.Printable(b.Target.Hash))
		}
		return b.Target.Hash, nil
	}
	return "", fmt.Errorf("%w: %w", ErrRefNotFound, &httpjson.StatusError{
		Method: http.MethodGet, URL: path, Status: http.StatusNotFound,
		Body: "no branch named " + pluginwire.Printable(name),
	})
}

// Tree implements gitprov.TreeReader: the files under path, at the commit ref,
// read from the src endpoint's directory listing and then one file read each.
//
// The listing comes first and is where the limit is enforced: GET
// /2.0/repositories/{workspace}/{repo}/src/{commit}/{path}/?pagelen=100&max_depth=100
// answers the directory's entries and the entries below them, each with its
// path, its type and its own size, so a tree over the caller's ceiling is
// refused before a file of it is read — the walk itself stops on the page that
// took it over, and maxSrcPages bounds a listing the caller's ceiling does not.
// The pages after the first are the ones the body's "next" names (srcListing):
// a walk that read the listing as one page would digest a context short of
// every file past the hundredth, and count the ceilings over those alone.
// The depth is asked for rather than assumed (srcMaxDepth): this listing
// answers one directory's own entries by default, and a context's
// subdirectories are part of the context.
//
// What comes back is each file's path relative to path — the identity a
// context's digest is taken over, which must not move when the context is
// moved inside its repository — and its bytes, read one at a time through the
// same src endpoint a file read uses. An entry that is not a file (a
// "commit_directory") is left out.
//
// A path that is not a directory is not an error of this read's to tell from
// an empty one: both answer with no entries, and the caller refuses a context
// with no files in it.
//
// The path is read with its trailing slash taken off: a context names a
// directory, and the catalog's own grammar accepts one written the way its
// example spells it ("ci/", D1391), where validContentsPath's rule is a file's
// and refuses that slash.
//
// UNVERIFIED against the live API, like the commit read and the file read
// beside it: the shape follows Bitbucket's documented src listing — its
// max_depth parameter rather than a recursive flag, and the body's "next"
// field its paging answers with, as listComments already reads one — not a
// recorded response. What this read asks the listing for is what decides which
// files a context is made of, so it is a live run of this read, against a
// context with a subdirectory in it, that is what would confirm it.
func (p *Provider) Tree(ctx context.Context, path, ref string, limit gitprov.TreeLimit) ([]gitprov.TreeFile, error) {
	at := pluginwire.Printable(path)
	dir := strings.TrimSuffix(path, "/")
	if dir != "" && dir != "." && !validContentsPath(dir) {
		return nil, fmt.Errorf("reading %s: the path is not a relative directory path inside the repository", at)
	}
	if !validContentsRef(ref) {
		return nil, fmt.Errorf("reading %s: the ref is not a commit or a branch name (%s)", at, pluginwire.Printable(ref))
	}
	resolved, err := p.resolveRef(ctx, ref)
	if err != nil {
		return nil, fmt.Errorf("reading %s: resolving %s: %w", at, pluginwire.Printable(ref), err)
	}
	entries, err := p.srcListing(ctx, dir, resolved, limit)
	if err != nil {
		return nil, fmt.Errorf("reading %s: listing the directory at %s: %w", at, pluginwire.Printable(ref), err)
	}
	prefix := ""
	if dir != "" && dir != "." {
		prefix = dir + "/"
	}
	var items []gitprov.TreeItem
	var rels, paths []string
	for _, e := range entries {
		if e.Type != "commit_file" {
			continue
		}
		rel, ok := strings.CutPrefix(e.Path, prefix)
		if !ok || rel == "" {
			continue
		}
		items = append(items, gitprov.TreeItem{Path: e.Path, Size: e.Size})
		rels, paths = append(rels, rel), append(paths, e.Path)
	}
	// Each read is bounded by what the ceiling has left, so a listing that
	// understated a file's size cannot carry the tree over it.
	datas, err := gitprov.ReadTreeFiles(ctx, items, limit, func(ctx context.Context, i int, max int64) ([]byte, error) {
		data, _, err := p.srcFile(ctx, paths[i], resolved, max)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", pluginwire.Printable(paths[i]), err)
		}
		return data, nil
	}, func() error {
		return fmt.Errorf("reading %s: the directory at %s holds more than %d files or more than %d bytes: %w",
			at, pluginwire.Printable(ref), limit.MaxFiles, limit.MaxBytes, gitprov.ErrTreeTooLarge)
	})
	if err != nil {
		return nil, err
	}
	var files []gitprov.TreeFile
	for i, d := range datas {
		files = append(files, gitprov.TreeFile{Path: rels[i], Data: d})
	}
	return files, nil
}

// srcEntry is one entry of a directory listing: the file's path from the
// repository root, what the entry is, and — for a file — its own size.
type srcEntry struct {
	Path string `json:"path"`
	Type string `json:"type"`
	Size int64  `json:"size"`
}

// srcListing walks the src endpoint's listing of one directory at rev, page by
// page, and answers every entry it holds. The listing is the directory's and
// its subdirectories' — asked for with max_depth (srcMaxDepth) — each entry
// carrying its path from the repository root, which is the path a file read is
// made with.
//
// The caller's ceiling is applied as the entries arrive, not after the walk:
// the files under path are counted and their sizes summed page by page, and
// the page that takes either over the ceiling ends the walk with the refusal —
// so a context over it costs the pages up to that one and no file read, and
// maxSrcPages is left to bound a listing the ceiling does not.
//
// The pages are the API's own: a listing names the next one in the body's
// "next" field, not in a Link header, and the URL it names is read through
// PagePath so the bearer token never follows one off the API's host
// (listComments' own rule). A walk that took a missing Link header for the
// last page would stop at the first one and answer a listing that is short
// without saying so.
func (p *Provider) srcListing(ctx context.Context, path, rev string, limit gitprov.TreeLimit) ([]srcEntry, error) {
	prefix := ""
	if path != "" && path != "." {
		prefix = path + "/"
	}
	next := p.srcListingURL(path, rev)
	var entries []srcEntry
	var files int
	var total int64
	for page := 0; next != ""; page++ {
		if page >= maxSrcPages {
			return nil, fmt.Errorf("the listing is longer than the %d pages this read walks", maxSrcPages)
		}
		var listing struct {
			Values []srcEntry `json:"values"`
			Next   string     `json:"next"`
		}
		if err := p.api.Do(ctx, http.MethodGet, next, nil, &listing); err != nil {
			return nil, err
		}
		// As in Entries: no values is no answer, and would cut the tree short.
		if listing.Values == nil {
			return nil, fmt.Errorf("the reply carries no values")
		}
		for _, e := range listing.Values {
			if e.Type != "commit_file" {
				continue
			}
			if rel, ok := strings.CutPrefix(e.Path, prefix); !ok || rel == "" {
				continue
			}
			files++
			total += e.Size
			if files > limit.MaxFiles || total > limit.MaxBytes {
				return nil, fmt.Errorf("the directory at %s holds more than %d files or more than %d bytes: %w",
					pluginwire.Printable(rev), limit.MaxFiles, limit.MaxBytes, gitprov.ErrTreeTooLarge)
			}
		}
		entries = append(entries, listing.Values...)
		next = ""
		if listing.Next != "" {
			rel, err := p.api.PagePath(listing.Next)
			if err != nil {
				return nil, err
			}
			next = rel
		}
	}
	return entries, nil
}

// srcListingURL is the src API's path for one directory: each segment escaped
// on its own (contentsURL's own rule), the ref escaped the same way, and the
// trailing slash the listing is read from. The repository root is asked for by
// the ref alone, which is how this API names it.
//
// Both parameters are named on every listing: how many entries one page may
// hold, and how deep it recurses. The API has a default for each, and its
// default depth is the requested directory's own entries, so a context is read
// whole only because both are asked for here.
func (p *Provider) srcListingURL(path, rev string) string {
	return p.srcDirURL(path, rev) + "?pagelen=" + strconv.Itoa(srcPageLen) + "&max_depth=" + strconv.Itoa(srcMaxDepth)
}

func (p *Provider) srcDirURL(path, rev string) string {
	root := "/repositories/" + url.PathEscape(p.o.Workspace) + "/" + url.PathEscape(p.o.Slug) + "/src/" + url.PathEscape(rev) + "/"
	if path == "" || path == "." {
		return root
	}
	segs := strings.Split(strings.TrimSuffix(path, "/"), "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return root + strings.Join(segs, "/") + "/"
}

// Entries implements gitprov.DirLister: the names directly under dir, from the
// src listing with no max_depth, so a repository's root costs one page of its
// own names and no file read. The pages are the body's "next", walked as
// srcListing walks them and bounded by maxSrcPages.
func (p *Provider) Entries(ctx context.Context, dir, ref string) ([]gitprov.DirEntry, error) {
	dir = strings.TrimSuffix(dir, "/")
	at := pluginwire.Printable(dir)
	if dir != "" && dir != "." && !validContentsPath(dir) {
		return nil, fmt.Errorf("listing %s: the path is not a relative directory path inside the repository", at)
	}
	if !validContentsRef(ref) {
		return nil, fmt.Errorf("listing %s: the ref is not a commit or a branch name (%s)", at, pluginwire.Printable(ref))
	}
	resolved, err := p.resolveRef(ctx, ref)
	if err != nil {
		return nil, fmt.Errorf("listing %s: resolving %s: %w", at, pluginwire.Printable(ref), err)
	}
	next := p.srcDirURL(dir, resolved) + "?pagelen=" + strconv.Itoa(srcPageLen)
	var out []gitprov.DirEntry
	for page := 0; next != ""; page++ {
		if page >= maxSrcPages {
			return nil, fmt.Errorf("listing %s: the listing is longer than the %d pages this read walks", at, maxSrcPages)
		}
		var listing struct {
			Values []srcEntry `json:"values"`
			Next   string     `json:"next"`
		}
		if err := p.api.Do(ctx, http.MethodGet, next, nil, &listing); err != nil {
			return nil, fmt.Errorf("listing %s: %w", at, err)
		}
		// An empty body or {} is no answer: taken for a last page it would cut
		// the listing short, and a caller reads a missing name as absent.
		if listing.Values == nil {
			return nil, fmt.Errorf("listing %s: the reply carries no values", at)
		}
		for _, e := range listing.Values {
			out = append(out, gitprov.DirEntry{Name: path.Base(e.Path), Dir: e.Type == "commit_directory"})
		}
		next = ""
		if listing.Next != "" {
			if next, err = p.api.PagePath(listing.Next); err != nil {
				return nil, fmt.Errorf("listing %s: %w", at, err)
			}
		}
	}
	return out, nil
}
