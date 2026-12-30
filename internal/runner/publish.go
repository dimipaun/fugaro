package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/procgroup"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

const (
	// publishSettleMargin is what publishing leaves of the finalize reserve
	// for settling the pull request.
	publishSettleMargin = 30 * time.Second
	// versionOutputCap is past any version command's honest output.
	versionOutputCap = 64 << 10
	// publishChainDepth bounds the walk back over previous runs' records.
	publishChainDepth = 50
	// reserveRanOut ends the sentence "the build command ...".
	reserveRanOut = "ran out of the finalize reserve (timeouts.finalize_reserve)"
)

// publishGrace is how long a stopped publish command has between SIGTERM and
// SIGKILL: Cloud Run gives the whole container 10 s, and the run's last record
// is saved after it. Tests shorten it.
var publishGrace = 3 * time.Second

// publishStep is what one publication's commands run with. A step may run
// beside a stage, so it carries everything the run would otherwise change
// under it.
type publishStep struct {
	dir    string
	commit string
	// env is publishEnv's: it holds no publication secret.
	env []string
	// limit ends the sentence "the build command ..." when the context is over.
	limit func() string
	// secret is one declared secret's value.
	secret func(context.Context, config.Secret) (string, error)
	// recorded is what the run has published so far, which is not built again.
	recorded []runstore.Publication
}

// publish builds what the task asked to publish (D4870). It adds to the record
// and nothing else: it saves nothing, so the caller's one write carries the end
// status and every entry, and no failure here touches the outcome.
func (r *run) publish(ctx context.Context) {
	if r.rec.Outcome != runstore.OutcomeReady || len(r.spec.Publish) == 0 {
		r.settleEarlyPublish(ctx, "")
		return
	}
	if dl, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, dl.Add(-min(publishSettleMargin, time.Until(dl)/4)))
		defer cancel()
	}
	r.settleEarlyPublish(ctx, r.rec.PushedHead)
	const final = "the final commit"
	step := publishStep{dir: r.d.WorkDir, commit: r.rec.PushedHead, env: r.publishEnv(), secret: r.publicationSecret,
		limit:    func() string { return reserveRanOut },
		recorded: slices.Clone(r.rec.Publications)}
	fail := func(names []string, reason string) {
		r.recordPublications(names, r.failedPublications(names, "", step.commit, errors.New(reason)), final)
	}
	unfenced := r.publishUnfenced()
	done := map[int]bool{}
	for _, name := range r.spec.Publish {
		i := slices.IndexFunc(r.wf.Publications, func(p config.Publication) bool { return slices.Contains(p.Names, name) })
		switch {
		case i < 0:
			fail([]string{name}, "the workflow declares no publication of this name")
		case done[i]:
		case unfenced != "":
			done[i] = true
			fail(r.wf.Publications[i].Names, unfenced)
		case ctx.Err() != nil:
			done[i] = true
			fail(r.wf.Publications[i].Names, "not published: the finalize reserve ran out (timeouts.finalize_reserve)")
		default:
			done[i] = true
			entries, secretBuilt := r.publishEntry(ctx, r.wf.Publications[i], step)
			r.secretBuild = r.secretBuild || secretBuilt
			r.recordPublications(r.wf.Publications[i].Names, entries, final)
		}
	}
}

// publishUnfenced says why an agent stage of this cloud run had no fence
// (agentFence), "" when every one had: such an agent holds the job's token, so
// nothing it may have left behind gets a publication secret (D4875, D4881).
func (r *run) publishUnfenced() string {
	if !r.isolated() {
		return ""
	}
	if r.gateway() == nil {
		return "not published: the agent ran unfenced, its model calls did not go through the gateway"
	}
	for _, account := range r.mixedStages {
		if account != "" {
			return "not published: the agent ran unfenced, a stage ran on an account of its own"
		}
	}
	return ""
}

