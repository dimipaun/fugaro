package runner

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	jobfence "github.com/dimipaun/fugaro/internal/fence"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// publishRequestFile is where the agent asks for an early publish: one JSON
// object in the state directory, publication name to full commit ID.
const publishRequestFile = "publish.json"

// publishRequestWarnings bounds the log lines one kind of bad request
// causes in one run.
const publishRequestWarnings = 20

// earlyPublishLimit bounds one early publish; tests shorten it.
var earlyPublishLimit = 15 * time.Minute

// earlyPublishState is touched as checkpointState is: by the running stage's
// poll, and by the run goroutine once that poll has stopped.
type earlyPublishState struct {
	build *earlyBuild // going, or over and not recorded yet
	last  *earlyBuild // recorded; its checkout may still be there
	// taken holds the publications and commits not to take again (takenKey).
	taken map[string]takenRequest
	// warnings counts warnRequest's lines by kind.
	warnings map[string]int
	// secrets is complete before the first agent stage and never written
	// after, so a build may read it.
	secrets map[config.Secret]earlySecret
}

type earlySecret struct {
	value string
	err   error
}

// takenRequest is what became of a request that is not taken again.
type takenRequest struct {
	written time.Time // the request file's time when it was taken
	refused bool      // its commit may not be pushed
	failed  bool
}

// earlyBuild is one early publish on its own goroutine.
type earlyBuild struct {
	names   []string
	commit  string
	stop    context.CancelCauseFunc
	done    chan struct{}
	entries []runstore.Publication // read only once done is closed
	remove  func()                 // lets the goroutine remove the checkout
	removed chan struct{}
}

// publishStop is why an early build was stopped, as the end of the sentence
// "the build command ...".
type publishStop string

func (s publishStop) Error() string { return string(s) }

const publishStopped publishStop = "was stopped as the run ended"

// earlyPublications are the entries this run publishes on the agent's request:
// none when no pull request opens before the end, or an agent stage is
// unfenced. An entry with a file secret, which a live agent could open, waits
// for the end.
func (r *run) earlyPublications() []config.Publication {
	if !r.checkpointsOn() || !r.cfg.Git.PR.EarlyDraftOn() || r.publishUnfenced() != "" {
		return nil
	}
	var early []config.Publication
	for _, p := range r.wf.Publications {
		asked := slices.ContainsFunc(p.Names, func(n string) bool { return slices.Contains(r.spec.Publish, n) })
		if p.OnRequest() && asked && !slices.ContainsFunc(p.Secrets, func(s config.Secret) bool { return s.File }) {
			early = append(early, p)
		}
	}
	return early
}

// earlyPublishNames are the names the agent may ask for, none when no request
// could be taken.
func (r *run) earlyPublishNames() []string {
	var names []string
	for _, p := range r.earlyPublications() {
		names = append(names, p.Names...)
	}
	return names
}

// fetchEarlySecrets holds the secrets an early publish may need, in memory
// only, and registers them for redaction. A failed fetch is the publish's.
func (r *run) fetchEarlySecrets(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, workflowSecretsBudget)
	defer cancel()
	secrets := map[config.Secret]earlySecret{}
	for _, p := range r.earlyPublications() {
		for _, s := range p.Secrets {
			value, err := r.publicationSecret(ctx, s)
			if err != nil {
				r.d.Log.Warn("fetching a publication secret failed; an early publish that needs it fails", "secret", s.Env, "err", r.redact(err.Error()))
			}
			if len(value) >= minSecretLen { // buildPublication refuses a shorter one
				r.addNamedSecret(s.Env, value)
			}
			secrets[s] = earlySecret{value, err}
		}
	}
	r.early.secrets = secrets
}

// boundaryPublish records an early build that is over and takes a request, on
// the run goroutine at a stage's end.
func (r *run) boundaryPublish(ctx context.Context, stage string) {
	defer func() {
		if p := recover(); p != nil {
			r.d.Log.Error("an early publish panicked; carrying on", "stage", stage, "panic", r.redact(fmt.Sprint(p)))
		}
	}()
	if r.recordEarlyPublish() {
		r.save(ctx)
	}
	r.takePublishRequest(ctx, stage, false)
}

