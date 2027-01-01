package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/cache"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/lock"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/procgroup"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/srctree"
	"github.com/dimipaun/fugaro/internal/testreg"
	"github.com/dimipaun/fugaro/internal/verify"
)

// ToolchainHash exposes toolchainHash to the runner_test package.
var ToolchainHash = toolchainHash

// LateRunReads exposes lateRunReads to the runner_test package.
const LateRunReads = lateRunReads

// VerifyPart exposes verifyPart to the runner_test package.
var VerifyPart = verifyPart

// MiseFailureLine exposes miseFailureLine to the runner_test package.
var MiseFailureLine = miseFailureLine

// SetRestoreBound makes cache restore time out after d for the rest of t.
func SetRestoreBound(t *testing.T, d time.Duration) {
	prev := restoreBound
	restoreBound = func(time.Duration) time.Duration { return d }
	t.Cleanup(func() { restoreBound = prev })
}

// SetSlowRestore makes the first cache restore of t block until its
// context ends, as a slow archive would; later restores run normally.
func SetSlowRestore(t *testing.T) {
	prev := restoreCache
	first := true
	restoreCache = func(ctx context.Context, s *cache.Store, key string, roots []cache.Root) (bool, error) {
		if first {
			first = false
			<-ctx.Done()
			return false, fmt.Errorf("restoring %s: %w", key, ctx.Err())
		}
		return prev(ctx, s, key, roots)
	}
	t.Cleanup(func() { restoreCache = prev })
}

// CountRestoreCacheCalls makes every cache restore for the rest of t
// increment the returned counter before running as usual, so a test can
// assert restoreCaches never even attempted one (review mode, lockcache.go).
func CountRestoreCacheCalls(t *testing.T) *int {
	prev := restoreCache
	n := 0
	restoreCache = func(ctx context.Context, s *cache.Store, key string, roots []cache.Root) (bool, error) {
		n++
		return prev(ctx, s, key, roots)
	}
	t.Cleanup(func() { restoreCache = prev })
	return &n
}

// CountRestoreNewestCalls makes every fallback restore for the rest of t
// increment the returned counter before running as usual.
func CountRestoreNewestCalls(t *testing.T) *int {
	prev := restoreNewestCache
	n := 0
	restoreNewestCache = func(ctx context.Context, s *cache.Store, roots []cache.Root) (string, bool, error) {
		n++
		return prev(ctx, s, roots)
	}
	t.Cleanup(func() { restoreNewestCache = prev })
	return &n
}

// SetCreateRecord replaces the runner's create-if-absent record write for
// the rest of t.
func SetCreateRecord(t *testing.T, f func(s *runstore.Store, ctx context.Context, rec *runstore.Record) error) {
	prev := createRecord
	createRecord = f
	t.Cleanup(func() { createRecord = prev })
}

// SetWriteRecord replaces the runner's record overwrite for the rest of t.
func SetWriteRecord(t *testing.T, f func(s *runstore.Store, ctx context.Context, rec *runstore.Record) error) {
	prev := writeRecord
	writeRecord = f
	t.Cleanup(func() { writeRecord = prev })
}

// WatchPushLimits reports whether every push so far ran under one shared history
// limit, and that there was one.
func WatchPushLimits(t *testing.T) func() bool {
	pushes, shared := 0, 0
	SetWriteRecord(t, func(s *runstore.Store, ctx context.Context, rec *runstore.Record) error {
		if rec.PushingHead != "" { // the save before a push, on a context made from the push's
			pushes++
			if gitops.ShareHistoryLimit(ctx) == ctx {
				shared++
			}
		}
		return s.WriteRecord(ctx, rec)
	})
	return func() bool { return pushes > 0 && pushes == shared }
}

// SetLockRelease replaces the branch lock's release for the rest of t.
func SetLockRelease(t *testing.T, f func(l *lock.Lock, ctx context.Context) error) {
	prev := releaseBranchLock
	releaseBranchLock = f
	t.Cleanup(func() { releaseBranchLock = prev })
}

