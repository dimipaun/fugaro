package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// NextMoveSchema is passed to claude --json-schema when the judge is asked for
// the next move: schemas/next-move.schema.json's answer without its if/then,
// which Anthropic's structured output does not carry. The prompt states that
// rule, and runstore.DecodeMove holds the answer to it.
const NextMoveSchema = `{"type":"object","additionalProperties":false,"required":["version","move","reason"],"properties":{` +
	`"version":{"const":1},"move":{"enum":["land","rework","restart","split","ask_person","rebase","retry"]},"engine":{"enum":["same","higher"]},` +
	`"reason":{"type":"string","minLength":1,"maxLength":200,"pattern":"^[^\\r\\n]+$"},` +
	`"blocking_issues":{"type":"array","maxItems":32,"items":` + nextMoveLine + `},"follow_ups":{"type":"array","maxItems":32,"items":` + nextMoveLine + `},` +
	`"pieces":{"type":"array","maxItems":5,"items":{"type":"object","additionalProperties":false,"required":["title","brief"],"properties":{` +
	`"title":{"type":"string","minLength":1,"maxLength":200,"pattern":"^[^\\r\\n]+$"},"brief":{"type":"string","minLength":1,"maxLength":2000}}}}}}`

const nextMoveLine = `{"type":"string","minLength":1,"maxLength":500,"pattern":"^[^\\r\\n]+$"}`

// nextMoveKind marks the signed answer. The service signs a digest and not what
// it is of, so this is what keeps a review or a merge verdict from reading as one.
const nextMoveKind = "next_move_answer"

// isNextMoveBrief reports whether a judge's brief asks for the next move. A
// merge judge's carries no kind, and a release that knows only that one refuses
// the member.
func isNextMoveBrief(data []byte) bool {
	var d struct {
		Kind string `json:"kind"`
	}
	return json.Unmarshal(data, &d) == nil && d.Kind == runstore.MoveBriefKind
}

// decodeNextMoveBrief skips a member it does not know: the daemon that wrote it
// may be newer than this job image.
func decodeNextMoveBrief(data []byte) (runstore.MoveBrief, error) {
	var b runstore.MoveBrief
	if err := json.Unmarshal(data, &b); err != nil {
		return b, fmt.Errorf("the next-move brief cannot be read: %w", err)
	}
	switch {
	case b.Version != runstore.MoveVersion:
		return b, fmt.Errorf("the next-move brief is version %d, and this release reads %d", b.Version, runstore.MoveVersion)
	case len(b.Offered) == 0:
		return b, errors.New("the next-move brief offers no move")
	case b.Facts.PR <= 0 || !reviewHeadPattern.MatchString(b.Facts.Head):
		return b, errors.New("the next-move brief names no pull request and commit")
	}
	return b, nil
}

// nextMove asks the judge for an item's next move. Unlike the merge judge, an
// answer it cannot accept fails the run: there is no default move.
func (r *run) nextMove(ctx context.Context, data []byte) (error, failure.Class) {
	brief, err := decodeNextMoveBrief(data)
	if err != nil {
		return err, failure.ConfigInvalid
	}
	if err := r.briefNamesTask(brief.Facts.PR); err != nil {
		return err, failure.ConfigInvalid
	}
	// Asked before the stage: an answer nobody can sign is paid for and lost.
	signer, err := r.nextMoveSigner()
	if err != nil {
		return fmt.Errorf("the judge's answer could not be signed, so it was not asked: %w", err), failure.InfraError
	}
	res, err, class := r.judgeStage(ctx, NextMovePrompt(brief), NextMoveSchema)
	if err != nil {
		return err, class
	}
	model := r.stageModel(stageMergeJudge)
	answer, raw, err := readMoveAnswer(res.Structured, brief, r.redact)
	if err != nil {
		r.rec.NextMove = &runstore.NextMove{Model: model, Unreadable: true}
		return err, failure.ReviewUnread
	}
	if err := r.signNextMove(ctx, signer, raw, brief, sha256Hex(string(data))); err != nil {
		return fmt.Errorf("the judge's answer could not be signed, so there is none: %w", err), failure.InfraError
	}
	r.rec.NextMove = &runstore.NextMove{Answer: &answer, Model: model}
	return nil, ""
}

// readMoveAnswer is the judge's answer, redacted, and the bytes to sign. It is
// decoded again after the redaction, so what is signed is what the daemon's own
// DecodeMove accepts.
func readMoveAnswer(data []byte, b runstore.MoveBrief, redact func(string) string) (runstore.MoveAnswer, []byte, error) {
	a, err := runstore.DecodeMove(data, b)
	if err != nil {
		return a, nil, err
	}
	line := func(s string, n int) string { return safetext.Clip(redact(s), n) }
	lines := func(in []string) (out []string) {
		for _, s := range in {
			out = append(out, line(s, runstore.MaxMoveLine))
		}
		return out
	}
	// A literal: only recordend.go may assign a Reason (the class census test).
	clean := runstore.MoveAnswer{
		Version: a.Version, Move: a.Move, Engine: a.Engine, Reason: line(a.Reason, runstore.MaxTriageLine),
		BlockingIssues: lines(a.BlockingIssues), FollowUps: lines(a.FollowUps),
	}
	for _, p := range a.Pieces {
		clean.Pieces = append(clean.Pieces, runstore.MovePiece{
			Title: line(p.Title, runstore.MaxMoveTitle), Brief: line(p.Brief, runstore.MaxMovePieceBrief),
		})
	}
	raw, err := plainJSON(clean)
	if err != nil {
		return runstore.MoveAnswer{}, nil, err
	}
	clean, err = runstore.DecodeMove(raw, b)
	return clean, raw, err
}

