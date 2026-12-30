package gitops

// Whether a commit to push undoes what the commits of a list did
// (docs/persons-commits, R5). git lists the changes and their hunks; whether a
// hunk applies is judged here, on the lines themselves: `git apply` would cost
// a process for each hunk of each range, and settings can change what it takes.

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// UndoneChange is a file in which a commit's change is undone.
type UndoneChange struct{ Commit, Path string }

// treeEntry is a path in a tree; its zero value is no file.
type treeEntry struct{ mode, id string }

func (e treeEntry) file() bool { return strings.HasPrefix(e.mode, "100") }

// fileChange is what one commit, or a range of them taken as one, did to a
// file. commit is the range's last, and trees the ones before and after it.
type fileChange struct {
	commit, path string
	from, to     treeEntry
	trees        [2]string
}

// Undone lists the changes of commits that were in place in start and are
// undone in head: each commit's, and each range's in which every commit is the
// next one's first parent, since stacked commits hide one another. commits are
// full names, oldest first; start and head are commits or trees.
func (r *Repo) Undone(ctx context.Context, commits []string, start, head string) ([]UndoneChange, error) {
	return r.UndoneSince(ctx, commits, start, start, head)
}

// UndoneSince is Undone less what was already undone in asked, a commit or tree
// between start and head; what was in place in asked counts too. It goes by the
// hunk: one that asked only edited is not undone there.
func (r *Repo) UndoneSince(ctx context.Context, commits []string, start, asked, head string) ([]UndoneChange, error) {
	if len(commits) == 0 {
		return nil, nil
	}
	trees, parents, err := r.commitTrees(ctx, commits, start, asked, head)
	if err != nil {
		return nil, err
	}
	startTree, askedTree, headTree := trees[len(commits)][0], trees[len(commits)+1][0], trees[len(commits)+2][0]
	if startTree == headTree && askedTree == headTree {
		return nil, nil
	}
	diffs, err := r.treeDiffs(ctx, append([][2]string{{startTree, headTree}, {askedTree, headTree}}, trees[:len(commits)]...))
	if err != nil {
		return nil, err
	}
	// differs are the files that changed since either, in start, asked and head.
	differs := map[string][3]treeEntry{}
	for path, d := range diffs[0] {
		differs[path] = [3]treeEntry{d.from, d.to, d.to}
	}
	for path, d := range diffs[1] {
		f, ok := differs[path]
		if !ok {
			f[0], f[2] = d.to, d.to
		}
		f[1] = d.from
		differs[path] = f
	}
	var changes []fileChange
	// open are each path's changes so far in the current range of commits.
	open := map[string][]fileChange{}
	for i, diff := range diffs[2:] {
		if i > 0 && parents[i] != commits[i-1] {
			clear(open)
		}
		for path, d := range diff {
			if _, ok := differs[path]; !ok {
				continue
			}
			open[path] = append(open[path], fileChange{path: path, from: d.from, trees: trees[i]})
			for _, c := range open[path] {
				c.commit, c.to, c.trees[1] = commits[i], d.to, trees[i][1]
				if c.from != c.to {
					changes = append(changes, c)
				}
			}
		}
	}
	var at []treeEntry
	for _, d := range differs {
		at = append(at, d[:]...)
	}
	hunks, texts, err := r.contents(ctx, changes, at)
	if err != nil {
		return nil, err
	}
	var undone []UndoneChange
	for _, c := range changes {
		d := differs[c.path]
		gone := c.undone(d[0], d[1], d[2], hunks, texts) || d[0] != d[1] && c.undone(d[1], d[1], d[2], hunks, texts)
		if u := (UndoneChange{c.commit, c.path}); gone && !slices.Contains(undone, u) {
			undone = append(undone, u)
		}
	}
	slices.SortStableFunc(undone, func(a, b UndoneChange) int {
		if d := slices.Index(commits, a.Commit) - slices.Index(commits, b.Commit); d != 0 {
			return d
		}
		return strings.Compare(a.Path, b.Path)
	})
	return undone, nil
}

