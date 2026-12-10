package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/image"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// refreshTarget is the repository as the steps after the base step see it:
// the local config re-read (the base step recorded base_images), the
// checkout's fugaro.yaml, and the repository's spec.
type refreshTarget struct {
	lc    *localcfg.Config
	cfg   *config.Config
	spec  infra.RepoSpec
	kinds []string // the selected kinds (the plan's), for telling the others apart in the check job's diff
}

// refreshBase is step 2: the images stage alone, for kinds (D5, D6), with
// its own confirmation and its own "No changes". The stage's own rules keep
// a custom or hand-pushed base untouched (it is left alone, never copied
// over); preflight's customBaseRefusal stops the run earlier for the same
// reason, so this is belt and suspenders, not the only guard.
func (r *initRun) refreshBase(ctx context.Context, e *initEngine, kinds []string) error {
	// D1541's fence, at the head of this command's first step: a refresh pins,
	// rebuilds and re-points the project's own images, so an installation that
	// is not managed is refused here, before the base step or anything after it
	// changes a thing. The command opens its clients through newInitClients
	// rather than through the two seams the fence is free at (openCloud,
	// openCloudFor), so it asks for itself; the call is keyed on the running
	// command (r.cmd), which is what leaves a refresh another command drives —
	// `fugaro update`'s checkout stage — to that command's own stop (T3).
	//
	// refusedAsIs, because a fence's refusal is the whole of what the owner
	// reads: the stop message's "stopped at step 2 (base)" tail would account
	// for a run that never started.
	if err := requireManaged(ctx, r.cmd, e.lc); err != nil {
		return &refusedAsIs{err}
	}
	s := newImagesStage(e)
	s.only = kinds
	e.images = s
	st, err := s.Check(ctx)
	if err != nil {
		return err
	}
	if st.State == initflow.Skipped {
		fmt.Fprintf(r.stageDetail(), "  %s\n", st.Detail)
		return nil
	}
	out, err := s.Apply(ctx, initflow.Env{Yes: r.o.yes, Interactive: true})
	if err != nil {
		return err
	}
	// No "base:" label: the detail names what it did already ("base images
	// pinned by digest …"), and the step's own line has just said which step
	// this is.
	fmt.Fprintf(r.stageDetail(), "  %s\n", out.Detail)
	return nil
}

// refreshReload re-reads the local config the base step wrote and computes
// the repository's spec, as fugaro image build does without the
// installation's outputs (a kind the local config has no base for stands in
// with the release's, for the spec only).
func refreshReload(ctx context.Context, p *refreshPlan) (*refreshTarget, error) {
	lc, err := localcfg.Load(p.lcPath)
	if err != nil {
		return nil, userErr("%s: %v", p.lcPath, err)
	}
	// Re-resolved strictly through the shared helper, against this
	// freshly reloaded lc, rather than reused from p.cfg
	// (refreshPreflight's loadCheckoutConfigAt, read lc==nil, flag-blind,
	// and lenient): resolveForBuildFile's own doc comment has why.
	rf, err := resolveForBuildFile(ctx, p.root, lc)
	if err != nil {
		return nil, err
	}
	repoURL, err := checkoutURL(ctx, p.root)
	if err != nil {
		return nil, err
	}
	return refreshTargetFor(lc, p, rf.Cfg, fileSetsBaseBranch(rf), repoURL)
}

// refreshReloadView is refreshReload for a repository the caller read from the
// project's own list: the same target, built from the local config the base step
// just wrote and from the view's own fugaro.yaml and clone URL. Nothing is
// re-resolved against the bucket here — the stage may not make a read of its own
// (R13) — so the file's parse and its git.base_branch answer are the ones the
// plan already holds (p.cfg, p.sets).
func refreshReloadView(ctx context.Context, p *refreshPlan) (*refreshTarget, error) {
	lc, err := localcfg.Load(p.lcPath)
	if err != nil {
		return nil, userErr("%s: %v", p.lcPath, err)
	}
	repoURL, err := p.view.repoURL()
	if err != nil {
		return nil, userErr("%v", err)
	}
	return refreshTargetFor(lc, p, p.cfg, p.sets, repoURL)
}