// SetMarkLockReleasing replaces the branch lock's self-release marking
// for the rest of t.
func SetMarkLockReleasing(t *testing.T, f func(l *lock.Lock, ctx context.Context, now time.Time) error) {
	prev := markLockReleasing
	markLockReleasing = f
	t.Cleanup(func() { markLockReleasing = prev })
}

// RecordWriteTimeout exposes recordWriteTimeout.
const RecordWriteTimeout = recordWriteTimeout

// PRAttempts exposes prAttempts: how many times one open of the pull request
// tries before it gives up.
const PRAttempts = prAttempts

// MaxCredentialResumes exposes maxCredentialResumes.
const MaxCredentialResumes = maxCredentialResumes

// SlipClaimAttempts is the bound on one claim's attempts: the first call and
// the retries slipRetryDelays names (identity_claim.go's claimRetryCall, which
// the slip's own retry shares the shape of). A test asserts the service sees no
// more than this, so an unbounded retry is visible.
var SlipClaimAttempts = len(slipRetryDelays) + 1

// CredentialsServiceURLEnv and MetadataHostEnv are where a cascade run reads
// its upstream from, exposed so a runner_test run can be pointed at a
// stand-in the same way a job is pointed at the real service.
const (
	CredentialsServiceURLEnv = credentialsServiceURLEnv
	MetadataHostEnv          = metadataHostEnv
)

// RunHandle reaches a run's halt and cancel hooks from a test's agent.
type RunHandle struct{ r *run }

// OnRun makes every Run of t hand its run to f as it starts.
func OnRun(t *testing.T, f func(*RunHandle)) {
	prev := onNewRun
	onNewRun = func(r *run) { f(&RunHandle{r}) }
	t.Cleanup(func() { onNewRun = prev })
}

// SetDeferred plants the record's deferred block — the findings whose
// deferral took effect, which the pull request's status section and the report
// list. T-TR7b (a round's verdicts) and T-TR8 (the cap's leftovers) are the
// writers of that field in a run, and both land after T-TR9, so a test of what
// those two renderers say about a deferral puts one on the run's own record
// here. It is written on r.rec and not on a copy, so finalize renders the
// record the run has been carrying.
func (h *RunHandle) SetDeferred(df *runstore.DeferredFindings) {
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	h.r.rec.Deferred = df
}

// SetHaltGrace shortens how long a halted stage's agent gets to exit by itself.
func SetHaltGrace(t *testing.T, d time.Duration) {
	prev := haltGrace
	haltGrace = d
	t.Cleanup(func() { haltGrace = prev })
}

// SetStrictHaltCheck makes finalize panic when a halt and a cancel are both recorded.
func SetStrictHaltCheck(t *testing.T) {
	prev := strictHaltCheck
	strictHaltCheck = true
	t.Cleanup(func() { strictHaltCheck = prev })
}

// SetCredsWait replaces the sleep a credential wait takes (C1.17) for the
// rest of t: a real wait is the reset the service named, minutes or hours
// away, so a test either returns at once or holds the wait itself.
func SetCredsWait(t *testing.T, f func(ctx context.Context, d time.Duration) error) {
	prev := credsWait
	credsWait = f
	t.Cleanup(func() { credsWait = prev })
}

// FollowExhaustedAnswer drives the runner's own reaction to an exhausted answer
// for a named stage (creds_wait.go, R18/R19), which the R18 fallback needs: the
// only stage an agent runs that a resumed run cannot enter is the artifact plan
// stage, and no fixture in this package drives one, so a case reaches the arm
// here rather than through a run. The caller supplies the answer's action and
// instants as the gateway would have read them from the service's own body.
func (h *RunHandle) FollowExhaustedAnswer(ctx context.Context, stage, session string, until, resumeAt time.Time, action runstore.PauseAction) error {
	return h.r.followExhaustedAnswer(ctx, stage, session, exhaustedError{Until: until, Action: action, ResumeAt: resumeAt})
}

