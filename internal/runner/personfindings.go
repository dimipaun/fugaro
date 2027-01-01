package runner

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// personFindingReason is what the record and the pull request say beside such
// a finding.
const personFindingReason = "a person's commit made this change, so it is not judged against the task"

// What they say beside one that stayed in its round, as no work is filed for it.
const (
	personUnfiledReason = "a person's commit made this change, so no work is filed for it"
	unreadUnfiledReason = "git could not say whether a person's commit made this change, so no work is filed for it"
)

// runFindingReason is what they say once such a finding is the run's again.
const runFindingReason = "the run changed this file too, so this is its own work"

// worseFindingReason is what they say once a later round rates such a finding as
// more than a word on the task's scope.
const worseFindingReason = "a later review rated this as more than a change the task did not ask for"

// errParents is a commit that is no plain one and no merge of two.
var errParents = errors.New("a commit with an unexpected number of parents")

// personFilesTimeout bounds personFiles, a variable for tests: git compares
// every moved file with every other, so the time grows with their square.
var personFilesTimeout = time.Minute

// deferPersonFindings takes out of one review round the findings that call a
// person's commit out of the task's scope (docs/persons-commits, R7), files
// them as deferrals, and returns the round without them and how many there
// were. Every doubt leaves a finding in the round. One an earlier round filed that
// way is the run's own once the run itself changed its file, and is work to file
// once it is rated worse, but for the owner's: their decision is no coding task.
func (r *run) deferPersonFindings(ctx context.Context, level policy.Level, v Verdict) (Verdict, int) {
	worse := false
	for _, f := range v.Findings {
		if beyondScope(f) && !f.NeedsOwner && r.isPersonFinding(f) {
			worse = true
			r.rememberDeferred(runstore.DeferredFinding{
				Key: findingKey(f), Summary: r.redact(f.Summary), Reason: worseFindingReason, Source: runstore.TriageSourceTable,
			})
		}
	}
	if worse {
		r.rec.Deferred = runstore.NewDeferred(r.deferred)
		r.save(ctx)
	}
	f := r.follow
	if f == nil || f.personCommitsUnsure || len(f.personCommits) == 0 || f.baseSHA == "" || r.commitReports ||
		!slices.ContainsFunc(v.Findings, func(f Finding) bool { return aboutScopeAlone(f) || r.isPersonFinding(f) }) {
		return v, 0
	}
	files, err := r.personFiles(ctx)
	if err != nil {
		r.d.Log.Warn("reading the files only a person changed failed; the round keeps every finding", "err", r.redact(err.Error()))
		return v, 0
	}
	var rest []Finding
	back, unfiled := false, r.unfiledReasons(ctx)
	for _, f := range v.Findings {
		if !aboutScopeAlone(f) || !files[f.File] {
			rest = append(rest, f)
			if !files[f.File] && !beyondScope(f) && r.isPersonFinding(f) && unfiled(f) == "" {
				back = true
				r.rememberDeferred(runstore.DeferredFinding{
					Key: findingKey(f), Summary: r.redact(f.Summary), Reason: runFindingReason, Source: runstore.TriageSourceTable,
				})
			}
			continue
		}
		r.follow.personFindings = append(r.follow.personFindings, f)
		r.rememberDeferred(r.unfiledEntry(f, personFindingReason))
	}
	taken := len(v.Findings) - len(rest)
	if taken > 0 || back {
		r.rec.Deferred = runstore.NewDeferred(r.deferred)
		r.save(ctx)
	}
	if taken == 0 {
		return v, 0
	}
	v.Findings = rest
	// The loops kept this round before it was triaged, and readiness, the cap's
	// deferrals and findings.json all read the kept one.
	for _, kept := range r.keptRounds(level) {
		kept.Findings, kept.Person = rest, taken
	}
	return v, taken
}

