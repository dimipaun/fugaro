package runner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// readPersonCommits lists the commits on the branch that no run's record
// accounts for (docs/persons-commits). It runs before any agent does, and
// prev is the record of the run this one continues. Every doubt puts a commit
// on the list and marks it unsure; git failing is an error, since a run with
// no list would protect nothing.
func (r *run) readPersonCommits(ctx context.Context, prev *runstore.Record) error {
	prev, unsure, err := r.lateRun(ctx, prev)
	if err != nil {
		return fmt.Errorf("listing the commits people made: %w", err)
	}
	base := r.follow.baseSHA
	if base == "" {
		// Bootstrap read its configuration from this branch, so it is there;
		// another base than the pull request's can leave commits too many.
		if base, err = r.repo.CommitOf(ctx, "refs/remotes/origin/"+r.refBase()); err != nil {
			return fmt.Errorf("listing the commits people made: %w", err)
		}
		unsure = true
	}
	found := map[string]bool{}
	add := func(tip string, except ...string) error {
		shas, err := r.branchCommits(ctx, tip, append(except, base)...)
		for _, sha := range shas {
			found[sha] = true
		}
		return err
	}
	tip, seen := r.follow.startSHA, map[string]bool{}
	for rec := prev; ; {
		head, sure, err := r.headLeft(ctx, rec, tip)
		if err != nil {
			return fmt.Errorf("listing the commits people made: %w", err)
		}
		if head == "" {
			unsure = true
			if err := add(tip); err != nil {
				return err
			}
			break
		}
		if err := add(tip, head); err != nil {
			return err
		}
		unsure = unsure || !sure
		fu := rec.FollowUp
		if fu == nil {
			break // the first run: what its head holds is its own
		}
		unsure = unsure || fu.PersonCommitsUnsure
		if fu.PersonCommits != nil {
			for _, sha := range fu.PersonCommits {
				found[sha] = true
			}
			break
		}
		// No list: that run's own commits are the ones after its start, and
		// the run before it explains the rest.
		tip, rec = head, nil
		if gitops.IsFullSHA(fu.StartSHA) {
			on, err := r.repo.IsAncestor(ctx, fu.StartSHA, head)
			if err != nil {
				return fmt.Errorf("listing the commits people made: %w", err)
			}
			if id := fu.PreviousRun; on {
				tip = fu.StartSHA
				if task.ValidRunID(id) && !seen[id] {
					seen[id] = true
					if rec, err = r.d.Store.Sibling(id).ReadRecord(ctx); err != nil {
						r.d.Log.Warn("an earlier run's record is unreadable; every commit it leaves unexplained counts as a person's",
							"run", id, "err", r.redact(err.Error()))
						rec = nil
					}
				}
			}
		}
		if rec == nil {
			rec = &runstore.Record{} // it left no head, so nothing is explained
		}
	}
	all, err := r.branchCommits(ctx, r.follow.startSHA, base)
	if err != nil {
		return err
	}
	// Read off the branch and not off the records: this drops the names a
	// rewrite left behind, and nothing a record says reaches git or a prompt.
	mine := slices.DeleteFunc(all, func(sha string) bool { return !found[sha] })
	r.follow.personCommits, r.follow.personCommitsUnsure = mine, unsure
	r.rec.FollowUp.PersonCommits, r.rec.FollowUp.PersonCommitsUnsure = slices.Clone(mine), unsure
	r.d.Log.Info("commits people made on the branch", "commits", len(mine), "unsure", unsure)
	return nil
}

// lateRunReads is over a day of a busy repository's runs (142), about 30 s at the 0.15 s a read docs/runs-ls-speed's timings come to.
const lateRunReads = 200

// lateRun is the record the walk starts from: prev's, or that of a newer run
// whose push landed after it stopped looking (cut_heads), which the launcher
// names nowhere. unsure is a newer run that was not read.
func (r *run) lateRun(ctx context.Context, prev *runstore.Record) (rec *runstore.Record, unsure bool, err error) {
	if r.spec.PreviousRunNewest || r.d.Bucket == nil {
		return prev, false, nil
	}
	if head, _, err := r.headLeft(ctx, prev, r.follow.startSHA); err != nil || head == r.follow.startSHA {
		return prev, false, err
	}
	since, err := runstore.RunTime(r.spec.PreviousRun)
	if err != nil {
		return nil, false, err
	}
	ids, err := runstore.ListRunIDs(ctx, r.d.Bucket.Bucket, r.d.Store.Slug(), since)
	if err != nil {
		r.d.Log.Warn("the runs after the previous one could not be listed; a late push of theirs counts as a person's", "err", r.redact(err.Error()))
		return prev, true, nil
	}
	reads := 0
	for _, id := range ids {
		if id == r.spec.RunID || id == r.spec.PreviousRun {
			continue
		}
		if reads == lateRunReads {
			r.d.Log.Warn("too many runs since the previous one to read them all; a late push of an older one counts as a person's", "read", reads)
			return prev, true, nil
		}
		reads++
		store := r.d.Store.Sibling(id)
		rec, err := store.ReadRecord(ctx)
		if errors.Is(err, runstore.ErrNotFound) {
			continue
		}
		if err != nil {
			// The task names the branch too; an empty one is a branch of the run's own.
			if spec, terr := store.ReadTask(ctx); terr == nil && spec.Branch != r.rec.Branch {
				continue
			}
			r.d.Log.Warn("a newer run's record is unreadable; a late push of its counts as a person's", "run", id, "err", r.redact(err.Error()))
			unsure = true
			continue
		}
		if rec.Branch != r.rec.Branch || rec.FollowUp == nil {
			continue
		}
		for _, sha := range rec.CutPushes() {
			if !gitops.IsFullSHA(sha) {
				continue
			}
			if on, err := r.repo.IsAncestor(ctx, sha, r.follow.startSHA); err != nil {
				return nil, false, err
			} else if on {
				return rec, unsure, nil
			}
		}
	}
	return prev, unsure, nil
}