// SetSuspend replaces the pause seam (suspend.go's Suspend) for the rest of t,
// so a case that drives followExhaustedAnswer without a run that can really
// pause reads which stage the pause was taken in and asserts nothing about the
// pause's own writes.
func SetSuspend(t *testing.T, f func(ctx context.Context, stage, session string, until, resumeAt time.Time) error) {
	prev := Suspend
	Suspend = func(ctx context.Context, _ *run, stage, session string, ex exhaustedError) error {
		return f(ctx, stage, session, ex.Until, ex.ResumeAt)
	}
	t.Cleanup(func() { Suspend = prev })
}

// NoteExhausted is the credential service's typed `exhausted_until` answer
// (C1.10) as C1.15's upstream delivers it, with no action on it: it ends the
// stage in flight, and stage then waits for the reset and resumes the stage's
// session. An answer carrying an action goes through ServiceAnswer, the way a
// real one does.
func (h *RunHandle) NoteExhausted(reset time.Time) {
	h.r.noteExhausted(credsvc.ExhaustedUntil{ResetAt: reset}, "", time.Time{}, "")
}

// NoteUnreachable is a call that could not reach the credentials service
// (D2983) as the gateway's own answer delivers it: it ends the stage in flight,
// and stage then waits for the bound the answer names and resumes the stage's
// session. retryAt is when the gateway stops waiting (its own bound measured
// from the first call that could not reach the service), and service is which
// service it was, as the gateway names it.
func (h *RunHandle) NoteUnreachable(retryAt time.Time, service string) {
	h.r.noteUnreachable(gateway.Unreachable{RetryAt: retryAt, Service: service})
}

// ServiceAnswer is the same answer arriving the way it does in a real run:
// internal/gateway parses the credentials service's answer out of its wire
// body and hands it to the run through the upstream's OnServiceAnswer hook
// (C1.15), which is this function. A test that calls it therefore drives the
// run through the wired path and not around it, without standing up the
// service a whole cascade run needs to start (C1.19's own tests do, against
// a stand-in: TestServiceAnswerReachesTheRunsWait and the record's tests in
// gateway_service_internal_test.go).
func (h *RunHandle) ServiceAnswer(a gateway.ServiceAnswer) { h.r.serviceAnswer(a) }

func (h *RunHandle) HaltNow(hl runstore.Halt) bool { return h.r.haltNow(hl) }

// StopForDocker is a served verify whose test failed for want of Docker, as
// verifyServer.serve reports it: the harness's stages have no fence, so none
// of them is served one.
func (h *RunHandle) StopForDocker(test string) bool {
	return h.r.stopForDocker(verify.Record{Kind: verify.KindTest, NoDocker: &test})
}

// ServeVerify serves the stage's verifies as a fenced stage's are, with a freeze
// that holds nothing: the harness's stages have no fence (serveVerify).
func (h *RunHandle) ServeVerify(ctx context.Context, req *agent.Request) (stop func()) {
	h.r.freezeFn = func(int) (func() error, error) { return func() error { return nil }, nil }
	stop = h.r.startVerifyServer(ctx, req)
	req.OnStart(1)
	return stop
}

// SpendBudget leaves the run its finalize reserve alone.
func (h *RunHandle) SpendBudget() { h.r.budget.Start = h.r.budget.Start.Add(-h.r.budget.Total) }

func (h *RunHandle) GovernanceHalt(ctx context.Context, reason runstore.HaltReason, detail string) bool {
	return h.r.governanceHalt(ctx, reason, detail)
}

func (h *RunHandle) CancelHaltedStage(hl runstore.Halt) { h.r.cancelHaltedStage(hl) }
func (h *RunHandle) MarkCancelled() bool                { return h.r.markCancelled() }
func (h *RunHandle) Stage() string                      { return h.r.rec.Stage }
func (h *RunHandle) IsCancelled() bool                  { return h.r.isCancelled() }

// Budget is the run's own time budget as bootstrap built it, read once the run
// is over: what the run really holds, so a case about R20's baseline asks this
// and not a copy of the reader's own arithmetic.
func (h *RunHandle) Budget() Budget { return h.r.budget }

