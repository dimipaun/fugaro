// The landing step's signed review (D4980): where the gates ask for one, the
// daemon starts a review run of the pull request under an intent of its own,
// waits for it, has its signature verified and asks the gates again.

package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// maxLandReviews is how many reviews of one commit start with no word from a
// person: the first, and one more where it ended without an answer about it.
const maxLandReviews = 2

var (
	// ErrReviewUnread is a review that could not be checked now and may be later.
	ErrReviewUnread = errors.New("orchestrator: the signed review could not be checked")
	// ErrReviewMoved is a genuine review of another commit or another base.
	ErrReviewMoved = errors.New("orchestrator: the signed review is of another commit or base")
)

// ReviewAsk is the one review that counts: made by RunID, on the task of
// TaskDigest, for this pull request at this head and base. Every member is the
// daemon's own or the host's, never a record's.
type ReviewAsk struct {
	Repo, RunID, HeadSHA, Base string
	PR                         int
	TaskDigest                 Digest
}

// landReviews are the item's review intents since the run whose work would land,
// oldest first: one from before it is about work that was replaced.
func landReviews(s State, itemID string) []Intent {
	var out []Intent
	run := IntentAttempt(landRun(s, itemID).ID)
	for _, it := range s.Intents {
		if IntentItem(it.ID) == itemID && it.Kind == IntentReview && IntentAttempt(it.ID) > run {
			out = append(out, it)
		}
	}
	return out
}

// readReview puts the item's newest finished review into f. Its error is why
// that review does not count.
func (c *cycle) readReview(ctx context.Context, w WorkItem, f *LandFacts) error {
	pr := f.Read.PR
	if pr.State != gitprov.PROpen || f.ReadErr != nil {
		return nil
	}
	var it Intent
	for _, r := range landReviews(c.state, w.ID) {
		if r.Outcome == OutcomeSucceeded && r.PR == pr.Number {
			it = r
		}
	}
	if it.ID == "" {
		return nil
	}
	r, err := c.tick.Land.Host.LandReview(ctx, ReviewAsk{Repo: w.Repo, RunID: it.RunID, PR: pr.Number, HeadSHA: pr.HeadSHA, Base: pr.Base, TaskDigest: it.TaskDigest})
	if err != nil {
		return err
	}
	f.Review = &r
	return nil
}

// seekReview answers needs-review: it starts the review, waits for room, or hands
// the item to a person. refused is why the newest finished review does not count.
func (c *cycle) seekReview(ctx context.Context, w WorkItem, f LandFacts, refused error) error {
	toPerson := func(why string) error {
		return c.notLanded(ctx, w, Intent{}, false, f, LandNeedsPerson, why)
	}
	at, _ := ladderCoveredAt(w)
	// A new approval, or an answer, is a person's go for another round.
	var tried []Intent
	for _, it := range landReviews(c.state, w.ID) {
		if it.ApprovalAt.Equal(at) && !c.saidSince(w, it.At) {
			tried = append(tried, it)
		}
	}
	left := runsLeft(c.state, w)
	if n := len(tried); n > 0 {
		last := tried[n-1]
		again := last.Outcome == OutcomeFailed || last.Outcome == OutcomeAbandoned || last.Outcome == OutcomeSucceeded && errors.Is(refused, ErrReviewMoved)
		if !again || n >= maxLandReviews || left == 0 {
			return toPerson(reviewEnded(w, last, refused, left))
		}
	}
	if left == 0 {
		return toPerson("Its approval has no run left for the signed review: approve it again, or merge it by hand.")
	}
	if !c.counts.Room(c.tick.Caps, c.planned) {
		c.noteWait(w, landNote{reason: "its signed review waits for room", held: "a cap on running or started runs", asks: true})
		return nil
	}
	ticket, ok := c.tick.Breakers.Admit(c.tick.Breakers.launchDeps(w.Repo)...)
	if !ok {
		c.rep.Held++
		c.landError(w, ErrHeld)
		return nil
	}
	spec := SpecOf(w)
	spec.Kind, spec.Recipe, spec.PR, spec.Reviews = IntentReview, RecipeReview, f.Read.PR.Number, f.RunID
	attempt := attemptsCommitted(c.state, w.ID) + 1
	starter := Starter{Launcher: c.tick.Launcher, Commit: c.commit, Mint: c.tick.Mint, Claims: c.tick.Claims, Upstream: c.tick.Upstream, ClearSince: c.tick.ClearSince}
	if len(w.Context) > 0 && starter.Upstream != nil {
		pins, _, err := starter.pins(ctx, c.state, w)
		if err != nil {
			ticket.Done(err)
			c.landError(w, fmt.Errorf("its signed review cannot start yet: %w", err))
			return nil
		}
		spec.Context = pins
	}
	next, err := starter.Start(ctx, c.state, Action{Kind: ActionBeside, ItemID: w.ID, IntentID: IntentID(w.ID, attempt), Attempt: attempt,
		Spec: spec, Digest: SpecDigest(w), ApprovalAt: at}, c.now)
	ticket.Done(err)
	if err != nil && !c.fresh {
		return err
	}
	c.state = next
	if _, committed := openIntentOf(next, w.ID); committed {
		c.planned++
		if err == nil {
			c.rep.Carried++
			err = errStarted
		}
		// What failed after the commit is recovery's, under the same run ID.
		c.note(w.ID, err)
		return nil
	}
	var item *ItemRefused
	switch {
	case err == nil:
		// It was refused for good after the commit, which closed its intent.
	case errors.Is(err, ErrFollowUpRefused), errors.As(err, &item):
		return toPerson("Its signed review cannot start: " + reviewCause(err))
	case errors.Is(err, ErrItemClaimed):
		c.landError(w, err)
		return c.skipClaimed(ctx, w.ID, err)
	default:
		c.landError(w, fmt.Errorf("its signed review cannot start yet: %w", err))
	}
	return nil
}

// reviewEnded is what a person reads of a review that settled nothing.
func reviewEnded(w WorkItem, it Intent, refused error, left int) string {
	what := map[Outcome]string{OutcomeFailed: "failed", OutcomeAbandoned: "never started", OutcomeRefused: "was halted", OutcomeCancelled: "was stopped"}[it.Outcome]
	_, cause, _ := strings.Cut(w.Note, reviewNote(it, ""))
	if it.Outcome == OutcomeSucceeded {
		what, cause = "cannot be verified", "it says nothing of this commit"
		if refused != nil {
			cause = reviewCause(refused)
		}
	}
	if cause != "" {
		what += " (" + safetext.Clip(cause, 100) + ")"
	}
	then := "answer to start another"
	if left == 0 {
		then = "approve the item again for another"
	}
	return fmt.Sprintf("Its signed review %s %s: %s, or merge it by hand.", it.RunID, what, then)
}

// reviewNote is the note a review that ended badly leaves on its item.
func reviewNote(it Intent, why string) string { return "review run " + it.RunID + ": " + why }

// reviewCause is an error's own words, without the sentinels callers sort it by.
func reviewCause(err error) string {
	said := err.Error()
	for _, e := range []error{ErrFollowUpRefused, ErrFollowUpBusy, ErrReviewUnread, ErrReviewMoved} {
		said = strings.TrimPrefix(said, e.Error()+": ")
	}
	return safetext.Clip(brief(said), 140)
}
