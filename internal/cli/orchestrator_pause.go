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
// mint and job execution (launchRun). What the resume adds is the paused run's
// branch and pull request (resumeTask), which the record is the only reader of.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/localcfg"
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
	// pass is what one Pauses call carries between its own calls: the warning
	// sink, deduplicated to one line an installation's cycle, and the count of
	// the bucket's objects the read reached. Pauses sets it before it starts any
	// of its goroutines and those goroutines only read it, so the field itself
	// is written by one goroutine and the count inside it is atomic.
	pass pausePass
}

// pauseReadSlow is how long a read of the whole project's pauses may take
// before the daemon says so: a cycle is meant to take about 30 s, and a pause
// read that eats most of one holds the resume pass, so the runs that suspended
// themselves sit untouched for it. The line names the two figures that say
// where the time went (Pauses).
//
// It is a variable so that a test can pin the line without waiting twenty
// seconds for it; nothing in the daemon writes it.
var pauseReadSlow = 20 * time.Second

// pauseReadConcurrency is how many calls one Pauses read keeps in flight at
// once: the bucket's object reads and the credentials service's pull-request
// reads are one round trip each and independent of one another, and a project
// with dozens of pauses read one after another is the 12 s a due pause cost
// before this bound.
const pauseReadConcurrency = 8

// pauseForgeTimeout bounds one pull-request state read. It is not a decision
// anyone makes on the answer: a read that timed out is the unknown state every
// failed read is (Pauses), so the pause is resumed rather than closed on a
// merge nobody read, and the cycle is never held by one forge that stopped
// answering.
const pauseForgeTimeout = 15 * time.Second

// pausePass is the state one read of the project's pauses carries between its
// calls: where its warnings go, and how many of the bucket's objects it
// reached.
type pausePass struct {
	warn    func(string, ...any)
	objects atomic.Int64
}

// readObject counts one object the read asked the bucket for, an object that
// was not there included: an ask the bucket answered "no" to is a round trip
// all the same, and it is the round trips that a slow pause read is made of.
func (p *pausePass) readObject() { p.objects.Add(1) }

// pauseNodes is every node the service wrote, in a fixed order: the repository
// then the run id. The read fans out and writes each answer back at its own
// index, so the order is the read's own choice and the pause reader's output
// does not depend on map iteration.
func pauseNodes(nodes map[string]map[string]json.RawMessage) []pauseNodeRef {
	var out []pauseNodeRef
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
			out = append(out, pauseNodeRef{slug: slug, run: run, raw: raw})
		}
	}
	slices.SortFunc(out, func(a, b pauseNodeRef) int {
		if c := strings.Compare(a.slug, b.slug); c != 0 {
			return c
		}
		return strings.Compare(a.run, b.run)
	})
	return out
}

// pauseNodeRef is one node under the pause root: the pair its path spells and
// the bytes the service wrote there.
type pauseNodeRef struct {
	slug string
	run  string
	raw  json.RawMessage
}

// pausedOne is one pause as the read has built it so far, with the two facts
// the pull-request read needs and nothing else keeps.
type pausedOne struct {
	p orchestrator.PausedRun
	// repo is the paused run's own record's repository, the half of the pull
	// request the pull-request read is keyed by that the pause itself does not
	// carry; the number is beside it in p.PRNumber (once per distinct pull
	// request below).
	repo string
	// hasRecord is whether the run's own record could be read at all, and due
	// whether this pause is one the two expensive readings are worth making
	// for.
	hasRecord bool
	due       bool
}

// pauseFanOut runs fn(i) for every i under n, at most pauseReadConcurrency of
// them at once. It is a worker pool and not a package: the calls are the same
// two clients the daemon already holds, and a read of 40 pauses must not wait
// on 40 round trips one after another.
func pauseFanOut(n int, fn func(int)) {
	if n <= 0 {
		return
	}
	next := make(chan int)
	var wg sync.WaitGroup
	workers := min(n, pauseReadConcurrency)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				fn(i)
			}
		}()
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
}

