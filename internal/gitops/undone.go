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
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// UndoneChange is a file in which a commit's change is undone. Gone is a file
// that is not in the result at all, which RemovedOn may account for.
type UndoneChange struct {
	Commit, Path string
	Gone         bool
}

// treeEntry is a path in a tree; its zero value is no file.
type treeEntry struct{ mode, id string }

func (e treeEntry) file() bool { return strings.HasPrefix(e.mode, "100") }

// fileChange is what one commit, or a range of them taken as one, did to a
// file. commit is the range's last, and trees the ones before and after it.
type fileChange struct {
	commit, path string
	from, to     treeEntry
	trees        [2]string
	single       bool // one commit's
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
	open, touched := map[string][]fileChange{}, map[string]bool{}
	for i, diff := range diffs[2:] {
		if i > 0 && parents[i] != commits[i-1] {
			clear(open)
		}
		for path, d := range diff {
			if _, ok := differs[path]; !ok {
				continue
			}
			touched[path] = true
			open[path] = append(open[path], fileChange{path: path, from: d.from, trees: trees[i]})
			for j, c := range open[path] {
				c.single = j == len(open[path])-1
				c.commit, c.to, c.trees[1] = commits[i], d.to, trees[i][1]
				if c.from != c.to {
					changes = append(changes, c)
				}
			}
		}
	}
	var at []treeEntry
	for path := range touched {
		d := differs[path]
		at = append(at, d[:]...)
	}
	all, err := r.contents(ctx, changes, at)
	if err != nil {
		return nil, err
	}
	var undone []UndoneChange
	add := func(u UndoneChange) {
		if !slices.Contains(undone, u) {
			undone = append(undone, u)
		}
	}
	var lost []lostPart
	for _, c := range changes {
		d := differs[c.path]
		for i, was := range d[:2] {
			switch {
			case i == 1 && was == d[0]:
			case d[2] == treeEntry{}:
				lost = append(lost, c.lost(was, d[1], all)...)
			case c.undone(was, d[1], d[2], all):
				add(UndoneChange{Commit: c.commit, Path: c.path})
			}
		}
	}
	if lost, err = r.homeless(ctx, lost, differs, headTree); err != nil {
		return nil, err
	}
	for _, l := range lost {
		add(UndoneChange{l.change.commit, l.change.path, true})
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
	all, err := r.contents(ctx, changes, at)
	if err != nil {
		return nil, err
	}
	missing := map[string]bool{}
	for i, c := range changes {
		missing[c.commit] = missing[c.commit] || !c.holds(at[i], all)
	}
	return slices.DeleteFunc(left, func(c string) bool { return !missing[c] }), nil
}

// undone reports whether the change was in place in was, the file before the
// run, and is undone in is, the file after it, but was not yet in asked.
func (c fileChange) undone(was, asked, is treeEntry, all *contents) bool {
	none := treeEntry{}
	switch {
	case c.to == none: // deleted: what was there, back again, undoes it
		return was == none && c.back(is, all) && !c.back(asked, all)
	case was == none || is == none:
		return false
	case c.from != none && c.from.mode != c.to.mode && was.mode == c.to.mode && asked.mode != c.from.mode && is.mode == c.from.mode:
		return true
	}
	before, after := all.texts[was.id], all.texts[is.id]
	if !c.lines(all) || !was.file() || !is.file() || before.binary || after.binary {
		return was.id == c.to.id && asked.id != c.from.id && is.id == c.from.id && c.from.id != c.to.id
	}
	for _, h := range all.hunks[[2]string{c.from.id, c.to.id}] {
		// Judged by every rule of movedIn. One that asked is undone by only excuses
		// what is undone by that one: a stricter rule finds more undone in asked too.
		if s, ok := all.spot(c, h, before); ok && slices.ContainsFunc([]int{0, 1, 2}, func(rule int) bool {
			return s.undone(after, rule) && !s.undone(all.texts[asked.id], rule)
		}) {
			return true
		}
	}
	return false
}

// back reports whether e is the file the change took away, for the most part:
// a shim at its path is not.
func (c fileChange) back(e treeEntry, all *contents) bool {
	return e.id == c.from.id || c.from.file() && e.file() && all.texts[c.from.id].mostlyIn(all.texts[e.id])
}

// lostPart is a part of a change that was in place in a file, id, that is gone.
type lostPart struct {
	change fileChange
	id     string
	file   *text
	lines  []string // what another file of the result has where the part lives on in it
	key    string   // a line without which no file but a renamed one has it
	// kept reports whether the file this one was renamed to has it.
	kept func(t *text) bool
}

// lost lists the parts of the change that were in place in was, a file that is
// gone, and not yet undone in asked.
func (c fileChange) lost(was, asked treeEntry, all *contents) (parts []lostPart) {
	none := treeEntry{}
	if c.to == none || was == none || asked == none {
		return nil
	}
	before := all.texts[was.id]
	part := func(lines []string, kept func(*text) bool) {
		key := ""
		for _, l := range lines {
			if !blank(l) && (key == "" || len(before.at[l]) < len(before.at[key])) {
				key = l
			}
		}
		parts = append(parts, lostPart{c, was.id, before, lines, key, kept})
	}
	lines := c.lines(all) && was.file() && !before.binary
	if c.from == none || c.from.mode != c.to.mode && was.mode == c.to.mode || !lines && was.id == c.to.id {
		part(before.lines, func(*text) bool { return true })
		return parts
	}
	if !lines {
		return nil
	}
	for _, h := range all.hunks[[2]string{c.from.id, c.to.id}] {
		if s, ok := all.spot(c, h, before); ok && !s.undone(all.texts[asked.id], 0) {
			known := s.lines
			if len(trimmed(known)) < 2 { // too few to know them by
				known = s.placed[0].new.lines
			}
			part(known, func(t *text) bool { return !s.undone(t, 0) && !s.undone(t, 2) || t.tells(known) })
		}
	}
	return parts
}

// homeless are the parts that live on in no file the run added or changed: a
// file renamed, split or joined to another keeps them. A changed file keeps them
// only where it gained a part of theirs since the start. head is the result's
// tree. The files are read one at a time, since a merge of the base can bring
// thousands.
func (r *Repo) homeless(ctx context.Context, parts []lostPart, differs map[string][3]treeEntry, head string) ([]lostPart, error) {
	if len(parts) == 0 {
		return nil, nil
	}
	isNew := map[string]bool{}
	var ids, added []string
	was := map[string][]string{} // what the changed files that are now a blob were
	for _, d := range differs {
		if d[2] == (treeEntry{}) || d[2].id == d[0].id {
			continue
		}
		if d[0].file() {
			was[d[2].id] = append(was[d[2].id], d[0].id)
		}
		new, seen := isNew[d[2].id]
		isNew[d[2].id] = new || d[0] == treeEntry{}
		if !seen && d[2].file() {
			ids = append(ids, d[2].id)
		}
	}
	for _, id := range ids {
		if isNew[id] {
			added = append(added, id)
		}
	}
	parts = slices.DeleteFunc(parts, func(p lostPart) bool { _, same := isNew[p.id]; return same })
	if len(parts) == 0 {
		return nil, nil
	}
	// A long list has thousands of parts, and a merge thousands of files: each
	// file is asked only about the parts whose line it has.
	byKey, found := map[string][]int{}, make([]bool, len(parts))
	for i, p := range parts {
		if p.key != "" {
			byKey[p.key] = append(byKey[p.key], i)
		}
	}
	type joined struct { // a gone file, and the changed one that has a part of it
		file *text
		into string
	}
	has := map[joined]map[int]int{} // how often it has each of the parts
	before := map[string][]joined{} // by what the changed one was
	if err := r.blobs(ctx, ids, func(id string, data []byte) {
		t := newText(data)
		for l := range t.at {
			for _, i := range byKey[l] {
				switch j := (joined{parts[i].file, id}); {
				case !t.tells(parts[i].lines):
				case isNew[id] || len(was[id]) == 0:
					found[i] = true
				default:
					if has[j] == nil {
						has[j] = map[int]int{}
						for _, old := range was[id] {
							before[old] = append(before[old], j)
						}
					}
					has[j][i] = t.times(parts[i].lines)
				}
			}
		}
	}); err != nil {
		return nil, err
	}
	if err := r.blobs(ctx, slices.Collect(maps.Keys(before)), func(id string, data []byte) {
		old := newText(data)
		for _, j := range before[id] {
			for i, n := range has[j] {
				if n > old.times(parts[i].lines) {
					for i := range has[j] {
						found[i] = true
					}
					break
				}
			}
		}
	}); err != nil {
		return nil, err
	}
	var left []lostPart
	byFile := map[*text][]int{}
	for i, p := range parts {
		if !found[i] {
			byFile[p.file] = append(byFile[p.file], len(left))
			left = append(left, p)
		}
	}
	renamed := make([]bool, len(left))
	err := r.renames(ctx, slices.Collect(maps.Keys(byFile)), added, head, func(file, to *text) {
		for _, i := range byFile[file] {
			renamed[i] = renamed[i] || left[i].kept(to)
		}
	})
	var none []lostPart
	for i, p := range left {
		if !renamed[i] {
			none = append(none, p)
		}
	}
	return none, err
}

// maxCommon is the largest unchanged file read to learn which lines are common.
const maxCommon = 1 << 20

// renames gives to found each gone file with each one of added, blobs of the
// tree head, that it was renamed to: each has half of the other, and the added
// one half of the lines only the gone one had. The rest are in other files of
// head too, and two files that share those alone are not one. Only files that
// share a line of its own are compared: a moved directory has thousands.
func (r *Repo) renames(ctx context.Context, gone []*text, added []string, head string, found func(file, to *text)) error {
	if len(gone) == 0 || len(added) == 0 {
		return nil
	}
	type lineIn struct {
		gone []*text
		n    int    // how many files of head have it
		last string // the last of them
	}
	lines := map[string]*lineIn{}
	for _, file := range gone {
		for l := range file.at {
			if !strings.ContainsFunc(l, func(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) }) {
				continue
			}
			if lines[l] == nil {
				lines[l] = &lineIn{}
			}
			lines[l].gone = append(lines[l].gone, file)
		}
	}
	out, err := r.plainGit(ctx, "", "ls-tree", "-r", "-z", "-l", "--full-tree", head)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, id := range added {
		seen[id] = true
	}
	ids := slices.Clone(added)
	for entry := range strings.SplitSeq(strings.TrimSuffix(out, "\x00"), "\x00") {
		meta, _, _ := strings.Cut(entry, "\t")
		f := strings.Fields(meta)
		if len(f) != 4 {
			return fmt.Errorf("git ls-tree answered %q", meta)
		}
		if f[3] == "-" { // a submodule
			continue
		}
		size, err := strconv.Atoi(f[3])
		if err != nil {
			return fmt.Errorf("git ls-tree answered %q", meta)
		}
		if e := (treeEntry{f[0], f[2]}); size <= maxCommon && e.file() && !seen[e.id] {
			seen[e.id] = true
			ids = append(ids, e.id)
		}
	}
	if err := r.blobs(ctx, ids, func(id string, data []byte) {
		for l := range bytes.Lines(data) {
			if in := lines[string(l)]; in != nil && in.last != id {
				in.n, in.last = in.n+1, id
			}
		}
	}); err != nil {
		return err
	}
	own := func(file *text) []string {
		return slices.DeleteFunc(slices.Clone(file.lines), func(l string) bool { return lines[l] == nil || lines[l].n > 1 })
	}
	return r.blobs(ctx, added, func(_ string, data []byte) {
		to := newText(data)
		near := map[*text]bool{}
		for l := range to.at {
			if in := lines[l]; in != nil && in.n == 1 {
				for _, file := range in.gone {
					near[file] = true
				}
			}
		}
		for file := range near {
			if file.mostlyIn(to) && to.mostlyIn(file) && mostly(own(file), to) {
				found(file, to)
			}
		}
	})
}

