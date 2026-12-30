package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/repourl"
	"github.com/spf13/cobra"
)

// cloudState is the cloud step's state as read from local files only.
type cloudState int

const (
	cloudCurrent cloudState = iota // every kind's base_images entry is this release's base, or a newer copy
	cloudStale                     // a kind's entry is missing or an older release's
	cloudBlocked                   // a custom base: the refresh would stop with its one-line fix
	cloudNotHere                   // by U9 only: no fugaro.yaml, a teammate checkout (no local config), not onboarded, a development build
	cloudFailed                    // anything else that stops the refresh (a bad fugaro.yaml or origin, an unreadable config, a registry or base error): a failure, not a skip
)

type cloudVerdict struct {
	state  cloudState
	repo   string
	reason string // one line, safe to print
}

// resolveCloudRepo is the local-only prefix cloudCheck and jobConfigCopyNote
// share: root's fugaro.yaml and the local project config, resolved without the
// registry or a job, and no credentials; the project's bucket is read only in
// an agent session, for the published view. Production reaches the checkout
// branch only outside the cloud step (which runs with u.view or u.check set),
// and that read is not pinned to the update's generation (pullAgentView
// ignores configPinFrom). v is non-nil when
// resolution itself is the answer (cloudFailed, or one of U9's cloudNotHere
// skips: a development build, no fugaro.yaml, a teammate checkout, a
// repository not onboarded); the other return values are only valid when v
// is nil.
//
// loadCheckoutResolved also resolves the checkout's project layer
// (layered-config.md): Offline: true keeps that resolution to the local
// cache (decision L13), never the bucket itself, so an anchored checkout
// with no cached layer leaves it unknown rather than reading one for real;
// the project layer's own values, when cached, still apply normally.
func resolveCloudRepo(ctx context.Context, root string, co cloudOptions) (rf resolvedFile, lc *localcfg.Config, lcPath, repo, host string, v *cloudVerdict) {
	co.stderr = func() io.Writer { return io.Discard } // the caller prints the per-checkout line
	failed := func(repo string, err error) *cloudVerdict {
		return &cloudVerdict{state: cloudFailed, repo: repo, reason: oneLine(err.Error())}
	}
	if releaseVersion() == "" {
		return resolvedFile{}, nil, "", "", "", &cloudVerdict{state: cloudNotHere, reason: "a development build has no release base image to move to"}
	}
	if _, err := os.Stat(filepath.Join(root, "fugaro.yaml")); errors.Is(err, os.ErrNotExist) {
		return resolvedFile{}, nil, "", "", "", &cloudVerdict{state: cloudNotHere, reason: "no fugaro.yaml yet, so no job image to refresh"}
	}
	_, rf, err := loadCheckoutResolved(ctx, root, nil, layerOptions{Lenient: true, Offline: true})
	if err != nil {
		return resolvedFile{}, nil, "", "", "", failed("", err)
	}
	repo, err = checkoutRepo(ctx, root)
	if err != nil {
		return resolvedFile{}, nil, "", "", "", failed("", err)
	}
	lc, lcPath, _, err = loadRepoConfig(ctx, &initOptions{cloud: co}, root)
	if err != nil {
		var se *localcfg.SelectError
		if checkoutNamesProject(ctx, root) && (errors.As(err, &se) || errors.Is(err, localcfg.ErrMissing)) {
			return resolvedFile{}, nil, "", repo, "", &cloudVerdict{state: cloudNotHere, repo: repo, reason: "no local project config selects this checkout (" + oneLine(err.Error()) + "): the cloud step is for the operator who set the project up"}
		}
		return resolvedFile{}, nil, "", "", "", failed(repo, err)
	}
	view := &cobra.Command{}
	view.SetContext(ctx)
	if lc, err = newInitRun(view, &initOptions{}).viewOf(lc); err != nil {
		return resolvedFile{}, nil, "", "", "", failed(repo, err)
	}
	oi, ok := readOrigin(ctx, root)
	if !ok {
		return resolvedFile{}, nil, "", "", "", failed(repo, errors.New("cannot read the checkout's origin"))
	}
	if !repoKnown(lc, oi) {
		return resolvedFile{}, nil, "", repo, "", &cloudVerdict{state: cloudNotHere, repo: repo, reason: fmt.Sprintf("%s is not onboarded to project %s, so it has no job image yet", pluginwire.Printable(repo), lc.Name)}
	}
	host, err = infra.RegistryHost(lc)
	if err != nil {
		return resolvedFile{}, nil, "", "", "", failed(repo, err)
	}
	return rf, lc, lcPath, repo, host, nil
}

