package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/preflight"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/task"
)

// fugaro image refresh (design image-refresh.md): one repository onto this
// release's base image, in five steps, each with the confirmation it has
// today, or, with --yes, confirmed unattended (2026-10-08 owner decision,
// superseding design decision D2's "no --yes"). The billable build of step 4
// is the one step that asks nothing at all (T4 of docs/no-prompt-policy,
// D1543): its cost is bounded by the lease it takes from the project's budget
// before the submission (image_build_lease.go), not by a question.

// refreshView is the repository a refresh runs for where no working directory
// is its screen: `fugaro update` read it from the project's own list (a view,
// C1) and hands it here, with this run's local project config — the file the
// base step writes and the one before it that a rollback needs. Its fugaro.yaml
// is the file the reader read at the repository's default branch, and the two
// things the refresh otherwise reads off a checkout — the URL the runs clone
// from and whether that file writes git.base_branch itself — are answered from
// the view (viewRepoURL, config.SetsGitBaseBranch), so nothing here reads a
// directory (R6, R10).
type refreshView struct {
	v      repoView
	lc     *localcfg.Config
	lcPath string
	lcOld  []byte
}

// setsBaseBranch is whether the repository's own fugaro.yaml writes
// git.base_branch: the question fileSetsBaseBranch answers for a checkout from
// its resolution's sources, answered here from the bytes the reader read, which
// is the same file (a repository's own value wins over the project's, so the
// source is the file exactly when it writes one).
func (rv *refreshView) setsBaseBranch() *bool {
	sets := config.SetsGitBaseBranch(rv.v.YAML)
	return &sets
}

// repoURL is the URL this repository's runs and builds clone from, where a
// checkout answers with its origin remote (checkoutURL).
func (rv *refreshView) repoURL() (string, error) { return viewRepoURL(rv.lc, rv.v) }

type refreshOptions struct {
	cloud         cloudOptions
	repo          string
	workflows     []string
	imageSource   string
	expectDigests []string
	// yes is --yes (2026-10-08 owner decision, superseding D2 for this
	// command): it confirms every step, with no terminal needed, but never
	// in a coding agent's session.
	yes bool
	// onDivergence is --on-divergence: the choice a shared-image divergence is
	// answered with, named rather than asked (design shared-images.md §5, and
	// the no-prompt policy: this CLI asks nothing). An empty value answers
	// nothing, and a divergence then prints its proposal and stops.
	onDivergence string
	// ask is --ask (the owner's rule of 2026-11-04, and --yes's symmetric
	// half): in a project whose marks say it is managed, where this command
	// asks nothing — the owner's ruling of 2026-11-01 — the flag asks the
	// confirmations it has always asked instead: the typed project's name at
	// steps 2 and 3. Unmanaged, it says so and
	// changes nothing; a run that could not answer refuses rather than
	// proceeding (managed_ask.go). It is refused beside --yes.
	ask bool
	// dir is the checkout to refresh ("" is the working directory). It is read
	// only where view is nil: a refresh for a repository the caller read from
	// the project has no checkout at all.
	dir string
	// view is the repository to refresh where the caller has no checkout for it
	// (U4): the converge's checkout stage passes the view it read, and preflight
	// resolves the repository, its fugaro.yaml and its origin from it instead of
	// from a directory. dir and view are never both set.
	view *refreshView
	// pulled is the run driving this refresh, when one does: the config the
	// refresh selects, or reads from the view, gets that run's pulled project
	// keys in place and the document is not read again.
	pulled *initRun
	// overlay, set by runImageRefresh, puts the agent's view on the local config
	// preflight selected, so the plan is made from what a converge applies.
	overlay func(*localcfg.Config)
	// door is the door this refresh runs under, empty for the command itself:
	// the converge runs the refresh as one of its own steps
	// (init_checkout_upgrade.go's stepCtx), and a step of `fugaro update`'s
	// converge is that door's work with that door's spec — the carry of a
	// default profile the config can no longer compose included (installSpec,
	// init_policy_migrate.go). It travels with the options for the same reason
	// managed does: it is the caller's, and it is the same value at every step
	// of the run.
	door string
	// rerun, when set, is the whole line a stop names instead of again()
	// (the caller's own, which already names the checkout). It is
	// printed as it is: the caller must quote every word with quoteWord
	// (and sanitise what it builds from), as again() does.
	rerun string
	// onPlan, when set, sees the plan once preflight is done, before
	// anything changes. It is READ-ONLY and gets a copy (refreshPlan.snapshot):
	// changing it changes nothing about the run (the caller only needs
	// current()). It fires BEFORE the spec is built (installSpec), which can
	// still fail at step 1, so a caller must take the final state from the error runImageRefresh
	// returns, never from the hook alone.
	onPlan func(*refreshPlan)
	// managed is the gate this run is under: the value openRefreshManaged
	// returned, set by runImageRefresh and nil for every run the gate has
	// nothing to answer — one that is neither a coding agent's session nor a
	// person's own run at a terminal that would be asked. A caller that drives
	// several refreshes in one command sets it before each of them — the
	// converge's checkout stage, with the read it made once for the command
	// (D1015, init_checkout_upgrade.go's refreshGate) — and runImageRefresh
	// reads only where it is nil. It travels with the options rather than as
	// another parameter because it is not a flag and because it is the same
	// value at every step of the run: the plan carries it to step 4
	// (refreshPlan.managed), and preflight uses the installation the gate
	// already read instead of selecting one a second time.
	managed *refreshManaged
	// in is the reader the calling run already reads stdin through, when a run
	// drives this refresh rather than the fugaro image refresh command: the
	// checkout stage of the converge (init_checkout_upgrade.go). A second
	// reader over the same stdin would lose whatever the first one has
	// buffered — an interactive run's typed-ahead input. Nil for the command,
	// which makes its own.
	in io.Reader
	// out is the writer the calling run already prints through, when one drives
	// this refresh: the checkout stage passes its own run's writer
	// (init_checkout_upgrade.go). The refresh is a run of its own here
	// (newInitRun), whose writer is the command's — a writer that draws nothing
	// and asks under a screen somebody else owns — so every line this refresh
	// prints would be written while the converge's spinner kept redrawing the
	// step in flight, over the line just printed and over the prompt under it
	// (G1), a build's own banner and its lease's lines included. Given the caller's
	// writer, each line takes that step down and puts it back, exactly as the
	// stage's own lines do. Nil for the command, whose own writer the refresh
	// uses.
	out io.Writer
	// detail is where the calling run keeps its own account of itself, when one
	// drives this refresh: the converge's stageDetail, so that the plan block
	// below — the review screen of a refresh run as its own command, and one
	// step's own account of itself under a converge — goes where the rest of
	// that account goes (§9.2). Nil for the command, whose plan block is what
	// the person at the terminal reads before the steps.
	detail io.Writer
}