// headLeft is the commit rec's run left the branch at, "" when tip holds none
// it could be. A push that was cut short may have landed or not, so those heads
// are tried first and the one before them next; of several that tip holds, the
// one that holds the others counts, as the agent may have reset the branch
// between them. sure is false when a head is missing from tip that may once
// have been on the branch.
func (r *run) headLeft(ctx context.Context, rec *runstore.Record, tip string) (head string, sure bool, err error) {
	heads := append([]string{rec.PushingHead}, rec.CutPushes()...)
	landed := len(heads) // the heads from here on were on the branch
	heads = append(heads, rec.PushedHead)
	if rec.FollowUp != nil {
		heads = append(heads, rec.FollowUp.StartSHA)
	}
	missing, gone := false, false
	for i, h := range heads {
		if h == "" {
			continue
		}
		on := false
		if gitops.IsFullSHA(h) {
			if on, err = r.repo.IsAncestor(ctx, h, tip); err != nil {
				return "", false, err
			}
		}
		switch {
		case on && head != "":
			if on, err = r.repo.IsAncestor(ctx, head, h); err != nil {
				return "", false, err
			}
			if on {
				head = h
			}
		case on:
			head = h
		case head == "":
			missing, gone = true, gone || i >= landed
		}
	}
	return head, head != "" && (!missing || !gone && head == tip), nil
}

// branchCommits lists tip's commits that none of except holds, oldest first
// and without merges. It is never nil without an error.
func (r *run) branchCommits(ctx context.Context, tip string, except ...string) ([]string, error) {
	args := []string{"rev-list", "--topo-order", "--reverse", "--no-merges", "--end-of-options", tip}
	for _, e := range except {
		args = append(args, "^"+e)
	}
	out, err := sessionGit(ctx, r.repo, args...)
	if err != nil {
		return nil, fmt.Errorf("listing the commits of %s: %w", r.rec.Branch, err)
	}
	return append([]string{}, strings.Fields(out)...), nil
}

// carriedPersonCommits finds the starting list's commits on the branch at
// sha, which a rewrite may have renamed: a rebase keeps the author, the author
// date and the subject. kept is every match, oldest first, and lost the
// starting names with none. names are the matches of each starting name.
func (r *run) carriedPersonCommits(ctx context.Context, sha string) (kept, lost []string, names map[string][]string, err error) {
	if len(r.follow.personCommits) == 0 {
		return nil, nil, nil, nil
	}
	// log prints one line per commit, its name and then what a rebase keeps.
	// The last NUL keeps the trim of the output off the subject.
	log := func(args ...string) (names, keys []string, err error) {
		out, err := sessionGit(ctx, r.repo, append([]string{"log", "--no-show-signature", "--no-color", "--date=raw",
			"--format=%H%x00%an%x00%ae%x00%ad%x00%s%x00"}, args...)...)
		if err != nil {
			return nil, nil, fmt.Errorf("matching the commits people made: %w", err)
		}
		for line := range strings.Lines(out) {
			name, key, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "\x00")
			names, keys = append(names, name), append(keys, key)
		}
		return names, keys, nil
	}
	oldNames, oldKeys, err := log(append([]string{"--no-walk=unsorted", "--end-of-options"}, r.follow.personCommits...)...)
	if err != nil {
		return nil, nil, nil, err
	}
	args := []string{"--topo-order", "--reverse", "--no-merges", "--end-of-options", sha}
	if r.follow.baseSHA != "" {
		args = append(args, "^"+r.follow.baseSHA)
	}
	newNames, newKeys, err := log(args...)
	if err != nil {
		return nil, nil, nil, err
	}
	names = map[string][]string{}
	for i, key := range oldKeys {
		for j, k := range newKeys {
			if k == key {
				names[oldNames[i]] = append(names[oldNames[i]], newNames[j])
			}
		}
	}
	for i, key := range newKeys {
		if slices.Contains(oldKeys, key) {
			kept = append(kept, newNames[i])
		}
	}
	for i, key := range oldKeys {
		if !slices.Contains(newKeys, key) {
			lost = append(lost, oldNames[i])
		}
	}
	return kept, lost, names, nil
}

// recordCarried puts the new names of people's commits on the record before a
// push that rewrites the branch, beside the old ones, since the push may not
// land. The list in memory keeps the starting names. A commit the implement
// stage took off, as it was asked to, may be back under another name, so no
// list stands then: the next run builds its own, and counts what it cannot
// explain as a person's.
func (r *run) recordCarried(kept []string, dropped bool) {
	if r.follow == nil || r.rec.FollowUp == nil || r.rec.FollowUp.PersonCommits == nil {
		return
	}
	fu := r.rec.FollowUp
	if dropped {
		fu.PersonCommits, fu.PersonCommitsUnsure = nil, true
		return
	}
	for _, name := range kept {
		if !slices.Contains(fu.PersonCommits, name) {
			fu.PersonCommits = append(fu.PersonCommits, name)
		}
	}
}