// NotOn lists the commits, all of them head's, whose change base does not hold:
// not the commit, none like it, and not every hunk in place there.
func (r *Repo) NotOn(ctx context.Context, commits []string, base, head string) ([]string, error) {
	if len(commits) == 0 {
		return nil, nil
	}
	for _, rev := range []string{base, head} {
		if !IsFullSHA(rev) {
			return nil, fmt.Errorf("refusing to read %q: not a full commit SHA", rev)
		}
	}
	marked, err := r.plainGit(ctx, "", "rev-list", "--cherry-mark", "--right-only", "--no-merges", "--end-of-options", base+"..."+head)
	if err != nil {
		return nil, err
	}
	var left []string
	for _, c := range commits {
		if strings.Contains(marked, "+"+c) { // "=" has its like on base, and one not listed is there itself
			left = append(left, c)
		}
	}
	trees, _, err := r.commitTrees(ctx, left, base)
	if err != nil || len(left) == 0 {
		return nil, err
	}
	// Each commit's change, then what its tree and the base's differ in.
	pairs := slices.Clone(trees[:len(left)])
	for _, t := range trees[:len(left)] {
		pairs = append(pairs, [2]string{t[1], trees[len(left)][1]})
	}
	diffs, err := r.treeDiffs(ctx, pairs)
	if err != nil {
		return nil, err
	}
	var changes []fileChange
	var at []treeEntry
	for i, c := range left {
		for path, d := range diffs[i] {
			onBase := d.to
			if b, ok := diffs[len(left)+i][path]; ok {
				onBase = b.to
			}
			changes = append(changes, fileChange{commit: c, path: path, from: d.from, to: d.to, trees: trees[i]})
			at = append(at, onBase)
		}
	}
	hunks, texts, err := r.contents(ctx, changes, at)
	if err != nil {
		return nil, err
	}
	missing := map[string]bool{}
	for i, c := range changes {
		missing[c.commit] = missing[c.commit] || !c.holds(at[i], hunks, texts)
	}
	return slices.DeleteFunc(left, func(c string) bool { return !missing[c] }), nil
}

// undone reports whether the change was in place in was, the file before the
// run, and is undone in is, the file after it, but was not yet in asked.
func (c fileChange) undone(was, asked, is treeEntry, hunks map[[2]string][]hunk, texts map[string]*text) bool {
	none := treeEntry{}
	switch {
	case c.to == none: // deleted: a file at that path again undoes it
		return was == none && asked == none && is != none
	case c.from == none && is == none: // added
		return was != none && asked != none
	case was == none || is == none:
		return false
	case c.from != none && c.from.mode != c.to.mode && was.mode == c.to.mode && asked.mode != c.from.mode && is.mode == c.from.mode:
		return true
	}
	from, to, before, after := texts[c.from.id], texts[c.to.id], texts[was.id], texts[is.id]
	if !c.lines(from, to) || !was.file() || !is.file() || before.binary || after.binary {
		return was.id == c.to.id && asked.id != c.from.id && is.id == c.from.id && c.from.id != c.to.id
	}
	for _, h := range hunks[[2]string{c.from.id, c.to.id}] {
		if p, ok := h.place(from, to, before); ok && p.undone(after) && !p.undone(texts[asked.id]) {
			return true
		}
	}
	return false
}

// holds reports whether at holds the whole change.
func (c fileChange) holds(at treeEntry, hunks map[[2]string][]hunk, texts map[string]*text) bool {
	if at == c.to {
		return true
	}
	if at == (treeEntry{}) || c.to == (treeEntry{}) || at.mode != c.to.mode {
		return false
	}
	from, to, base := texts[c.from.id], texts[c.to.id], texts[at.id]
	if !c.lines(from, to) || base.binary {
		return at.id == c.to.id
	}
	for _, h := range hunks[[2]string{c.from.id, c.to.id}] {
		if _, ok := h.place(from, to, base); !ok && !h.layoutOnly(from, to) {
			return false
		}
	}
	return true
}

// lines reports whether the change is one of lines, and not of a binary file,
// a link or a submodule, which are judged whole.
func (c fileChange) lines(from, to *text) bool {
	return (c.from.file() || c.from == treeEntry{}) && c.to.file() && !from.binary && !to.binary
}

// text is a file's lines and where each one is.
type text struct {
	binary bool
	lines  []string
	at     map[string][]int
}

func newText(data []byte) *text {
	t := &text{binary: bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0, at: map[string][]int{}}
	if t.binary || len(data) == 0 {
		return t
	}
	t.lines = strings.SplitAfter(string(data), "\n")
	if n := len(t.lines) - 1; t.lines[n] == "" {
		t.lines = t.lines[:n]
	}
	for i, l := range t.lines {
		t.at[l] = append(t.at[l], i)
	}
	return t
}

// block is lines to find in a file, held to its top or its end or both where
// no context tells the place.
type block struct {
	lines    []string
	top, end bool
}