// checkoutName is how a message names the checkout: "this checkout" when
// the working directory is the one, the directory itself (Printable) when
// o.dir sets another, and the repository where the refresh runs for one the
// caller read from the project and there is no checkout to name (o.view).
func (o refreshOptions) checkoutName(root string) string {
	if o.view != nil {
		return "the repository " + pluginwire.Printable(o.view.v.Repo)
	}
	if o.dir == "" {
		return "this checkout"
	}
	return "the checkout " + pluginwire.Printable(root)
}

// again is the command line that reruns this refresh.
func (o refreshOptions) again() string {
	args := []string{selfCommand(), "image", "refresh"}
	if o.repo != "" {
		args = append(args, "--repo", quoteWord(o.repo))
	}
	for _, w := range o.workflows {
		args = append(args, "--workflow", quoteWord(w))
	}
	for _, f := range []struct{ name, v string }{
		{"config", o.cloud.config}, {"project", o.cloud.project}, {"gcp-project", o.cloud.gcpProject},
		{"region", o.cloud.region}, {"image-source", o.imageSource},
	} {
		if f.v != "" {
			args = append(args, "--"+f.name, quoteWord(f.v))
		}
	}
	for _, d := range o.expectDigests {
		args = append(args, "--expect-digest", quoteWord(d))
	}
	if o.onDivergence != "" {
		args = append(args, "--on-divergence", quoteWord(o.onDivergence))
	}
	return strings.Join(args, " ")
}

// checkoutDir is the checkout refresh reads: o.dir, or the working directory.
func (o refreshOptions) checkoutDir() string {
	if o.dir == "" {
		return "."
	}
	return o.dir
}

// rerunLine is what a stop tells the user to rerun.
func (o refreshOptions) rerunLine() string {
	if o.rerun != "" {
		return o.rerun
	}
	return o.again()
}

// refreshPlan is what preflight resolved, printed before anything changes.
type refreshPlan struct {
	root, repo, slug string
	lc               *localcfg.Config
	lcPath           string
	lcOld            []byte
	cfg              *config.Config
	// view is the repository this refresh runs for where the caller read it
	// from the project's own list rather than from a checkout (U4): it is what
	// steps 3 and 4 build the spec from, and nil for a refresh whose screen is
	// a directory.
	view *refreshView
	// sets is whether cfg's own file writes git.base_branch (infra.Inputs'
	// FileSetsBaseBranch), which is what the spec of a repository read from the
	// project is built with: there is no second resolution to read it off, so
	// the plan carries the answer (U4).
	sets *bool
	// load is the loader of the local config steps 3 and 4 re-read (loadView);
	// nil reads the file.
	load             func(ctx context.Context, path string) (*localcfg.Config, error)
	workflows, kinds []string
	// want[kind] is the reference the kind's builds move to, and is set
	// only when that reference is already known offline: the entry the
	// config records when it is already this release's pin or a newer one.
	// A stale kind's pin is a digest through the remote repository, which
	// cannot be computed offline, so want[kind] is "" and step 2 resolves
	// and verifies it (design §5.4's B3).
	want   map[string]string
	atPin  map[string]bool // kinds whose recorded entry already is this release's pin (or a newer one)
	why    map[string]string
	builds []string
	ver    string // the release version this run targets
	yes    bool   // --yes: builds are confirmed without a prompt
	// onDivergence is --on-divergence, carried to step 4 for the shared-image
	// workflows the step refreshes.
	onDivergence string
	// managed is the gate this run is under, and nil for every run that is
	// not a coding agent's session in a managed project (openRefreshManaged):
	// each build is admitted through it, one at a time, and a nil one leaves
	// every build with the confirmation it has today.
	managed *refreshManaged
}

