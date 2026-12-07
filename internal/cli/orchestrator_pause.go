package cli

// The daemon's pause seams (PR4 of docs/model-credentials-routing): what
// `fugaro orchestrator run` hands its tick so that a run which suspended itself
// is started again at its resume time, or ended when the work it paused on has
// already landed.
//
// The decision is internal/orchestrator's (resume.go) and none of it is
// restated here: which node is due, what a status means for it and what a pull
// request state does are that file's rules. What this file answers is the three
// things only a running daemon has — the nodes the credentials service wrote in
// this installation's database, the paused run's own record in this
// installation's bucket, and the state of the pull request that record names,
// read through the same credentials service the merge wait reads (D2439,
// orchestrator_mergeread.go) — and the launch of the run that continues the
// pause.
//
// The launch is `fugaro run`'s own path and not a second one: the paused run's
// stored task is read back with the command's own --retry reader (retrySpec),
// the new run's task is derived from it and stored by the one place any launch
// stores a task (createTask), and the run is started by the command's claim,
// mint and job execution (launchRun). What the resume adds is the two chain
// members task.Validate requires beside `resumes` — the paused run's pull
// request and branch, which the record is the only reader of.

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

// orchestratorPauseReader is the daemon's read of the project's pauses
// (orchestrator.PauseReader), over the database the state node is in and the
// bucket the runs are in.
//
// It is the daemon's own clients and not a second connection: the node under
// runstore.PauseNodeRoot lives in the same Firebase database the state node does
// (PauseNodePath), and the paused run's record is in the bucket the daemon
// already holds open (d.env.bucket).
//
// The pull request's state comes from the merge wait's own reader
// (orchestrator.MergeWaitSeams.Reader), which is nil where this installation has
// no credentials service to read a forge through. A pause whose pull request is
// then never read is resumed — resume.go's own failure direction, and the safe
// one: a resume does the work again, where a pause closed on a merge nobody read
// loses a chain nothing has landed.
type orchestratorPauseReader struct {
	db    *rtdb.Client
	b     *orchestratorRunBucket
	merge orchestrator.MergeWaitReader
	warn  func(string, ...any)
}

// pauseWarn is the one line a reader of a pause writes, over the daemon's own
// warning stream: the listing's readers take a function (pauseFactsFor,
// resumersOf) and the daemon holds an io.Writer, and this is the adapter between
// them and nothing more.
func pauseWarn(w io.Writer) func(string, ...any) {
	if w == nil {
		return func(string, ...any) {}
	}
	return func(format string, a ...any) { fmt.Fprintf(w, format, a...) }
}

var _ orchestrator.PauseReader = (*orchestratorPauseReader)(nil)

// Pauses reads every node under runstore.PauseNodeRoot, with the paused run's
// own record beside it.
//
// The three expensive readings — the chain the run that resumed it belongs to,
// and the pull request's state — are made only for a pause that is otherwise
// due: one whose node is readable and uncancelled, whose resume time has passed
// and whose record really ended `paused`. That is the only set the two facts can
// decide anything about (duePauses), and it is what keeps a tick from listing
// every run of a repository whose pause is not due yet and from asking the
// credentials service about a pull request the pass will not act on.
//
// A node, a record or a chain this read cannot make sense of is not an error of
// the pass: the pause is handed on with what could be read, and duePauses
// refuses it in its own words. Only a read that failed whole — the database, or
// the bucket — is returned: a daemon whose pauses could not be read must not
// carry on as though nothing were paused (resume.go).
func (r *orchestratorPauseReader) Pauses(ctx context.Context) ([]orchestrator.PausedRun, error) {
	var nodes map[string]map[string]json.RawMessage
	found, err := r.db.Get(ctx, runstore.PauseNodeRoot, &nodes)
	if err != nil {
		return nil, fmt.Errorf("reading the project's pauses: %w", err)
	}
	if !found || len(nodes) == 0 {
		return nil, nil
	}
	now := time.Now()
	var out []orchestrator.PausedRun
	for slugKey, runs := range nodes {
		slug, err := budget.Unkey(slugKey)
		if err != nil {
			continue
		}
		for runKey, raw := range runs {
			run, err := budget.Unkey(runKey)
			if err != nil {
				continue
			}
			out = append(out, r.pause(ctx, slug, run, raw, now))
		}
	}
	return out, nil
}