// refreshTargetFor is the repository as steps 3 and 4 see it: the local config
// (the base step's own write, re-read), the repository's fugaro.yaml, and the
// spec built from them — a kind the local config has no base for standing in
// with the release's, for the spec only.
func refreshTargetFor(lc *localcfg.Config, p *refreshPlan, cfg *config.Config, sets *bool, repoURL string) (*refreshTarget, error) {
	specLC := *lc
	specLC.BaseImages = maps.Clone(lc.BaseImages)
	if specLC.BaseImages == nil {
		specLC.BaseImages = map[string]string{}
	}
	for _, w := range cfg.Workflows {
		kind := w.BaseKind()
		if specLC.BaseImages[kind] == "" {
			ref, err := image.BaseRef(Version)
			if err != nil {
				return nil, userErr("%v", err)
			}
			specLC.BaseImages[kind] = ref
		}
	}
	spec, err := infra.Repo(infra.Inputs{LC: &specLC, Repo: p.repo, Cfg: cfg, FileSetsBaseBranch: sets, RepoURL: repoURL})
	if err != nil {
		return nil, userErr("%v", err)
	}
	return &refreshTarget{lc: lc, cfg: cfg, spec: spec, kinds: p.kinds}, nil
}

// refreshCheckJob is step 3 (D7): the check job's image and
// FUGARO_CHECK_SPEC's base images moved to the local config's, directly,
// after the typed name; no Terraform. PlanCheckJob's own owner check (its
// labels and its spec's repo) refuses a job that is not this repository's
// (ErrCheckJobShape), and a read that fails for any other reason is a
// remote error, never treated as "no job" or "current".
func (r *initRun) refreshCheckJob(ctx context.Context, t *refreshTarget) error {
	// The stage's own result lines (stageDetail) and the block the person reads
	// before the typed name (r.w) go to different writers: what the run reports
	// is its own output, and the diff above the confirmation is the review
	// screen (G1, CL5a).
	w := r.stageDetail()
	c, err := newInitClients(ctx, t.lc)
	if err != nil {
		return err
	}
	u, err := infra.PlanCheckJob(ctx, c, t.lc.GCPProject, t.lc.Region, gcp.CheckJobName(t.spec.Slug),
		infra.CheckJobOwner{Repo: t.spec.Name, Label: t.spec.Label}, t.lc.BaseImages)
	switch {
	case errors.Is(err, infra.ErrCheckJobShape):
		return userErr("%v", err)
	case err != nil:
		return remote(err)
	case u == nil && t.spec.Check != nil:
		// The spec still carries a daily check (a workflow the catalog does
		// not speak for) and the cloud holds none, which after D1900 is the
		// state every such repository is left in: Readiness deploys a check
		// job only where the cloud already holds one (IS2), so no command
		// fixes this and none is named — the remedy the line printed before,
		// `fugaro update`, deploys no check job either.
		fmt.Fprintf(w, "  the daily image check job %s is not deployed, though this repository's spec has one: repo-level images are disabled, so a repository whose cloud holds no check job is given none (nothing was updated)\n", pluginwire.Printable(gcp.CheckJobName(t.spec.Slug)))
		return nil
	case u == nil:
		fmt.Fprintln(w, "  no daily image check job (every workflow has rebuild.check: off): nothing to update")
		return nil
	case !u.Changes():
		fmt.Fprintf(w, "  No changes: the daily image check job already runs from %s\n", pluginwire.Printable(u.NewImage()))
		return nil
	}
	diff, err := checkSpecDiff(u, t.kinds)
	if err != nil {
		return userErr("%v", err)
	}
	fmt.Fprintf(r.w, "  %s: image %s -> %s\n  %s base_images:\n%s  no other field of %s or the job changes; its execution tokens (startExecutionToken, runExecutionToken) are not sent back\n", pluginwire.Printable(u.Job()),
		pluginwire.Printable(u.OldImage()), pluginwire.Printable(u.NewImage()), infra.CheckSpecEnv, diff, infra.CheckSpecEnv)
	if err := r.confirm(fmt.Sprintf("updates the daily image check job %s in place through the Cloud Run Admin API, as you: its image and %s's base images, as listed above; no other field of %s or the job changes; its execution tokens (startExecutionToken, runExecutionToken) are not sent back, and the next fugaro update from this local config is designed to plan no change to it (not yet verified against the real API: see docs/gcp-live-checklist.md Check 30)",
		pluginwire.Printable(u.Job()), infra.CheckSpecEnv, infra.CheckSpecEnv), "the daily image check job was not updated"); err != nil {
		return err
	}
	if err := infra.ApplyCheckJob(ctx, c, u); err != nil {
		return remote(err)
	}
	fmt.Fprintln(w, "  updated the daily image check job")
	return nil
}