// plainJSON is v without HTML escapes, which could take an answer at its size
// limit over it.
func plainJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return bytes.TrimSpace(b.Bytes()), err
}

// nextMoveDocument is merge-judge/move.json: the answer and what it is about.
// The service's signature covers its exact bytes.
type nextMoveDocument struct {
	Kind        string          `json:"kind"`
	Version     int             `json:"version"`
	Run         string          `json:"run"`
	Repository  string          `json:"repository"`
	PR          int             `json:"pr"`
	Head        string          `json:"head"`
	BriefDigest string          `json:"brief_sha256"`
	Answer      json.RawMessage `json:"answer"`
}

// nextMoveSigner is the run's signer, or why the service would sign no answer of
// this run: it signs only for a task that names a pull request, and the signature
// kept also covers the task the identity names.
func (r *run) nextMoveSigner() (ReviewSigner, error) {
	signer, err := r.reviewSigner()
	switch {
	case err != nil:
		return nil, err
	case len(r.spec.ReviewPRs) == 0:
		return nil, fmt.Errorf("%w: the task names no pull request", ErrReviewSignature)
	case r.claimedTask == "":
		return nil, fmt.Errorf("%w: this run's identity does not say which task it was launched with", ErrReviewSignature)
	}
	return signer, nil
}

// signNextMove writes the answer and its signature under the run's own prefix.
// The signature stored is the one that also covers the run's task, so that it
// also says which judge was launched; a run that can get none has no answer.
func (r *run) signNextMove(ctx context.Context, signer ReviewSigner, answer []byte, b runstore.MoveBrief, briefDigest string) error {
	data, err := plainJSON(nextMoveDocument{
		Kind: nextMoveKind, Version: runstore.MoveVersion,
		Run: r.rec.RunID, Repository: r.d.Store.Slug(), PR: b.Facts.PR, Head: b.Facts.Head,
		BriefDigest: briefDigest, Answer: answer,
	})
	if err != nil {
		return err
	}
	sig, err := signer.Sign(ctx, sha256Hex(string(data)))
	if err != nil {
		return err
	}
	if !reviewSignatureRE.MatchString(sig.Task) {
		return fmt.Errorf("%w: the service did not say which task this run was launched with", ErrReviewSignature)
	}
	if err := r.d.Store.PutFile(ctx, runstore.NextMoveAnswerName, data, "application/json"); err != nil {
		return err
	}
	return r.d.Store.PutFile(ctx, runstore.NextMoveSignName, []byte(sig.Task+"\n"), "text/plain")
}

// VerifyNextMove reads a judge run's signed answer to brief, the exact bytes
// the daemon left for that run; want.ReviewRun is the judge run. v asks about
// the task too (ServiceVerifier.TaskDigest, the task the daemon wrote): the
// stored signature does not hold without it. A caller that gets an error has no
// move, and one matching ErrReviewVerifyUnavailable may pass on a later try.
func VerifyNextMove(ctx context.Context, data []byte, signature string, brief []byte, want ReviewExpectation, v SignatureVerifier) (runstore.MoveAnswer, error) {
	refuse := func(format string, args ...any) (runstore.MoveAnswer, error) {
		return runstore.MoveAnswer{}, fmt.Errorf("the judge's next move: "+format, args...)
	}
	signature = strings.TrimSpace(signature)
	if signature == "" || v == nil {
		return refuse("%w: there is no signature, or nothing to verify it with", ErrReviewSignature)
	}
	if err := checkReviewArtifactSize(data); err != nil {
		return refuse("%w", err)
	}
	if err := v.Verify(ctx, sha256Hex(string(data)), signature); err != nil {
		return refuse("%w", err)
	}
	// Lenient on unknown keys: a newer job image writes this for an older reader.
	var d nextMoveDocument
	if err := json.Unmarshal(data, &d); err != nil {
		return refuse("%w", err)
	}
	if err := runstore.ExactKeys(data); err != nil {
		return refuse("%w", err)
	}
	if d.Kind != nextMoveKind || d.Version != runstore.MoveVersion {
		return refuse("it is %q version %d, not %q version %d", d.Kind, d.Version, nextMoveKind, runstore.MoveVersion)
	}
	if d.Run != want.ReviewRun || d.Repository != want.Repository || d.PR != want.PR || d.Head != want.HeadSHA {
		return refuse("it is for another run, repository, pull request or head")
	}
	if d.BriefDigest != sha256Hex(string(brief)) {
		return refuse("it answers another brief")
	}
	b, err := decodeNextMoveBrief(brief)
	if err != nil {
		return refuse("%w", err)
	}
	return runstore.DecodeMove(d.Answer, b)
}