// unfiledReasons returns why no work may be filed for a finding, "" where it may.
// The rule covers what deferPersonFindings sets aside, and a finding it once did:
// one on a file a person's commits changed and no run did. With none of those
// commits on the branch it covers nothing. It goes by the branch
// the run started on and the run's own commits since, so it holds where a merge
// of the base, a rewrite or a failed read kept the finding in its round. What git
// cannot say is a person's.
func (r *run) unfiledReasons(ctx context.Context) func(Finding) string {
	read := sync.OnceValues(func() (func(string) bool, error) {
		ctx, cancel := context.WithTimeout(ctx, personFilesTimeout)
		defer cancel()
		persons, others, err := r.branchFiles(ctx, r.follow.startSHA, nil)
		if err != nil {
			return nil, err
		}
		mine, late, err := r.changedSinceStart(ctx)
		return func(p string) bool { return !mine[p] && !others[p] && (persons[p] || late[p]) }, err
	})
	return func(f Finding) string {
		fu := r.follow
		if fu == nil || fu.personCommitsUnsure || len(fu.personCommits) == 0 || fu.baseSHA == "" || r.commitReports || beyondScope(f) || !aboutScopeAlone(f) && !r.isPersonFinding(f) &&
			!slices.ContainsFunc(fu.personFindings, func(p Finding) bool { return findingKey(p) == findingKey(f) }) {
			return ""
		}
		onPersons, err := read()
		switch {
		case errors.Is(err, errParents):
			return "" // no later read can say, and it would hold for the whole branch
		case err != nil:
			r.d.Log.Warn("reading whose change a finding is about failed; no work is filed for it", "err", r.redact(err.Error()))
			return unreadUnfiledReason
		case onPersons(f.File):
			return personUnfiledReason
		}
		return ""
	}
}

// unfiledEntry is the ledger's entry for a finding no work is filed for.
func (r *run) unfiledEntry(f Finding, reason string) runstore.DeferredFinding {
	return runstore.DeferredFinding{Key: findingKey(f), Summary: r.redact(f.Summary), Reason: reason, Source: runstore.TriageSourcePerson}
}

// unreadFinding is a finding deferred while git could not say whose change it is
// about, and the entry it gets if it is not a person's.
type unreadFinding struct {
	finding Finding
	filed   runstore.DeferredFinding
}

// recordUnfiled files the open findings on a person's commit as such: whoever
// reads the run's findings files work for each one the record does not name so.
// It asks git again about the ones no read settled. The push comes after it, so
// its reads get a fifth of what ctx has left.
func (r *run) recordUnfiled(ctx context.Context) {
	limit := personFilesTimeout
	if end, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(end)/5)
	}
	ctx, cancel := r.hurried(ctx, limit, settleTimeout)
	defer cancel()
	unfiled := r.unfiledReasons(ctx)
	if r.follow != nil {
		for _, u := range r.follow.unread {
			if !slices.ContainsFunc(r.deferred, func(d runstore.DeferredFinding) bool {
				return d.Key == u.filed.Key && d.Reason == unreadUnfiledReason
			}) {
				continue
			}
			entry := u.filed
			if why := unfiled(u.finding); why != "" {
				entry = r.unfiledEntry(u.finding, why)
			}
			r.rememberDeferred(entry)
			r.rec.Deferred = runstore.NewDeferred(r.deferred)
		}
	}
	for _, f := range r.lastSenior.Findings {
		if why := unfiled(f); why != "" {
			r.rememberDeferred(r.unfiledEntry(f, why))
			r.rec.Deferred = runstore.NewDeferred(r.deferred)
		}
	}
}

// changedSinceStart is the files this run changed since it started, edits it left
// included, and those that commits without its trailer did: a person's, pulled in
// late. A commit with no run's trailer is the run's too where its committer is, as
// its hooks were bypassed, but not after a rewrite: the new base has such commits. A merge counts for what differs from git's own merge of its
// sides. A rewrite puts the run's trailer on the commits it carries over, so there
// a listed one is told by what a rewrite keeps of it, and a late one by its author.
// shortcut: a late commit by the person the run commits as reads as the run's.
func (r *run) changedSinceStart(ctx context.Context) (mine, late map[string]bool, err error) {
	mine, late = map[string]bool{}, map[string]bool{}
	head, err := r.repo.HeadSHA(ctx)
	if err != nil {
		return nil, nil, err
	}
	dirty, err := r.repo.WorktreePaths(ctx, head)
	if err != nil {
		return nil, nil, err
	}
	for _, p := range dirty {
		mine[p] = true
	}
	on, err := r.repo.IsAncestor(ctx, r.follow.startSHA, head)
	if err != nil {
		return nil, nil, err
	}
	// The brackets keep an empty email's line when the output is trimmed.
	args := []string{"log", "--no-show-signature", "--format=%x00%H %P%n<%ce>%n<%ae>%n%(trailers:key=" + gitops.TrailerRun + ",valueonly)"}
	var carried map[string][]string
	if on {
		args = append(args, "--ancestry-path") // a merged base's commits do not descend from the start
	} else if _, _, carried, err = r.carriedPersonCommits(ctx, head); err != nil {
		return nil, nil, err
	}
	out, err := sessionGit(ctx, r.repo, append(args, "--end-of-options", r.follow.startSHA+".."+head)...)
	if err != nil {
		return nil, nil, err
	}
	identity := gitops.IdentityFor(r.identity)
	author := identity["GIT_AUTHOR_EMAIL"]
	if r.stampAuthor != nil {
		author = r.stampAuthor.Email
	}
	for _, c := range strings.Split(out, "\x00")[1:] {
		lines := strings.Split(c, "\n") // the commit and its parents, its two people, then its run
		names, committer, by, run := strings.Fields(lines[0]), strings.Trim(lines[1], "<>"), strings.Trim(lines[2], "<>"), strings.Join(lines[3:], "")
		set := late
		switch {
		case run == r.rec.RunID && !on && by != author && by != identity["GIT_AUTHOR_EMAIL"]:
		case run == r.rec.RunID, on && run == "" && committer == identity["GIT_COMMITTER_EMAIL"]:
			set = mine
		case !on:
			continue // the new base's
		}
		was := ""
		for old, now := range carried {
			if slices.Contains(now, names[0]) {
				was = old
			}
		}
		switch {
		case was != "":
			err = r.addAmended(ctx, was, names[0], names[1:], mine)
		case len(names) == 2:
			err = r.addChanged(ctx, names[1], names[0], set)
		case len(names) == 3:
			err = r.addMergeEdits(ctx, names[0], set)
		}
		if err != nil {
			return nil, nil, err
		}
	}
	return mine, late, nil
}

