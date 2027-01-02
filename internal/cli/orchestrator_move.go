package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/dimipaun/fugaro/internal/followup"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// attemptBrief is the item's approved brief (briefFor) with what a picked move
// adds to it, and for a piece of a split its parent's with the piece after it.
// Everything else of the task comes from the spec, so the words of the judge can
// change nothing but this text.
func (l *orchestratorLauncher) attemptBrief(ctx context.Context, spec orchestrator.Spec, s *runstore.Store) (string, error) {
	brief, err := l.briefFor(ctx, spec)
	if err != nil {
		return "", err
	}
	own := brief
	if spec.SplitFrom != "" {
		if own, err = l.parentBrief(ctx, spec); err != nil {
			return "", err
		}
		// In front, where no cut of a long brief reaches it.
		brief, own = own+"\n\n"+followup.PiecePosture+"\n\n"+brief, followup.PieceReviewNote+"\n\n"+own
		l.approved = &own
	}
	with := func(added string) (string, error) {
		if added != "" {
			l.approved = &own
		}
		return brief + added, nil
	}
	f := spec.Findings
	if f.Digest == "" {
		return with(quotedFindings(f))
	}
	// The same run again: its findings are in the task the daemon stored for it,
	// and the approved text in front of them is built anew.
	ts, digest, err := runstore.Open(l.env.bucket.Bucket, s.Slug(), f.Run).ReadTaskDigest(ctx)
	if err != nil && !errors.Is(err, runstore.ErrNotFound) && !errors.Is(err, runstore.ErrCorrupt) {
		return "", remote(err)
	}
	if err == nil && digest == string(f.Digest) {
		if added, ok := strings.CutPrefix(ts.Task, brief); ok {
			return with(added)
		}
	}
	return "", &orchestrator.ItemRefused{Err: userErr("the task of run %s is gone or was changed, so it cannot be run again", task.ShortRun(f.Run))}
}

// parentBrief is the approved brief of the task spec's item is a piece of. What is
// wrong with it is refused for the piece, and written to neither item.
func (l *orchestratorLauncher) parentBrief(ctx context.Context, spec orchestrator.Spec) (string, error) {
	if spec.Parent == nil {
		return "", followUpRefused(fmt.Errorf("the task %s it is a piece of is gone", oneLine(spec.SplitFrom)))
	}
	reader := *l
	// As for a follow-up, briefFor then refuses and writes no item.
	reader.chain = &prChain{}
	return reader.briefFor(ctx, *spec.Parent)
}

// quotedFindings is f as a block to put after a brief, and "" where it says
// nothing. Every line of it starts with the quote mark, so none can pass for a
// heading, a "# Task:" line or Fugaro's own words.
func quotedFindings(f orchestrator.MoveFindings) string {
	var b strings.Builder
	n := 0
	for _, issue := range f.BlockingIssues[:min(len(f.BlockingIssues), runstore.MaxMoveLines)] {
		if q := orchestrator.Quoted(issue, runstore.MaxMoveLine); q != "" {
			if n++; n == 1 {
				b.WriteString("\n\nFindings that block it:\n")
			}
			fmt.Fprintf(&b, "\nFinding %d:\n%s", n, q)
		}
	}
	if q := orchestrator.Quoted(f.LastFailure, runstore.MaxMoveFailure); q != "" {
		b.WriteString("\n\nHow the last run failed:\n\n" + q)
	}
	if b.Len() == 0 {
		return ""
	}
	return "\n\n" + followup.MoveFindingsPosture + strings.TrimRight(b.String(), "\n") + "\n"
}
