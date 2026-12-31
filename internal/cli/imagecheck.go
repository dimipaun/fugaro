package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// What the check job talks to. Production leaves them as they are; tests
// point them at fakes.
var (
	// checkOpenBucket opens the runs bucket (FUGARO_BUCKET).
	checkOpenBucket = blobx.Open
	// checkEndpoints are the check job's API endpoints (the real ones).
	checkEndpoints gcp.Endpoints
	// checkRegistry reads image digests: Artifact Registry with ADC, any
	// other registry anonymously.
	checkRegistry = func() *imagecheck.Registry { return &imagecheck.Registry{} }
	// checkLocalEnv is git's environment for the local check's clone.
	checkLocalEnv = os.Environ
)

type imageCheckOptions struct {
	cloud                 cloudOptions
	workflow              string
	job, catalog          bool
	force, dryRun, asJSON bool
}

func newImageCheckCmd() *cobra.Command {
	var o imageCheckOptions
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Decide whether each workflow's image needs a rebuild (the daily check; locally it only prints the decision)",
		Long: "Evaluate the rebuild triggers of the repository's workflows against the head of\n" +
			"its base branch: a blobless clone, the build record in the runs bucket, and the\n" +
			"base image's digest.\n\n" +
			"Run from a checkout, it uses your own git access and ADC and only prints each\n" +
			"workflow's decision: it never submits a build (--dry-run is accepted, and is what\n" +
			"it always does). Start a rebuild with fugaro image build.\n\n" +
			"With --job the repository's own check job is gone (D3817): this prints a\n" +
			"notice and exits 0, and the project's catalog check job is the one\n" +
			"--job --catalog runs.\n\n" +
			"With --job --catalog it is the project's catalog check job instead (D1148): one\n" +
			"run of the project's own job, reading its spec from " + catalogCheckSpecEnv + ",\n" +
			"deciding every entry of the project's image catalog and submitting at most one\n" +
			"Cloud Build per entry that fires, as the project's build identity.\n" +
			"It writes builds/<slug>/catalog/<entry>/check.json and logs one JSON line per\n" +
			"entry it decides (an entry a prebuilt image answers has nothing to build).",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if o.catalog && !o.job {
				return userErr("--catalog decides the project's image catalog, which is the project's own check job's work (fugaro image check --job --catalog); from a checkout, fugaro image ls lists the entries and fugaro image build <entry> builds one")
			}
			if o.catalog {
				if err := refuseJobSubmission(o, "the project's catalog"); err != nil {
					return err
				}
				return runImageCheckCatalogJob(cmd, o)
			}
			if o.job {
				return repoImagesCheckJobGone(cmd.OutOrStdout())
			}
			if repoImagesOff {
				return repoImagesRemoved()
			}
			return runImageCheckLocal(cmd, o)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&o.job, "job", false, "run as a Cloud Run job: with --catalog the project's catalog check job; the repository's own daily check job is gone")
	f.BoolVar(&o.catalog, "catalog", false, "with --job: run as the project's catalog check job (reads "+catalogCheckSpecEnv+"; submits one rebuild per changed entry)")
	f.StringVar(&o.workflow, "workflow", "", "check only this workflow")
	f.BoolVar(&o.force, "force", false, "decide rebuild whatever the triggers say (with --job: a build is submitted)")
	f.BoolVar(&o.dryRun, "dry-run", false, "never submit a build (locally the check never does anyway)")
	f.BoolVar(&o.asJSON, "json", false, "print machine-readable output (locally; the job always logs JSON)")
	addCloudFlags(cmd, &o.cloud)
	return cmd
}

// checkTarget is one repository's check: what every workflow's decision
// is made against.
type checkTarget struct {
	slug     string
	bucket   *blobx.Bucket
	builder  *gcp.Builder
	registry *imagecheck.Registry
	tree     *imagecheck.GitTree
	cfg      *config.Config // head's fugaro.yaml
	rs       infra.RepoSpec
	// bases are the base images a build is given, by base kind, and
	// baseDigests their digests now (a kind is missing when its digest
	// couldn't be read).
	bases, baseDigests map[string]string
	// salt is the template salt of a build this check would submit; ""
	// leaves it out of the comparison.
	salt  string
	force bool
	now   time.Time
	warn  func(string)
}