// checkSpecDiff lists, per kind, how the update moves FUGARO_CHECK_SPEC's
// base_images ("kind: old -> new", each ref through Printable): the whole
// spec is never printed, because Printable cuts it and base_images is its
// last field. A kind outside the selection that RewriteCheckSpec also moves
// to the local config's value is listed and flagged; a kind that does not
// move is not listed.
func checkSpecDiff(u *infra.CheckJobUpdate, selected []string) (string, error) {
	var old, cur infra.CheckJobSpec
	if err := json.Unmarshal([]byte(u.OldSpec()), &old); err != nil {
		return "", fmt.Errorf("%s: %v", infra.CheckSpecEnv, err)
	}
	if err := json.Unmarshal([]byte(u.NewSpec()), &cur); err != nil {
		return "", fmt.Errorf("%s: %v", infra.CheckSpecEnv, err)
	}
	kinds := map[string]bool{}
	for k := range old.BaseImages {
		kinds[k] = true
	}
	for k := range cur.BaseImages {
		kinds[k] = true
	}
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(kinds)) {
		if old.BaseImages[k] == cur.BaseImages[k] {
			continue
		}
		flag := ""
		if !slices.Contains(selected, k) {
			flag = " (not selected: also moved to the local config's base)"
		}
		fmt.Fprintf(&b, "    %s: %s -> %s%s\n", pluginwire.Printable(k), pluginwire.Printable(old.BaseImages[k]), pluginwire.Printable(cur.BaseImages[k]), flag)
	}
	return b.String(), nil
}

// withNote adds note to err, keeping its exit code.
func withNote(err error, note string) error {
	code := ExitCode(err)
	var ee *ExitError
	if errors.As(err, &ee) {
		err = ee.Err
	}
	return &ExitError{Code: code, Err: fmt.Errorf("%w; %s", err, note)}
}

// builtSoFar adds the workflows already built to err, keeping its exit code.
func builtSoFar(err error, built []string) error {
	list := "none"
	if len(built) > 0 {
		list = strings.Join(built, ", ")
	}
	var ee *ExitError
	if errors.As(err, &ee) {
		return &ExitError{Code: ee.Code, Err: fmt.Errorf("%w; built before this: %s", ee.Err, list)}
	}
	return fmt.Errorf("%w; built before this: %s", err, list)
}

// announceBuild is step 4's line over one billable build, and it asks nothing
// (T4). What stood here was askBuild: the project's name typed at a real
// terminal, or --yes, with the managed gate's admission replacing the typed
// name for a managed project's own sessions. The prompts went with the policy,
// and what bounds the build now is the lease its caller takes immediately
// after this line (openBuildLease, D1543) — where the installation has a
// budget backend to lease against; on one that has none, nothing bounds the
// build but Cloud Build's own timeout, and the lease prints the line that says
// so — and all that is left of the confirmation is the sentence a session reads
// instead of one.
//
// Why an agent's session is still refused here. What replaces a confirmation
// in a coding agent's session is the gate's admission and nothing else (D55,
// initflow.Managed.Removes), so a session that has no admission for THIS build
// is refused exactly as it was before — and refuseRefreshHere's own refusal
// covers every session in a project that is not managed, which is why the zero
// value reaching this line is never a session that could have been admitted.
// The check is defence in depth and it is not decoration: a project that stopped
// being managed between the gate's read and this build arrives here as the zero
// value (managedGate.admit re-reads the mark and revokes its admission), and the
// refusal is what that leaves.
func (r *initRun) announceBuild(what string, g initflow.Managed) error {
	if marker := agentMarker(os.Getenv, r.stdinTerminal()); marker != "" {
		if !g.Removes() {
			return &initflow.AgentError{Marker: marker}
		}
		fmt.Fprintf(r.stageDetail(), "fugaro: %s\n  %s\n", what, initflow.AgentProceeded(marker))
		return nil
	}
	fmt.Fprintf(r.stageDetail(), "fugaro: %s\n", what)
	return nil
}

// refreshCloneJobs was part of step 4: it moved every `checkout: clone`
// workflow's job onto the installation's base image, with no Cloud Build. The
// checkout mode retires (CF2c, D3440): every workflow is baked now, so its job
// is rebuilt from the repository's own derived image in refreshBuilds and
// there is no job to move here. It stays, and stays named, for the converge's
// own citation of it.
func (r *initRun) refreshCloneJobs(ctx context.Context, p *refreshPlan, t *refreshTarget) error {
	return nil
}