// Halted reports whether a halt has been recorded yet, which marks the instant
// a governance halt's own stop of the stage's checkpointer begins to wait.
func (h *RunHandle) Halted() bool { return h.r.haltValue() != nil }

// StageCkptStopRegistered reports whether the running stage's checkpointer stop
// is registered: what a mid-stage halt reads before it stops the poll and waits
// for it (stopStageCheckpointer). A test that cannot call the halt itself —
// its own writes are only ordered when its caller is the run goroutine or one
// it joins, which the panic path has neither of — probes the read with this.
func (h *RunHandle) StageCkptStopRegistered() bool {
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	return h.r.stageCkptStop != nil
}

// Secrets is the values the run's redactor knows at the moment the hook is
// called, and Redact is that redactor: together they are how a test asserts
// that something the run holds (the launch's seal key) is registered before
// bootstrap and hidden from everything the run publishes.
func (h *RunHandle) Secrets() []string      { return h.r.secretList() }
func (h *RunHandle) Redact(s string) string { return h.r.redact(s) }
func (h *RunHandle) AddSecret(s string)     { h.r.addSecret(s) }
func (h *RunHandle) SetStageExtra(f func(stage string) ([]string, int64)) {
	h.r.mu.Lock()
	h.r.stageExtra = f
	h.r.mu.Unlock()
}

// ForceHaltAndCancel records both, which the lock rules out, to test the assertion.
func (h *RunHandle) ForceHaltAndCancel(hl runstore.Halt) {
	h.r.mu.Lock()
	h.r.halt, h.r.cancelled = &hl, true
	h.r.mu.Unlock()
}

// SetEarlyOpenTimeout bounds the early PR open to d for the rest of t.
func SetEarlyOpenTimeout(t *testing.T, d time.Duration) {
	prev := earlyOpenTimeout
	earlyOpenTimeout = d
	t.Cleanup(func() { earlyOpenTimeout = prev })
}

// DriveCheckpoints replaces the checkpoint poll's ticker for the rest of
// t: the returned tick sends one poll to the running stage's checkpointer
// and returns once that poll has finished. It fails t when no checkpointer
// takes the poll within 10 seconds.
func DriveCheckpoints(t *testing.T) (tick func()) {
	ch := make(chan time.Time)
	done := make(chan struct{})
	prevTicks, prevTicked := checkpointTicks, checkpointTicked
	checkpointTicks = func(time.Duration) (<-chan time.Time, func()) { return ch, func() {} }
	checkpointTicked = func() { done <- struct{}{} }
	t.Cleanup(func() { checkpointTicks, checkpointTicked = prevTicks, prevTicked })
	return func() {
		t.Helper()
		select {
		case ch <- time.Time{}:
		case <-time.After(10 * time.Second):
			t.Fatal("no checkpointer took the poll")
		}
		<-done
	}
}

// CheckpointersRunning is how many checkpoint goroutines are alive.
func CheckpointersRunning() int32 { return checkpointersRunning.Load() }

// DigestOpenAsks is the bound on the provider asks the digest step's walk of
// the manifest may make (digestOpenBranches), for a test that seeds more
// records than the bound.
const DigestOpenAsks = digestOpenAsks

// The checkpoint schedule's durations, for tests that move a fake clock.
const (
	CheckpointQuiet    = checkpointQuiet
	CheckpointMinGap   = checkpointMinGap
	CheckpointFallback = checkpointFallback
)

// SetCheckpointPushedSeam runs f in a checkpoint between its successful
// push and saving pushed_head, for the rest of t.
func SetCheckpointPushedSeam(t *testing.T, f func()) {
	prev := checkpointPushedSeam
	checkpointPushedSeam = f
	t.Cleanup(func() { checkpointPushedSeam = prev })
}

// SetFetchedBaseSeam runs f in bootstrap right after the base branch is
// fetched, for the rest of t.
func SetFetchedBaseSeam(t *testing.T, f func()) {
	prev := fetchedBaseSeam
	fetchedBaseSeam = f
	t.Cleanup(func() { fetchedBaseSeam = prev })
}