// cloudCheck is the cloud step's state from a checkout's fugaro.yaml and the
// local project config alone: never the registry or a job, and no credentials;
// an agent session also reads the published document, once (fugaro update --check, and the skips of the cloud step). It
// cannot see a build that failed after the base moved: build records live in
// the bucket. It prints nothing; rerun is the command line a blocked reason
// tells the user to run again ("" is the bare fugaro update).
func cloudCheck(ctx context.Context, root string, co cloudOptions, rerun string) cloudVerdict {
	rf, lc, lcPath, repo, _, v := resolveCloudRepo(ctx, root, co)
	if v != nil {
		return *v
	}
	return repoCloudCheck(lc, lcPath, repo, rf.Cfg, rerun)
}

// repoCloudCheck is cloudCheck's rule for one repository whose fugaro.yaml and
// local-config entry a caller already has: the staleness test the checkout
// stage plans every repository of the project with, and the one U10 reads,
// offline — the local config's recorded base against this release's, and never
// a build record, so a build that failed after the base moved is invisible
// here. cfg is the repository's default-branch fugaro.yaml as the reader parsed
// it (a view's Cfg, C1); lcPath is the local config's own path, which a custom
// base's fix names. It prints nothing; rerun is the command line a blocked
// reason tells the user to run again ("" is the bare fugaro update).
func repoCloudCheck(lc *localcfg.Config, lcPath, repo string, cfg *config.Config, rerun string) cloudVerdict {
	if releaseVersion() == "" {
		return cloudVerdict{state: cloudNotHere, repo: repo, reason: "a development build has no release base image to move to"}
	}
	if lc == nil || cfg == nil {
		return cloudVerdict{state: cloudNotHere, repo: repo, reason: "no fugaro.yaml on its default branch, so no job image to refresh"}
	}
	if rerun == "" {
		rerun = selfCommand() + " update"
	}
	host, err := infra.RegistryHost(lc)
	if err != nil {
		return cloudVerdict{state: cloudFailed, repo: repo, reason: oneLine(err.Error())}
	}
	ver := releaseVersion()
	set := map[string]bool{}
	for _, w := range cfg.Workflows {
		set[w.BaseKind()] = true
	}
	var custom, stale []string
	for _, k := range slices.Sorted(maps.Keys(set)) {
		cur := lc.BaseImage(k)
		if cur != "" && !isManaged(cur, host, k, baseOwner(lc)) {
			custom = append(custom, k)
			continue
		}
		// currentness, not a value: the pin is a digest through the remote
		// repository and cannot be computed offline (design §5.4's B3). An
		// installation whose entry is the OLD shape at this very version —
		// the copy an earlier CLI made — is stale, and must be, or the
		// migration would silently never happen on the path most users take.
		if _, current, err := refreshBase(lc, k, ver); err != nil {
			return cloudVerdict{state: cloudFailed, repo: repo, reason: oneLine(err.Error())}
		} else if !current {
			was := "none recorded"
			if cur != "" {
				was = pluginwire.Printable(cur)
			}
			stale = append(stale, fmt.Sprintf("%s: %s; this release pins it by digest through %s/%s", k, was, lc.GCPProject, infra.GhcrRegistry))
		}
	}
	switch {
	case len(custom) > 0:
		return cloudVerdict{state: cloudBlocked, repo: repo, reason: oneLine(customBaseRefusal(lc, lcPath, custom, rerun).Error())}
	case len(stale) > 0:
		return cloudVerdict{state: cloudStale, repo: repo, reason: "base images to move: " + strings.Join(stale, "; ")}
	}
	return cloudVerdict{state: cloudCurrent, repo: repo, reason: "the local config records this release's base image for every workflow's kind (--check reads no build record: a build that failed after the base moved shows only when fugaro update runs the cloud step)"}
}