// refreshBuilds is step 4 (D8, D9): each selected workflow whose image is
// not built from its current base is rebuilt, after its own announcement
// (announceBuild) and under its own build lease (T4, D1543), from the base the
// local config now records. A refused or failed build stops the loop: the
// builds after it are never submitted. A
// checkout: clone workflow has no build to decide (refreshCloneJobs moves
// its job's image directly instead) and is skipped here.
//
// Two skips come before the rebuilds, and both are the catalog's (IM3, F21):
// a repository the catalog covers runs no image of its own, so the whole step
// has nothing to do and says so; and a workflow of a repository that still
// runs one, whose own job is a catalog entry, needs no rebuild of a tag
// nothing runs. They are the answer infra.NeedsBuild gives for the same
// repository, from the same facts, so the step that builds an image and the
// step that decides whether one is needed cannot disagree (F21).
//
// refreshCloneJobs runs first, but its outcome (including a declined
// confirmation) never stops the baked rebuild offers below: moving a clone
// workflow's job image and rebuilding a baked workflow's are independent
// per-workflow actions, bundled into this one step only because neither
// touches Terraform (review fix: a decline on the clone side used to short-
// circuit the whole step, so a mixed repository's baked rebuilds were never
// even offered). cloneErr is returned only once the baked section below has
// had its own chance to run; a baked-side error, which already carries its
// own "built so far" detail, takes precedence over it.
func (r *initRun) refreshBuilds(ctx context.Context, p *refreshPlan, t *refreshTarget) error {
	w := r.stageDetail()
	// M7, D2312 as amended: a repository a deployed profile admits runs on the
	// project's shared jobs, so the images its workflows need are the
	// project's — the catalog entries, rebuilt per project — and not derived
	// images of its own. Nothing of this step is this repository's to do:
	// there is no per-repository derived image to rebuild, and no per-repository
	// job for refreshCloneJobs to move. F5's first half, and spec decision 3:
	// rebuilding images after a Fugaro update happens per project.
	//
	// The base step before this one is untouched: the base images are the
	// installation's, and the project's catalog entries and its check job are
	// built FROM them whatever a profile admits.
	//
	// The provider is the checkout's own rather than the spec's, and the two
	// are one value in a run (infra.Repo builds the spec's from this one): the
	// mark is a question about the repository this checkout is, and the config
	// is where that is stated, whatever a caller assembled the spec out of.
	//
	// The node is read the way the repository stage of this same run reads it
	// (repoPolicyRead, carried forward from projectpolicy.ShapeFreeFloor up)
	// rather than the way the gates read it (nodePolicy, strict). This stage
	// runs BEFORE the repository stage and before the policy stage that
	// migrates the node, so the node here is the one a release behind wrote —
	// and a strict read refuses one more than a shape-free step behind
	// (ReadsVersion), which is the installation that skipped a release.
	// nodePolicy turns that refusal into nil, SharedRepo(nil) answers "no
	// profile admits this repository", and the step submits and bills the
	// per-repository builds the repository stage of the same run has just
	// stopped applying for. One decision read two ways inside one run cannot
	// disagree: the mark is the repository stage's, so this is the repository
	// stage's read of it (M7, D2312 as amended).
	node, found, err := repoPolicyRead(ctx, t.lc)
	if infra.SharedRepo(repoPolicyInput(t.lc, node, found, err), t.cfg.Git.Provider, t.spec.Name) {
		fmt.Fprintf(w, "  %s runs on the project's shared jobs, so its workflows' images are the project's catalog entries: this run rebuilds none of them (M7, D2312)\n", oneLineCLI(t.spec.Name))
		return nil
	}
	// The shared half of the step, before the baked rebuilds and never
	// stopping them (refreshSharedImages' own comment).
	sharedErr := r.refreshSharedImages(ctx, p, t)
	cloneErr := r.refreshCloneJobs(ctx, p, t)
	// The repository runs no image of its own any more (IM3, D3817): every
	// workflow's job is the project's catalog entry or the installation's base
	// image, and the spec names no registry and no build account for it — so a
	// build submitted from here would be handed an empty one and refused.
	// There is nothing to rebuild, and nothing that could rebuild it. The
	// entries its jobs run are the project's, rebuilt per project (M7's own
	// line above).
	fmt.Fprintf(w, "  %s runs no image of its own (every workflow is a catalog entry or the installation's base image): this run rebuilds none of them\n", oneLineCLI(t.spec.Name))
	return errors.Join(sharedErr, cloneErr)
}
