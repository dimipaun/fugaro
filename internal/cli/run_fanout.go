package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// fanOutExcludes are the flags that name or continue one run, or a set of
// linked ones: a fan-out is fresh independent runs, one per repository.
var fanOutExcludes = []string{"change-set", "pr", "attempts", "run-id", "retry", "continues", "plan-task"}

func fanOutRefusal(cmd *cobra.Command, o *runOptions) error {
	for _, name := range fanOutExcludes {
		if cmd.Flags().Changed(name) {
			return userErr("--fan-out launches fresh independent runs; it takes no --%s", name)
		}
	}
	if len(o.repos) == 0 && len(o.repoGlobs) == 0 {
		return userErr("--fan-out needs repositories: give --repo or --repo-glob")
	}
	return nil
}

// runFanOut launches one independent run per selected repository under one
// batch label. Everything that can refuse a member is judged for all of them
// before the first run starts; a failure after that names what launched and
// cancels nothing, as a change set does.
func runFanOut(ctx context.Context, cmd *cobra.Command, env *cloudEnv, o *runOptions, text string, total time.Duration) error {
	warn := cmd.ErrOrStderr()
	ctx = withServiceReadCache(ctx)
	repos := make([]string, len(o.repos))
	for i, r := range o.repos {
		var err error
		if repos[i], err = repoArg(ctx, o.cloud, r); err != nil {
			return err
		}
	}
	db, err := newBudgetClient(ctx, env.lc.Budget.RTDBURL, env.lc.Endpoints.NoAuth)
	if err != nil {
		return err
	}
	// newReposView's own rows, without the run-history read its Seen half makes:
	// a fan-out selects among the enrolled repositories only.
	allow, cat, imap, projectBase, err := reposViewAllowOf(ctx, env.lc, db)
	if err != nil {
		return err
	}
	_, keys := reposViewLocalOf(env.lc)
	view := &reposView{Allow: allow}
	for _, name := range reposViewRowNames(allow, keys) {
		view.Repos = append(view.Repos, reposViewRowOf(ctx, env.lc, cat, imap, projectBase, name, keys[name], allow))
	}
	members, err := selectFanOut(view, repos, o.repoGlobs)
	if err != nil {
		return err
	}
	n := len(members)
	if err := fanOutDistinct(members); err != nil {
		return err
	}
	for _, c := range members {
		for _, ctxRepo := range contextBareNames(o.contextRepos) {
			if cr, _ := task.CanonicalRepo(ctxRepo); cr == projectpolicy.RepoName(c) {
				return userErr("%s is both a consumer of this fan-out and a --context repository; a run never reads itself as context", c)
			}
		}
	}
	// Once for the launch: every member shares o and reads this commit.
	if len(o.contextRepos) > 0 {
		kind, err := fanOutContextKind(members)
		if err != nil {
			return err
		}
		if o.contextRepos, err = pinContextRefs(ctx, kind, o.contextRepos, contextReadOf(env.lc), func(l string) { fmt.Fprintln(warn, l) }); err != nil {
			return err
		}
	}
	plans := make([]*attemptPlan, n)
	slugs := make([]string, n)
	specs := make([]*task.Spec, n)
	used := make(map[string]bool, n)
	for i, c := range members {
		o.repo = projectpolicy.RepoName(c)
		if plans[i], err = resolveAttemptPlan(ctx, env, o, total, warn, false); err != nil {
			return fmt.Errorf("fan-out member %s: %w", c, err)
		}
		warnTaskCutsBranch(warn, text, plans[i].ref)
		if slugs[i], specs[i], err = buildUniqueAttemptSpec(plans[i], o, text, used); err != nil {
			return err
		}
		used[specs[i].RunID] = true
	}
	batch := o.batch
	if batch == "" {
		batch = "fanout-" + specs[0].RunID
	}
	for i, spec := range specs {
		spec.Batch = batch
		spec.ContextRepos = slices.Clone(o.contextRepos)
		if err := spec.Validate(); err != nil {
			return userErr("%v", err)
		}
		if spec.TitleLine() == "" {
			return userErr("fan-out member %s has no title: start the brief with \"# Task: <title>\" or pass --title", members[i])
		}
	}
	for i := range specs {
		if err := env.holdGateOf(ctx, slugs[i], plans[i].repo); err != nil {
			return err
		}
	}
	for i := range specs {
		o.repo = plans[i].repo
		if err := planTaskDuplicate(ctx, env, o, slugs[i], plans[i].repo, specs[i].RunID, warn); err != nil {
			return fmt.Errorf("fan-out member %s: %w", members[i], err)
		}
		if err := fanOutGates(ctx, env, o, slugs[i], specs[i]); err != nil {
			return fmt.Errorf("fan-out member %s: %w", members[i], err)
		}
		noteRigorRequest(ctx, o, plans[i].repo, warn)
	}
	if err := checkMaxParallelFor(ctx, env, n, "--fan-out"); err != nil {
		return err
	}
	for i := range specs {
		o.repo = plans[i].repo
		if err := env.budgetPrecheck(ctx, slugs[i], specs[i], warn); err != nil {
			return fmt.Errorf("fan-out member %s: %w", members[i], err)
		}
	}
	rep, sink := reporterFor(cmd, "run", nil)
	if sink != nil {
		defer func() { _ = sink.Close() }()
	}
	out := loggedOut(cmd.OutOrStdout(), sink)
	results := make([]launchResult, 0, n)
	for i := range specs {
		o.repo = plans[i].repo
		step := rep.Step(fmt.Sprintf("launch %d of %d (%s)", i+1, n, members[i]))
		res, err := launchFanOutMember(ctx, env, o, slugs[i], specs[i], warn)
		if err == nil && res.Status == "already-launched" {
			err = fmt.Errorf("run %s was already launched, not by this fan-out", task.ShortRun(oneLine(res.Run)))
		}
		if err != nil {
			failStep(rep, step, err)
			return fanOutFailure(members, results, i, batch, err)
		}
		step.Done(launchWhat(res))
		if !o.asJSON {
			if err := launchDetail(out, res); err != nil {
				return err
			}
		}
		results = append(results, res)
	}
	if o.asJSON {
		if err := printBatch(out, batch, n, false, results); err != nil {
			return err
		}
	}
	fmt.Fprintf(warn, "batch %s: %d runs (fugaro runs ls --batch %s)\n", batch, n, batch)
	rep.Summary()
	return nil
}