// checkJobCopyCaveat is --check's note on the job's config copy
// (jobConfigCopyNote): --check makes no cloud call, so, unlike a real cloud
// step, it can never tell whether the deployed job's copy of the local
// project config is stale in either direction (docs/multi-model.md "Then run
// `fugaro update`"). It is printed whenever a real cloud step would run
// (cloudStep), whatever the local config currently holds: an owner who just
// removed every provider locally still needs to know the job might still
// carry the old ones, which --check cannot see either.
const checkJobCopyCaveat = "fugaro update --check makes no cloud call, so it cannot tell whether a deployed job's config copy is stale; fugaro update converges it"

// jobConfigCopyTimeout bounds the cloud work jobConfigCopyNote does: the same
// risk layerBucketTimeout (layer_resolve.go) guards against for the project
// layer's own bucket read. A package var so a test can shorten it.
var jobConfigCopyTimeout = 30 * time.Second

// jobConfigCopyNote is the cloud step's extra report, after a real refresh:
// what stopped the repository's job config from being checked. A repository
// spec names no per-workflow job (J5d-b9), so there is no deployed copy to
// compare, and "" is the ordinary answer: that, and every U9 skip
// (cloudNotHere). resolveCloudRepo's own cloudFailed says so with its reason
// (already one line and safe to print); a real error past that point says so
// with a fixed, never-the-error's-own-text reason, since the error could carry
// a URL or, from an underlying client, a token.
func jobConfigCopyNote(ctx context.Context, root string, co cloudOptions) (line, detail string) {
	rf, lc, _, repo, _, v := resolveCloudRepo(ctx, root, co)
	if v != nil {
		if v.state == cloudFailed {
			return couldNotCheckJobConfigCopy(v.reason)
		}
		return "", "" // a U9 skip (cloudNotHere): nothing to check here
	}
	repoURL, err := checkoutURL(ctx, root)
	if err != nil {
		return couldNotCheckJobConfigCopy("cannot read the checkout's origin")
	}
	return jobConfigCopyNoteFor(ctx, lc, repo, rf.Cfg, fileSetsBaseBranch(rf), repoURL)
}

// jobConfigCopyNoteFor is jobConfigCopyNote for one repository whose fugaro.yaml
// the caller already has: the rows of the note below, for a checkout and for a
// repository read from the project's own list alike (a view, U4/R6), so the two
// say the same thing about the same job. sets is whether that file writes
// git.base_branch itself (config.SetsGitBaseBranch, what infra.Inputs carries).
// It answers a pair: line is the one short sentence a person reads (D1354's
// one line per step, and the laconic budget), and detail is the whole account,
// which goes to the log and to --json and never to the terminal.
func jobConfigCopyNoteFor(ctx context.Context, lc *localcfg.Config, repo string, cfg *config.Config, sets *bool, repoURL string) (line, detail string) {
	names := slices.Sorted(maps.Keys(cfg.Workflows))
	if len(names) == 0 {
		return "", ""
	}
	// jobConfigCopyNote is an advisory extra on an otherwise-successful
	// cloud step, not the thing the operator ran for (the same risk
	// layerBucketTimeout guards against for the project layer's own bucket
	// read): a flaky or offline network must not hang the whole command in
	// a client retry loop just to report on something optional.
	cctx, cancel := context.WithTimeout(ctx, jobConfigCopyTimeout)
	defer cancel()
	env, err := openCloudFor(cctx, lc)
	if err != nil {
		return couldNotCheckJobConfigCopy("cannot connect to the cloud")
	}
	defer env.Close()
	if lc.Backend() != backend.CloudRun {
		return "", ""
	}
	for _, name := range names {
		if _, err := infra.Workflow(infra.Inputs{LC: lc, Repo: repo, Cfg: cfg, FileSetsBaseBranch: sets, RepoURL: repoURL}, name); err != nil {
			return couldNotCheckJobConfigCopy("cannot compute the repository's spec from the local config")
		}
	}
	return "", ""
}

