package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// moveJudgeText is what the task of a next-move judge says. It names the brief,
// which another run of the repository could rewrite, so that the digest of the
// task covers the brief too.
func moveJudgeText(pr int, head string, brief []byte) string {
	return fmt.Sprintf("Pick the next move for pull request #%d at %s, from the brief %s.", pr, head, task.Digest(brief))
}

// LandJudged is orchestrator.LandHost's: the `land` of the judge run ask names,
// once its signature, its task, its brief and its base are shown to be the
// daemon's own.
func (l *orchestratorLand) LandJudged(ctx context.Context, ask orchestrator.ReviewAsk) (orchestrator.LandJudged, error) {
	var none orchestrator.LandJudged
	unread := func(err error) (orchestrator.LandJudged, error) {
		return none, fmt.Errorf("%w: %w", orchestrator.ErrJudgeUnread, err)
	}
	if ask.RunID == "" || ask.PR <= 0 || ask.HeadSHA == "" || ask.Base == "" || !token.ValidTaskDigest(string(ask.TaskDigest)) {
		return none, errors.New("the daemon's record of the judge run is not complete")
	}
	idToken := orchestratorIdentityToken(l.identity)
	if idToken == nil {
		return none, errors.New("this installation gives the daemon no identity at a credentials service")
	}
	slug, err := l.slugOf(ctx, ask.Repo)
	if err != nil {
		return unread(err)
	}
	store := runstore.Open(l.bucket, slug, ask.RunID)
	lasting := func(err error) bool {
		return errors.Is(err, runstore.ErrNotFound) || errors.Is(err, runstore.ErrCorrupt) || errors.Is(err, runstore.ErrTooLarge)
	}
	ts, digest, err := store.ReadTaskDigest(ctx)
	if err != nil && !lasting(err) {
		return unread(err)
	}
	if err != nil || digest != string(ask.TaskDigest) {
		return none, errors.New("the judge's task is gone or was changed")
	}
	files := map[string][]byte{runstore.MergeJudgeInputName: nil, runstore.NextMoveAnswerName: nil, runstore.NextMoveSignName: nil}
	for name := range files {
		data, err := store.ReadFile(ctx, name)
		if err != nil && !lasting(err) {
			return unread(err)
		}
		if err != nil {
			return none, fmt.Errorf("%s of the judge run: %w", name, err)
		}
		files[name] = data
	}
	brief := files[runstore.MergeJudgeInputName]
	if !strings.Contains(ts.Task, moveJudgeText(ask.PR, ask.HeadSHA, brief)) {
		return none, errors.New("the judge's brief was changed")
	}
	// The sign route signs under this account whatever the task names.
	account, err := reviewKeyAccount(ctx, l.lc)
	if err != nil {
		return unread(err)
	}
	answer, err := runner.VerifyNextMove(ctx, files[runstore.NextMoveAnswerName], string(bytes.TrimSpace(files[runstore.NextMoveSignName])), brief,
		runner.ReviewExpectation{ReviewRun: ask.RunID, Repository: slug, PR: ask.PR, HeadSHA: ask.HeadSHA},
		runner.ServiceVerifier{URL: l.identity.url, IDToken: idToken, Account: account, Run: ask.RunID, Repository: slug, TaskDigest: string(ask.TaskDigest)})
	if errors.Is(err, runner.ErrReviewVerifyUnavailable) {
		return unread(err)
	}
	if err != nil {
		return none, err
	}
	var asked runstore.MoveBrief
	if err := json.Unmarshal(brief, &asked); err != nil {
		return none, err
	}
	switch {
	case answer.Move != runstore.MoveLand:
		return none, fmt.Errorf("the judge picked %s", answer.Move)
	case asked.Facts.Base != ask.Base:
		return none, errors.New("the judge was asked about another base")
	}
	return orchestrator.LandJudged{RunID: ask.RunID, HeadSHA: ask.HeadSHA, Base: ask.Base, FollowUps: answer.FollowUps}, nil
}

// SetDraft is orchestrator.LandHost's. On Bitbucket the credentials service
// writes: the daemon holds no token that may.
func (l *orchestratorLand) SetDraft(ctx context.Context, m orchestrator.LandMerge, draft bool) error {
	if l.env.repoProvider(m.Repo, nil) == gitprov.KindBitbucket {
		service, call := l.bitbucket(m)
		err := service.SetDraft(ctx, call, draft)
		var a *httpjson.ServiceAnswer
		if errors.As(err, &a) {
			switch a.Reason {
			case bitbucket.MergeHeadMoved:
				return fmt.Errorf("%w: %w", gitprov.ErrHeadMoved, err)
			case bitbucket.MergeNotOpen:
				return fmt.Errorf("%w: %w", gitprov.ErrPRNotOpen, err)
			}
		}
		return landMergeError(err)
	}
	prov, err := l.provider(ctx, m.Repo)
	if err != nil {
		return err
	}
	if !draft {
		return landMergeError(prov.MarkReady(ctx, m.Number, m.HeadSHA))
	}
	marker, ok := prov.(gitprov.DraftMarker)
	if !ok {
		return errors.New("Fugaro cannot make a pull request a draft on this host")
	}
	return landMergeError(marker.MarkDraft(ctx, m.Number, m.HeadSHA))
}