// pause reads one paused run's own record beside the node the service wrote for
// it.
func (r *orchestratorPauseReader) pause(ctx context.Context, slug, run string, raw json.RawMessage, now time.Time) orchestrator.PausedRun {
	p := orchestrator.PausedRun{Slug: slug, Run: run, Node: raw}
	rec, err := r.b.store(slug, run).ReadRecord(ctx)
	if err == nil && rec != nil {
		p.Status = rec.Status
		if rec.PR != nil {
			p.PRNumber = rec.PR.Number
		}
	}
	if !r.due(raw, p.Status, now) {
		return p
	}
	p.ResumedBy = r.resumedBy(ctx, slug, run)
	if p.ResumedBy == "" {
		p.PRState = r.prState(ctx, rec, p.PRNumber)
	}
	return p
}

// due is the cheap half of duePauses's decision, asked here only to decide
// whether the two expensive readings are worth making: the node is one this
// release can read, it is not cancelled, its time has passed, and the run's own
// record ended `paused`. duePauses asks all of it again, and it is the only
// place the answer counts.
func (r *orchestratorPauseReader) due(raw json.RawMessage, status runstore.Status, now time.Time) bool {
	node, err := runstore.ParsePauseNode(raw)
	if err != nil {
		return false
	}
	return status == runstore.StatusPaused && !node.Cancelled && node.ResumeAt <= now.UnixMilli()
}

// resumedBy is the run that has already resumed this pause, empty while nothing
// has: the repository's runs whose own task names the paused run under `resumes`
// (runstore.PauseMemberResumes, R17).
//
// It is the listing's own scan (resumersOf), narrowed to the window a resumer of
// this pause can be in and bounded by pauseResumerScan, so a diagnosis of one
// paused run and a tick of the daemon answer this question the same way. A scan
// that finds nothing — a pause nothing resumed, and one whose resumer is older
// than the window — leaves the pause to be resumed, which is the direction a
// resume that was never launched fails in.
func (r *orchestratorPauseReader) resumedBy(ctx context.Context, slug, run string) string {
	// The lookup is the listing's own over the client this daemon already holds
	// (pauseLookupWith): it reads the same node again for the instant the scan
	// is bounded by, which is one read on a pause that is due and no read at all
	// on one that is not.
	m := resumersOf(ctx, r.b.env.bucket, task.Ref{Slug: slug, RunID: run}, pauseLookupWith(ctx, r.db, r.warn), r.warn)
	return m[pauseRowKey(slug, run)]
}

// prState is the paused run's pull request as the merge wait reads it, empty
// where the record names none, where this installation has no service to read a
// forge through, or where the read failed.
//
// A read that failed is empty and not an error: the pass resumes the pause,
// which is the direction a fact nobody could read fails in, and the read's own
// line is the merge wait's to say once per cause.
func (r *orchestratorPauseReader) prState(ctx context.Context, rec *runstore.Record, number int) orchestrator.MergeState {
	if r.merge == nil || rec == nil || number <= 0 || rec.Repo == "" {
		return ""
	}
	state, err := r.merge.State(ctx, rec.Repo, number)
	if err != nil {
		return ""
	}
	return state
}

// orchestratorPauseLauncher is the daemon's resume (orchestrator.ResumeLauncher):
// the run that continues a paused one, and the end of a chain whose work has
// already landed.
type orchestratorPauseLauncher struct {
	env *cloudEnv
	// identity is the daemon's own identity at the credentials service
	// (orchestratorIdentityToken), which the resume's ask presents: the service
	// grants a slip that names `resumes` to the orchestrator's class and to no
	// other (D3189, identity_ticket.go), so a resume asked for as the operator's
	// own person would be refused by every service this installation runs. Nil
	// where the installation holds no orchestrator block, which is the
	// installation whose launches sign locally and meet no class at all.
	identity func(ctx context.Context, serviceURL string) (string, error)
	warn     io.Writer
	now      func() time.Time
}