// SetCheckoutReviewHeadsSeam runs f in reviewMode right before
// checkoutReviewHeads, for the rest of t.
func SetCheckoutReviewHeadsSeam(t *testing.T, f func()) {
	prev := checkoutReviewHeadsSeam
	checkoutReviewHeadsSeam = f
	t.Cleanup(func() { checkoutReviewHeadsSeam = prev })
}

// SetReviewStageDoneSeam runs f in reviewMode right after the review stage
// returns successfully, for the rest of t.
func SetReviewStageDoneSeam(t *testing.T, f func()) {
	prev := reviewStageDoneSeam
	reviewStageDoneSeam = f
	t.Cleanup(func() { reviewStageDoneSeam = prev })
}

// SetPrefetchBound makes each prefetch fetch time out after d, instead of
// prefetchBound, for the rest of t.
func SetPrefetchBound(t *testing.T, d time.Duration) {
	prev := prefetchBound
	prefetchBound = d
	t.Cleanup(func() { prefetchBound = prev })
}

// SetPrefetchFetch replaces the fetch prefetchObjects makes through the
// checkout's own git with f, for the rest of t. f gets the checkout, the
// fetch's context (already bounded by prefetchBound), what is being
// fetched, the base and the head.
func SetPrefetchFetch(t *testing.T, f func(repo *gitops.Repo, ctx context.Context, what, base, head string) error) {
	prev := prefetchFetch
	prefetchFetch = f
	t.Cleanup(func() { prefetchFetch = prev })
}

// SanitiseName exposes the artifact name sanitiser (artifact.go's
// sanitiseName) to the runner_test package: Review Focus 3's refusal table is
// a table over it.
func SanitiseName(name string) (string, error) { return sanitiseName(name) }

// ArtifactContentType exposes the recorded content type (artifact.go's
// artifactContentType) to the runner_test package: the sniff fallback only
// runs for a name whose extension the mime table does not know, which no
// fixture artifact is, so the branch needs its own table. The bytes it takes
// are the head CopyFileHashed hands the staging step.
func ArtifactContentType(name string, head []byte) string { return artifactContentType(name, head) }

// CopyFileHashed exposes the staging copy (artifact.go's copyFileHashed): the
// table for ArtifactContentType copies real files through it, so the head a
// type is sniffed from is the one the staging step really takes — the first
// contentSniffLen bytes of what was written — rather than bytes a test chose.
var CopyFileHashed = copyFileHashed

// SetArtifactCheckedSeam runs f in stageArtifacts after every match has been
// examined and sized against the caps and before the first copy: it is how a
// test changes a match between the check and the use of it (the window a
// background process has, and the one the copy's own open and bound close).
func SetArtifactCheckedSeam(t *testing.T, f func()) {
	prev := artifactCheckedSeam
	artifactCheckedSeam = f
	t.Cleanup(func() { artifactCheckedSeam = prev })
}

// SetArtifactCopiedSeam runs f in stageArtifacts after one match has been
// copied into the staging directory and before its recorded content type is
// taken: the window between the staged file existing and the record describing
// it, which is where a swap at the staged path lands.
func SetArtifactCopiedSeam(t *testing.T, f func()) {
	prev := artifactCopiedSeam
	artifactCopiedSeam = f
	t.Cleanup(func() { artifactCopiedSeam = prev })
}

// SetDiagnoseSource replaces the diagnose stage's source fetch with f for the
// rest of t. A diagnosis fetches the Fugaro source over the network
// (srctree.Ensure), which no test of this package may do, so the test that
// wants a diagnosis to run hands it a tree it made instead.
func SetDiagnoseSource(t *testing.T, f func(ctx context.Context, o srctree.Options) (string, srctree.Record, error)) {
	prev := diagnoseSource
	diagnoseSource = f
	t.Cleanup(func() { diagnoseSource = prev })
}