// snapshot is the copy onPlan sees: every slice and map is cloned, and the
// local config and fugaro.yaml are shallow copies (BaseImages cloned), so
// changing it cannot change what the run writes or builds. The nested maps
// of the config copies are shared: the hook is read-only.
func (p *refreshPlan) snapshot() *refreshPlan {
	c := *p
	c.lcOld = slices.Clone(p.lcOld)
	c.workflows, c.kinds, c.builds = slices.Clone(p.workflows), slices.Clone(p.kinds), slices.Clone(p.builds)
	c.want, c.why, c.atPin = maps.Clone(p.want), maps.Clone(p.why), maps.Clone(p.atPin)
	if p.lc != nil {
		lc := *p.lc
		lc.BaseImages = maps.Clone(p.lc.BaseImages)
		c.lc = &lc
	}
	if p.cfg != nil {
		cfg := *p.cfg
		c.cfg = &cfg
	}
	return &c
}

// refusedAsIs marks a refusal that is printed exactly as written, without
// the stop message: the development build (D1) and the custom base (D4)
// refusals say what to do themselves, the second ending with its own rerun.
type refusedAsIs struct{ err error }

func (e *refusedAsIs) Error() string { return e.err.Error() }
func (e *refusedAsIs) Unwrap() error { return e.err }

// noCheckout marks the refusal made outside any checkout: the stop message
// then says to rerun in a checkout of the repository, not "this checkout".
type noCheckout struct {
	err    error
	target string
}

func (e *noCheckout) Error() string { return e.err.Error() }
func (e *noCheckout) Unwrap() error { return e.err }

// refreshPreflight is step 1, read-only: the release, the checkout and its
// origin, the local config listing the repository, the selected workflows
// and their kinds, the custom-base stop (D4), and each workflow's verdict
// from its build record (the only cloud read).
func refreshPreflight(ctx context.Context, o refreshOptions, iopts *initOptions) (*refreshPlan, error) {
	ver := releaseVersion()
	if ver == "" {
		return nil, releaseRefusal()
	}
	// --repo, resolved before the checkout is looked for: where o.repo is a
	// path -- or is neither owner/name nor one -- the refusal below would
	// otherwise name the value as it was typed, and a value that reaches a
	// --repo may have been meant for another flag. o itself is left alone, so
	// the rerun line (again) repeats the flag as the caller wrote it.
	repoFlag := o.repo
	if repoFlag != "" {
		var err error
		if repoFlag, err = repoArg(ctx, o.cloud, repoFlag); err != nil {
			return nil, err
		}
	}
	if _, err := gitRead(ctx, o.checkoutDir(), "rev-parse", "--show-toplevel"); err != nil {
		target := "the repository"
		if repoFlag != "" {
			target = pluginwire.Printable(repoFlag)
		}
		dirName := "this directory"
		if o.dir != "" {
			dirName = "the directory " + pluginwire.Printable(o.dir)
		}
		return nil, &noCheckout{target: target, err: userErr("fugaro image refresh reads fugaro.yaml and the origin from the repository's checkout, and %s is not in one: run it in a checkout of %s", dirName, target)}
	}
	root, cfg, err := loadCheckoutConfigAt(ctx, o.checkoutDir())
	if err != nil {
		return nil, err
	}
	repo, err := checkoutRepo(ctx, root)
	if err != nil {
		return nil, err
	}
	if repoFlag != "" {
		want, err := task.CanonicalRepo(repoFlag)
		if err != nil {
			// repoArg answers with owner/name either way, so this is the shape
			// fold and nothing more; its error doesn't quote its input.
			return nil, userErr("--repo: %v", err)
		}
		if got, err := task.CanonicalRepo(repo); err != nil || got != want {
			return nil, userErr("--repo %s is not %s's origin (%s): run it in a checkout of %s", pluginwire.Printable(repoFlag), o.checkoutName(root), pluginwire.Printable(repo), pluginwire.Printable(repoFlag))
		}
	}
	// The gate's own read already selected this installation, and it is the
	// same selection this command acts on: it is used rather than made twice so
	// that the header, the --region override and the config file read are one
	// read, and so that no second selection can answer with another project
	// than the one the plan was judged against.
	var lc *localcfg.Config
	var lcPath string
	var old []byte
	if m := o.managed; m != nil {
		lc, lcPath, old = m.lc, m.lcPath, m.lcOld
	} else if lc, lcPath, old, err = loadRepoConfig(ctx, iopts, root); err != nil {
		return nil, err
	}
	if o.overlay != nil {
		o.overlay(lc)
	}
	for _, c := range preflight.Environment(os.Getenv, lc.GCPProject) {
		if !c.OK {
			return nil, userErr("%s; %s", c.Problem, c.Fix)
		}
	}
	if oi, ok := readOrigin(ctx, root); !ok || !repoKnown(lc, oi) {
		return nil, userErr("%s is not one of project %s's repositories in the local config, and fugaro image refresh never onboards a repository: onboard it with fugaro update in %s first", pluginwire.Printable(repo), lc.Name, o.checkoutName(root))
	}
	return preflightPlan(ctx, o, root, lc, lcPath, old, cfg, repo, ver)
}