// readBaseDigests reads the digest of each base image, leaving out (with a
// warning) the kind whose digest can't be read: its base trigger is skipped.
func (c *checkTarget) readBaseDigests(ctx context.Context) {
	c.baseDigests = map[string]string{}
	for _, kind := range slices.Sorted(maps.Keys(c.bases)) {
		d, err := c.registry.Digest(ctx, c.bases[kind])
		if err != nil {
			c.warn(fmt.Sprintf("could not read the %s base image's digest (%s); its base trigger is skipped", kind, oneLine(err.Error())))
			continue
		}
		c.baseDigests[kind] = d
	}
}

// evaluation is one workflow's decision and what it was made from.
type evaluation struct {
	d          imagecheck.Decision
	prev       *imagecheck.CheckState
	prevRaw    []byte
	prevGen    int64
	prevExists bool
	// prevUnreadable: check.json exists but doesn't parse. It is left as
	// it is, for a human to look at.
	prevUnreadable bool
	// lastStatus is the status of prev's build as read now, "" if none.
	lastStatus string
}

// evaluate reads what workflow name's decision needs and decides. An
// error is a failure to read, which the caller reports as check-failed.
func (c *checkTarget) evaluate(ctx context.Context, name string) (evaluation, error) {
	var ev evaluation
	recKey := imagecheck.RecordKey(c.slug, name)
	var rec *imagecheck.Record
	data, _, err := c.bucket.Read(ctx, recKey)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
	case err != nil:
		return ev, fmt.Errorf("reading %s: %w", recKey, err)
	default:
		if rec, err = imagecheck.ParseRecord(data); err != nil {
			// The build's gate replaces an unreadable record.
			c.warn(fmt.Sprintf("%s is unreadable (%v); treating it as missing", recKey, err))
			rec = nil
		}
	}
	checkKey := imagecheck.CheckKey(c.slug, name)
	ev.prevRaw, ev.prevGen, err = c.bucket.Read(ctx, checkKey)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
	case err != nil:
		return ev, fmt.Errorf("reading %s: %w", checkKey, err)
	default:
		ev.prevExists = true
		if ev.prev, err = imagecheck.ParseCheckState(ev.prevRaw); err != nil {
			// It holds the back-off state: without it a build known to fail
			// could be submitted again. Fail safe, and leave it for a human.
			ev.prevUnreadable = true
			return ev, fmt.Errorf("%s is unreadable (%v), and holds the last rebuild's state: nothing is submitted until it is fixed or deleted", checkKey, err)
		}
	}
	if p := ev.prev; p != nil && p.BuildID != "" {
		if imagecheck.FinalBuild(p.LastBuildStatus) {
			ev.lastStatus = p.LastBuildStatus
		} else {
			ev.lastStatus, err = c.builder.Status(ctx, p.BuildID)
			switch {
			case errors.Is(err, gcp.ErrBuildNotFound):
				c.warn(fmt.Sprintf("the last rebuild %s of %s is unknown to Cloud Build", p.BuildID, name))
				ev.lastStatus = ""
			case err != nil:
				return ev, err
			}
		}
	}
	kind := c.cfg.Workflows[name].BaseKind()
	in := imagecheck.Inputs{
		Config: c.cfg, Workflow: name, Record: rec, LastCheck: ev.prev, LastBuildStatus: ev.lastStatus,
		Head: c.tree.Head(), Tree: c.tree, Changed: c.tree.Changed,
		BaseRef: c.bases[kind], BaseDigest: c.baseDigests[kind], TemplateSalt: c.salt,
		Now: c.now, Rebuild: c.cfg.Workflows[name].Rebuild.Defaults(), Force: c.force,
	}
	image := gcp.ImageName(c.rs.RegistryPath, c.slug, name)
	switch d, err := c.registry.AMD64Digest(ctx, image+":latest"); {
	case errors.Is(err, imagecheck.ErrManifestUnknown):
		in.LatestMissing = true
	case err != nil:
		c.warn(fmt.Sprintf("could not read %s:latest (%s)", image, oneLine(err.Error())))
	default:
		in.LatestDigest = d
	}
	if rec != nil {
		if in.BuiltCommitReachable, err = c.tree.IsAncestor(rec.SourceCommit); err != nil {
			return ev, fmt.Errorf("is the built commit %s on the branch: %w", rec.SourceCommit, err)
		}
	}
	ev.d = imagecheck.Decide(ctx, in)
	return ev, nil
}