// SetArtifactStagedSeam runs f in collectArtifacts after the set is staged
// and hashed and before anything is uploaded, for the rest of t: it is how a
// test replaces a staged file between the hash and the upload (Review Focus
// 5).
func SetArtifactStagedSeam(t *testing.T, f func()) {
	prev := artifactStagedSeam
	artifactStagedSeam = f
	t.Cleanup(func() { artifactStagedSeam = prev })
}

// DigestRecords runs the digest step's manifest read against store alone, so a
// test can watch which objects one manifest makes it ask for.
func DigestRecords(ctx context.Context, store *runstore.Store, ids []string) ([]runstore.Record, int, error) {
	r := &run{d: Deps{Store: store}}
	return r.digestRecords(ctx, ids)
}

// StageHook exposes the installed stage hook to the runner_test package.
var StageHook = stageHook

// SetStageHook is SetStage, so a test can exercise the refusals that keep a
// tagged binary's enforcement from being replaced or halved (§5.5).
var SetStageHook = SetStage

// ResetStageHook puts the stage hook back to the core default and clears the
// "already set" flag, before and after t: SetStage refuses a second call for
// the life of the process, so a test that calls it would otherwise leave the
// whole package hooked.
func ResetStageHook(t *testing.T) {
	t.Helper()
	stageHooks, stageHooksSet = coreStageFuncs(), false
	t.Cleanup(func() { stageHooks, stageHooksSet = coreStageFuncs(), false })
}

// StageBoundAsked is the untagged build's warning trigger, over the governance
// blocks one set of layers carries: a test drives it with the state both
// halves of the off-switch together make — a block in the file layer and no
// governance resolved from it anywhere — where an end-to-end run can only
// install one of the two halves at a time, the policy half's off-switch being
// unimportable from this package's tests.
func StageBoundAsked(layers []policy.Layer, stage string) bool { return stageBoundAsked(layers, stage) }

// SetGatewayStageLimitHook is SetGatewayStageLimit, so a test can exercise the
// refusals that keep a tagged binary's stage limits from being replaced, and
// install a builder of its own for the wiring test (§5.5, T7.2).
var SetGatewayStageLimitHook = SetGatewayStageLimit

// ResetGatewayStageLimitHook puts the gateway stage-limit builder back to the
// core default — none — before and after t: SetGatewayStageLimit refuses a
// second call for the life of the process, so a test that installed one would
// otherwise leave the whole package with a builder installed.
func ResetGatewayStageLimitHook(t *testing.T) {
	t.Helper()
	gatewayStageLimitFunc = nil
	t.Cleanup(func() { gatewayStageLimitFunc = nil })
}

// SetSecretFileHook makes every file secret of t call f as its value is
// registered with the redactor and before the file is written: the one moment
// G3's ordering is observable, since a written file shows the value and not
// whether the redactor held it first.
func SetSecretFileHook(t *testing.T, f func(value string, registered bool)) {
	t.Helper()
	prev := secretFileHook
	secretFileHook = f
	t.Cleanup(func() { secretFileHook = prev })
}

// HoldClaimedIdentityNoSpec holds a claimed identity on a run that has read no
// task yet, the state OpenRunBucket claims in.
func HoldClaimedIdentityNoSpec(custom string) error {
	r := &run{d: Deps{Log: slog.New(slog.DiscardHandler)}}
	return r.holdClaimedIdentity(custom)
}

// SetWarmRun replaces the process a cache entry's warm runs as for the rest of t.
func SetWarmRun(t *testing.T, f func(context.Context, procgroup.Cmd) (int, error)) {
	prev := warmRun
	warmRun = f
	t.Cleanup(func() { warmRun = prev })
}

// SetPreflightTimeout replaces the preflight list's limit for the rest of t.
func SetPreflightTimeout(t *testing.T, d time.Duration) {
	prev := preflightTimeout
	preflightTimeout = d
	t.Cleanup(func() { preflightTimeout = prev })
}