// RemovedOn lists the paths a base took away, by deleting or renaming them,
// between what start has of it and what head has. tip is the base's.
func (r *Repo) RemovedOn(ctx context.Context, tip, start, head string) (map[string]bool, error) {
	had, err := r.MergeBase(ctx, tip, start)
	if err != nil {
		return nil, err
	}
	has, err := r.MergeBase(ctx, tip, head)
	if err != nil {
		return nil, err
	}
	trees, _, err := r.commitTrees(ctx, nil, had, has)
	if err != nil {
		return nil, err
	}
	diffs, err := r.treeDiffs(ctx, [][2]string{{trees[0][0], trees[1][0]}})
	if err != nil {
		return nil, err
	}
	removed := map[string]bool{}
	for path, d := range diffs[0] {
		if d.to == (treeEntry{}) {
			removed[path] = true
		}
	}
	return removed, nil
}

// PartlyLost lists the changes of which a rewrite of the branch lost a part and
// kept the commit's name, as taking the base's side of one conflict does.
// carried has each commit's names in head. A part is lost where it was in place
// in start, the file still has its place, and none of the carried commits
// changed anything there. The base is not read: its side taken is a loss.
func (r *Repo) PartlyLost(ctx context.Context, carried map[string][]string, start, head string) ([]UndoneChange, error) {
	var commits, names []string
	for _, c := range slices.Sorted(maps.Keys(carried)) {
		if len(carried[c]) > 0 && !slices.Contains(carried[c], c) {
			commits, names = append(commits, c), append(names, carried[c]...)
		}
	}
	if len(commits) == 0 {
		return nil, nil
	}
	trees, _, err := r.commitTrees(ctx, slices.Concat(commits, names), start, head)
	if err != nil {
		return nil, err
	}
	n := len(commits) + len(names)
	startTree, headTree := trees[n][0], trees[n+1][0]
	// What each commit changed, then what its tree and each other one differ
	// in: that says what those have at its paths.
	pairs := slices.Clone(trees[:n])
	for i, next := 0, len(commits); i < len(commits); i++ {
		own := trees[i][1]
		pairs = append(pairs, [2]string{own, startTree}, [2]string{own, headTree})
		for range carried[commits[i]] {
			pairs = append(pairs, [2]string{own, trees[next][1]})
			next++
		}
	}
	diffs, err := r.treeDiffs(ctx, pairs)
	if err != nil {
		return nil, err
	}
	type judged struct {
		change      fileChange
		start, head treeEntry
		carried     []fileChange
	}
	var all []judged
	var changes []fileChange
	var at []treeEntry
	next, others := len(commits), diffs[n:]
	for i, c := range commits {
		k := len(carried[c])
		own, theirs, held := diffs[i], diffs[next:next+k], others[:2+k]
		for path, d := range own {
			has := func(in map[string]entryDiff) treeEntry {
				if o, ok := in[path]; ok {
					return o.to
				}
				return d.to
			}
			j := judged{change: fileChange{commit: c, path: path, from: d.from, to: d.to, trees: trees[i]}, start: has(held[0]), head: has(held[1])}
			// A file that is gone, or back, is for UndoneSince.
			if d.to == (treeEntry{}) || !j.start.file() || !j.head.file() || j.head == j.start {
				continue
			}
			for l := range k {
				e := fileChange{path: path, to: has(held[2+l]), trees: trees[next+l]}
				if e.from = e.to; theirs[l][path] != (entryDiff{}) {
					e.from = theirs[l][path].from
				}
				j.carried = append(j.carried, e)
				changes = append(changes, e)
			}
			changes, at, all = append(changes, j.change), append(at, j.start, j.head), append(all, j)
		}
		next, others = next+k, others[2+k:]
	}
	files, err := r.contents(ctx, changes, at)
	if err != nil {
		return nil, err
	}
	var lost []UndoneChange
	for _, j := range all {
		c := j.change
		before, after := files.texts[j.start.id], files.texts[j.head.id]
		if !c.lines(files) || before.binary || after.binary {
			continue
		}
		for _, h := range files.hunks[[2]string{c.from.id, c.to.id}] {
			if _, ok := files.spot(c, h, before); ok && files.missing(c, h, fileChange{to: j.head}) &&
				!slices.ContainsFunc(j.carried, func(e fileChange) bool { return !files.missing(c, h, e) }) {
				lost = append(lost, UndoneChange{Commit: c.commit, Path: c.path})
				break
			}
		}
	}
	slices.SortFunc(lost, func(a, b UndoneChange) int { return strings.Compare(a.Commit+a.Path, b.Commit+b.Path) })
	return lost, nil
}