// checkedWorkflows are head's workflows whose rebuild.check is not off. Every
// workflow is baked now (CF2c, D3440), so each has a derived image to rebuild.
func checkedWorkflows(cfg *config.Config) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(cfg.Workflows)) {
		if cfg.Workflows[name].Rebuild.Defaults().Check != "off" {
			out = append(out, name)
		}
	}
	return out
}

// readHeadConfig reads head's fugaro.yaml and resolves it over the project
// layer o finds (docs/layered-config/spec.md §8): fugaro image check run
// locally, with the operator's own access (lc). The check job does not call
// this: it goes through jobHeadConfig -> resolveHeadData instead, so it can
// decide whether to read its copy at all before resolving (decision L9).
// It answers with the resolution, not only the config: the repository's spec
// is computed from it (infra.Repo), and the spec's base branch needs the
// file's own answer for git.base_branch, which a resolved config does not
// carry (infra.Inputs.FileSetsBaseBranch).
func readHeadConfig(ctx context.Context, tree *imagecheck.GitTree, lc *localcfg.Config, o layerOptions) (resolvedFile, error) {
	n, err := tree.Size("fugaro.yaml")
	if err == nil {
		err = config.CheckFugaroYAMLSize(n)
	}
	var data []byte
	if err == nil {
		data, err = tree.ReadFile("fugaro.yaml")
	}
	if err != nil {
		return resolvedFile{}, fmt.Errorf("the base branch's fugaro.yaml: %w", err)
	}
	return resolveHeadResolved(ctx, data, lc, o)
}

// resolveHeadResolved is resolveHeadData with the resolution beside the
// config, for the callers that need both.
func resolveHeadResolved(ctx context.Context, data []byte, lc *localcfg.Config, o layerOptions) (resolvedFile, error) {
	rf, err := resolveFugaroYAML(ctx, data, lc, o)
	if err != nil {
		return rf, err
	}
	if len(rf.Problems) > 0 {
		msgs := make([]string, len(rf.Problems))
		for i, p := range rf.Problems {
			msgs[i] = p.String()
		}
		return rf, fmt.Errorf("the base branch's fugaro.yaml has %d problem(s): %s", len(rf.Problems), strings.Join(msgs, "; "))
	}
	return rf, nil
}

// checkLogLine is the check job's log line for one workflow: Cloud Run
// takes a JSON line on stdout as a structured entry, with its severity.
type checkLogLine struct {
	Severity        string   `json:"severity"`
	Event           string   `json:"event"`
	Repo            string   `json:"repo"`
	Workflow        string   `json:"workflow"`
	Decision        string   `json:"decision"`
	Reasons         []string `json:"reasons"`
	BuildID         string   `json:"build_id"`
	LastBuildStatus string   `json:"last_build_status,omitempty"`
	Error           string   `json:"error,omitempty"`
	DryRun          bool     `json:"dry_run,omitempty"`
	Message         string   `json:"message"`
}

type checkLogger struct {
	w      io.Writer
	repo   string
	dryRun bool
}

// log writes one workflow's line. rebuild-failed-last, check-failed and a
// last rebuild that failed are ERROR, which the alert matches.
func (l *checkLogger) log(workflow, decision string, reasons []string, buildID, lastStatus, errMsg string) {
	sev := "INFO"
	switch {
	case decision == imagecheck.RebuildFailedLast || decision == imagecheck.CheckFailed,
		// A failed last rebuild matters while a rebuild is still due;
		// once a later build cleared the triggers (skip), it is history.
		decision == imagecheck.Rebuild && imagecheck.FailedBuild(lastStatus):
		sev = "ERROR"
	case decision == imagecheck.NotInstalled:
		sev = "WARNING"
	}
	msg := l.repo + " " + workflow + ": " + decision
	if len(reasons) > 0 {
		msg += " (" + strings.Join(reasons, ", ") + ")"
	}
	switch {
	case errMsg != "":
		msg += ": " + errMsg
	case decision == imagecheck.Rebuild && buildID != "" && !l.dryRun:
		msg += "; submitted Cloud Build build " + buildID
	case decision == imagecheck.RebuildFailedLast:
		msg += "; the last rebuild " + buildID + " ended " + lastStatus + " on these same inputs without clearing the triggers, so it is not submitted again until something changes (fugaro image check --force overrides)"
	}
	line := checkLogLine{
		Severity: sev, Event: "image-check", Repo: l.repo, Workflow: workflow, Decision: decision,
		Reasons: nonNil(reasons), BuildID: buildID, LastBuildStatus: lastStatus, Error: errMsg, DryRun: l.dryRun, Message: msg,
	}
	data, err := json.Marshal(line)
	if err != nil {
		data = []byte(`{"severity":"ERROR","event":"image-check","message":"unloggable line"}`)
	}
	fmt.Fprintln(l.w, string(data))
}