// takePublishRequest starts the build the agent asked for, once its commit is
// pushed and the pull request exists; until then the request waits.
func (r *run) takePublishRequest(ctx context.Context, stage string, during bool) {
	if (stage != "implement" && stage != "fix") || r.early.build != nil || r.checkpointBlocked(ctx) {
		return
	}
	if last := r.early.last; last != nil {
		select {
		case <-last.removed:
		default:
			return // its `git worktree prune` must not meet another build's checkout
		}
	}
	early := r.earlyPublications()
	if len(early) == 0 {
		return
	}
	p, sha, ok := r.publishRequest(ctx, early)
	if !ok || !r.pushRequested(ctx, stage, p, sha, during) || r.rec.PR == nil || r.checkpointBlocked(ctx) {
		return
	}
	r.startEarlyPublish(p, sha)
}

// warnRequest logs msg once per run for key, and only the first
// publishRequestWarnings keys of a kind: the agent chooses them.
func (r *run) warnRequest(kind, key, msg string, args ...any) {
	key = "publish request: " + key
	if r.ckpt.warned[key] {
		return
	}
	if r.early.warnings[kind] == publishRequestWarnings {
		r.warnCheckpoint("publish requests: "+kind, "ignoring more publish requests; they are no longer logged", "kind", kind)
		return
	}
	if r.early.warnings == nil {
		r.early.warnings = map[string]int{}
	}
	r.early.warnings[kind]++
	r.warnCheckpoint(key, msg, args...)
}

// requestWritten is the request file's modification time, zero when unknown.
func (r *run) requestWritten() time.Time {
	fi, err := os.Lstat(filepath.Join(r.d.StateDir, publishRequestFile))
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// publishRequest reads the request file and answers the first publication that
// is still to be built, and its commit: the newest its names ask for.
func (r *run) publishRequest(ctx context.Context, early []config.Publication) (config.Publication, string, bool) {
	none := config.Publication{}
	written, asked := r.requestWritten(), map[string]string{}
	if err := r.readStateJSON(publishRequestFile, &asked); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			r.warnRequest("bad file", err.Error(), "ignoring "+publishRequestFile, "err", r.redact(err.Error()))
		}
		return none, "", false
	}
	failed := func(err error) (config.Publication, string, bool) {
		r.warnCheckpoint("publish commit", "checking the commit of a publish request failed", "err", r.redact(err.Error()))
		return none, "", false
	}
	newest, built := map[int]string{}, map[int][]string{} // by index in early
	for _, name := range slices.Sorted(maps.Keys(asked)) {
		sha, kind, why := asked[name], "bad commit", ""
		i := slices.IndexFunc(early, func(p config.Publication) bool { return slices.Contains(p.Names, name) })
		switch {
		case i < 0:
			kind, why = "unknown name", "this run publishes no such name on request"
		case !gitops.IsFullSHA(sha):
			why = "the commit is not a full commit ID"
		default:
			if t, ok := r.early.taken[takenKey(early[i].Names, sha)]; ok {
				if t.failed && !written.Equal(t.written) {
					r.warnCheckpoint("publish again: "+takenKey(early[i].Names, sha), "not publishing a commit again: its early publish failed; the end of the run tries again", "name", name, "sha", shortSHA(sha))
				}
				if !t.refused {
					built[i] = append(built[i], sha)
				}
				continue
			}
			tip, ok := r.checkpointTip(ctx)
			if !ok {
				return none, "", false
			}
			own, err := r.ownCommit(ctx, sha, tip)
			if err != nil {
				return failed(err)
			}
			if own {
				newer := newest[i] == ""
				if !newer {
					if newer, err = r.repo.IsAncestor(ctx, newest[i], sha); err != nil {
						return failed(err)
					}
				}
				if newer {
					newest[i] = sha
				}
				continue
			}
			why = "the commit is not the run's own work on its branch"
		}
		r.warnRequest(kind, name+"/"+sha, "ignoring a publish request: "+why,
			"name", r.redact(safetext.Clip(safetext.OneLine(name), 100)))
	}