// missing reports whether the file by leaves has the place of the hunk of c,
// without the hunk, and by changed nothing there.
func (all *contents) missing(c fileChange, h hunk, by fileChange) bool {
	from, to, at := all.texts[c.from.id], all.texts[c.to.id], all.texts[by.to.id]
	if !by.to.file() || at.binary {
		return false
	}
	start, end, ok := all.region(h, to, at)
	added := to.lines[h.newAt : h.newAt+h.newN]
	if !ok || slices.Equal(trimmed(at.lines[start:end]), trimmed(added)) || at.tells(added) {
		return false
	}
	// The base took the lines the hunk changed away.
	if n, _ := heldLines(from.lines[h.oldAt:h.oldAt+h.oldN], func(string) int { return 0 }); n > 0 && len(trimmed(at.lines[start:end])) == 0 {
		return false
	}
	return !slices.ContainsFunc(all.hunks[[2]string{by.from.id, by.to.id}], func(o hunk) bool {
		return o.newAt <= end && o.newAt+o.newN >= start
	})
}

// holds reports whether at holds the whole change.
func (c fileChange) holds(at treeEntry, all *contents) bool {
	if at == c.to {
		return true
	}
	if at == (treeEntry{}) || c.to == (treeEntry{}) || at.mode != c.to.mode {
		return false
	}
	from, to, base := all.texts[c.from.id], all.texts[c.to.id], all.texts[at.id]
	if !c.lines(all) || base.binary {
		return at.id == c.to.id
	}
	for _, h := range all.hunks[[2]string{c.from.id, c.to.id}] {
		if _, ok := h.place(from, to, base, false, math.MaxInt); !ok && !h.layoutOnly(from, to) {
			return false
		}
	}
	return true
}