// nextState is the check.json after decision d: the last submitted build
// and its inputs carry over from prev.
func nextState(prev *imagecheck.CheckState, d imagecheck.Decision, lastStatus string, now time.Time) *imagecheck.CheckState {
	s := &imagecheck.CheckState{Version: imagecheck.CheckVersion, CheckedAt: now, Decision: d.Decision,
		Reasons: nonNil(d.Reasons), Error: d.Error}
	if prev != nil {
		s.BuildID, s.BuildInputs, s.LastBuildAt = prev.BuildID, prev.BuildInputs, prev.LastBuildAt
		s.LastBuildStatus = cmp.Or(lastStatus, prev.LastBuildStatus)
	}
	return s
}

// writeState writes s over what evaluate read, generation-matched: a
// concurrent check's write makes this one fail rather than be lost.
func writeState(ctx context.Context, b *blobx.Bucket, key string, s *imagecheck.CheckState, ev evaluation) error {
	data, err := s.Marshal()
	if err != nil {
		return err
	}
	return writeStateAt(ctx, b, key, data, ev.prevExists, ev.prevGen, ev.prevRaw)
}

// writeStateAt is the write both check jobs make: data replaces the object at
// key when the read that preceded it (exists, gen, raw) still holds, and is
// created when there was none. A check state is read-modify-written so that a
// concurrent check's decision is never lost under this one's, and the two jobs
// share the rule rather than each spelling it.
func writeStateAt(ctx context.Context, b *blobx.Bucket, key string, data []byte, exists bool, gen int64, raw []byte) error {
	var err error
	if exists {
		_, err = b.ReplaceIf(ctx, key, data, gen, raw)
	} else {
		_, err = b.Create(ctx, key, data, "application/json")
	}
	if errors.Is(err, blobx.ErrConflict) || errors.Is(err, blobx.ErrExists) {
		return fmt.Errorf("%s changed while this check ran (another check?); not overwriting it", key)
	}
	if errors.Is(err, blobx.ErrForbidden) {
		return checkWriteErr("gs://"+b.GCSName, key, err)
	}
	if err != nil {
		return fmt.Errorf("writing %s: %w", key, err)
	}
	return nil
}

// checkServiceURL is the installation's credentials service as the check job's
// own environment names it, and whether it names one. The address is held to the
// shape an identity token may be sent to (checkBuildServiceURL) here rather than
// at the call, so a job whose environment names something else fails before it
// asks for a credential.
func checkServiceURL() (service string, on bool, err error) {
	raw := os.Getenv(providers.EnvCredentialsServiceURL)
	if raw == "" {
		return "", false, nil
	}
	if service, err = checkBuildServiceURL(raw); err != nil {
		return "", false, fmt.Errorf("%s: %w", providers.EnvCredentialsServiceURL, err)
	}
	return service, true, nil
}

