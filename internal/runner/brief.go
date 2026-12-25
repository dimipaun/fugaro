package runner

import (
	"context"
	"strings"

	"github.com/dimipaun/fugaro/internal/gitprov"
)

// The task brief is a comment on the run's pull request, so the description
// stays short (docs/pr-description). It is a copy: a brief that cannot be
// posted is a warning, never a failed run.

const (
	// The footer sits above the brief: an unclosed code fence in the brief
	// would swallow anything after it.
	briefHead = "### Task brief\n\n" +
		"_A copy. The run's task in the runs bucket is the original; editing this changes nothing._\n\n"
	briefCutNote = "\n\n*(Cut by Fugaro: the brief is longer than a comment allows.)*"
)

// briefComment is the comment that carries the run's task under runID's
// marker, or "" when the task leaves nothing to show.
func (r *run) briefComment(runID string) string {
	// Markers go first, since taking one out can join the text around it into
	// a secret, and the cut comes last, so it never leaves half of one.
	brief := strings.TrimSpace(r.redact(gitprov.StripMarkers(r.spec.Task)))
	if brief == "" {
		return ""
	}
	brief = strings.ReplaceAll(brief, "@", "@\u200b") // a mention must not notify anyone
	tail := "\n\n" + gitprov.BriefMarker(runID) + "\n"
	if room := r.statusOptions().Limit - len(briefHead) - len(tail); len(brief) > room {
		brief = strings.ToValidUTF8(brief[:room-len(briefCutNote)], "") + briefCutNote
	}
	return briefHead + brief + tail
}

// postBrief puts the run's task on pr as a comment, once: a later call, and a
// retried execution where the host can tell Fugaro's comments apart, finds the
// one already there.
func (r *run) postBrief(ctx context.Context, pr gitprov.PR) {
	if r.shadow || r.pr.briefDone {
		return
	}
	body := r.briefComment(r.rec.RunID)
	if body == "" {
		return
	}
	url, found, sure := r.findBrief(ctx, pr)
	if !found {
		// follow.pr is the pull request as bootstrap read it, so a resume that
		// opened its own has none there.
		if !sure && r.spec.Resumes != "" && r.follow != nil && r.follow.pr.Number != 0 {
			r.d.Log.Warn("cannot tell whether the paused run posted the task brief; not posting it again", "pr", pr.Number)
			return
		}
		cctx, cancel := context.WithTimeout(ctx, statusCallTimeout)
		err := r.provider.Comment(cctx, pr, body)
		cancel()
		if err != nil {
			r.d.Log.Warn("posting the task brief failed", "pr", pr.Number, "err", r.redact(err.Error()))
			return
		}
		url, _, _ = r.findBrief(ctx, pr)
	}
	r.pr.briefDone, r.pr.briefURL = true, url
}

// findBrief looks for the run's brief among Fugaro's own comments on pr. Its
// text must be the brief's own, since the run's agent may be able to comment
// as Fugaro. sure is false when a brief that was not found may still be there.
func (r *run) findBrief(ctx context.Context, pr gitprov.PR) (url string, found, sure bool) {
	cctx, cancel := context.WithTimeout(ctx, statusCallTimeout)
	defer cancel()
	all, err := r.provider.Comments(cctx, pr.Number)
	if err != nil {
		r.d.Log.Warn("listing the pull request's comments for the task brief failed", "pr", pr.Number, "err", r.redact(err.Error()))
		return "", false, false
	}
	norm := func(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }
	sure = true
	for _, c := range all {
		sure = sure && c.SelfKnown
		id, ok := gitprov.BriefRun(c.Body)
		// A resume carries its paused run's task, so that run's brief is its own.
		if !c.Self || !ok || (id != r.rec.RunID && r.spec.Resumes == "") {
			continue
		}
		if norm(c.Body) == norm(r.briefComment(id)) {
			return c.URL, true, true
		}
	}
	return "", false, sure
}