// printJobConfigCopyNote puts the note's one line on the terminal and its whole
// account in the log (detailOut, which is the terminal too where a run has no
// log).
func printJobConfigCopyNote(u *stepCtx, line, detail string) {
	if line == "" {
		return
	}
	if detail != "" && detail != line {
		fmt.Fprintf(u.detailOut(), "note: %s\n", detail)
	}
	fmt.Fprintf(u.w, "note: %s\n", line)
}

// couldNotCheckJobConfigCopy is jobConfigCopyNote's note when a real error
// (not "no job yet") stops it from comparing the copies: a fixed, per-step
// reason, never the error's own text, so nothing it might carry (a bucket or
// API URL, a client's wrapped token) can reach the terminal through it.
func couldNotCheckJobConfigCopy(reason string) (line, detail string) {
	line = "could not check the job's config copy (" + reason + ")"
	return line, line + "; its providers, model_prices, budget and other owner-only settings may be stale without this saying so"
}

// checkoutNamesProject: root's fugaro.yaml gives a valid project name, so a
// selection that fails for want of a local config is the teammate's case
// (U9), not a broken fugaro.yaml.
func checkoutNamesProject(ctx context.Context, root string) bool {
	co, err := checkoutProject(ctx, root)
	return err == nil && co != nil && config.ProjectNameRE.MatchString(co.Project)
}

// viewEntry is this machine's local-config entry for a view's repository. Every
// per-repository fact a build needs — the provider, the base branch, the
// workflows, the GitHub App — is read from it, and the region, the registry host
// and the image names come from the config it belongs to, so a repository the
// config does not list is one this machine cannot build (V1, D3350): `fugaro
// update` names it and leaves its build to the owner.
func viewEntry(lc *localcfg.Config, v repoView) (localcfg.Repo, bool) {
	if lc == nil {
		return localcfg.Repo{}, false
	}
	e, ok := lc.Repos[repoConfigKey(lc, v.Repo)]
	return e, ok
}

// viewProvider is the git provider a view's build clones through: the local
// config's entry for this repository, which is what the build's secret and slug
// are resolved from, and the repository's own answer where the entry names none
// (localcfg.Repo.Provider's own rule, which the reader already applied).
func viewProvider(lc *localcfg.Config, v repoView) string {
	if e, ok := viewEntry(lc, v); ok && e.Provider != "" {
		return e.Provider
	}
	return v.Provider
}

// viewRepoURL is the URL a view's runs and builds clone from, where a checkout
// answers with its origin remote (checkoutURL): the provider's own host and the
// canonical owner/name. A repository whose provider this machine does not know
// has no URL, and the caller reports it (V1) rather than guessing a host
// (repourl.CloneURL refuses one, which is why it is asked and not built here).
func viewRepoURL(lc *localcfg.Config, v repoView) (string, error) {
	return repourl.CloneURL(viewProvider(lc, v), v.Repo, "")
}