// refuseJobSubmission is the guard both check jobs answer to, before either
// reads anything: they submit billable builds with no one to type, so they run
// in Cloud Run, where CLOUD_RUN_JOB (or CLOUD_RUN_EXECUTION) is set. Anywhere
// else they submit nothing (--dry-run still decides). Not a barrier: an
// environment can be set by hand. A coding agent's session is admitted as any
// other session is (D3425): a build asks no session for an answer, and each job
// is bounded by its own -- the catalog job leases every build it submits against
// the caps (openCatalogJobLease, catalogRunBuildCap), and the repository's job
// submits only the decision it just read: one build per workflow per change of
// inputs, recorded in check.json, so the same inputs build once (--force
// overrides). what names the job the refusal is about ("the repository's" check
// job, "the project's catalog" one).
func refuseJobSubmission(o imageCheckOptions, what string) error {
	if o.dryRun {
		return nil
	}
	if os.Getenv("CLOUD_RUN_JOB") == "" && os.Getenv("CLOUD_RUN_EXECUTION") == "" {
		return userErr("fugaro image check --job submits billable rebuilds and runs only as %s Cloud Run job (CLOUD_RUN_JOB is not set here); from a checkout, fugaro image check only prints the decision, and fugaro image build starts a rebuild, which asks nothing", what)
	}
	return nil
}

// runImageCheckLocal is fugaro image check from a checkout: the same
// triggers, with the operator's git access and ADC. It only prints.
func runImageCheckLocal(cmd *cobra.Command, o imageCheckOptions) error {
	ctx := cmd.Context()
	env, err := openCloud(ctx, o.cloud)
	if err != nil {
		return err
	}
	defer env.Close()
	lc := env.lc
	for _, w := range lc.Warnings() {
		fmt.Fprintf(cmd.ErrOrStderr(), "fugaro: warning: %s\n", w)
	}
	// Passes lc, already selected from --config/--project/--gcp-project
	// (openCloud, above): loadCheckoutConfig's own flag-blind
	// selectedProjectConfig fallback could pick a different installation
	// (or none), which would read the wrong project layer bucket, or none
	// at all, and resolve this file against a stale cache or "unknown"
	// instead of the one this command actually points at.
	_, rf, err := loadCheckoutResolved(ctx, "", lc, layerOptions{Lenient: true})
	if err != nil {
		return err
	}
	checkoutCfg := rf.Cfg
	for _, name := range checkedWorkflows(checkoutCfg) {
		if kind := checkoutCfg.Workflows[name].BaseKind(); lc.BaseImage(kind) == "" {
			return userErr("the local config has no base_images.%s, which the daily check builds %s from; set it first", kind, name)
		}
	}
	repo, err := originRepo(ctx)
	if err != nil {
		return err
	}
	repoURL, err := originURL(ctx)
	if err != nil {
		return err
	}
	rs0, err := infra.Repo(infra.Inputs{LC: lc, Repo: repo, Cfg: checkoutCfg, FileSetsBaseBranch: fileSetsBaseBranch(rf), RepoURL: repoURL})
	if err != nil {
		return userErr("%v", err)
	}
	cloneURL, err := rawOrigin(ctx)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "fugaro-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	branch := cmp.Or(rs0.BaseBranch, "main")
	gitEnv := gitops.WithVars(checkLocalEnv(), map[string]string{"GIT_TERMINAL_PROMPT": "0"})
	tree, err := imagecheck.Clone(ctx, imagecheck.CloneOptions{URL: cloneURL, Branch: branch, Dir: filepath.Join(tmp, "repo"), Env: gitEnv})
	if err != nil {
		return remote(fmt.Errorf("%w (the check clones origin's %s with your own git access)", err, branch))
	}
	rf, err = readHeadConfig(ctx, tree, lc, layerOptions{})
	if err != nil {
		return userErr("%v", err)
	}
	cfg := rf.Cfg
	rs, err := infra.Repo(infra.Inputs{LC: lc, Repo: repo, Cfg: cfg, FileSetsBaseBranch: fileSetsBaseBranch(rf), RepoURL: repoURL})
	if err != nil {
		return userErr("%v", err)
	}
	workflows := checkedWorkflows(cfg)
	if o.workflow != "" {
		if _, ok := cfg.Workflows[o.workflow]; !ok {
			return userErr("the base branch's fugaro.yaml has no workflow %q", o.workflow)
		}
		workflows = []string{o.workflow}
	}
	builder, err := gcp.NewBuilder(ctx, env.gcp, lc.BuildRegion())
	if err != nil {
		return remote(err)
	}
	records, err := env.recordBucket(ctx)
	if err != nil {
		return remote(err)
	}
	t := &checkTarget{
		slug: rs.Slug, bucket: records, builder: builder, registry: checkRegistry(), tree: tree, cfg: cfg, rs: rs,
		// The job's template salt is its base image's fugaro's, which
		// this fugaro can't know; the salt is left out here.
		bases: lc.BaseImages, force: o.force, now: time.Now().UTC(),
		warn: func(msg string) { fmt.Fprintf(cmd.ErrOrStderr(), "fugaro: warning: %s\n", msg) },
	}
	t.readBaseDigests(ctx)
	type result struct {
		imagecheck.Decision
		LastBuildID     string `json:"last_build_id,omitempty"`
		LastBuildStatus string `json:"last_build_status,omitempty"`
	}
	var results []result
	failed := false
	for _, name := range workflows {
		ev, err := t.evaluate(ctx, name)
		if err != nil {
			ev.d = imagecheck.Decision{Workflow: name, Decision: imagecheck.CheckFailed, Error: oneLine(err.Error())}
		}
		r := result{Decision: ev.d, LastBuildStatus: ev.lastStatus}
		r.Reasons = nonNil(r.Reasons)
		if ev.prev != nil {
			r.LastBuildID = ev.prev.BuildID
		}
		results = append(results, r)
		failed = failed || ev.d.Decision == imagecheck.CheckFailed
	}
	w := cmd.OutOrStdout()
	if o.asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		ds := make([]result, len(results))
		copy(ds, results)
		if err := enc.Encode(map[string]any{"project": lc.Name, "repo": repo, "head": tree.Head(), "decisions": ds}); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(w, "%s at %s (%s):\n", oneLine(repo), oneLine(tree.Head()), oneLine(branch))
		for _, r := range results {
			line := r.Workflow + ": " + r.Decision.Decision
			if len(r.Reasons) > 0 {
				line += " (" + strings.Join(r.Reasons, ", ") + ")"
			}
			switch r.Decision.Decision {
			case imagecheck.CheckFailed:
				line += ": " + r.Error
			case imagecheck.Rebuild:
				line += "; the daily check would submit a rebuild. This command never builds: fugaro image build " + cfg.Workflows[r.Workflow].CatalogEntryOrDefault() + " starts one (billable)"
			case imagecheck.RebuildFailedLast:
				line += "; the last rebuild " + r.LastBuildID + " ended " + r.LastBuildStatus + " on these same inputs without clearing the triggers, so the daily check won't submit it again until something changes"
			}
			fmt.Fprintln(w, "  "+oneLine(line))
		}
	}
	if failed {
		return remote(errors.New("the image check failed for at least one workflow"))
	}
	return nil
}