// refreshPreflightView is step 1 for a repository the caller read from the
// project's own list (refreshOptions.view): the same plan as refreshPreflight,
// from the view's fugaro.yaml and this machine's local-config entry for it,
// and never from a working directory (R6, R10). The repository's entry is
// required and its provider must be one this machine knows, because the region,
// the registry host, the image names and the build's clone URL are all read
// from them (V1, D3350): a repository without one is the checkout stage's line
// to report, never a refresh started on a guess.
func refreshPreflightView(ctx context.Context, o refreshOptions, rv *refreshView) (*refreshPlan, error) {
	ver := releaseVersion()
	if ver == "" {
		return nil, releaseRefusal()
	}
	repo := rv.v.Repo
	if _, err := task.CanonicalRepo(repo); err != nil {
		return nil, userErr("%s is not a repository this refresh can build: %v", pluginwire.Printable(repo), err)
	}
	if _, err := rv.repoURL(); err != nil {
		return nil, userErr("%v", err)
	}
	for _, c := range preflight.Environment(os.Getenv, rv.lc.GCPProject) {
		if !c.OK {
			return nil, userErr("%s; %s", c.Problem, c.Fix)
		}
	}
	p, err := preflightPlan(ctx, o, "", rv.lc, rv.lcPath, rv.lcOld, rv.v.Cfg, repo, ver)
	if err != nil {
		return nil, err
	}
	p.view, p.sets = rv, rv.setsBaseBranch()
	return p, nil
}

// releaseRefusal is the refusal a development build gets: this release has no
// published base images for a repository to be pinned to. One function, since
// the checkout and the view ask it of the same run (U4).
func releaseRefusal() error {
	return &refusedAsIs{userErr("fugaro image refresh pins this release's base images through the remote repository, and this is a development build (%s) with none published: use a release build, or build a base from a checkout and point at it with fugaro update --base-image KIND=<tag>", Version)}
}

// preflightPlan is the whole of the plan past the repository's own files: the
// selected workflows and their kinds, the custom-base stop, and each workflow's
// verdict from its build record (the one cloud read of a refresh). It is one
// function for the checkout and for the view so that the two answer the same
// question about the same repository (R6); root is the checkout the plan prints
// for, "" for a repository the run read from the project and has no directory
// for.
func preflightPlan(ctx context.Context, o refreshOptions, root string, lc *localcfg.Config, lcPath string, old []byte, cfg *config.Config, repo, ver string) (*refreshPlan, error) {
	all := slices.Sorted(maps.Keys(cfg.Workflows))
	wfs := all
	if len(o.workflows) > 0 {
		for _, w := range o.workflows {
			if _, ok := cfg.Workflows[w]; !ok {
				return nil, userErr("fugaro.yaml has no workflow %q (it has: %s)", w, strings.Join(all, ", "))
			}
		}
		wfs = slices.Compact(slices.Sorted(slices.Values(o.workflows)))
	}
	set := map[string]bool{}
	for _, w := range wfs {
		set[cfg.Workflows[w].BaseKind()] = true
	}
	kinds := slices.Sorted(maps.Keys(set))
	host, err := infra.RegistryHost(lc)
	if err != nil {
		return nil, userErr("%v", err)
	}
	var custom []string
	for _, k := range kinds {
		if cur := lc.BaseImage(k); cur != "" && !isManaged(cur, host, k, baseOwner(lc)) {
			custom = append(custom, k)
		}
	}
	if len(custom) > 0 {
		return nil, &refusedAsIs{customBaseRefusal(lc, lcPath, custom, o.rerunLine())}
	}
	slug, err := task.Slug(cfg.Git.Provider, repo)
	if err != nil {
		return nil, userErr("%v", err)
	}
	p := &refreshPlan{root: root, repo: repo, slug: slug, lc: lc, lcPath: lcPath, lcOld: old, cfg: cfg,
		workflows: wfs, kinds: kinds, want: map[string]string{}, atPin: map[string]bool{}, why: map[string]string{}, ver: ver, yes: o.yes, onDivergence: o.onDivergence, managed: o.managed}
	for _, k := range kinds {
		var ref string
		if ref, p.atPin[k], err = refreshBase(lc, k, ver); err != nil {
			return nil, err
		}
		if p.atPin[k] {
			p.want[k] = ref
		}
	}
	for _, w := range wfs {
		kind := cfg.Workflows[w].BaseKind()
		rec, err := readRefreshRecord(ctx, lc, slug, w)
		if err != nil {
			return nil, err
		}
		build, why := refreshVerdict(rec, p.want[kind], p.ver, host, kind, baseOwner(lc))
		p.why[w] = why
		if build {
			p.builds = append(p.builds, w)
		}
	}
	return p, nil
}