next:
	for i, p := range early {
		sha := newest[i]
		if sha == "" {
			continue
		}
		// A build at a newer commit the file still asks for covered every name.
		for _, b := range built[i] {
			older, err := r.repo.IsAncestor(ctx, sha, b)
			if err != nil {
				return failed(err)
			}
			if older {
				r.noteTaken(p, sha, takenRequest{written: written})
				continue next
			}
		}
		return p, sha, true
	}
	return none, "", false
}

func takenKey(names []string, sha string) string { return names[0] + "/" + sha }

// ownCommit reports whether sha is on the branch at tip and adds to the
// commits the run started from, as checkpointAhead asks of a tip.
func (r *run) ownCommit(ctx context.Context, sha, tip string) (bool, error) {
	if on, err := r.repo.IsAncestor(ctx, sha, tip); err != nil || !on {
		return false, err
	}
	for _, c := range []string{r.startSHA, r.baseSHA} {
		if behind, err := r.repo.IsAncestor(ctx, sha, c); err != nil || behind {
			return false, err
		}
	}
	return true, nil
}

// pushRequested reports whether sha is on the remote, pushing it as a
// checkpoint, at once, when it is not. A commit the checkpoint refuses is not
// tried again.
func (r *run) pushRequested(ctx context.Context, stage string, p config.Publication, sha string, during bool) bool {
	if r.rec.PushedHead != "" {
		held, err := r.repo.IsAncestor(ctx, sha, r.rec.PushedHead)
		if err != nil || held {
			return held && err == nil
		}
	}
	if at := r.ckpt.sched.failedAt; !at.IsZero() && !waited(r.d.Now(), at, checkpointFallback) {
		return false
	}
	r.checkpointPush(ctx, stage, sha, during)
	if r.rec.PushedHead == sha {
		return true
	}
	if ctx.Err() == nil && r.ckpt.sched.failedAt.IsZero() {
		r.noteTaken(p, sha, takenRequest{refused: true})
		r.d.Log.Warn("ignoring a publish request: its commit may not be pushed", "name", p.Names[0], "sha", shortSHA(sha))
	}
	return false
}

func (r *run) noteTaken(p config.Publication, sha string, t takenRequest) {
	if r.early.taken == nil {
		r.early.taken = map[string]takenRequest{}
	}
	r.early.taken[takenKey(p.Names, sha)] = t
}

// startEarlyPublish builds p at sha on a goroutine of its own, which outlives
// the stage and touches no mutable field of the run: what it needs is read
// here.
func (r *run) startEarlyPublish(p config.Publication, sha string) {
	if len(p.Secrets) > 0 {
		// A lazy warm saves a cache under lazyMu: the build waits for it, and
		// no later one saves.
		if !r.lazyMu.TryLock() {
			return
		}
		r.secretBuild = true
		r.lazyMu.Unlock()
	}
	r.noteTaken(p, sha, takenRequest{written: r.requestWritten()})
	ctx, stop := context.WithCancelCause(r.runCtx)
	ctx, cancel := context.WithTimeoutCause(ctx, earlyPublishLimit, publishStop(fmt.Sprintf("ran past the %s an early publish has", earlyPublishLimit)))
	secrets := r.early.secrets
	step := publishStep{commit: sha, env: r.publishEnv(), recorded: slices.Clone(r.rec.Publications),
		secret: func(_ context.Context, s config.Secret) (string, error) { return secrets[s].value, secrets[s].err },
		limit: func() string {
			why := publishStopped
			errors.As(context.Cause(ctx), &why)
			return string(why)
		}}
	var fence []string
	if r.isolated() {
		fence = jobfence.Argv(jobfence.Options{})
	}
	collected := make(chan struct{})
	b := &earlyBuild{names: p.Names, commit: sha, stop: stop, done: make(chan struct{}),
		remove: sync.OnceFunc(func() { close(collected) }), removed: make(chan struct{})}
	r.early.build = b
	repo, halted := *r.repo, r.haltCh()
	r.d.Log.Info("publishing on the agent's request", "names", p.Names, "sha", shortSHA(sha))
	go func() {
		select {
		case <-halted:
			stop(publishStopped)
		case <-ctx.Done():
		}
	}()
	go func() {
		defer close(b.removed)
		root, err := os.MkdirTemp("", "fugaro-publish-")
		step.dir = filepath.Join(root, "checkout")
		func() {
			defer close(b.done)
			defer stop(nil)
			defer cancel()
			defer func() {
				if v := recover(); v != nil {
					b.entries = r.failedPublications(p.Names, "", sha, fmt.Errorf("the early publish panicked: %v", v))
				}
			}()
			if err != nil {
				b.entries = r.failedPublications(p.Names, "", sha, fmt.Errorf("making a directory for the checkout: %w", err))
				return
			}
			b.entries = r.publishInWorktree(ctx, &repo, fence, p, step)
		}()
		if err != nil {
			return
		}
		<-collected
		r.removePublishCheckout(ctx, &repo, fence, root)
	}()
}