// rawOrigin is the checkout's origin URL as git has it, which the local
// check clones with the operator's own git access.
func rawOrigin(ctx context.Context) (string, error) {
	c := exec.CommandContext(ctx, "git", "remote", "get-url", "origin")
	c.WaitDelay = 5 * time.Second
	out, err := c.Output()
	if err != nil {
		return "", userErr("no origin remote in this checkout")
	}
	return strings.TrimSpace(string(out)), nil
}

// nonNil is ss, or an empty list for nil, so JSON says [] not null. It is
// generic because the list members of a document are not all lists of strings:
// the enrolment view's are lists of rows, of workflows and of seen names.
func nonNil[T any](ss []T) []T {
	if ss == nil {
		return []T{}
	}
	return ss
}

// imageStatusOut is fugaro image status --json.
type imageStatusOut struct {
	Project   string           `json:"project"` // the Fugaro project
	Workflows []imageStatusRow `json:"workflows"`
}

type imageStatusRow struct {
	Repo     string `json:"repo"`
	Workflow string `json:"workflow"`
	Slug     string `json:"slug"`
	imagecheck.Status
}

func newImageStatusCmd() *cobra.Command {
	var (
		o      cloudOptions
		repo   string
		asJSON bool
	)
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show each workflow's image: when it was built and from what, and its last daily check",
		Long: "For each workflow of the local config's repositories (or --repo's), print what\n" +
			"the runs bucket records: the image's build time and age, source commit and base\n" +
			"digest (builds/<slug>/<workflow>/image.json), the last build fugaro submitted\n" +
			"and, when it failed, the step it stopped at and the command that reads its log\n" +
			"(build.json), and the last daily check's time, decision and reasons, and the\n" +
			"last rebuild's status (check.json).",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runImageStatus(cmd, o, repo, asJSON) },
	}
	cmd.Flags().StringVar(&repo, "repo", "", "only this repository (owner/name, or a path inside its checkout, as the local config's repos has it)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print machine-readable output")
	addCloudFlags(cmd, &o)
	return cmd
}