// publishEntry runs one publication's commands and returns an entry per name,
// none when the run has already published this version, and whether a build
// held a secret. It reads and writes no field a running stage may change.
func (r *run) publishEntry(ctx context.Context, p config.Publication, step publishStep) (entries []runstore.Publication, secretBuilt bool) {
	version, err := r.publicationVersion(ctx, p, step)
	if err != nil {
		return r.failedPublications(p.Names, "", step.commit, err), false
	}
	if !slices.ContainsFunc(p.Names, func(name string) bool {
		return !slices.ContainsFunc(step.recorded, func(e runstore.Publication) bool {
			return e.Name == name && e.Version == version && publicationGood(e)
		})
	}) {
		return nil, false
	}
	if at := r.publishedBefore(ctx, p.Names, version, step.commit); at != nil {
		for _, name := range p.Names {
			entries = append(entries, runstore.Publication{
				Name: name, Version: version, Commit: step.commit, PublishedAt: at[name], Status: runstore.PublicationReused})
		}
		return entries, false
	}
	secretBuilt, err = r.buildPublication(ctx, p, step)
	if err != nil {
		return r.failedPublications(p.Names, version, step.commit, err), secretBuilt
	}
	now := r.d.Now().UTC()
	for _, name := range p.Names {
		entries = append(entries, runstore.Publication{
			Name: name, Version: version, Commit: step.commit, PublishedAt: &now, Status: runstore.PublicationPublished})
	}
	return entries, secretBuilt
}

// publicationGood is whether p names a version a downstream can use.
func publicationGood(p runstore.Publication) bool {
	return p.Status == runstore.PublicationPublished || p.Status == runstore.PublicationReused
}

func (r *run) failedPublications(names []string, version, commit string, err error) []runstore.Publication {
	reason := r.redact(err.Error())
	var entries []runstore.Publication
	for _, name := range names {
		r.d.Log.Warn("publication failed", "name", name, "reason", reason)
		entries = append(entries, runstore.Publication{
			Name: name, Version: version, Commit: commit, Status: runstore.PublicationFailed, Reason: reason})
	}
	return entries
}

// withReason is p with another reason. A literal, since a `Reason` assigned in
// this package reads as a second writer of the run's ending (recordend.go).
func withReason(p runstore.Publication, reason string) runstore.Publication {
	return runstore.Publication{Name: p.Name, Version: p.Version, Commit: p.Commit,
		PublishedAt: p.PublishedAt, Status: p.Status, Reason: reason}
}

// recordPublications puts entries in the record, one per name. A failed one
// never replaces a good one, whose version a downstream may already use (R6):
// that one stays, its reason saying that commit, as in "the final commit", was
// not published. No entries is publishEntry's answer for a version names are
// already recorded at, and such a reason is then no longer true.
func (r *run) recordPublications(names []string, entries []runstore.Publication, commit string) {
	if len(entries) == 0 {
		for i, p := range r.rec.Publications {
			if slices.Contains(names, p.Name) {
				r.rec.Publications[i] = withReason(p, "")
			}
		}
	}
	for _, e := range entries {
		i := slices.IndexFunc(r.rec.Publications, func(p runstore.Publication) bool { return p.Name == e.Name })
		switch {
		case i < 0:
			r.rec.Publications = append(r.rec.Publications, e)
		case !publicationGood(e) && publicationGood(r.rec.Publications[i]):
			r.rec.Publications[i] = withReason(r.rec.Publications[i], commit+" was not published: "+e.Reason)
		default:
			r.rec.Publications[i] = e
		}
	}
}

// publishEnv is the agent's environment without any publication secret's
// variable: what `version` runs with, and what `build` adds its own to.
func (r *run) publishEnv() []string {
	return slices.DeleteFunc(slices.Clone(r.stageVars(r.env, "", "")), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return slices.ContainsFunc(r.wf.Publications, func(p config.Publication) bool {
			return slices.ContainsFunc(p.Secrets, func(s config.Secret) bool { return s.Env == k })
		})
	})
}

// publishCommand runs one command of a publication. Its error never carries the
// command's output, which may hold anything.
func (r *run) publishCommand(ctx context.Context, step publishStep, what, command string, env []string, stdout *cappedBuffer) error {
	c := procgroup.Cmd{Name: "sh", Args: []string{"-c", command}, Fence: r.childFence(), Dir: step.dir, Env: env, Grace: publishGrace}
	if stdout != nil {
		c.Stdout = stdout
	}
	code, err := procgroup.Run(ctx, c)
	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("the %s command %s", what, step.limit())
	case err != nil:
		return fmt.Errorf("the %s command could not run: %w", what, err)
	case code != 0:
		return fmt.Errorf("the %s command exited %d", what, code)
	}
	return nil
}