// print is the whole plan (design: kinds, the check job, the builds),
// before anything changes.
func (p *refreshPlan) print(w io.Writer) {
	fmt.Fprintf(w, "fugaro image refresh of %s (project %s, GCP project %s), workflows %s:\n", p.repo, p.lc.Name, p.lc.GCPProject, strings.Join(p.workflows, ", "))
	fmt.Fprintln(w, "  1. preflight: done (nothing changed)")
	for _, k := range p.kinds {
		if p.atPin[k] {
			fmt.Fprintf(w, "  2. base %s: %s (already this release's pin, or a newer one kept as it is: nothing is resolved and nothing is copied)\n", k, p.want[k])
			continue
		}
		fmt.Fprintf(w, "  2. base %s: this release's base image is resolved at its -pinned tag, its signature is verified, and base_images.%s is pinned to the digest the remote repository serves (nothing is copied; step 2 prints the reference and confirms it)\n", k, k)
	}
	fmt.Fprintln(w, "  3. the daily image check job: its image and FUGARO_CHECK_SPEC's base images follow the local config's, through the Cloud Run Admin API after its own confirmation (no Terraform; No changes when current)")
	fmt.Fprintf(w, "  4. builds: %d of %d workflow(s), each billable and asking no confirmation: each one leases its estimated cost from this project's budget before it is submitted, and a build the cap has no room for is refused with the command that raises it (in observe mode it is recorded and submitted all the same)\n",
		len(p.builds), len(p.workflows))
	for _, wf := range p.workflows {
		fmt.Fprintf(w, "     %s: %s\n", wf, p.why[wf])
	}
	if p.root != "" {
		fmt.Fprintln(w, "  5. then, if this checkout's fugaro.yaml lacks gcp_project: the fugaro project repos add <owner/name> command to run next (fugaro image refresh never writes fugaro.yaml)")
	}
}

// current: nothing for steps 2 and 4 to do, since every kind already records
// the base it moves to and no workflow needs a build. Step 3 still reads the
// check job.
func (p *refreshPlan) current() bool {
	if len(p.builds) > 0 {
		return false
	}
	for _, k := range p.kinds {
		if !p.atPin[k] {
			return false
		}
	}
	return true
}

func newImageRefreshCmd() *cobra.Command {
	var o refreshOptions
	cmd := &cobra.Command{
		Use:   "refresh",
		Short: "Move a repository onto this release's base image: pin it, point the daily image check job at it, rebuild what is stale",
		Long: "Run it in the checkout of an onboarded repository: every step that asks is\n" +
			"confirmed at a real terminal, and a run with no terminal (a coding agent's\n" +
			"session, a pipe) needs --yes, which answers those steps itself.\n\n" +
			"It prints the whole plan first, then, each step with its own confirmation:\n" +
			"(2) resolves this release's base image of each selected workflow's kind at\n" +
			"its -pinned tag, verifies its cosign signature, reads the digest back\n" +
			"through the installation's remote repository and pins base_images.<kind> to\n" +
			"it, as fugaro update --base does (nothing is copied);\n" +
			"(3) points the repository's daily image check job at it (its image and\n" +
			"FUGARO_CHECK_SPEC's base images) through the Cloud Run Admin API, with no\n" +
			"Terraform; (4) rebuilds each selected workflow whose build record says it\n" +
			"was built from another base, or that has no build record or one that\n" +
			"cannot be read, each billable and asking no confirmation: it leases its\n" +
			"estimated cost from the project's budget before it is submitted, and a build\n" +
			"the cap has no room for is refused with the command that raises it — an\n" +
			"installation with no budget backend (budget.rtdb_url unset) has no lease to\n" +
			"take, and its builds are submitted uncounted);\n" +
			"(5) names fugaro project repos add <owner/name> when fugaro.yaml lacks gcp_project.\n\n" +
			"A base_images entry that is neither this release's pin nor a release image\n" +
			"an earlier fugaro copied (a development or hand-pushed image) stops it\n" +
			"before anything changes, whoever is there: remove the entry from the local\n" +
			"config, then rerun. It never\n" +
			"writes fugaro.yaml, never onboards a repository and never runs Terraform. There\n" +
			"is still no --json or --plan-only. A run that stops says which steps\n" +
			"finished and what to rerun; a rerun skips\n" +
			"what is done. Exit codes: 0 done, 1 a refusal or a confirmation not given,\n" +
			"2 a cloud failure.\n\n" +
			"Only --yes confirms the steps that ask — the base pin and the check-job\n" +
			"update — so a run with no terminal and no --yes leaves them for you and says\n" +
			"so;\n" +
			"the billable builds ask nothing in any session, and it is the budget lease\n" +
			"each of them takes that bounds them, where the installation has a budget\n" +
			"backend at all (with none, no build leases anything and none is counted).\n" +
			"Read the printed plan's build count first. A custom, dev or hand-pushed\n" +
			"base image is refused with the one-line fix; there is still no --json or\n" +
			"--plan-only.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if repoImagesOff {
				return repoImagesRemoved()
			}
			return runImageRefresh(cmd, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.repo, "repo", "", "owner/name (or a path inside its checkout) of the repository; it must be this checkout's origin (refresh reads fugaro.yaml from the checkout)")
	f.StringArrayVar(&o.workflows, "workflow", nil, "a workflow to refresh (repeatable; default: every workflow in fugaro.yaml)")
	f.StringVar(&o.imageSource, "image-source", "", "the registry and owner the release base images come from, as for the converge (default ghcr.io/dimipaun)")
	f.StringArrayVar(&o.expectDigests, "expect-digest", nil, "cross-check the digest of a base image's release signature, KIND=sha256:<hex>, as for the converge (repeatable)")
	f.StringVar(&o.onDivergence, "on-divergence", "", "the choice a shared-image divergence is answered with, where the image this repository's job is on does not hold the set its checkout resolves: fork (build an image for this set), adopt=<owner/name> (move onto the image that repository is on, when it holds this set in full) or pin (keep the image it is on, and warn). With no flag the refresh prints the proposal and stops, and no build runs")
	f.BoolVar(&o.ask, "ask", false, "in a project whose marks say it is managed, ask the confirmations this run would otherwise skip (the project's name typed at each step that asks) instead of applying on the gate's verdict: a managed project asks nothing by default, and this is the flag that puts the questions back. It cannot restore a confirmation the billable builds no longer have: those ask nothing in any session, and each leases its cost from the project's budget where the installation has one. Refused where nobody can answer them (a coding agent's session, a pipe); a no-op with a sentence in a project that is not managed")
	addCloudFlags(cmd, &o.cloud)
	return cmd
}