// pauseWarnOnce is warnOnce for a read that fans out: the same one line per
// read, with the lock its concurrent callers need (warnOnce's own `said` is a
// plain bool and its callers here are goroutines).
func pauseWarnOnce(warn func(string, ...any)) func(string, ...any) {
	if warn == nil {
		return func(string, ...any) {}
	}
	var mu sync.Mutex
	said := false
	return func(format string, a ...any) {
		mu.Lock()
		defer mu.Unlock()
		if said {
			return
		}
		said = true
		warn(format, a...)
	}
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
// The two expensive readings — the run that has already resumed the pause, and
// the pull request's state — are made only for a pause that is otherwise due:
// one whose node is readable and uncancelled, whose resume time has passed and
// whose record really ended `paused`. That is the only set the two facts can
// decide anything about (duePauses), and it is what keeps a tick from asking the
// credentials service about a pull request the pass will not act on.
//
// The resumer is answered from the pause's own index entry
// (runstore.ResumeIndexEntry), one read of one object name — never a listing of
// the repository and never a scan of the window since the pause's resume
// instant, which is what a due pause cost before the index existed. A pause with
// no entry reads as one nothing has resumed: the launcher settles it once
// (pauseResumer), and writes the entry the next tick reads.
//
// The pull request is read once per distinct pull request of the due pauses that
// nothing has resumed, eight calls in flight at once and fifteen seconds each
// (pauseForgeTimeout): an installation whose pauses are all on one pull request
// pays one read for all of them, and a read that failed or timed out is the
// unknown state a failed read has always been — the pause is resumed, never
// closed on a merge nobody read.
//
// A node, a record or an index entry this read cannot make sense of is not an
// error of the pass: the pause is handed on with what could be read, and
// duePauses refuses it in its own words. Only a read that failed whole — the
// database — is returned: a daemon whose pauses could not be read must not carry
// on as though nothing were paused (resume.go). A bucket read that failed is not
// that: it answers the pause as though the fact it carried were absent, and the
// pass resumes the chain — except for a resumer whose launch could not be read,
// which holds the pause for the tick (resumedBy).
func (r *orchestratorPauseReader) Pauses(ctx context.Context) ([]orchestrator.PausedRun, error) {
	start := time.Now()
	var nodes map[string]map[string]json.RawMessage
	found, err := r.db.Get(ctx, runstore.PauseNodeRoot, &nodes)
	if err != nil {
		return nil, fmt.Errorf("reading the project's pauses: %w", err)
	}
	if !found || len(nodes) == 0 {
		return nil, nil
	}
	// The pass is set before any goroutine starts and only read by them after,
	// so the field itself is one goroutine's write and the count inside it is
	// atomic.
	r.pass = pausePass{warn: pauseWarnOnce(r.warn)}
	refs := pauseNodes(nodes)
	now := time.Now()
	ones := make([]pausedOne, len(refs))
	pauseFanOut(len(ones), func(i int) { ones[i] = r.pause(ctx, refs[i], now) })
	r.readPRStates(ctx, ones)
	out := make([]orchestrator.PausedRun, len(ones))
	for i := range ones {
		out[i] = ones[i].p
	}
	if took := time.Since(start); took > pauseReadSlow {
		r.pass.warn("warning: the project's pauses took %s to read (%d pauses, %d objects); a slow pause read holds the resume pass\n",
			took.Round(time.Second), len(out), r.pass.objects.Load())
	}
	return out, nil
}

// pause reads one paused run's own record beside the node the service wrote for
// it, and — for a pause that is due — the run that has already resumed it.
func (r *orchestratorPauseReader) pause(ctx context.Context, n pauseNodeRef, now time.Time) pausedOne {
	o := pausedOne{p: orchestrator.PausedRun{Slug: n.slug, Run: n.run, Node: n.raw}}
	rec, err := r.b.store(n.slug, n.run).ReadRecord(ctx)
	r.pass.readObject()
	// A record this read could not make sense of is the pause with no status,
	// which duePauses refuses in its own words: the error is not the pass's,
	// and a run of a repository this daemon can see is a fact only its own
	// record carries.
	if err == nil && rec != nil {
		o.hasRecord = true
		o.p.Status = rec.Status
		o.repo = rec.Repo
		if rec.PR != nil {
			o.p.PRNumber = rec.PR.Number
		}
	}
	if !r.due(n.raw, o.p.Status, now) {
		return o
	}
	o.due = true
	o.p.ResumedBy = r.resumedBy(ctx, n.slug, n.run)
	return o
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
// has: the resumer the pause's own index entry names, checked against that run's
// own task (runstore.ResumeIndexEntry, task.Spec.Resumes) and against its having
// started (resumerStarted).
//
// The check is what keeps the index a hint: the entry sits where the
// repository's job account can write, so one that cannot be read, or that names a
// run whose task does not name the pause, answers nothing here. The launcher
// reads both again, starts nothing on either and says why (prepareResume). A run
// that does name the pause and whose launch could not be read is the other way
// round: it may be going, so it is answered as the resumer and the next tick
// reads it again.
func (r *orchestratorPauseReader) resumedBy(ctx context.Context, slug, run string) string {
	e, err := runstore.ReadResumeIndex(ctx, r.b.env.bucket.Bucket, slug, run)
	r.pass.readObject()
	if err != nil || e == nil {
		return ""
	}
	spec, err := r.b.store(slug, e.Resumer).ReadTask(ctx)
	r.pass.readObject()
	if err != nil || spec == nil || spec.RunID != e.Resumer || spec.Resumes != run {
		return ""
	}
	started, err := readResumerStarted(ctx, r.b.store(slug, e.Resumer))
	r.pass.readObject()
	if err != nil {
		r.pass.warn("warning: %s/%s ended paused and whether its resumer (%s) started could not be read (%s); this tick leaves it\n",
			safetext.Field(slug), task.ShortRun(oneLine(run)), task.ShortRun(oneLine(e.Resumer)), safetext.OneLine(err.Error()))
		return e.Resumer
	}
	if !started {
		// The result and the cancel marker were asked for too.
		r.pass.objects.Add(2)
		return ""
	}
	return e.Resumer
}

// readPRStates fills every due pause that nothing has resumed with its pull
// request's state, reading each distinct pull request once (Pauses).
//
// A read that failed or timed out is left empty: the pass resumes the pause,
// which is the direction a fact nobody could read fails in, and the read's own
// line is the merge wait's to say once per cause.
func (r *orchestratorPauseReader) readPRStates(ctx context.Context, ones []pausedOne) {
	if r.merge == nil {
		return
	}
	type prKey struct {
		repo   string
		number int
	}
	index := map[prKey]int{}
	var keys []prKey
	var holders [][]int
	for i := range ones {
		o := &ones[i]
		if !o.due || o.p.ResumedBy != "" || !o.hasRecord || o.p.PRNumber <= 0 || o.repo == "" {
			continue
		}
		k := prKey{repo: o.repo, number: o.p.PRNumber}
		at, ok := index[k]
		if !ok {
			at = len(keys)
			index[k] = at
			keys = append(keys, k)
			holders = append(holders, nil)
		}
		holders[at] = append(holders[at], i)
	}
	states := make([]orchestrator.MergeState, len(keys))
	pauseFanOut(len(keys), func(i int) {
		one, cancel := context.WithTimeout(ctx, pauseForgeTimeout)
		defer cancel()
		state, err := r.merge.State(one, keys[i].repo, keys[i].number)
		if err != nil {
			return
		}
		states[i] = state
	})
	for i, idxs := range holders {
		for _, j := range idxs {
			ones[j].p.PRState = states[i]
		}
	}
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
	// tries paces the pauses that keep failing, and outlives this launcher where
	// one is built per tick. Nil paces nothing.
	tries *resumeTries
}

// resumeTries is what a daemon remembers of the resumes that failed: when each
// may be tried again, and what was last said of it. Every try that is granted
// writes a slip, so one that never works must not go out at every tick.
type resumeTries struct {
	mu     sync.Mutex
	failed map[string]resumeTry
}

type resumeTry struct {
	wait time.Duration
	next time.Time
	said string
}

// The first retry is the next tick's; from the second failure on, the wait
// starts at resumeRetryFirst and doubles up to resumeRetryMax.
const (
	resumeRetryFirst = time.Minute
	resumeRetryMax   = 10 * time.Minute
)

func (t *resumeTries) waits(pause string, now time.Time) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return now.Before(t.failed[pause].next)
}

// note records how one try ended, and answers a failure already said as one the
// pass prints nothing for (orchestrator.ErrPauseLeft).
func (t *resumeTries) note(pause string, now time.Time, err error) error {
	if t == nil || errors.Is(err, orchestrator.ErrPauseLeft) || errors.Is(err, orchestrator.ErrPauseAlreadyResumed) {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err == nil {
		delete(t.failed, pause)
		return nil
	}
	was, again := t.failed[pause]
	try := resumeTry{next: now, said: err.Error()}
	if again {
		try.wait = min(max(2*was.wait, resumeRetryFirst), resumeRetryMax)
		try.next = now.Add(try.wait)
	}
	if t.failed == nil {
		t.failed = map[string]resumeTry{}
	}
	t.failed[pause] = try
	if was.said == try.said {
		return fmt.Errorf("%w: %w", orchestrator.ErrPauseLeft, err)
	}
	return err
}

var _ orchestrator.ResumeLauncher = (*orchestratorPauseLauncher)(nil)

// Resume is one try at resuming a pause, paced and said once (resumeTries).
func (l *orchestratorPauseLauncher) Resume(ctx context.Context, req orchestrator.ResumeRequest) (string, error) {
	pause := req.Slug + "/" + req.Run
	if l.tries.waits(pause, l.now()) {
		return "", orchestrator.ErrPauseLeft
	}
	run, err := l.resume(ctx, req)
	return run, l.tries.note(pause, l.now(), err)
}

// resume starts the run that continues the paused run, and answers its id.
//
// The task is the paused run's own, read back with the command's --retry reader,
// with the members a resumed run adds (prepareResume): the one run id every try
// of this pause has,
// `resumes` and `previous_run` naming the paused run, and its branch and pull
// request from the paused run's own record. A pause with no pull request leaves
// `pr` unset and the run opens it at its first push.
//
// The task is stored before the launch, because the run reads its own task at
// bootstrap: launchRun starts the execution and writes the launch record, and
// what the runner finds under its own run id is what this launcher wrote here.
func (l *orchestratorPauseLauncher) resume(ctx context.Context, req orchestrator.ResumeRequest) (string, error) {
	ctx = withoutCheckout(ctx)
	ctx = withServiceReadCache(ctx)
	base, err := l.env.forLaunch(ctx)
	if err != nil {
		return "", err
	}
	own := *l
	own.env, l = base, &own
	slug, ts, err := retrySpec(ctx, l.env, req.Slug+"/"+req.Run)
	if err != nil {
		return "", resumeTaskErr(err, req.Run)
	}
	// The launch is made as the person the task names, whoever this daemon runs
	// as: it is that person's run (#7364). A copy, as one tick's env serves every
	// resume.
	lc := l.env.lc
	me, _ := lc.Me(ctx)
	if ts.RequestedBy != "" {
		c := *lc
		c.User = ts.RequestedBy
		lc = &c
	} else if lc.User == "" {
		return "", userErr("run %s/%s names nobody who asked for it, so a resume cannot mint its identity; resume it with fugaro resume %s/%s", safetext.Field(slug), task.ShortRun(req.Run), safetext.Field(slug), task.ShortRun(req.Run))
	}
	rec, err := runstore.Open(l.env.bucket.Bucket, slug, req.Run).ReadRecord(ctx)
	if err != nil {
		return "", remote(fmt.Errorf("reading runs/%s/%s/result.json: %w", safetext.Field(slug), safetext.Field(req.Run), err))
	}
	if rec == nil || rec.Status != runstore.StatusPaused {
		return "", userErr("run %s/%s is not paused any more, so nothing resumed it", safetext.Field(slug), task.ShortRun(req.Run))
	}
	var going *launchGoing
	next, started, err := prepareResume(ctx, l.env, slug, req.Run, ts, rec, time.UnixMilli(req.Node.ResumeAt), l.now(), l.warn)
	switch {
	case errors.As(err, &going):
		return "", orchestrator.ErrPauseLeft
	case isLaunchHold(err):
		return "", pauseOnHold(err)
	case err != nil:
		return "", err
	case started:
		return "", orchestrator.ErrPauseAlreadyResumed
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
	env := l.resumeEnv(lc)
	// The workspace grants the token of whoever this machine is logged in as,
	// which is not the token of somebody else's run.
	env.noPersonalToken = env.noPersonalToken || !strings.EqualFold(me, ts.RequestedBy)
	// The service grants no slip on a service account's pause, and refuses a
	// daemon with no identity of its own only after the grant, which has spent the
	// pause by then.
	switch {
	case strings.HasSuffix(req.Node.Launcher, ".gserviceaccount.com"):
		env.noSlip = "a service account's run took the pause"
	case l.identity == nil:
		env.noSlip = "this daemon has no orchestrator identity"
	}
	res, err := launchResume(ctx, env, slug, &next, l.now())
	if errors.As(err, &going) {
		return "", orchestrator.ErrPauseLeft
	}
	if isLaunchHold(err) {
		return "", pauseOnHold(err)
	}
	if err != nil {
		return "", err
	}
	return res.RunID, nil
}

// pauseOnHold leaves the pause with no back-off (resumeTries.note), so that it
// resumes on the first tick after the hold.
func pauseOnHold(err error) error { return fmt.Errorf("%w: %w", orchestrator.ErrPauseLeft, err) }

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
func (l *orchestratorPauseLauncher) resumeEnv(lc *localcfg.Config) *cloudEnv {
	e := l.env
	return &cloudEnv{
		lc: lc, bucket: e.bucket, be: e.be, gcp: e.gcp, records: e.records,
		noBudgetCheck: e.noBudgetCheck, noPersonalToken: e.noPersonalToken,
		runPool: e.runPool, stageAccountNote: e.stageAccountNote,
		launchService: e.launchService, identity: l.identity, ranLocal: e.ranLocal,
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
		&orchestratorPauseLauncher{env: d.env, identity: identity, warn: d.warn, now: func() time.Time { return time.Now() }, tries: &resumeTries{}}
}

// orchestratorRunBucket is the runs bucket a pause read and a resume write go
// through: the daemon's own environment, which holds the bucket open for its
// life.
type orchestratorRunBucket struct{ env *cloudEnv }

// store is one run's objects in that bucket.
func (b *orchestratorRunBucket) store(slug, run string) *runstore.Store {
	return runstore.Open(b.env.bucket.Bucket, slug, run)
}
