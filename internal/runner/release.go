package runner

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/failure"
	jobfence "github.com/dimipaun/fugaro/internal/fence"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/procgroup"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// releaseCap bounds one upstream's released commands. A var for tests.
var releaseCap = 2 * time.Minute

// releaseBump reads the released version of every input the task's
// release_bump names, before any agent stage (R5). false means the run has
// ended here, with nothing written to the pull request.
func (r *run) releaseBump(ctx context.Context) bool {
	r.released = map[string]string{}
	env := map[string]string{}
	for _, b := range r.spec.ReleaseBump {
		i := slices.IndexFunc(r.spec.PublicationInputs, func(in task.PublicationInput) bool { return in.Name == b.Name })
		if i < 0 {
			continue // task.Parse refuses one
		}
		version, listed, err := r.releasedVersion(ctx, r.spec.PublicationInputs[i])
		switch {
		case r.haltValue() != nil:
			r.endHalted(ctx, r.haltValue(), "")
			return false
		case errors.Is(context.Cause(ctx), ErrCancelled) && r.markCancelled():
			r.endCancelled(ctx, "cancelled while reading the released version")
			return false
		case err != nil:
			r.recordEnd(runstore.StatusFailed, runstore.OutcomeNone, failure.ConfigInvalid, r.redact(fmt.Sprintf("reading the released version of %s: %v", b.Name, err)))
		case listed && version == "":
			r.recordEnd(runstore.StatusSucceeded, runstore.OutcomeReleasePending, "", "no release of "+b.Name+" yet")
		default:
			if listed {
				r.released[b.Name] = version
				env[runstore.PublicationEnvName(b.Name)] = version
			}
			continue
		}
		r.skipPR = true
		r.d.Log.Warn("the bump stopped", "reason", r.rec.Reason)
		r.storeEnded(ctx, nil)
		return false
	}
	if r.env != nil {
		r.env = gitops.WithVars(r.env, env)
	}
	return true
}

// releasedVersion runs the upstream's released commands in its context
// checkout. listed is false when its fugaro.yaml declares none (D4946); a
// listed version of "" means there is no release yet.
func (r *run) releasedVersion(ctx context.Context, in task.PublicationInput) (version string, listed bool, err error) {
	entries, err := r.contextEntries()
	if err != nil {
		return "", false, err
	}
	// The bare entry alone: the list is read from the default branch.
	if !slices.Contains(entries, contextEntry{repo: in.Repo}) {
		return "", false, fmt.Errorf("the task does not name %q as an unpinned context repository", in.Repo)
	}
	dir := ContextRepoDir(r.d.WorkDir, in.Repo)
	commands, err := r.releasedCommands(ctx, dir, in)
	if err != nil || commands == nil {
		return "", false, err
	}
	home, err := os.MkdirTemp("", "fugaro-released-")
	if err != nil {
		return "", true, err
	}
	defer os.RemoveAll(home)
	env := r.releasedEnv(home, in)
	deadline, byReserve := r.budget.StepDeadline(releaseCap)
	cctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	var out *cappedBuffer
	for _, command := range commands {
		out = &cappedBuffer{max: versionOutputCap}
		code, err := procgroup.Run(cctx, r.releasedCmd(dir, command, env, out))
		switch {
		case byReserve && errors.Is(cctx.Err(), context.DeadlineExceeded):
			return "", true, fmt.Errorf("the run's time budget ended during the released command of %s", in.Repo)
		case ctx.Err() != nil:
			return "", true, fmt.Errorf("the run was interrupted during the released command of %s", in.Repo)
		case cctx.Err() != nil:
			return "", true, fmt.Errorf("the released command of %s ran over %s", in.Repo, releaseCap)
		case err != nil:
			return "", true, fmt.Errorf("the released command of %s could not run: %w", in.Repo, err)
		case code != 0:
			return "", true, fmt.Errorf("the released command of %s exited %d", in.Repo, code)
		}
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	v := strings.TrimSpace(lines[len(lines)-1])
	if len(out.String()) >= versionOutputCap || v != "" && (!task.ValidPublicationVersion(v) || r.redact(v) != v) {
		return "", true, fmt.Errorf("the released command of %s printed no valid version", in.Repo)
	}
	return v, true, nil
}

// releasedCommands is the one released list the upstream's fugaro.yaml gives
// the publication, over its workflows and the templates they take; nil for none.
func (r *run) releasedCommands(ctx context.Context, dir string, in task.PublicationInput) ([]string, error) {
	repo, err := gitops.Open(dir, gitops.IdentityEnvFor(r.identity))
	if err != nil {
		return nil, err
	}
	repo.StripEnv = modelCredentialVars
	// From the commit, never the working tree: a symlink there could name any file.
	data, err := repo.ShowFugaroYAML(ctx, "HEAD")
	if err != nil {
		return nil, fmt.Errorf("reading the fugaro.yaml of %s: %w", in.Repo, err)
	}
	res := ResolveConfig(data, r.spec.ProjectLayer, r.d.Project, "")
	if res.LayerErr != nil {
		return nil, res.LayerErr
	}
	if len(res.Problems) > 0 {
		return nil, fmt.Errorf("the fugaro.yaml of %s is invalid: %s", in.Repo, problemsText(res.Problems))
	}
	var found []string
	var from string
	for _, name := range slices.Sorted(maps.Keys(res.Cfg.Workflows)) {
		for _, p := range res.Cfg.Workflows[name].Publications {
			if len(p.Released) == 0 || !slices.Contains(p.Names, in.Name) {
				continue
			}
			if found != nil && !slices.Equal(found, p.Released) {
				return nil, fmt.Errorf("workflows %s and %s of %s give different released lists", from, name, in.Repo)
			}
			found, from = p.Released, name
		}
	}
	return found, nil
}

// releasedEnv is an allow-list (R3): another repository's commands get no
// credential, gateway variable or workflow secret.
func (r *run) releasedEnv(home string, in task.PublicationInput) []string {
	from := r.env
	if from == nil {
		from = r.d.Env
	}
	env := []string{"HOME=" + home, runstore.PublicationEnvName(in.Name) + "=" + in.Version}
	for _, k := range []string{"PATH", "LANG"} {
		if v := envLookup(from, k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// releaseFence is childFence without the image's services: released needs
// none, and their start fails in its fresh HOME and eats the cap.
func (r *run) releaseFence() []string {
	if !r.isolated() {
		return nil
	}
	return jobfence.Argv(jobfence.Options{Egress: r.egressList, EgressSocket: r.egressSock})
}

func (r *run) releasedCmd(dir, command string, env []string, stdout *cappedBuffer) procgroup.Cmd {
	return procgroup.Cmd{Name: "sh", Args: []string{"-c", command}, Fence: r.releaseFence(), Dir: dir, Env: env, Stdout: stdout}
}

// recordBumped records the pins a ready bump run replaced.
func (r *run) recordBumped() {
	if r.released == nil || r.rec.Outcome != runstore.OutcomeReady {
		return
	}
	r.rec.Bumped = nil
	for _, b := range r.spec.ReleaseBump {
		for _, in := range r.spec.PublicationInputs {
			if in.Name != b.Name {
				continue
			}
			bumped := runstore.Bump{Name: in.Name, From: in.Version, To: r.released[in.Name], By: runstore.BumpByReleased}
			if bumped.To == "" {
				bumped.By = runstore.BumpByAgent
			}
			r.rec.Bumped = append(r.rec.Bumped, bumped)
		}
	}
}