var _ orchestrator.ResumeLauncher = (*orchestratorPauseLauncher)(nil)

// Resume starts the run that continues the paused run, and answers its id.
//
// The task is the paused run's own, read back with the command's --retry reader,
// with the three members a resumed run adds: the run id of its own, `resumes`
// naming the paused run, and `previous_run` naming it too (task.Spec.Resumes —
// a resumed run continues the paused run's chain). Its branch and pull request
// are the paused run's, from the paused run's own record: a first launch's task
// carries neither member (the runner discovers the branch it was given and opens
// the pull request), and a task without both is refused by task.Validate.
//
// The task is stored before the launch, because the run reads its own task at
// bootstrap: launchRun starts the execution and writes the launch record, and
// what the runner finds under its own run id is what this launcher wrote here.
func (l *orchestratorPauseLauncher) Resume(ctx context.Context, req orchestrator.ResumeRequest) (string, error) {
	ctx = withoutCheckout(ctx)
	ctx = withServiceReadCache(ctx)
	slug, ts, err := retrySpec(ctx, l.env, req.Slug+"/"+req.Run)
	if err != nil {
		return "", err
	}
	rec, err := runstore.Open(l.env.bucket.Bucket, slug, req.Run).ReadRecord(ctx)
	if err != nil {
		return "", remote(fmt.Errorf("reading runs/%s/%s/result.json: %w", safetext.Field(slug), safetext.Field(req.Run), err))
	}
	if rec == nil || rec.Status != runstore.StatusPaused {
		return "", userErr("run %s/%s is not paused any more, so nothing resumed it", safetext.Field(slug), task.ShortRun(req.Run))
	}
	branch := cmp.Or(rec.Branch, ts.Branch, "fugaro/"+req.Run)
	if rec.PR == nil || rec.PR.Number <= 0 {
		return "", userErr("run %s/%s paused with no pull request, so there is no chain for a resume to continue; the pause is left standing", safetext.Field(slug), task.ShortRun(req.Run))
	}
	runID, err := task.NewRunID(l.now(), rand.Reader)
	if err != nil {
		return "", err
	}
	next := *ts
	next.RunID = runID
	next.Branch = branch
	next.PR = rec.PR.Number
	next.PreviousRun = req.Run
	next.Resumes = req.Run
	if err := createTask(ctx, l.env, runstore.Open(l.env.bucket.Bucket, slug, runID), &next, l.warn); err != nil {
		return "", err
	}
	// The ask is the daemon's own and not the operator's: the class the service
	// grants a resume to is the orchestrator's (D3189), and this one launch
	// presents it while the daemon's ordinary launches — which are a person's —
	// do not.
	//
	// The environment is built field by field rather than copied: a value copy of
	// cloudEnv carries policyReadOnce's mutex and go vet refuses it, and the memo
	// it carries is the one field that must NOT be copied — a resume is admitted
	// against the policy as it stands at its own launch, read once for this launch
	// and kept nowhere (policyReadOnce.read's own rule: one launch, one policy).
	res, err := launchRun(ctx, l.resumeEnv(), slug, &next, l.now())
	if err != nil {
		return "", err
	}
	return res.RunID, nil
}