// cloudStep is fugaro image refresh for the checkout's repository, in this
// process (runImageRefresh, decision U16). `--check` reports cloudCheck's
// state without running the refresh. A coding agent's session is admitted like
// any other run (AG5c, D3425): the step reads its verdict and runs the refresh,
// whose own fences are what bound it — the gate's per-build admission, and the
// refusal of a step that would ask for a name nobody there can type. Otherwise
// (a real run, or --check) a real local-file error (cloudFailed) stops the
// checkout: a failure, not a skip; where there is nothing to refresh from here
// (cloudNotHere, U9) the step is skipped.
//
// For a repository the run read from the project's list rather than from a
// directory — the checkout stage's own call, u.view — the same step runs for
// that repository: same verdict (repoCloudCheck), same refresh, and its
// screen is the view and not a checkout (viewCloudStep).
func cloudStep(ctx context.Context, u *stepCtx) stepResult {
	if u.check != nil {
		// `fugaro update --check`'s own shape (U10): the project's own list,
		// not a checkout, and no build record anywhere in it.
		return checkCloudStep(ctx, u)
	}
	if u.view != nil {
		return viewCloudStep(ctx, u)
	}
	verdict := func() (cloudVerdict, *stepResult) {
		v := cloudCheck(ctx, u.loc.Root, u.o.refresh.cloud, u.o.again(u.loc.Root))
		if v.state == cloudFailed {
			return v, &stepResult{state: stepFailed, code: ExitUserError, reason: v.reason}
		}
		return v, nil
	}
	if u.o.check {
		v, failed := verdict()
		if failed != nil {
			return *failed
		}
		if v.state != cloudNotHere {
			fmt.Fprintf(u.w, "note: %s\n", checkJobCopyCaveat)
		}
		switch v.state {
		case cloudCurrent:
			return stepResult{state: stepCurrent, reason: v.reason}
		case cloudStale, cloudBlocked:
			return stepResult{state: stepStale, reason: v.reason}
		}
		return stepResult{state: stepSkipped, reason: v.reason}
	}
	v, failed := verdict()
	if failed != nil {
		return *failed
	}
	if v.state == cloudNotHere {
		return stepResult{state: stepSkipped, reason: v.reason}
	}
	ro := u.o.refresh
	ro.dir, ro.yes, ro.rerun = u.loc.Root, u.o.yes, u.o.again(u.loc.Root)
	// This checkout is this step's screen, not the refresh's own: the refresh is
	// one stage of this run, so it is handed this run's writer — what it prints
	// takes the step in flight down and puts it back (G1) — and it prints the
	// headers and the closing line it has always printed rather than an account
	// of its own beside this run's (refreshStep, refreshOptions.out).
	ro.out = u.w
	var plan *refreshPlan
	ro.onPlan = func(p *refreshPlan) { plan = p }
	if err := runImageRefresh(u.cmd, ro); err != nil {
		return stepResult{state: stepFailed, code: ExitCode(err), reason: oneLine(err.Error())}
	}
	line, detail := jobConfigCopyNote(ctx, u.loc.Root, u.o.refresh.cloud)
	printJobConfigCopyNote(u, line, detail)
	if plan != nil && plan.current() {
		return stepResult{state: stepCurrent, reason: "no base image to pin"}
	}
	return stepResult{state: stepDone, reason: "the repository is on this release's base image"}
}