// addAmended adds to set the files in which a rewrite's now differs from the
// commit it was, where both sit on the same parent. On another one a difference
// may be the base's.
func (r *run) addAmended(ctx context.Context, was, now string, parents []string, set map[string]bool) error {
	out, err := sessionGit(ctx, r.repo, "log", "--no-show-signature", "--no-walk", "--format=%P", "--end-of-options", was)
	if err != nil || out != strings.Join(parents, " ") {
		return err
	}
	return r.addChanged(ctx, was, now, set)
}

// addMergeEdits adds to set the files in which a merge differs from git's own
// merge of its two sides, a resolved conflict among them.
func (r *run) addMergeEdits(ctx context.Context, merge string, set map[string]bool) error {
	out, err := sessionGit(ctx, r.repo, "show", "--no-show-signature", "--format=", "--remerge-diff", "--name-only", "-z",
		"--no-renames", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none", "--end-of-options", merge)
	for p := range strings.SplitSeq(out, "\x00") {
		if p != "" {
			set[p] = true
		}
	}
	return err
}

// isPersonFinding reports whether an earlier round filed f as a person's.
func (r *run) isPersonFinding(f Finding) bool {
	key := findingKey(f)
	return slices.ContainsFunc(r.deferred, func(d runstore.DeferredFinding) bool {
		return d.Key == key && d.Source == runstore.TriageSourcePerson
	})
}

// openPersonFindings is what every round set aside for a person's commit and no
// later round blocked on. One finding of two rounds is in it twice.
func (r *run) openPersonFindings() []Finding {
	if r.follow == nil {
		return nil
	}
	var open []Finding
	for _, f := range r.follow.personFindings {
		key := findingKey(f)
		if slices.ContainsFunc(r.deferred, func(d runstore.DeferredFinding) bool {
			return d.Key == key && (d.Source == runstore.TriageSourcePerson || d.Reason == runFindingReason || d.Reason == worseFindingReason)
		}) {
			open = append(open, f)
		}
	}
	return open
}

// aboutScopeAlone reports whether a finding only says the change is not what
// the task asked for. One that needs the owner, has no score, or is as bad as
// the severity override names is more than that. One with no summary could not
// be shown, so it is not deferred either.
func aboutScopeAlone(f Finding) bool {
	s := scoreOf(f)
	return (s.Scope == rigor.ScopeBeyond || s.Scope == rigor.ScopeDiffers) && f.File != "" && f.Summary != "" && !beyondScope(f)
}

// beyondScope reports whether a finding is more than a word on the task's scope,
// whatever scope it names.
func beyondScope(f Finding) bool {
	s := scoreOf(f)
	return f.NeedsOwner || !s.Scored() || s.Class == rigor.Security || s.Class == rigor.DataLoss || s.Impact >= 5
}

// keptRounds is where the loop of level keeps the round it just read.
func (r *run) keptRounds(level policy.Level) []*seniorRound {
	switch level {
	case policy.LevelL1:
		if !levelOn(r.levels, policy.LevelL2) && !levelOn(r.levels, policy.LevelL3) {
			return []*seniorRound{&r.firstLineLast, &r.lastSenior}
		}
		return []*seniorRound{&r.firstLineLast}
	case policy.LevelL2:
		return []*seniorRound{&r.lastSenior, &r.seniorLevelLast}
	}
	return []*seniorRound{&r.lastSenior}
}

// personFiles is the files the branch changes in a person's commits and in
// nothing else: no other commit, no merge that had to choose between two
// sides, no edit left in the working tree, and no copy or rename of a file one
// of those changed.
func (r *run) personFiles(ctx context.Context) (map[string]bool, error) {
	ctx, cancel := context.WithTimeout(ctx, personFilesTimeout)
	defer cancel()
	head, err := r.repo.HeadSHA(ctx)
	if err != nil {
		return nil, err
	}
	dirty, err := r.repo.WorktreePaths(ctx, head)
	if err != nil {
		return nil, err
	}
	persons, others, err := r.branchFiles(ctx, head, dirty)
	for p := range others {
		delete(persons, p)
	}
	return persons, err
}

// branchFiles is the files the branch at head changes in a person's commits, and
// those it changes elsewhere, dirty among them. A file can be in both.
func (r *run) branchFiles(ctx context.Context, head string, dirty []string) (persons, others map[string]bool, err error) {
	out, err := sessionGit(ctx, r.repo, "rev-list", "--topo-order", "--reverse", "--parents", "--end-of-options", head, "^"+r.follow.baseSHA)
	if err != nil {
		return nil, nil, err
	}
	persons, others = map[string]bool{}, map[string]bool{}
	var theirs [][2]string // each person's commit, after its parent
	for line := range strings.Lines(out) {
		c := strings.Fields(line) // the commit, then its parents
		switch {
		case len(c) == 3:
			err = r.mergeChoices(ctx, c[0], c[1], c[2], others)
		case len(c) != 2:
			err = fmt.Errorf("commit %s: %w (%d)", c[0], errParents, len(c)-1)
		case slices.Contains(r.follow.personCommits, c[0]):
			theirs = append(theirs, [2]string{c[1], c[0]})
			err = r.addChanged(ctx, c[1], c[0], persons)
		default:
			err = r.addChanged(ctx, c[1], c[0], others)
		}
		if err != nil {
			return nil, nil, err
		}
	}
	for _, p := range dirty {
		others[p] = true
	}
	// A file a run changed is still that file under the name a person gave it.
	// The head is compared too: one commit can delete it and a later one add it.
	for _, c := range theirs {
		for _, to := range []string{c[1], head} {
			if err := r.addMoved(ctx, c[0], to, persons, others); err != nil {
				return nil, nil, err
			}
		}
	}
	return persons, others, nil
}

func (r *run) addChanged(ctx context.Context, from, to string, set map[string]bool) error {
	paths, err := r.repo.ChangedPathsBetween(ctx, from, to)
	for _, p := range paths {
		set[p] = true
	}
	return err
}

// movedSimilarity is how alike two files must be to count as one moved or
// copied. It is under git's 50% because a wrong match only keeps a finding.
const movedSimilarity = "-C25%"

// addMoved adds to others the files that are a copy or a rename, between two
// commits, of a file already in it.
func (r *run) addMoved(ctx context.Context, from, to string, persons, others map[string]bool) error {
	if len(others) == 0 {
		return nil
	}
	// The branch's own paths alone, or every file of the repository is compared.
	args := []string{"--literal-pathspecs", "diff", "--name-status", "-z", movedSimilarity, "--find-copies-harder", "-l0",
		"--diff-filter=CR", "--no-ext-diff", "--no-textconv", "--end-of-options", from, to, "--"}
	args = slices.AppendSeq(args, maps.Keys(persons))
	args = slices.AppendSeq(args, maps.Keys(others))
	out, err := sessionGit(ctx, r.repo, args...)
	if err != nil {
		return err
	}
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") // R100 or C100, old, new
	for i := 0; i+2 < len(fields); i += 3 {
		if others[fields[i+1]] {
			others[fields[i+2]] = true
		}
	}
	return nil
}

// mergeChoices adds to set the files a merge did not simply take from the one
// side that changed them: both sides did, or the merge holds something else.
// The commits a side brought in are judged on their own.
func (r *run) mergeChoices(ctx context.Context, merge, first, second string, set map[string]bool) error {
	fork, err := r.repo.MergeBase(ctx, first, second)
	if err != nil {
		return err
	}
	ours, theirs, fromFirst, fromSecond := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, d := range []struct {
		from, to string
		set      map[string]bool
	}{{fork, first, ours}, {fork, second, theirs}, {first, merge, fromFirst}, {second, merge, fromSecond}} {
		if err := r.addChanged(ctx, d.from, d.to, d.set); err != nil {
			return err
		}
	}
	for _, changed := range []map[string]bool{ours, theirs, fromFirst, fromSecond} {
		for p := range changed {
			if ours[p] && theirs[p] || fromFirst[p] != theirs[p] || fromSecond[p] != ours[p] {
				set[p] = true
			}
		}
	}
	return nil
}