// in reports whether t has the block.
func (b block) in(t *text) bool {
	if len(b.lines) == 0 {
		return !b.top || !b.end || len(t.lines) == 0
	}
	// Tried where its rarest line is.
	rare := 0
	for i, l := range b.lines {
		if len(t.at[l]) < len(t.at[b.lines[rare]]) {
			rare = i
		}
	}
	return slices.ContainsFunc(t.at[b.lines[rare]], func(p int) bool { return b.fits(t.lines, p-rare) })
}

func (b block) fits(lines []string, at int) bool {
	n := len(b.lines)
	return at >= 0 && at+n <= len(lines) && (!b.top || at == 0) && (!b.end || at+n == len(lines)) && slices.Equal(lines[at:at+n], b.lines)
}

// within reports whether o holds the block.
func (b block) within(o block) bool {
	for at := range len(o.lines) - len(b.lines) + 1 {
		if b.fits(o.lines, at) {
			return true
		}
	}
	return false
}

// hunk is one changed block: oldN lines at oldAt became newN lines at newAt,
// counted from 0.
type hunk struct{ oldAt, oldN, newAt, newN int }

// placed is a hunk with the least context that tells it apart: the file with it
// (new), without it alone (alone), and without what is around it too (all).
type placed struct{ new, alone, all block }

func (p placed) undone(t *text) bool { return !p.new.in(t) && (p.alone.in(t) || p.all.in(t)) }

// place finds the context in which the hunk is in place in at, or none. It
// widens until the new lines are there and the old ones are not, and neither
// side holds the other: a function added between two others, or taken out,
// has neighbours that also meet without it.
func (h hunk) place(from, to, at *text) (placed, bool) {
	if h.layoutOnly(from, to) {
		return placed{}, false
	}
	oldEnd, newEnd := h.oldAt+h.oldN, h.newAt+h.newN
	for k, next := 1, 2; ; k, next = next, k+next {
		pre, post := to.lines[max(0, h.newAt-k):h.newAt], to.lines[newEnd:min(len(to.lines), newEnd+k)]
		p := placed{
			new:   block{lines: slices.Concat(pre, to.lines[h.newAt:newEnd], post)},
			alone: block{lines: slices.Concat(pre, from.lines[h.oldAt:oldEnd], post)},
			all:   block{lines: from.lines[max(0, h.oldAt-k):min(len(from.lines), oldEnd+k)]},
		}
		// Lines that are gone are gone in every wider context.
		if !p.new.in(at) {
			return placed{}, false
		}
		for _, held := range []bool{false, true} {
			if held && len(pre) > 0 && len(post) > 0 {
				break
			}
			for _, b := range []*block{&p.new, &p.alone, &p.all} {
				b.top, b.end = held && len(pre) == 0, held && len(post) == 0
			}
			if !p.new.within(p.alone) && !p.new.within(p.all) && !p.alone.within(p.new) && !p.all.within(p.new) &&
				p.new.in(at) && !p.alone.in(at) && !p.all.in(at) {
				return p, true
			}
		}
		if k >= max(len(from.lines), len(to.lines)) {
			return placed{}, false
		}
	}
}

// layoutOnly reports a hunk that changes blank lines and trailing spaces alone:
// a formatter takes those back, and no work goes with them.
func (h hunk) layoutOnly(from, to *text) bool {
	kept := func(lines []string) (out []string) {
		for _, l := range lines {
			if l = strings.TrimRight(l, " \t\r\n"); l != "" {
				out = append(out, l)
			}
		}
		return out
	}
	return slices.Equal(kept(from.lines[h.oldAt:h.oldAt+h.oldN]), kept(to.lines[h.newAt:h.newAt+h.newN]))
}

// plainGit runs git on what the commits hold, whatever the checkout's settings,
// replacement refs and grafts say.
func (r *Repo) plainGit(ctx context.Context, in string, args ...string) (string, error) {
	var out bytes.Buffer
	err := r.plainGitTo(ctx, in, &out, args...)
	return out.String(), err
}

func (r *Repo) plainGitTo(ctx context.Context, in string, out io.Writer, args ...string) error {
	return r.gitRun(ctx, append(r.processEnv(), "GIT_GRAFT_FILE="+os.DevNull),
		append(slices.Clone(noHooks), "-c", "core.commitGraph=false", "--no-replace-objects"), strings.NewReader(in), out, args...)
}

