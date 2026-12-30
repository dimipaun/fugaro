package runner

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// personFindingReason is what the record and the pull request say beside such
// a finding.
const personFindingReason = "a person's commit made this change, so it is not judged against the task"

// deferPersonFindings takes out of one review round the findings that call a
// person's commit out of the task's scope (docs/persons-commits, R7), files
// them as deferrals, and returns the round without them and how many there
// were. Every doubt leaves a finding in the round.
func (r *run) deferPersonFindings(ctx context.Context, level policy.Level, v Verdict) (Verdict, int) {
	f := r.follow
	if f == nil || f.personCommitsUnsure || len(f.personCommits) == 0 || f.baseSHA == "" || r.commitReports ||
		!slices.ContainsFunc(v.Findings, aboutScopeAlone) {
		return v, 0
	}
	files, err := r.personFiles(ctx)
	if err != nil {
		r.d.Log.Warn("reading the files only a person changed failed; the round keeps every finding", "err", r.redact(err.Error()))
		return v, 0
	}
	var rest []Finding
	for _, f := range v.Findings {
		if !aboutScopeAlone(f) || !files[f.File] {
			rest = append(rest, f)
			continue
		}
		r.follow.personFindings = append(r.follow.personFindings, f)
		r.rememberDeferred(runstore.DeferredFinding{
			Key: findingKey(f), Summary: r.redact(f.Summary), Reason: personFindingReason, Source: runstore.TriageSourcePerson,
		})
	}
	taken := len(v.Findings) - len(rest)
	if taken == 0 {
		return v, 0
	}
	v.Findings = rest
	// The loops kept this round before it was triaged, and readiness, the cap's
	// deferrals and findings.json all read the kept one.
	for _, kept := range r.keptRounds(level) {
		kept.Findings, kept.Person = rest, taken
	}
	r.rec.Deferred = runstore.NewDeferred(r.deferred)
	r.save(ctx)
	return v, taken
}

// openPersonFindings is each finding set aside for a person's commit that no
// later round took back, once.
func (r *run) openPersonFindings() []Finding {
	if r.follow == nil {
		return nil
	}
	var open []Finding
	for _, d := range r.deferred {
		if d.Source != runstore.TriageSourcePerson {
			continue
		}
		if i := slices.IndexFunc(r.follow.personFindings, func(f Finding) bool { return findingKey(f) == d.Key }); i >= 0 {
			open = append(open, r.follow.personFindings[i])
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
	return (s.Scope == rigor.ScopeBeyond || s.Scope == rigor.ScopeDiffers) &&
		f.File != "" && f.Summary != "" && !f.NeedsOwner && s.Scored() &&
		s.Class != rigor.Security && s.Class != rigor.DataLoss && s.Impact < 5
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
// sides, and no edit left in the working tree.
func (r *run) personFiles(ctx context.Context) (map[string]bool, error) {
	head, err := r.repo.HeadSHA(ctx)
	if err != nil {
		return nil, err
	}
	out, err := sessionGit(ctx, r.repo, "rev-list", "--topo-order", "--reverse", "--parents", "--end-of-options", head, "^"+r.follow.baseSHA)
	if err != nil {
		return nil, err
	}
	persons, others := map[string]bool{}, map[string]bool{}
	var renames [][2]string
	for line := range strings.Lines(out) {
		c := strings.Fields(line) // the commit, then its parents
		switch {
		case len(c) == 3:
			err = r.mergeChoices(ctx, c[0], c[1], c[2], others)
		case len(c) != 2:
			err = fmt.Errorf("commit %s has %d parents", c[0], len(c)-1)
		case slices.Contains(r.follow.personCommits, c[0]):
			if err = r.addChanged(ctx, c[1], c[0], persons); err == nil {
				renames, err = r.addRenames(ctx, c[1], c[0], renames)
			}
		default:
			err = r.addChanged(ctx, c[1], c[0], others)
		}
		if err != nil {
			return nil, err
		}
	}
	dirty, err := r.repo.WorktreePaths(ctx, head)
	if err != nil {
		return nil, err
	}
	for _, p := range dirty {
		others[p] = true
	}
	// A file a run changed is still that file under the name a person gave it.
	for _, mv := range renames {
		if others[mv[0]] {
			others[mv[1]] = true
		}
	}
	for p := range others {
		delete(persons, p)
	}
	return persons, nil
}

func (r *run) addChanged(ctx context.Context, from, to string, set map[string]bool) error {
	paths, err := r.repo.ChangedPathsBetween(ctx, from, to)
	for _, p := range paths {
		set[p] = true
	}
	return err
}

// addRenames appends the old and new names of the files one commit renamed.
func (r *run) addRenames(ctx context.Context, from, to string, renames [][2]string) ([][2]string, error) {
	out, err := sessionGit(ctx, r.repo, "diff", "--name-status", "-z", "-M", "-l0", "--diff-filter=R",
		"--no-ext-diff", "--no-textconv", "--end-of-options", from, to)
	if err != nil {
		return nil, err
	}
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") // R100, old, new
	for i := 0; i+2 < len(fields); i += 3 {
		renames = append(renames, [2]string{fields[i+1], fields[i+2]})
	}
	return renames, nil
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
			if ours[p] == theirs[p] || fromFirst[p] != theirs[p] || fromSecond[p] != ours[p] {
				set[p] = true
			}
		}
	}
	return nil
}
