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
)

// publish builds what the task asked to publish (D4870). It adds to the record
// and nothing else: it saves nothing, so the caller's one write carries the end
// status and every entry, and no failure here touches the outcome.
func (r *run) publish(ctx context.Context) {
	if r.rec.Outcome != runstore.OutcomeReady || len(r.spec.Publish) == 0 {
		return
	}
	if dl, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, dl.Add(-min(publishSettleMargin, time.Until(dl)/4)))
		defer cancel()
	}
	unfenced := r.publishUnfenced()
	done := map[int]bool{}
	for _, name := range r.spec.Publish {
		i := slices.IndexFunc(r.wf.Publications, func(p config.Publication) bool { return slices.Contains(p.Names, name) })
		switch {
		case i < 0:
			r.failPublication([]string{name}, "", errors.New("the workflow declares no publication of this name"))
		case done[i]:
		case unfenced != "":
			done[i] = true
			r.failPublication(r.wf.Publications[i].Names, "", errors.New(unfenced))
		default:
			done[i] = true
			r.publishEntry(ctx, r.wf.Publications[i])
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

func (r *run) publishEntry(ctx context.Context, p config.Publication) {
	if ctx.Err() != nil {
		r.failPublication(p.Names, "", errors.New("not published: the finalize reserve ran out (timeouts.finalize_reserve)"))
		return
	}
	sha := r.rec.PushedHead
	version, err := r.publicationVersion(ctx, p)
	if err != nil {
		r.failPublication(p.Names, "", err)
		return
	}
	if at := r.publishedBefore(ctx, p.Names, version); at != nil {
		for _, name := range p.Names {
			r.rec.Publications = append(r.rec.Publications, runstore.Publication{
				Name: name, Version: version, Commit: sha, PublishedAt: at[name], Status: runstore.PublicationReused})
		}
		return
	}
	if err := r.buildPublication(ctx, p); err != nil {
		r.failPublication(p.Names, version, err)
		return
	}
	now := r.d.Now().UTC()
	for _, name := range p.Names {
		r.rec.Publications = append(r.rec.Publications, runstore.Publication{
			Name: name, Version: version, Commit: sha, PublishedAt: &now, Status: runstore.PublicationPublished})
	}
}

func (r *run) failPublication(names []string, version string, err error) {
	reason := r.redact(err.Error())
	for _, name := range names {
		r.d.Log.Warn("publication failed", "name", name, "reason", reason)
		r.rec.Publications = append(r.rec.Publications, runstore.Publication{
			Name: name, Version: version, Commit: r.rec.PushedHead, Status: runstore.PublicationFailed, Reason: reason})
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
func (r *run) publishCommand(ctx context.Context, what, command string, env []string, stdout *cappedBuffer) error {
	c := procgroup.Cmd{Name: "sh", Args: []string{"-c", command}, Fence: r.childFence(), Dir: r.d.WorkDir, Env: env}
	if stdout != nil {
		c.Stdout = stdout
	}
	code, err := procgroup.Run(ctx, c)
	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("the %s command ran out of the finalize reserve (timeouts.finalize_reserve)", what)
	case err != nil:
		return fmt.Errorf("the %s command could not run: %w", what, err)
	case code != 0:
		return fmt.Errorf("the %s command exited %d", what, code)
	}
	return nil
}

// publicationVersion is the last non-empty stdout line of the last `version`
// command.
func (r *run) publicationVersion(ctx context.Context, p config.Publication) (string, error) {
	env := r.publishEnv()
	var out *cappedBuffer
	for _, command := range p.Version {
		out = &cappedBuffer{max: versionOutputCap}
		if err := r.publishCommand(ctx, "version", command, env, out); err != nil {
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
func (r *run) publishedBefore(ctx context.Context, names []string, version string) map[string]*time.Time {
	id := r.spec.PreviousRun
	for n := 0; id != "" && n < publishChainDepth; n++ {
		rec, err := r.d.Store.Sibling(id).ReadRecord(ctx)
		if err != nil {
			r.d.Log.Warn("reading a previous run's publications failed; building again", "previous_run", id, "err", r.redact(err.Error()))
			return nil
		}
		at := map[string]*time.Time{}
		for _, name := range names {
			p, found, err := rec.FindPublication(name)
			if err == nil && found && p.Version == version && p.Commit == r.rec.PushedHead &&
				(p.Status == runstore.PublicationPublished || p.Status == runstore.PublicationReused) {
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
// as the build is over.
func (r *run) buildPublication(ctx context.Context, p config.Publication) error {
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
		value, err := r.publicationSecret(ctx, s)
		if err != nil {
			return err
		}
		if len(value) < minSecretLen {
			return fmt.Errorf("secret %s is shorter than %d bytes, so it cannot be redacted safely", s.Env, minSecretLen)
		}
		r.secretBuild = true
		r.addSecret(value)
		if s.File {
			path, err := r.writeSecretFile(s.Env, value)
			if err != nil {
				return fmt.Errorf("exposing secret %s as a file: %w", s.Name, err)
			}
			files = append(files, path)
			value = path
		}
		vars[s.Env] = value
	}
	env := gitops.WithVars(r.publishEnv(), vars)
	for _, command := range p.Build {
		if err := r.publishCommand(ctx, "build", command, env, nil); err != nil {
			return err
		}
	}
	return nil
}

// publicationSecret is one publication secret's value: the one the runner's
// environment already carries, else the credentials service's.
func (r *run) publicationSecret(ctx context.Context, s config.Secret) (string, error) {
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