// commitTrees reads the tree each commit's first parent has and its own, and
// that parent; then each rev's own tree, twice.
func (r *Repo) commitTrees(ctx context.Context, commits []string, revs ...string) (trees [][2]string, parents []string, err error) {
	var in strings.Builder
	for _, c := range slices.Concat(commits, revs) {
		if !IsFullSHA(c) {
			return nil, nil, fmt.Errorf("refusing to read %q: not a full SHA", c)
		}
	}
	for _, c := range commits {
		fmt.Fprintf(&in, "%s^\n%s^^{tree}\n%s^{tree}\n", c, c, c)
	}
	for _, c := range revs {
		fmt.Fprintf(&in, "%s^{tree}\n", c)
	}
	out, err := r.plainGit(ctx, in.String(), "cat-file", "--batch-check=%(objectname)")
	if err != nil {
		return nil, nil, err
	}
	ids := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(ids) != 3*len(commits)+len(revs) {
		return nil, nil, fmt.Errorf("git cat-file answered %d lines for %d commits", len(ids), len(commits))
	}
	for _, id := range ids {
		if !IsFullSHA(id) {
			return nil, nil, fmt.Errorf("reading a commit: git answered %q", id)
		}
	}
	for i := range commits {
		parents, trees = append(parents, ids[3*i]), append(trees, [2]string{ids[3*i+1], ids[3*i+2]})
	}
	for _, id := range ids[3*len(commits):] {
		trees = append(trees, [2]string{id, id})
	}
	return trees, parents, nil
}

type entryDiff struct{ from, to treeEntry }

// treeDiffs reads the files each pair of trees differs in.
func (r *Repo) treeDiffs(ctx context.Context, pairs [][2]string) ([]map[string]entryDiff, error) {
	out, err := r.plainGit(ctx, pairLines(pairs), "diff-tree", "--stdin", "-r", "-z", "--raw", "--no-abbrev", "--no-renames", "--ignore-submodules=none")
	if err != nil {
		return nil, err
	}
	var diffs []map[string]entryDiff
	for out != "" {
		if out[0] != ':' {
			_, out, _ = strings.Cut(out, "\n") // the pair's own line
			diffs = append(diffs, map[string]entryDiff{})
			continue
		}
		var meta, path string
		meta, out, _ = strings.Cut(out[1:], "\x00")
		path, out, _ = strings.Cut(out, "\x00")
		f := strings.Fields(meta)
		if len(f) != 5 || len(diffs) == 0 || path == "" {
			return nil, fmt.Errorf("git diff-tree answered %q", meta)
		}
		var d entryDiff
		if f[0] != "000000" {
			d.from = treeEntry{f[0], f[2]}
		}
		if f[1] != "000000" {
			d.to = treeEntry{f[1], f[3]}
		}
		diffs[len(diffs)-1][path] = d
	}
	if len(diffs) != len(pairs) {
		return nil, fmt.Errorf("git diff-tree answered %d of %d diffs", len(diffs), len(pairs))
	}
	return diffs, nil
}

func pairLines(pairs [][2]string) string {
	var in strings.Builder
	for _, p := range pairs {
		in.WriteString(p[0] + " " + p[1] + "\n")
	}
	return in.String()
}

// contents reads the hunks of the changes, by the two files' ids, and the text
// of every file they and at name.
func (r *Repo) contents(ctx context.Context, changes []fileChange, at []treeEntry) (map[[2]string][]hunk, map[string]*text, error) {
	hunks, texts := map[[2]string][]hunk{}, map[string]*text{"": newText(nil)}
	if len(changes) == 0 {
		return hunks, texts, nil
	}
	var pairs [][2]string
	seen := map[[2]string]bool{}
	var ids []string
	want := func(e treeEntry) {
		if _, ok := texts[e.id]; ok {
			return
		}
		texts[e.id] = newText(nil)
		if e.mode != "160000" { // a submodule's commit is not here
			ids = append(ids, e.id)
		}
	}
	for _, c := range changes {
		want(c.from)
		want(c.to)
		if !seen[c.trees] {
			seen[c.trees] = true
			pairs = append(pairs, c.trees)
		}
	}
	for _, e := range at {
		want(e)
	}
	// --text: a file marked -diff or binary in .gitattributes has lines too.
	if err := r.plainGitTo(ctx, pairLines(pairs), &hunkReader{hunks: hunks}, "diff-tree", "--stdin", "-r", "-p", "-U0", "--inter-hunk-context=0",
		"--text", "--full-index", "--no-color", "--no-renames", "--no-ext-diff", "--no-textconv", "--diff-algorithm=myers", "--indent-heuristic",
		"--submodule=short", "--ignore-submodules=none"); err != nil {
		return nil, nil, err
	}
	var blobs bytes.Buffer
	if err := r.plainGitTo(ctx, strings.Join(ids, "\n")+"\n", &blobs, "cat-file", "--batch", "--buffer"); err != nil {
		return nil, nil, err
	}
	for _, id := range ids {
		head, err := blobs.ReadString('\n')
		f := strings.Fields(head)
		if err != nil || len(f) != 3 || f[0] != id {
			return nil, nil, fmt.Errorf("reading object %s: git answered %q", id, strings.TrimSpace(head))
		}
		size, err := strconv.Atoi(f[2])
		if err != nil || blobs.Len() <= size {
			return nil, nil, fmt.Errorf("reading object %s: git answered %q", id, strings.TrimSpace(head))
		}
		texts[id] = newText(blobs.Next(size))
		blobs.Next(1)
	}
	return hunks, texts, nil
}