// refreshNeedsATerminal is decision D2 as the no-prompt policy and the
// ground-rules lift leave it: a refresh asks for the project's name at each
// step that asks, so anything but a real terminal is refused here, before
// anything else runs (git, the credentials, the network). --yes answers every
// step itself and needs no terminal (it may run from CI or a script), and the
// billable builds ask nothing either way (T4). A coding agent's session is
// admitted like any other: what stands in for a confirmation there is the
// managed gate's admission of each build, asked where the build is
// (announceBuild). There is still no --json or --plan-only.
func refreshNeedsATerminal(cmd *cobra.Command, yes bool) error {
	if yes || agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())) != "" {
		return nil
	}
	if !stdinIsTerminal(cmd.InOrStdin()) {
		return userErr("fugaro image refresh asks for the project's name at each step that asks, so it needs a real terminal: %s", initflow.NoTerminalAdvice)
	}
	return nil
}

// refreshStepNames are step 1 to 4's names, for refreshStopped.
var refreshStepNames = []string{"preflight", "base", "check job", "builds"}

// refreshStopped is decision D12: the step's own error and exit code, which
// steps finished, and the line to rerun (every flag kept: o.rerunLine). A
// rerun line a caller passes in (the converge's checkout stage) already names
// the checkout, so no "in this checkout" follows it.
func refreshStopped(step int, done []string, o refreshOptions, err error) error {
	var as *refusedAsIs
	if errors.As(err, &as) {
		return as.err
	}
	where := " in " + o.checkoutName(o.dir)
	var nc *noCheckout
	switch {
	case o.rerun != "":
		where = ""
	case errors.As(err, &nc):
		where = " in a checkout of " + nc.target
	}
	finished := "none"
	if len(done) > 0 {
		finished = strings.Join(done, ", ")
	}
	return &ExitError{Code: ExitCode(err), Err: fmt.Errorf("%w; fugaro image refresh stopped at step %d (%s), steps finished: %s; once that is fixed, rerun %s%s: finished steps say No changes",
		err, step, refreshStepNames[step-1], finished, o.rerunLine(), where)}
}

// refreshStepLines are steps 2 to 4 as they are printed: the name the reporter
// gives the step, and the header line this command printed for it before it
// had a reporter. The two live together so a caller-driven refresh's header
// and this command's step line cannot drift apart, and so the number in the
// stop sentence (refreshStepNames) stays the same step.
var refreshStepLines = []struct{ name, header string }{
	{"base", "step 2, base:"},
	{"check job", "step 3, the daily image check job:"},
	{"builds", "step 4, builds:"},
}

// refreshStep is one of steps 2 to 4 as one run prints it. A refresh this
// command owns (refreshOptions.out is nil) prints the reporter's step: one
// line, at the step's end, and nothing else on the default view (D1354). A
// refresh a caller drives — the converge's checkout stage, through the cloud
// step — prints the header line it has always printed: that run owns the
// screen and has an account of its own, this refresh is one stage of it, and
// its reporter is the caller's (CL5b), so no second account is opened beside
// it.
type refreshStep struct {
	r      *initRun
	name   string
	header string
	step   *report.Step
}

func (s *refreshStep) open() {
	if s.r.rep == nil {
		fmt.Fprintln(s.r.stageDetail(), s.header)
		return
	}
	s.step = s.r.rep.Step(s.name)
}