// fanOutGates is the per-repository block a single launch passes, run on a
// copy of the member's task as finishLaunch will write it, so a refusal comes
// before the first run. The launch judges them again, so a gap here costs a
// late refusal, never a skipped gate.
func fanOutGates(ctx context.Context, env *cloudEnv, o *runOptions, slug string, spec *task.Spec) error {
	c := *spec
	if o.engine != "" {
		c.Engine = o.engine
	}
	if o.security {
		c.Security = true
	}
	if o.reviewLevels != nil {
		c.ReviewLevels = o.reviewLevels
	}
	ctx = withLaunchDocument(ctx, c.Repo, c.Ref)
	if _, err := embedProjectLayer(ctx, env, &c, io.Discard); err != nil {
		return err
	}
	canon := make([]string, len(c.ContextRepos))
	for i, e := range c.ContextRepos {
		r, sha := task.SplitContextEntry(e)
		canon[i], _ = task.CanonicalRepo(r)
		if sha != "" {
			canon[i] += "@" + sha
		}
	}
	c.ContextRepos = canon
	attachFree := *o
	attachFree.attach = nil
	compression, known := compressionRequested(ctx, env, &c)
	if o.noCompression && !known {
		return userErr("--no-compression: the launcher cannot read %s's fugaro.yaml at %s to know whether compression is on; run from a checkout that has the ref, or drop the flag", c.Repo, c.Ref)
	}
	if err := chainLimitGate(ctx, env, o, &c, false, io.Discard); err != nil {
		return err
	}
	// Read here with o, so the member's own launch reads it no second time.
	if err := knownFailuresGate(ctx, env, o, slug, &c, io.Discard); err != nil {
		return err
	}
	s := runstore.Open(env.bucket.Bucket, slug, c.RunID)
	_, err := freshLaunchGates(ctx, env, &attachFree, slug, s, &c, compression || c.CompressionOff, io.Discard, true)
	return err
}

// launchFanOutMember is finishLaunch's call for one member; a test swaps it to
// fail a chosen member. The budget was judged for all members beforehand.
var launchFanOutMember = func(ctx context.Context, env *cloudEnv, o *runOptions, slug string, spec *task.Spec, warn io.Writer) (launchResult, error) {
	return finishLaunch(ctx, env, o, slug, spec, false, false, warn, true)
}

func fanOutFailure(members []string, results []launchResult, i int, batch string, err error) error {
	what := "nothing was launched"
	if len(results) > 0 {
		ids := make([]string, len(results))
		for j, r := range results {
			ids[j] = task.ShortRun(r.RunID)
		}
		what = "launched " + strings.Join(ids, ", ") + " (batch " + batch + "); none cancelled"
	}
	return fmt.Errorf("fan-out member %d of %d (%s): %w; %s", i+1, len(members), members[i], err, what)
}

// fanOutDistinct refuses two members of one owner/name: a run is launched by
// owner/name, so the provider would be dropped and one repository launched twice.
func fanOutDistinct(members []string) error {
	byName := map[string]string{}
	for _, c := range members {
		name := projectpolicy.RepoName(c)
		if other, ok := byName[name]; ok {
			return userErr("%s and %s are one owner/name on two providers, and a run is launched by owner/name: name one with --repo and narrow the glob", other, c)
		}
		byName[name] = c
	}
	return nil
}

// fanOutContextKind is the one provider every member runs on, which is the
// host a context ref is read from; a mixed fan-out has no such host.
func fanOutContextKind(members []string) (string, error) {
	kind, _, _ := strings.Cut(members[0], "/")
	for _, c := range members[1:] {
		if k, _, _ := strings.Cut(c, "/"); k != kind {
			return "", userErr("--context in a fan-out needs one provider: %s and %s are on two", members[0], c)
		}
	}
	return kind, nil
}