// hunkReader reads the places of the hunks out of a diff written to it.
type hunkReader struct {
	hunks map[[2]string][]hunk
	line  []byte // the line so far, as much of it as a header has
	into  [2]string
	skip  bool // these two files' hunks were read already
}

func (h *hunkReader) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		part, rest, ended := bytes.Cut(p, []byte("\n"))
		h.line = append(h.line, part[:min(len(part), max(0, 512-len(h.line)))]...)
		if p = rest; !ended {
			break
		}
		if err := h.read(string(h.line)); err != nil {
			return 0, err
		}
		h.line = h.line[:0]
	}
	return n, nil
}

func (h *hunkReader) read(line string) error {
	if ids, ok := strings.CutPrefix(line, "index "); ok {
		ids, _, _ = strings.Cut(ids, " ")
		from, to, _ := strings.Cut(ids, "..")
		h.into = [2]string{objectID(from), objectID(to)}
		_, h.skip = h.hunks[h.into]
		return nil
	}
	places, ok := strings.CutPrefix(line, "@@ -")
	if !ok || h.skip {
		return nil
	}
	old, new, _ := strings.Cut(places, " +")
	new, _, _ = strings.Cut(new, " @@")
	var u hunk
	var err1, err2 error
	u.oldAt, u.oldN, err1 = hunkRange(old)
	u.newAt, u.newN, err2 = hunkRange(new)
	if err1 != nil || err2 != nil {
		return fmt.Errorf("git diff-tree answered %q", line)
	}
	h.hunks[h.into] = append(h.hunks[h.into], u)
	return nil
}

// objectID is id, "" for the zeros git writes where there is no file.
func objectID(id string) string {
	if strings.Trim(id, "0") == "" {
		return ""
	}
	return id
}

// hunkRange reads one side of a hunk's header, whose empty range names the line
// before it.
func hunkRange(s string) (at, n int, err error) {
	first, count, ok := strings.Cut(s, ",")
	if n = 1; ok {
		if n, err = strconv.Atoi(count); err != nil {
			return 0, 0, err
		}
	}
	if at, err = strconv.Atoi(first); err == nil && n > 0 {
		at--
	}
	return at, n, err
}

// WorktreeTree writes the working tree as a tree, untracked files included, as
// a commit of everything would, and leaves the checkout's index alone.
func (r *Repo) WorktreeTree(ctx context.Context) (string, error) {
	dir, err := os.MkdirTemp("", "fugaro-index-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	index, err := r.git(ctx, "rev-parse", "--git-path", "index")
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(index) {
		index = filepath.Join(r.Dir, index)
	}
	// A copy, with its time, spares git from reading every unchanged file.
	own := filepath.Join(dir, "index")
	if data, err := os.ReadFile(index); err == nil {
		st, err := os.Stat(index)
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(own, data, 0o600); err != nil {
			return "", err
		}
		if err := os.Chtimes(own, st.ModTime(), st.ModTime()); err != nil {
			return "", err
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	env := append(r.processEnv(), "GIT_INDEX_FILE="+own)
	if err := r.gitRun(ctx, env, noHooks, nil, io.Discard, "add", "-A"); err != nil {
		return "", err
	}
	var out bytes.Buffer
	if err := r.gitRun(ctx, env, noHooks, nil, &out, "write-tree"); err != nil {
		return "", err
	}
	tree := strings.TrimSpace(out.String())
	if !IsFullSHA(tree) {
		return "", fmt.Errorf("git write-tree answered %q", tree)
	}
	return tree, nil
}