// end ends the step with the stage's error, and prints nothing at all for a
// caller-driven run: its steps are the caller's own.
func (s *refreshStep) end(err error) {
	if s.step == nil {
		return
	}
	if err != nil {
		s.step.Failed(err, nil)
		return
	}
	s.step.Done("")
}

// refreshSteps are steps 2 to 4; tests replace newRefreshSteps so the
// command's own order and stop-message logic can be tested without the
// cloud.
type refreshSteps struct {
	base     func(ctx context.Context) error
	reload   func(ctx context.Context) (*refreshTarget, error)
	checkJob func(ctx context.Context, t *refreshTarget) error
	builds   func(ctx context.Context, t *refreshTarget) error
}

var newRefreshSteps = func(r *initRun, e *initEngine, p *refreshPlan) refreshSteps {
	p.load = r.loadView
	return refreshSteps{
		base: func(ctx context.Context) error { return r.refreshBase(ctx, e, p.kinds) },
		reload: func(ctx context.Context) (*refreshTarget, error) {
			if p.view != nil {
				return refreshReloadView(ctx, p)
			}
			return refreshReload(ctx, p)
		},
		checkJob: func(ctx context.Context, t *refreshTarget) error { return r.refreshCheckJob(ctx, t) },
		builds:   func(ctx context.Context, t *refreshTarget) error { return r.refreshBuilds(ctx, p, t) },
	}
}

// refreshAnchorNote is step 5 (D10): the next command when the checkout
// lacks gcp_project; refresh never writes it.
func refreshAnchorNote(ctx context.Context, w io.Writer, root, here string, lc *localcfg.Config) {
	co, err := checkoutProject(ctx, root)
	if err != nil {
		return
	}
	if repo, ok := needsAnchorHint(ctx, co, lc); ok {
		fmt.Fprintf(w, "next: run fugaro project repos add %s in %s to add the gcp_project line to fugaro.yaml (it checks the images first; fugaro image refresh never writes fugaro.yaml)\n", repo, here)
	}
}

// refreshInitOptions is the run options a refresh's own read and steps are made
// with, from the options the caller gave: one function so that a caller reading
// the gate for a refresh it drives (the converge's checkout stage) asks it of
// the same flags runImageRefresh would have asked it of, and a second copy of
// this literal cannot drift from it.
func refreshInitOptions(o refreshOptions) *initOptions {
	return &initOptions{cloud: o.cloud, imageSource: o.imageSource, expectDigests: o.expectDigests, yes: o.yes, ask: o.ask, door: o.door}
}

// lockRefreshDoor takes the locks of the command's own refresh. A refresh a
// converge drives (it hands its own writer) runs under that run's lease, which
// a second one would find held and which its release would give back (F25).
func (r *initRun) lockRefreshDoor(ctx context.Context, lc *localcfg.Config, o refreshOptions) (func(), error) {
	if o.out != nil {
		return func() {}, nil
	}
	r.leaseCommand = "fugaro image refresh"
	// lockDoor and not lockTheDoor: a refresh runs no Terraform, so it must not
	// newly need the binary.
	unlock, err := r.lockDoor(ctx, lc, true)
	if err != nil {
		// As written: the stop message would carry the refusal past a line.
		return nil, &refusedAsIs{err}
	}
	return unlock, nil
}