// resumeEnv is the environment the resumed run is launched on: the daemon's own
// clients and config, with the one launch's own two fields — the identity the
// service admits a resume from, and no attempt it re-issues (a resume continues
// a chain and is not an attempt of any intent this side holds).
//
// It is a new struct per resume and not a value copy, for the two reasons in
// Resume: cloudEnv carries policyReadOnce's mutex, so a copy is a lock copied
// and vet refuses it, and a resume's policy read is its own. Every other field
// is the daemon's, because the bucket, the backend and the config are the
// installation's one of each and not this launch's.
func (l *orchestratorPauseLauncher) resumeEnv() *cloudEnv {
	e := l.env
	return &cloudEnv{
		lc: e.lc, bucket: e.bucket, be: e.be, gcp: e.gcp, records: e.records,
		noBudgetCheck: e.noBudgetCheck, noPersonalToken: e.noPersonalToken,
		runPool: e.runPool, stageAccountNote: e.stageAccountNote,
		launchService: e.launchService, identity: l.identity,
	}
}

// Close ends a paused run whose pull request has merged or closed, with reason
// recording the merge on the chain.
//
// It is the paused run's own record that is rewritten and the service's node
// that is left alone: the node is the credentials service's record of the pause
// (R19) and this side may not write it, while the run's record is where a status
// and a reason live. The status is `cancelled` — the vocabulary's word for a
// chain that is over rather than one that ended doing its work — and the reason
// keeps the sentence resume.go wrote, naming the pull request and what became of
// it.
//
// A run whose record no longer says paused is left as it stands: something else
// has already settled it, and a second writer of a settled chain is what this
// whole path exists to avoid.
func (l *orchestratorPauseLauncher) Close(ctx context.Context, req orchestrator.ResumeRequest, reason string) error {
	s := runstore.Open(l.env.bucket.Bucket, req.Slug, req.Run)
	rec, err := s.ReadRecord(ctx)
	if err != nil {
		return remote(fmt.Errorf("reading runs/%s/%s/result.json: %w", safetext.Field(req.Slug), safetext.Field(req.Run), err))
	}
	if rec == nil || rec.Status != runstore.StatusPaused {
		return nil
	}
	rec.Status = runstore.StatusCancelled
	rec.Reason = reason
	if err := s.WriteRecord(ctx, rec); err != nil {
		return remote(fmt.Errorf("writing runs/%s/%s/result.json: %w", safetext.Field(req.Slug), safetext.Field(req.Run), err))
	}
	return nil
}

// orchestratorPauseSeams is the daemon's two pause seams: the reader of the
// pauses the credentials service recorded, and the launcher that resumes or
// closes one.
//
// The reader is built always, over the daemon's own database and bucket — the
// two clients it holds open for its life — and the merge wait's reader is handed
// to it for the pull request a pause is on, so that this installation reads a
// pull request through the one route it has (D2439) rather than a second one.
//
// The launcher's identity is the daemon's own at that service
// (orchestratorIdentityOf, orchestratorIdentityToken), which is what the service
// admits a resume from (D3189): a daemon that holds no orchestrator block
// presents nothing, and its resume is refused by the service in that service's
// own words rather than quietly asked for as a person. That refusal is the
// direction worth failing in — the pause stays due and the next tick asks again
// — and it names the fix.
func orchestratorPauseSeams(d *orchestratorDaemon, merge orchestrator.MergeWaitSeams) (orchestrator.PauseReader, orchestrator.ResumeLauncher) {
	id := orchestratorIdentityOf(d.lc)
	tok := orchestratorIdentityToken(id)
	var identity func(ctx context.Context, serviceURL string) (string, error)
	if tok != nil {
		identity = func(ctx context.Context, _ string) (string, error) { return tok(ctx) }
	}
	return &orchestratorPauseReader{db: d.db, b: &orchestratorRunBucket{env: d.env}, merge: merge.Reader, warn: pauseWarn(d.warn)},
		&orchestratorPauseLauncher{env: d.env, identity: identity, warn: d.warn, now: func() time.Time { return time.Now() }}
}

// orchestratorRunBucket is the runs bucket a pause read and a resume write go
// through: the daemon's own environment, which holds the bucket open for its
// life.
type orchestratorRunBucket struct{ env *cloudEnv }

// store is one run's objects in that bucket.
func (b *orchestratorRunBucket) store(slug, run string) *runstore.Store {
	return runstore.Open(b.env.bucket.Bucket, slug, run)
}