// lines reports whether the change is one of lines, and not of a binary file,
// a link or a submodule, which are judged whole.
func (c fileChange) lines(all *contents) bool {
	return (c.from.file() || c.from == treeEntry{}) && c.to.file() && !all.texts[c.from.id].binary && !all.texts[c.to.id].binary
}

// text is a file's lines and where each one is.
type text struct {
	binary bool
	lines  []string
	at     map[string][]int
	unders map[reading][]int // what under gave
}

func newText(data []byte) *text {
	t := &text{binary: bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0, at: map[string][]int{}, unders: map[reading][]int{}}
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

func blank(l string) bool { return strings.TrimSpace(l) == "" }

// mostlyIn reports whether o has half of t's lines or more, blank ones aside.
func (t *text) mostlyIn(o *text) bool {
	return mostly(t.lines, o)
}

func mostly(lines []string, o *text) bool {
	n, held := heldLines(lines, func(l string) int { return len(o.at[l]) })
	return n > 0 && 2*held >= n
}

// heldLines counts the lines that are not blank, and those of them there are:
// has says how many of a line.
func heldLines(lines []string, has func(string) int) (n, held int) {
	seen := map[string]int{}
	for _, l := range lines {
		if blank(l) {
			continue
		}
		n++
		if seen[l]++; seen[l] <= has(l) {
			held++
		}
	}
	return n, held
}

// trimmed is lines without the blank ones around them.
func trimmed(lines []string) []string {
	for len(lines) > 0 && blank(lines[0]) {
		lines = lines[1:]
	}
	for len(lines) > 0 && blank(lines[len(lines)-1]) {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// tells reports whether t has the lines, where they are enough to know them by:
// one line, a return or a brace, is in many files.
func (t *text) tells(lines []string) bool {
	lines = trimmed(lines)
	return len(lines) > 1 && block{lines: lines}.in(t)
}

// times is how often t has the lines, the blank ones around them aside.
func (t *text) times(lines []string) int {
	return block{lines: trimmed(lines)}.count(t, len(t.lines))
}

// movedIn reports whether these lines of t moved to another place in o, where
// they do the same: every one is as often in o, together or sorted apart. A line
// that is elsewhere in t too may be that one, so one of them must be nowhere
// else, and none such may be under a line of t it was not under: a guard moved
// to another function guards nothing. Of lines that are alike, rule 0 cannot tell
// which one it is under. Rule 1 lines the files up for that, and tells branches
// and sections, which sections says o has. Rule 2 lines them up from both sides,
// and reads a bare [section] inside an array as one too.
func (all *contents) movedIn(t, o *text, lines []string, rule int, sections bool) bool {
	exact := rule > 0
	b := block{lines: trimmed(lines)}
	if len(b.lines) == 0 || b.count(t, len(t.lines)) != b.count(o, len(o.lines)) &&
		slices.ContainsFunc(b.lines, func(l string) bool { return !blank(l) && len(t.at[l]) != len(o.at[l]) }) {
		return false
	}
	once := slices.DeleteFunc(slices.Clone(b.lines), func(l string) bool { return blank(l) || len(t.at[l]) != 1 })
	if len(once) == 0 {
		return false
	}
	var was [][2]int
	readings := []reading{{}}
	if exact {
		was, readings = all.origins(o, t), []reading{{sections: sections}, {sections: sections, branches: true}}
	}
	if rule > 1 && sections { // no one reading of where an array ends is right for every file
		readings = append(readings, reading{true, false, true}, reading{true, true, true})
	}
	for _, how := range readings {
		from, to := t.under(how), o.under(how)
		for _, l := range once {
			above, own := map[int]bool{}, map[string]bool{} // own moved along with it
			for i := from[t.at[l][0]]; i >= 0; i = from[i] {
				above[i], own[t.lines[i]] = true, slices.Contains(b.lines, t.lines[i])
			}
			if i := from[t.at[l][0]]; how.branches && i >= 0 && own[t.lines[i]] {
				continue // an item of a list, after its own "}, {"
			}
			if !slices.ContainsFunc(o.at[l], func(i int) bool {
				for i = to[i]; i >= 0; i = to[i] {
					like := t.at[o.lines[i]]
					if len(like) == 1 && !above[like[0]] {
						return false
					}
					if exact && !own[o.lines[i]] && slices.ContainsFunc(was[i][:rule], func(at int) bool { return at >= 0 && !above[at] }) {
						return false
					}
				}
				return true
			}) {
				return false
			}
		}
	}
	return true
}

// reading is how under reads a file.
type reading struct {
	sections bool // a line with nothing above it is under the [section] it is in
	branches bool // an else is a line that others are under
	bare     bool // a [name] with no quotes is a section inside an array too
}

// under gives each line the nearest one before it that is indented less, or -1.
// Where that one opens with a bracket, as a brace alone or an else does, it is
// the one before it at the same depth, or that else itself. The rows of an array
// that a line ending in "[" opens are no sections, up to a "]" no deeper than it.
func (t *text) under(how reading) []int {
	if u, ok := t.unders[how]; ok {
		return u
	}
	depth := func(i int) int { return len(t.lines[i]) - len(strings.TrimLeft(t.lines[i], " \t")) }
	under := make([]int, len(t.lines))
	section, array := -1, -1 // the array's depth
	var open []int
	for i, l := range t.lines {
		under[i] = -1
		if blank(l) {
			continue
		}
		d, end := depth(i), strings.TrimSpace(l)
		if array >= 0 && end[0] == ']' && d <= array {
			array = -1
		}
		if how.sections && (array < 0 && end[0] == '[' && strings.Contains(end, "]") && !strings.HasSuffix(end, ",") || how.bare && bareSection.MatchString(end)) {
			section, open, array = i, nil, -1
			continue
		}
		if how.sections && array < 0 && strings.HasSuffix(end, "[") {
			array = d
		}
		for len(open) > 0 && depth(open[len(open)-1]) > d {
			open = open[:len(open)-1]
		}
		level := len(open) > 0 && depth(open[len(open)-1]) == d
		if level && strings.ContainsRune("{}()[]", rune(l[d])) {
			under[i] = under[open[len(open)-1]]
			if how.branches && strings.ContainsRune("})]", rune(l[d])) && strings.ContainsRune("{([", rune(end[len(end)-1])) {
				open[len(open)-1] = i
			}
			continue
		}
		if level {
			open = open[:len(open)-1]
		}
		if under[i] = section; len(open) > 0 {
			under[i] = open[len(open)-1]
		}
		open = append(open, i)
	}
	t.unders[how] = under
	return under
}

// bareSection is a [section] that cannot be an array's row, as a quoted name, a
// number or a list can.
var bareSection = regexp.MustCompile(`^\[+[\pL_][^],]*\]([^,]|$)`)

// block is lines to find in a file, held to its top or its end or both where
// no context tells the place.
type block struct {
	lines    []string
	top, end bool
}

// in reports whether t has the block.
func (b block) in(t *text) bool { return b.count(t, 1) > 0 }

// count is how often t has the block, up to limit.
func (b block) count(t *text, limit int) (n int) {
	if len(b.lines) == 0 {
		if !b.top || !b.end || len(t.lines) == 0 {
			return 1
		}
		return 0
	}
	// Tried where its rarest line is.
	rare := 0
	for i, l := range b.lines {
		if len(t.at[l]) < len(t.at[b.lines[rare]]) {
			rare = i
		}
	}
	for _, p := range t.at[b.lines[rare]] {
		if b.fits(t.lines, p-rare) {
			if n++; n >= limit {
				break
			}
		}
	}
	return n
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

// shortcut: hunks alike with 200 lines around them are not told apart, nor is
// an edited one found there; raise it if a real file needs more. A lockfile
// that repeats itself has thousands of them, and took minutes with no limit.
const wide = 200

// spot is where a hunk is in place in a file.
type spot struct {
	all    *contents
	at     *text
	placed []placed
	lines  []string // what the file has of the hunk's new lines
	added  bool     // the hunk took nothing away
	// sections says the file's lines belong to the [section] before them.
	sections bool
}

// undone reports whether t has the hunk undone, and not moved, by a rule of
// movedIn.
func (s spot) undone(t *text, rule int) bool {
	return slices.ContainsFunc(s.placed, func(p placed) bool { return p.undone(t) }) && !(s.added && s.all.movedIn(s.at, t, s.lines, rule, s.sections))
}

// sectioned are the kinds of file whose keys mean what their [section] says.
var sectioned = []string{".toml", ".ini", ".cfg", ".conf", ".editorconfig"}

// spot finds the hunk of c in at, or what an edit since has left in its place.
// Of hunks that are alike each is told apart too, by a wider context: one can
// be undone and the other not.
func (all *contents) spot(c fileChange, h hunk, at *text) (spot, bool) {
	from, to := all.texts[c.from.id], all.texts[c.to.id]
	s := spot{all: all, at: at, sections: slices.Contains(sectioned, filepath.Ext(c.path)), added: !slices.ContainsFunc(from.lines[h.oldAt:h.oldAt+h.oldN], func(l string) bool { return !blank(l) })}
	p, ok := h.place(from, to, at, false, math.MaxInt)
	if !ok {
		if h, ok = all.edited(c, h, at, s.added); !ok {
			return spot{}, false
		}
		to = at
		if p, ok = h.place(from, to, at, false, wide); !ok {
			return spot{}, false
		}
	}
	s.placed, s.lines = []placed{p}, to.lines[h.newAt:h.newAt+h.newN]
	if p.new.count(at, 2) > 1 {
		if p, ok = h.place(from, to, at, true, wide); ok {
			s.placed = append(s.placed, p)
		}
	}
	return s, true
}

// edited is the hunk with what at has in place of its new lines, which another
// commit changed since. Where the hunk only added lines, half of them must be
// left: deleting another's work is not an undo.
func (all *contents) edited(c fileChange, h hunk, at *text, added bool) (hunk, bool) {
	from, to := all.texts[c.from.id], all.texts[c.to.id]
	start, end, ok := all.region(h, to, at)
	if !ok || h.newN > 0 && start == end || slices.Equal(from.lines[h.oldAt:h.oldAt+h.oldN], at.lines[start:end]) {
		return hunk{}, false
	}
	if added {
		n, _ := heldLines(to.lines[h.newAt:h.newAt+h.newN], func(string) int { return 0 })
		_, held := heldLines(at.lines[start:end], func(l string) int { return all.theirs(c.path)[l] })
		if held == 0 || 2*held < n {
			return hunk{}, false
		}
	}
	return hunk{h.oldAt, h.oldN, start, end - start}, true
}

// region is where at has the hunk's new lines, or what replaced them. It is
// known only where at still has the lines at both its ends, or the ones beside
// them.
func (all *contents) region(h hunk, to, at *text) (start, end int, ok bool) {
	m, last := all.aligned(to, at), h.newAt+h.newN
	switch {
	case h.newN > 0 && m[h.newAt] >= 0:
		start = m[h.newAt]
	case h.newAt == 0:
	case m[h.newAt-1] >= 0:
		start = m[h.newAt-1] + 1
	default:
		return 0, 0, false
	}
	switch {
	case h.newN > 0 && m[last-1] >= 0:
		end = m[last-1] + 1
	case last == len(to.lines):
		end = len(at.lines)
	case m[last] >= 0:
		end = m[last]
	default:
		return 0, 0, false
	}
	return start, end, start <= end
}

// aligned is align, once for each two files.
func (all *contents) aligned(a, b *text) []int {
	k := [2]*text{a, b}
	if _, ok := all.lineUps[k]; !ok {
		all.lineUps[k] = align(a, b)
	}
	return all.lineUps[k]
}

// origins gives each line of o the one of t it is, or -1, aligned from either
// side: where lines repeat the two can differ, and either can tell of a move.
func (all *contents) origins(o, t *text) [][2]int {
	k := [2]*text{o, t}
	if was, ok := all.lineFrom[k]; ok {
		return was
	}
	was := make([][2]int, len(o.lines))
	for i, at := range all.aligned(o, t) {
		was[i] = [2]int{at, -1}
	}
	for i, at := range all.aligned(t, o) {
		if at >= 0 {
			was[at][1] = i
		}
	}
	all.lineFrom[k] = was
	return was
}

// align gives each line of a its place in b, or -1: the lines that are once in
// each and in one order in both, then the equal ones around them.
func align(a, b *text) []int {
	type pair struct{ a, b int }
	var once []pair
	for i, l := range a.lines {
		if in := b.at[l]; len(in) == 1 && len(a.at[l]) == 1 {
			once = append(once, pair{i, in[0]})
		}
	}
	// The longest rising run of places in b.
	var ends []int // the pair that ends the best run of each length
	before := make([]int, len(once))
	for i, p := range once {
		n, _ := slices.BinarySearchFunc(ends, p.b, func(e, at int) int { return once[e].b - at })
		if before[i] = -1; n > 0 {
			before[i] = ends[n-1]
		}
		ends = append(ends[:n], append([]int{i}, ends[min(len(ends), n+1):]...)...)
	}
	m := make([]int, len(a.lines))
	for i := range m {
		m[i] = -1
	}
	next := pair{len(a.lines), len(b.lines)}
	at := -1
	if len(ends) > 0 {
		at = ends[len(ends)-1]
	}
	for {
		last := pair{-1, -1}
		if at >= 0 {
			last = once[at]
			m[last.a] = last.b
		}
		x, y := last.a+1, last.b+1
		for ; x < next.a && y < next.b && a.lines[x] == b.lines[y]; x, y = x+1, y+1 {
			m[x] = y
		}
		for i, j := next.a-1, next.b-1; i >= x && j >= y && a.lines[i] == b.lines[j]; i, j = i-1, j-1 {
			m[i] = j
		}
		if at < 0 {
			return m
		}
		next, at = last, before[at]
	}
}

// place finds the context in which the hunk is in place in at, or none. It
// widens until the new lines are there and the old ones are not, and neither
// side holds the other: a function added between two others, or taken out,
// has neighbours that also meet without it. alone widens it further, until
// that context is in at once. No context is wider than widest.
func (h hunk) place(from, to, at *text, alone bool, widest int) (placed, bool) {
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
				p.new.in(at) && !p.alone.in(at) && !p.all.in(at) && (!alone || p.new.count(at, 2) == 1) {
				return p, true
			}
		}
		if k >= min(widest, max(len(from.lines), len(to.lines))) {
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

// contents is what the check knows of the files it judges.
type contents struct {
	changes  []fileChange
	hunks    map[[2]string][]hunk // by the two files' ids
	texts    map[string]*text     // by id
	lineUps  map[[2]*text][]int
	lineFrom map[[2]*text][][2]int // what origins gave
	added    map[string]map[string]int
}

// theirs counts the lines the listed commits added to path.
func (all *contents) theirs(path string) map[string]int {
	if n, ok := all.added[path]; ok {
		return n
	}
	n := map[string]int{}
	for _, c := range all.changes {
		if c.path != path || !c.single || !c.lines(all) {
			continue
		}
		for _, h := range all.hunks[[2]string{c.from.id, c.to.id}] {
			for _, l := range all.texts[c.to.id].lines[h.newAt : h.newAt+h.newN] {
				n[l]++
			}
		}
	}
	all.added[path] = n
	return n
}

// contents reads the hunks of the changes, and the text of every file they and
// at name.
func (r *Repo) contents(ctx context.Context, changes []fileChange, at []treeEntry) (*contents, error) {
	all := &contents{changes, map[[2]string][]hunk{}, map[string]*text{"": newText(nil)}, map[[2]*text][]int{}, map[[2]*text][][2]int{}, map[string]map[string]int{}}
	if len(changes) == 0 {
		return all, nil
	}
	var pairs [][2]string
	seen := map[[2]string]bool{}
	var ids []string
	want := func(e treeEntry) {
		if _, ok := all.texts[e.id]; ok {
			return
		}
		all.texts[e.id] = newText(nil)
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
	if err := r.plainGitTo(ctx, pairLines(pairs), &hunkReader{hunks: all.hunks}, "diff-tree", "--stdin", "-r", "-p", "-U0", "--inter-hunk-context=0",
		"--text", "--full-index", "--no-color", "--no-renames", "--no-ext-diff", "--no-textconv", "--diff-algorithm=myers", "--indent-heuristic",
		"--submodule=short", "--ignore-submodules=none"); err != nil {
		return nil, err
	}
	return all, r.blobs(ctx, ids, func(id string, data []byte) { all.texts[id] = newText(data) })
}

// blobs gives each blob to use, which must not keep data.
func (r *Repo) blobs(ctx context.Context, ids []string, use func(id string, data []byte)) error {
	if len(ids) == 0 {
		return nil
	}
	b := &blobReader{ids: ids, use: use}
	if err := r.plainGitTo(ctx, strings.Join(ids, "\n")+"\n", b, "cat-file", "--batch", "--buffer"); err != nil {
		return err
	}
	if len(b.ids) > 0 {
		return fmt.Errorf("reading object %s: git did not answer", b.ids[0])
	}
	return nil
}

// blobReader reads the blobs out of what git cat-file --batch writes to it.
type blobReader struct {
	ids []string // the ones still to come
	use func(id string, data []byte)
	buf bytes.Buffer
	// size is the current blob's, with its newline, once inBlob.
	size   int
	inBlob bool
}

func (b *blobReader) Write(p []byte) (int, error) {
	b.buf.Write(p)
	for {
		if !b.inBlob {
			end := bytes.IndexByte(b.buf.Bytes(), '\n')
			if end < 0 {
				return len(p), nil
			}
			head := string(b.buf.Next(end + 1))
			f := strings.Fields(head)
			if len(b.ids) == 0 || len(f) != 3 || f[0] != b.ids[0] {
				return 0, fmt.Errorf("reading an object: git answered %q", strings.TrimSpace(head))
			}
			size, err := strconv.Atoi(f[2])
			if err != nil {
				return 0, fmt.Errorf("reading object %s: git answered %q", f[0], strings.TrimSpace(head))
			}
			b.size, b.inBlob = size+1, true
		}
		if b.buf.Len() < b.size {
			return len(p), nil
		}
		b.use(b.ids[0], b.buf.Next(b.size)[:b.size-1])
		b.ids, b.inBlob = b.ids[1:], false
	}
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