func runImageRefresh(cmd *cobra.Command, o refreshOptions) error {
	ctx := cmd.Context()
	// A leak first, before anything opens the cloud: GODEBUG is read before
	// main runs and cannot be unset in time, and the gate's own read below is a
	// cloud call carrying the operator's credentials, so a session that would
	// make Go print those requests is refused before any of them is made. It is
	// the order `fugaro managed` and `fugaro credentials serve` already use.
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return err
	}
	// yes carries --yes to r.confirm/r.ask (steps 2 and 3). Step 4 consumes
	// it no longer: the billable builds ask nothing in any session (T4), and a
	// build is bounded by the lease it takes, not by an answer. The steps
	// behind r.confirm/r.ask ask the gate beside it: in a managed project's own
	// terminal the marks are read and the typed name is replaced
	// (refreshManaged.asksNothing, and r.refresh below).
	iopts := refreshInitOptions(o)
	// The gate's read, unless the caller already made it: the converge's
	// checkout stage refreshes every repository of the project, and D1015's one
	// read per command is one read for that command, so the stage hands each
	// refresh the answer it read for the first (init_checkout_upgrade.go's
	// refreshGate). A caller that made none — the command itself, and every
	// helper of a test — leaves this nil and pays for its own.
	if o.managed == nil {
		o.managed = openRefreshManaged(ctx, cmd, o, iopts)
	}
	// --ask answers for the marks, and it answers before the command's own
	// refusal: the flag's whole rule is that a managed project's confirmations
	// asked for where nobody can answer them are a refusal and never a
	// proceed, and that refusal has to be this flag's sentence rather than the
	// one a run without it would have read (managed_ask.go). Nothing is
	// applied by either.
	if err := askDecide(cmd.OutOrStdout(), askFlags{ask: o.ask}, o.managed != nil, askConditions(cmd, false, false)); err != nil {
		return err
	}
	if err := refreshNeedsATerminal(cmd, o.yes); err != nil {
		return err
	}
	r := newInitRun(cmd, iopts)
	// The steps that are not builds ask the run whether the gate has taken
	// their confirmation (r.ask, refreshManaged.asksNothing): the read above is
	// the whole of the permission there, and a nil one is every other session.
	r.refresh = o.managed
	if o.in != nil {
		// The caller's reader, not a second one over the same stdin: see
		// refreshOptions.in.
		r.in = o.in
	}
	if o.out != nil {
		// The caller's writer, not the command's own: see refreshOptions.out.
		r.w = runWriter{r: r, out: o.out}
	}
	if o.detail != nil {
		// The caller's account of its own steps: see refreshOptions.detail.
		r.detail = o.detail
	}
	var p *refreshPlan
	var err error
	if o.view == nil {
		o.overlay = func(lc *localcfg.Config) {
			if o.pulled != nil {
				r.adoptView(o.pulled, lc)
				return
			}
			r.pullAgentView(lc)
			r.lc = lc
		}
	}
	if o.view != nil {
		// A refresh for a repository the caller read from the project: no
		// working directory is its screen (R6, R10).
		p, err = refreshPreflightView(ctx, o, o.view)
	} else {
		p, err = refreshPreflight(ctx, o, iopts)
	}
	if err != nil {
		return refreshStopped(1, nil, o, err)
	}
	// The hook fires before the spec is built, which can still fail at step 1:
	// a caller takes the final state from the returned error, not the hook.
	if o.onPlan != nil {
		o.onPlan(p.snapshot())
	}
	if o.pulled != nil {
		r.adoptView(o.pulled, p.lc)
	}
	r.setProject(p.lc)
	unlock, err := r.lockRefreshDoor(ctx, p.lc, o)
	if err != nil {
		return err
	}
	defer unlock()
	// The spec of the door this refresh runs under: installSpec is
	// installOptions for the command's own door (a refresh that is nobody's
	// step carries nothing), and the carry of a default profile the config can
	// no longer compose for the converge's (init_policy_migrate.go).
	r.settlePublishedCatalog(ctx, p.lc)
	spec, err := installOptions(iopts, p.lc)
	if err != nil {
		return refreshStopped(1, nil, o, err)
	}
	// The same local-config path goes to the engine, where step 2 (the
	// images stage) records the new base, and to step 3's reload, which
	// reads it back: p.lcPath, both times.
	e := &initEngine{r: r, lc: p.lc, spec: spec, path: p.lcPath, old: p.lcOld}
	// This command's account and log (D1352, D1354), opened here where its work
	// starts: a run stopped above — a session that would make Go print the
	// operator's requests, --ask's refusal, the gate's, preflight's, a local
	// config this step cannot use — files no log, not even an empty one, and
	// prints no step line. The plan below is the review screen and not part of
	// the run's own output, so it reaches the log with nothing either way.
	if o.out == nil {
		sr := stepRunFor(cmd, "image-refresh", cmd.OutOrStdout())
		defer sr.close()
		r.rep, r.repLog = sr.rep, sr.log
	}
	pw := r.w
	if o.detail != nil {
		pw = o.detail
	}
	p.print(pw)
	s := newRefreshSteps(r, e, p)
	step := func(i int) *refreshStep {
		return &refreshStep{r: r, name: refreshStepLines[i].name, header: refreshStepLines[i].header}
	}
	base, checkJob, builds := step(0), step(1), step(2)
	done := []string{"preflight"}
	base.open()
	if err := s.base(ctx); err != nil {
		base.end(err)
		return refreshStopped(2, done, o, err)
	}
	base.end(nil)
	done = append(done, "base")
	checkJob.open()
	t, err := s.reload(ctx)
	if err == nil {
		err = s.checkJob(ctx, t)
	}
	if err != nil {
		checkJob.end(err)
		return refreshStopped(3, done, o, err)
	}
	checkJob.end(nil)
	done = append(done, "check job")
	builds.open()
	if err := s.builds(ctx, t); err != nil {
		builds.end(err)
		return refreshStopped(4, done, o, err)
	}
	builds.end(nil)
	// The note stays on the screen — it is the next command for this checkout —
	// and goes into the run's log beside it, which is the run's full output
	// (D1352).
	note := sayThrough(r.rep, r.w)
	if p.root != "" {
		// Step 5 is the checkout's own: it names fugaro.yaml, which a refresh
		// for a repository read from the project never wrote and cannot place.
		refreshAnchorNote(ctx, note, p.root, o.checkoutName(p.root), t.lc)
	}
	if r.rep == nil {
		// A refresh a caller drives is one stage of that run: its own line says
		// this refresh is done, where the reporter's closing line says it for
		// this command.
		fmt.Fprintf(r.stageDetail(), "fugaro image refresh of %s is done\n", p.repo)
	}
	return nil
}