func runImageStatus(cmd *cobra.Command, o cloudOptions, only string, asJSON bool) error {
	ctx := cmd.Context()
	env, err := openCloud(ctx, o)
	if err != nil {
		return err
	}
	defer env.Close()
	if only, err = repoArg(ctx, o, only); err != nil {
		return err
	}
	repos := slices.Sorted(maps.Keys(env.lc.Repos))
	if only != "" {
		if _, ok := env.localRepo(only); !ok {
			return userErr("%s is not in the local config's repos; fugaro update adds it", only)
		}
		repos = []string{only}
	}
	records, err := env.recordBucket(ctx)
	if err != nil {
		return remote(err)
	}
	now := time.Now().UTC()
	out := imageStatusOut{Project: env.lc.Name, Workflows: []imageStatusRow{}}
	for _, repo := range repos {
		local, _ := env.localRepo(repo)
		slug, err := env.repoSlug(ctx, repo, func() *config.Config { return checkoutConfig(ctx, repo) })
		if err != nil {
			return err
		}
		workflows := local.Workflows
		if len(workflows) == 0 {
			if cfg := checkoutConfig(ctx, repo); cfg != nil {
				workflows = slices.Sorted(maps.Keys(cfg.Workflows))
			}
		}
		for _, w := range workflows {
			st, err := imagecheck.ReadStatus(ctx, records, slug, w, now)
			if err != nil {
				return remote(err)
			}
			out.Workflows = append(out.Workflows, imageStatusRow{Repo: repo, Workflow: w, Slug: slug, Status: st})
		}
	}
	w := cmd.OutOrStdout()
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	for _, r := range out.Workflows {
		fmt.Fprintf(w, "%s %s\n", oneLine(r.Repo), oneLine(r.Workflow))
		if im := r.Image; im != nil {
			fmt.Fprintf(w, "  image: built %s (%s ago) from commit %s, base %s, build %s\n",
				im.BuiltAt.Format(time.RFC3339), ageString(time.Duration(im.AgeS)*time.Second), oneLine(im.SourceCommit),
				oneLine(cmp.Or(im.BaseDigest, "unknown")), oneLine(cmp.Or(im.BuildID, "unknown")))
		} else {
			fmt.Fprintln(w, "  image: no record yet (fugaro image build writes the first one)")
		}
		if b := r.Build; b != nil && b.Failed() {
			line := "  last build: " + oneLine(b.BuildID) + " ended " + oneLine(b.Status)
			if b.FailedStep != "" {
				line += " at step " + oneLine(b.FailedStep)
			}
			if b.Region != "" {
				line += " (" + oneLine(b.Region) + ")"
			}
			if read := b.LogCommand(); read != "" {
				line += ": " + read
			}
			fmt.Fprintln(w, oneLine(line))
		}
		if c := r.Check; c != nil {
			line := "  check: " + c.CheckedAt.Format(time.RFC3339) + " " + c.Decision
			if len(c.Reasons) > 0 {
				line += " (" + strings.Join(c.Reasons, ", ") + ")"
			}
			if c.Error != "" {
				line += ": " + c.Error
			}
			fmt.Fprintln(w, oneLine(line))
			if c.BuildID != "" {
				at := ""
				if c.LastBuildAt != nil {
					at = ", submitted " + c.LastBuildAt.Format(time.RFC3339)
				}
				fmt.Fprintf(w, "  last rebuild: %s %s%s\n", oneLine(c.BuildID), oneLine(cmp.Or(c.LastBuildStatus, "status unknown")), at)
			}
		} else {
			fmt.Fprintln(w, "  check: none yet (the daily schedule stays paused until the image has a record)")
		}
		for _, e := range r.Errors {
			fmt.Fprintf(w, "  warning: %s\n", oneLine(e))
		}
	}
	return nil
}

// ageString is d in whole hours under two days, else in days.
func ageString(d time.Duration) string {
	if d < 48*time.Hour {
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
}