// removePublishCheckout removes the checkout in root, and root. It runs on the
// build's goroutine, where a panic would end the process.
func (r *run) removePublishCheckout(ctx context.Context, repo *gitops.Repo, fence []string, root string) {
	defer func() {
		if v := recover(); v != nil {
			r.d.Log.Error("removing an early publish's checkout panicked", "panic", r.redact(fmt.Sprint(v)))
		}
	}()
	if err := errors.Join(repo.RemoveWorktree(ctx, fence, filepath.Join(root, "checkout")), os.RemoveAll(root)); err != nil {
		r.d.Log.Warn("removing an early publish's checkout failed", "err", r.redact(err.Error()))
	}
}

// publishInWorktree runs p's commands in a checkout of its own of step.commit
// at step.dir, outside the run's and the state directory; the caller removes
// it. fence is for git, which needs neither the services nor the hosts a build
// does.
func (r *run) publishInWorktree(ctx context.Context, repo *gitops.Repo, fence []string, p config.Publication, step publishStep) []runstore.Publication {
	if err := repo.LocalWorktree(ctx, fence, step.commit, step.dir); err != nil {
		// git's own words may be a command's the agent planted: logged, never recorded.
		r.d.Log.Warn("checking out a commit to publish failed", "err", r.redact(err.Error()))
		why := "failed"
		if ctx.Err() != nil {
			why = step.limit()
		}
		return r.failedPublications(p.Names, "", step.commit, errors.New("the checkout of the commit "+why))
	}
	entries, _ := r.publishEntry(ctx, p, step)
	return entries
}

// recordEarlyPublish puts an early build that is over in the record, and
// reports whether there was one. The caller saves. The checkout goes at once,
// beside the run, unless the run is being stopped: every second then belongs
// to the last save, and removeEarlyCheckout does it after.
func (r *run) recordEarlyPublish() bool {
	b := r.early.build
	if b == nil {
		return false
	}
	select {
	case <-b.done:
	default:
		return false
	}
	r.early.build, r.early.last = nil, b
	if key := takenKey(b.names, b.commit); slices.ContainsFunc(b.entries, func(e runstore.Publication) bool { return !publicationGood(e) }) {
		t := r.early.taken[key]
		t.failed = true
		r.early.taken[key] = t
	}
	r.recordPublications(b.names, b.entries, "commit "+shortSHA(b.commit))
	if r.runCtx.Err() == nil {
		b.remove()
	}
	return true
}

// removeEarlyCheckout waits until the last early build's checkout is removed.
func (r *run) removeEarlyCheckout() {
	if b := r.early.last; b != nil {
		b.remove()
		<-b.removed
	}
}

// settleEarlyPublish leaves no early build going and records its result: every
// ending calls it before the last save. A build of the commit final is waited
// for until ctx is over; any other is stopped.
func (r *run) settleEarlyPublish(ctx context.Context, final string) {
	b := r.early.build
	if b == nil {
		return
	}
	if b.commit == final {
		select {
		case <-b.done:
		case <-ctx.Done():
			b.stop(publishStop(reserveRanOut))
		}
	}
	b.stop(publishStopped)
	<-b.done
	r.recordEarlyPublish()
}