// SetProvisionUnstartable gives the rest of t a fence that probes clean and a
// launching machine with no address, which the provisioning proxy refuses.
func SetProvisionUnstartable(t *testing.T) {
	probe, resolve := fenceProbe, egressHostResolve
	IsolationOff = false
	fenceProbe = func(context.Context) error { return nil }
	egressHostResolve = func(context.Context, string) ([]net.IP, error) { return nil, nil }
	t.Cleanup(func() { IsolationOff, fenceProbe, egressHostResolve = true, probe, resolve })
}

// SetSlowSave makes every cache save for the rest of t wait d (or its context)
// before running as usual.
func SetSlowSave(t *testing.T, d time.Duration) {
	prev := saveCache
	saveCache = func(ctx context.Context, s *cache.Store, key string, roots []string) (bool, error) {
		select {
		case <-time.After(d):
		case <-ctx.Done():
		}
		return prev(ctx, s, key, roots)
	}
	t.Cleanup(func() { saveCache = prev })
}

// SetRestoreCache replaces the exact-key cache restore for the rest of t.
func SetRestoreCache(t *testing.T, f func(context.Context, *cache.Store, string, []cache.Root) (bool, error)) {
	prev := restoreCache
	restoreCache = f
	t.Cleanup(func() { restoreCache = prev })
}

// CountSaveCalls makes every cache save for the rest of t increment the
// returned counter before running as usual.
func CountSaveCalls(t *testing.T) *int {
	prev := saveCache
	n := 0
	saveCache = func(ctx context.Context, s *cache.Store, key string, roots []string) (bool, error) {
		n++
		return prev(ctx, s, key, roots)
	}
	t.Cleanup(func() { saveCache = prev })
	return &n
}

// GatewayHalt exposes gatewayHalt to the runner_test package.
var GatewayHalt = gatewayHalt

// TestLocalExecution is a docker-local execution name.
const TestLocalExecution = localExecution

// SetContextCheckouts makes bootstrap call lay, with the run's work
// directory, in place of cloning the context repositories.
func SetContextCheckouts(t *testing.T, lay func(workDir string) error) {
	prev := cloneContextsAtBootstrap
	cloneContextsAtBootstrap = func(r *run, _ context.Context) error { return lay(r.d.WorkDir) }
	t.Cleanup(func() { cloneContextsAtBootstrap = prev })
}

// SetCraftSkills gives every run of t the lists by craft, as its resolved
// config would carry them.
func SetCraftSkills(t *testing.T, lists map[string][]string) {
	prev := cloneContextsAtBootstrap
	cloneContextsAtBootstrap = func(r *run, ctx context.Context) error {
		// After prev, so a second call in one test wins over the first.
		err := prev(r, ctx)
		r.cfg.Agent.CraftSkills = lists
		return err
	}
	t.Cleanup(func() { cloneContextsAtBootstrap = prev })
}

// SetReleaseCap caps a released list at d for the rest of t.
func SetReleaseCap(t *testing.T, d time.Duration) {
	prev := releaseCap
	releaseCap = d
	t.Cleanup(func() { releaseCap = prev })
}

// SetActionsToken gives every run of t src as the source of its Actions token,
// in place of the credentials service.
func SetActionsToken(t *testing.T, src gitprov.TokenSource) {
	prev := ciRuns
	ciRuns = func(r *run) (testreg.CIRuns, error) {
		r.actionsToken = src
		return r.githubCIRuns()
	}
	t.Cleanup(func() { ciRuns = prev })
}

// SetSummaryGrace is how long the end of a run of t waits for its summaries.
func SetSummaryGrace(t *testing.T, d time.Duration) {
	prev := summaryGrace
	summaryGrace = d
	t.Cleanup(func() { summaryGrace = prev })
}

// SetSigner makes sign the service's sign route for the rest of t.
func SetSigner(t *testing.T, sign func(digest string) (string, error)) {
	setReviewSigner(t, func(*run) (ReviewSigner, error) {
		return reviewSignerFunc(func(_ context.Context, d string) (string, error) { return sign(d) }), nil
	})
}

