package runner

import (
	"context"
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
	base, unsure := r.follow.baseSHA, false
	if base == "" {
		// Bootstrap read its configuration from this branch, so it is there;
		// another base than the pull request's can leave commits too many.
		var err error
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

// headLeft is the commit rec's run left the branch at, "" when tip holds none
// it could be. A push that was cut short may have landed or not, so its head
// is tried first and the one before it next. sure is false when a head is
// missing from tip that may once have been on the branch.
func (r *run) headLeft(ctx context.Context, rec *runstore.Record, tip string) (head string, sure bool, err error) {
	heads := []string{rec.PushingHead, rec.PushedHead}
	if rec.FollowUp != nil {
		heads = append(heads, rec.FollowUp.StartSHA)
	}
	missing := ""
	for _, h := range heads {
		if h == "" {
			continue
		}
		if gitops.IsFullSHA(h) {
			on, err := r.repo.IsAncestor(ctx, h, tip)
			if err != nil {
				return "", false, err
			}
			if on {
				return h, missing == "" || missing == rec.PushingHead && h == tip, nil
			}
		}
		missing = h
	}
	return "", false, nil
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
// starting names with none.
func (r *run) carriedPersonCommits(ctx context.Context, sha string) (kept, lost []string, err error) {
	if len(r.follow.personCommits) == 0 {
		return nil, nil, nil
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
		return nil, nil, err
	}
	args := []string{"--topo-order", "--reverse", "--no-merges", "--end-of-options", sha}
	if r.follow.baseSHA != "" {
		args = append(args, "^"+r.follow.baseSHA)
	}
	newNames, newKeys, err := log(args...)
	if err != nil {
		return nil, nil, err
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
	return kept, lost, nil
}

// recordCarried puts the new names of people's commits on the record before a
// push of sha that rewrites the branch, beside the old ones, since the push
// may not land. The list in memory keeps the starting names.
func (r *run) recordCarried(ctx context.Context, sha string) {
	if r.follow == nil || len(r.follow.personCommits) == 0 || r.rec.FollowUp == nil || r.rec.FollowUp.PersonCommits == nil {
		return
	}
	if on, err := r.repo.IsAncestor(ctx, r.follow.startSHA, sha); err == nil && on {
		return
	}
	fu := r.rec.FollowUp
	kept, lost, err := r.carriedPersonCommits(ctx, sha)
	if err != nil {
		// With no list on the record the next run builds its own, and counts
		// what it cannot explain as a person's.
		r.d.Log.Warn("a rewritten branch's commits could not be matched", "err", r.redact(err.Error()))
		fu.PersonCommits, fu.PersonCommitsUnsure = nil, true
		return
	}
	if len(lost) > 0 {
		r.d.Log.Warn("commits a person made are not on the rewritten branch", "commits", strings.Join(lost, ", "))
	}
	for _, name := range kept {
		if !slices.Contains(fu.PersonCommits, name) {
			fu.PersonCommits = append(fu.PersonCommits, name)
		}
	}
}