// viewCloudStep is cloudStep for the repository the run read (u.view): the same
// verdict, the same refresh and the same lines, resolved from the view's
// fugaro.yaml and its local-config entry instead of from a checkout — no
// working directory is read anywhere in it (C1, R10). `--check` answers the
// offline verdict, which is what it can answer without a checkout either: its
// build records live in the bucket, and the caller that wants them reads them
// through the apply (the stage's own check does, checkoutBehind).
func viewCloudStep(ctx context.Context, u *stepCtx) stepResult {
	rv := u.view
	verdict := func() (cloudVerdict, *stepResult) {
		v := repoCloudCheck(rv.lc, rv.lcPath, rv.v.Repo, rv.v.Cfg, u.cloudRerun())
		if v.state == cloudFailed {
			return v, &stepResult{state: stepFailed, code: ExitUserError, reason: v.reason}
		}
		return v, nil
	}
	if u.o.check {
		v, failed := verdict()
		if failed != nil {
			return *failed
		}
		if v.state != cloudNotHere {
			fmt.Fprintf(u.w, "note: %s\n", checkJobCopyCaveat)
		}
		switch v.state {
		case cloudCurrent:
			return stepResult{state: stepCurrent, reason: v.reason}
		case cloudStale, cloudBlocked:
			return stepResult{state: stepStale, reason: v.reason}
		}
		return stepResult{state: stepSkipped, reason: v.reason}
	}
	v, failed := verdict()
	if failed != nil {
		return *failed
	}
	if v.state == cloudNotHere {
		return stepResult{state: stepSkipped, reason: v.reason}
	}
	// The refresh is the one the checkout path runs, with the view where the
	// checkout was (refreshOptions.view): its plan is the same plan, and the
	// job-config note after it is the same note, from the repository's own
	// fugaro.yaml and the URL its runs clone from.
	repoURL, err := rv.repoURL()
	if err != nil {
		return stepResult{state: stepFailed, code: ExitUserError, reason: oneLine(err.Error())}
	}
	ro := viewRefreshOptions(u, rv)
	ro.rerun, ro.out = u.cloudRerun(), u.w
	var plan *refreshPlan
	ro.onPlan = func(p *refreshPlan) { plan = p }
	if err := runImageRefresh(u.cmd, ro); err != nil {
		return stepResult{state: stepFailed, code: ExitCode(err), reason: oneLine(err.Error())}
	}
	line, detail := jobConfigCopyNoteFor(ctx, rv.lc, rv.v.Repo, rv.v.Cfg, rv.setsBaseBranch(), repoURL)
	printJobConfigCopyNote(u, line, detail)
	if plan != nil && plan.current() {
		return stepResult{state: stepCurrent, reason: "no base image to pin"}
	}
	return stepResult{state: stepDone, reason: "the repository is on this release's base image"}
}

// viewRefreshOptions is the refresh viewCloudStep runs for the repository it
// carries, as far as the options decide anything: the view the caller read and
// this run's --yes, which is what the step's own copy of them would have been.
// It is one function because the stage's gate read (refreshGate) has to be made
// from the same options runImageRefresh would have read it from, and a second
// copy of these two lines is the copy that drifts.
func viewRefreshOptions(u *stepCtx, rv *refreshView) refreshOptions {
	ro := u.o.refresh
	ro.view, ro.yes = rv, u.o.yes
	return ro
}

// cloudCommand is the command that really runs the cloud half on the screen
// this step is on: this run's flags for the checkout it was handed, and, where
// the step holds no checkout at all — a repository the run read from the
// project's own list (U4), or the stage's line for a session that may not run
// any of them — this door by itself, which is the line that re-reads every
// repository of the project. Naming a checkout that the step never read (an
// empty --repo) would print a command that cannot run.
func (u *stepCtx) cloudCommand() string {
	if u.view != nil || u.loc.Root == "" {
		return u.o.cloudLineView()
	}
	return u.o.cloudLine(u.loc.Root)
}

// cloudRerun is cloudCommand with this run's own --check kept: the line a
// blocked reason tells the user to run again, which is what reruns the same
// question in the same mode.
func (u *stepCtx) cloudRerun() string {
	if u.view != nil || u.loc.Root == "" {
		return u.o.againView()
	}
	return u.o.again(u.loc.Root)
}

// cloudLine is the command that runs the cloud step for root in the user's
// own terminal: this run's flags without --check. It is one line and not two —
// the pair that once ran the same step with and without the flag that answered
// its confirmations is one command now that the flag is gone (T11), and a
// refusal that named the same line twice would be read as two ways of doing
// one thing.
func (o stepOptions) cloudLine(root string) string {
	c := o
	c.check = false
	return c.again(root)
}

// cloudLineView is cloudLine for a step whose screen is the project's own
// repositories rather than a checkout: the same command with no --repo, which
// is the line that re-reads every repository (againView).
func (o stepOptions) cloudLineView() string {
	c := o
	c.check = false
	return c.againView()
}