// publicationVersion is the last non-empty stdout line of the last `version`
// command.
func (r *run) publicationVersion(ctx context.Context, p config.Publication, step publishStep) (string, error) {
	var out *cappedBuffer
	for _, command := range p.Version {
		out = &cappedBuffer{max: versionOutputCap}
		if err := r.publishCommand(ctx, step, "version", command, step.env, out); err != nil {
			return "", err
		}
	}
	if out == nil || len(out.String()) >= versionOutputCap {
		return "", errors.New("the version command printed no usable version")
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	v := strings.TrimSpace(lines[len(lines)-1])
	if !task.ValidPublicationVersion(v) || r.redact(v) != v {
		return "", errors.New("the version command's last line is not a valid version")
	}
	return v, nil
}

// publishedBefore is when each name was published, if a run this one continues
// already published all of them at this version for this commit (D4874).
func (r *run) publishedBefore(ctx context.Context, names []string, version, commit string) map[string]*time.Time {
	id := r.spec.PreviousRun
	for n := 0; id != "" && n < publishChainDepth; n++ {
		rec, err := r.d.Store.Sibling(id).ReadRecord(ctx)
		if err != nil {
			r.d.Log.Warn("reading a previous run's publications failed; building again", "previous_run", id, "err", r.redact(err.Error()))
			return nil
		}
		at := map[string]*time.Time{}
		// Such a run found this version at its final commit too, but an entry it
		// kept holds the early commit; a reason says the final one failed.
		final := rec.Outcome == runstore.OutcomeReady && rec.PushedHead == commit
		for _, name := range names {
			p, found, err := rec.FindPublication(name)
			if err == nil && found && p.Version == version && (p.Commit == commit || final && p.Reason == "") && publicationGood(p) {
				at[name] = p.PublishedAt
			}
		}
		if len(at) == len(names) {
			return at
		}
		id = ""
		if rec.FollowUp != nil {
			id = rec.FollowUp.PreviousRun
		}
	}
	return nil
}

// buildPublication fetches the entry's secrets into the `build` commands'
// environment only, never r.d.Env or r.env, and removes a secret's file as soon
// as the build is over. held is whether the build had a secret. A `file: true`
// secret writes a field of the run, so only the final publish may have one.
func (r *run) buildPublication(ctx context.Context, p config.Publication, step publishStep) (held bool, err error) {
	vars := map[string]string{}
	var files []string
	defer func() {
		for _, f := range files {
			if err := os.Remove(f); err != nil {
				r.d.Log.Warn("removing a publication secret's file failed", "err", r.redact(err.Error()))
			}
		}
	}()
	for _, s := range p.Secrets {
		value, err := step.secret(ctx, s)
		if err != nil {
			return held, err
		}
		if len(value) < minSecretLen {
			return held, fmt.Errorf("secret %s is shorter than %d bytes, so it cannot be redacted safely", s.Env, minSecretLen)
		}
		held = true
		r.addSecret(value)
		if s.File {
			path, err := r.writeSecretFile(s.Env, value)
			if err != nil {
				return held, fmt.Errorf("exposing secret %s as a file: %w", s.Name, err)
			}
			files = append(files, path)
			value = path
		}
		vars[s.Env] = value
	}
	env := gitops.WithVars(step.env, vars)
	for _, command := range p.Build {
		if err := r.publishCommand(ctx, step, "build", command, env, nil); err != nil {
			return held, err
		}
	}
	return held, nil
}

// publicationSecret is one publication secret's value: the one fetched for an
// early publish, else the one the runner's environment already carries, else
// the credentials service's.
func (r *run) publicationSecret(ctx context.Context, s config.Secret) (string, error) {
	if held, ok := r.early.secrets[s]; ok && held.err == nil {
		return held.value, nil
	}
	if v := envLookup(r.d.Env, s.Env); v != "" {
		return v, nil
	}
	svc, url, err := r.workflowSecretsService()
	if err != nil {
		return "", err
	}
	if svc == nil {
		return "", fmt.Errorf("secret %s is not set in the runner environment", s.Env)
	}
	cctx, cancel := context.WithTimeout(ctx, workflowSecretsBudget)
	defer cancel()
	return r.workflowSecretValue(cctx, svc, url, s)
}