// SetJudgeSigner is SetSigner for a service that also signs the run's task, with
// another signature, and a run whose identity names that task.
func SetJudgeSigner(t *testing.T, sign, signTask func(digest string) (string, error)) {
	setReviewSigner(t, func(r *run) (ReviewSigner, error) {
		r.claimedTask = r.taskDigest
		return judgeSigner{sign, signTask}, nil
	})
}

// SetJudgeSignerOnly is SetJudgeSigner with the identity as the run claimed it.
func SetJudgeSignerOnly(t *testing.T, sign, signTask func(digest string) (string, error)) {
	setReviewSigner(t, func(*run) (ReviewSigner, error) { return judgeSigner{sign, signTask}, nil })
}

type judgeSigner struct{ plain, task func(string) (string, error) }

func (s judgeSigner) Sign(_ context.Context, digest string) (ReviewSignatures, error) {
	plain, err := s.plain(digest)
	if err != nil {
		return ReviewSignatures{}, err
	}
	task, err := s.task(digest)
	return ReviewSignatures{Artifact: plain, Task: task}, err
}

// SetMemoryRoot points the runner's memory readings at dir for the rest of t.
func SetMemoryRoot(t *testing.T, dir string) {
	prev := memoryRoot
	memoryRoot = dir
	t.Cleanup(func() { memoryRoot = prev })
}

// PublishRequestFile is publishRequestFile, the file an agent's step writes.
const PublishRequestFile = publishRequestFile

// PublishRequestWarnings is publishRequestWarnings.
const PublishRequestWarnings = publishRequestWarnings

// SetEarlyPublishLimit bounds an early publish to d for the rest of t.
func SetEarlyPublishLimit(t *testing.T, d time.Duration) {
	prev := earlyPublishLimit
	earlyPublishLimit = d
	t.Cleanup(func() { earlyPublishLimit = prev })
}

// SetPublishGrace gives a stopped publish command d for the rest of t, and
// returns the grace a real run gives it.
func SetPublishGrace(t *testing.T, d time.Duration) time.Duration {
	prev := publishGrace
	publishGrace = d
	t.Cleanup(func() { publishGrace = prev })
	return prev
}

// FailPersonCheck makes every read of the check for people's commits fail with
// err for the rest of t, and counts them.
func FailPersonCheck(t *testing.T, err error) (reads func() int) {
	n, u, w := 0, undone, worktreeTree
	undone = func(*gitops.Repo, context.Context, []string, string, string, string) ([]gitops.UndoneChange, error) {
		n++
		return nil, err
	}
	worktreeTree = func(*gitops.Repo, context.Context) (string, error) { n++; return "", err }
	t.Cleanup(func() { undone, worktreeTree = u, w })
	return func() int { return n }
}

// UndoneRefusal is the reason of a refused push that undid commit in path.
func UndoneRefusal(commit, path string) string {
	return (&run{}).undoneRefusal("undid", commit, path, false).Error()
}

// FailPublicLookup makes reading what the start commit holds fail, for the
// rest of t.
func FailPublicLookup(t *testing.T) {
	prev := formsIn
	formsIn = func(*gitops.Repo, context.Context, string, []string) ([]string, error) {
		return nil, errors.New("lookup failed")
	}
	t.Cleanup(func() { formsIn = prev })
}

// HoldPublicLookup makes the first read of what the start commit holds call
// entered and last until its context ends, for the rest of t.
func HoldPublicLookup(t *testing.T, entered func()) {
	prev := formsIn
	var once sync.Once
	formsIn = func(repo *gitops.Repo, ctx context.Context, commit string, forms []string) ([]string, error) {
		once.Do(func() {
			entered()
			<-ctx.Done()
		})
		return prev(repo, ctx, commit, forms)
	}
	t.Cleanup(func() { formsIn = prev })
}

// StopPersonReads makes every read of whose change a finding is about run out
// of time.
func StopPersonReads(t testing.TB) {
	was := personFilesTimeout
	personFilesTimeout = 1
	t.Cleanup(func() { personFilesTimeout = was })
}
